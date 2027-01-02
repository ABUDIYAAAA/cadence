package bootstrap_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/redis/go-redis/v9"
)

func TestSYSHIGH18_TokenVersionRevocationAndFailClosed(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)
	redisAddr := startEphemeralRedis(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	redisOpts, err := redis.ParseURL(redisAddr)
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	rdb := redis.NewClient(redisOpts)
	defer func() { _ = rdb.Close() }()

	cfg := &config.Config{
		JWTAccessSecret:  "test-access-secret-32-bytes-long!!",
		JWTAccessExpiry:  15 * time.Minute,
		JWTRefreshExpiry: 24 * time.Hour,
	}
	cookieMgr := utils.NewCookieManager("test-cookie-secret-32-bytes-long", "", false, "lax")
	deviceMW := ratelimit.DeviceIDMiddleware(cookieMgr)
	authRepo := auth.NewRepository(pool)
	tvStore := auth.NewTokenVersionStore(rdb).WithDBLookup(authRepo.GetTokenVersion)
	authSvc := auth.NewService(authRepo, nil, cfg).WithTokenVersionStore(tvStore)

	var disconnectedDevices []string
	var disconnectedUsers []string
	authSvc.WithUserDeviceDisconnectHook(func(_ context.Context, _, devID string) {
		disconnectedDevices = append(disconnectedDevices, devID)
	}).WithUserDisconnectHook(func(_ context.Context, uid string) {
		disconnectedUsers = append(disconnectedUsers, uid)
	})

	const (
		userID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		devA   = "dev-h18-a"
		devB   = "dev-h18-b"
	)
	user, err := authRepo.UpsertUser(ctx, userID, "tv-h18@example.com", "TV User")
	if err != nil {
		t.Fatalf("upsert user: %v", err)
	}
	if user.TokenVersion != 1 {
		t.Fatalf("expected initial token_version=1, got %d", user.TokenVersion)
	}

	rawRefreshA := "refresh-h18-token-a"
	rawRefreshB := "refresh-h18-token-b"
	if _, err := authRepo.CreateRefreshToken(ctx, userID, devA, utils.HashToken(rawRefreshA), nil, nil, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create refresh token A: %v", err)
	}
	if _, err := authRepo.CreateRefreshToken(ctx, userID, devB, utils.HashToken(rawRefreshB), nil, nil, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create refresh token B: %v", err)
	}

	tokAv1, err := utils.GenerateAccessTokenWithDevice(userID, user.Email, "", devA, 1, cfg.JWTAccessSecret, cfg.JWTAccessExpiry)
	if err != nil {
		t.Fatalf("generate devA v1 token: %v", err)
	}
	tokBv1, err := utils.GenerateAccessTokenWithDevice(userID, user.Email, "", devB, 1, cfg.JWTAccessSecret, cfg.JWTAccessExpiry)
	if err != nil {
		t.Fatalf("generate devB v1 token: %v", err)
	}

	mw := auth.AuthMiddlewareWithStore(cfg, cookieMgr, tvStore)
	call := func(handler http.Handler, devID, tok string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/protected", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		seed := httptest.NewRecorder()
		cookieMgr.SetSignedCookie(seed, ratelimit.DeviceIDCookieName, devID, time.Hour)
		for _, c := range seed.Result().Cookies() {
			req.AddCookie(c)
		}
		rr := httptest.NewRecorder()
		deviceMW(handler).ServeHTTP(rr, req)
		return rr.Code
	}
	okHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Fresh v1 tokens on both devices are accepted.
	if code := call(okHandler, devA, tokAv1); code != http.StatusOK {
		t.Fatalf("expected 200 for valid devA v1 token, got %d", code)
	}
	if code := call(okHandler, devB, tokBv1); code != http.StatusOK {
		t.Fatalf("expected 200 for valid devB v1 token, got %d", code)
	}

	// 2. V2-CRIT-02: Logout on devA revokes ONLY devA; token_version stays 1 and devB stays 200.
	if err := authSvc.Logout(ctx, rawRefreshA); err != nil {
		t.Fatalf("logout devA failed: %v", err)
	}
	afterLogout, err := authRepo.GetUserByID(ctx, userID)
	if err != nil {
		t.Fatalf("get user after logout: %v", err)
	}
	if afterLogout.TokenVersion != 1 {
		t.Fatalf("expected global token_version to remain 1 on single-device logout, got %d", afterLogout.TokenVersion)
	}
	if code := call(okHandler, devA, tokAv1); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for logged-out devA token, got %d", code)
	}
	if code := call(okHandler, devB, tokBv1); code != http.StatusOK {
		t.Fatalf("expected devB to remain 200 after devA logout, got %d", code)
	}
	if len(disconnectedDevices) != 1 || disconnectedDevices[0] != devA {
		t.Fatalf("expected only devA WS disconnect, got %+v", disconnectedDevices)
	}

	// 3. RevokeAllSessions bumps global token_version -> 2 and disconnects user globally.
	if _, err := authSvc.RevokeAllSessions(ctx, userID); err != nil {
		t.Fatalf("revoke all sessions failed: %v", err)
	}
	afterAll, err := authRepo.GetUserByID(ctx, userID)
	if err != nil {
		t.Fatalf("get user after revoke all: %v", err)
	}
	if afterAll.TokenVersion != 2 {
		t.Fatalf("expected token_version=2 after RevokeAllSessions, got %d", afterAll.TokenVersion)
	}
	if code := call(okHandler, devB, tokBv1); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked devB v1 token, got %d", code)
	}
	if len(disconnectedUsers) != 1 || disconnectedUsers[0] != userID {
		t.Fatalf("expected global WS disconnect for userID, got %+v", disconnectedUsers)
	}

	// 4. V2-HIGH-03: Flush Redis -> redis.Nil falls back to Postgres and still rejects v1!
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flush redis: %v", err)
	}
	if code := call(okHandler, devB, tokBv1); code != http.StatusUnauthorized {
		t.Fatalf("V2-HIGH-03: expected 401 after Redis flush via Postgres fallback, got %d", code)
	}

	// 5. Newly issued v2 token succeeds after cache re-hydration.
	tokBv2, err := utils.GenerateAccessTokenWithDevice(userID, user.Email, "", devB, 2, cfg.JWTAccessSecret, cfg.JWTAccessExpiry)
	if err != nil {
		t.Fatalf("generate devB v2 token: %v", err)
	}
	if code := call(okHandler, devB, tokBv2); code != http.StatusOK {
		t.Fatalf("expected 200 for valid devB v2 token, got %d", code)
	}

	// 6. Redis transport error fails closed with 503.
	downRDB := redis.NewClient(redisOpts)
	_ = downRDB.Close()
	downHandler := auth.AuthMiddlewareWithStore(cfg, cookieMgr, auth.NewTokenVersionStore(downRDB).WithDBLookup(authRepo.GetTokenVersion))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	if code := call(downHandler, devB, tokBv2); code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when Redis is unavailable (fail closed), got %d", code)
	}
}
