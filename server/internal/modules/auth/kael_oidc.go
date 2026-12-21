package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// KaelBackChannelLogoutEvent is the OIDC Back-Channel Logout 1.0 event URI.
	KaelBackChannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

	jwksCacheTTL       = 5 * time.Minute
	jwksMinRefreshWait = 10 * time.Second
)

var (
	ErrInvalidIDToken     = errors.New("invalid or unverified Kael ID token")
	ErrNonceMismatch      = errors.New("OIDC nonce mismatch")
	ErrInvalidLogoutToken = errors.New("invalid or unverified Kael logout token")
)

// GeneratePKCE produces a cryptographically secure PKCE verifier (32 random bytes, base64url)
// and its corresponding S256 code challenge.
func GeneratePKCE() (verifier string, challenge string, err error) {
	verifier, err = GenerateURLSafeToken(32)
	if err != nil {
		return "", "", fmt.Errorf("generate pkce verifier: %w", err)
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// GenerateURLSafeToken produces nBytes of cryptographically secure randomness encoded as base64url (no padding).
func GenerateURLSafeToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// KaelIDTokenClaims represents the verified claims from a Kael OIDC ID token (typ: "JWT").
type KaelIDTokenClaims struct {
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	Nonce         string `json:"nonce"`
	SID           string `json:"sid"`
	jwt.RegisteredClaims
}

// KaelLogoutTokenClaims represents the verified claims from a Kael Back-Channel Logout token (typ: "logout+jwt").
type KaelLogoutTokenClaims struct {
	SID    string         `json:"sid"`
	Nonce  string         `json:"nonce"`
	Events map[string]any `json:"events"`
	jwt.RegisteredClaims
}

type jwksDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// kaelJWKSClient fetches, caches, and rotates RS256 public keys from Kael's JWKS endpoint.
type kaelJWKSClient struct {
	jwksURL    string
	httpClient *http.Client

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

func newKaelJWKSClient(issuer string, httpClient *http.Client) *kaelJWKSClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &kaelJWKSClient{
		jwksURL:    issuer + "/.well-known/jwks.json",
		httpClient: httpClient,
		keys:       make(map[string]*rsa.PublicKey),
	}
}

func (c *kaelJWKSClient) getKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	c.mu.RLock()
	fresh := time.Since(c.fetchedAt) < jwksCacheTTL && len(c.keys) > 0
	if fresh {
		if kid != "" {
			if k, ok := c.keys[kid]; ok {
				c.mu.RUnlock()
				return k, nil
			}
		} else if len(c.keys) == 1 {
			for _, k := range c.keys {
				c.mu.RUnlock()
				return k, nil
			}
		}
	}
	canRefresh := time.Since(c.fetchedAt) >= jwksMinRefreshWait || len(c.keys) == 0
	c.mu.RUnlock()

	if !fresh || canRefresh {
		if err := c.refresh(ctx); err != nil {
			// If we have cached keys and refresh failed transiently, try cached lookup before failing.
			c.mu.RLock()
			k := c.lookupLocked(kid)
			c.mu.RUnlock()
			if k != nil {
				return k, nil
			}
			return nil, err
		}
	}

	c.mu.RLock()
	k := c.lookupLocked(kid)
	c.mu.RUnlock()
	if k == nil {
		return nil, fmt.Errorf("jwks key not found for kid %q", kid)
	}
	return k, nil
}

func (c *kaelJWKSClient) lookupLocked(kid string) *rsa.PublicKey {
	if kid != "" {
		return c.keys[kid]
	}
	if len(c.keys) == 1 {
		for _, k := range c.keys {
			return k
		}
	}
	return nil
}

func (c *kaelJWKSClient) refresh(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.jwksURL, nil)
	if err != nil {
		return fmt.Errorf("create jwks request: %w", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch jwks: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("jwks endpoint returned status %d: %s", resp.StatusCode, string(body))
	}

	var doc jwksDocument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return fmt.Errorf("decode jwks: %w", err)
	}

	parsed := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		pub, err := parseRSAPublicKey(k.N, k.E)
		if err != nil {
			continue
		}
		parsed[k.Kid] = pub
	}
	if len(parsed) == 0 {
		return errors.New("jwks contained no valid RSA signing keys")
	}

	c.mu.Lock()
	c.keys = parsed
	c.fetchedAt = time.Now()
	c.mu.Unlock()
	return nil
}

