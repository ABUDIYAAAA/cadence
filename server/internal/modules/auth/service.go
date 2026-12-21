package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/logger"
	"devclubxnst.com/cadence/pkg/metrics"
	"devclubxnst.com/cadence/pkg/utils"
)

var (
	ErrInactiveUser            = errors.New("user account is inactive")
	ErrTokenExpired            = errors.New("token has expired")
	ErrSessionRevoked          = errors.New("session has been revoked")
	ErrTokenReplayDetect       = errors.New("token replay detected: session compromised")
	ErrTokenDeviceMismatch     = errors.New("device mismatch: session does not belong to this device")
	ErrOAuthExchangeFailed     = errors.New("failed to exchange authorization code with Kael")
	ErrOAuthProfileFailed      = errors.New("failed to retrieve user identity from Kael")
	ErrOAuthRateLimited        = errors.New("identity provider rate limit exceeded")
	ErrOAuthProviderUnavailable = errors.New("identity provider temporarily unavailable")
)

type Service struct {
	repo       *Repository
	cfg        *config.Config
	auditor    audit.Recorder
	httpClient *http.Client
	jwks       *kaelJWKSClient
}

func NewService(repo *Repository, cfg *config.Config, auditor audit.Recorder) *Service {
	httpClient := &http.Client{Timeout: 10 * time.Second}
	return &Service{
		repo:       repo,
		cfg:        cfg,
		auditor:    auditor,
		httpClient: httpClient,
		jwks:       newKaelJWKSClient(cfg.GetKaelIssuer(), httpClient),
	}
}

func (s *Service) getHTTPClient() *http.Client {
	if s.httpClient == nil {
		s.httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return s.httpClient
}

func (s *Service) getJWKS() *kaelJWKSClient {
	if s.jwks == nil {
		s.jwks = newKaelJWKSClient(s.cfg.GetKaelIssuer(), s.getHTTPClient())
	}
	return s.jwks
}

// GetOIDCAuthURL generates the Kael OIDC authorization URL with PKCE S256, state, and nonce.
func (s *Service) GetOIDCAuthURL(state, nonce, codeChallenge string) string {
	params := url.Values{}
	params.Set("client_id", s.cfg.KaelClientID)
	params.Set("redirect_uri", s.cfg.GetKaelRedirectURI())
	params.Set("response_type", "code")
	params.Set("scope", "openid profile email")
	params.Set("state", state)
	params.Set("nonce", nonce)
	params.Set("code_challenge", codeChallenge)
	params.Set("code_challenge_method", "S256")

	return fmt.Sprintf("%s/oidc/authorize?%s", s.cfg.GetKaelIssuer(), params.Encode())
}

type kaelTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	Scope        string `json:"scope"`
}

type kaelUserInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	EmailVerified bool   `json:"email_verified"`
}

