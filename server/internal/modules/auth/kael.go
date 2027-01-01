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
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/sync/singleflight"
)

const (
	defaultKaelIssuer      = "https://api.kael.devclubxnst.com"
	defaultKaelScope       = "openid profile email"
	kaelJWKSCacheTTL       = 5 * time.Minute
	kaelJWKSMinRefreshWait = 10 * time.Second
	maxKaelResponseBytes   = 1 << 20 // 1 MiB
)

var (
	ErrInvalidIDToken         = errors.New("invalid or unverified Kael ID token")
	ErrNonceMismatch          = errors.New("OIDC nonce mismatch")
	ErrKaelInvalidAccessToken = errors.New("invalid or unverified Kael access token")
	ErrKaelEmailUnverified    = errors.New("kael account email is not verified")
	ErrKaelRateLimited        = errors.New("kael rate limit exceeded")
	ErrKaelUnavailable        = errors.New("kael service temporarily unavailable")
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

// KaelConfig holds server-only configuration for the Kael OIDC confidential client.
// ClientSecret must never be exposed to browsers.
type KaelConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURI  string
}

// KaelTokens represents the JSON payload returned by POST /oidc/token.
type KaelTokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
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

// KaelIdentity is the minimal user identity extracted from a verified Kael ID token.
type KaelIdentity struct {
	UserID        string `json:"user_id"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	EmailVerified bool   `json:"email_verified"`
	SID           string `json:"sid"`
}

// KaelAccessClaims represents verified claims from a Kael access token (typ: "at+jwt").
type KaelAccessClaims struct {
	ClientID string `json:"client_id"`
	Scope    string `json:"scope"`
	jwt.RegisteredClaims
}

// KaelUserInfo represents the JSON payload returned by GET /oidc/userinfo.
type KaelUserInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

// KaelIntrospectResult represents the RFC 7662 response from POST /oidc/introspect.
type KaelIntrospectResult struct {
	Active    bool   `json:"active"`
	Sub       string `json:"sub,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Exp       int64  `json:"exp,omitempty"`
	Iat       int64  `json:"iat,omitempty"`
	TokenType string `json:"token_type,omitempty"`
}

// KaelError represents an error returned by Kael OIDC endpoints.
type KaelError struct {
	StatusCode  int
	Code        string
	Description string
	RetryAfter  string
}

func (e *KaelError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("kael %s (%d): %s", e.Code, e.StatusCode, e.Description)
	}
	if e.Code != "" {
		return fmt.Sprintf("kael %s (%d)", e.Code, e.StatusCode)
	}
	return fmt.Sprintf("kael error (%d)", e.StatusCode)
}

func (e *KaelError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusTooManyRequests:
		return ErrKaelRateLimited
	case http.StatusServiceUnavailable:
		return ErrKaelUnavailable
	default:
		return nil
	}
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

// KaelClient is the v3 confidential OIDC client for Kael.
// Logout is intentionally cookie-only on our side (no OIDC revoke or back-channel logout).
type KaelClient struct {
	issuer       string
	clientID     string
	clientSecret string
	jwksFlight   singleflight.Group
	redirectURI  string
	httpClient   *http.Client
	logger       *slog.Logger

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

// NewKaelClient constructs a Kael OIDC client with JWKS caching and RS256 verification.
func NewKaelClient(cfg KaelConfig, httpClient *http.Client) *KaelClient {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = defaultKaelIssuer
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &KaelClient{
		issuer:       issuer,
		clientID:     cfg.ClientID,
		clientSecret: cfg.ClientSecret,
		redirectURI:  cfg.RedirectURI,
		httpClient:   httpClient,
		logger:       slog.Default().With(slog.String("component", "kael")),
		keys:         make(map[string]*rsa.PublicKey),
	}
}

// WithLogger sets a custom structured logger on the Kael client.
func (c *KaelClient) WithLogger(logger *slog.Logger) *KaelClient {
	if logger != nil {
		c.logger = logger.With(slog.String("component", "kael"))
	}
	return c
}

// BuildAuthorizeURL constructs the GET /oidc/authorize redirect URL with mandatory PKCE S256, state, and nonce.
func (c *KaelClient) BuildAuthorizeURL(state, nonce, codeChallenge string) string {
	q := url.Values{}
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", c.redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", defaultKaelScope)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	return c.issuer + "/oidc/authorize?" + q.Encode()
}

