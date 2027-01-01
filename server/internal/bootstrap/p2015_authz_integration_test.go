package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/hospitality"
	"devclubxnst.com/cadence/internal/modules/judging"
)

func TestP2015_AuthzAndDraftLeakFixes(t *testing.T) {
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

	var ownerID, pocAID, pocBID, outsiderID, unregMemberID, regMemberID string
	for _, u := range []struct {
		email string
		dst   *string
	}{
		{"owner-p2015@example.com", &ownerID},
		{"poca-p2015@example.com", &pocAID},
		{"pocb-p2015@example.com", &pocBID},
		{"outsider-p2015@example.com", &outsiderID},
		{"unreg-p2015@example.com", &unregMemberID},
		{"reg-p2015@example.com", &regMemberID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'User')
			RETURNING id::text
		`, u.email).Scan(u.dst); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	var pubFestID, draftFestID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, status, start_date, end_date)
		VALUES ('pub-fest-p2015', 'Pub Fest', $1::uuid, 'active', $2, $3)
		RETURNING id::text
	`, ownerID, now, future).Scan(&pubFestID); err != nil {
		t.Fatalf("seed pub fest: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, status, start_date, end_date)
		VALUES ('draft-fest-p2015', 'Draft Fest', $1::uuid, 'draft', $2, $3)
		RETURNING id::text
	`, ownerID, now, future).Scan(&draftFestID); err != nil {
		t.Fatalf("seed draft fest: %v", err)
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)

	t.Run("hospitality UpdateBudgetItem and DeleteBudgetItem block other POCs", func(t *testing.T) {
		var pocAMemID, pocBMemID, guestID, itemID string
		if err := pool.QueryRow(ctx, `INSERT INTO fest_members (fest_id, user_id, email) VALUES ($1::uuid, $2::uuid, 'poca-p2015@example.com') RETURNING id::text`, pubFestID, pocAID).Scan(&pocAMemID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO fest_members (fest_id, user_id, email) VALUES ($1::uuid, $2::uuid, 'pocb-p2015@example.com') RETURNING id::text`, pubFestID, pocBID).Scan(&pocBMemID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO hospitality_guests (fest_id, name, created_by) VALUES ($1::uuid, 'Guest 1', $2::uuid) RETURNING id::text`, pubFestID, ownerID).Scan(&guestID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO hospitality_guest_pocs (fest_id, guest_id, member_id, user_id, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $6::uuid), ($1::uuid, $2::uuid, $5::uuid, $7::uuid, $6::uuid)
		`, pubFestID, guestID, pocAMemID, pocAID, pocBMemID, ownerID, pocBID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO hospitality_budget_items (fest_id, guest_id, title, entry_type, amount, status, created_by)
			VALUES ($1::uuid, $2::uuid, 'Cab Ride', 'expense', 250, 'pending_approval', $3::uuid)
			RETURNING id::text
		`, pubFestID, guestID, pocAID).Scan(&itemID); err != nil {
			t.Fatal(err)
		}

		hospSvc := hospitality.NewService(hospitality.NewRepository(pool), festsSvc)
		newTitle := "Tampered Cab"
		if _, err := hospSvc.UpdateBudgetItem(ctx, "pub-fest-p2015", guestID, itemID, pocBID, hospitality.UpdateBudgetItemRequest{Title: &newTitle}); !errors.Is(err, hospitality.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for POC B editing POC A's item, got %v", err)
		}
		if err := hospSvc.DeleteBudgetItem(ctx, "pub-fest-p2015", guestID, itemID, pocBID); !errors.Is(err, hospitality.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for POC B deleting POC A's item, got %v", err)
		}
		if _, err := hospSvc.UpdateBudgetItem(ctx, "pub-fest-p2015", guestID, itemID, pocAID, hospitality.UpdateBudgetItemRequest{Title: &newTitle}); err != nil {
			t.Fatalf("expected creator POC A to edit own item, got %v", err)
		}
	})

	t.Run("checkins SelfCheckin blocks non-members and unregistered event attendees", func(t *testing.T) {
		var eventID, gateID string
		if _, err := pool.Exec(ctx, `INSERT INTO fest_members (fest_id, user_id, email) VALUES ($1::uuid, $2::uuid, 'unreg-p2015@example.com'), ($1::uuid, $3::uuid, 'reg-p2015@example.com')`, pubFestID, unregMemberID, regMemberID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, 'ci-evt', 'CI Evt', 'published', 'public', 'solo', $2, $3, $4::uuid)
			RETURNING id::text
		`, pubFestID, now, future, ownerID).Scan(&eventID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO event_registrations (event_id, user_id, participant_email, status, registered_by)
			VALUES ($1::uuid, $2::uuid, 'reg-p2015@example.com', 'confirmed', $2::uuid)
		`, eventID, regMemberID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO checkin_gates (fest_id, event_id, name, allow_self_checkin, code_mode, static_code, is_active, created_by)
			VALUES ($1::uuid, $2::uuid, 'Event Gate', TRUE, 'static', 'SECRET12', TRUE, $3::uuid)
			RETURNING id::text
		`, pubFestID, eventID, ownerID).Scan(&gateID); err != nil {
			t.Fatal(err)
		}

		ciSvc := checkins.NewService(checkins.NewRepository(pool), festsSvc, checkins.NewTicketSigner("test-secret-key-32-bytes-minimum!"))
		if _, err := ciSvc.ListAvailableSelfCheckinGates(ctx, "pub-fest-p2015", outsiderID); !errors.Is(err, checkins.ErrForbidden) {
			t.Fatalf("expected ErrForbidden listing gates for non-member on public fest, got %v", err)
		}
		if _, err := ciSvc.SelfCheckin(ctx, "pub-fest-p2015", outsiderID, gateID, "SECRET12"); !errors.Is(err, checkins.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for non-member self check-in, got %v", err)
		}
		if _, err := ciSvc.SelfCheckin(ctx, "pub-fest-p2015", unregMemberID, gateID, "SECRET12"); !errors.Is(err, checkins.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for unregistered member on event gate, got %v", err)
		}
		if _, err := ciSvc.SelfCheckin(ctx, "pub-fest-p2015", regMemberID, gateID, "SECRET12"); err != nil {
			t.Fatalf("expected registered member self check-in to succeed, got %v", err)
		}
	})

	t.Run("judging public leaderboard hides draft fests, draft rounds, and unpublished events", func(t *testing.T) {
		var pubEvtID, draftFestEvtID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, 'lb-pub-evt', 'LB Pub Evt', 'published', 'public', 'solo', $2, $3, $4::uuid)
			RETURNING id::text
		`, pubFestID, now, future, ownerID).Scan(&pubEvtID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, 'lb-draft-fest-evt', 'LB Draft Fest Evt', 'published', 'public', 'solo', $2, $3, $4::uuid)
			RETURNING id::text
		`, draftFestID, now, future, ownerID).Scan(&draftFestEvtID); err != nil {
			t.Fatal(err)
		}

		for _, rd := range []struct {
			festID, evtID, name, status, tok string
		}{
			{pubFestID, pubEvtID, "Draft Round", "draft", "tok-draft-round"},
			{draftFestID, draftFestEvtID, "Active In Draft Fest", "active", "tok-draft-fest"},
			{pubFestID, pubEvtID, "Live Public Round", "active", "tok-live-pub"},
		} {
			if _, err := pool.Exec(ctx, `
				INSERT INTO event_judging_rounds (fest_id, event_id, name, status, leaderboard_visibility, public_leaderboard_token, created_by)
				VALUES ($1::uuid, $2::uuid, $3, $4, 'public', $5, $6::uuid)
			`, rd.festID, rd.evtID, rd.name, rd.status, rd.tok, ownerID); err != nil {
				t.Fatal(err)
			}
		}

		judgingSvc := judging.NewService(judging.NewRepository(pool), festsSvc)
		if _, err := judgingSvc.GetPublicLeaderboardByToken(ctx, "tok-draft-round"); !errors.Is(err, judging.ErrRoundNotFound) {
			t.Fatalf("expected ErrRoundNotFound for draft round token, got %v", err)
		}
		if _, err := judgingSvc.GetPublicLeaderboardByToken(ctx, "tok-draft-fest"); !errors.Is(err, judging.ErrRoundNotFound) {
			t.Fatalf("expected ErrRoundNotFound for draft fest token, got %v", err)
		}
		lb, err := judgingSvc.GetPublicLeaderboardByToken(ctx, "tok-live-pub")
		if err != nil || lb == nil {
			t.Fatalf("expected live public leaderboard to succeed, got lb=%v err=%v", lb, err)
		}
	})
}