// HandleOIDCCallback exchanges the authorization code + PKCE verifier with Kael, verifies the RS256 ID token
// via JWKS (strict typ="JWT", iss, aud, nonce), upserts the local user while preserving in-house RBAC,
// and establishes a Cadence session.
func (s *Service) HandleOIDCCallback(ctx context.Context, code, codeVerifier, expectedNonce, deviceID, userAgent, ip string) (*UserResponse, string, string, error) {
	sanitizedUA := truncateUserAgent(userAgent)
	issuer := s.cfg.GetKaelIssuer()

	// 1. Exchange authorization code + PKCE verifier at Kael /oidc/token (form-encoded)
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", s.cfg.GetKaelRedirectURI())
	form.Set("client_id", s.cfg.KaelClientID)
	form.Set("client_secret", s.cfg.KaelClientSecret)
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, issuer+"/oidc/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, "", "", fmt.Errorf("create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.getHTTPClient().Do(req)
	if err != nil {
		metrics.InstrumentAuthEvent("kael_login", false)
		logger.FromContext(ctx).Error("kael oidc token exchange failed", slog.Any("error", err))
		if s.auditor != nil {
			s.auditor.RecordAction(ctx, audit.ActionAuthLoginFailure, audit.TargetAuth, nil, "Failed Kael OIDC login: token exchange HTTP error", map[string]any{"error": err.Error()})
		}
		return nil, "", "", fmt.Errorf("%w: %v", ErrOAuthExchangeFailed, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		metrics.InstrumentAuthEvent("kael_login", false)
		logger.FromContext(ctx).Warn("kael oidc token exchange rate limited", slog.String("retry_after", resp.Header.Get("Retry-After")))
		return nil, "", "", ErrOAuthRateLimited
	}
	if resp.StatusCode == http.StatusServiceUnavailable {
		metrics.InstrumentAuthEvent("kael_login", false)
		logger.FromContext(ctx).Warn("kael oidc token exchange temporarily unavailable")
		return nil, "", "", ErrOAuthProviderUnavailable
	}
	if resp.StatusCode != http.StatusOK {
		metrics.InstrumentAuthEvent("kael_login", false)
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		logger.FromContext(ctx).Warn("kael oidc token exchange non-200 status", slog.Int("status", resp.StatusCode))
		if s.auditor != nil {
			s.auditor.RecordAction(ctx, audit.ActionAuthLoginFailure, audit.TargetAuth, nil, fmt.Sprintf("Failed Kael OIDC login: token endpoint returned status %d", resp.StatusCode), map[string]any{"status": resp.StatusCode})
		}
		return nil, "", "", fmt.Errorf("%w: kael returned status %d (%s)", ErrOAuthExchangeFailed, resp.StatusCode, string(body))
	}

	var tokenResp kaelTokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return nil, "", "", fmt.Errorf("decode token response: %w", err)
	}

	// 2. Verify RS256 ID token via Kael JWKS (strict typ="JWT", iss, aud, nonce)
	idClaims, err := s.getJWKS().VerifyIDToken(ctx, tokenResp.IDToken, issuer, s.cfg.KaelClientID, expectedNonce)
	if err != nil {
		metrics.InstrumentAuthEvent("kael_login", false)
		logger.FromContext(ctx).Warn("kael id_token verification failed", slog.Any("error", err))
		if s.auditor != nil {
			s.auditor.RecordAction(ctx, audit.ActionAuthLoginFailure, audit.TargetAuth, nil, "Failed Kael OIDC login: ID token verification failed", map[string]any{"error": err.Error()})
		}
		return nil, "", "", err
	}

	sub := idClaims.Subject
	email := idClaims.Email
	name := idClaims.Name
	picture := idClaims.Picture

	// 3. Fallback to /oidc/userinfo if email or name was omitted from the ID token
	if (strings.TrimSpace(email) == "" || strings.TrimSpace(name) == "") && tokenResp.AccessToken != "" {
		if userInfo, infoErr := s.fetchUserInfo(ctx, issuer, tokenResp.AccessToken); infoErr == nil {
			if strings.TrimSpace(email) == "" {
				email = userInfo.Email
			}
			if strings.TrimSpace(name) == "" {
				name = userInfo.Name
			}
			if picture == "" {
				picture = userInfo.Picture
			}
		} else if strings.TrimSpace(email) == "" {
			metrics.InstrumentAuthEvent("kael_login", false)
			return nil, "", "", fmt.Errorf("%w: %v", ErrOAuthProfileFailed, infoErr)
		}
	}

	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanEmail == "" {
		return nil, "", "", fmt.Errorf("%w: kael account has no email address", ErrOAuthProfileFailed)
	}

	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = strings.Split(cleanEmail, "@")[0]
	}

	// Determine default role: seed admin email receives dev superuser role; all other RBAC remains in-house
	defaultRole := RoleUser
	if s.cfg.SeedAdminEmail != "" && strings.EqualFold(cleanEmail, s.cfg.SeedAdminEmail) {
		defaultRole = RoleDev
	}

	var pic *string
	if picture != "" {
		pic = &picture
	}

	// 4. Upsert user in database (identity only; preserves in-house RBAC and is_active=false)
	user, err := s.repo.UpsertOIDCUser(ctx, sub, cleanEmail, displayName, pic, defaultRole)
	if err != nil {
		return nil, "", "", fmt.Errorf("upsert user: %w", err)
	}

	if !user.IsActive {
		if s.auditor != nil {
			s.auditor.Record(ctx, audit.Event{
				ActorID:     &user.ID,
				ActorEmail:  &user.Email,
				Action:      audit.ActionAuthLoginFailure,
				TargetType:  audit.TargetAuth,
				TargetID:    &user.ID,
				Description: fmt.Sprintf("Failed login: account %s is deactivated", user.Email),
			})
		}
		return nil, "", "", ErrInactiveUser
	}

	// Deduplicate active sessions on this specific device
	_ = s.repo.RevokeDeviceSessions(ctx, user.ID, deviceID)

	var kaelSID *string
	if idClaims.SID != "" {
		sid := idClaims.SID
		kaelSID = &sid
	}

	// 5. Create local Cadence session & JWT
	accessToken, refreshToken, err := s.createSession(ctx, user, deviceID, kaelSID, nil, nil, sanitizedUA, ip)
	if err != nil {
		metrics.InstrumentAuthEvent("kael_login", false)
		return nil, "", "", err
	}

	evs, _ := s.repo.GetUserEvents(ctx, user.ID)

	metrics.InstrumentAuthEvent("kael_login", true)
	if s.auditor != nil {
		s.auditor.Record(ctx, audit.Event{
			ActorID:     &user.ID,
			ActorEmail:  &user.Email,
			ActorRole:   &user.Role,
			Action:      audit.ActionAuthLoginSuccess,
			TargetType:  audit.TargetAuth,
			TargetID:    &user.ID,
			Description: fmt.Sprintf("User %s authenticated via Kael OIDC", user.Email),
		})
	}

	return toUserResponse(user, evs), accessToken, refreshToken, nil
}

