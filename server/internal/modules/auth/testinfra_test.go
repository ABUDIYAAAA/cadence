package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

var (
	sharedPGOnce sync.Once
	sharedPGURL  string
	sharedPGPool *pgxpool.Pool
	sharedPGCont testcontainers.Container
	sharedPGErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedPGPool != nil {
		sharedPGPool.Close()
	}
	if sharedPGCont != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = sharedPGCont.Terminate(ctx)
		cancel()
	}
	os.Exit(code)
}

func startSharedPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	sharedPGOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		cont, err := tcpostgres.Run(ctx,
			"postgres:16",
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
			sharedPGErr = fmt.Errorf("start postgres testcontainer: %w", err)
			return
		}
		sharedPGCont = cont

		dsn, err := cont.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			sharedPGErr = fmt.Errorf("postgres connection string: %w", err)
			return
		}
		sharedPGURL = dsn

		_, currentFile, _, ok := runtime.Caller(0)
		if !ok {
			sharedPGErr = errors.New("resolve test file path")
			return
		}
		migrationsDir := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", "..", "..", "migrations"))

		mig, err := migrate.New("file://"+migrationsDir, sharedPGURL)
		if err != nil {
			sharedPGErr = fmt.Errorf("init migrate: %w", err)
			return
		}
		if err := mig.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			sharedPGErr = fmt.Errorf("run migrations up: %w", err)
			return
		}
		_, _ = mig.Close()

		pool, err := database.NewPool(ctx, sharedPGURL)
		if err != nil {
			sharedPGErr = fmt.Errorf("connect test postgres pool: %w", err)
			return
		}
		sharedPGPool = pool
	})

	if sharedPGErr != nil {
		t.Fatalf("postgres testcontainer setup failed: %v", sharedPGErr)
	}
	return sharedPGPool
}

func openTestAuthRepo(t *testing.T) (*Repository, func()) {
	t.Helper()
	pool := startSharedPostgres(t)
	ctx := context.Background()

	userID := uuid.NewString()
	email := "test-" + userID + "@example.com"
	repo := NewRepository(pool)
	if _, err := repo.UpsertUser(ctx, userID, email, "Test User"); err != nil {
		t.Fatalf("seed test user: %v", err)
	}

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	}
	t.Setenv("TEST_AUTH_USER_ID", userID)
	return repo, cleanup
}
