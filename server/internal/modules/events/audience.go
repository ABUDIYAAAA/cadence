package events

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// IsUserMemberOfEventFest reports whether userID is a member of the fest that owns eventID.
func (r *Repository) IsUserMemberOfEventFest(ctx context.Context, eventID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM events e
			JOIN fest_members fm ON fm.fest_id = e.fest_id
			WHERE e.id = $1::uuid AND fm.user_id = $2::uuid
		)
	`, eventID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check user membership for event fest: %w", err)
	}
	return ok, nil
}

// GetEventViewerLookup resolves the fest slug, event slug, and viewer email needed
// to evaluate full event viewer visibility for an event ID and user ID.
func (r *Repository) GetEventViewerLookup(ctx context.Context, eventID, userID string) (festSlug, eventSlug, userEmail string, found bool, err error) {
	err = r.db.QueryRow(ctx, `
		SELECT f.slug, e.slug, COALESCE(u.email, '')
		FROM events e
		JOIN fests f ON f.id = e.fest_id
		LEFT JOIN users u ON u.id = $2::uuid
		WHERE e.id = $1::uuid
	`, eventID, userID).Scan(&festSlug, &eventSlug, &userEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", "", false, nil
		}
		return "", "", "", false, fmt.Errorf("lookup event viewer info: %w", err)
	}
	return festSlug, eventSlug, userEmail, true, nil
}

// TeamRoster is the narrow team + member user IDs snapshot owned by events.
type TeamRoster struct {
	TeamID        string
	TeamName      string
	MemberUserIDs []string
}

// ConfirmedEntrySnapshot represents a confirmed team or solo registration for downstream modules (e.g. judging).
type ConfirmedEntrySnapshot struct {
	TeamID       *string
	TeamName     string
	UserID       *string
	UserName     string
	UserEmail    string
	LeaderEmail  string
	MemberEmails []string
}

// TeamContactSnapshot is the narrow member contact view for event teams.
type TeamContactSnapshot struct {
	UserID   string
	Name     string
	Email    string
	IsLeader bool
}

// FindUserTeamRoster returns the team ID, name, and member user IDs for userID's team in eventID.
func (r *Repository) FindUserTeamRoster(ctx context.Context, festID, eventID, userID string) (teamID, teamName string, memberUserIDs []string, found bool, err error) {
	err = r.db.QueryRow(ctx, `
		SELECT t.id::text, t.name
		FROM event_teams t
		JOIN events e ON e.id = t.event_id AND e.fest_id = $3::uuid
		JOIN event_team_members tm ON tm.team_id = t.id
		WHERE t.event_id = $1::uuid AND tm.user_id = $2::uuid AND t.leader_id = $2::uuid
		  AND EXISTS (
		      SELECT 1 FROM event_registrations r
		      WHERE r.event_id = t.event_id AND r.team_id = t.id AND r.status = 'confirmed'
		  )
		LIMIT 1
	`, eventID, userID, festID).Scan(&teamID, &teamName)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return "", "", nil, false, nil
		}
		return "", "", nil, false, fmt.Errorf("find user team roster: %w", err)
	}

	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT user_id::text FROM event_team_members
		WHERE team_id = $1::uuid AND user_id IS NOT NULL
	`, teamID)
	if err != nil {
		return "", "", nil, false, fmt.Errorf("list team roster members: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return "", "", nil, false, err
		}
		if uid != "" {
			memberUserIDs = append(memberUserIDs, uid)
		}
	}
	return teamID, teamName, memberUserIDs, true, rows.Err()
}

// ListEventTeamRosters returns all teams and their member user IDs for eventID.
// IsUserMemberOfTeam reports whether userID is a member of teamID inside festID
// (and inside *eventID when specified).
func (r *Repository) IsUserMemberOfTeam(ctx context.Context, festID string, eventID *string, teamID, userID string) (bool, error) {
	var exists bool
	if eventID != nil && strings.TrimSpace(*eventID) != "" {
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM event_teams t
				JOIN events e ON e.id = t.event_id AND e.fest_id = $1::uuid
				JOIN event_team_members tm ON tm.team_id = t.id
				WHERE t.id = $2::uuid AND t.event_id = $3::uuid AND tm.user_id = $4::uuid
			)
		`, festID, teamID, strings.TrimSpace(*eventID), userID).Scan(&exists)
		if err != nil {
			return false, fmt.Errorf("check user team membership: %w", err)
		}
		return exists, nil
	}
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM event_teams t
			JOIN events e ON e.id = t.event_id AND e.fest_id = $1::uuid
			JOIN event_team_members tm ON tm.team_id = t.id
			WHERE t.id = $2::uuid AND tm.user_id = $3::uuid
		)
	`, festID, teamID, userID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check user team membership: %w", err)
	}
	return exists, nil
}

