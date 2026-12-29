package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/pkg/utils"
)

func TestAuthMiddleware(t *testing.T) {
	cfg := &config.Config{
		JWTAccessSecret: "test-access-secret-32-bytes-long",
		JWTAccessExpiry: 15 * time.Minute,
	}
	cm := utils.NewCookieManager("test-cookie-secret-32-bytes-long", "", false, "lax")
	mw := AuthMiddleware(cfg, cm)

	validToken, err := utils.GenerateAccessToken("user-123", "alice@example.com", "", 1, cfg.JWTAccessSecret, time.Hour)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	wrongSecretToken, err := utils.GenerateAccessToken("user-123", "alice@example.com", "", 1, "different-secret-32-bytes-long!!", time.Hour)
	if err != nil {
		t.Fatalf("generate wrong secret token: %v", err)
	}

	protected := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := GetUserID(r.Context())
		if !ok || uid != "user-123" {
			t.Errorf("GetUserID = (%q, %v), want (user-123, true)", uid, ok)
		}
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("missing token returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("valid bearer access token passes", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+validToken)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("valid signed cookie passes", func(t *testing.T) {
		seed := httptest.NewRecorder()
		cm.SetSignedCookie(seed, utils.AccessTokenCookieName, validToken, time.Hour)
		req := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
		for _, c := range seed.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("rejects token signed with wrong secret", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+wrongSecretToken)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}
