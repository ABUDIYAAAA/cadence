package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"devclubxnst.com/cadence/pkg/utils"
	"github.com/golang-jwt/jwt/v5"
)

func TestAuthMiddleware(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	srv := newMockKaelServer(t, "k1", priv)
	defer srv.Close()

	kael := NewKaelClient(KaelConfig{
		Issuer:       srv.URL,
		ClientID:     "kael_client",
		ClientSecret: "sec",
	}, srv.Client())
	cm := utils.NewCookieManager("test-secret-32-bytes-long-key-12", "", false, "lax")
	mw := AuthMiddleware(kael, cm)

	now := time.Now()
	validAccess := signKaelJWT(t, priv, "k1", "at+jwt", KaelAccessClaims{
		ClientID: "kael_client",
		Scope:    "openid profile email",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    srv.URL,
			Subject:   "user-123",
			Audience:  jwt.ClaimStrings{"kael_client"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	})
	idTokenNotAccess := signKaelJWT(t, priv, "k1", "JWT", KaelAccessClaims{
		ClientID: "kael_client",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    srv.URL,
			Subject:   "user-123",
			Audience:  jwt.ClaimStrings{"kael_client"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	})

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
		req.Header.Set("Authorization", "Bearer "+validAccess)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("valid signed cookie passes", func(t *testing.T) {
		seed := httptest.NewRecorder()
		cm.SetSignedCookie(seed, accessTokenCookieName, validAccess, time.Hour)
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

	t.Run("rejects JWT typ where at+jwt is required", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+idTokenNotAccess)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}