func (r *Repository) ListEventTeamRosters(ctx context.Context, festID, eventID string) ([]TeamRoster, error) {
	rows, err := r.db.Query(ctx, `
		SELECT t.id::text, t.name,
		       COALESCE(ARRAY_AGG(DISTINCT tm.user_id::text) FILTER (WHERE tm.user_id IS NOT NULL), '{}'::text[])
		FROM event_teams t
		JOIN events e ON e.id = t.event_id AND e.fest_id = $2::uuid
		LEFT JOIN event_team_members tm ON tm.team_id = t.id
		WHERE t.event_id = $1::uuid
		GROUP BY t.id, t.name
		ORDER BY t.name ASC
	`, eventID, festID)
	if err != nil {
		return nil, fmt.Errorf("list event team rosters: %w", err)
	}
	defer rows.Close()

	out := make([]TeamRoster, 0)
	for rows.Next() {
		var tr TeamRoster
		if err := rows.Scan(&tr.TeamID, &tr.TeamName, &tr.MemberUserIDs); err != nil {
			return nil, err
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

// ListConfirmedEntrySnapshots returns confirmed team or solo entries for downstream modules (e.g. judging).
func (r *Repository) ListConfirmedEntrySnapshots(ctx context.Context, eventID, participationMode string) ([]ConfirmedEntrySnapshot, error) {
	if participationMode == "team" {
		rows, err := r.db.Query(ctx, `
			SELECT t.id::text, t.name,
			       COALESCE(lu.email, '') AS leader_email,
			       COALESCE(
			           ARRAY_AGG(DISTINCT LOWER(u.email)) FILTER (WHERE u.email IS NOT NULL),
			           '{}'::text[]
			       ) AS member_emails
			FROM event_registrations er
			JOIN event_teams t ON t.id = er.team_id
			LEFT JOIN users lu ON lu.id = t.leader_id
			LEFT JOIN event_team_members tm ON tm.team_id = t.id
			LEFT JOIN users u ON u.id = tm.user_id
			WHERE er.event_id = $1::uuid
			  AND er.status = 'confirmed'
			  AND er.team_id IS NOT NULL
			GROUP BY t.id, t.name, lu.email
			ORDER BY t.created_at ASC, t.name ASC
		`, eventID)
		if err != nil {
			return nil, fmt.Errorf("list confirmed team snapshots: %w", err)
		}
		defer rows.Close()

		out := make([]ConfirmedEntrySnapshot, 0)
		for rows.Next() {
			var tid, tname, leaderEmail string
			var memberEmails []string
			if err := rows.Scan(&tid, &tname, &leaderEmail, &memberEmails); err != nil {
				return nil, err
			}
			tidCopy := tid
			out = append(out, ConfirmedEntrySnapshot{
				TeamID:       &tidCopy,
				TeamName:     tname,
				LeaderEmail:  leaderEmail,
				MemberEmails: memberEmails,
			})
		}
		return out, rows.Err()
	}

	rows, err := r.db.Query(ctx, `
		SELECT er.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, '')
		FROM event_registrations er
		JOIN users u ON u.id = er.user_id
		WHERE er.event_id = $1::uuid
		  AND er.status = 'confirmed'
		  AND er.user_id IS NOT NULL
		ORDER BY er.created_at ASC, u.email ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list confirmed solo snapshots: %w", err)
	}
	defer rows.Close()

	out := make([]ConfirmedEntrySnapshot, 0)
	for rows.Next() {
		var uid, uname, uemail string
		if err := rows.Scan(&uid, &uname, &uemail); err != nil {
			return nil, err
		}
		uidCopy := uid
		out = append(out, ConfirmedEntrySnapshot{
			UserID:       &uidCopy,
			UserName:     uname,
			UserEmail:    uemail,
			MemberEmails: []string{uemail},
		})
	}
	return out, rows.Err()
}

// ListTeamContactSnapshots returns member names & emails grouped by team ID for eventID.
func (r *Repository) ListTeamContactSnapshots(ctx context.Context, eventID string) (map[string][]TeamContactSnapshot, error) {
	rows, err := r.db.Query(ctx, `
		SELECT tm.team_id::text, tm.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       (t.leader_id = tm.user_id) AS is_leader
		FROM event_team_members tm
		JOIN event_teams t ON t.id = tm.team_id
		JOIN users u ON u.id = tm.user_id
		WHERE t.event_id = $1::uuid
		ORDER BY (t.leader_id = tm.user_id) DESC, u.name ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list team contact snapshots: %w", err)
	}
	defer rows.Close()

	out := make(map[string][]TeamContactSnapshot)
	for rows.Next() {
		var tid string
		var c TeamContactSnapshot
		if err := rows.Scan(&tid, &c.UserID, &c.Name, &c.Email, &c.IsLeader); err != nil {
			return nil, err
		}
		out[tid] = append(out[tid], c)
	}
	return out, rows.Err()
}

// ListUserTeamIDs returns the set of team IDs userID belongs to in eventID.
func (r *Repository) ListUserTeamIDs(ctx context.Context, eventID, userID string) (map[string]bool, error) {
	rows, err := r.db.Query(ctx, `
		SELECT tm.team_id::text
		FROM event_team_members tm
		JOIN event_teams t ON t.id = tm.team_id
		WHERE t.event_id = $1::uuid AND tm.user_id = $2::uuid
	`, eventID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]bool)
	for rows.Next() {
		var tid string
		if err := rows.Scan(&tid); err != nil {
			return nil, err
		}
		out[tid] = true
	}
	return out, rows.Err()
}

// IsUserInEvent reports whether userID is a confirmed participant, team member, organiser, or POC of eventID.
func (r *Repository) IsUserInEvent(ctx context.Context, festID, eventID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM event_registrations er
			WHERE er.event_id = $1::uuid
			  AND er.status = 'confirmed'
			  AND (
			      er.user_id = $3::uuid
			      OR EXISTS (
			          SELECT 1 FROM event_team_members tm
			          WHERE tm.team_id = er.team_id AND tm.user_id = $3::uuid
			      )
			  )
		) OR EXISTS (
			SELECT 1 FROM event_organisers eo
			JOIN fest_members fm ON fm.id = eo.member_id
			WHERE eo.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id = $3::uuid
		) OR EXISTS (
			SELECT 1 FROM event_pocs ep
			JOIN fest_members fm ON fm.id = ep.member_id
			WHERE ep.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id = $3::uuid
		)
	`, eventID, festID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check user in event: %w", err)
	}
	return ok, nil
}

// IsConfirmedParticipant reports whether userID is a confirmed solo or team participant of eventID.
func (r *Repository) IsConfirmedParticipant(ctx context.Context, eventID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM event_registrations er
			WHERE er.event_id = $1::uuid
			  AND er.status = 'confirmed'
			  AND (
			      er.user_id = $2::uuid
			      OR EXISTS (
			          SELECT 1 FROM event_team_members tm
			          WHERE tm.team_id = er.team_id AND tm.user_id = $2::uuid
			      )
			  )
		)
	`, eventID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check confirmed event participant: %w", err)
	}
	return ok, nil
}

