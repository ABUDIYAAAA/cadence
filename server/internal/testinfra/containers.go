package testinfra

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/storage"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcrabbit "github.com/testcontainers/testcontainers-go/modules/rabbitmq"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	PostgresImage = "postgres:16"
	RedisImage    = "redis:7-alpine"
	RabbitMQImage = "rabbitmq:4.3.6-management"
	MinIOImage    = "cgr.dev/chainguard/minio:latest"
)

// StackOptions selects which real containers to boot in parallel for an integration test.
type StackOptions struct {
	Postgres      bool
	Redis         bool
	RabbitMQ      bool
	MinIO         bool
	MinIOBucket   string
	MinIOPublic   string
}

// Stack holds connected clients for all requested testcontainers.
type Stack struct {
	PGPool    *pgxpool.Pool
	PGURL     string
	Redis     *redis.Client
	RedisURL  string
	RabbitURL string
	Store     *storage.R2Store
}

// StartStack boots all selected containers in parallel, runs Postgres migrations if Postgres
// is enabled, creates the MinIO bucket if MinIO is enabled, and registers t.Cleanup automatically.
func StartStack(t testing.TB, opts StackOptions) *Stack {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		conts    []testcontainers.Container
		errs     []error
		stack    = &Stack{}
		minioEP  string
	)
	addCont := func(c testcontainers.Container) {
		if c == nil {
			return
		}
		mu.Lock()
		conts = append(conts, c)
		mu.Unlock()
	}
	addErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	}

	if opts.Postgres {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := tcpostgres.Run(ctx,
				PostgresImage,
				tcpostgres.WithDatabase("cadence_test"),
				tcpostgres.WithUsername("testuser"),
				tcpostgres.WithPassword("testpass"),
				testcontainers.WithWaitStrategy(
					wait.ForLog("database system is ready to accept connections").
						WithOccurrence(2).
						WithStartupTimeout(60*time.Second),
				),
			)
			if err != nil {
				addErr(fmt.Errorf("start postgres: %w", err))
				return
			}
			addCont(c)
			dsn, err := c.ConnectionString(ctx, "sslmode=disable")
			if err != nil {
				addErr(fmt.Errorf("postgres dsn: %w", err))
				return
			}
			mu.Lock()
			stack.PGURL = dsn
			mu.Unlock()
		}()
	}

	if opts.Redis {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := tcredis.Run(ctx, RedisImage)
			if err != nil {
				addErr(fmt.Errorf("start redis: %w", err))
				return
			}
			addCont(c)
			u, err := c.ConnectionString(ctx)
			if err != nil {
				addErr(fmt.Errorf("redis url: %w", err))
				return
			}
			mu.Lock()
			stack.RedisURL = u
			mu.Unlock()
		}()
	}

	if opts.RabbitMQ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := tcrabbit.Run(ctx, RabbitMQImage)
			if err != nil {
				addErr(fmt.Errorf("start rabbitmq: %w", err))
				return
			}
			addCont(c)
			u, err := c.AmqpURL(ctx)
			if err != nil {
				addErr(fmt.Errorf("rabbitmq url: %w", err))
				return
			}
			mu.Lock()
			stack.RabbitURL = u
			mu.Unlock()
		}()
	}

	if opts.MinIO {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := tcminio.Run(ctx,
				MinIOImage,
				tcminio.WithUsername("minioadmin"),
				tcminio.WithPassword("minioadmin"),
			)
			if err != nil {
				addErr(fmt.Errorf("start minio: %w", err))
				return
			}
			addCont(c)
			ep, err := c.ConnectionString(ctx)
			if err != nil {
				addErr(fmt.Errorf("minio endpoint: %w", err))
				return
			}
			mu.Lock()
			minioEP = ep
			mu.Unlock()
		}()
	}

	wg.Wait()

	t.Cleanup(func() {
		if stack.PGPool != nil {
			stack.PGPool.Close()
		}
		if stack.Redis != nil {
			_ = stack.Redis.Close()
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		for _, c := range conts {
			_ = c.Terminate(cctx)
		}
	})

	if len(errs) > 0 {
		t.Fatalf("testinfra start failed: %v", errors.Join(errs...))
	}

	if opts.Postgres {
		if err := RunMigrations(stack.PGURL); err != nil {
			t.Fatalf("testinfra migrate: %v", err)
		}
		pool, err := database.NewPool(ctx, stack.PGURL)
		if err != nil {
			t.Fatalf("testinfra connect postgres: %v", err)
		}
		stack.PGPool = pool
	}

	if opts.Redis {
		ropts, err := redis.ParseURL(stack.RedisURL)
		if err != nil {
			t.Fatalf("testinfra parse redis url: %v", err)
		}
		stack.Redis = redis.NewClient(ropts)
	}

	if opts.MinIO {
		bucket := opts.MinIOBucket
		if bucket == "" {
			bucket = "cadence-media-test"
		}
		pub := opts.MinIOPublic
		if pub == "" {
			pub = "/api/v3/media"
		}
		store, err := storage.NewR2Store(storage.R2Config{
			Endpoint:        minioEP,
			AccessKeyID:     "minioadmin",
			SecretAccessKey: "minioadmin",
			Bucket:          bucket,
			PublicBaseURL:   pub,
			UseSSL:          false,
			Region:          "us-east-1",
		})
		if err != nil {
			t.Fatalf("testinfra init minio store: %v", err)
		}
		if err := store.EnsureBucket(ctx); err != nil {
			t.Fatalf("testinfra ensure minio bucket: %v", err)
		}
		stack.Store = store
	}

	return stack
}

