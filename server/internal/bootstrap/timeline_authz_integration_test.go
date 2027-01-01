package bootstrap_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/hospitality"
	"devclubxnst.com/cadence/internal/modules/judging"
)

func TestP2003_TimelineAuthorizationScoping(t *testing.T) {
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

	// Seed users
	var ownerID, pocUserID, otherUserID, judgeUserID string
	for _, u := range []struct {
		email string
		name  string
		dst   *string
	}{
		{"owner@example.com", "Owner", &ownerID},
		{"poc@example.com", "POC", &pocUserID},
		{"other@example.com", "Other", &otherUserID},
		{"judge@example.com", "Judge", &judgeUserID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, $2)
			RETURNING id::text
		`, u.email, u.name).Scan(u.dst); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Seed fest
	var festID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('p2003-fest', 'P2003 Fest', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festID); err != nil {
		t.Fatalf("seed fest: %v", err)
	}

	// Seed POC fest member
	var pocMemberID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_members (fest_id, user_id, email, invited_name)
		VALUES ($1::uuid, $2::uuid, 'poc@example.com', 'POC Alice')
		RETURNING id::text
	`, festID, pocUserID).Scan(&pocMemberID); err != nil {
		t.Fatalf("seed poc member: %v", err)
	}

	// Seed two VIP guests: Guest A assigned to pocUserID, Guest B unassigned.
	var guestAID, guestBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO hospitality_guests (fest_id, name, arriving_at, accommodation, travel_details, created_by)
		VALUES ($1::uuid, 'VIP Assigned', $2, 'Hotel A', 'Flight A100', $3::uuid)
		RETURNING id::text
	`, festID, now.Add(2*time.Hour), ownerID).Scan(&guestAID); err != nil {
		t.Fatalf("seed guest A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO hospitality_guests (fest_id, name, arriving_at, accommodation, travel_details, created_by)
		VALUES ($1::uuid, 'VIP Secret', $2, 'Hotel B', 'Private Jet B200', $3::uuid)
		RETURNING id::text
	`, festID, now.Add(3*time.Hour), ownerID).Scan(&guestBID); err != nil {
		t.Fatalf("seed guest B: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO hospitality_guest_pocs (fest_id, guest_id, member_id, user_id, assigned_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid)
	`, festID, guestAID, pocMemberID, pocUserID, ownerID); err != nil {
		t.Fatalf("assign guest A POC: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO hospitality_guest_timeline (fest_id, guest_id, title, scheduled_at, status, created_by)
		VALUES
			($1::uuid, $2::uuid, 'Pickup A', $4, 'planned', $5::uuid),
			($1::uuid, $3::uuid, 'Secret Dinner B', $4, 'planned', $5::uuid)
	`, festID, guestAID, guestBID, now.Add(4*time.Hour), ownerID); err != nil {
		t.Fatalf("seed hospitality timeline items: %v", err)
	}

	// Seed event + draft & live judging rounds + panels
	var eventID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'judged-evt', 'Judged Event', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festID, now.Add(1*time.Hour), now.Add(10*time.Hour), ownerID).Scan(&eventID); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	var draftRoundID, liveRoundID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_judging_rounds (fest_id, event_id, name, round_order, start_time, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Draft Round', 1, $3, 'draft', $4::uuid)
		RETURNING id::text
	`, festID, eventID, now.Add(2*time.Hour), ownerID).Scan(&draftRoundID); err != nil {
		t.Fatalf("seed draft round: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_judging_rounds (fest_id, event_id, name, round_order, start_time, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Live Round', 2, $3, 'active', $4::uuid)
		RETURNING id::text
	`, festID, eventID, now.Add(4*time.Hour), ownerID).Scan(&liveRoundID); err != nil {
		t.Fatalf("seed live round: %v", err)
	}

	var draftPanelID, livePanelAssignedID, livePanelOtherID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_panels (fest_id, event_id, round_id, name, venue, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Draft Panel', 'Secret Room D', $4::uuid)
		RETURNING id::text
	`, festID, eventID, draftRoundID, ownerID).Scan(&draftPanelID); err != nil {
		t.Fatalf("seed draft panel: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_panels (fest_id, event_id, round_id, name, venue, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Panel 1', 'Room 101', $4::uuid)
		RETURNING id::text
	`, festID, eventID, liveRoundID, ownerID).Scan(&livePanelAssignedID); err != nil {
		t.Fatalf("seed assigned live panel: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_panels (fest_id, event_id, round_id, name, venue, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Panel 2', 'Room 202', $4::uuid)
		RETURNING id::text
	`, festID, eventID, liveRoundID, ownerID).Scan(&livePanelOtherID); err != nil {
		t.Fatalf("seed other live panel: %v", err)
	}

	// Assign judgeUserID to BOTH the draft panel (must still be hidden!) and live Panel 1 (must show only Room 101).
	if _, err := pool.Exec(ctx, `
		INSERT INTO judging_panel_judges (panel_id, user_id, assigned_by)
		VALUES ($1::uuid, $3::uuid, $4::uuid), ($2::uuid, $3::uuid, $4::uuid)
	`, draftPanelID, livePanelAssignedID, judgeUserID, ownerID); err != nil {
		t.Fatalf("assign judge to panels: %v", err)
	}

	hospRepo := hospitality.NewRepository(pool)
	judgingRepo := judging.NewRepository(pool)

	t.Run("hospitality timeline filters strictly by assigned POC", func(t *testing.T) {
		allItems, err := hospRepo.ListItemsForFestTimeline(ctx, festID, "", nil, nil)
		if err != nil {
			t.Fatalf("manager ListItemsForFestTimeline failed: %v", err)
		}
		if len(allItems) != 4 {
			t.Fatalf("expected 4 items (2 itinerary + 2 arrival) for manager, got %d: %+v", len(allItems), allItems)
		}

		pocItems, err := hospRepo.ListItemsForFestTimeline(ctx, festID, pocUserID, nil, nil)
		if err != nil {
			t.Fatalf("POC ListItemsForFestTimeline failed: %v", err)
		}
		if len(pocItems) != 2 {
			t.Fatalf("expected 2 items for assigned POC, got %d: %+v", len(pocItems), pocItems)
		}
		for _, it := range pocItems {
			if it.GuestID != guestAID || strings.Contains(it.Title, "VIP Secret") || strings.Contains(it.Description, "B200") {
				t.Fatalf("POC saw unassigned VIP guest data: %+v", it)
			}
		}

		otherItems, err := hospRepo.ListItemsForFestTimeline(ctx, festID, otherUserID, nil, nil)
		if err != nil {
			t.Fatalf("unassigned user ListItemsForFestTimeline failed: %v", err)
		}
		if len(otherItems) != 0 {
			t.Fatalf("expected 0 items for unassigned user, got %+v", otherItems)
		}
	})

	t.Run("judging timeline hides draft rounds and unassigned panel venues from judges", func(t *testing.T) {
		allRounds, err := judgingRepo.ListRoundsForFestTimeline(ctx, festID, true, nil, "", nil, nil)
		if err != nil {
			t.Fatalf("manager ListRoundsForFestTimeline failed: %v", err)
		}
		if len(allRounds) != 2 {
			t.Fatalf("expected 2 rounds for manager, got %d: %+v", len(allRounds), allRounds)
		}

		judgeRounds, err := judgingRepo.ListRoundsForFestTimeline(ctx, festID, false, nil, judgeUserID, nil, nil)
		if err != nil {
			t.Fatalf("judge ListRoundsForFestTimeline failed: %v", err)
		}
		if len(judgeRounds) != 1 {
			t.Fatalf("expected 1 non-draft assigned round for judge, got %d: %+v", len(judgeRounds), judgeRounds)
		}
		rd := judgeRounds[0]
		if rd.ID != liveRoundID || rd.Status == "draft" {
			t.Fatalf("expected only live round %s, got %+v", liveRoundID, rd)
		}
		if len(rd.Venues) != 1 || rd.Venues[0] != "Room 101" {
			t.Fatalf("expected only assigned panel venue 'Room 101', got %+v", rd.Venues)
		}

		otherRounds, err := judgingRepo.ListRoundsForFestTimeline(ctx, festID, false, nil, otherUserID, nil, nil)
		if err != nil {
			t.Fatalf("unassigned user ListRoundsForFestTimeline failed: %v", err)
		}
		if len(otherRounds) != 0 {
			t.Fatalf("expected 0 rounds for unassigned user, got %+v", otherRounds)
		}
	})
}
