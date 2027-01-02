package bootstrap_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/judging"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/modules/tasks"
)

func TestPattern4_MigrationContractTests(t *testing.T) {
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

	// Seed base user, fest, event
	var ownerID, userID, deletedUserID string
	for _, u := range []struct {
		email string
		dst   *string
	}{
		{"mc-owner@example.com", &ownerID},
		{"mc-user@example.com", &userID},
		{"mc-deleted@example.com", &deletedUserID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'MC User')
			RETURNING id::text
		`, u.email).Scan(u.dst); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	var festID, eventID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, status, owner_id, start_date, end_date)
		VALUES ('mc-fest', 'MC Fest', 'active', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festID); err != nil {
		t.Fatalf("seed fest: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'mc-ev', 'MC Event', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festID, now, now.Add(2*time.Hour), ownerID).Scan(&eventID); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	t.Run("V2-CRIT-03 & V2-HIGH-01: reversed check-in allows re-checkin and is excluded from queries", func(t *testing.T) {
		ciRepo := checkins.NewRepository(pool)
		var gateID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO checkin_gates (fest_id, name, scan_mode, allow_self_checkin, is_active, created_by)
			VALUES ($1::uuid, 'Main Gate', 'individual', TRUE, TRUE, $2::uuid)
			RETURNING id::text
		`, festID, ownerID).Scan(&gateID); err != nil {
			t.Fatalf("seed gate: %v", err)
		}
		gate, err := ciRepo.GetGateByID(ctx, festID, gateID)
		if err != nil {
			t.Fatalf("get gate: %v", err)
		}

		// 1. Initial check-in
		out1, err := ciRepo.RecordSingleCheckin(ctx, festID, gateID, userID, nil, nil, &ownerID, checkins.MethodScan)
		if err != nil || out1.AlreadyCheckedIn {
			t.Fatalf("expected fresh checkin, got out=%+v err=%v", out1, err)
		}

		var recID string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM checkin_records WHERE gate_id = $1::uuid AND user_id = $2::uuid`, gateID, userID).Scan(&recID); err != nil {
			t.Fatalf("lookup record id: %v", err)
		}

		// 2. Reverse check-in
		if err := ciRepo.ReverseRecord(ctx, festID, recID, ownerID, true, "mistake"); err != nil {
			t.Fatalf("reverse record: %v", err)
		}

		// 3. Verify all 5 queries exclude the reversed record
		recs, err := ciRepo.ListRecords(ctx, festID, gateID, "", 50, 0)
		if err != nil || len(recs) != 0 {
			t.Fatalf("ListRecords should exclude reversed row, got len=%d err=%v", len(recs), err)
		}
		expRecs, err := ciRepo.ListRecordsForExport(ctx, festID, gateID)
		if err != nil || len(expRecs) != 0 {
			t.Fatalf("ListRecordsForExport should exclude reversed row, got len=%d err=%v", len(expRecs), err)
		}
		fa, err := ciRepo.GetFestAnalytics(ctx, festID)
		if err != nil || fa.TotalCheckins != 0 || fa.Gates[0].TotalCheckedIn != 0 {
			t.Fatalf("GetFestAnalytics should show 0 active checkins, got %+v err=%v", fa, err)
		}
		ga, err := ciRepo.GetGateAnalytics(ctx, gate)
		if err != nil || ga.TotalCheckedIn != 0 || len(ga.HourlyThroughput) != 0 {
			t.Fatalf("GetGateAnalytics should show 0 hourly buckets, got %+v err=%v", ga, err)
		}
		avail, err := ciRepo.ListAvailableSelfCheckinGates(ctx, festID, userID)
		if err != nil || len(avail) != 1 || avail[0].AlreadyCheckedIn {
			t.Fatalf("ListAvailableSelfCheckinGates should show AlreadyCheckedIn=false, got %+v err=%v", avail, err)
		}

		// 4. Re-check-in MUST succeed (V2-CRIT-03)
		out2, err := ciRepo.RecordSingleCheckin(ctx, festID, gateID, userID, nil, nil, &ownerID, checkins.MethodScan)
		if err != nil || out2.AlreadyCheckedIn {
			t.Fatalf("V2-CRIT-03: expected re-checkin to succeed after reversal, got out=%+v err=%v", out2, err)
		}

		// 5. Verify 000054 down-migration succeeds cleanly even with reversed + active rows
		_, thisFile, _, _ := runtime.Caller(0)
		migrationsDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "migrations"))
		m, err := migrate.New("file://"+migrationsDir, dsn)
		if err != nil {
			t.Fatalf("create migrate for down check: %v", err)
		}
		defer func() { _, _ = m.Close() }()
		if err := m.Steps(-1); err != nil {
			t.Fatalf("000054 down migration failed: %v", err)
		}
		if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			t.Fatalf("000054 re-up migration failed: %v", err)
		}
	})

	t.Run("V2-CRIT-04: nullable fest_tasks.created_by after user delete scans cleanly", func(t *testing.T) {
		tasksRepo := tasks.NewRepository(pool, nil)
		var taskID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO fest_tasks (fest_id, title, status, priority, created_by)
			VALUES ($1::uuid, 'Authored by Deleted User', 'todo', 'medium', $2::uuid)
			RETURNING id::text
		`, festID, deletedUserID).Scan(&taskID); err != nil {
			t.Fatalf("seed task: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, deletedUserID); err != nil {
			t.Fatalf("delete task author: %v", err)
		}
		got, err := tasksRepo.GetTaskByID(ctx, festID, taskID)
		if err != nil {
			t.Fatalf("V2-CRIT-04: GetTaskByID failed on NULL created_by: %v", err)
		}
		if got.CreatedBy != "" {
			t.Fatalf("expected empty CreatedBy string after ON DELETE SET NULL, got %q", got.CreatedBy)
		}
	})

	t.Run("V2-CRIT-05: disqualified judging entries excluded from leaderboards", func(t *testing.T) {
		jRepo := judging.NewRepository(pool)
		var roundID, panelID, entryID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO event_judging_rounds (fest_id, event_id, name, round_order, status, created_by)
			VALUES ($1::uuid, $2::uuid, 'DQ Round', 1, 'active', $3::uuid)
			RETURNING id::text
		`, festID, eventID, ownerID).Scan(&roundID); err != nil {
			t.Fatalf("seed round: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO judging_panels (fest_id, event_id, round_id, name, created_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'Panel A', $4::uuid)
			RETURNING id::text
		`, festID, eventID, roundID, ownerID).Scan(&panelID); err != nil {
			t.Fatalf("seed panel: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO judging_panel_judges (panel_id, user_id)
			VALUES ($1::uuid, $2::uuid)
		`, panelID, ownerID); err != nil {
			t.Fatalf("seed judge: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO judging_panel_entries (fest_id, event_id, round_id, panel_id, user_id, queue_status, assigned_via)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, 'disqualified', 'manual')
			RETURNING id::text
		`, festID, eventID, roundID, panelID, userID).Scan(&entryID); err != nil {
			t.Fatalf("seed disqualified entry: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO judging_scorecards (fest_id, event_id, round_id, panel_id, panel_entry_id, judge_user_id, status, total_score)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, 'submitted', 99.0)
		`, festID, eventID, roundID, panelID, entryID, ownerID); err != nil {
			t.Fatalf("seed scorecard: %v", err)
		}

		cards, _, err := jRepo.ListSubmittedScorecardsForRound(ctx, roundID)
		if err != nil {
			t.Fatalf("ListSubmittedScorecardsForRound: %v", err)
		}
		if len(cards) != 0 {
			t.Fatalf("V2-CRIT-05: expected disqualified entry excluded from leaderboard, got %d cards", len(cards))
		}
	})

	t.Run("V2-CRIT-09: notification idempotency_key prevents duplicate rows on retry", func(t *testing.T) {
		nRepo := notifications.NewRepository(pool)
		nSvc := notifications.NewService(nRepo, nil, nil)
		job := notifications.FanoutJob{
			FestID:  festID,
			Type:    notifications.TypeFestAnnouncement,
			UserIDs: []string{userID},
			Title:   "Idempotent Notice",
			Body:    "Delivered once",
			Meta:    json.RawMessage(`{"foo":"bar"}`),
		}
		if err := nSvc.DeliverFanoutJobWithKey(ctx, job, "evt-retry-1"); err != nil {
			t.Fatalf("first deliver: %v", err)
		}
		if err := nSvc.DeliverFanoutJobWithKey(ctx, job, "evt-retry-1"); err != nil {
			t.Fatalf("second deliver (retry): %v", err)
		}
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM notifications WHERE user_id = $1::uuid AND title = 'Idempotent Notice'
		`, userID).Scan(&count); err != nil {
			t.Fatalf("count notifications: %v", err)
		}
		if count != 1 {
			t.Fatalf("V2-CRIT-09: expected 1 notification row after retry, got %d", count)
		}
	})
}
