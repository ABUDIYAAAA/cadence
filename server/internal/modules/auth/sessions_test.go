package auth

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"devclubxnst.com/cadence/pkg/utils"
	"github.com/google/uuid"
)

func TestSessionManagement(t *testing.T) {
	repo, cleanup := openTestAuthRepo(t)
	defer cleanup()

	ctx := context.Background()
	userID := os.Getenv("TEST_AUTH_USER_ID")
	otherUserID := uuid.NewString()
	if _, err := repo.UpsertUser(ctx, otherUserID, "other-"+otherUserID+"@example.com", "Other User"); err != nil {
		t.Fatalf("seed other user: %v", err)
	}
	defer func() {
		_, _ = repo.db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, otherUserID)
	}()

	ua1, ip1 := "Chrome/131", "127.0.0.1"
	ua2, ip2 := "Safari/18", "10.0.0.2"
	h1, _ := utils.GenerateRandomToken(32)
	h2, _ := utils.GenerateRandomToken(32)
	h3, _ := utils.GenerateRandomToken(32)
	hOther, _ := utils.GenerateRandomToken(32)

	s1, err := repo.CreateRefreshToken(ctx, userID, "dev-1", utils.HashToken(h1), &ua1, &ip1, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("create session 1: %v", err)
	}
	s2, err := repo.CreateRefreshToken(ctx, userID, "dev-2", utils.HashToken(h2), &ua2, &ip2, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("create session 2: %v", err)
	}
	if _, err := repo.CreateRefreshToken(ctx, userID, "dev-3", utils.HashToken(h3), nil, nil, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session 3: %v", err)
	}
	sOther, err := repo.CreateRefreshToken(ctx, otherUserID, "dev-other", utils.HashToken(hOther), nil, nil, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("create other user session: %v", err)
	}

	// List active sessions marks only dev-1 as current and excludes other user's session.
	sessions, err := repo.ListActiveSessions(ctx, userID, "dev-1")
	if err != nil {
		t.Fatalf("ListActiveSessions: %v", err)
	}
	if len(sessions) != 3 {
		t.Fatalf("expected 3 active sessions, got %d", len(sessions))
	}
	currentCount := 0
	for _, s := range sessions {
		if s.IsCurrent {
			currentCount++
			if s.DeviceID != "dev-1" {
				t.Fatalf("unexpected current device: %q", s.DeviceID)
			}
		}
	}
	if currentCount != 1 {
		t.Fatalf("expected 1 current session, got %d", currentCount)
	}

	// Cannot revoke another user's session.
	if _, err := repo.RevokeSessionByFamily(ctx, userID, sOther.FamilyID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound when revoking other user session, got %v", err)
	}

	// Revoke session 2 specifically.
	revokedDev, err := repo.RevokeSessionByFamily(ctx, userID, s2.FamilyID)
	if err != nil || revokedDev != "dev-2" {
		t.Fatalf("RevokeSessionByFamily: dev=%q err=%v", revokedDev, err)
	}

	// Revoke all other sessions keeps only dev-1 (revokes dev-3).
	count, err := repo.RevokeOtherSessions(ctx, userID, "dev-1")
	if err != nil || count != 1 {
		t.Fatalf("RevokeOtherSessions: count=%d err=%v, want 1", count, err)
	}

	sessions, err = repo.ListActiveSessions(ctx, userID, "dev-1")
	if err != nil || len(sessions) != 1 || sessions[0].ID != s1.FamilyID {
		t.Fatalf("expected only session 1 remaining, got %+v err=%v", sessions, err)
	}

	// Revoke all clears the last session.
	count, err = repo.RevokeAllSessions(ctx, userID)
	if err != nil || count != 1 {
		t.Fatalf("RevokeAllSessions: count=%d err=%v, want 1", count, err)
	}
}
