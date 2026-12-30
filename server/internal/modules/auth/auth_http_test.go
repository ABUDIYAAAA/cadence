package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func TestAuthHTTPFlow_WithTestcontainers(t *testing.T) {
	pool := startSharedPostgres(t)

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	userID := uuid.NewString()
	userEmail := "e2e-" + userID[:8] + "@example.com"
	var lastNonce string

	var kaelSrv *httptest.Server
	kaelSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks.json":
			n := base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes())
			e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes())
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]string{
					{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k1", "n": n, "e": e},
				},
			})
		case "/oidc/token":
			now := time.Now()
			idTok := signKaelJWT(t, priv, "k1", "JWT", KaelIDTokenClaims{
				Email:         userEmail,
				EmailVerified: true,
				Name:          "Alice E2E",
				Nonce:         lastNonce,
				SID:           "sid-e2e",
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    kaelSrv.URL,
					Subject:   userID,
					Audience:  jwt.ClaimStrings{"kael_e2e"},
					IssuedAt:  jwt.NewNumericDate(now),
					ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
				},
			})
			_ = json.NewEncoder(w).Encode(KaelTokens{
				AccessToken:  "kael-at",
				TokenType:    "Bearer",
				ExpiresIn:    3600,
				IDToken:      idTok,
				RefreshToken: "kael-rt",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer kaelSrv.Close()

	cfg := &config.Config{
		FrontendURL:      "http://localhost:3000",
		JWTAccessSecret:  "e2e-jwt-access-secret-32-bytes-ok",
		JWTAccessExpiry:  15 * time.Minute,
		JWTRefreshExpiry: 24 * time.Hour,
		KaelIssuer:       kaelSrv.URL,
		KaelClientID:     "kael_e2e",
		KaelClientSecret: "kaelsec_e2e",
		KaelRedirectURI:  "http://localhost:8080/api/v3/auth/callback",
	}
	cm := utils.NewCookieManager("e2e-cookie-secret-32-bytes-long!", "", false, "lax")
	kaelClient := NewKaelClient(KaelConfig{
		Issuer:       cfg.KaelIssuer,
		ClientID:     cfg.KaelClientID,
		ClientSecret: cfg.KaelClientSecret,
		RedirectURI:  cfg.KaelRedirectURI,
	}, kaelSrv.Client())

	repo := NewRepository(pool)
	svc := NewService(repo, kaelClient, cfg).WithAuditor(auditMod.NewOutboxRecorder(outbox.NewWriter(pool)))
	handler := NewHandler(svc, cm, cfg)

	r := chi.NewRouter()
	r.Use(ratelimit.DeviceIDMiddleware(cm))
	r.Route("/api/v3", func(r chi.Router) {
		RegisterRoutes(r, handler, AuthMiddleware(cfg, cm))
	})

	// 1. GET /api/v3/auth/login mints _did + oidc_state cookies and returns Kael authorize URL.
	loginReq := httptest.NewRequest(http.MethodGet, "/api/v3/auth/login?format=json", nil)
	loginRec := httptest.NewRecorder()
	r.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body=%s", loginRec.Code, loginRec.Body.String())
	}
	var loginResp AuthURLResponse
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decode login resp: %v", err)
	}
	authURL, err := url.Parse(loginResp.URL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	state := authURL.Query().Get("state")
	lastNonce = authURL.Query().Get("nonce")
	cookies := loginRec.Result().Cookies()

	// 2. GET /api/v3/auth/callback verifies identity, sets cookies only (no tokens in JSON).
	cbReq := httptest.NewRequest(http.MethodGet, "/api/v3/auth/callback?format=json&code=abc&state="+url.QueryEscape(state), nil)
	for _, c := range cookies {
		cbReq.AddCookie(c)
	}
	cbRec := httptest.NewRecorder()
	r.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("callback status = %d, body=%s", cbRec.Code, cbRec.Body.String())
	}
	if bytes.Contains(cbRec.Body.Bytes(), []byte("access_token")) || bytes.Contains(cbRec.Body.Bytes(), []byte("refresh_token")) {
		t.Fatalf("callback response leaked tokens in JSON: %s", cbRec.Body.String())
	}

	// Merge cookies (keep _did from login, add access_token/refresh_token from callback).
	cookieMap := map[string]*http.Cookie{}
	for _, c := range cookies {
		cookieMap[c.Name] = c
	}
	for _, c := range cbRec.Result().Cookies() {
		if c.MaxAge > 0 {
			cookieMap[c.Name] = c
		} else {
			delete(cookieMap, c.Name)
		}
	}
	attachCookies := func(req *http.Request) {
		for _, c := range cookieMap {
			req.AddCookie(c)
		}
	}

	// 3. GET /api/v3/auth/me returns user + default preferences.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
	attachCookies(meReq)
	meRec := httptest.NewRecorder()
	r.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("me status = %d, body=%s", meRec.Code, meRec.Body.String())
	}
	var me UserResponse
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.ID != userID || me.Preferences.Theme != "system" {
		t.Fatalf("unexpected /me: %+v", me)
	}

	// 4. PATCH /api/v3/auth/preferences updates theme & workspace.
	prefBody := []byte(`{"theme":"dark","current_workspace":"devclub"}`)
	prefReq := httptest.NewRequest(http.MethodPatch, "/api/v3/auth/preferences", bytes.NewReader(prefBody))
	attachCookies(prefReq)
	prefRec := httptest.NewRecorder()
	r.ServeHTTP(prefRec, prefReq)
	if prefRec.Code != http.StatusOK {
		t.Fatalf("preferences status = %d, body=%s", prefRec.Code, prefRec.Body.String())
	}

	// 5. GET /api/v3/auth/sessions returns 1 active current session.
	sessReq := httptest.NewRequest(http.MethodGet, "/api/v3/auth/sessions", nil)
	attachCookies(sessReq)
	sessRec := httptest.NewRecorder()
	r.ServeHTTP(sessRec, sessReq)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("sessions status = %d, body=%s", sessRec.Code, sessRec.Body.String())
	}
	var sessResp SessionsResponse
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessResp); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(sessResp.Sessions) != 1 || !sessResp.Sessions[0].IsCurrent {
		t.Fatalf("unexpected sessions: %+v", sessResp.Sessions)
	}

	// 6. POST /api/v3/auth/refresh rotates cookies on same device without returning tokens in JSON.
	refReq := httptest.NewRequest(http.MethodPost, "/api/v3/auth/refresh", nil)
	attachCookies(refReq)
	refRec := httptest.NewRecorder()
	r.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, body=%s", refRec.Code, refRec.Body.String())
	}
	for _, c := range refRec.Result().Cookies() {
		cookieMap[c.Name] = c
	}

	// 7. POST /api/v3/auth/logout clears cookies and revokes the local session.
	outReq := httptest.NewRequest(http.MethodPost, "/api/v3/auth/logout", nil)
	attachCookies(outReq)
	outRec := httptest.NewRecorder()
	r.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, body=%s", outRec.Code, outRec.Body.String())
	}

	// 8. Verify strongly-typed auth audit events landed in outbox_events with auto-enriched device_id.
	var authAuditCount int
	if err := pool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM outbox_events
		WHERE event_type IN ('auth.login_success', 'auth.preferences_updated', 'auth.logout')
		  AND payload->>'device_id' IS NOT NULL
		  AND payload->>'device_id' <> ''
	`).Scan(&authAuditCount); err != nil || authAuditCount < 3 {
		t.Fatalf("expected >=3 auth audit events with device_id in outbox_events, got %d err=%v", authAuditCount, err)
	}
}