func (s *Service) fetchUserInfo(ctx context.Context, issuer, accessToken string) (*kaelUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/oidc/userinfo", nil)
	if err != nil {
		return nil, fmt.Errorf("create userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := s.getHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, ErrOAuthRateLimited
	}
	if resp.StatusCode == http.StatusServiceUnavailable {
		return nil, ErrOAuthProviderUnavailable
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("userinfo returned status %d (%s)", resp.StatusCode, string(body))
	}

	var info kaelUserInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("decode userinfo: %w", err)
	}
	return &info, nil
}

// HandleBackChannelLogout verifies a Kael Back-Channel Logout token (typ="logout+jwt")
// and revokes the matching local Cadence sessions by sid or sub.
func (s *Service) HandleBackChannelLogout(ctx context.Context, rawLogoutToken string) error {
	claims, err := s.getJWKS().VerifyLogoutToken(ctx, rawLogoutToken, s.cfg.GetKaelIssuer(), s.cfg.KaelClientID)
	if err != nil {
		return err
	}

	if s.repo == nil {
		return nil
	}

	if claims.SID != "" {
		if err := s.repo.RevokeSessionsByKaelSID(ctx, claims.SID); err != nil {
			return fmt.Errorf("revoke sessions by sid: %w", err)
		}
	} else if claims.Subject != "" {
		if err := s.repo.RevokeAllUserTokensByKaelSub(ctx, claims.Subject); err != nil {
			return fmt.Errorf("revoke sessions by sub: %w", err)
		}
	}

	return nil
}

func (s *Service) RefreshToken(ctx context.Context, rawRefreshToken, deviceID, userAgent, ip string) (string, string, error) {
	tokenHash := utils.HashToken(rawRefreshToken)

	session, err := s.repo.GetRefreshTokenByHash(ctx, tokenHash)
	if err != nil {
		metrics.InstrumentAuthEvent("refresh", false)
		return "", "", ErrTokenNotFound
	}

	if session.DeviceID != "" && session.DeviceID != deviceID {
		metrics.InstrumentAuthEvent("refresh", false)
		metrics.InstrumentSecurityThreat("device_hijack")
		_ = s.repo.RevokeAllUserTokens(ctx, session.UserID)
		if s.auditor != nil {
			s.auditor.Record(ctx, audit.Event{
				ActorID:     &session.UserID,
				Action:      audit.ActionAuthLoginFailure,
				TargetType:  audit.TargetSession,
				TargetID:    &session.UserID,
				Description: "Device mismatch: refresh token used from unrecognized device",
				Metadata:    map[string]any{"expected_device": session.DeviceID, "actual_device": deviceID},
			})
		}
		return "", "", ErrTokenDeviceMismatch
	}

	if session.IsRevoked {
		metrics.InstrumentAuthEvent("refresh", false)
		metrics.InstrumentSecurityThreat("token_replay")
		_ = s.repo.RevokeAllUserTokens(ctx, session.UserID)
		if s.auditor != nil {
			s.auditor.Record(ctx, audit.Event{
				ActorID:     &session.UserID,
				Action:      audit.ActionAuthLoginFailure,
				TargetType:  audit.TargetSession,
				TargetID:    &session.UserID,
				Description: "Token replay detected: revoked refresh token used again",
				Metadata:    map[string]any{"session_id": session.ID},
			})
		}
		return "", "", ErrTokenReplayDetect
	}

	if time.Now().After(session.ExpiresAt) {
		metrics.InstrumentAuthEvent("refresh", false)
		return "", "", ErrTokenExpired
	}

	user, err := s.repo.GetUserByID(ctx, session.UserID)
	if err != nil {
		metrics.InstrumentAuthEvent("refresh", false)
		return "", "", err
	}

	if !user.IsActive {
		metrics.InstrumentAuthEvent("refresh", false)
		return "", "", ErrInactiveUser
	}

	// Revoke the old token
	if err := s.repo.RevokeRefreshToken(ctx, tokenHash); err != nil {
		metrics.InstrumentAuthEvent("refresh", false)
		return "", "", err
	}

	// Issue rotated token bound to the same device, Kael SID & family
	familyID := session.FamilyID
	parentID := &session.ID
	newAccess, newRefresh, err := s.createSession(ctx, user, deviceID, session.KaelSID, &familyID, parentID, userAgent, ip)
	if err != nil {
		metrics.InstrumentAuthEvent("refresh", false)
		return "", "", err
	}

	metrics.InstrumentAuthEvent("refresh", true)
	return newAccess, newRefresh, nil
}

