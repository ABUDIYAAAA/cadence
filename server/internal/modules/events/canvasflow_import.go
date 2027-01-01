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
// It locks the event row FOR UPDATE to keep capacity checks atomic under concurrency.
func (r *Repository) UpsertSoloRegistrationFromImport(ctx context.Context, festID, eventID string, userID *string, email, status, registeredBy string) error {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return errors.New("email is required")
	}
	if status != "confirmed" && status != "waitlisted" {
		status = "confirmed"
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin solo registration import tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var maxCapacity *int
	if err := tx.QueryRow(ctx, `
		SELECT max_capacity
		FROM events
		WHERE fest_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, festID, eventID).Scan(&maxCapacity); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEventNotFound
		}
		return fmt.Errorf("lock event for import: %w", err)
	}

	var existing bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM event_registrations
			WHERE event_id = $1::uuid
			  AND (
			      ($2::uuid IS NOT NULL AND user_id = $2::uuid)
			      OR LOWER(participant_email) = $3
			  )
			  AND status IN ('confirmed', 'waitlisted', 'pending_approval')
		)
	`, eventID, userID, normEmail).Scan(&existing); err != nil {
		return fmt.Errorf("check existing registration for import: %w", err)
	}
	if existing {
		return nil
	}

	if status == "confirmed" && maxCapacity != nil {
		var confirmed int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM event_registrations
			WHERE event_id = $1::uuid AND status = 'confirmed'
		`, eventID).Scan(&confirmed); err != nil {
			return fmt.Errorf("count confirmed registrations for import: %w", err)
		}
		if confirmed >= *maxCapacity {
			status = "waitlisted"
		}
	}

	var regBy *string
	if strings.TrimSpace(registeredBy) != "" {
		rb := strings.TrimSpace(registeredBy)
		regBy = &rb
	} else if userID != nil && strings.TrimSpace(*userID) != "" {
		regBy = userID
	}
	if regBy == nil {
		return errors.New("registered_by is required for solo registration import")
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO event_registrations (event_id, user_id, participant_email, status, registered_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid)
	`, eventID, userID, normEmail, status, regBy)
	if err != nil {
		return fmt.Errorf("insert solo registration from import: %w", err)
	}
	return tx.Commit(ctx)
}
