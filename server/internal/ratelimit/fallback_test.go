package ratelimit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestAllowOrLocal_FallbackEnforcesLimitWhenRedisDown(t *testing.T) {
	// Close the client immediately so Redis calls fail fast with ErrClosed (simulating outage).
	deadClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:56379"})
	_ = deadClient.Close()

	limiter := NewLimiter(deadClient)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		res := limiter.AllowOrLocal(ctx, "test:fallback:key", 3, time.Minute)
		if !res.Allowed {
			t.Fatalf("expected request %d to be allowed by local fallback", i+1)
		}
	}
	res := limiter.AllowOrLocal(ctx, "test:fallback:key", 3, time.Minute)
	if res.Allowed {
		t.Fatal("expected 4th request to be rate-limited by local fallback when Redis is down")
	}
}

func TestRateLimitMiddleware_UnverifiedAuthRoutesCappedIncludingRefresh(t *testing.T) {
	deadClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:56379"})
	_ = deadClient.Close()

	limiter := NewLimiter(deadClient)
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mw := RateLimitMiddleware(limiter, nil, nil, nil)(okHandler)

	paths := []string{"/api/v3/auth/login", "/api/v3/auth/callback", "/api/v3/auth/refresh"}
	for idx, path := range paths {
		remoteAddr := "203.0.113." + string(rune('1'+idx)) + ":12345"
		for i := int64(0); i < DefaultAuthUnverifiedIPLimit; i++ {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.RemoteAddr = remoteAddr
			rec := httptest.NewRecorder()
			mw.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s request %d: expected 200, got %d", path, i+1, rec.Code)
			}
		}
		// Next request without _did cookie must be blocked with 429 (not allowed up to 30,000 campusLimit).
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s request %d: expected 429 after unverified IP cap (%d), got %d",
				path, DefaultAuthUnverifiedIPLimit+1, DefaultAuthUnverifiedIPLimit, rec.Code)
		}
	}
}
