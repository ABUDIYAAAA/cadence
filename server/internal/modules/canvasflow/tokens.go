package canvasflow

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	tokenRefreshSkew   = 5 * time.Minute
	refreshHTTPTimeout = 8 * time.Second
)

// TokenManager provides multi-replica safe access-token retrieval and rotation.
// It coalesces concurrent refreshes per connection in-process and uses a bounded
// PostgreSQL row lock (SELECT ... FOR UPDATE with lock_timeout) so two concurrent
// callers across API or worker replicas never spend the same rotating refresh token twice.
type TokenManager struct {
	db     *pgxpool.Pool
	client *Client
	cipher *TokenCipher

	onNeedsReconnect func(ctx context.Context, connectionID string)

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (tm *TokenManager) WithOnNeedsReconnect(fn func(ctx context.Context, connectionID string)) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.onNeedsReconnect = fn
}

func NewTokenManager(db *pgxpool.Pool, client *Client, cipher *TokenCipher) *TokenManager {
	return &TokenManager{db: db, client: client, cipher: cipher, locks: make(map[string]*sync.Mutex)}
}

func (tm *TokenManager) lockFor(connectionID string) *sync.Mutex {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	m, ok := tm.locks[connectionID]
	if !ok {
		m = &sync.Mutex{}
		tm.locks[connectionID] = m
	}
	return m
}

// AccessToken returns a valid plaintext access token for connectionID, refreshing if it expires
// within 5 minutes (or if forceRefresh is true).
func (tm *TokenManager) AccessToken(ctx context.Context, connectionID string, forceRefresh bool) (string, error) {
	if !forceRefresh {
		var (
			status    string
			accessEnc []byte
			expiresAt time.Time
		)
		err := tm.db.QueryRow(ctx, `
			SELECT status, access_token_enc, expires_at
			FROM canvasflow_connections
			WHERE id = $1::uuid
		`, connectionID).Scan(&status, &accessEnc, &expiresAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return "", ErrConnectionNotFound
			}
			return "", fmt.Errorf("load canvasflow token: %w", err)
		}
		if status != ConnectionStatusActive {
			return "", ErrNeedsReconnect
		}
		if expiresAt.After(time.Now().UTC().Add(tokenRefreshSkew)) {
			return tm.cipher.Decrypt(accessEnc)
		}
	}

	return tm.refreshWithLock(ctx, connectionID, forceRefresh)
}

func (tm *TokenManager) refreshWithLock(ctx context.Context, connectionID string, forceRefresh bool) (string, error) {
	// Coalesce concurrent refreshes on this replica before acquiring a DB pool connection.
	connMu := tm.lockFor(connectionID)
	connMu.Lock()
	defer connMu.Unlock()

	tx, err := tm.db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin canvasflow refresh tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Fail fast instead of queueing indefinitely on a contended row lock.
	_, _ = tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`)

	var (
		status     string
		accessEnc  []byte
		refreshEnc []byte
		expiresAt  time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT status, access_token_enc, refresh_token_enc, expires_at
		FROM canvasflow_connections
		WHERE id = $1::uuid
		FOR UPDATE
	`, connectionID).Scan(&status, &accessEnc, &refreshEnc, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrConnectionNotFound
		}
		return "", fmt.Errorf("lock canvasflow connection: %w", err)
	}
	if status != ConnectionStatusActive {
		return "", ErrNeedsReconnect
	}

	// Double-check after acquiring lock: another replica may have already rotated the pair.
	if !forceRefresh && expiresAt.After(time.Now().UTC().Add(tokenRefreshSkew)) {
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		return tm.cipher.Decrypt(accessEnc)
	}

	refreshToken, err := tm.cipher.Decrypt(refreshEnc)
	if err != nil {
		return "", fmt.Errorf("decrypt refresh token: %w", err)
	}

	refreshCtx, cancel := context.WithTimeout(ctx, refreshHTTPTimeout)
	pair, refreshErr := tm.client.RefreshToken(refreshCtx, refreshToken)
	cancel()
	if refreshErr != nil {
		var apiErr *APIError
		if errors.As(refreshErr, &apiErr) && !apiErr.Reconnect {
			// 429 or 5xx: refresh was not processed; keep existing tokens intact.
			return "", refreshErr
		}
		// Lost response or invalid_grant: mark connection as needs_reconnect so caller prompts user.
		_, _ = tx.Exec(ctx, `
			UPDATE canvasflow_connections
			SET status = 'needs_reconnect', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1::uuid
		`, connectionID)
		_ = tx.Commit(ctx)
		tm.mu.Lock()
		cb := tm.onNeedsReconnect
		tm.mu.Unlock()
		if cb != nil {
			cb(ctx, connectionID)
		}
		return "", ErrNeedsReconnect
	}

	newAccessEnc, err := tm.cipher.Encrypt(pair.AccessToken)
	if err != nil {
		return "", err
	}
	newRefreshEnc, err := tm.cipher.Encrypt(pair.RefreshToken)
	if err != nil {
		return "", err
	}
	newExpiresAt := time.Now().UTC().Add(time.Duration(pair.ExpiresIn) * time.Second)

	if _, err := tx.Exec(ctx, `
		UPDATE canvasflow_connections
		SET access_token_enc = $2,
		    refresh_token_enc = $3,
		    expires_at = $4,
		    last_refreshed_at = CURRENT_TIMESTAMP,
		    status = 'active',
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid
	`, connectionID, newAccessEnc, newRefreshEnc, newExpiresAt); err != nil {
		return "", fmt.Errorf("save rotated canvasflow tokens: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit rotated canvasflow tokens: %w", err)
	}
	return pair.AccessToken, nil
}
