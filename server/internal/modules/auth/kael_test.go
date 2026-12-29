package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func newMockKaelServer(t *testing.T, kid string, priv *rsa.PrivateKey) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{
				{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid, "n": n, "e": e},
			},
		})
	})
	return httptest.NewServer(mux)
}

func signKaelJWT(t *testing.T, priv *rsa.PrivateKey, kid, typ string, claims jwt.Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	tok.Header["typ"] = typ
	raw, err := tok.SignedString(priv)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return raw
}

func TestKaelClient_BuildAuthorizeURL(t *testing.T) {
	c := NewKaelClient(KaelConfig{
		Issuer:      "https://api.kael.devclubxnst.com/",
		ClientID:    "kael_test",
		RedirectURI: "http://localhost:8080/api/v3/auth/callback",
	}, nil)

	u, err := url.Parse(c.BuildAuthorizeURL("st1", "nc1", "ch1"))
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	if u.Scheme+"://"+u.Host+u.Path != "https://api.kael.devclubxnst.com/oidc/authorize" {
		t.Fatalf("unexpected authorize base: %s", u.String())
	}
	q := u.Query()
	for k, want := range map[string]string{
		"client_id":             "kael_test",
		"redirect_uri":          "http://localhost:8080/api/v3/auth/callback",
		"response_type":         "code",
		"scope":                 "openid profile email",
		"state":                 "st1",
		"nonce":                 "nc1",
		"code_challenge":        "ch1",
		"code_challenge_method": "S256",
	} {
		if got := q.Get(k); got != want {
			t.Fatalf("param %s = %q, want %q", k, got, want)
		}
	}
}

