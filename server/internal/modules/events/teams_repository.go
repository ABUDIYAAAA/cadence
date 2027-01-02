package events

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
)

const joinCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func generateJoinCode(length int) (string, error) {
	b := make([]byte, length)
	maxIdx := big.NewInt(int64(len(joinCodeAlphabet)))
	for i := range b {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		b[i] = joinCodeAlphabet[n.Int64()]
	}
	return string(b), nil
}

func (r *Repository) CreateTeam(ctx context.Context, fest *fests.Fest, ev *Event, name, leaderID, joinCode string) (*Team, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if !ev.AllowMultipleTeams {
		if err := lockAndCheckSingleTeamTx(ctx, tx, ev.ID, leaderID); err != nil {
			return nil, err
		}
	}

	var leaderEmail string
	if err := tx.QueryRow(ctx, `SELECT LOWER(email) FROM users WHERE id = $1`, leaderID).Scan(&leaderEmail); err != nil {
		return nil, fmt.Errorf("lookup leader email: %w", err)
	}

	var t Team
	err = tx.QueryRow(ctx, `
		INSERT INTO event_teams (event_id, name, join_code, leader_id, leader_email)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, event_id, name, join_code, COALESCE(leader_id::text, ''), leader_email, created_at, updated_at
	`, ev.ID, name, joinCode, leaderID, leaderEmail).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.LeaderEmail, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, mapPgError(err, "insert event team")
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO event_team_members (team_id, event_id, user_id, email)
		VALUES ($1, $2, $3, $4)
	`, t.ID, ev.ID, leaderID, leaderEmail); err != nil {
		return nil, fmt.Errorf("insert team leader member: %w", err)
	}

	if err := hydrateTeamMembersTx(ctx, tx, &t); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamCreated,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Created team %s in event %s", t.Name, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record team create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create team tx: %w", err)
	}
	return &t, nil
}

func (r *Repository) JoinTeamByCode(ctx context.Context, fest *fests.Fest, ev *Event, joinCode, userID string) (*Team, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin join team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: events -> event_teams -> event_registrations
	// Reload live team configuration inside the lock so concurrent UpdateEvent calls cannot bypass limits.
	var liveAllowMultiple bool
	var liveMaxTeamSize int
	if err := tx.QueryRow(ctx, `
		SELECT allow_multiple_teams, max_team_size FROM events WHERE id = $1 FOR SHARE
	`, ev.ID).Scan(&liveAllowMultiple, &liveMaxTeamSize); err != nil {
		return nil, fmt.Errorf("lock event for join team: %w", err)
	}
	if !liveAllowMultiple {
		if err := lockAndCheckSingleTeamTx(ctx, tx, ev.ID, userID); err != nil {
			return nil, err
		}
	}

	var t Team
	var isLocked bool
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, join_code, COALESCE(leader_id::text, ''), leader_email, is_locked, created_at, updated_at
		FROM event_teams
		WHERE event_id = $1 AND UPPER(join_code) = UPPER($2)
		FOR UPDATE
	`, ev.ID, strings.TrimSpace(joinCode)).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.LeaderEmail, &isLocked, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidJoinCode
		}
		return nil, fmt.Errorf("lock team by join code: %w", err)
	}

	if isLocked {
		return nil, ErrTeamLocked
	}
	var isBanned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_team_bans WHERE team_id = $1 AND user_id = $2::uuid)`, t.ID, userID).Scan(&isBanned); err != nil {
		return nil, fmt.Errorf("check team ban: %w", err)
	}
	if isBanned {
		return nil, ErrBannedFromTeam
	}

	if activeRegID, _, err := findActiveTeamRegistrationTx(ctx, tx, t.ID); err != nil {
		return nil, err
	} else if activeRegID != "" {
		return nil, ErrTeamLocked
	}

	var alreadyMember bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_team_members WHERE team_id = $1 AND user_id = $2)`, t.ID, userID).Scan(&alreadyMember); err != nil {
		return nil, fmt.Errorf("check team membership: %w", err)
	}
	if alreadyMember {
		return nil, ErrAlreadyInTeam
	}

	var memberCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, t.ID).Scan(&memberCount); err != nil {
		return nil, fmt.Errorf("count team members: %w", err)
	}
	if memberCount >= liveMaxTeamSize {
		return nil, ErrTeamFull
	}

	var userEmail string
	if err := tx.QueryRow(ctx, `SELECT LOWER(email) FROM users WHERE id = $1`, userID).Scan(&userEmail); err != nil {
		return nil, fmt.Errorf("lookup joining user email: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO event_team_members (team_id, event_id, user_id, email)
		VALUES ($1, $2, $3, $4)
	`, t.ID, ev.ID, userID, userEmail); err != nil {
		return nil, fmt.Errorf("insert team member: %w", err)
	}

	if err := hydrateTeamMembersTx(ctx, tx, &t); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamMemberJoined,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Joined team %s in event %s", t.Name, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name, TargetUserID: userID},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record team join audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit join team tx: %w", err)
	}
	return &t, nil
}

func (r *Repository) ListTeams(ctx context.Context, eventID string, onlyUserID string, limit, offset int) ([]Team, error) {
	limit, offset = clampPage(limit, offset)
	var (
		rows pgx.Rows
		err  error
	)
	const selectCols = `
		SELECT t.id, t.event_id, t.name, t.join_code, COALESCE(t.leader_id::text, ''), t.leader_email, t.is_locked, er.status, t.created_at, t.updated_at
		FROM event_teams t
		LEFT JOIN event_registrations er
		  ON er.team_id = t.id AND er.status IN ('pending_approval', 'confirmed', 'waitlisted')
	`
	if onlyUserID != "" {
		rows, err = r.db.Query(ctx, selectCols+`
			JOIN event_team_members tm ON tm.team_id = t.id
			WHERE t.event_id = $1 AND tm.user_id = $2
			ORDER BY t.created_at ASC
			LIMIT $3 OFFSET $4
		`, eventID, onlyUserID, limit, offset)
	} else {
		rows, err = r.db.Query(ctx, selectCols+`
			WHERE t.event_id = $1
			ORDER BY t.created_at ASC
			LIMIT $2 OFFSET $3
		`, eventID, limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("list event teams: %w", err)
	}
	defer rows.Close()

	teams := make([]Team, 0)
	for rows.Next() {
		var t Team
		if err := rows.Scan(
			&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.LeaderEmail, &t.IsLocked, &t.RegistrationStatus, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan event team: %w", err)
		}
		teams = append(teams, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate event teams: %w", err)
	}
	rows.Close()

	if len(teams) == 0 {
		return teams, nil
	}

	if err := r.batchHydrateTeams(ctx, teams); err != nil {
		return nil, err
	}
	return teams, nil
}

// batchHydrateTeams loads members for all teams in a single batched query (eliminating N+1).
func (r *Repository) batchHydrateTeams(ctx context.Context, teams []Team) error {
	ids := make([]string, len(teams))
	byID := make(map[string]*Team, len(teams))
	for i := range teams {
		teams[i].Members = make([]TeamMember, 0)
		ids[i] = teams[i].ID
		byID[teams[i].ID] = &teams[i]
	}

	rows, err := r.db.Query(ctx, `
		SELECT tm.team_id, COALESCE(tm.user_id::text, ''), COALESCE(u.email, tm.email), COALESCE(u.name, tm.invited_name, ''), tm.joined_at
		FROM event_team_members tm
		LEFT JOIN users u ON u.id = tm.user_id
		WHERE tm.team_id = ANY($1::uuid[])
		ORDER BY tm.joined_at ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load team members: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			teamID string
			m      TeamMember
		)
		if err := rows.Scan(&teamID, &m.UserID, &m.Email, &m.Name, &m.JoinedAt); err != nil {
			return fmt.Errorf("scan batched team member: %w", err)
		}
		m.Pending = m.UserID == ""
		if t, ok := byID[teamID]; ok {
			m.IsLeader = (t.LeaderID != "" && m.UserID == t.LeaderID) ||
				(t.LeaderEmail != "" && strings.EqualFold(m.Email, t.LeaderEmail))
			if m.IsLeader {
				t.Members = append([]TeamMember{m}, t.Members...)
			} else {
				t.Members = append(t.Members, m)
			}
		}
	}
	return rows.Err()
}

