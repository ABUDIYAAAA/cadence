package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"

	"devclubxnst.com/cadence/internal/database"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/hospitality"
	"devclubxnst.com/cadence/internal/modules/judging"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/modules/tasks"
	"devclubxnst.com/cadence/pkg/utils"
)

func startHubTestPostgres(t *testing.T) string {
	t.Helper()
	if url := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); url != "" {
		return url
	}
	initdbBin, err := exec.LookPath("initdb")
	if err != nil {
		t.Skip("initdb not found and TEST_DATABASE_URL not set; skipping hub endpoints integration test")
	}
	pgctlBin, err := exec.LookPath("pg_ctl")
	if err != nil {
		t.Skip("pg_ctl not found and TEST_DATABASE_URL not set; skipping hub endpoints integration test")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	dataDir := filepath.Join(t.TempDir(), "pgdata")
	if out, err := exec.Command(initdbBin, "-D", dataDir, "-U", "postgres", "--auth=trust", "--no-locale", "--encoding=UTF8").CombinedOutput(); err != nil {
		t.Fatalf("initdb failed: %v\n%s", err, out)
	}
	logFile := filepath.Join(t.TempDir(), "postgres.log")
	opts := fmt.Sprintf("-p %d -h 127.0.0.1 -k ''", port)
	if out, err := exec.Command(pgctlBin, "-D", dataDir, "-l", logFile, "-o", opts, "start").CombinedOutput(); err != nil {
		logBytes, _ := os.ReadFile(logFile)
		t.Fatalf("pg_ctl start failed: %v\n%s\n%s", err, out, string(logBytes))
	}
	t.Cleanup(func() {
		_ = exec.Command(pgctlBin, "-D", dataDir, "-m", "immediate", "stop").Run()
	})
	return fmt.Sprintf("postgres://postgres@127.0.0.1:%d/postgres?sslmode=disable", port)
}

func runHubTestMigrations(t *testing.T, dsn string) {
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
	defer func() { _, _ = m.Close() }()
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("apply migrations: %v", err)
	}
}

