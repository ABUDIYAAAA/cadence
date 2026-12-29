package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/pkg/utils"
)

var ErrInvalidRefreshToken = errors.New("invalid or expired refresh token")

// Service uses Kael strictly as the identity provider and issues/rotates Cadence-owned JWT & refresh tokens.
type Service struct {
	repo *Repository
	kael *KaelClient
	cfg  *config.Config
}

func NewService(repo *Repository, kael *KaelClient, cfg *config.Config) *Service {
	return &Service{
		repo: repo,
		kael: kael,
		cfg:  cfg,
	}
}

// GetAuthURL builds the Kael authorization URL with PKCE S256, state, and nonce.
func (s *Service) GetAuthURL(state, nonce, codeChallenge string) string {
	return s.kael.BuildAuthorizeURL(state, nonce, codeChallenge)
}

// HandleCallback verifies identity via Kael, upserts (id, email, name), and issues Cadence-owned tokens.
func (s *Service) HandleCallback(ctx context.Context, code, codeVerifier, expectedNonce string) (*User, *TokenPair, error) {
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

	pair, err := s.issueTokenPair(ctx, user, "")
	if err != nil {
		return nil, nil, err
	}
	return user, pair, nil
}

// Refresh rotates a Cadence-owned refresh token in Postgres and issues a fresh access + refresh token pair.
// Reusing a revoked token revokes its entire family.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken string) (*TokenPair, error) {
	if rawRefreshToken == "" {
		return nil, ErrInvalidRefreshToken
	}

	tokenHash := utils.HashToken(rawRefreshToken)
	stored, err := s.repo.GetRefreshTokenByHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			return nil, ErrInvalidRefreshToken
		}
		return nil, err
	}

	if stored.IsRevoked {
		_ = s.repo.RevokeRefreshTokenFamily(ctx, stored.FamilyID)
		return nil, ErrInvalidRefreshToken
	}
	if time.Now().After(stored.ExpiresAt) {
		_ = s.repo.RevokeRefreshToken(ctx, stored.ID)
		return nil, ErrInvalidRefreshToken
	}

	if err := s.repo.RevokeRefreshToken(ctx, stored.ID); err != nil {
		return nil, err
	}

	user, err := s.repo.GetUserByID(ctx, stored.UserID)
	if err != nil {
		return nil, ErrInvalidRefreshToken
	}

	return s.issueTokenPair(ctx, user, stored.FamilyID)
}

// Logout revokes our local refresh token (no Kael OIDC revoke).
func (s *Service) Logout(ctx context.Context, rawRefreshToken string) error {
	if rawRefreshToken == "" {
		return nil
	}
	return s.repo.RevokeRefreshTokenByHash(ctx, utils.HashToken(rawRefreshToken))
}

// GetUser fetches the minimal user record by ID.
func (s *Service) GetUser(ctx context.Context, userID string) (*User, error) {
	return s.repo.GetUserByID(ctx, userID)
}

func (s *Service) issueTokenPair(ctx context.Context, user *User, familyID string) (*TokenPair, error) {
	accessToken, err := utils.GenerateAccessToken(
		user.ID,
		user.Email,
		"",
		1,
		s.cfg.JWTAccessSecret,
		s.cfg.JWTAccessExpiry,
	)
	if err != nil {
		return nil, fmt.Errorf("generate access token: %w", err)
	}

	rawRefresh, err := utils.GenerateRandomToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	expiresAt := time.Now().Add(s.cfg.JWTRefreshExpiry)
	if _, err := s.repo.CreateRefreshToken(ctx, user.ID, utils.HashToken(rawRefresh), familyID, expiresAt); err != nil {
		return nil, err
	}

	return &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
	}, nil
}