func (r *Repository) GetTeamByID(ctx context.Context, eventID, teamID string) (*Team, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin get team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT t.id, t.event_id, t.name, t.join_code, COALESCE(t.leader_id::text, ''), t.leader_email, t.is_locked, er.status, t.created_at, t.updated_at
		FROM event_teams t
		LEFT JOIN event_registrations er
		  ON er.team_id = t.id AND er.status IN ('pending_approval', 'confirmed', 'waitlisted')
		WHERE t.id = $1 AND t.event_id = $2
	`, teamID, eventID).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.LeaderEmail, &t.IsLocked, &t.RegistrationStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, fmt.Errorf("get team by id: %w", err)
	}
	if err := hydrateTeamMembersTx(ctx, tx, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// LeaveTeam removes userID from teamID. Blocked while the team has an active registration.
// If userID is the leader and other members remain, returns ErrLeaderMustTransfer.
// If userID is the sole member, auto-disbands the team (returns disbanded=true).
func (r *Repository) LeaveTeam(ctx context.Context, fest *fests.Fest, ev *Event, teamID, userID string) (disbanded bool, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin leave team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: events -> event_teams -> event_registrations
	if _, err := tx.Exec(ctx, `SELECT id FROM events WHERE id = $1 FOR SHARE`, ev.ID); err != nil {
		return false, fmt.Errorf("lock event for leave: %w", err)
	}

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, COALESCE(leader_id::text, ''), leader_email
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(&t.ID, &t.EventID, &t.Name, &t.LeaderID, &t.LeaderEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrTeamNotFound
		}
		return false, fmt.Errorf("lock team for leave: %w", err)
	}

	if activeRegID, _, err := findActiveTeamRegistrationTx(ctx, tx, t.ID); err != nil {
		return false, err
	} else if activeRegID != "" {
		return false, ErrTeamLocked
	}

	var isMember bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_team_members WHERE team_id = $1 AND user_id = $2)`, t.ID, userID).Scan(&isMember); err != nil {
		return false, fmt.Errorf("check member before leave: %w", err)
	}
	if !isMember {
		return false, ErrNotTeamMember
	}

	var memberCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, t.ID).Scan(&memberCount); err != nil {
		return false, fmt.Errorf("count members before leave: %w", err)
	}

	if t.LeaderID == userID {
		if memberCount > 1 {
			return false, ErrLeaderMustTransfer
		}
		// Sole member leaving auto-disbands the team (safe because no active registration exists).
		if _, err := tx.Exec(ctx, `DELETE FROM event_teams WHERE id = $1`, t.ID); err != nil {
			return false, fmt.Errorf("auto-disband team: %w", err)
		}
		if r.auditor != nil {
			aev, err := pkgAudit.NewEvent(
				pkgAudit.ActionFestTeamDisbanded,
				pkgAudit.TargetFestTeam,
				t.ID,
				fmt.Sprintf("Disbanded team %s in event %s (sole leader left)", t.Name, ev.Name),
				pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name},
			)
			if err != nil {
				return false, err
			}
			if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
				return false, fmt.Errorf("record team disband audit: %w", err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("commit auto-disband tx: %w", err)
		}
		return true, nil
	}

	if _, err := tx.Exec(ctx, `DELETE FROM event_team_members WHERE team_id = $1 AND user_id = $2`, t.ID, userID); err != nil {
		return false, fmt.Errorf("delete leaving team member: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamMemberLeft,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Left team %s in event %s", t.Name, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name, TargetUserID: userID},
		)
		if err != nil {
			return false, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return false, fmt.Errorf("record team leave audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit leave team tx: %w", err)
	}
	return false, nil
}

