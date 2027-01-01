package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/outbox"
)

func TestSYSCRIT01_FestLifecycleOwnerOnlyEndpoints(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	var ownerID, orgID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'owner-lc@example.com', 'Owner') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'org-lc@example.com', 'Organiser') RETURNING id::text`).Scan(&orgID); err != nil {
		t.Fatal(err)
	}

	outboxWriter := outbox.NewWriter(pool)
	auditor := audit.NewOutboxRecorder(outboxWriter)
	festsRepo := fests.NewRepository(pool, outboxWriter, auditor)
	festsSvc := fests.NewService(festsRepo, nil)

	now := time.Now().UTC()
	end := now.Add(48 * time.Hour)

	s1, s2, s3 := "fest-one-lc", "fest-two-lc", "fest-three-lc"
	f1, err := festsSvc.CreateFest(ctx, ownerID, "owner-lc@example.com", fests.CreateFestRequest{
		Name: "Fest One", Slug: &s1, StartDate: &now, EndDate: &end,
	})
	if err != nil {
		t.Fatalf("create f1: %v", err)
	}
	f2, err := festsSvc.CreateFest(ctx, ownerID, "owner-lc@example.com", fests.CreateFestRequest{
		Name: "Fest Two", Slug: &s2, StartDate: &now, EndDate: &end,
	})
	if err != nil {
		t.Fatalf("create f2: %v", err)
	}
	f3, err := festsSvc.CreateFest(ctx, ownerID, "owner-lc@example.com", fests.CreateFestRequest{
		Name: "Fest Three", Slug: &s3, StartDate: &now, EndDate: &end,
	})
	if err != nil {
		t.Fatalf("create f3: %v", err)
	}

	// Add orgID as organiser (with fest.update) on f1.
	var memID, orgGroupID string
	if err := pool.QueryRow(ctx, `INSERT INTO fest_members (fest_id, user_id, email) VALUES ($1::uuid, $2::uuid, 'org-lc@example.com') RETURNING id::text`, f1.ID, orgID).Scan(&memID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM fest_permission_groups WHERE fest_id = $1::uuid AND name = 'organiser'`, f1.ID).Scan(&orgGroupID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1::uuid, $2::uuid)`, memID, orgGroupID); err != nil {
		t.Fatal(err)
	}

	t.Run("non-owner organiser cannot activate, archive, or restore", func(t *testing.T) {
		if _, err := festsSvc.ActivateFest(ctx, f1.Slug, orgID); !errors.Is(err, fests.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for organiser ActivateFest, got %v", err)
		}
		if _, err := festsSvc.ArchiveFest(ctx, f1.Slug, orgID); !errors.Is(err, fests.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for organiser ArchiveFest, got %v", err)
		}
		if _, err := festsSvc.RestoreFest(ctx, f1.Slug, orgID); !errors.Is(err, fests.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for organiser RestoreFest, got %v", err)
		}
	})

	t.Run("owner lifecycle transitions and invalid transitions", func(t *testing.T) {
		if _, err := festsSvc.ArchiveFest(ctx, f1.Slug, ownerID); !errors.Is(err, fests.ErrInvalidStatusTransition) {
			t.Fatalf("expected ErrInvalidStatusTransition archiving draft, got %v", err)
		}
		act, err := festsSvc.ActivateFest(ctx, f1.Slug, ownerID)
		if err != nil || act.Status != fests.StatusActive {
			t.Fatalf("expected f1 active, got status=%v err=%v", act, err)
		}
		if _, err := festsSvc.ActivateFest(ctx, f1.Slug, ownerID); !errors.Is(err, fests.ErrInvalidStatusTransition) {
			t.Fatalf("expected ErrInvalidStatusTransition re-activating active fest, got %v", err)
		}
		arch, err := festsSvc.ArchiveFest(ctx, f1.Slug, ownerID)
		if err != nil || arch.Status != fests.StatusArchived {
			t.Fatalf("expected f1 archived, got status=%v err=%v", arch, err)
		}
		rest, err := festsSvc.RestoreFest(ctx, f1.Slug, ownerID)
		if err != nil || rest.Status != fests.StatusActive {
			t.Fatalf("expected f1 restored to active, got status=%v err=%v", rest, err)
		}
	})

	t.Run("enforces trg_fests_max_two_active on 3rd activation", func(t *testing.T) {
		if _, err := festsSvc.ActivateFest(ctx, f2.Slug, ownerID); err != nil {
			t.Fatalf("expected f2 activation to succeed, got %v", err)
		}
		if _, err := festsSvc.ActivateFest(ctx, f3.Slug, ownerID); !errors.Is(err, fests.ErrMaxActiveFests) {
			t.Fatalf("expected ErrMaxActiveFests on 3rd active fest, got %v", err)
		}
	})

	// Verify audit events were enqueued for lifecycle transitions.
	var auditCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = 'fest.update'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount < 4 {
		t.Fatalf("expected >= 4 fest.update audit events (activate/archive/restore/activate), got %d", auditCount)
	}
}
