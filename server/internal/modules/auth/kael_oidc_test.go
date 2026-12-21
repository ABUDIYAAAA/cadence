package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/golang-jwt/jwt/v5"
)

func generateTestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return key
}

func startMockKaelServer(t *testing.T, privKey *rsa.PrivateKey, kid string) *httptest.Server {
	t.Helper()
	nB64 := base64.RawURLEncoding.EncodeToString(privKey.PublicKey.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privKey.PublicKey.E)).Bytes())

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(jwksDocument{
				Keys: []jwkKey{
					{
						Kty: "RSA",
						Use: "sig",
						Alg: "RS256",
						Kid: kid,
						N:   nB64,
						E:   eB64,
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func signTestToken(t *testing.T, privKey *rsa.PrivateKey, kid, typ string, claims jwt.Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	tok.Header["typ"] = typ
	signed, err := tok.SignedString(privKey)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}
	return signed
}

func TestGeneratePKCE(t *testing.T) {
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	if len(verifier) < 43 {
		t.Fatalf("expected verifier >= 43 chars, got %d", len(verifier))
	}
	expectedSum := sha256.Sum256([]byte(verifier))
	expectedChallenge := base64.RawURLEncoding.EncodeToString(expectedSum[:])
	if challenge != expectedChallenge {
		t.Fatalf("PKCE S256 mismatch: got %q, want %q", challenge, expectedChallenge)
	}
}

func TestKaelJWKS_VerifyIDToken(t *testing.T) {
	privKey := generateTestRSAKey(t)
	kid := "test-kid-1"
	srv := startMockKaelServer(t, privKey, kid)
	defer srv.Close()

	client := newKaelJWKSClient(srv.URL, srv.Client())
	clientID := "kael_test_client"
	nonce := "nonce-abc-123"

	makeClaims := func() KaelIDTokenClaims {
		return KaelIDTokenClaims{
			Email:         "alice@example.com",
			EmailVerified: true,
			Name:          "Alice",
			Nonce:         nonce,
			SID:           "sid-999",
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    srv.URL,
				Subject:   "kael-user-42",
				Audience:  jwt.ClaimStrings{clientID},
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
			},
		}
	}

	t.Run("accepts valid RS256 ID token with typ=JWT and matching nonce", func(t *testing.T) {
		raw := signTestToken(t, privKey, kid, "JWT", makeClaims())
		claims, err := client.VerifyIDToken(context.Background(), raw, srv.URL, clientID, nonce)
		if err != nil {
			t.Fatalf("VerifyIDToken failed: %v", err)
		}
		if claims.Subject != "kael-user-42" || claims.Email != "alice@example.com" || claims.SID != "sid-999" {
			t.Fatalf("unexpected claims: %+v", claims)
		}
	})

	t.Run("rejects access token presented as ID token (strict typ separation)", func(t *testing.T) {
		raw := signTestToken(t, privKey, kid, "at+jwt", makeClaims())
		_, err := client.VerifyIDToken(context.Background(), raw, srv.URL, clientID, nonce)
		if !errors.Is(err, ErrInvalidIDToken) {
			t.Fatalf("expected ErrInvalidIDToken for typ=at+jwt, got %v", err)
		}
	})

	t.Run("rejects nonce mismatch", func(t *testing.T) {
		raw := signTestToken(t, privKey, kid, "JWT", makeClaims())
		_, err := client.VerifyIDToken(context.Background(), raw, srv.URL, clientID, "wrong-nonce")
		if !errors.Is(err, ErrNonceMismatch) {
			t.Fatalf("expected ErrNonceMismatch, got %v", err)
		}
	})

	t.Run("rejects wrong audience", func(t *testing.T) {
		c := makeClaims()
		c.Audience = jwt.ClaimStrings{"other_client"}
		raw := signTestToken(t, privKey, kid, "JWT", c)
		_, err := client.VerifyIDToken(context.Background(), raw, srv.URL, clientID, nonce)
		if !errors.Is(err, ErrInvalidIDToken) {
			t.Fatalf("expected ErrInvalidIDToken for wrong audience, got %v", err)
		}
	})
}

func TestKaelJWKS_VerifyLogoutToken(t *testing.T) {
	privKey := generateTestRSAKey(t)
	kid := "test-kid-2"
	srv := startMockKaelServer(t, privKey, kid)
	defer srv.Close()

	client := newKaelJWKSClient(srv.URL, srv.Client())
	clientID := "kael_test_client"

	t.Run("accepts valid logout+jwt token", func(t *testing.T) {
		claims := KaelLogoutTokenClaims{
			SID: "sid-abc",
			Events: map[string]any{
				KaelBackChannelLogoutEvent: map[string]any{},
			},
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    srv.URL,
				Subject:   "kael-user-42",
				Audience:  jwt.ClaimStrings{clientID},
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(2 * time.Minute)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
			},
		}
		raw := signTestToken(t, privKey, kid, "logout+jwt", claims)
		parsed, err := client.VerifyLogoutToken(context.Background(), raw, srv.URL, clientID)
		if err != nil {
			t.Fatalf("VerifyLogoutToken failed: %v", err)
		}
		if parsed.SID != "sid-abc" {
			t.Fatalf("expected sid-abc, got %q", parsed.SID)
		}
	})

	t.Run("rejects ID token presented as logout token (strict typ separation)", func(t *testing.T) {
		claims := KaelLogoutTokenClaims{
			SID: "sid-abc",
			Events: map[string]any{
				KaelBackChannelLogoutEvent: map[string]any{},
			},
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    srv.URL,
				Subject:   "kael-user-42",
				Audience:  jwt.ClaimStrings{clientID},
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(2 * time.Minute)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
			},
		}
		raw := signTestToken(t, privKey, kid, "JWT", claims)
		_, err := client.VerifyLogoutToken(context.Background(), raw, srv.URL, clientID)
		if !errors.Is(err, ErrInvalidLogoutToken) {
			t.Fatalf("expected ErrInvalidLogoutToken, got %v", err)
		}
	})
}

