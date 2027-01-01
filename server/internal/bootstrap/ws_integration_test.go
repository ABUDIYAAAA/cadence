package bootstrap_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/bootstrap"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/realtime"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

func startEphemeralRedis(t *testing.T) string {
	t.Helper()
	if url := strings.TrimSpace(os.Getenv("TEST_REDIS_URL")); url != "" {
		return url
	}

	redisBin, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server not found and TEST_REDIS_URL not set; skipping WebSocket bootstrap integration test")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port for redis-server: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cmd := exec.Command(redisBin,
		"--bind", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--save", "",
		"--appendonly", "no",
		"--daemonize", "no",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start redis-server: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	redisURL := "redis://" + addr + "/0"
	client := redis.NewClient(&redis.Options{Addr: addr})
	defer client.Close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		pingErr := client.Ping(ctx).Err()
		cancel()
		if pingErr == nil {
			return redisURL
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("ephemeral redis-server at %s did not become ready in time", addr)
	return ""
}

func TestWebSocketUpgradeThroughNewApplicationRouter(t *testing.T) {
	redisURL := startEphemeralRedis(t)

	t.Setenv("PORT", "8080")
	t.Setenv("APP_ENV", "test")
	t.Setenv("FRONTEND_URL", "http://localhost:3000")
	t.Setenv("DATABASE_URL", "postgres://user:pass@127.0.0.1:54321/lms?sslmode=disable&connect_timeout=1")
	t.Setenv("REDIS_URL", redisURL)
	t.Setenv("RABBITMQ_URL", "")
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
		t.Fatalf("bootstrap.NewApplication failed: %v", err)
	}
	defer app.DB.Close()
	defer app.Redis.Close()

	// Allow /api/v3/ws past RequireDBMiddleware without needing a live PostgreSQL instance.
	app.DBState.MarkReady(nil)

	const (
		userID   = "ws-regression-user"
		deviceID = "ws-regression-device"
	)

	ticketStore := realtime.NewRedisTicketStore(app.Redis)
	ticket, err := ticketStore.Issue(ctx, userID, deviceID, 30*time.Second)
	if err != nil {
		t.Fatalf("issue ws ticket: %v", err)
	}

	cookieRec := httptest.NewRecorder()
	app.CookieManager.SetSignedCookie(cookieRec, ratelimit.DeviceIDCookieName, deviceID, time.Hour)
	var cookieHeader string
	for _, c := range cookieRec.Result().Cookies() {
		if c.Name == ratelimit.DeviceIDCookieName {
			cookieHeader = c.Name + "=" + c.Value
		}
	}
	if cookieHeader == "" {
		t.Fatal("failed to construct signed device cookie")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v3/ws?ticket=" + ticket
	headers := http.Header{
		"Origin": {"http://localhost:3000"},
		"Cookie": {cookieHeader},
	}

	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("expected WebSocket upgrade through full bootstrap router to succeed (101), got status=%d err=%v", status, err)
	}
	defer conn.Close()

	if resp == nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected HTTP 101 Switching Protocols, got %v", resp)
	}
}