func TestHubEndpoints_SchemaAndAuthz(t *testing.T) {
	dsn := startHubTestPostgres(t)
	runHubTestMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(pool, nil, nil)
	tasksRepo := tasks.NewRepository(pool, nil)
	judgingRepo := judging.NewRepository(pool)
	checkinsRepo := checkins.NewRepository(pool)
	checkinsSvc := checkins.NewService(checkinsRepo, festsSvc, checkins.NewTicketSigner("test-secret-32-bytes-minimum-1234"))
	hospRepo := hospitality.NewRepository(pool)
	notifRepo := notifications.NewRepository(pool)
	chatRepo := chat.NewRepository(pool, nil).WithAudience(festsRepo, eventsRepo)
	chatSvc := chat.NewService(chatRepo, festsSvc, nil, nil, nil, logger)
	auditRepo := auditMod.NewRepository(pool)

	fakeAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid := r.Header.Get("X-Test-User-ID")
			email := r.Header.Get("X-Test-User-Email")
			if uid == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			c := auth.WithUserClaims(r.Context(), &utils.AccessTokenClaims{
				UserID: uid,
				Email:  email,
			})
			next.ServeHTTP(w, r.WithContext(c))
		})
	}

	router := chi.NewRouter()
	router.Route("/api/v3", func(r chi.Router) {
		registerHubRoutes(r, hubDeps{
			festsService:    festsSvc,
			festsRepo:       festsRepo,
			eventsRepo:      eventsRepo,
			tasksRepo:       tasksRepo,
			judgingRepo:     judgingRepo,
			checkinsRepo:    checkinsRepo,
			checkinsService: checkinsSvc,
			hospRepo:        hospRepo,
			notifRepo:       notifRepo,
			chatService:     chatSvc,
			auditRepo:       auditRepo,
			logger:          logger,
		}, fakeAuth)
	})

	doReq := func(method, path, userID, email string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-Test-User-ID", userID)
		req.Header.Set("X-Test-User-Email", email)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}

	// Seed users
	var ownerID, partID string
	for _, u := range []struct {
		email string
		dst   *string
	}{
		{"hub-owner@example.com", &ownerID},
		{"hub-part@example.com", &partID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'Hub User')
			RETURNING id::text
		`, u.email).Scan(u.dst); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Create active fest via fests service so system RBAC groups are seeded properly.
	festSlug := "hub-test-fest"
	fest, err := festsSvc.CreateFest(ctx, ownerID, "hub-owner@example.com", fests.CreateFestRequest{
		Name: "Hub Test Fest",
		Slug: &festSlug,
	})
	if err != nil {
		t.Fatalf("create fest: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE fests SET status = 'active' WHERE id = $1::uuid`, fest.ID); err != nil {
		t.Fatalf("activate fest: %v", err)
	}
	partGroupID, err := festsRepo.GetSystemGroupID(ctx, fest.ID, fests.SystemGroupParticipant)
	if err != nil {
		t.Fatalf("get participant group: %v", err)
	}
	partName := "Hub Participant"
	if _, err := festsSvc.AddMember(ctx, festSlug, ownerID, fests.AddMemberRequest{
		Email:    "hub-part@example.com",
		Name:     &partName,
		GroupIDs: []string{partGroupID},
	}); err != nil {
		t.Fatalf("add participant member: %v", err)
	}
	var partMemberID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM fest_members WHERE fest_id = $1::uuid AND user_id = $2::uuid`, fest.ID, partID).Scan(&partMemberID); err != nil {
		t.Fatalf("lookup participant member id: %v", err)
	}

	now := time.Now().UTC()

	// Seed events: public published, restricted hidden, restricted allowlisted, pending approval
	var pubEvID, restrHiddenID, restrAllowID, pendingEvID string
	seedEvent := func(slug, name, status, vis string) string {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, description, venue, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, $2, $3, 'hubneedle desc', 'Hall A', $4, $5, 'team', $6, $7, $8::uuid)
			RETURNING id::text
		`, fest.ID, slug, name, status, vis, now, now.Add(2*time.Hour), ownerID).Scan(&id); err != nil {
			t.Fatalf("seed event %s: %v", slug, err)
		}
		return id
	}
	pubEvID = seedEvent("hub-pub", "Hubneedle Public", "published", "public")
	restrHiddenID = seedEvent("hub-restr-hidden", "Hubneedle Secret", "published", "restricted")
	restrAllowID = seedEvent("hub-restr-allow", "Hubneedle VIP", "published", "restricted")
	pendingEvID = seedEvent("hub-pending", "Hubneedle Pending", "pending_approval", "public")
	_ = restrHiddenID

	if _, err := pool.Exec(ctx, `
		INSERT INTO event_allowed_users (event_id, email, user_id)
		VALUES ($1::uuid, 'hub-part@example.com', $2::uuid)
	`, restrAllowID, partID); err != nil {
		t.Fatalf("seed restricted allowlist: %v", err)
	}

	// Seed lazy-imported team with leader_id IS NULL (V2-HIGH-10)
	var nullLeaderTeamID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_teams (event_id, name, join_code, leader_id, leader_email)
		VALUES ($1::uuid, 'Orphan Leader Team', 'ORPH01', NULL, 'missing-leader@example.com')
		RETURNING id::text
	`, pubEvID).Scan(&nullLeaderTeamID); err != nil {
		t.Fatalf("seed null-leader team: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO event_team_members (team_id, event_id, user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid)
	`, nullLeaderTeamID, pubEvID, partID); err != nil {
		t.Fatalf("seed team member: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO event_registrations (event_id, team_id, registered_by, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'confirmed')
	`, pubEvID, nullLeaderTeamID, partID); err != nil {
		t.Fatalf("seed registration: %v", err)
	}

	// Seed unread notification + assigned task
	if _, err := pool.Exec(ctx, `
		INSERT INTO notifications (user_id, fest_id, type, title, body)
		VALUES ($1::uuid, $2::uuid, 'fest_announcement', 'Hello', 'Unread body')
	`, partID, fest.ID); err != nil {
		t.Fatalf("seed notification: %v", err)
	}
	var taskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_tasks (fest_id, title, status, priority, linked_type, linked_id, deadline, created_by)
		VALUES ($1::uuid, 'Hubneedle Overdue Task', 'todo', 'high', 'event', $2::uuid, $3, $4::uuid)
		RETURNING id::text
	`, fest.ID, pubEvID, now.Add(-24*time.Hour), ownerID).Scan(&taskID); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO fest_task_assignees (task_id, member_id)
		VALUES ($1::uuid, $2::uuid)
	`, taskID, partMemberID); err != nil {
		t.Fatalf("seed task assignee: %v", err)
	}

	// Seed chat channels: 1 readable by all fest members, 1 private (V2-CRIT-01)
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_channels (fest_id, slug, name, description, scope_type, allow_read_all_fest, created_by)
		VALUES
			($1::uuid, 'hub-public-chat', 'Hubneedle Public Chat', 'open', 'fest', TRUE, $2::uuid),
			($1::uuid, 'hub-private-chat', 'Hubneedle Private Chat', 'secret', 'fest', FALSE, $2::uuid)
	`, fest.ID, ownerID); err != nil {
		t.Fatalf("seed chat channels: %v", err)
	}

	// Seed approvals inbox items
	if _, err := pool.Exec(ctx, `
		INSERT INTO fest_announcements (fest_id, title, body, category, status, created_by)
		VALUES ($1::uuid, 'Pending Fest Ann', 'Body', 'general', 'pending_approval', $2::uuid)
	`, fest.ID, ownerID); err != nil {
		t.Fatalf("seed fest announcement: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO event_announcements (fest_id, event_id, title, body, category, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Pending Event Ann', 'Body', 'general', 'pending_approval', $3::uuid)
	`, fest.ID, pendingEvID, ownerID); err != nil {
		t.Fatalf("seed event announcement: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO task_budget_items (fest_id, task_id, title, amount, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Pending Task Budget', 50.00, 'pending_approval', $3::uuid)
	`, fest.ID, taskID, ownerID); err != nil {
		t.Fatalf("seed task budget item: %v", err)
	}
	var guestID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO hospitality_guests (fest_id, name, organization, status, created_by)
		VALUES ($1::uuid, 'Hubneedle Guest', 'Acme', 'expected', $2::uuid)
		RETURNING id::text
	`, fest.ID, ownerID).Scan(&guestID); err != nil {
		t.Fatalf("seed hospitality guest: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO hospitality_budget_items (fest_id, guest_id, title, amount, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Pending Hosp Budget', 120.00, 'pending_approval', $3::uuid)
	`, fest.ID, guestID, ownerID); err != nil {
		t.Fatalf("seed hospitality budget item: %v", err)
	}

	// Seed judging round without rubric for V2-CRIT-07
	var roundID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_judging_rounds (fest_id, event_id, name, round_order, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'Round 1', 1, 'active', $3::uuid)
		RETURNING id::text
	`, fest.ID, pubEvID, ownerID).Scan(&roundID); err != nil {
		t.Fatalf("seed judging round: %v", err)
	}

	// Seed audit log row for /activity
	if _, err := pool.Exec(ctx, `
		INSERT INTO audit_logs (id, fest_id, actor_id, actor_email, action, target_type, target_id, description)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'hub-owner@example.com', 'fest.created', 'fest', $1::text, 'Created hub test fest')
	`, fest.ID, ownerID); err != nil {
		t.Fatalf("seed audit log: %v", err)
	}

	t.Run("GET /me/dashboard returns team with leader_id IS NULL (V2-HIGH-10)", func(t *testing.T) {
		rr := doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/me/dashboard", partID, "hub-part@example.com")
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
		}
		var body myFestDashboardResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if body.UnreadNotifications != 1 {
			t.Fatalf("expected unread_notifications=1, got %d", body.UnreadNotifications)
		}
		if len(body.Teams) != 1 || body.Teams[0].ID != nullLeaderTeamID || body.Teams[0].IsLeader {
			t.Fatalf("expected null-leader team returned with is_leader=false, got %+v", body.Teams)
		}
		if len(body.Registrations) != 1 {
			t.Fatalf("expected 1 registration, got %d", len(body.Registrations))
		}
		if len(body.AssignedTasks) != 1 {
			t.Fatalf("expected 1 assigned task, got %d", len(body.AssignedTasks))
		}
	})

	t.Run("GET /approvals/pending aggregates all 5 queues and enforces authz", func(t *testing.T) {
		if rr := doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/approvals/pending", partID, "hub-part@example.com"); rr.Code != http.StatusForbidden {
			t.Fatalf("expected participant 403, got %d", rr.Code)
		}
		rr := doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/approvals/pending", ownerID, "hub-owner@example.com")
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
		}
		var body pendingApprovalsResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if body.Counts.Total != 5 || body.Counts.Events != 1 || body.Counts.FestAnnouncements != 1 || body.Counts.EventAnnouncements != 1 || body.Counts.TaskBudgetItems != 1 || body.Counts.HospitalityBudgetItems != 1 {
			t.Fatalf("unexpected pending counts: %+v", body.Counts)
		}
	})

	t.Run("GET /events/{slug}/readiness accurately checks judging_rubrics criteria (V2-CRIT-07)", func(t *testing.T) {
		getRubricCheck := func() (readinessCheck, readinessCheck) {
			rr := doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/events/hub-pub/readiness", ownerID, "hub-owner@example.com")
			if rr.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
			}
			var body eventReadinessResponse
			if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			var rubric, overdue readinessCheck
			for _, c := range body.Checks {
				if c.Key == "judging_rubric" {
					rubric = c
				}
				if c.Key == "overdue_tasks" {
					overdue = c
				}
			}
			return rubric, overdue
		}

		rubric, overdue := getRubricCheck()
		if rubric.Passed {
			t.Fatal("V2-CRIT-07: expected judging_rubric.passed=false when round has no rubric/criteria")
		}
		if overdue.Passed {
			t.Fatal("expected overdue_tasks.passed=false when an overdue task is linked")
		}

		var rubricID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO judging_rubrics (fest_id, event_id, round_id, scoring_mode, target_max_score, created_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'simple', 100.00, $4::uuid)
			RETURNING id::text
		`, fest.ID, pubEvID, roundID, ownerID).Scan(&rubricID); err != nil {
			t.Fatalf("seed judging rubric: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO judging_rubric_criteria (rubric_id, name, min_score, max_score, weight)
			VALUES ($1::uuid, 'Innovation', 0, 100, 1)
		`, rubricID); err != nil {
			t.Fatalf("seed rubric criterion: %v", err)
		}

		rubric, _ = getRubricCheck()
		if !rubric.Passed {
			t.Fatal("expected judging_rubric.passed=true after adding rubric criterion")
		}
	})

	t.Run("GET /search enforces restricted event visibility and private chat channels (V2-CRIT-01)", func(t *testing.T) {
		parseTitles := func(rr *httptest.ResponseRecorder) map[string]bool {
			if rr.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
			}
			var body struct {
				Results []struct {
					Kind  string `json:"kind"`
					Title string `json:"title"`
				} `json:"results"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode search response: %v", err)
			}
			out := make(map[string]bool, len(body.Results))
			for _, it := range body.Results {
				out[it.Kind+":"+it.Title] = true
			}
			return out
		}

		partHits := parseTitles(doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/search?q=Hubneedle", partID, "hub-part@example.com"))
		if !partHits["event:Hubneedle Public"] {
			t.Fatalf("participant should see public event, got %+v", partHits)
		}
		if !partHits["event:Hubneedle VIP"] {
			t.Fatalf("participant should see allowlisted restricted event, got %+v", partHits)
		}
		if partHits["event:Hubneedle Secret"] {
			t.Fatalf("V2-CRIT-01: participant must NOT see non-allowlisted restricted event, got %+v", partHits)
		}
		if partHits["event:Hubneedle Pending"] {
			t.Fatalf("participant must NOT see pending_approval event, got %+v", partHits)
		}
		if !partHits["channel:Hubneedle Public Chat"] {
			t.Fatalf("participant should see public chat channel, got %+v", partHits)
		}
		if partHits["channel:Hubneedle Private Chat"] {
			t.Fatalf("V2-CRIT-01: participant must NOT see private chat channel, got %+v", partHits)
		}

		ownerHits := parseTitles(doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/search?q=Hubneedle", ownerID, "hub-owner@example.com"))
		if !ownerHits["event:Hubneedle Secret"] || !ownerHits["channel:Hubneedle Private Chat"] {
			t.Fatalf("owner should see all events and channels, got %+v", ownerHits)
		}
	})

	t.Run("GET /activity returns audit entries via audit.Repository and enforces authz", func(t *testing.T) {
		if rr := doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/activity", partID, "hub-part@example.com"); rr.Code != http.StatusForbidden {
			t.Fatalf("expected participant 403, got %d", rr.Code)
		}
		rr := doReq(http.MethodGet, "/api/v3/fests/"+festSlug+"/activity", ownerID, "hub-owner@example.com")
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
		}
		var body struct {
			Items []struct {
				Action string `json:"action"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode activity response: %v", err)
		}
		if len(body.Items) == 0 {
			t.Fatal("expected at least 1 audit log entry")
		}
	})
}
