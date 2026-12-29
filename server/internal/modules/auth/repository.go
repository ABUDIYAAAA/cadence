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
	ErrRefreshTokenReused   = errors.New("refresh token reused")
	ErrRefreshTokenExpired  = errors.New("refresh token expired")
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

// CreateRefreshToken inserts a hashed Cadence refresh token for a new session family.
func (r *Repository) CreateRefreshToken(ctx context.Context, userID, tokenHash string, expiresAt time.Time) (*RefreshToken, error) {
	const q = `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id, user_id, token_hash, family_id, is_revoked, expires_at, created_at, revoked_at
	`
	var rt RefreshToken
	if err := r.db.QueryRow(ctx, q, userID, tokenHash, expiresAt).Scan(
		&rt.ID, &rt.UserID, &rt.TokenHash, &rt.FamilyID, &rt.IsRevoked, &rt.ExpiresAt, &rt.CreatedAt, &rt.RevokedAt,
	); err != nil {
		return nil, fmt.Errorf("create refresh token: %w", err)
	}
	return &rt, nil
}

// RotateRefreshToken atomically exchanges oldTokenHash for newTokenHash inside a single transaction
// using SELECT ... FOR UPDATE. Reusing an already-revoked token commits revocation of the entire
// family before returning ErrRefreshTokenReused.
func (r *Repository) RotateRefreshToken(ctx context.Context, oldTokenHash, newTokenHash string, newExpiresAt time.Time) (*User, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin rotate tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const selectQ = `
		SELECT rt.id, rt.user_id, rt.family_id, rt.is_revoked, rt.expires_at,
		       u.email, u.name, u.created_at, u.updated_at
		FROM refresh_tokens rt
		JOIN users u ON u.id = rt.user_id
		WHERE rt.token_hash = $1
		FOR UPDATE OF rt
	`
	var (
		tokenID   string
		familyID  string
		isRevoked bool
		expiresAt time.Time
		user      User
	)
	err = tx.QueryRow(ctx, selectQ, oldTokenHash).Scan(
		&tokenID, &user.ID, &familyID, &isRevoked, &expiresAt,
		&user.Email, &user.Name, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRefreshTokenNotFound
		}
		return nil, fmt.Errorf("lock refresh token: %w", err)
	}

	if isRevoked {
		const revokeFamilyQ = `
			UPDATE refresh_tokens
			SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
			WHERE family_id = $1 AND is_revoked = FALSE
		`
		if _, err := tx.Exec(ctx, revokeFamilyQ, familyID); err != nil {
			return nil, fmt.Errorf("revoke refresh token family: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit family revocation: %w", err)
		}
		return nil, ErrRefreshTokenReused
	}

	if time.Now().After(expiresAt) {
		const revokeOneQ = `
			UPDATE refresh_tokens
			SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
			WHERE id = $1 AND is_revoked = FALSE
		`
		if _, err := tx.Exec(ctx, revokeOneQ, tokenID); err != nil {
			return nil, fmt.Errorf("revoke expired refresh token: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit expired token revocation: %w", err)
		}
		return nil, ErrRefreshTokenExpired
	}

	const revokeQ = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`
	if _, err := tx.Exec(ctx, revokeQ, tokenID); err != nil {
		return nil, fmt.Errorf("revoke refresh token: %w", err)
	}

	const insertQ = `
		INSERT INTO refresh_tokens (user_id, token_hash, family_id, expires_at)
		VALUES ($1, $2, $3, $4)
	`
	if _, err := tx.Exec(ctx, insertQ, user.ID, newTokenHash, familyID, newExpiresAt); err != nil {
		return nil, fmt.Errorf("insert rotated refresh token: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit rotate tx: %w", err)
	}
	return &user, nil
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