// ExchangeCode exchanges an authorization code and PKCE verifier at POST /oidc/token.
func (c *KaelClient) ExchangeCode(ctx context.Context, code, codeVerifier string) (*KaelTokens, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.redirectURI)
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("code_verifier", codeVerifier)
	return c.postToken(ctx, form)
}

// RefreshTokens rotates a single-use refresh token at POST /oidc/token.
// Callers must persist the returned RefreshToken, as the old one is immediately revoked.
func (c *KaelClient) RefreshTokens(ctx context.Context, refreshToken string) (*KaelTokens, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	return c.postToken(ctx, form)
}

func (c *KaelClient) postToken(ctx context.Context, form url.Values) (*KaelTokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.issuer+"/oidc/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call kael token endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleErrorResponse("/oidc/token", resp)
	}

	var tokens KaelTokens
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxKaelResponseBytes)).Decode(&tokens); err != nil {
		return nil, fmt.Errorf("decode kael token response: %w", err)
	}
	return &tokens, nil
}

// VerifyIDToken verifies a Kael RS256 ID token against JWKS, enforcing typ="JWT",
// issuer, audience, constant-time nonce, non-empty sub, and email_verified=true.
func (c *KaelClient) VerifyIDToken(ctx context.Context, rawIDToken, expectedNonce string) (*KaelIdentity, error) {
	if rawIDToken == "" {
		return nil, fmt.Errorf("%w: empty id_token", ErrInvalidIDToken)
	}

	claims := &KaelIDTokenClaims{}
	token, err := jwt.ParseWithClaims(
		rawIDToken,
		claims,
		c.keyFunc(ctx, "JWT"),
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(c.issuer),
		jwt.WithAudience(c.clientID),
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
	if !claims.EmailVerified {
		return nil, ErrKaelEmailUnverified
	}

	return &KaelIdentity{
		UserID:        claims.Subject,
		Email:         claims.Email,
		Name:          claims.Name,
		EmailVerified: claims.EmailVerified,
		SID:           claims.SID,
	}, nil
}

// VerifyAccessToken verifies a Kael RS256 access token against JWKS, enforcing typ="at+jwt",
// issuer, audience, and non-empty sub.
func (c *KaelClient) VerifyAccessToken(ctx context.Context, rawAccessToken string) (*KaelAccessClaims, error) {
	if rawAccessToken == "" {
		return nil, fmt.Errorf("%w: empty access_token", ErrKaelInvalidAccessToken)
	}

	claims := &KaelAccessClaims{}
	token, err := jwt.ParseWithClaims(
		rawAccessToken,
		claims,
		c.keyFunc(ctx, "at+jwt"),
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(c.issuer),
		jwt.WithAudience(c.clientID),
	)
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("%w: %v", ErrKaelInvalidAccessToken, err)
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("%w: missing sub claim", ErrKaelInvalidAccessToken)
	}
	return claims, nil
}

// UserInfo fetches fresh user claims from GET /oidc/userinfo using an access token.
func (c *KaelClient) UserInfo(ctx context.Context, accessToken string) (*KaelUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.issuer+"/oidc/userinfo", nil)
	if err != nil {
		return nil, fmt.Errorf("create userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call kael userinfo endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleErrorResponse("/oidc/userinfo", resp)
	}

	var info KaelUserInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxKaelResponseBytes)).Decode(&info); err != nil {
		return nil, fmt.Errorf("decode kael userinfo response: %w", err)
	}
	return &info, nil
}

