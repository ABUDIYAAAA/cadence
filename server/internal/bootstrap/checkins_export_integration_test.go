package bootstrap_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestSYSCRIT07_CheckinCSVExportNotTruncatedTo50(t *testing.T) {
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

	var ownerID, festID, gateID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'owner-sc07@example.com', 'Owner') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO fests (slug, name, owner_id, status, start_date, end_date) VALUES ('fest-sc07', 'Fest SC07', $1::uuid, 'active', $2, $3) RETURNING id::text`, ownerID, now, future).Scan(&festID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO checkin_gates (fest_id, name, created_by) VALUES ($1::uuid, 'Main Gate', $2::uuid) RETURNING id::text`, festID, ownerID).Scan(&gateID); err != nil {
		t.Fatal(err)
	}

	const totalRecords = 65
	for i := 0; i < totalRecords; i++ {
		var uid string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, $2)
			RETURNING id::text
		`, fmt.Sprintf("attendee-%d@example.com", i), fmt.Sprintf("Attendee %d", i)).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO checkin_records (fest_id, gate_id, user_id, method)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'scan')
		`, festID, gateID, uid); err != nil {
			t.Fatal(err)
		}
	}

	festsSvc := fests.NewService(fests.NewRepository(pool, nil, nil), nil)
	ciSvc := checkins.NewService(checkins.NewRepository(pool), festsSvc, checkins.NewTicketSigner("test-secret-key-32-bytes-minimum!"))

	_, recs, err := ciSvc.ExportGateCSVRecords(ctx, "fest-sc07", gateID, ownerID)
	if err != nil {
		t.Fatalf("ExportGateCSVRecords failed: %v", err)
	}
	if len(recs) != totalRecords {
		t.Fatalf("expected all %d records in CSV export, got %d (truncated!)", totalRecords, len(recs))
	}
}