func (r *Repository) KickTeamMember(ctx context.Context, fest *fests.Fest, ev *Event, teamID, callerID string, isOrganiser bool, targetUserID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin kick team member tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var liveParticipationMode string
	var liveMinTeamSize int
	if err := tx.QueryRow(ctx, `
		SELECT participation_mode, min_team_size FROM events WHERE id = $1 FOR SHARE
	`, ev.ID).Scan(&liveParticipationMode, &liveMinTeamSize); err != nil {
		return fmt.Errorf("lock event for kick: %w", err)
	}

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, COALESCE(leader_id::text, ''), leader_email
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(&t.ID, &t.EventID, &t.Name, &t.LeaderID, &t.LeaderEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTeamNotFound
		}
		return fmt.Errorf("lock team for kick: %w", err)
	}

	if !isOrganiser && t.LeaderID != callerID {
		return ErrOnlyLeaderOrOrganiser
	}
	activeRegID, _, err := findActiveTeamRegistrationTx(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	if !isOrganiser && activeRegID != "" {
		return ErrTeamLocked
	}
	if targetUserID == t.LeaderID {
		return ErrCannotKickLeader
	}
	if activeRegID != "" && liveParticipationMode == ParticipationTeam {
		var memberCount int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, t.ID).Scan(&memberCount); err != nil {
			return fmt.Errorf("count team members before kick: %w", err)
		}
		if memberCount-1 < liveMinTeamSize {
			return ErrTeamSizeOutOfBounds
		}
	}

	tag, err := tx.Exec(ctx, `DELETE FROM event_team_members WHERE team_id = $1 AND user_id = $2`, t.ID, targetUserID)
	if err != nil {
		return fmt.Errorf("kick team member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotTeamMember
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamMemberKicked,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Removed member from team %s in event %s", t.Name, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name, TargetUserID: targetUserID},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return fmt.Errorf("record team kick audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit kick team member tx: %w", err)
	}
	return nil
}

