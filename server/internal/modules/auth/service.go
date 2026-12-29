package auth

import (
	"context"
	"strings"
)

// Service orchestrates Kael OIDC authentication and minimal user persistence.
type Service struct {
	repo *Repository
	kael *KaelClient
}

func NewService(repo *Repository, kael *KaelClient) *Service {
	return &Service{
		repo: repo,
		kael: kael,
	}
}

// GetAuthURL builds the Kael authorization URL with PKCE S256, state, and nonce.
func (s *Service) GetAuthURL(state, nonce, codeChallenge string) string {
	return s.kael.BuildAuthorizeURL(state, nonce, codeChallenge)
}

// HandleCallback exchanges the authorization code, verifies the ID token, and upserts (id, email, name).
func (s *Service) HandleCallback(ctx context.Context, code, codeVerifier, expectedNonce string) (*User, *KaelTokens, error) {
	tokens, err := s.kael.ExchangeCode(ctx, code, codeVerifier)
	if err != nil {
		return nil, nil, err
	}

	identity, err := s.kael.VerifyIDToken(ctx, tokens.IDToken, expectedNonce)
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
	return user, tokens, nil
}

// Refresh rotates a single-use Kael refresh token.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (*KaelTokens, error) {
	return s.kael.RefreshTokens(ctx, refreshToken)
}

// GetUser fetches the minimal user record by ID.
func (s *Service) GetUser(ctx context.Context, userID string) (*User, error) {
	return s.repo.GetUserByID(ctx, userID)
}
