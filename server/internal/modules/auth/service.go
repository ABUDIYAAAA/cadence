package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/ratelimit"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
)

var (
	ErrInvalidRefreshToken = errors.New("invalid or expired refresh token")
	ErrInvalidDeviceID     = errors.New("valid device cookie required")
	ErrInvalidTheme        = errors.New("theme must be one of: light, dark, system")
	ErrInvalidWorkspace    = errors.New("current_workspace must be at most 255 characters")
)

type authHook struct {
	name string
	fn   func(ctx context.Context, userID, email string) error
}

// Service uses Kael strictly as the identity provider and issues/rotates Cadence-owned JWT & refresh tokens.
type Service struct {
	repo        *Repository
	kael        *KaelClient
	cfg         *config.Config
	auditor     pkgAudit.Recorder
	logger             *slog.Logger
	onAuthHooks              []authHook
	onUserDisconnected       func(ctx context.Context, userID string)
	onUserDeviceDisconnected func(ctx context.Context, userID, deviceID string)
	tokenVersions            *TokenVersionStore
}

// WithTokenVersionStore wires the Redis-backed token version store used to immediately
// invalidate stateless access tokens on logout and session revocation.
func (s *Service) WithTokenVersionStore(store *TokenVersionStore) *Service {
	s.tokenVersions = store
	return s
}

func (s *Service) bumpTokenVersion(ctx context.Context, userID string) {
	if userID == "" {
		return
	}
	newVersion, err := s.repo.IncrementTokenVersion(ctx, userID)
	if err != nil {
		s.logger.Warn("failed to increment user token_version", slog.String("user_id", userID), slog.Any("error", err))
		return
	}
	if s.tokenVersions != nil {
		if err := s.tokenVersions.Set(ctx, userID, newVersion); err != nil {
			s.logger.Warn("failed to cache updated user token_version", slog.String("user_id", userID), slog.Any("error", err))
		}
	}
}

// WithUserDisconnectHook registers a callback invoked on global revoke-all-sessions to close all live WS connections for a user.
func (s *Service) WithUserDisconnectHook(fn func(ctx context.Context, userID string)) *Service {
	s.onUserDisconnected = fn
	return s
}

// WithUserDeviceDisconnectHook registers a callback invoked on single-device logout/session revoke
// to close only that device's live WS connections.
func (s *Service) WithUserDeviceDisconnectHook(fn func(ctx context.Context, userID, deviceID string)) *Service {
	s.onUserDeviceDisconnected = fn
	return s
}

func (s *Service) revokeDevice(ctx context.Context, userID, deviceID string) {
	if userID == "" || deviceID == "" {
		return
	}
	if s.tokenVersions != nil {
		if err := s.tokenVersions.RevokeDevice(ctx, userID, deviceID, s.cfg.JWTAccessExpiry); err != nil {
			s.logger.Warn("failed to mark device revoked in Redis", slog.String("user_id", userID), slog.String("device_id", deviceID), slog.Any("error", err))
		}
	}
	if s.onUserDeviceDisconnected != nil {
		s.onUserDeviceDisconnected(ctx, userID, deviceID)
	}
}

func NewService(repo *Repository, kael *KaelClient, cfg *config.Config) *Service {
	return &Service{
		repo:   repo,
		kael:   kael,
		cfg:    cfg,
		logger: slog.Default(),
	}
}

// WithLogger attaches a structured logger to the auth service.
func (s *Service) WithLogger(logger *slog.Logger) *Service {
	if logger != nil {
		s.logger = logger
	}
	return s
}

// WithAuditor attaches a strongly-typed audit recorder to the auth service.
func (s *Service) WithAuditor(auditor pkgAudit.Recorder) *Service {
	s.auditor = auditor
	if s.repo != nil {
		s.repo.WithAuditor(auditor)
	}
	return s
}

// WithOnUserAuthenticated registers a post-login hook (e.g. claiming pending email invites).
// Multiple calls append independent hooks that run without short-circuiting each other.
func (s *Service) WithOnUserAuthenticated(fn func(ctx context.Context, userID, email string) error) *Service {
	return s.AddOnUserAuthenticated("on_user_authenticated", fn)
}

// AddOnUserAuthenticated registers a named post-login hook; failures are logged and do not block other hooks.
func (s *Service) AddOnUserAuthenticated(name string, fn func(ctx context.Context, userID, email string) error) *Service {
	if fn != nil {
		s.onAuthHooks = append(s.onAuthHooks, authHook{name: name, fn: fn})
	}
	return s
}

