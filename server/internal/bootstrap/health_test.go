package bootstrap_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"devclubxnst.com/cadence/internal/bootstrap"
	"devclubxnst.com/cadence/internal/config"
)

func TestHealthHandler_DegradedWhenDependenciesUnavailable(t *testing.T) {
	cfg := &config.Config{Env: "test", MailEnabled: true}

	t.Run("returns degraded status without crashing when all dependencies are nil", func(t *testing.T) {
		handler := bootstrap.HealthHandler(cfg, nil, nil, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v3/health", nil)
		rec := httptest.NewRecorder()

		// Execute handler - MUST NOT PANIC or crash
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected HTTP 200 OK, got %d", rec.Code)
		}

		var resp map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse JSON response: %v", err)
		}

		if resp["status"] != "degraded" {
			t.Errorf("expected status 'degraded', got %q", resp["status"])
		}
		if resp["postgres"] != "down" {
			t.Errorf("expected postgres 'down', got %q", resp["postgres"])
		}
		if resp["redis"] != "down" {
			t.Errorf("expected redis 'down', got %q", resp["redis"])
		}
		if resp["rabbitmq"] != "down" {
			t.Errorf("expected rabbitmq 'down', got %q", resp["rabbitmq"])
		}
		if resp["env"] != "test" {
			t.Errorf("expected env 'test', got %q", resp["env"])
		}
	})
}

func TestRequireDBMiddleware_Returns500UntilReady(t *testing.T) {
	dbState := bootstrap.NewDBState(false)
	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})

	handler := bootstrap.RequireDBMiddleware(dbState)(next)

	t.Run("returns 500 when db is not ready", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/api/v3/fests/my", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected HTTP 500, got %d", rec.Code)
		}
		if nextCalled {
			t.Fatal("expected downstream handler not to be called while degraded")
		}
		var resp map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse JSON response: %v", err)
		}
		if resp["error"] == "" {
			t.Fatal("expected non-empty error message")
		}
	})

	t.Run("allows OPTIONS preflight while degraded", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodOptions, "/api/v3/fests/my", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || !nextCalled {
			t.Fatalf("expected OPTIONS to pass through, got status %d (nextCalled=%v)", rec.Code, nextCalled)
		}
	})

	t.Run("allows requests once db becomes ready", func(t *testing.T) {
		dbState.MarkReady(nil)
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/api/v3/fests/my", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || !nextCalled {
			t.Fatalf("expected request to succeed once ready, got status %d (nextCalled=%v)", rec.Code, nextCalled)
		}
	})
}

func TestNewApplication_StartsDegradedWhenDBUnreachable(t *testing.T) {
	t.Setenv("PORT", "8080")
	t.Setenv("APP_ENV", "test")
	t.Setenv("FRONTEND_URL", "http://localhost:3000")
	t.Setenv("DATABASE_URL", "postgres://user:pass@127.0.0.1:54321/lms?sslmode=disable&connect_timeout=1")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:56379/0?dial_timeout=1s")
	t.Setenv("RABBITMQ_URL", "amqp://guest:guest@127.0.0.1:55672/")
	t.Setenv("MAIL_ENABLED", "false")
	t.Setenv("BACKUP_DISABLED", "true")
	t.Setenv("JWT_ACCESS_SECRET", "test-access-secret-32-bytes-minimum!!")
	t.Setenv("JWT_ACCESS_EXPIRY", "15m")
	t.Setenv("JWT_REFRESH_EXPIRY", "168h")
	t.Setenv("COOKIE_SECRET", "test-cookie-secret-32-bytes-minimum!!")
	t.Setenv("COOKIE_SAMESITE", "lax")
	t.Setenv("KAEL_CLIENT_ID", "test-client-id")
	t.Setenv("KAEL_CLIENT_SECRET", "test-client-secret")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app, err := bootstrap.NewApplication(ctx)
	if err != nil {
		t.Fatalf("expected NewApplication to start in degraded mode when DB is unreachable, got error: %v", err)
	}
	defer app.DB.Close()
	defer app.Redis.Close()

	if !app.IsDegraded() {
		t.Fatal("expected app.IsDegraded() to be true when DB is unreachable")
	}

	// /api/v3/health should return 200 with status=degraded and postgres=down
	healthReq := httptest.NewRequest(http.MethodGet, "/api/v3/health", nil)
	healthRec := httptest.NewRecorder()
	app.Router.ServeHTTP(healthRec, healthReq)

	if healthRec.Code != http.StatusOK {
		t.Fatalf("expected /api/v3/health to return 200, got %d", healthRec.Code)
	}
	var healthResp map[string]string
	if err := json.Unmarshal(healthRec.Body.Bytes(), &healthResp); err != nil {
		t.Fatalf("failed to parse health JSON: %v", err)
	}
	if healthResp["status"] != "degraded" {
		t.Errorf("expected health status 'degraded', got %q", healthResp["status"])
	}
	if healthResp["postgres"] != "down" {
		t.Errorf("expected health postgres 'down', got %q", healthResp["postgres"])
	}
	if healthResp["rabbitmq"] != "down" {
		t.Errorf("expected health rabbitmq 'down' even when MAIL_ENABLED=false, got %q", healthResp["rabbitmq"])
	}

	// Other API endpoints should return 500 until DB comes up
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/check-slug?slug=test", nil)
	apiRec := httptest.NewRecorder()
	app.Router.ServeHTTP(apiRec, apiReq)

	if apiRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected /api/v3/fests/check-slug to return 500 while DB is down, got %d (body: %s)", apiRec.Code, apiRec.Body.String())
	}
}
