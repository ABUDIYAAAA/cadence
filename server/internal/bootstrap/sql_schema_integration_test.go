package bootstrap_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/departments"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/hospitality"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/jackc/pgx/v5/pgxpool"
)

func startEphemeralPostgres(t *testing.T) string {
	t.Helper()
	if url := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); url != "" {
		return url
	}

	initdbBin, err := exec.LookPath("initdb")
	if err != nil {
		t.Skip("initdb not found and TEST_DATABASE_URL not set; skipping Postgres migration integration test")
	}
	pgctlBin, err := exec.LookPath("pg_ctl")
	if err != nil {
		t.Skip("pg_ctl not found and TEST_DATABASE_URL not set; skipping Postgres migration integration test")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port for postgres: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	dataDir := filepath.Join(t.TempDir(), "pgdata")
	initCmd := exec.Command(initdbBin, "-D", dataDir, "-U", "postgres", "--auth=trust", "--no-locale", "--encoding=UTF8")
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("initdb failed: %v\n%s", err, out)
	}

	logFile := filepath.Join(t.TempDir(), "postgres.log")
	opts := fmt.Sprintf("-p %d -h 127.0.0.1 -k ''", port)
	startCmd := exec.Command(pgctlBin, "-D", dataDir, "-l", logFile, "-o", opts, "start")
	if out, err := startCmd.CombinedOutput(); err != nil {
		logBytes, _ := os.ReadFile(logFile)
		t.Fatalf("pg_ctl start failed: %v\n%s\npostgres.log:\n%s", err, out, string(logBytes))
	}
	t.Cleanup(func() {
		stopCmd := exec.Command(pgctlBin, "-D", dataDir, "-m", "immediate", "stop")
		_ = stopCmd.Run()
	})

	return fmt.Sprintf("postgres://postgres@127.0.0.1:%d/postgres?sslmode=disable", port)
}

func runAllMigrations(t *testing.T, dsn string) {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path")
	}
	migrationsDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "migrations"))
	m, err := migrate.New("file://"+migrationsDir, dsn)
	if err != nil {
		t.Fatalf("create migrate instance: %v", err)
	}
	defer func() {
		_, _ = m.Close()
	}()
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("apply migrations: %v", err)
	}
}