func (s *Service) recordAudit(ctx context.Context, ev pkgAudit.Event) {
	pkgAudit.EmitEvent(ctx, s.auditor, s.logger, ev)
}

// GetAuthURL builds the Kael authorization URL with PKCE S256, state, and nonce.
func (s *Service) GetAuthURL(state, nonce, codeChallenge string) string {
	return s.kael.BuildAuthorizeURL(state, nonce, codeChallenge)
}

// HandleCallback verifies identity via Kael, upserts (id, email, name), and issues device-bound Cadence tokens.
func (s *Service) HandleCallback(ctx context.Context, code, codeVerifier, expectedNonce, deviceID string, userAgent, ipAddress *string) (*User, *TokenPair, error) {
	if deviceID == "" || deviceID == "anonymous" {
		return nil, nil, ErrInvalidDeviceID
	}

	kaelTokens, err := s.kael.ExchangeCode(ctx, code, codeVerifier)
	if err != nil {
		return nil, nil, err
	}

	identity, err := s.kael.VerifyIDToken(ctx, kaelTokens.IDToken, expectedNonce)
	if err != nil {
		return nil, nil, err
	}

	email := strings.ToLower(strings.TrimSpace(identity.Email))
	name := strings.TrimSpace(identity.Name)
	if name == "" {
		if local, _, ok := strings.Cut(email, "@"); ok && local != "" {
			name = local
		} else {
			name = email
		}
	}

	user, err := s.repo.UpsertUser(ctx, identity.UserID, email, name)
	if err != nil {
		return nil, nil, err
	}
	if hydrated, hErr := s.repo.GetUserByID(ctx, user.ID); hErr == nil && hydrated != nil {
		user = hydrated
	}

	for _, hook := range s.onAuthHooks {
		if err := hook.fn(ctx, user.ID, user.Email); err != nil {
			s.logger.Warn("post-login hook failed",
				slog.String("hook", hook.name),
				slog.String("user_id", user.ID),
				slog.Any("error", err),
			)
		}
	}

	accessToken, err := s.generateAccessToken(user, deviceID)
	if err != nil {
		return nil, nil, err
	}

	rawRefresh, err := utils.GenerateRandomToken(32)
	if err != nil {
		return nil, nil, fmt.Errorf("generate refresh token: %w", err)
	}

	expiresAt := time.Now().Add(s.cfg.JWTRefreshExpiry)
	if _, err := s.repo.CreateRefreshToken(ctx, user.ID, deviceID, utils.HashToken(rawRefresh), userAgent, ipAddress, expiresAt); err != nil {
		return nil, nil, err
	}
	if s.tokenVersions != nil {
		if err := s.tokenVersions.ClearDeviceRevocation(ctx, user.ID, deviceID); err != nil {
			s.logger.Warn("failed to clear device revocation on login", slog.String("user_id", user.ID), slog.String("device_id", deviceID), slog.Any("error", err))
		}
		tv := user.TokenVersion
		if tv < 1 {
			tv = 1
		}
		_ = s.tokenVersions.Set(ctx, user.ID, tv)
	}

	if s.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionAuthLoginSuccess,
			pkgAudit.TargetUser,
			user.ID,
			"User signed in via Kael",
			pkgAudit.AuthLoginMetadata{Provider: "kael"},
		)
		if err == nil {
			ev.Actor = pkgAudit.Actor{ID: &user.ID, Email: user.Email}
			s.recordAudit(ctx, ev)
		}
	}

	return user, &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
	}, nil
}

// Refresh atomically rotates a device-bound Cadence refresh token in a single DB transaction.
// Reusing a revoked token or presenting a mismatched device ID revokes the entire session family.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken, deviceID string) (*TokenPair, error) {
	if rawRefreshToken == "" || deviceID == "" || deviceID == "anonymous" {
		return nil, ErrInvalidRefreshToken
	}

	newRawRefresh, err := utils.GenerateRandomToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	newExpiresAt := time.Now().Add(s.cfg.JWTRefreshExpiry)
	user, err := s.repo.RotateRefreshToken(
		ctx,
		utils.HashToken(rawRefreshToken),
		utils.HashToken(newRawRefresh),
		deviceID,
		newExpiresAt,
	)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenReused) || errors.Is(err, ErrRefreshTokenDeviceMismatch) {
			if s.auditor != nil {
				if ev, evErr := pkgAudit.NewEvent(
					pkgAudit.ActionAuthRefreshReuse,
					pkgAudit.TargetSession,
					"",
					"Refresh token reuse or device mismatch revoked session family",
					pkgAudit.SessionRevokedMetadata{Reason: err.Error()},
				); evErr == nil {
					s.recordAudit(ctx, ev)
				}
			}
			return nil, ErrInvalidRefreshToken
		}
		if errors.Is(err, ErrRefreshTokenNotFound) || errors.Is(err, ErrRefreshTokenExpired) {
			return nil, ErrInvalidRefreshToken
		}
		return nil, err
	}

	accessToken, err := s.generateAccessToken(user, deviceID)
	if err != nil {
		return nil, err
	}

	return &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: newRawRefresh,
	}, nil
}

