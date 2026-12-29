package auth

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

func openTestAuthRepo(t *testing.T) (*Repository, func()) {
	t.Helper()
	_ = godotenv.Load("../../../.env")
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; skipping refresh rotation integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := database.NewPool(ctx, dbURL)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}

	userID := uuid.NewString()
	email := "rotate-" + userID + "@example.com"
	repo := NewRepository(pool)
	if _, err := repo.UpsertUser(ctx, userID, email, "Rotate Test"); err != nil {
		pool.Close()
		t.Fatalf("seed user: %v", err)
	}

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
		pool.Close()
	}
	t.Setenv("TEST_AUTH_USER_ID", userID)
	return repo, cleanup
}

func TestRotateRefreshToken_AtomicAndReuseDetection(t *testing.T) {
	repo, cleanup := openTestAuthRepo(t)
	defer cleanup()

	ctx := context.Background()
	userID := os.Getenv("TEST_AUTH_USER_ID")

	rawInitial, err := utils.GenerateRandomToken(32)
	if err != nil {
		t.Fatalf("generate initial token: %v", err)
	}
	initialHash := utils.HashToken(rawInitial)
	if _, err := repo.CreateRefreshToken(ctx, userID, initialHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create initial token: %v", err)
	}

	// Concurrent rotation race: 8 goroutines present the exact same refresh token simultaneously.
	const workers = 8
	var (
		succeeded atomic.Int64
		reused    atomic.Int64
		wg        sync.WaitGroup
		mu        sync.Mutex
		newHashes []string
	)
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			newRaw, err := utils.GenerateRandomToken(32)
			if err != nil {
				t.Errorf("generate rotated token: %v", err)
				return
			}
			newHash := utils.HashToken(newRaw)
			<-start
			u, err := repo.RotateRefreshToken(ctx, initialHash, newHash, time.Now().Add(time.Hour))
			if err == nil && u != nil {
				succeeded.Add(1)
				mu.Lock()
				newHashes = append(newHashes, newHash)
				mu.Unlock()
				return
			}
			if errors.Is(err, ErrRefreshTokenReused) {
				reused.Add(1)
				return
			}
			t.Errorf("unexpected rotate error: %v", err)
		}()
	}

	close(start)
	wg.Wait()

	if got := succeeded.Load(); got != 1 {
		t.Fatalf("expected exactly 1 concurrent rotation to succeed, got %d", got)
	}
	if got := reused.Load(); got != workers-1 {
		t.Fatalf("expected %d ErrRefreshTokenReused results, got %d", workers-1, got)
	}

	// Because the losing concurrent callers reused the revoked token, the family revocation MUST have committed,
	// so even the winning successor token must now be rejected with ErrRefreshTokenReused.
	followUpRaw, _ := utils.GenerateRandomToken(32)
	if _, err := repo.RotateRefreshToken(ctx, newHashes[0], utils.HashToken(followUpRaw), time.Now().Add(time.Hour)); !errors.Is(err, ErrRefreshTokenReused) {
		t.Fatalf("expected successor token to be revoked after family reuse, got %v", err)
	}
}