func TestKaelClient_VerifyIDAndAccessTokens(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	srv := newMockKaelServer(t, "k1", priv)
	defer srv.Close()

	client := NewKaelClient(KaelConfig{
		Issuer:       srv.URL,
		ClientID:     "kael_client",
		ClientSecret: "kaelsec_secret",
	}, srv.Client())

	now := time.Now()
	idClaims := KaelIDTokenClaims{
		Email:         "alice@example.com",
		EmailVerified: true,
		Name:          "Alice",
		Nonce:         "expected-nonce",
		SID:           "sid-1",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    srv.URL,
			Subject:   "550e8400-e29b-41d4-a716-446655440000",
			Audience:  jwt.ClaimStrings{"kael_client"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	}

	t.Run("valid id_token returns minimal identity", func(t *testing.T) {
		raw := signKaelJWT(t, priv, "k1", "JWT", idClaims)
		id, err := client.VerifyIDToken(context.Background(), raw, "expected-nonce")
		if err != nil {
			t.Fatalf("VerifyIDToken: %v", err)
		}
		if id.UserID != idClaims.Subject || id.Email != "alice@example.com" || id.Name != "Alice" {
			t.Fatalf("unexpected identity: %+v", id)
		}
	})

	t.Run("id_token rejects wrong typ", func(t *testing.T) {
		raw := signKaelJWT(t, priv, "k1", "at+jwt", idClaims)
		if _, err := client.VerifyIDToken(context.Background(), raw, "expected-nonce"); !errors.Is(err, ErrInvalidIDToken) {
			t.Fatalf("expected ErrInvalidIDToken, got %v", err)
		}
	})

	t.Run("id_token rejects nonce mismatch", func(t *testing.T) {
		raw := signKaelJWT(t, priv, "k1", "JWT", idClaims)
		if _, err := client.VerifyIDToken(context.Background(), raw, "wrong-nonce"); !errors.Is(err, ErrNonceMismatch) {
			t.Fatalf("expected ErrNonceMismatch, got %v", err)
		}
	})

	t.Run("id_token rejects unverified email", func(t *testing.T) {
		unverified := idClaims
		unverified.EmailVerified = false
		raw := signKaelJWT(t, priv, "k1", "JWT", unverified)
		if _, err := client.VerifyIDToken(context.Background(), raw, "expected-nonce"); !errors.Is(err, ErrKaelEmailUnverified) {
			t.Fatalf("expected ErrKaelEmailUnverified, got %v", err)
		}
	})

	accessClaims := KaelAccessClaims{
		ClientID: "kael_client",
		Scope:    "openid profile email",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    srv.URL,
			Subject:   "550e8400-e29b-41d4-a716-446655440000",
			Audience:  jwt.ClaimStrings{"kael_client"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	}

	t.Run("valid access_token with at+jwt", func(t *testing.T) {
		raw := signKaelJWT(t, priv, "k1", "at+jwt", accessClaims)
		got, err := client.VerifyAccessToken(context.Background(), raw)
		if err != nil {
			t.Fatalf("VerifyAccessToken: %v", err)
		}
		if got.Subject != accessClaims.Subject || got.ClientID != "kael_client" {
			t.Fatalf("unexpected access claims: %+v", got)
		}
	})

	t.Run("access_token rejects JWT typ", func(t *testing.T) {
		raw := signKaelJWT(t, priv, "k1", "JWT", accessClaims)
		if _, err := client.VerifyAccessToken(context.Background(), raw); !errors.Is(err, ErrKaelInvalidAccessToken) {
			t.Fatalf("expected ErrKaelInvalidAccessToken, got %v", err)
		}
	})
}

func TestKaelClient_TokenUserInfoAndIntrospect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/token":
			if got := r.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
				t.Errorf("token Content-Type = %q", got)
			}
			_ = r.ParseForm()
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code") == "rate-limited" {
					w.Header().Set("Retry-After", "5")
					w.WriteHeader(http.StatusTooManyRequests)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "rate_limited", "error_description": "slow down"})
					return
				}
				if r.Form.Get("code_verifier") != "v1" || r.Form.Get("client_secret") != "sec" {
					t.Errorf("unexpected token form: %v", r.Form)
				}
			case "refresh_token":
				if r.Form.Get("refresh_token") != "rt-old" {
					t.Errorf("unexpected refresh_token: %q", r.Form.Get("refresh_token"))
				}
			default:
				t.Errorf("unexpected grant_type: %q", r.Form.Get("grant_type"))
			}
			_ = json.NewEncoder(w).Encode(KaelTokens{
				AccessToken:  "at-1",
				TokenType:    "Bearer",
				ExpiresIn:    3600,
				IDToken:      "id-1",
				RefreshToken: "rt-new",
			})
		case "/oidc/userinfo":
			if r.Header.Get("Authorization") != "Bearer at-1" {
				t.Errorf("unexpected userinfo auth: %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode(KaelUserInfo{
				Sub:           "u1",
				Email:         "alice@example.com",
				EmailVerified: true,
				Name:          "Alice",
			})
		case "/oidc/introspect":
			user, pass, ok := r.BasicAuth()
			if !ok || user != "cid" || pass != "sec" {
				t.Errorf("unexpected introspect basic auth: ok=%v user=%q", ok, user)
			}
			_ = r.ParseForm()
			_ = json.NewEncoder(w).Encode(KaelIntrospectResult{Active: r.Form.Get("token") == "at-1", Sub: "u1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewKaelClient(KaelConfig{
		Issuer:       srv.URL,
		ClientID:     "cid",
		ClientSecret: "sec",
		RedirectURI:  "http://localhost:8080/cb",
	}, srv.Client())

	tok, err := c.ExchangeCode(context.Background(), "c1", "v1")
	if err != nil || tok.RefreshToken != "rt-new" {
		t.Fatalf("ExchangeCode: %+v, err=%v", tok, err)
	}

	if _, err := c.ExchangeCode(context.Background(), "rate-limited", "v1"); !errors.Is(err, ErrKaelRateLimited) {
		t.Fatalf("expected ErrKaelRateLimited, got %v", err)
	}

	refreshed, err := c.RefreshTokens(context.Background(), "rt-old")
	if err != nil || refreshed.RefreshToken != "rt-new" {
		t.Fatalf("RefreshTokens: %+v, err=%v", refreshed, err)
	}

	info, err := c.UserInfo(context.Background(), "at-1")
	if err != nil || info.Email != "alice@example.com" {
		t.Fatalf("UserInfo: %+v, err=%v", info, err)
	}

	res, err := c.Introspect(context.Background(), "at-1")
	if err != nil || !res.Active || res.Sub != "u1" {
		t.Fatalf("Introspect: %+v, err=%v", res, err)
	}
}