// Logout revokes only the caller's local refresh token family and disconnects active WebSockets
// for that device even when the caller's JWT access token has already expired (V2-CRIT-02).
func (s *Service) Logout(ctx context.Context, rawRefreshToken string) error {
	var (
		userID   string
		familyID string
		deviceID string
	)
	if rawRefreshToken != "" {
		uid, famID, devID, err := s.repo.RevokeRefreshTokenByHashWithDevice(ctx, utils.HashToken(rawRefreshToken))
		if err != nil {
			return err
		}
		userID = uid
		familyID = famID
		deviceID = devID
	}
	if userID == "" {
		if uid, ok := GetUserID(ctx); ok && uid != "" {
			userID = uid
		}
	}
	if deviceID == "" {
		if claims, ok := GetUserClaims(ctx); ok && claims != nil && claims.DeviceID != "" {
			deviceID = claims.DeviceID
		} else if d := ratelimit.GetDeviceID(ctx); d != "" && d != "anonymous" {
			deviceID = d
		}
	}
	auditCtx := ctx
	if userID != "" {
		if existing, ok := GetUserID(ctx); !ok || existing == "" {
			auditCtx = WithUserClaims(ctx, &utils.AccessTokenClaims{UserID: userID})
		}
	}
	s.recordAudit(auditCtx, pkgAudit.NewSimpleEvent(
		pkgAudit.ActionAuthLogout,
		pkgAudit.TargetSession,
		familyID,
		"User logged out",
	))
	if userID != "" && deviceID != "" {
		s.revokeDevice(ctx, userID, deviceID)
	}
	return nil
}

// ListSessions returns all active login sessions for the user.
func (s *Service) ListSessions(ctx context.Context, userID, currentDeviceID string) ([]Session, error) {
	return s.repo.ListActiveSessions(ctx, userID, currentDeviceID)
}

// RevokeSession revokes a single session owned by userID and returns the revoked device ID.
func (s *Service) RevokeSession(ctx context.Context, userID, sessionID string) (string, error) {
	devID, err := s.repo.RevokeSessionByFamily(ctx, userID, sessionID)
	if err != nil {
		return "", err
	}
	if s.auditor != nil && (s.repo == nil || s.repo.auditor == nil) {
		if ev, evErr := pkgAudit.NewEvent(
			pkgAudit.ActionAuthSessionRevoked,
			pkgAudit.TargetSession,
			sessionID,
			"Revoked user session",
			pkgAudit.SessionRevokedMetadata{SessionID: sessionID},
		); evErr == nil {
			s.recordAudit(ctx, ev)
		}
	}
	s.revokeDevice(ctx, userID, devID)
	return devID, nil
}

// RevokeOtherSessionsByFamily revokes all active sessions for userID except the family identified
// by rawRefreshToken (falling back to deviceID when no refresh token cookie is available).
func (s *Service) RevokeOtherSessionsByFamily(ctx context.Context, userID, rawRefreshToken, deviceID string) (int64, error) {
	if rawRefreshToken != "" && deviceID != "" {
		if famID, err := s.repo.LookupRefreshTokenFamily(ctx, utils.HashToken(rawRefreshToken), deviceID); err == nil && famID != "" {
			revokedDevs, err := s.repo.RevokeOtherSessionsByFamilyReturningDevices(ctx, userID, famID)
			if err != nil {
				return 0, err
			}
			n := int64(len(revokedDevs))
			if s.auditor != nil {
				if ev, evErr := pkgAudit.NewEvent(
					pkgAudit.ActionAuthSessionsRevoked,
					pkgAudit.TargetSession,
					userID,
					"Revoked other user sessions",
					pkgAudit.SessionRevokedMetadata{RevokedCount: n, IncludeCurrent: false},
				); evErr == nil {
					s.recordAudit(ctx, ev)
				}
			}
			for _, d := range revokedDevs {
				if d != deviceID {
					s.revokeDevice(ctx, userID, d)
				}
			}
			return n, nil
		}
	}
	return s.RevokeOtherSessions(ctx, userID, deviceID)
}

