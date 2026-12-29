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

	accessToken, err := s.generateAccessToken(user)
	if err != nil {
		return nil, nil, err
	}

	rawRefresh, err := utils.GenerateRandomToken(32)
	if err != nil {
		return nil, nil, fmt.Errorf("generate refresh token: %w", err)
	}

	expiresAt := time.Now().Add(s.cfg.JWTRefreshExpiry)
	if _, err := s.repo.CreateRefreshToken(ctx, user.ID, utils.HashToken(rawRefresh), expiresAt); err != nil {
		return nil, nil, err
	}

	return user, &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
	}, nil
}

// Refresh atomically rotates a Cadence-owned refresh token in a single DB transaction.
// Reusing a revoked token revokes the entire session family.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken string) (*TokenPair, error) {
	if rawRefreshToken == "" {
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
		newExpiresAt,
	)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) ||
			errors.Is(err, ErrRefreshTokenReused) ||
			errors.Is(err, ErrRefreshTokenExpired) {
			return nil, ErrInvalidRefreshToken
		}
		return nil, err
	}

	accessToken, err := s.generateAccessToken(user)
	if err != nil {
		return nil, err
	}

	return &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: newRawRefresh,
	}, nil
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

func (s *Service) generateAccessToken(user *User) (string, error) {
	accessToken, err := utils.GenerateAccessToken(
		user.ID,
		user.Email,
		"",
		1,
		s.cfg.JWTAccessSecret,
		s.cfg.JWTAccessExpiry,
	)
	if err != nil {
		return "", fmt.Errorf("generate access token: %w", err)
	}
	return accessToken, nil
}
