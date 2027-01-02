package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrUserNotFound               = errors.New("user not found")
	ErrRefreshTokenNotFound       = errors.New("refresh token not found")
	ErrRefreshTokenReused         = errors.New("refresh token reused")
	ErrRefreshTokenExpired        = errors.New("refresh token expired")
	ErrRefreshTokenDeviceMismatch = errors.New("refresh token device mismatch")
	ErrSessionNotFound            = errors.New("session not found")
)

// Repository persists the minimal Kael-backed user record and Cadence-owned refresh tokens.
type Repository struct {
	db      *pgxpool.Pool
	auditor pkgAudit.Recorder
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) WithAuditor(rec pkgAudit.Recorder) *Repository {
	r.auditor = rec
	return r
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
		RETURNING id, email, name, token_version, created_at, updated_at
	`
	var u User
	err := r.db.QueryRow(ctx, q, id, email, name).Scan(
		&u.ID, &u.Email, &u.Name, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt,
	)
	if err == nil {
		return &u, nil
	}

	// If Kael reassigned/changed an email that is still held by another local user row,
	// release the stale email on the conflicting row inside a transaction so login does not lock out.
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return nil, fmt.Errorf("upsert user: %w", err)
	}

	tx, txErr := r.db.Begin(ctx)
	if txErr != nil {
		return nil, fmt.Errorf("upsert user begin tx: %w", txErr)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, rErr := tx.Exec(ctx, `
		UPDATE users
		SET email = email || '.released.' || id::text,
		    updated_at = CURRENT_TIMESTAMP
		WHERE LOWER(email) = LOWER($1) AND id <> $2::uuid
	`, email, id); rErr != nil {
		return nil, fmt.Errorf("release conflicting email: %w", rErr)
	}

	if err := tx.QueryRow(ctx, q, id, email, name).Scan(
		&u.ID, &u.Email, &u.Name, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("upsert user after email release: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("upsert user commit tx: %w", err)
	}
	return &u, nil
}

// GetUserByID retrieves a user and their synced preferences in a single query.
func (r *Repository) GetUserByID(ctx context.Context, id string) (*User, error) {
	const q = `
		SELECT u.id, u.email, u.name, u.token_version, u.created_at, u.updated_at,
		       COALESCE(p.theme, 'system'), p.current_workspace, COALESCE(p.updated_at, u.updated_at)
		FROM users u
		LEFT JOIN user_preferences p ON p.user_id = u.id
		WHERE u.id = $1
	`
	var u User
	err := r.db.QueryRow(ctx, q, id).Scan(
		&u.ID, &u.Email, &u.Name, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt,
		&u.Preferences.Theme, &u.Preferences.CurrentWorkspace, &u.Preferences.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return &u, nil
}

// UserAuditLog represents a non-fest auth.* audit entry owned by the authenticated user.
type UserAuditLog struct {
	ID          string         `json:"id"`
	Action      string         `json:"action"`
	TargetType  string         `json:"target_type"`
	TargetID    *string        `json:"target_id,omitempty"`
	Description string         `json:"description"`
	DeviceID    *string        `json:"device_id,omitempty"`
	IPAddress   *string        `json:"ip_address,omitempty"`
	UserAgent   *string        `json:"user_agent,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

// ListMyAuditLogs returns paginated auth.* audit log entries for userID.
func (r *Repository) ListMyAuditLogs(ctx context.Context, userID string, limit, offset int) ([]UserAuditLog, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var total int64
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM audit_logs
		WHERE actor_id = $1::uuid AND action LIKE 'auth.%'
	`, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count user audit logs: %w", err)
	}
	rows, err := r.db.Query(ctx, `
		SELECT id::text, action, target_type, target_id, description,
		       device_id, ip_address::text, user_agent, created_at
		FROM audit_logs
		WHERE actor_id = $1::uuid AND action LIKE 'auth.%'
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list user audit logs: %w", err)
	}
	defer rows.Close()

	out := make([]UserAuditLog, 0)
	for rows.Next() {
		var l UserAuditLog
		if err := rows.Scan(
			&l.ID, &l.Action, &l.TargetType, &l.TargetID, &l.Description,
			&l.DeviceID, &l.IPAddress, &l.UserAgent, &l.CreatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan user audit log: %w", err)
		}
		out = append(out, l)
	}
	return out, total, rows.Err()
}