// Introspect performs an RFC 7662 live token/session check via POST /oidc/introspect.
func (c *KaelClient) Introspect(ctx context.Context, token string) (*KaelIntrospectResult, error) {
	form := url.Values{}
	form.Set("token", token)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.issuer+"/oidc/introspect", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("create introspect request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.clientID, c.clientSecret)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call kael introspect endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleErrorResponse("/oidc/introspect", resp)
	}

	var result KaelIntrospectResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxKaelResponseBytes)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode kael introspect response: %w", err)
	}
	return &result, nil
}

func (c *KaelClient) keyFunc(ctx context.Context, expectedTyp string) jwt.Keyfunc {
	return func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		typ, _ := t.Header["typ"].(string)
		if typ != expectedTyp {
			return nil, fmt.Errorf("unexpected token typ header: %q (want %q)", typ, expectedTyp)
		}
		kid, _ := t.Header["kid"].(string)
		return c.getKey(ctx, kid)
	}
}

func (c *KaelClient) getKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, errors.New("missing token kid header")
	}

	c.mu.RLock()
	fresh := time.Since(c.fetchedAt) < kaelJWKSCacheTTL && len(c.keys) > 0
	if fresh {
		if k := c.lookupLocked(kid); k != nil {
			c.mu.RUnlock()
			return k, nil
		}
	}
	canRefresh := time.Since(c.fetchedAt) >= kaelJWKSMinRefreshWait || len(c.keys) == 0
	c.mu.RUnlock()

	if !fresh || canRefresh {
		if _, err, _ := c.jwksFlight.Do("jwks", func() (any, error) {
			return nil, c.refreshJWKS(ctx)
		}); err != nil {
			c.mu.RLock()
			k := c.lookupLocked(kid)
			c.mu.RUnlock()
			if k != nil {
				if c.logger != nil {
					c.logger.Warn("kael jwks refresh failed; using cached key",
						slog.String("kid", kid),
						slog.Any("error", err),
					)
				}
				return k, nil
			}
			if c.logger != nil {
				c.logger.Error("kael jwks refresh failed with no cached key",
					slog.String("kid", kid),
					slog.Any("error", err),
				)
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

func (c *KaelClient) lookupLocked(kid string) *rsa.PublicKey {
	if kid == "" {
		return nil
	}
	return c.keys[kid]
}

func (c *KaelClient) refreshJWKS(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.issuer+"/.well-known/jwks.json", nil)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxKaelResponseBytes)).Decode(&doc); err != nil {
		return fmt.Errorf("decode jwks: %w", err)
	}

	parsed := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if strings.TrimSpace(k.Kid) == "" || k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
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
	if n.BitLen() < 2048 {
		return nil, errors.New("jwk RSA modulus must be at least 2048 bits")
	}
	eBig := new(big.Int).SetBytes(eBytes)
	if !eBig.IsInt64() {
		return nil, errors.New("jwk exponent overflow")
	}
	e := int(eBig.Int64())
	if e < 3 || e%2 == 0 {
		return nil, errors.New("invalid jwk exponent")
	}

	return &rsa.PublicKey{N: n, E: e}, nil
}

func (c *KaelClient) handleErrorResponse(endpoint string, resp *http.Response) error {
	err := parseKaelError(resp)
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		var ke *KaelError
		if errors.As(err, &ke) && c.logger != nil {
			c.logger.Warn("kael endpoint throttled or unavailable",
				slog.String("endpoint", endpoint),
				slog.Int("status", ke.StatusCode),
				slog.String("code", ke.Code),
				slog.String("retry_after", ke.RetryAfter),
			)
		}
	}
	return err
}

func parseKaelError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var payload struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &payload)

	return &KaelError{
		StatusCode:  resp.StatusCode,
		Code:        payload.Error,
		Description: payload.ErrorDescription,
		RetryAfter:  resp.Header.Get("Retry-After"),
	}
}
