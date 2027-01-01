package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestP2011_EventPostApprovalTamperingAndDowngradeBlocked(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	now := time.Now().UTC()

	var ownerID, eventOrgID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'owner-p2011@example.com', 'Owner')
		RETURNING id::text
	`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'evtorg-p2011@example.com', 'Event Org')
		RETURNING id::text
	`).Scan(&eventOrgID); err != nil {
		t.Fatalf("seed event organiser: %v", err)
	}

	var festID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('fest-p2011', 'Fest P2011', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festID); err != nil {
		t.Fatalf("seed fest: %v", err)
	}

	// eventOrgID is a fest member with NO fest.events.update permission, assigned only as event_organiser.
	var memberID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_members (fest_id, user_id, email)
		VALUES ($1::uuid, $2::uuid, 'evtorg-p2011@example.com')
		RETURNING id::text
	`, festID, eventOrgID).Scan(&memberID); err != nil {
		t.Fatalf("seed member: %v", err)
	}

	var draftID, publishedID, archivedID string
	for _, ev := range []struct {
		slug   string
		status string
		dst    *string
	}{
		{"draft-evt", events.StatusDraft, &draftID},
		{"pub-evt", events.StatusPublished, &publishedID},
		{"arch-evt", events.StatusArchived, &archivedID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, $2, $2, $3, 'restricted', 'solo', $4, $5, $6::uuid)
			RETURNING id::text
		`, festID, ev.slug, ev.status, now.Add(2*time.Hour), now.Add(4*time.Hour), ownerID).Scan(ev.dst); err != nil {
			t.Fatalf("seed event %s: %v", ev.slug, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO event_organisers (event_id, member_id)
			VALUES ($1::uuid, $2::uuid)
		`, *ev.dst, memberID); err != nil {
			t.Fatalf("assign event organiser for %s: %v", ev.slug, err)
		}
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(pool, nil, nil)
	eventsSvc := events.NewService(eventsRepo, festsSvc, nil)

	pubVis := events.VisibilityPublic
	archStatus := events.StatusArchived
	draftStatus := events.StatusDraft
	newName := "Tampered Name"

	t.Run("event-only organiser cannot tamper with published event visibility or content", func(t *testing.T) {
		_, err := eventsSvc.UpdateEvent(ctx, "fest-p2011", "pub-evt", eventOrgID, events.UpdateEventRequest{
			Visibility: &pubVis,
			Name:       &newName,
		})
		if !errors.Is(err, events.ErrForbidden) {
			t.Fatalf("expected ErrForbidden tampering with published event, got %v", err)
		}
	})

	t.Run("event-only organiser cannot downgrade published event via RequestEventPublish", func(t *testing.T) {
		_, err := eventsRepo.RequestEventPublish(ctx, festID, publishedID, eventOrgID, false)
		if !errors.Is(err, events.ErrForbidden) {
			t.Fatalf("expected ErrForbidden downgrading published event, got %v", err)
		}
	})

	t.Run("event-only organiser cannot unarchive or edit archived event", func(t *testing.T) {
		_, err := eventsSvc.UpdateEvent(ctx, "fest-p2011", "arch-evt", eventOrgID, events.UpdateEventRequest{
			Status: &draftStatus,
		})
		if !errors.Is(err, events.ErrForbidden) {
			t.Fatalf("expected ErrForbidden editing archived event, got %v", err)
		}
	})

	t.Run("event-only organiser cannot archive a draft event", func(t *testing.T) {
		_, err := eventsSvc.UpdateEvent(ctx, "fest-p2011", "draft-evt", eventOrgID, events.UpdateEventRequest{
			Status: &archStatus,
		})
		if !errors.Is(err, events.ErrForbidden) {
			t.Fatalf("expected ErrForbidden archiving draft event, got %v", err)
		}
	})

	t.Run("event-only organiser can submit draft event for approval", func(t *testing.T) {
		status, err := eventsRepo.RequestEventPublish(ctx, festID, draftID, eventOrgID, false)
		if err != nil {
			t.Fatalf("expected RequestEventPublish on draft event to succeed, got %v", err)
		}
		if status != events.StatusPendingApproval {
			t.Fatalf("expected status %q, got %q", events.StatusPendingApproval, status)
		}
	})

	t.Run("fest owner can edit published event", func(t *testing.T) {
		updated, err := eventsSvc.UpdateEvent(ctx, "fest-p2011", "pub-evt", ownerID, events.UpdateEventRequest{
			Name: &newName,
		})
		if err != nil {
			t.Fatalf("expected owner to edit published event, got %v", err)
		}
		if updated.Name != newName {
			t.Fatalf("expected name %q, got %q", newName, updated.Name)
		}
	})
}
