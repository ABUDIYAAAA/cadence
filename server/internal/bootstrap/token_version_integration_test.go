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
	tvStore := auth.NewTokenVersionStore(rdb)
	authRepo := auth.NewRepository(pool)
	authSvc := auth.NewService(authRepo, nil, cfg).WithTokenVersionStore(tvStore)

	const (
		userID   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		deviceID = "dev-h18-1"
	)
	user, err := authRepo.UpsertUser(ctx, userID, "tv-h18@example.com", "TV User")
	if err != nil {
		t.Fatalf("upsert user: %v", err)
	}
	if user.TokenVersion != 1 {
		t.Fatalf("expected initial token_version=1, got %d", user.TokenVersion)
	}

	rawRefresh := "refresh-h18-token"
	if _, err := authRepo.CreateRefreshToken(ctx, userID, deviceID, utils.HashToken(rawRefresh), nil, nil, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create refresh token: %v", err)
	}

	tokV1, err := utils.GenerateAccessTokenWithDevice(userID, user.Email, "", deviceID, 1, cfg.JWTAccessSecret, cfg.JWTAccessExpiry)
	if err != nil {
		t.Fatalf("generate v1 token: %v", err)
	}

	mw := auth.AuthMiddlewareWithStore(cfg, cookieMgr, tvStore)
	call := func(handler http.Handler, tok string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/protected", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		seed := httptest.NewRecorder()
		cookieMgr.SetSignedCookie(seed, ratelimit.DeviceIDCookieName, deviceID, time.Hour)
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

	// 1. Fresh v1 token is accepted.
	if code := call(okHandler, tokV1); code != http.StatusOK {
		t.Fatalf("expected 200 for valid v1 token, got %d", code)
	}

	// 2. Logout increments DB token_version -> 2 and updates Redis.
	if err := authSvc.Logout(ctx, rawRefresh); err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	after, err := authRepo.GetUserByID(ctx, userID)
	if err != nil {
		t.Fatalf("get user after logout: %v", err)
	}
	if after.TokenVersion != 2 {
		t.Fatalf("expected token_version=2 after logout, got %d", after.TokenVersion)
	}

	// 3. Old v1 token is immediately rejected with 401.
	if code := call(okHandler, tokV1); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked v1 token, got %d", code)
	}

	// 4. Newly issued v2 token succeeds.
	tokV2, err := utils.GenerateAccessTokenWithDevice(userID, user.Email, "", deviceID, 2, cfg.JWTAccessSecret, cfg.JWTAccessExpiry)
	if err != nil {
		t.Fatalf("generate v2 token: %v", err)
	}
	if code := call(okHandler, tokV2); code != http.StatusOK {
		t.Fatalf("expected 200 for valid v2 token, got %d", code)
	}

	// 5. Redis error fails closed with 503 (no DB fallback).
	downRDB := redis.NewClient(redisOpts)
	_ = downRDB.Close()
	downHandler := auth.AuthMiddlewareWithStore(cfg, cookieMgr, auth.NewTokenVersionStore(downRDB))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	if code := call(downHandler, tokV2); code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when Redis is unavailable (fail closed), got %d", code)
	}
}
