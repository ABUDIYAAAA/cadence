package canvasflow

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

func (s *Service) StartConnect(ctx context.Context, userID, scope, festSlug, returnPath string) (string, error) {
	if !s.IsConfigured() {
		return "", ErrNotConfigured
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = ConnectionScopeUser
	}
	if scope != ConnectionScopeFest && scope != ConnectionScopeUser {
		return "", ErrInvalidScope
	}

	var festID string
	if scope == ConnectionScopeFest {
		if strings.TrimSpace(festSlug) == "" {
			return "", ErrInvalidScope
		}
		fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
		if err != nil {
			return "", err
		}
		festID = fest.ID
	}

	state, err := GenerateRandomBase64URL()
	if err != nil {
		return "", err
	}
	verifier, err := GenerateRandomBase64URL()
	if err != nil {
		return "", err
	}

	payload := OAuthStatePayload{
		State:      state,
		Verifier:   verifier,
		UserID:     userID,
		Scope:      scope,
		FestSlug:   festSlug,
		FestID:     festID,
		ReturnPath: returnPath,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if s.redis == nil {
		return "", ErrNotConfigured
	}
	if err := s.redis.Set(ctx, oauthStatePrefix+state, raw, oauthStateTTL).Err(); err != nil {
		return "", fmt.Errorf("store oauth state: %w", err)
	}

	// Pass identity_provider=kael so Cadence users signed out of CanvasFlow go straight to Kael SSO.
	return s.client.BuildAuthorizeURL(s.redirectURI, DefaultOAuthScope, state, verifier, "kael")
}

func (s *Service) CompleteConnect(ctx context.Context, userID, userKaelID, state, code string) (*Connection, *OAuthStatePayload, error) {
	if !s.IsConfigured() || s.redis == nil {
		return nil, nil, ErrNotConfigured
	}
	if state == "" || code == "" {
		return nil, nil, ErrInvalidOAuthState
	}

	// Single-use state: GETDEL ensures a callback cannot be replayed.
	raw, err := s.redis.GetDel(ctx, oauthStatePrefix+state).Bytes()
	if err != nil {
		return nil, nil, ErrInvalidOAuthState
	}
	var saved OAuthStatePayload
	if err := json.Unmarshal(raw, &saved); err != nil || saved.State != state || saved.UserID != userID {
		return nil, nil, ErrInvalidOAuthState
	}

	pair, err := s.client.ExchangeCode(ctx, code, saved.Verifier, s.redirectURI)
	if err != nil {
		return nil, &saved, err
	}

	me, err := s.client.WhoConnected(ctx, pair.AccessToken)
	if err != nil {
		return nil, &saved, err
	}

	accessEnc, err := s.cipher.Encrypt(pair.AccessToken)
	if err != nil {
		return nil, &saved, err
	}
	refreshEnc, err := s.cipher.Encrypt(pair.RefreshToken)
	if err != nil {
		return nil, &saved, err
	}

	kaelMismatch := false
	if userKaelID != "" && me.KaelID != nil && *me.KaelID != "" && *me.KaelID != userKaelID {
		kaelMismatch = true
	}

	var festIDPtr *string
	if saved.FestID != "" {
		f := saved.FestID
		festIDPtr = &f
	}
	scopes := me.Scopes
	if len(scopes) == 0 {
		scopes = strings.Fields(DefaultOAuthScope)
	}

	conn, err := s.repo.CreateConnection(ctx, Connection{
		Scope:            saved.Scope,
		FestID:           festIDPtr,
		OwnerUserID:      userID,
		CanvasFlowUserID: me.UserID,
		CanvasFlowKaelID: me.KaelID,
		KaelMismatch:     kaelMismatch,
		Scopes:           scopes,
		AccessTokenEnc:   accessEnc,
		RefreshTokenEnc:  refreshEnc,
		ExpiresAt:        time.Now().UTC().Add(time.Duration(pair.ExpiresIn) * time.Second),
	})
	if err != nil {
		// Best-effort revoke if we couldn't save (e.g. already connected).
		_ = s.client.RevokeToken(ctx, pair.RefreshToken)
		return nil, &saved, err
	}
	return conn, &saved, nil
}

func (s *Service) ListConnections(ctx context.Context, userID, festSlug string) ([]Connection, error) {
	var festID *string
	if strings.TrimSpace(festSlug) != "" {
		fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
		if err != nil {
			return nil, err
		}
		if access != nil && access.HasPermission(fests.PermFestFormsRead) {
			festID = &fest.ID
		}
	}
	return s.repo.ListConnectionsForUserAndFest(ctx, userID, festID)
}

func (s *Service) Disconnect(ctx context.Context, userID, festSlug, connectionID string) error {
	if !s.IsConfigured() {
		return ErrNotConfigured
	}
	conn, err := s.repo.GetConnectionByID(ctx, connectionID)
	if err != nil {
		return err
	}
	if conn.Scope == ConnectionScopeUser {
		if conn.OwnerUserID != userID {
			return ErrForbidden
		}
	} else {
		if festSlug == "" {
			return ErrForbidden
		}
		fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
		if err != nil {
			return err
		}
		if conn.FestID == nil || *conn.FestID != fest.ID {
			return ErrForbidden
		}
		if fest.Status == fests.StatusArchived {
			return ErrFestArchived
		}
	}

	if len(conn.RefreshTokenEnc) > 0 {
		if refreshToken, decErr := s.cipher.Decrypt(conn.RefreshTokenEnc); decErr == nil && refreshToken != "" {
			if revErr := s.client.RevokeToken(ctx, refreshToken); revErr != nil {
				s.logger.Warn("canvasflow token revoke failed; proceeding with local disconnect", slog.String("connection_id", conn.ID), slog.Any("error", revErr))
			}
		}
	}
	if err := s.repo.MarkConnectionDisconnected(ctx, conn.ID); err != nil {
		return err
	}
	if conn.FestID != nil && *conn.FestID != "" {
		s.recordAudit(ctx, *conn.FestID, userID, pkgAudit.ActionCanvasFlowConnectionDisconnected, conn.ID,
			fmt.Sprintf("Disconnected CanvasFlow connection %s", conn.ID),
			map[string]any{"connection_id": conn.ID, "scope": conn.Scope},
		)
	}
	return nil
}

// --- Forms ---

func (s *Service) resolveConnectionForFest(ctx context.Context, festID, userID, requestedConnID string) (*Connection, error) {
	if requestedConnID != "" {
		conn, err := s.repo.GetConnectionByID(ctx, requestedConnID)
		if err != nil {
			return nil, err
		}
		if conn.Status != ConnectionStatusActive {
			return nil, ErrNeedsReconnect
		}
		if conn.Scope == ConnectionScopeFest && (conn.FestID == nil || *conn.FestID != festID) {
			return nil, ErrForbidden
		}
		if conn.Scope == ConnectionScopeUser && conn.OwnerUserID != userID {
			return nil, ErrForbidden
		}
		return conn, nil
	}
	conns, err := s.repo.ListConnectionsForUserAndFest(ctx, userID, &festID)
	if err != nil {
		return nil, err
	}
	// Prefer fest-level default connection, then user's personal connection.
	for i := range conns {
		if conns[i].Scope == ConnectionScopeFest && conns[i].Status == ConnectionStatusActive {
			return &conns[i], nil
		}
	}
	for i := range conns {
		if conns[i].Scope == ConnectionScopeUser && conns[i].Status == ConnectionStatusActive {
			return &conns[i], nil
		}
	}
	return nil, ErrConnectionNotFound
}

