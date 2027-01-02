package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	tokenVersionKeyPrefix  = "auth:tv:"
	revokedDeviceKeyPrefix = "auth:revoked_device:"
	defaultTokenVersionTTL = 5 * time.Minute
)

// TokenVersionStore caches each user's minimum accepted JWT token_version (for global revocation)
// and per-device revocation markers (for single-device logout/session revocation) in Redis.
// When a dbLookup is configured, Redis cache misses (redis.Nil) fall back to Postgres and
// re-hydrate Redis with a short TTL so global revocation survives Redis restarts (V2-HIGH-03).
type TokenVersionStore struct {
	redis    *redis.Client
	dbLookup func(ctx context.Context, userID string) (int, error)
	cacheTTL time.Duration
}

func NewTokenVersionStore(redisClient *redis.Client) *TokenVersionStore {
	if redisClient == nil {
		return nil
	}
	return &TokenVersionStore{
		redis:    redisClient,
		cacheTTL: defaultTokenVersionTTL,
	}
}

// WithDBLookup registers a Postgres read-through fallback invoked on redis.Nil cache misses.
func (s *TokenVersionStore) WithDBLookup(fn func(ctx context.Context, userID string) (int, error)) *TokenVersionStore {
	if s == nil {
		return nil
	}
	s.dbLookup = fn
	return s
}

// WithTTL overrides the cache TTL used when hydrating token_version in Redis.
func (s *TokenVersionStore) WithTTL(ttl time.Duration) *TokenVersionStore {
	if s == nil {
		return nil
	}
	if ttl > 0 {
		s.cacheTTL = ttl
	}
	return s
}

func tokenVersionKey(userID string) string {
	return tokenVersionKeyPrefix + userID
}

func revokedDeviceKey(userID, deviceID string) string {
	return revokedDeviceKeyPrefix + userID + ":" + deviceID
}

// Set persists the user's current global token_version in Redis.
func (s *TokenVersionStore) Set(ctx context.Context, userID string, version int) error {
	if s == nil || s.redis == nil || userID == "" {
		return nil
	}
	return s.redis.Set(ctx, tokenVersionKey(userID), strconv.Itoa(version), s.cacheTTL).Err()
}

// RevokeDevice marks a single user+device pair as revoked in Redis for ttl (typically JWTAccessExpiry).
func (s *TokenVersionStore) RevokeDevice(ctx context.Context, userID, deviceID string, ttl time.Duration) error {
	if s == nil || s.redis == nil || userID == "" || deviceID == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return s.redis.Set(ctx, revokedDeviceKey(userID, deviceID), "1", ttl).Err()
}

// ClearDeviceRevocation removes a per-device revocation marker when that device signs in again.
func (s *TokenVersionStore) ClearDeviceRevocation(ctx context.Context, userID, deviceID string) error {
	if s == nil || s.redis == nil || userID == "" || deviceID == "" {
		return nil
	}
	return s.redis.Del(ctx, revokedDeviceKey(userID, deviceID)).Err()
}

// Check verifies claimVersion against the user's global token_version (with Postgres fallback on redis.Nil).
// On Redis transport errors, it returns an error so callers fail closed with 503.
func (s *TokenVersionStore) Check(ctx context.Context, userID string, claimVersion int) (bool, error) {
	if s == nil || s.redis == nil {
		return claimVersion >= 1, nil
	}
	if claimVersion < 1 {
		return false, nil
	}
	raw, err := s.redis.Get(ctx, tokenVersionKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		if s.dbLookup == nil {
			return true, nil
		}
		dbVer, dbErr := s.dbLookup(ctx, userID)
		if dbErr != nil {
			if errors.Is(dbErr, ErrUserNotFound) {
				return false, nil
			}
			return false, fmt.Errorf("fallback lookup token version: %w", dbErr)
		}
		// Best-effort re-hydration of Redis cache.
		_ = s.redis.Set(ctx, tokenVersionKey(userID), strconv.Itoa(dbVer), s.cacheTTL).Err()
		return claimVersion >= dbVer, nil
	}
	if err != nil {
		return false, fmt.Errorf("check token version: %w", err)
	}
	current, convErr := strconv.Atoi(raw)
	if convErr != nil {
		return false, fmt.Errorf("parse token version: %w", convErr)
	}
	return claimVersion >= current, nil
}

// CheckToken verifies both global token_version and per-device revocation.
func (s *TokenVersionStore) CheckToken(ctx context.Context, userID, deviceID string, claimVersion int) (bool, error) {
	ok, err := s.Check(ctx, userID, claimVersion)
	if err != nil || !ok {
		return ok, err
	}
	if s == nil || s.redis == nil || userID == "" || deviceID == "" {
		return true, nil
	}
	exists, err := s.redis.Exists(ctx, revokedDeviceKey(userID, deviceID)).Result()
	if err != nil {
		return false, fmt.Errorf("check device revocation: %w", err)
	}
	return exists == 0, nil
}