// ListEventAudienceUserIDs returns all confirmed participants, team members, organisers, and POCs of eventID.
func (r *Repository) ListEventAudienceUserIDs(ctx context.Context, festID, eventID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT er.user_id::text
		FROM event_registrations er
		WHERE er.event_id = $1::uuid AND er.status = 'confirmed' AND er.user_id IS NOT NULL
		UNION
		SELECT tm.user_id::text
		FROM event_registrations er
		JOIN event_team_members tm ON tm.team_id = er.team_id
		WHERE er.event_id = $1::uuid AND er.status = 'confirmed' AND tm.user_id IS NOT NULL
		UNION
		SELECT fm.user_id::text
		FROM event_organisers eo
		JOIN fest_members fm ON fm.id = eo.member_id
		WHERE eo.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id IS NOT NULL
		UNION
		SELECT fm.user_id::text
		FROM event_pocs ep
		JOIN fest_members fm ON fm.id = ep.member_id
		WHERE ep.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id IS NOT NULL
	`, eventID, festID)
	if err != nil {
		return nil, fmt.Errorf("list event audience user ids: %w", err)
	}
	defer rows.Close()

	return scanUserIDs(rows, "event audience")
}

// ListConfirmedParticipantUserIDs returns all confirmed solo and team participant user IDs for eventID.
func (r *Repository) ListConfirmedParticipantUserIDs(ctx context.Context, eventID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT er.user_id::text
		FROM event_registrations er
		WHERE er.event_id = $1::uuid AND er.status = 'confirmed' AND er.user_id IS NOT NULL
		UNION
		SELECT tm.user_id::text
		FROM event_registrations er
		JOIN event_team_members tm ON tm.team_id = er.team_id
		WHERE er.event_id = $1::uuid AND er.status = 'confirmed' AND tm.user_id IS NOT NULL
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list confirmed event participant user ids: %w", err)
	}
	defer rows.Close()

	return scanUserIDs(rows, "confirmed event participants")
}

// ListEventOrganiserUserIDs returns all claimed user IDs of organisers assigned to eventID.
func (r *Repository) ListEventOrganiserUserIDs(ctx context.Context, festID, eventID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT fm.user_id::text
		FROM event_organisers eo
		JOIN fest_members fm ON fm.id = eo.member_id
		WHERE eo.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id IS NOT NULL
	`, eventID, festID)
	if err != nil {
		return nil, fmt.Errorf("list event organiser user ids: %w", err)
	}
	defer rows.Close()

	return scanUserIDs(rows, "event organisers")
}

func scanUserIDs(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}, label string) ([]string, error) {
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan %s user id: %w", label, err)
		}
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}