func TestP2002_SQLQueriesAgainstRealMigrations(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	seedIDs := seedP2002Fixture(t, ctx, pool)

	festsRepo := fests.NewRepository(pool, nil, nil)
	deptsRepo := departments.NewRepository(pool)
	hospRepo := hospitality.NewRepository(pool)
	eventsRepo := events.NewRepository(pool, nil, nil)

	t.Run("fests.ResolveEligibleMember uses fm.invited_name", func(t *testing.T) {
		m, err := festsRepo.ResolveEligibleMember(ctx, seedIDs.festID, seedIDs.memberID)
		if err != nil {
			t.Fatalf("ResolveEligibleMember failed: %v", err)
		}
		if m.Name != "Invited Alice" {
			t.Fatalf("expected name %q, got %q", "Invited Alice", m.Name)
		}
		if !m.IsOrganiser {
			t.Fatal("expected IsOrganiser=true")
		}
	})

	t.Run("fests.ListMembersBySystemRole uses fm.invited_name", func(t *testing.T) {
		judges, err := festsRepo.ListMembersBySystemRole(ctx, seedIDs.festID, "judge")
		if err != nil {
			t.Fatalf("ListMembersBySystemRole failed: %v", err)
		}
		if len(judges) != 1 || judges[0].Name != "Invited Bob" {
			t.Fatalf("expected 1 judge named 'Invited Bob', got %+v", judges)
		}
	})

	t.Run("departments.List and GetByID use fm.invited_name", func(t *testing.T) {
		list, err := deptsRepo.List(ctx, seedIDs.festID)
		if err != nil {
			t.Fatalf("departments.List failed: %v", err)
		}
		if len(list) != 1 || len(list[0].Heads) != 1 || list[0].Heads[0].Name != "Invited Alice" {
			t.Fatalf("expected 1 dept with head 'Invited Alice', got %+v", list)
		}

		dept, err := deptsRepo.GetByID(ctx, seedIDs.festID, seedIDs.deptID)
		if err != nil {
			t.Fatalf("departments.GetByID failed: %v", err)
		}
		if len(dept.Members) != 1 || dept.Members[0].Name != "Invited Alice" {
			t.Fatalf("expected 1 member named 'Invited Alice', got %+v", dept.Members)
		}
		if len(dept.Heads) != 1 || dept.Heads[0].Name != "Invited Alice" {
			t.Fatalf("expected 1 head named 'Invited Alice', got %+v", dept.Heads)
		}
	})

	t.Run("hospitality POC queries use fm.invited_name", func(t *testing.T) {
		elig, err := hospRepo.ResolveEligiblePOC(ctx, seedIDs.festID, seedIDs.memberID)
		if err != nil {
			t.Fatalf("ResolveEligiblePOC failed: %v", err)
		}
		if elig.Name != "Invited Alice" {
			t.Fatalf("expected POC name 'Invited Alice', got %q", elig.Name)
		}

		guests, err := hospRepo.ListGuests(ctx, seedIDs.festID, "")
		if err != nil {
			t.Fatalf("ListGuests failed: %v", err)
		}
		if len(guests) != 1 || len(guests[0].POCs) != 1 || guests[0].POCs[0].MemberName != "Invited Alice" {
			t.Fatalf("expected 1 guest with POC 'Invited Alice', got %+v", guests)
		}

		pocs, err := hospRepo.ListPOCs(ctx, seedIDs.guestID)
		if err != nil {
			t.Fatalf("ListPOCs failed: %v", err)
		}
		if len(pocs) != 1 || pocs[0].MemberName != "Invited Alice" {
			t.Fatalf("expected 1 POC named 'Invited Alice', got %+v", pocs)
		}

		poc, err := hospRepo.GetPOCByID(ctx, seedIDs.guestID, seedIDs.pocID)
		if err != nil {
			t.Fatalf("GetPOCByID failed: %v", err)
		}
		if poc.MemberName != "Invited Alice" {
			t.Fatalf("expected POC MemberName 'Invited Alice', got %q", poc.MemberName)
		}
	})

	t.Run("hospitality.ListItemsForFestTimeline queries hospitality_guest_timeline", func(t *testing.T) {
		items, err := hospRepo.ListItemsForFestTimeline(ctx, seedIDs.festID, "", nil, nil)
		if err != nil {
			t.Fatalf("ListItemsForFestTimeline failed: %v", err)
		}
		found := false
		for _, it := range items {
			if it.ID == seedIDs.timelineID && strings.Contains(it.Title, "Airport Pickup") {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected timeline item %s ('Airport Pickup') in results, got %+v", seedIDs.timelineID, items)
		}
	})

	t.Run("events.ListPendingApprovalEvents hydrates POCs via fm.invited_name", func(t *testing.T) {
		pending, err := eventsRepo.ListPendingApprovalEvents(ctx, seedIDs.festID)
		if err != nil {
			t.Fatalf("ListPendingApprovalEvents failed: %v", err)
		}
		if len(pending) != 1 {
			t.Fatalf("expected 1 pending event, got %d", len(pending))
		}
		if len(pending[0].POCs) != 1 || pending[0].POCs[0].Name == nil || *pending[0].POCs[0].Name != "Invited Alice" {
			t.Fatalf("expected 1 pending event POC named 'Invited Alice', got %+v", pending[0].POCs)
		}
	})
}

type p2002Fixture struct {
	userID     string
	festID     string
	memberID   string
	deptID     string
	guestID    string
	pocID      string
	timelineID string
	eventID    string
}

func seedP2002Fixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) p2002Fixture {
	t.Helper()
	var f p2002Fixture

	err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'alice@example.com', 'User Alice')
		RETURNING id::text
	`).Scan(&f.userID)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}

	now := time.Now().UTC()
	err = pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('p2002-fest', 'P2002 Fest', $1::uuid, $2, $3)
		RETURNING id::text
	`, f.userID, now, now.Add(48*time.Hour)).Scan(&f.festID)
	if err != nil {
		t.Fatalf("seed fest: %v", err)
	}

	err = pool.QueryRow(ctx, `
		INSERT INTO fest_members (fest_id, user_id, email, invited_name)
		VALUES ($1::uuid, $2::uuid, 'alice@example.com', 'Invited Alice')
		RETURNING id::text
	`, f.festID, f.userID).Scan(&f.memberID)
	if err != nil {
		t.Fatalf("seed fest_member: %v", err)
	}

	// Ensure organiser and judge system groups exist for this fest and assign Alice to both.
	var orgGroupID, judgeGroupID string
	err = pool.QueryRow(ctx, `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1::uuid, 'organiser', TRUE, TRUE)
		RETURNING id::text
	`, f.festID).Scan(&orgGroupID)
	if err != nil {
		t.Fatalf("seed organiser group: %v", err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1::uuid, 'judge', TRUE, FALSE)
		RETURNING id::text
	`, f.festID).Scan(&judgeGroupID)
	if err != nil {
		t.Fatalf("seed judge group: %v", err)
	}
	// Seed a second member for the judge system group (unique group per member constraint).
	var judgeUserID, judgeMemberID string
	err = pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'bob@example.com', 'User Bob')
		RETURNING id::text
	`).Scan(&judgeUserID)
	if err != nil {
		t.Fatalf("seed judge user: %v", err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO fest_members (fest_id, user_id, email, invited_name)
		VALUES ($1::uuid, $2::uuid, 'bob@example.com', 'Invited Bob')
		RETURNING id::text
	`, f.festID, judgeUserID).Scan(&judgeMemberID)
	if err != nil {
		t.Fatalf("seed judge fest_member: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO fest_member_groups (member_id, group_id)
		VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)
	`, f.memberID, orgGroupID, judgeMemberID, judgeGroupID)
	if err != nil {
		t.Fatalf("assign member groups: %v", err)
	}

	err = pool.QueryRow(ctx, `
		INSERT INTO fest_departments (fest_id, name, slug, created_by)
		VALUES ($1::uuid, 'Hospitality Dept', 'hospitality-dept', $2::uuid)
		RETURNING id::text
	`, f.festID, f.userID).Scan(&f.deptID)
	if err != nil {
		t.Fatalf("seed department: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO fest_department_members (department_id, member_id, is_head, added_by)
		VALUES ($1::uuid, $2::uuid, TRUE, $3::uuid)
	`, f.deptID, f.memberID, f.userID)
	if err != nil {
		t.Fatalf("seed department member: %v", err)
	}

	err = pool.QueryRow(ctx, `
		INSERT INTO hospitality_guests (fest_id, name, arriving_at, created_by)
		VALUES ($1::uuid, 'VIP Guest', $2, $3::uuid)
		RETURNING id::text
	`, f.festID, now.Add(2*time.Hour), f.userID).Scan(&f.guestID)
	if err != nil {
		t.Fatalf("seed hospitality guest: %v", err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO hospitality_guest_pocs (fest_id, guest_id, member_id, user_id, phone, is_primary, assigned_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, '+1234567890', TRUE, $4::uuid)
		RETURNING id::text
	`, f.festID, f.guestID, f.memberID, f.userID).Scan(&f.pocID)
	if err != nil {
		t.Fatalf("seed hospitality poc: %v", err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO hospitality_guest_timeline (fest_id, guest_id, title, location, scheduled_at, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Airport Pickup', 'Terminal 1', $3, 'planned', $4::uuid)
		RETURNING id::text
	`, f.festID, f.guestID, now.Add(time.Hour), f.userID).Scan(&f.timelineID)
	if err != nil {
		t.Fatalf("seed hospitality timeline item: %v", err)
	}

	err = pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by, publish_requested_by, publish_requested_at)
		VALUES ($1::uuid, 'pending-evt', 'Pending Event', 'pending_approval', 'public', 'solo', $2, $3, $4::uuid, $4::uuid, $5)
		RETURNING id::text
	`, f.festID, now.Add(4*time.Hour), now.Add(6*time.Hour), f.userID, now).Scan(&f.eventID)
	if err != nil {
		t.Fatalf("seed pending event: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO event_pocs (event_id, member_id)
		VALUES ($1::uuid, $2::uuid)
	`, f.eventID, f.memberID)
	if err != nil {
		t.Fatalf("seed event poc: %v", err)
	}

	return f
}