func (r *Repository) TransferTeamLeadership(ctx context.Context, fest *fests.Fest, ev *Event, teamID, callerID string, isOrganiser bool, newLeaderID string) (*Team, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transfer leadership tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, join_code, COALESCE(leader_id::text, ''), leader_email, created_at, updated_at
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.LeaderEmail, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, fmt.Errorf("lock team for leader transfer: %w", err)
	}

	if !isOrganiser && t.LeaderID != callerID {
		return nil, ErrOnlyLeaderOrOrganiser
	}

	var isMember bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_team_members WHERE team_id = $1 AND user_id = $2)`, t.ID, newLeaderID).Scan(&isMember); err != nil {
		return nil, fmt.Errorf("check new leader membership: %w", err)
	}
	if !isMember {
		return nil, ErrNotTeamMember
	}

	if err := tx.QueryRow(ctx, `
		UPDATE event_teams
		SET leader_id = $2,
		    leader_email = COALESCE((SELECT LOWER(email) FROM users WHERE id = $2), leader_email),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING COALESCE(leader_id::text, ''), leader_email, updated_at
	`, t.ID, newLeaderID).Scan(&t.LeaderID, &t.LeaderEmail, &t.UpdatedAt); err != nil {
		return nil, fmt.Errorf("update team leader: %w", err)
	}

	if _, regStatus, err := findActiveTeamRegistrationTx(ctx, tx, t.ID); err == nil && regStatus != "" {
		st := regStatus
		t.RegistrationStatus = &st
	}
	if err := hydrateTeamMembersTx(ctx, tx, &t); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamLeaderTransfer,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Transferred leadership of team %s in event %s", t.Name, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name, TargetUserID: newLeaderID},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record leader transfer audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit leader transfer tx: %w", err)
	}
	return &t, nil
}

// DisbandTeam deletes a team. If an active registration exists:
// - Leaders are blocked with ErrTeamLocked (must cancel registration first).
// - Organisers atomically cancel the registration via cancelRegistrationTx (firing audit + auto_fifo promotion)
//   before deleting the team (ON DELETE SET NULL preserves registration history with team_name_snapshot).
func (r *Repository) DisbandTeam(ctx context.Context, fest *fests.Fest, ev *Event, teamID, callerID string, isOrganiser bool) ([]string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin disband team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: events -> event_teams -> event_registrations
	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, err
	}

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, COALESCE(leader_id::text, '')
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, liveEv.ID).Scan(&t.ID, &t.EventID, &t.Name, &t.LeaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, fmt.Errorf("lock team for disband: %w", err)
	}

	if !isOrganiser && t.LeaderID != callerID {
		return nil, ErrOnlyLeaderOrOrganiser
	}

	var affectedUserIDs []string
	seen := make(map[string]struct{})
	addAffected := func(uid string) {
		if uid == "" {
			return
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			affectedUserIDs = append(affectedUserIDs, uid)
		}
	}

	mRows, err := tx.Query(ctx, `
		SELECT user_id::text
		FROM event_team_members
		WHERE team_id = $1 AND user_id IS NOT NULL
	`, t.ID)
	if err != nil {
		return nil, fmt.Errorf("collect team members before disband: %w", err)
	}
	for mRows.Next() {
		var uid string
		if err := mRows.Scan(&uid); err != nil {
			mRows.Close()
			return nil, fmt.Errorf("scan team member before disband: %w", err)
		}
		addAffected(uid)
	}
	mRows.Close()
	if err := mRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate team members before disband: %w", err)
	}
	addAffected(t.LeaderID)

	activeRegID, _, err := findActiveTeamRegistrationTx(ctx, tx, t.ID)
	if err != nil {
		return nil, err
	}
	if activeRegID != "" {
		if !isOrganiser {
			return nil, ErrTeamLocked
		}
		// Route through unified cancellation so audit + auto_fifo promotion always run!
		_, autoPromoted, _, err := r.cancelRegistrationTx(ctx, tx, fest, liveEv, activeRegID, callerID, true, true)
		if err != nil {
			return nil, err
		}
		if autoPromoted != nil {
			if autoPromoted.UserID != nil {
				addAffected(*autoPromoted.UserID)
			}
			if autoPromoted.TeamID != nil {
				pRows, pErr := tx.Query(ctx, `
					SELECT user_id::text
					FROM event_team_members
					WHERE team_id = $1 AND user_id IS NOT NULL
				`, *autoPromoted.TeamID)
				if pErr == nil {
					for pRows.Next() {
						var uid string
						if err := pRows.Scan(&uid); err == nil {
							addAffected(uid)
						}
					}
					pRows.Close()
				}
			}
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM event_teams WHERE id = $1`, t.ID); err != nil {
		return nil, fmt.Errorf("delete team: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamDisbanded,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Disbanded team %s in event %s", t.Name, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record disband team audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit disband team tx: %w", err)
	}
	return affectedUserIDs, nil
}

