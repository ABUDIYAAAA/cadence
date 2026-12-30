package database

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PoolOptions configures PostgreSQL connection pool sizing and startup behavior.
type PoolOptions struct {
	MaxConns        int32
	MinConns        int32
	SkipInitialPing bool
}

// NewPool initializes and returns a pgx connection pool with default sizing (25 max / 5 min).
func NewPool(ctx context.Context, connString string) (*pgxpool.Pool, error) {
	return NewPoolWithOptions(ctx, connString, PoolOptions{})
}

// NewPoolWithOptions initializes and returns a pgx connection pool with optional sizing overrides.
func NewPoolWithOptions(ctx context.Context, connString string, opts PoolOptions) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("failed to parse connection string: %w", err)
	}

	if opts.MaxConns > 0 {
		config.MaxConns = opts.MaxConns
	} else {
		config.MaxConns = 25
	}
	if opts.MinConns >= 0 && opts.MinConns <= config.MaxConns && opts.MinConns > 0 {
		config.MinConns = opts.MinConns
	} else {
		config.MinConns = min(5, config.MaxConns)
	}
	config.MaxConnLifetime = 1 * time.Hour
	config.MaxConnIdleTime = 30 * time.Minute
	config.HealthCheckPeriod = 1 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create pool: %w", err)
	}

	if !opts.SkipInitialPing {
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		if err := pool.Ping(pingCtx); err != nil {
			pool.Close()
			return nil, fmt.Errorf("failed to ping postgres: %w", err)
		}
	}

	return pool, nil
}