// RevokeOtherSessions revokes all active sessions for userID except keepDeviceID.
func (s *Service) RevokeOtherSessions(ctx context.Context, userID, keepDeviceID string) (int64, error) {
	revokedDevs, err := s.repo.RevokeOtherSessionsReturningDevices(ctx, userID, keepDeviceID)
	if err != nil {
		return 0, err
	}
	n := int64(len(revokedDevs))
	if s.auditor != nil {
		if ev, evErr := pkgAudit.NewEvent(
			pkgAudit.ActionAuthSessionsRevoked,
			pkgAudit.TargetSession,
			userID,
			"Revoked other user sessions",
			pkgAudit.SessionRevokedMetadata{RevokedCount: n, IncludeCurrent: false},
		); evErr == nil {
			s.recordAudit(ctx, ev)
		}
	}
	for _, d := range revokedDevs {
		s.revokeDevice(ctx, userID, d)
	}
	return n, nil
}

// RevokeAllSessions revokes every active session for userID.
func (s *Service) RevokeAllSessions(ctx context.Context, userID string) (int64, error) {
	n, err := s.repo.RevokeAllSessions(ctx, userID)
	if err != nil {
		return 0, err
	}
	if s.auditor != nil {
		if ev, evErr := pkgAudit.NewEvent(
			pkgAudit.ActionAuthSessionsRevoked,
			pkgAudit.TargetSession,
			userID,
			"Revoked all user sessions",
			pkgAudit.SessionRevokedMetadata{RevokedCount: n, IncludeCurrent: true},
		); evErr == nil {
			s.recordAudit(ctx, ev)
		}
	}
	if s.onUserDisconnected != nil {
		s.onUserDisconnected(ctx, userID)
	}
	s.bumpTokenVersion(ctx, userID)
	return n, nil
}

// GetUser fetches the minimal user record and synced preferences by ID.
func (s *Service) GetUser(ctx context.Context, userID string) (*User, error) {
	return s.repo.GetUserByID(ctx, userID)
}

// UpdatePreferences validates and persists partial preference updates for cross-device sync.
func (s *Service) UpdatePreferences(ctx context.Context, userID string, req UpdatePreferencesRequest) (*UserPreferences, error) {
	var theme *string
	if req.Theme != nil {
		normalized := strings.ToLower(strings.TrimSpace(*req.Theme))
		switch normalized {
		case "light", "dark", "system":
			theme = &normalized
		default:
			return nil, ErrInvalidTheme
		}
	}

	setWorkspace := req.CurrentWorkspace != nil
	var workspace *string
	if setWorkspace {
		trimmed := strings.TrimSpace(*req.CurrentWorkspace)
		if len(trimmed) > 255 {
			return nil, ErrInvalidWorkspace
		}
		if trimmed != "" {
			workspace = &trimmed
		}
	}

	prefs, err := s.repo.UpsertUserPreferences(ctx, userID, theme, setWorkspace, workspace)
	if err != nil {
		return nil, err
	}
	if s.auditor != nil {
		if ev, evErr := pkgAudit.NewEvent(
			pkgAudit.ActionAuthPreferencesSet,
			pkgAudit.TargetPreferences,
			userID,
			"Updated user preferences",
			pkgAudit.PreferencesUpdatedMetadata{Theme: theme, CurrentWorkspace: workspace},
		); evErr == nil {
			s.recordAudit(ctx, ev)
		}
	}
	return prefs, nil
}

func (s *Service) ListMyAuditLogs(ctx context.Context, userID string, limit, offset int) ([]UserAuditLog, int64, error) {
	return s.repo.ListMyAuditLogs(ctx, userID, limit, offset)
}

func (s *Service) generateAccessToken(user *User, deviceID string) (string, error) {
	tv := user.TokenVersion
	if tv < 1 {
		tv = 1
	}
	accessToken, err := utils.GenerateAccessTokenWithDevice(
		user.ID,
		user.Email,
		"",
		deviceID,
		tv,
		s.cfg.JWTAccessSecret,
		s.cfg.JWTAccessExpiry,
	)
	if err != nil {
		return "", fmt.Errorf("generate access token: %w", err)
	}
	return accessToken, nil
}