// IncrementTokenVersion atomically increments users.token_version and returns the new value.
func (r *Repository) IncrementTokenVersion(ctx context.Context, userID string) (int, error) {
	var newVersion int
	err := r.db.QueryRow(ctx, `
		UPDATE users
		SET token_version = token_version + 1,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid
		RETURNING token_version
	`, userID).Scan(&newVersion)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrUserNotFound
		}
		return 0, fmt.Errorf("increment token version: %w", err)
	}
	return newVersion, nil
}

// GetTokenVersion fetches the persisted users.token_version for read-through cache hydration on Redis miss.
func (r *Repository) GetTokenVersion(ctx context.Context, userID string) (int, error) {
	var version int
	err := r.db.QueryRow(ctx, `
		SELECT token_version
		FROM users
		WHERE id = $1::uuid
	`, userID).Scan(&version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrUserNotFound
		}
		return 0, fmt.Errorf("get token version: %w", err)
	}
	return version, nil
}

// UpsertUserPreferences partially updates a user's synced preferences and returns the persisted values.
// If setWorkspace is false, current_workspace is preserved unchanged.
func (r *Repository) UpsertUserPreferences(
	ctx context.Context,
	userID string,
	theme *string,
	setWorkspace bool,
	currentWorkspace *string,
) (*UserPreferences, error) {
	const q = `
		INSERT INTO user_preferences (user_id, theme, current_workspace)
		VALUES ($1, COALESCE($2, 'system'), CASE WHEN $3 THEN $4 ELSE NULL END)
		ON CONFLICT (user_id) DO UPDATE SET
			theme = COALESCE($2, user_preferences.theme),
			current_workspace = CASE WHEN $3 THEN $4 ELSE user_preferences.current_workspace END,
			updated_at = CURRENT_TIMESTAMP
		RETURNING theme, current_workspace, updated_at
	`
	var prefs UserPreferences
	if err := r.db.QueryRow(ctx, q, userID, theme, setWorkspace, currentWorkspace).Scan(
		&prefs.Theme, &prefs.CurrentWorkspace, &prefs.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("upsert user preferences: %w", err)
	}
	return &prefs, nil
}

// CreateRefreshToken inserts a hashed Cadence refresh token bound to deviceID for a new session family.
func (r *Repository) CreateRefreshToken(ctx context.Context, userID, deviceID, tokenHash string, userAgent, ipAddress *string, expiresAt time.Time) (*RefreshToken, error) {
	const q = `
		INSERT INTO refresh_tokens (user_id, device_id, token_hash, user_agent, ip_address, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, user_id, device_id, token_hash, family_id, user_agent, ip_address, is_revoked, expires_at, created_at, revoked_at
	`
	var rt RefreshToken
	if err := r.db.QueryRow(ctx, q, userID, deviceID, tokenHash, userAgent, ipAddress, expiresAt).Scan(
		&rt.ID, &rt.UserID, &rt.DeviceID, &rt.TokenHash, &rt.FamilyID, &rt.UserAgent, &rt.IPAddress, &rt.IsRevoked, &rt.ExpiresAt, &rt.CreatedAt, &rt.RevokedAt,
	); err != nil {
		return nil, fmt.Errorf("create refresh token: %w", err)
	}
	return &rt, nil
}