func findActiveTeamRegistrationTx(ctx context.Context, tx pgx.Tx, teamID string) (string, string, error) {
	var regID, status string
	err := tx.QueryRow(ctx, `
		SELECT id, status
		FROM event_registrations
		WHERE team_id = $1
		  AND status IN ('pending_approval', 'confirmed', 'waitlisted')
		FOR UPDATE
	`, teamID).Scan(&regID, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("check active team registration: %w", err)
	}
	return regID, status, nil
}

func lockAndCheckSingleTeamTx(ctx context.Context, tx pgx.Tx, eventID, userID string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('event_team_user:' || $1 || ':' || $2))`, eventID, userID); err != nil {
		return fmt.Errorf("acquire user-event team lock: %w", err)
	}
	var inTeam bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM event_team_members tm
			WHERE tm.event_id = $1
			  AND tm.user_id = $2
		)
	`, eventID, userID).Scan(&inTeam)
	if err != nil {
		return fmt.Errorf("check existing team membership: %w", err)
	}
	if inTeam {
		return ErrMultipleTeamsBlocked
	}
	return nil
}

func hydrateTeamMembersTx(ctx context.Context, tx pgx.Tx, t *Team) error {
	rows, err := tx.Query(ctx, `
		SELECT COALESCE(tm.user_id::text, ''), COALESCE(u.email, tm.email), COALESCE(u.name, tm.invited_name, ''), tm.joined_at
		FROM event_team_members tm
		LEFT JOIN users u ON u.id = tm.user_id
		WHERE tm.team_id = $1
		ORDER BY tm.joined_at ASC
	`, t.ID)
	if err != nil {
		return fmt.Errorf("load team members: %w", err)
	}
	defer rows.Close()

	t.Members = make([]TeamMember, 0)
	for rows.Next() {
		var m TeamMember
		if err := rows.Scan(&m.UserID, &m.Email, &m.Name, &m.JoinedAt); err != nil {
			return fmt.Errorf("scan team member: %w", err)
		}
		m.Pending = m.UserID == ""
		m.IsLeader = (t.LeaderID != "" && m.UserID == t.LeaderID) ||
			(t.LeaderEmail != "" && strings.EqualFold(m.Email, t.LeaderEmail))
		if m.IsLeader {
			t.Members = append([]TeamMember{m}, t.Members...)
		} else {
			t.Members = append(t.Members, m)
		}
	}
	return rows.Err()
}
