package bootstrap_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/outbox"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
)

func TestSYSHIGH16_ArchivedFreezeOracleAndAutoArchiveAudit(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	outboxWriter := outbox.NewWriter(pool)
	auditor := audit.NewOutboxRecorder(outboxWriter)
	festsRepo := fests.NewRepository(pool, outboxWriter, auditor)

	now := time.Now().UTC()
	pastEnd := now.Add(-72 * time.Hour)
	future := now.Add(48 * time.Hour)

	var ownerID, memberID, outsiderID, festID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'owner-h16@example.com', 'Owner') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'member-h16@example.com', 'Member') RETURNING id::text`).Scan(&memberID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'outsider-h16@example.com', 'Outsider') RETURNING id::text`).Scan(&outsiderID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date, status)
		VALUES ('h16-expired', 'H16 Expired Fest', $1::uuid, $2, $3, 'active')
		RETURNING id::text
	`, ownerID, pastEnd.Add(-24*time.Hour), pastEnd).Scan(&festID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO fest_members (fest_id, user_id, email) VALUES ($1::uuid, $2::uuid, 'member-h16@example.com')`, festID, memberID); err != nil {
		t.Fatal(err)
	}
	// Seed a second non-expired fest to verify it stays active.
	if _, err := pool.Exec(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date, status)
		VALUES ('h16-live', 'H16 Live Fest', $1::uuid, $2, $3, 'active')
	`, ownerID, now, future); err != nil {
		t.Fatal(err)
	}

	// 1. Auto-archive expired fest and verify audit outbox event + member IDs returned.
	archived, err := festsRepo.ArchiveExpiredFestsDetailed(ctx)
	if err != nil {
		t.Fatalf("ArchiveExpiredFestsDetailed failed: %v", err)
	}
	if len(archived) != 1 || archived[0].ID != festID || archived[0].Slug != "h16-expired" {
		t.Fatalf("unexpected archived list: %+v", archived)
	}
	if len(archived[0].MemberUserIDs) != 2 {
		t.Fatalf("expected 2 affected users (owner + member), got %v", archived[0].MemberUserIDs)
	}

	var auditCount int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM outbox_events
		WHERE queue_name = $1 AND payload::text LIKE '%' || $2 || '%'
	`, audit.QueueName, string(pkgAudit.ActionFestAutoArchived)).Scan(&auditCount); err != nil {
		t.Fatalf("query audit outbox: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("expected 1 %s outbox event, got %d", pkgAudit.ActionFestAutoArchived, auditCount)
	}

	// 2. ArchivedFreezeMiddleware returns 423 to owner & member, NOT to outsider.
	mw := fests.ArchivedFreezeMiddleware(pool, fests.ArchivedFreezeConfig{FestPathPrefix: "/api/v3/fests/"})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	call := func(uid string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/h16-expired/events", nil)
		req = req.WithContext(auth.WithUserClaims(req.Context(), &utils.AccessTokenClaims{UserID: uid}))
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}

	if code := call(ownerID); code != http.StatusLocked {
		t.Fatalf("expected 423 for owner on archived fest, got %d", code)
	}
	if code := call(memberID); code != http.StatusLocked {
		t.Fatalf("expected 423 for member on archived fest, got %d", code)
	}
	if code := call(outsiderID); code != http.StatusOK {
		t.Fatalf("expected outsider NOT to get 423 oracle on archived fest, got %d", code)
	}
}
