package bootstrap_test

import (
	"context"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/events"
)

func TestSYSCRIT02_TeamEventJudgingAudienceSQL(t *testing.T) {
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

	var leaderID, memberID, festID, eventID, teamID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'leader-sc02@example.com', 'Team Leader')
		RETURNING id::text
	`).Scan(&leaderID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'member-sc02@example.com', 'Team Member')
		RETURNING id::text
	`).Scan(&memberID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, status, start_date, end_date)
		VALUES ('fest-sc02', 'Fest SC02', $1::uuid, 'active', $2, $3)
		RETURNING id::text
	`, leaderID, now, future).Scan(&festID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, can_form_teams, min_team_size, max_team_size, start_time, end_time, created_by)
		VALUES ($1::uuid, 'team-evt-sc02', 'Team Event SC02', 'published', 'public', 'team', TRUE, 1, 4, $2, $3, $4::uuid)
		RETURNING id::text
	`, festID, now, future, leaderID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_teams (event_id, name, leader_id, leader_email, join_code)
		VALUES ($1::uuid, 'Alpha Squad', $2::uuid, 'leader-sc02@example.com', 'ALPHASC2')
		RETURNING id::text
	`, eventID, leaderID).Scan(&teamID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO event_team_members (team_id, event_id, user_id, email)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'leader-sc02@example.com'),
		       ($1::uuid, $2::uuid, $4::uuid, 'member-sc02@example.com')
	`, teamID, eventID, leaderID, memberID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO event_registrations (event_id, team_id, status, registered_by)
		VALUES ($1::uuid, $2::uuid, 'confirmed', $3::uuid)
	`, eventID, teamID, leaderID); err != nil {
		t.Fatal(err)
	}

	eventsRepo := events.NewRepository(pool, nil, nil)

	t.Run("ListConfirmedEntrySnapshots works on team events", func(t *testing.T) {
		snaps, err := eventsRepo.ListConfirmedEntrySnapshots(ctx, eventID, events.ParticipationTeam)
		if err != nil {
			t.Fatalf("ListConfirmedEntrySnapshots failed: %v", err)
		}
		if len(snaps) != 1 || snaps[0].TeamName != "Alpha Squad" {
			t.Fatalf("expected 1 snapshot for 'Alpha Squad', got %+v", snaps)
		}
	})

	t.Run("ListTeamContactSnapshots marks leader correctly", func(t *testing.T) {
		contacts, err := eventsRepo.ListTeamContactSnapshots(ctx, eventID)
		if err != nil {
			t.Fatalf("ListTeamContactSnapshots failed: %v", err)
		}
		members := contacts[teamID]
		if len(members) != 2 {
			t.Fatalf("expected 2 team contact snapshots, got %+v", members)
		}
		if !members[0].IsLeader || members[0].UserID != leaderID {
			t.Fatalf("expected leader %s first with IsLeader=true, got %+v", leaderID, members[0])
		}
	})
}
