package events

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// EventCapacityInfo is a narrow read seam used by CanvasFlow event imports to enforce
// solo capacity and trigger organiser waitlist selection before mutating registrations.
type EventCapacityInfo struct {
	EventID           string
	EventSlug         string
	ParticipationMode string
	MaxCapacity       *int
	ConfirmedCount    int
}

func (r *Repository) GetEventCapacityInfo(ctx context.Context, festID, eventID string) (*EventCapacityInfo, error) {
	var info EventCapacityInfo
	err := r.db.QueryRow(ctx, `
		SELECT e.id::text, e.slug, e.participation_mode, e.max_capacity,
		       (SELECT COUNT(*)::int FROM event_registrations er WHERE er.event_id = e.id AND er.status = 'confirmed')
		FROM events e
		WHERE e.fest_id = $1::uuid AND e.id = $2::uuid
	`, festID, eventID).Scan(
		&info.EventID, &info.EventSlug, &info.ParticipationMode, &info.MaxCapacity, &info.ConfirmedCount,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, fmt.Errorf("get event capacity info: %w", err)
	}
	return &info, nil
}

// UpsertSoloRegistrationFromImport creates (or leaves existing) a solo event registration with
// explicit status ('confirmed' or 'waitlisted') for an imported CanvasFlow response.
func (r *Repository) UpsertSoloRegistrationFromImport(ctx context.Context, festID, eventID string, userID *string, email, status string) error {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return errors.New("email is required")
	}
	belongs, err := r.EventBelongsToFest(ctx, festID, eventID)
	if err != nil {
		return err
	}
	if !belongs {
		return ErrEventNotFound
	}
	if status != "confirmed" && status != "waitlisted" {
		status = "confirmed"
	}

	var existing bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM event_registrations
			WHERE event_id = $1::uuid
			  AND (
			      ($2::uuid IS NOT NULL AND user_id = $2::uuid)
			      OR LOWER(email) = $3
			  )
			  AND status IN ('confirmed', 'waitlisted', 'pending_review')
		)
	`, eventID, userID, normEmail).Scan(&existing); err != nil {
		return fmt.Errorf("check existing registration for import: %w", err)
	}
	if existing {
		return nil
	}

	_, err = r.db.Exec(ctx, `
		INSERT INTO event_registrations (event_id, user_id, email, status)
		VALUES ($1::uuid, $2::uuid, $3, $4)
	`, eventID, userID, normEmail, status)
	if err != nil {
		return fmt.Errorf("insert solo registration from import: %w", err)
	}
	return nil
}
