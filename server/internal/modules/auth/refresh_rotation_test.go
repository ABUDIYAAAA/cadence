package auth

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"devclubxnst.com/cadence/pkg/utils"
)

func TestRotateRefreshToken_AtomicAndReuseDetection(t *testing.T) {
	repo, cleanup := openTestAuthRepo(t)
	defer cleanup()

	ctx := context.Background()
	userID := os.Getenv("TEST_AUTH_USER_ID")

	const deviceID = "device-rotate-1"
	rawInitial, err := utils.GenerateRandomToken(32)
	if err != nil {
		t.Fatalf("generate initial token: %v", err)
	}
	initialHash := utils.HashToken(rawInitial)
	if _, err := repo.CreateRefreshToken(ctx, userID, deviceID, initialHash, nil, nil, time.Now().Add(time.Hour)); err != nil {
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
			u, err := repo.RotateRefreshToken(ctx, initialHash, newHash, deviceID, time.Now().Add(time.Hour))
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
	if _, err := repo.RotateRefreshToken(ctx, newHashes[0], utils.HashToken(followUpRaw), deviceID, time.Now().Add(time.Hour)); !errors.Is(err, ErrRefreshTokenReused) {
		t.Fatalf("expected successor token to be revoked after family reuse, got %v", err)
	}
}

func TestRotateRefreshToken_DeviceMismatchRevokesFamily(t *testing.T) {
	repo, cleanup := openTestAuthRepo(t)
	defer cleanup()

	ctx := context.Background()
	userID := os.Getenv("TEST_AUTH_USER_ID")

	rawInitial, err := utils.GenerateRandomToken(32)
	if err != nil {
		t.Fatalf("generate initial token: %v", err)
	}
	initialHash := utils.HashToken(rawInitial)
	if _, err := repo.CreateRefreshToken(ctx, userID, "device-legit", initialHash, nil, nil, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create initial token: %v", err)
	}

	// Attacker presents the stolen refresh token with a different device ID.
	stolenNext, _ := utils.GenerateRandomToken(32)
	if _, err := repo.RotateRefreshToken(ctx, initialHash, utils.HashToken(stolenNext), "device-attacker", time.Now().Add(time.Hour)); !errors.Is(err, ErrRefreshTokenDeviceMismatch) {
		t.Fatalf("expected ErrRefreshTokenDeviceMismatch, got %v", err)
	}

	// Family revocation must have committed, so even the legitimate device's token is now rejected.
	legitNext, _ := utils.GenerateRandomToken(32)
	if _, err := repo.RotateRefreshToken(ctx, initialHash, utils.HashToken(legitNext), "device-legit", time.Now().Add(time.Hour)); !errors.Is(err, ErrRefreshTokenReused) {
		t.Fatalf("expected family to be revoked after device mismatch, got %v", err)
	}
}
