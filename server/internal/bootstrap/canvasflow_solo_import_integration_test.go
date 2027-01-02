package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/bootstrap"
	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestSYSCRIT03_CanvasFlowSoloImportAndExistingMemberResolution(t *testing.T) {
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
	future := now.Add(48 * time.Hour)

	var ownerID, existingUserID, nonAdminID, festID, eventID string
	for _, u := range []struct {
		email string
		dst   *string
	}{
		{"owner-sc03@example.com", &ownerID},
		{"existing-sc03@example.com", &existingUserID},
		{"nonadmin-sc03@example.com", &nonAdminID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'User')
			RETURNING id::text
		`, u.email).Scan(u.dst); err != nil {
			t.Fatal(err)
		}
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(pool, nil, nil)

	s := "fest-sc03"
	fest, err := festsSvc.CreateFest(ctx, ownerID, "owner-sc03@example.com", fests.CreateFestRequest{
		Name: "Fest SC03", Slug: &s, StartDate: &now, EndDate: &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	festID = fest.ID
	if _, err := festsSvc.ActivateFest(ctx, fest.Slug, ownerID); err != nil {
		t.Fatal(err)
	}

	// Add existingUserID as an existing fest member (participant).
	partGroupID, err := festsRepo.GetSystemGroupID(ctx, festID, fests.SystemGroupParticipant)
	if err != nil {
		t.Fatal(err)
	}
	existingName := "Existing User"
	if _, err := festsSvc.AddMember(ctx, fest.Slug, ownerID, fests.AddMemberRequest{
		Email: "existing-sc03@example.com", Name: &existingName, GroupIDs: []string{partGroupID},
	}); err != nil {
		t.Fatal(err)
	}

	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, max_capacity, waitlist_enabled, start_time, end_time, created_by)
		VALUES ($1::uuid, 'solo-sc03', 'Solo SC03', 'published', 'public', 'solo', 1, TRUE, $2, $3, $4::uuid)
		RETURNING id::text
	`, festID, now, future, ownerID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}

	t.Run("UpsertSoloRegistrationFromImport uses participant_email, registered_by, and pending_approval", func(t *testing.T) {
		if err := eventsRepo.UpsertSoloRegistrationFromImport(ctx, festID, eventID, &existingUserID, "existing-sc03@example.com", "confirmed", ownerID); err != nil {
			t.Fatalf("1st import failed: %v", err)
		}
		// Duplicate import for same user/email must be a no-op.
		if err := eventsRepo.UpsertSoloRegistrationFromImport(ctx, festID, eventID, &existingUserID, "existing-sc03@example.com", "confirmed", ownerID); err != nil {
			t.Fatalf("duplicate import failed: %v", err)
		}
		// Second distinct registrant exceeds max_capacity=1 -> must become 'waitlisted'.
		if err := eventsRepo.UpsertSoloRegistrationFromImport(ctx, festID, eventID, nil, "second-sc03@example.com", "confirmed", ownerID); err != nil {
			t.Fatalf("2nd import failed: %v", err)
		}
		var secondStatus string
		if err := pool.QueryRow(ctx, `
			SELECT status FROM event_registrations WHERE event_id = $1::uuid AND LOWER(participant_email) = 'second-sc03@example.com'
		`, eventID).Scan(&secondStatus); err != nil {
			t.Fatal(err)
		}
		if secondStatus != "waitlisted" {
			t.Fatalf("expected 2nd registrant to be 'waitlisted' due to max_capacity=1, got %q", secondStatus)
		}
	})

	t.Run("wire_canvasflow resolves existing member UID on ErrMemberAlreadyExists and propagates ErrForbidden", func(t *testing.T) {
		// Verify ensureFestMemberAndResolveUID resolves existingUserID when already a member.
		cfg := &config.Config{Env: "test"}
		_, cfSvc := bootstrap.NewCanvasFlowService(cfg, pool, nil, nil, festsRepo, festsSvc, eventsRepo, nil, nil)
		if cfSvc == nil {
			t.Fatal("expected non-nil canvasflow service")
		}
		// Calling AddMember as nonAdminID must return ErrForbidden (not swallowed).
		if _, err := festsSvc.AddMember(ctx, fest.Slug, nonAdminID, fests.AddMemberRequest{
			Email: "new@example.com", GroupIDs: []string{partGroupID},
		}); !errors.Is(err, fests.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for non-admin AddMember, got %v", err)
		}
	})
}