func (s *Service) Logout(ctx context.Context, rawRefreshToken string) error {
	tokenHash := utils.HashToken(rawRefreshToken)
	session, _ := s.repo.GetRefreshTokenByHash(ctx, tokenHash)
	if session != nil && s.auditor != nil {
		s.auditor.Record(ctx, audit.Event{
			ActorID:     &session.UserID,
			Action:      audit.ActionAuthLogout,
			TargetType:  audit.TargetSession,
			TargetID:    &session.UserID,
			Description: "User logged out",
		})
	}
	return s.repo.RevokeRefreshToken(ctx, tokenHash)
}

func (s *Service) GetMe(ctx context.Context, userID string) (*UserResponse, error) {
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	evs, _ := s.repo.GetUserEvents(ctx, userID)
	return toUserResponse(user, evs), nil
}

func (s *Service) createSession(ctx context.Context, user *User, deviceID string, kaelSID *string, familyID *string, parentID *string, userAgent, ip string) (string, string, error) {
	accessToken, err := utils.GenerateAccessToken(
		user.ID,
		user.Email,
		user.Role,
		user.TokenVersion,
		s.cfg.JWTAccessSecret,
		s.cfg.JWTAccessExpiry,
	)
	if err != nil {
		return "", "", err
	}

	rawRefreshToken, err := utils.GenerateRandomToken(32)
	if err != nil {
		return "", "", err
	}

	session := &RefreshToken{
		UserID:    user.ID,
		DeviceID:  deviceID,
		KaelSID:   kaelSID,
		TokenHash: utils.HashToken(rawRefreshToken),
		ParentID:  parentID,
		UserAgent: &userAgent,
		IPAddress: &ip,
		ExpiresAt: time.Now().Add(s.cfg.JWTRefreshExpiry),
	}
	if familyID != nil {
		session.FamilyID = *familyID
	}

	if err := s.repo.CreateRefreshToken(ctx, session); err != nil {
		return "", "", err
	}

	return accessToken, rawRefreshToken, nil
}

func toUserResponse(u *User, evs []UserEventRole) *UserResponse {
	role := u.Role
	if role != RoleDev && len(evs) > 0 {
		role = evs[0].Role
	}
	if evs == nil {
		evs = make([]UserEventRole, 0)
	}

	return &UserResponse{
		ID:          u.ID,
		Email:       u.Email,
		Name:        u.Name,
		PhoneNumber: u.PhoneNumber,
		KaelSub:     u.KaelSub,
		AvatarURL:   u.AvatarURL,
		Role:        role,
		Events:      evs,
		CreatedAt:   u.CreatedAt,
	}
}

func truncateUserAgent(ua string) string {
	const maxUALen = 512
	cleaned := strings.ReplaceAll(ua, "\x00", "")
	if len(cleaned) > maxUALen {
		return cleaned[:maxUALen]
	}
	return cleaned
}