// RotateRefreshToken atomically exchanges oldTokenHash for newTokenHash inside a single transaction
// using SELECT ... FOR UPDATE. It strictly enforces that deviceID matches the issuing device.
// Reusing an already-revoked token or presenting a mismatched device ID commits revocation of the
// entire family before returning an error.
func (r *Repository) RotateRefreshToken(ctx context.Context, oldTokenHash, newTokenHash, deviceID string, newExpiresAt time.Time) (*User, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin rotate tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const selectQ = `
		SELECT rt.id, rt.user_id, rt.device_id, rt.family_id, rt.user_agent, rt.ip_address, rt.is_revoked, rt.expires_at,
		       u.email, u.name, u.token_version, u.created_at, u.updated_at
		FROM refresh_tokens rt
		JOIN users u ON u.id = rt.user_id
		WHERE rt.token_hash = $1
		FOR UPDATE OF rt
	`
	var (
		tokenID        string
		storedDeviceID string
		familyID       string
		userAgent      *string
		ipAddress      *string
		isRevoked      bool
		expiresAt      time.Time
		user           User
	)
	err = tx.QueryRow(ctx, selectQ, oldTokenHash).Scan(
		&tokenID, &user.ID, &storedDeviceID, &familyID, &userAgent, &ipAddress, &isRevoked, &expiresAt,
		&user.Email, &user.Name, &user.TokenVersion, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRefreshTokenNotFound
		}
		return nil, fmt.Errorf("lock refresh token: %w", err)
	}

	if isRevoked {
		if err := revokeFamilyTx(ctx, tx, familyID); err != nil {
			return nil, err
		}
		return nil, ErrRefreshTokenReused
	}

	if storedDeviceID == "" || deviceID == "" || subtle.ConstantTimeCompare([]byte(storedDeviceID), []byte(deviceID)) != 1 {
		if err := revokeFamilyTx(ctx, tx, familyID); err != nil {
			return nil, err
		}
		return nil, ErrRefreshTokenDeviceMismatch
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
		INSERT INTO refresh_tokens (user_id, device_id, token_hash, family_id, user_agent, ip_address, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	if _, err := tx.Exec(ctx, insertQ, user.ID, storedDeviceID, newTokenHash, familyID, userAgent, ipAddress, newExpiresAt); err != nil {
		return nil, fmt.Errorf("insert rotated refresh token: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit rotate tx: %w", err)
	}
	return &user, nil
}

func revokeFamilyTx(ctx context.Context, tx pgx.Tx, familyID string) error {
	const revokeFamilyQ = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE family_id = $1 AND is_revoked = FALSE
	`
	if _, err := tx.Exec(ctx, revokeFamilyQ, familyID); err != nil {
		return fmt.Errorf("revoke refresh token family: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit family revocation: %w", err)
	}
	return nil
}

// RevokeRefreshTokenByHash revokes the entire refresh token family matching tokenHash (used on logout)
// and returns (userID, familyID, deviceID) so callers can revoke and disconnect only that device.
func (r *Repository) RevokeRefreshTokenByHash(ctx context.Context, tokenHash string) (userID, familyID string, err error) {
	userID, familyID, _, err = r.RevokeRefreshTokenByHashWithDevice(ctx, tokenHash)
	return userID, familyID, err
}

// RevokeRefreshTokenByHashWithDevice revokes the refresh token family matching tokenHash
// and returns (userID, familyID, deviceID).
func (r *Repository) RevokeRefreshTokenByHashWithDevice(ctx context.Context, tokenHash string) (userID, familyID, deviceID string, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", "", "", fmt.Errorf("begin revoke refresh token family tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	err = tx.QueryRow(ctx, `
		SELECT user_id::text, family_id::text, device_id
		FROM refresh_tokens
		WHERE token_hash = $1
		LIMIT 1
	`, tokenHash).Scan(&userID, &familyID, &deviceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", "", nil
		}
		return "", "", "", fmt.Errorf("lookup refresh token by hash: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE user_id = $1::uuid AND family_id = $2::uuid AND is_revoked = FALSE
	`, userID, familyID); err != nil {
		return "", "", "", fmt.Errorf("revoke refresh token family: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", "", fmt.Errorf("commit revoke refresh token family tx: %w", err)
	}
	return userID, familyID, deviceID, nil
}

// LookupRefreshTokenFamily returns the family_id of the active refresh token matching tokenHash and deviceID.
func (r *Repository) LookupRefreshTokenFamily(ctx context.Context, tokenHash, deviceID string) (string, error) {
	var familyID string
	err := r.db.QueryRow(ctx, `
		SELECT family_id::text
		FROM refresh_tokens
		WHERE token_hash = $1
		  AND device_id = $2
		  AND is_revoked = FALSE
		  AND expires_at > CURRENT_TIMESTAMP
		LIMIT 1
	`, tokenHash, deviceID).Scan(&familyID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrRefreshTokenNotFound
		}
		return "", fmt.Errorf("lookup refresh token family: %w", err)
	}
	return familyID, nil
}

// ListActiveSessions returns all currently active sessions (refresh token families) for a user.
func (r *Repository) ListActiveSessions(ctx context.Context, userID, currentDeviceID string) ([]Session, error) {
	const q = `
		SELECT family_id, device_id, user_agent, ip_address, created_at, expires_at
		FROM refresh_tokens
		WHERE user_id = $1
		  AND is_revoked = FALSE
		  AND expires_at > CURRENT_TIMESTAMP
		ORDER BY created_at DESC
	`
	rows, err := r.db.Query(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list active sessions: %w", err)
	}
	defer rows.Close()

	sessions := make([]Session, 0)
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.DeviceID, &s.UserAgent, &s.IPAddress, &s.CreatedAt, &s.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan active session: %w", err)
		}
		s.IsCurrent = currentDeviceID != "" && subtle.ConstantTimeCompare([]byte(s.DeviceID), []byte(currentDeviceID)) == 1
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active sessions: %w", err)
	}
	return sessions, nil
}

