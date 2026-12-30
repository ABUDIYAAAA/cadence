package database

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisPoolOptions configures Redis connection pool sizing and startup behavior.
type RedisPoolOptions struct {
	PoolSize        int
	MinIdleConns    int
	SkipInitialPing bool
}

// NewRedisClient initializes and returns a Redis client with default sizing (25 pool / 5 min idle).
func NewRedisClient(ctx context.Context, connString string) (*redis.Client, error) {
	return NewRedisClientWithOptions(ctx, connString, RedisPoolOptions{})
}

// NewRedisClientWithOptions initializes and returns a Redis client with optional sizing overrides.
func NewRedisClientWithOptions(ctx context.Context, connString string, poolOpts RedisPoolOptions) (*redis.Client, error) {
	opts, err := redis.ParseURL(connString)
	if err != nil {
		return nil, fmt.Errorf("failed to parse redis connection string: %w", err)
	}

	if poolOpts.PoolSize > 0 {
		opts.PoolSize = poolOpts.PoolSize
	} else {
		opts.PoolSize = 25
	}
	if poolOpts.MinIdleConns > 0 && poolOpts.MinIdleConns <= opts.PoolSize {
		opts.MinIdleConns = poolOpts.MinIdleConns
	} else {
		opts.MinIdleConns = min(5, opts.PoolSize)
	}
	opts.ConnMaxLifetime = 1 * time.Hour
	opts.ConnMaxIdleTime = 30 * time.Minute

	client := redis.NewClient(opts)

	if !poolOpts.SkipInitialPing {
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		if err := client.Ping(pingCtx).Err(); err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("failed to ping redis: %w", err)
		}
	}

	return client, nil
}