// StartPostgres starts a migrated PostgreSQL 16 testcontainer with automatic t.Cleanup.
func StartPostgres(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	s := StartStack(t, StackOptions{Postgres: true})
	return s.PGPool, s.PGURL
}

// StartRedis starts a Redis 7 testcontainer with automatic t.Cleanup.
func StartRedis(t testing.TB) (*redis.Client, string) {
	t.Helper()
	s := StartStack(t, StackOptions{Redis: true})
	return s.Redis, s.RedisURL
}

// StartPostgresDetached starts a migrated PostgreSQL 16 testcontainer for package-level TestMain sharing.
func StartPostgresDetached(ctx context.Context) (*pgxpool.Pool, string, func(), error) {
	c, err := tcpostgres.Run(ctx,
		PostgresImage,
		tcpostgres.WithDatabase("cadence_test"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpass"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		return nil, "", nil, fmt.Errorf("start postgres: %w", err)
	}
	terminate := func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = c.Terminate(cctx)
	}
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		terminate()
		return nil, "", nil, fmt.Errorf("postgres dsn: %w", err)
	}
	if err := RunMigrations(dsn); err != nil {
		terminate()
		return nil, "", nil, err
	}
	pool, err := database.NewPool(ctx, dsn)
	if err != nil {
		terminate()
		return nil, "", nil, fmt.Errorf("connect postgres: %w", err)
	}
	cleanup := func() {
		pool.Close()
		terminate()
	}
	return pool, dsn, cleanup, nil
}

// StartRedisDetached starts a Redis 7 testcontainer for package-level TestMain sharing.
func StartRedisDetached(ctx context.Context) (string, func(), error) {
	c, err := tcredis.Run(ctx, RedisImage)
	if err != nil {
		return "", nil, fmt.Errorf("start redis: %w", err)
	}
	terminate := func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = c.Terminate(cctx)
	}
	u, err := c.ConnectionString(ctx)
	if err != nil {
		terminate()
		return "", nil, fmt.Errorf("redis url: %w", err)
	}
	return u, terminate, nil
}

// RunMigrations applies all SQL migrations in server/migrations against dsn.
func RunMigrations(dsn string) error {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		return errors.New("resolve testinfra file path")
	}
	migrationsDir := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", "..", "migrations"))
	mig, err := migrate.New("file://"+migrationsDir, dsn)
	if err != nil {
		return fmt.Errorf("init migrate: %w", err)
	}
	defer func() { _, _ = mig.Close() }()
	if err := mig.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("run migrations up: %w", err)
	}
	return nil
}
