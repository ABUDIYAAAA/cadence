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

func TestSYSHIGH17_ImportAndCanvasFlowCapacityEnforcement(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	eventsRepo := events.NewRepository(pool, nil, nil)
	now := time.Now().UTC()
	future := now.Add(48 * time.Hour)

	var ownerID, festID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'owner-h17@example.com', 'Owner') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date, status)
		VALUES ('h17-fest', 'H17 Fest', $1::uuid, $2, $3, 'active')
		RETURNING id::text
	`, ownerID, now, future).Scan(&festID); err != nil {
		t.Fatal(err)
	}
	fest := &fests.Fest{ID: festID, Slug: "h17-fest", Name: "H17 Fest", OwnerID: ownerID}
	maxCap := 1

	t.Run("ImportTeams rejects overflow when waitlist disabled and exempts teams_require_approval", func(t *testing.T) {
		var evID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, can_form_teams, min_team_size, max_team_size, max_capacity, waitlist_enabled, teams_require_approval, start_time, end_time, created_by)
			VALUES ($1::uuid, 'team-no-wl', 'Team No WL', 'published', 'public', 'team', TRUE, 1, 4, 1, FALSE, TRUE, $2, $3, $4::uuid)
			RETURNING id::text
		`, festID, now, future, ownerID).Scan(&evID); err != nil {
			t.Fatal(err)
		}
		ev := &events.Event{ID: evID, FestID: festID, Slug: "team-no-wl", Name: "Team No WL", MinTeamSize: 1, MaxTeamSize: 4, MaxCapacity: &maxCap, WaitlistEnabled: false, TeamsRequireApproval: true}
		resp, err := eventsRepo.ImportTeams(ctx, fest, ev, ownerID, []events.ImportTeamInput{
			{TeamName: "Alpha", Members: []events.ImportTeamMemberInput{{Email: "a1@example.com", IsLeader: true}}},
			{TeamName: "Beta", Members: []events.ImportTeamMemberInput{{Email: "b1@example.com", IsLeader: true}}},
		}, true, true)
		if err != nil {
			t.Fatalf("ImportTeams failed: %v", err)
		}
		if resp.CreatedCount != 1 || resp.ErrorCount != 1 {
			t.Fatalf("expected 1 created and 1 error, got %+v", resp)
		}
		var regStatus string
		if err := pool.QueryRow(ctx, `SELECT status FROM event_registrations WHERE event_id = $1::uuid`, evID).Scan(&regStatus); err != nil {
			t.Fatal(err)
		}
		if regStatus != events.RegStatusConfirmed {
			t.Fatalf("expected first imported team to be confirmed (exempt from teams_require_approval), got %q", regStatus)
		}
	})

	t.Run("ImportTeams waitlists overflow when waitlist enabled", func(t *testing.T) {
		var evID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, can_form_teams, min_team_size, max_team_size, max_capacity, waitlist_enabled, start_time, end_time, created_by)
			VALUES ($1::uuid, 'team-wl', 'Team WL', 'published', 'public', 'team', TRUE, 1, 4, 1, TRUE, $2, $3, $4::uuid)
			RETURNING id::text
		`, festID, now, future, ownerID).Scan(&evID); err != nil {
			t.Fatal(err)
		}
		ev := &events.Event{ID: evID, FestID: festID, Slug: "team-wl", Name: "Team WL", MinTeamSize: 1, MaxTeamSize: 4, MaxCapacity: &maxCap, WaitlistEnabled: true}
		resp, err := eventsRepo.ImportTeams(ctx, fest, ev, ownerID, []events.ImportTeamInput{
			{TeamName: "Gamma", Members: []events.ImportTeamMemberInput{{Email: "g1@example.com", IsLeader: true}}},
			{TeamName: "Delta", Members: []events.ImportTeamMemberInput{{Email: "d1@example.com", IsLeader: true}}},
		}, true, true)
		if err != nil {
			t.Fatalf("ImportTeams failed: %v", err)
		}
		if resp.CreatedCount != 2 || resp.ErrorCount != 0 {
			t.Fatalf("expected 2 created and 0 errors, got %+v", resp)
		}
		var confirmed, waitlisted int
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_registrations WHERE event_id = $1::uuid AND status = 'confirmed'`, evID).Scan(&confirmed)
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_registrations WHERE event_id = $1::uuid AND status = 'waitlisted'`, evID).Scan(&waitlisted)
		if confirmed != 1 || waitlisted != 1 {
			t.Fatalf("expected 1 confirmed and 1 waitlisted, got confirmed=%d waitlisted=%d", confirmed, waitlisted)
		}
	})

	t.Run("ImportSoloRegistrations and CanvasFlow respect max_capacity and waitlist_enabled", func(t *testing.T) {
		var evNoWL, evWL string
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, max_capacity, waitlist_enabled, start_time, end_time, created_by)
			VALUES ($1::uuid, 'solo-no-wl', 'Solo No WL', 'published', 'public', 'solo', 1, FALSE, $2, $3, $4::uuid)
			RETURNING id::text
		`, festID, now, future, ownerID).Scan(&evNoWL); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, max_capacity, waitlist_enabled, start_time, end_time, created_by)
			VALUES ($1::uuid, 'solo-wl', 'Solo WL', 'published', 'public', 'solo', 1, TRUE, $2, $3, $4::uuid)
			RETURNING id::text
		`, festID, now, future, ownerID).Scan(&evWL); err != nil {
			t.Fatal(err)
		}

		// Solo CSV with waitlist disabled: 1 created, 1 error.
		resNoWL, err := eventsRepo.ImportSoloRegistrations(ctx, fest, &events.Event{ID: evNoWL, FestID: festID, Slug: "solo-no-wl", Name: "Solo No WL", MaxCapacity: &maxCap, WaitlistEnabled: false}, ownerID, []events.ImportSoloParticipantInput{
			{Email: "s1@example.com", Name: "S1"},
			{Email: "s2@example.com", Name: "S2"},
		}, true)
		if err != nil {
			t.Fatalf("ImportSoloRegistrations failed: %v", err)
		}
		if resNoWL.CreatedCount != 1 || resNoWL.ErrorCount != 1 {
			t.Fatalf("expected 1 created and 1 error for solo no-wl, got %+v", resNoWL)
		}

		// CanvasFlow import into full event with waitlist disabled returns ErrEventFull.
		if err := eventsRepo.UpsertSoloRegistrationFromImport(ctx, festID, evNoWL, nil, "cf-overflow@example.com", "confirmed", ownerID); !errors.Is(err, events.ErrEventFull) {
			t.Fatalf("expected ErrEventFull from CanvasFlow import when waitlist disabled, got %v", err)
		}

		// Solo CSV with waitlist enabled: 1 confirmed, 1 waitlisted.
		resWL, err := eventsRepo.ImportSoloRegistrations(ctx, fest, &events.Event{ID: evWL, FestID: festID, Slug: "solo-wl", Name: "Solo WL", MaxCapacity: &maxCap, WaitlistEnabled: true}, ownerID, []events.ImportSoloParticipantInput{
			{Email: "w1@example.com", Name: "W1"},
			{Email: "w2@example.com", Name: "W2"},
		}, true)
		if err != nil {
			t.Fatalf("ImportSoloRegistrations wl failed: %v", err)
		}
		if resWL.CreatedCount != 2 || resWL.ErrorCount != 0 {
			t.Fatalf("expected 2 created and 0 errors for solo wl, got %+v", resWL)
		}

		// CanvasFlow import into full event with waitlist enabled inserts as waitlisted.
		if err := eventsRepo.UpsertSoloRegistrationFromImport(ctx, festID, evWL, nil, "w3@example.com", "confirmed", ownerID); err != nil {
			t.Fatalf("expected CanvasFlow import to waitlist cleanly, got %v", err)
		}
		var w3Status string
		if err := pool.QueryRow(ctx, `SELECT status FROM event_registrations WHERE event_id = $1::uuid AND LOWER(participant_email) = 'w3@example.com'`, evWL).Scan(&w3Status); err != nil {
			t.Fatal(err)
		}
		if w3Status != events.RegStatusWaitlisted {
			t.Fatalf("expected w3 to be waitlisted, got %q", w3Status)
		}
	})
}