func parseRSAPublicKey(nB64, eB64 string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil {
		return nil, fmt.Errorf("decode jwk n: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil {
		return nil, fmt.Errorf("decode jwk e: %w", err)
	}
	if len(nBytes) == 0 || len(eBytes) == 0 {
		return nil, errors.New("empty jwk modulus or exponent")
	}

	n := new(big.Int).SetBytes(nBytes)
	eBig := new(big.Int).SetBytes(eBytes)
	if !eBig.IsInt64() {
		return nil, errors.New("jwk exponent overflow")
	}
	e := int(eBig.Int64())
	if e < 3 {
		return nil, errors.New("invalid jwk exponent")
	}

	return &rsa.PublicKey{N: n, E: e}, nil
}

// VerifyIDToken verifies a Kael RS256 ID token against JWKS, enforcing typ="JWT", issuer, audience, and nonce.
func (c *kaelJWKSClient) VerifyIDToken(ctx context.Context, rawToken, issuer, clientID, expectedNonce string) (*KaelIDTokenClaims, error) {
	if rawToken == "" {
		return nil, fmt.Errorf("%w: empty id_token", ErrInvalidIDToken)
	}

	claims := &KaelIDTokenClaims{}
	token, err := jwt.ParseWithClaims(
		rawToken,
		claims,
		func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
			}
			typ, _ := t.Header["typ"].(string)
			if typ != "JWT" {
				return nil, fmt.Errorf("unexpected id_token typ header: %q", typ)
			}
			kid, _ := t.Header["kid"].(string)
			return c.getKey(ctx, kid)
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(clientID),
	)
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("%w: %v", ErrInvalidIDToken, err)
	}

	if expectedNonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return nil, ErrNonceMismatch
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("%w: missing sub claim", ErrInvalidIDToken)
	}

	return claims, nil
}

// VerifyLogoutToken verifies a Kael Back-Channel Logout token against JWKS, enforcing typ="logout+jwt",
// issuer, audience, backchannel-logout event claim, and presence of sid or sub.
func (c *kaelJWKSClient) VerifyLogoutToken(ctx context.Context, rawToken, issuer, clientID string) (*KaelLogoutTokenClaims, error) {
	if rawToken == "" {
		return nil, fmt.Errorf("%w: empty logout_token", ErrInvalidLogoutToken)
	}

	claims := &KaelLogoutTokenClaims{}
	token, err := jwt.ParseWithClaims(
		rawToken,
		claims,
		func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
			}
			typ, _ := t.Header["typ"].(string)
			if typ != "logout+jwt" {
				return nil, fmt.Errorf("unexpected logout_token typ header: %q", typ)
			}
			kid, _ := t.Header["kid"].(string)
			return c.getKey(ctx, kid)
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(clientID),
	)
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLogoutToken, err)
	}

	if claims.Nonce != "" {
		return nil, fmt.Errorf("%w: logout token must not contain nonce", ErrInvalidLogoutToken)
	}
	if claims.Events == nil {
		return nil, fmt.Errorf("%w: missing events claim", ErrInvalidLogoutToken)
	}
	if _, ok := claims.Events[KaelBackChannelLogoutEvent]; !ok {
		return nil, fmt.Errorf("%w: missing backchannel-logout event", ErrInvalidLogoutToken)
	}
	if claims.SID == "" && claims.Subject == "" {
		return nil, fmt.Errorf("%w: missing both sid and sub", ErrInvalidLogoutToken)
	}

	return claims, nil
}
