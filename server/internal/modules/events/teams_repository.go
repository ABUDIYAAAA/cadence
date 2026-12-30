package events

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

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

	initialStatus := TeamStatusApproved
	if ev.TeamsRequireApproval {
		initialStatus = TeamStatusPending
	}

	var t Team
	err = tx.QueryRow(ctx, `
		INSERT INTO event_teams (event_id, name, join_code, leader_id, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, event_id, name, join_code, leader_id, status, rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
	`, ev.ID, name, joinCode, leaderID, initialStatus).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.Status,
		&t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, mapPgError(err, "insert event team")
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO event_team_members (team_id, event_id, user_id)
		VALUES ($1, $2, $3)
	`, t.ID, ev.ID, leaderID); err != nil {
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
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name, Status: t.Status},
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

	if !ev.AllowMultipleTeams {
		if err := lockAndCheckSingleTeamTx(ctx, tx, ev.ID, userID); err != nil {
			return nil, err
		}
	}

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, join_code, leader_id, status, rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
		FROM event_teams
		WHERE event_id = $1 AND UPPER(join_code) = UPPER($2)
		FOR UPDATE
	`, ev.ID, strings.TrimSpace(joinCode)).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.Status,
		&t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidJoinCode
		}
		return nil, fmt.Errorf("lock team by join code: %w", err)
	}

	if t.Status == TeamStatusRejected {
		return nil, ErrTeamRejected
	}
	if ev.TeamsRequireApproval && t.Status == TeamStatusApproved {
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
	if memberCount >= ev.MaxTeamSize {
		return nil, ErrTeamFull
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO event_team_members (team_id, event_id, user_id)
		VALUES ($1, $2, $3)
	`, t.ID, ev.ID, userID); err != nil {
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

func (r *Repository) ListTeams(ctx context.Context, eventID, statusFilter string, onlyUserID string) ([]Team, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if onlyUserID != "" {
		rows, err = r.db.Query(ctx, `
			SELECT t.id, t.event_id, t.name, t.join_code, t.leader_id, t.status,
			       t.rejection_reason, t.reviewed_by, t.reviewed_at, t.created_at, t.updated_at
			FROM event_teams t
			JOIN event_team_members tm ON tm.team_id = t.id
			WHERE t.event_id = $1 AND tm.user_id = $2
			ORDER BY t.created_at ASC
		`, eventID, onlyUserID)
	} else if statusFilter != "" {
		rows, err = r.db.Query(ctx, `
			SELECT id, event_id, name, join_code, leader_id, status,
			       rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
			FROM event_teams
			WHERE event_id = $1 AND status = $2
			ORDER BY created_at ASC
		`, eventID, statusFilter)
	} else {
		rows, err = r.db.Query(ctx, `
			SELECT id, event_id, name, join_code, leader_id, status,
			       rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
			FROM event_teams
			WHERE event_id = $1
			ORDER BY created_at ASC
		`, eventID)
	}
	if err != nil {
		return nil, fmt.Errorf("list event teams: %w", err)
	}
	defer rows.Close()

	teams := make([]Team, 0)
	for rows.Next() {
		var t Team
		if err := rows.Scan(
			&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.Status,
			&t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.CreatedAt, &t.UpdatedAt,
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

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin hydrate teams tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for i := range teams {
		if err := hydrateTeamMembersTx(ctx, tx, &teams[i]); err != nil {
			return nil, err
		}
	}
	return teams, nil
}

func (r *Repository) GetTeamByID(ctx context.Context, eventID, teamID string) (*Team, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin get team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, join_code, leader_id, status,
		       rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
		FROM event_teams
		WHERE id = $1 AND event_id = $2
	`, teamID, eventID).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.Status,
		&t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.CreatedAt, &t.UpdatedAt,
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

// LeaveTeam removes userID from teamID. If userID is the leader and other members remain,
// returns ErrLeaderMustTransfer. If userID is the sole member, auto-disbands the team (returns disbanded=true).
func (r *Repository) LeaveTeam(ctx context.Context, fest *fests.Fest, ev *Event, teamID, userID string) (disbanded bool, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin leave team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, leader_id, status
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(&t.ID, &t.EventID, &t.Name, &t.LeaderID, &t.Status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrTeamNotFound
		}
		return false, fmt.Errorf("lock team for leave: %w", err)
	}

	if ev.TeamsRequireApproval && t.Status == TeamStatusApproved {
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
		// Sole member leaving auto-disbands the team.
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

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, leader_id, status
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(&t.ID, &t.EventID, &t.Name, &t.LeaderID, &t.Status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTeamNotFound
		}
		return fmt.Errorf("lock team for kick: %w", err)
	}

	if !isOrganiser && t.LeaderID != callerID {
		return ErrOnlyLeaderOrOrganiser
	}
	if !isOrganiser && ev.TeamsRequireApproval && t.Status == TeamStatusApproved {
		return ErrTeamLocked
	}
	if targetUserID == t.LeaderID {
		return ErrCannotKickLeader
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
		SELECT id, event_id, name, join_code, leader_id, status, rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.Status,
		&t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.CreatedAt, &t.UpdatedAt,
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
		SET leader_id = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING leader_id, updated_at
	`, t.ID, newLeaderID).Scan(&t.LeaderID, &t.UpdatedAt); err != nil {
		return nil, fmt.Errorf("update team leader: %w", err)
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

func (r *Repository) DisbandTeam(ctx context.Context, fest *fests.Fest, ev *Event, teamID, callerID string, isOrganiser bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin disband team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, leader_id, status
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(&t.ID, &t.EventID, &t.Name, &t.LeaderID, &t.Status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTeamNotFound
		}
		return fmt.Errorf("lock team for disband: %w", err)
	}

	if !isOrganiser && t.LeaderID != callerID {
		return ErrOnlyLeaderOrOrganiser
	}
	if !isOrganiser && ev.TeamsRequireApproval && t.Status == TeamStatusApproved {
		return ErrTeamLocked
	}

	if _, err := tx.Exec(ctx, `DELETE FROM event_teams WHERE id = $1`, t.ID); err != nil {
		return fmt.Errorf("delete team: %w", err)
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
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return fmt.Errorf("record disband team audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit disband team tx: %w", err)
	}
	return nil
}

func (r *Repository) ReviewTeam(ctx context.Context, fest *fests.Fest, ev *Event, teamID, reviewerID, status string, rejectionReason *string) (*Team, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin review team tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var t Team
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, name, join_code, leader_id, status, rejection_reason, reviewed_by, reviewed_at, created_at, updated_at
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, ev.ID).Scan(
		&t.ID, &t.EventID, &t.Name, &t.JoinCode, &t.LeaderID, &t.Status,
		&t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, fmt.Errorf("lock team for review: %w", err)
	}

	if status == TeamStatusApproved {
		var memberCount int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, t.ID).Scan(&memberCount); err != nil {
			return nil, fmt.Errorf("count team members for approval: %w", err)
		}
		if memberCount < ev.MinTeamSize || memberCount > ev.MaxTeamSize {
			return nil, ErrTeamSizeOutOfBounds
		}
	}

	now := time.Now().UTC()
	var (
		revBy *string
		revAt *time.Time
		rej   *string
	)
	if status != TeamStatusPending {
		revBy = &reviewerID
		revAt = &now
	}
	if status == TeamStatusRejected && rejectionReason != nil {
		if trimmed := strings.TrimSpace(*rejectionReason); trimmed != "" {
			rej = &trimmed
		}
	}

	if err := tx.QueryRow(ctx, `
		UPDATE event_teams
		SET status = $2,
		    rejection_reason = $3,
		    reviewed_by = $4,
		    reviewed_at = $5,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING status, rejection_reason, reviewed_by, reviewed_at, updated_at
	`, t.ID, status, rej, revBy, revAt).Scan(&t.Status, &t.RejectionReason, &t.ReviewedBy, &t.ReviewedAt, &t.UpdatedAt); err != nil {
		return nil, fmt.Errorf("update team review status: %w", err)
	}

	if err := hydrateTeamMembersTx(ctx, tx, &t); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		reasonStr := ""
		if rej != nil {
			reasonStr = *rej
		}
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamReviewed,
			pkgAudit.TargetFestTeam,
			t.ID,
			fmt.Sprintf("Set team %s status to %s in event %s", t.Name, t.Status, ev.Name),
			pkgAudit.FestTeamMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, TeamID: t.ID, TeamName: t.Name, Status: t.Status, Reason: reasonStr},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record team review audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit review team tx: %w", err)
	}
	return &t, nil
}

func lockAndCheckSingleTeamTx(ctx context.Context, tx pgx.Tx, eventID, userID string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('event_team_user:' || $1 || ':' || $2))`, eventID, userID); err != nil {
		return fmt.Errorf("acquire user-event team lock: %w", err)
	}
	var inActiveTeam bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM event_team_members tm
			JOIN event_teams t ON t.id = tm.team_id
			WHERE tm.event_id = $1
			  AND tm.user_id = $2
			  AND t.status <> 'rejected'
		)
	`, eventID, userID).Scan(&inActiveTeam)
	if err != nil {
		return fmt.Errorf("check existing team membership: %w", err)
	}
	if inActiveTeam {
		return ErrMultipleTeamsBlocked
	}
	return nil
}

func hydrateTeamMembersTx(ctx context.Context, tx pgx.Tx, t *Team) error {
	rows, err := tx.Query(ctx, `
		SELECT tm.user_id, u.email, u.name, tm.joined_at
		FROM event_team_members tm
		JOIN users u ON u.id = tm.user_id
		WHERE tm.team_id = $1
		ORDER BY (tm.user_id = $2) DESC, tm.joined_at ASC
	`, t.ID, t.LeaderID)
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
		m.IsLeader = m.UserID == t.LeaderID
		t.Members = append(t.Members, m)
	}
	return rows.Err()
}
