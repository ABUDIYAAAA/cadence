package events

import (
	"context"
	"fmt"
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
