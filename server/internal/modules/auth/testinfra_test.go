package auth

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/testinfra"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	sharedPGOnce    sync.Once
	sharedPGPool    *pgxpool.Pool
	sharedPGCleanup func()
	sharedPGErr     error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedPGCleanup != nil {
		sharedPGCleanup()
	}
	os.Exit(code)
}

func startSharedPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	sharedPGOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		sharedPGPool, _, sharedPGCleanup, sharedPGErr = testinfra.StartPostgresDetached(ctx)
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
