package bootstrap_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/pnl"
)

func TestP2014_SchemaAndUniqueIndexRuntimeTraps(t *testing.T) {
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

	t.Run("DeleteFest cascades canvasflow_connections and canvasflow_forms without 23503", func(t *testing.T) {
		var ownerID, festID, connID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), 'del-fest-p2014@example.com', 'Owner')
			RETURNING id::text
		`).Scan(&ownerID); err != nil {
			t.Fatalf("seed owner: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO fests (slug, name, owner_id, start_date, end_date)
			VALUES ('del-fest-p2014', 'Del Fest', $1::uuid, $2, $3)
			RETURNING id::text
		`, ownerID, now, future).Scan(&festID); err != nil {
			t.Fatalf("seed fest: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO canvasflow_connections (
				scope, fest_id, owner_user_id, canvasflow_user_id,
				access_token_enc, refresh_token_enc, expires_at, status
			)
			VALUES ('fest', $1::uuid, $2::uuid, 'cf-del-1', '\x01'::bytea, '\x02'::bytea, $3, 'active')
			RETURNING id::text
		`, festID, ownerID, future).Scan(&connID); err != nil {
			t.Fatalf("seed fest connection: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO canvasflow_forms (fest_id, connection_id, remote_form_id, title)
			VALUES ($1::uuid, $2::uuid, 'rm-del-1', 'Form 1')
		`, festID, connID); err != nil {
			t.Fatalf("seed form: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM fests WHERE id = $1::uuid`, festID); err != nil {
			t.Fatalf("expected DeleteFest to succeed without 23503, got: %v", err)
		}
	})

	t.Run("Approving 2nd task budget item succeeds alongside task_sync row", func(t *testing.T) {
		var ownerID, festID, taskID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), 'pnl-p2014@example.com', 'Owner')
			RETURNING id::text
		`).Scan(&ownerID); err != nil {
			t.Fatalf("seed owner: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO fests (slug, name, owner_id, start_date, end_date)
			VALUES ('pnl-fest-p2014', 'PnL Fest', $1::uuid, $2, $3)
			RETURNING id::text
		`, ownerID, now, future).Scan(&festID); err != nil {
			t.Fatalf("seed fest: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO fest_tasks (fest_id, title, created_by)
			VALUES ($1::uuid, 'Stage Task', $2::uuid)
			RETURNING id::text
		`, festID, ownerID).Scan(&taskID); err != nil {
			t.Fatalf("seed task: %v", err)
		}

		pnlRepo := pnl.NewRepository(pool)
		pnlSvc := pnl.NewService(pnlRepo, nil)

		budget := 1000.0
		if err := pnlSvc.SyncFromTask(ctx, festID, taskID, pnl.EntryTypeExpense, "Stage Task", &budget, 200, nil, "initial", ownerID); err != nil {
			t.Fatalf("initial SyncFromTask failed: %v", err)
		}
		if err := pnlSvc.SyncFromTask(ctx, festID, taskID, pnl.EntryTypeExpense, "Stage Task", &budget, 300, nil, "updated", ownerID); err != nil {
			t.Fatalf("second SyncFromTask (upsert) failed: %v", err)
		}
		if _, err := pnlSvc.CreateFromBudgetItem(ctx, festID, taskID, pnl.EntryTypeExpense, "Lighting #1", 500, "lights", nil, ownerID); err != nil {
			t.Fatalf("1st budget item merge failed: %v", err)
		}
		if _, err := pnlSvc.CreateFromBudgetItem(ctx, festID, taskID, pnl.EntryTypeExpense, "Lighting #2", 750, "more lights", nil, ownerID); err != nil {
			t.Fatalf("expected 2nd budget item merge on same task to succeed, got: %v", err)
		}
	})

	t.Run("auth.UpsertUser resolves email collision without 23505 lockout", func(t *testing.T) {
		authRepo := auth.NewRepository(pool)
		const (
			oldUserID = "11111111-1111-4111-8111-111111111111"
			newUserID = "22222222-2222-4222-8222-222222222222"
			shared    = "reassigned@example.com"
		)
		if _, err := authRepo.UpsertUser(ctx, oldUserID, shared, "Old Owner"); err != nil {
			t.Fatalf("seed old user: %v", err)
		}
		got, err := authRepo.UpsertUser(ctx, newUserID, shared, "New Owner")
		if err != nil {
			t.Fatalf("expected UpsertUser with reassigned email to succeed, got: %v", err)
		}
		if got.ID != newUserID || got.Email != shared {
			t.Fatalf("unexpected upserted user: %+v", got)
		}
		oldUser, err := authRepo.GetUserByID(ctx, oldUserID)
		if err != nil {
			t.Fatalf("fetch old user: %v", err)
		}
		if !strings.Contains(oldUser.Email, ".released.") {
			t.Fatalf("expected old user's email to be released, got %q", oldUser.Email)
		}
	})

	t.Run("events.ClaimPendingAllowlist skips conflicting active rows and claims remaining", func(t *testing.T) {
		var ownerID, userID, festID, evt1ID, evt2ID, teamID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), 'owner-claim-p2014@example.com', 'Owner')
			RETURNING id::text
		`).Scan(&ownerID); err != nil {
			t.Fatalf("seed owner: %v", err)
		}
		const claimEmail = "claimer-p2014@example.com"
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'Claimer')
			RETURNING id::text
		`, claimEmail).Scan(&userID); err != nil {
			t.Fatalf("seed claimer: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO fests (slug, name, owner_id, start_date, end_date)
			VALUES ('claim-fest-p2014', 'Claim Fest', $1::uuid, $2, $3)
			RETURNING id::text
		`, ownerID, now, future).Scan(&festID); err != nil {
			t.Fatalf("seed fest: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, 'claim-evt-1', 'Evt 1', 'published', 'public', 'solo', $2, $3, $4::uuid)
			RETURNING id::text
		`, festID, now, future, ownerID).Scan(&evt1ID); err != nil {
			t.Fatalf("seed event 1: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, 'claim-evt-2', 'Evt 2', 'published', 'public', 'team', $2, $3, $4::uuid)
			RETURNING id::text
		`, festID, now, future, ownerID).Scan(&evt2ID); err != nil {
			t.Fatalf("seed event 2: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO event_teams (event_id, name, leader_id, leader_email, join_code)
			VALUES ($1::uuid, 'Team One', $2::uuid, 'other@example.com', 'JOIN1234')
			RETURNING id::text
		`, evt2ID, ownerID).Scan(&teamID); err != nil {
			t.Fatalf("seed team: %v", err)
		}

		// Already claimed active registration in evt1 + conflicting unclaimed registration in evt1 + clean unclaimed in evt2.
		if _, err := pool.Exec(ctx, `
			INSERT INTO event_registrations (event_id, user_id, participant_email, status, registered_by)
			VALUES
				($1::uuid, $3::uuid, 'other-alias@example.com', 'confirmed', $5::uuid),
				($1::uuid, NULL, $4, 'confirmed', $5::uuid),
				($2::uuid, NULL, $4, 'confirmed', $5::uuid)
		`, evt1ID, evt2ID, userID, claimEmail, ownerID); err != nil {
			t.Fatalf("seed registrations: %v", err)
		}

		// Already claimed team member + conflicting unclaimed team member in same team.
		if _, err := pool.Exec(ctx, `
			INSERT INTO event_team_members (team_id, event_id, user_id, email)
			VALUES
				($1::uuid, $2::uuid, $3::uuid, 'other-alias@example.com'),
				($1::uuid, $2::uuid, NULL, $4)
		`, teamID, evt2ID, userID, claimEmail); err != nil {
			t.Fatalf("seed team members: %v", err)
		}

		eventsRepo := events.NewRepository(pool, nil, nil)
		claimed, err := eventsRepo.ClaimPendingAllowlist(ctx, userID, claimEmail)
		if err != nil {
			t.Fatalf("expected ClaimPendingAllowlist to skip conflicts without error, got: %v", err)
		}
		if claimed != 1 {
			t.Fatalf("expected 1 non-conflicting registration claimed (evt2), got %d", claimed)
		}
		var orphanedRegs, orphanedTeamMembers int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_registrations WHERE LOWER(participant_email) = $1 AND user_id IS NULL`, claimEmail).Scan(&orphanedRegs); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE LOWER(email) = $1 AND user_id IS NULL`, claimEmail).Scan(&orphanedTeamMembers); err != nil {
			t.Fatal(err)
		}
		if orphanedRegs != 0 || orphanedTeamMembers != 0 {
			t.Fatalf("expected 0 orphaned unbound rows after reconciliation, got regs=%d teamMembers=%d", orphanedRegs, orphanedTeamMembers)
		}
	})
}
