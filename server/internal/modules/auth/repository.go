package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrUserNotFound         = errors.New("user not found")
	ErrRefreshTokenNotFound = errors.New("refresh token not found")
)

// Repository persists the minimal Kael-backed user record and Cadence-owned refresh tokens.
type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// UpsertUser creates or updates a user keyed on Kael's immutable sub UUID.
func (r *Repository) UpsertUser(ctx context.Context, id, email, name string) (*User, error) {
	const q = `
		INSERT INTO users (id, email, name)
		VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET
			email = EXCLUDED.email,
			name = EXCLUDED.name,
			updated_at = CURRENT_TIMESTAMP
		RETURNING id, email, name, created_at, updated_at
	`
	var u User
	if err := r.db.QueryRow(ctx, q, id, email, name).Scan(
		&u.ID, &u.Email, &u.Name, &u.CreatedAt, &u.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("upsert user: %w", err)
	}
	return &u, nil
}

// GetUserByID retrieves a user by Kael user ID (sub UUID).
func (r *Repository) GetUserByID(ctx context.Context, id string) (*User, error) {
	const q = `
		SELECT id, email, name, created_at, updated_at
		FROM users
		WHERE id = $1
	`
	var u User
	err := r.db.QueryRow(ctx, q, id).Scan(
		&u.ID, &u.Email, &u.Name, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return &u, nil
}

// CreateRefreshToken inserts a hashed Cadence refresh token. If familyID is empty, Postgres generates one.
func (r *Repository) CreateRefreshToken(ctx context.Context, userID, tokenHash, familyID string, expiresAt time.Time) (*RefreshToken, error) {
	var rt RefreshToken
	var err error
	if familyID == "" {
		const q = `
			INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
			VALUES ($1, $2, $3)
			RETURNING id, user_id, token_hash, family_id, is_revoked, expires_at, created_at, revoked_at
		`
		err = r.db.QueryRow(ctx, q, userID, tokenHash, expiresAt).Scan(
			&rt.ID, &rt.UserID, &rt.TokenHash, &rt.FamilyID, &rt.IsRevoked, &rt.ExpiresAt, &rt.CreatedAt, &rt.RevokedAt,
		)
	} else {
		const q = `
			INSERT INTO refresh_tokens (user_id, token_hash, family_id, expires_at)
			VALUES ($1, $2, $3, $4)
			RETURNING id, user_id, token_hash, family_id, is_revoked, expires_at, created_at, revoked_at
		`
		err = r.db.QueryRow(ctx, q, userID, tokenHash, familyID, expiresAt).Scan(
			&rt.ID, &rt.UserID, &rt.TokenHash, &rt.FamilyID, &rt.IsRevoked, &rt.ExpiresAt, &rt.CreatedAt, &rt.RevokedAt,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("create refresh token: %w", err)
	}
	return &rt, nil
}

// GetRefreshTokenByHash looks up a refresh token by its SHA-256 hash.
func (r *Repository) GetRefreshTokenByHash(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	const q = `
		SELECT id, user_id, token_hash, family_id, is_revoked, expires_at, created_at, revoked_at
		FROM refresh_tokens
		WHERE token_hash = $1
	`
	var rt RefreshToken
	err := r.db.QueryRow(ctx, q, tokenHash).Scan(
		&rt.ID, &rt.UserID, &rt.TokenHash, &rt.FamilyID, &rt.IsRevoked, &rt.ExpiresAt, &rt.CreatedAt, &rt.RevokedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRefreshTokenNotFound
		}
		return nil, fmt.Errorf("get refresh token: %w", err)
	}
	return &rt, nil
}

// RevokeRefreshToken marks a single refresh token revoked by ID.
func (r *Repository) RevokeRefreshToken(ctx context.Context, id string) error {
	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND is_revoked = FALSE
	`
	_, err := r.db.Exec(ctx, q, id)
	if err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

// RevokeRefreshTokenByHash marks a single refresh token revoked by hash (used on logout).
func (r *Repository) RevokeRefreshTokenByHash(ctx context.Context, tokenHash string) error {
	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE token_hash = $1 AND is_revoked = FALSE
	`
	_, err := r.db.Exec(ctx, q, tokenHash)
	if err != nil {
		return fmt.Errorf("revoke refresh token by hash: %w", err)
	}
	return nil
}

// RevokeRefreshTokenFamily revokes every token in a rotation family (reuse detection).
func (r *Repository) RevokeRefreshTokenFamily(ctx context.Context, familyID string) error {
	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE family_id = $1 AND is_revoked = FALSE
	`
	_, err := r.db.Exec(ctx, q, familyID)
	if err != nil {
		return fmt.Errorf("revoke refresh token family: %w", err)
	}
	return nil
}
