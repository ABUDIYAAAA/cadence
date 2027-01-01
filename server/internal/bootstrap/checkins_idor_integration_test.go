package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestP2004_UpdateGateRejectsCrossFestLinks(t *testing.T) {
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

	var ownerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'owner-p2004@example.com', 'Owner')
		RETURNING id::text
	`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	var festAID, festBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('fest-a-p2004', 'Fest A', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festAID); err != nil {
		t.Fatalf("seed fest A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('fest-b-p2004', 'Fest B', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festBID); err != nil {
		t.Fatalf("seed fest B: %v", err)
	}

	var eventAID, eventBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'evt-a', 'Event A', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festAID, now, now.Add(2*time.Hour), ownerID).Scan(&eventAID); err != nil {
		t.Fatalf("seed event A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'evt-b', 'Event B', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festBID, now, now.Add(2*time.Hour), ownerID).Scan(&eventBID); err != nil {
		t.Fatalf("seed event B: %v", err)
	}

	var timelineAID, timelineBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_timeline_items (event_id, title, start_time)
		VALUES ($1::uuid, 'Step A', $2)
		RETURNING id::text
	`, eventAID, now).Scan(&timelineAID); err != nil {
		t.Fatalf("seed timeline A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_timeline_items (event_id, title, start_time)
		VALUES ($1::uuid, 'Step B', $2)
		RETURNING id::text
	`, eventBID, now).Scan(&timelineBID); err != nil {
		t.Fatalf("seed timeline B: %v", err)
	}

	var taskAID, taskBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_tasks (fest_id, title, created_by)
		VALUES ($1::uuid, 'Task A', $2::uuid)
		RETURNING id::text
	`, festAID, ownerID).Scan(&taskAID); err != nil {
		t.Fatalf("seed task A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_tasks (fest_id, title, created_by)
		VALUES ($1::uuid, 'Task B', $2::uuid)
		RETURNING id::text
	`, festBID, ownerID).Scan(&taskBID); err != nil {
		t.Fatalf("seed task B: %v", err)
	}

	var gateAID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO checkin_gates (fest_id, name, created_by)
		VALUES ($1::uuid, 'Main Gate A', $2::uuid)
		RETURNING id::text
	`, festAID, ownerID).Scan(&gateAID); err != nil {
		t.Fatalf("seed gate A: %v", err)
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	checkinsRepo := checkins.NewRepository(pool)
	checkinsSvc := checkins.NewService(checkinsRepo, festsSvc, checkins.NewTicketSigner("test-secret-key-32-bytes-minimum!"))

	t.Run("rejects cross-fest timeline_item_id", func(t *testing.T) {
		_, err := checkinsSvc.UpdateGate(ctx, "fest-a-p2004", gateAID, ownerID, checkins.UpdateGateRequest{
			TimelineItemID: &timelineBID,
		})
		if !errors.Is(err, checkins.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for cross-fest timeline_item_id, got %v", err)
		}
	})

	t.Run("rejects cross-fest task_id", func(t *testing.T) {
		_, err := checkinsSvc.UpdateGate(ctx, "fest-a-p2004", gateAID, ownerID, checkins.UpdateGateRequest{
			TaskID: &taskBID,
		})
		if !errors.Is(err, checkins.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for cross-fest task_id, got %v", err)
		}
	})

	t.Run("allows same-fest timeline_item_id and task_id", func(t *testing.T) {
		updated, err := checkinsSvc.UpdateGate(ctx, "fest-a-p2004", gateAID, ownerID, checkins.UpdateGateRequest{
			TimelineItemID: &timelineAID,
			TaskID:         &taskAID,
		})
		if err != nil {
			t.Fatalf("expected same-fest link update to succeed, got %v", err)
		}
		if updated.TimelineItemID == nil || *updated.TimelineItemID != timelineAID {
			t.Fatalf("expected timeline_item_id=%s, got %v", timelineAID, updated.TimelineItemID)
		}
		if updated.TaskID == nil || *updated.TaskID != taskAID {
			t.Fatalf("expected task_id=%s, got %v", taskAID, updated.TaskID)
		}
	})
}
