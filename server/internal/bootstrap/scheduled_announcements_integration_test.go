package bootstrap_test

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/worker"
)

func TestScheduledAnnouncementsWorker_ApprovalRule(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)

	var ownerID, partID string
	for _, u := range []struct {
		email string
		dst   *string
	}{
		{"sched-owner@example.com", &ownerID},
		{"sched-part@example.com", &partID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'Sched User')
			RETURNING id::text
		`, u.email).Scan(u.dst); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	slug := "sched-test-fest"
	fest, err := festsSvc.CreateFest(ctx, ownerID, "sched-owner@example.com", fests.CreateFestRequest{
		Name: "Sched Test Fest",
		Slug: &slug,
	})
	if err != nil {
		t.Fatalf("create fest: %v", err)
	}
	partGroupID, err := festsRepo.GetSystemGroupID(ctx, fest.ID, fests.SystemGroupParticipant)
	if err != nil {
		t.Fatalf("get participant group: %v", err)
	}
	partName := "Sched Participant"
	if _, err := festsSvc.AddMember(ctx, slug, ownerID, fests.AddMemberRequest{
		Email:    "sched-part@example.com",
		Name:     &partName,
		GroupIDs: []string{partGroupID},
	}); err != nil {
		t.Fatalf("add participant: %v", err)
	}

	now := time.Now().UTC()
	past := now.Add(-1 * time.Minute)
	future := now.Add(1 * time.Hour)

	var evID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'sched-ev', 'Sched Event', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, fest.ID, now, now.Add(2*time.Hour), ownerID).Scan(&evID); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	// Seed 4 announcements:
	// 1. Fest announcement due, created by owner -> auto-publishes
	// 2. Fest announcement due, created by participant (below organiser) -> routes to pending_approval
	// 3. Fest announcement future, created by owner -> stays draft
	// 4. Event announcement due, created by owner -> auto-publishes
	var ownerFestAnnID, partFestAnnID, futureFestAnnID, ownerEvAnnID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_announcements (fest_id, title, body, category, status, created_by, publish_at)
		VALUES ($1::uuid, 'Owner Due', 'Body', 'general', 'draft', $2::uuid, $3)
		RETURNING id::text
	`, fest.ID, ownerID, past).Scan(&ownerFestAnnID); err != nil {
		t.Fatalf("seed owner fest ann: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_announcements (fest_id, title, body, category, status, created_by, publish_at)
		VALUES ($1::uuid, 'Participant Due', 'Body', 'general', 'draft', $2::uuid, $3)
		RETURNING id::text
	`, fest.ID, partID, past).Scan(&partFestAnnID); err != nil {
		t.Fatalf("seed part fest ann: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_announcements (fest_id, title, body, category, status, created_by, publish_at)
		VALUES ($1::uuid, 'Owner Future', 'Body', 'general', 'draft', $2::uuid, $3)
		RETURNING id::text
	`, fest.ID, ownerID, future).Scan(&futureFestAnnID); err != nil {
		t.Fatalf("seed future fest ann: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_announcements (fest_id, event_id, title, body, category, status, created_by, publish_at)
		VALUES ($1::uuid, $2::uuid, 'Event Owner Due', 'Body', 'general', 'draft', $3::uuid, $4)
		RETURNING id::text
	`, fest.ID, evID, ownerID, past).Scan(&ownerEvAnnID); err != nil {
		t.Fatalf("seed owner event ann: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	w := worker.NewScheduledAnnouncementsWorker(pool, time.Minute, logger)
	var festNotified, evNotified int
	w.WithOnFestPublished(func(_ context.Context, _ worker.PublishedAnnouncement) { festNotified++ }).
		WithOnEventPublished(func(_ context.Context, _ worker.PublishedAnnouncement) { evNotified++ })

	res, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce failed: %v", err)
	}
	if res.FestPublished != 1 || res.FestToApproval != 1 || res.EventPublished != 1 || res.EventToApproval != 0 {
		t.Fatalf("unexpected worker result: %+v", res)
	}
	if festNotified != 1 || evNotified != 1 {
		t.Fatalf("expected 1 fest and 1 event notification callback, got fest=%d ev=%d", festNotified, evNotified)
	}

	assertStatus := func(table, id, want string) {
		t.Helper()
		var got string
		if err := pool.QueryRow(ctx, `SELECT status FROM `+table+` WHERE id = $1::uuid`, id).Scan(&got); err != nil {
			t.Fatalf("check %s status: %v", id, err)
		}
		if got != want {
			t.Fatalf("%s (%s): got status %q, want %q", table, id, got, want)
		}
	}
	assertStatus("fest_announcements", ownerFestAnnID, "published")
	assertStatus("fest_announcements", partFestAnnID, "pending_approval")
	assertStatus("fest_announcements", futureFestAnnID, "draft")
	assertStatus("event_announcements", ownerEvAnnID, "published")
}