// RevokeSessionByFamily revokes an active session owned by userID and returns the revoked device ID.
// Returns ErrSessionNotFound if no active session with that familyID belongs to userID.
func (r *Repository) RevokeSessionByFamily(ctx context.Context, userID, familyID string) (string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE user_id = $1
		  AND family_id = $2
		  AND is_revoked = FALSE
		  AND expires_at > CURRENT_TIMESTAMP
		RETURNING device_id
	`
	var deviceID string
	err = tx.QueryRow(ctx, q, userID, familyID).Scan(&deviceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrSessionNotFound
		}
		return "", fmt.Errorf("revoke session by family: %w", err)
	}
	if r.auditor != nil {
		if ev, evErr := pkgAudit.NewEvent(
			pkgAudit.ActionAuthSessionRevoked,
			pkgAudit.TargetSession,
			familyID,
			"Revoked user session",
			pkgAudit.SessionRevokedMetadata{SessionID: familyID},
		); evErr == nil {
			if userID != "" {
				ev.Actor.ID = &userID
			}
			if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
				return "", fmt.Errorf("record session revoke audit: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit revoke session tx: %w", err)
	}
	return deviceID, nil
}

// RevokeOtherSessionsByFamily revokes every active session for userID except keepFamilyID.
func (r *Repository) RevokeOtherSessionsByFamily(ctx context.Context, userID, keepFamilyID string) (int64, error) {
	devs, err := r.RevokeOtherSessionsByFamilyReturningDevices(ctx, userID, keepFamilyID)
	if err != nil {
		return 0, err
	}
	return int64(len(devs)), nil
}

// RevokeOtherSessionsByFamilyReturningDevices revokes every active session for userID except keepFamilyID
// and returns the device IDs that were revoked so callers can invalidate them per-device.
func (r *Repository) RevokeOtherSessionsByFamilyReturningDevices(ctx context.Context, userID, keepFamilyID string) ([]string, error) {
	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE user_id = $1
		  AND family_id <> $2::uuid
		  AND is_revoked = FALSE
		  AND expires_at > CURRENT_TIMESTAMP
		RETURNING device_id
	`
	rows, err := r.db.Query(ctx, q, userID, keepFamilyID)
	if err != nil {
		return nil, fmt.Errorf("revoke other sessions by family: %w", err)
	}
	defer rows.Close()
	devs := make([]string, 0)
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, fmt.Errorf("scan revoked device id: %w", err)
		}
		devs = append(devs, d)
	}
	return devs, rows.Err()
}

// RevokeOtherSessions revokes every active session for userID except the one bound to keepDeviceID.
func (r *Repository) RevokeOtherSessions(ctx context.Context, userID, keepDeviceID string) (int64, error) {
	devs, err := r.RevokeOtherSessionsReturningDevices(ctx, userID, keepDeviceID)
	if err != nil {
		return 0, err
	}
	return int64(len(devs)), nil
}

// RevokeOtherSessionsReturningDevices revokes every active session for userID except keepDeviceID
// and returns the revoked device IDs.
func (r *Repository) RevokeOtherSessionsReturningDevices(ctx context.Context, userID, keepDeviceID string) ([]string, error) {
	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE user_id = $1
		  AND device_id <> $2
		  AND is_revoked = FALSE
		  AND expires_at > CURRENT_TIMESTAMP
		RETURNING device_id
	`
	rows, err := r.db.Query(ctx, q, userID, keepDeviceID)
	if err != nil {
		return nil, fmt.Errorf("revoke other sessions: %w", err)
	}
	defer rows.Close()
	devs := make([]string, 0)
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, fmt.Errorf("scan revoked device id: %w", err)
		}
		devs = append(devs, d)
	}
	return devs, rows.Err()
}

// RevokeAllSessions revokes every active session for userID.
func (r *Repository) RevokeAllSessions(ctx context.Context, userID string) (int64, error) {
	const q = `
		UPDATE refresh_tokens
		SET is_revoked = TRUE, revoked_at = CURRENT_TIMESTAMP
		WHERE user_id = $1
		  AND is_revoked = FALSE
		  AND expires_at > CURRENT_TIMESTAMP
	`
	tag, err := r.db.Exec(ctx, q, userID)
	if err != nil {
		return 0, fmt.Errorf("revoke all sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}