func TestHandleOIDCLogin_GeneratesPKCEStateNonceAndCookie(t *testing.T) {
	cfg := &config.Config{
		Port:           "8080",
		KaelIssuer:     "https://api.kael.devclubxnst.com",
		KaelClientID:   "kael_client_123",
		CookieSecret:   "unit-test-cookie-secret-1234567890",
		CookieSameSite: "lax",
	}
	cm := utils.NewCookieManager(cfg.CookieSecret, "", false, cfg.CookieSameSite)
	svc := NewService(nil, cfg, nil)
	h := NewHandler(svc, cm, cfg, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/auth/login?format=json&redirect=/events", nil)
	rec := httptest.NewRecorder()
	h.HandleOIDCLogin(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}

	var resp AuthURLResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	authURL, err := url.Parse(resp.URL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	if !strings.HasPrefix(resp.URL, "https://api.kael.devclubxnst.com/oidc/authorize?") {
		t.Fatalf("unexpected authorize endpoint: %s", resp.URL)
	}

	q := authURL.Query()
	if q.Get("client_id") != "kael_client_123" ||
		q.Get("response_type") != "code" ||
		q.Get("scope") != "openid profile email" ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" ||
		q.Get("state") == "" ||
		q.Get("nonce") == "" {
		t.Fatalf("missing required OIDC/PKCE params: %s", authURL.RawQuery)
	}

	// Verify signed HttpOnly oidc_state cookie matches state, nonce, and PKCE challenge
	cookies := rec.Result().Cookies()
	verifyReq := httptest.NewRequest(http.MethodGet, "/api/v2/auth/callback", nil)
	for _, c := range cookies {
		if c.Name == oidcStateCookieName {
			if !c.HttpOnly {
				t.Fatalf("oidc_state cookie must be HttpOnly")
			}
			verifyReq.AddCookie(c)
		}
	}
	encoded, err := cm.GetSignedCookie(verifyReq, oidcStateCookieName)
	if err != nil {
		t.Fatalf("GetSignedCookie: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode cookie payload: %v", err)
	}
	var payload oidcStateCookiePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal cookie payload: %v", err)
	}
	if payload.State != q.Get("state") || payload.Nonce != q.Get("nonce") || payload.Redirect != "/events" {
		t.Fatalf("cookie payload mismatch: %+v", payload)
	}
	sum := sha256.Sum256([]byte(payload.Verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
		t.Fatalf("cookie verifier does not match code_challenge")
	}
}
