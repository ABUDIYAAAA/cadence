package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/redis/go-redis/v9"
)

const tokenVersionKeyPrefix = "auth:tv:"

// TokenVersionStore caches each user's minimum accepted JWT token_version in Redis
// so logout and session revocation immediately invalidate stateless access tokens
// across both HTTP endpoints and WebSocket upgrades (SYS-HIGH-18).
type TokenVersionStore struct {
	redis *redis.Client
}

func NewTokenVersionStore(redisClient *redis.Client) *TokenVersionStore {
	if redisClient == nil {
		return nil
	}
	return &TokenVersionStore{redis: redisClient}
}

func tokenVersionKey(userID string) string {
	return tokenVersionKeyPrefix + userID
}

// Set persists the user's current token_version in Redis.
func (s *TokenVersionStore) Set(ctx context.Context, userID string, version int) error {
	if s == nil || s.redis == nil || userID == "" {
		return nil
	}
	return s.redis.Set(ctx, tokenVersionKey(userID), strconv.Itoa(version), 0).Err()
}

// Check verifies claimVersion against Redis.
// On Redis errors, it returns an error so callers fail closed with 503 (no DB fallback).
func (s *TokenVersionStore) Check(ctx context.Context, userID string, claimVersion int) (bool, error) {
	if s == nil || s.redis == nil {
		return claimVersion >= 1, nil
	}
	if claimVersion < 1 {
		return false, nil
	}
	raw, err := s.redis.Get(ctx, tokenVersionKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return true, nil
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
