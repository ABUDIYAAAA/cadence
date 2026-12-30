package auth

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
)

func TestUserPreferences_PersistenceAndValidation(t *testing.T) {
	repo, cleanup := openTestAuthRepo(t)
	defer cleanup()

	ctx := context.Background()
	userID := os.Getenv("TEST_AUTH_USER_ID")
	svc := NewService(repo, nil, nil)

	// Default preferences on /me when no row exists yet.
	u, err := svc.GetUser(ctx, userID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if u.Preferences.Theme != DefaultTheme || u.Preferences.CurrentWorkspace != nil {
		t.Fatalf("unexpected default prefs: %+v", u.Preferences)
	}

	// Reject invalid theme.
	badTheme := "neon"
	if _, err := svc.UpdatePreferences(ctx, userID, UpdatePreferencesRequest{Theme: &badTheme}); !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("expected ErrInvalidTheme, got %v", err)
	}

	// Set theme only.
	dark := "dark"
	prefs, err := svc.UpdatePreferences(ctx, userID, UpdatePreferencesRequest{Theme: &dark})
	if err != nil || prefs.Theme != "dark" || prefs.CurrentWorkspace != nil {
		t.Fatalf("set theme failed: %+v, err=%v", prefs, err)
	}

	// Set workspace only; theme must remain "dark".
	ws := "ws-" + uuid.NewString()[:8]
	prefs, err = svc.UpdatePreferences(ctx, userID, UpdatePreferencesRequest{CurrentWorkspace: &ws})
	if err != nil || prefs.Theme != "dark" || prefs.CurrentWorkspace == nil || *prefs.CurrentWorkspace != ws {
		t.Fatalf("set workspace failed: %+v, err=%v", prefs, err)
	}

	// /me returns both updated preferences.
	u, err = svc.GetUser(ctx, userID)
	if err != nil || u.Preferences.Theme != "dark" || u.Preferences.CurrentWorkspace == nil || *u.Preferences.CurrentWorkspace != ws {
		t.Fatalf("GetUser after update failed: %+v, err=%v", u.Preferences, err)
	}

	// Clear workspace with empty string; theme still preserved.
	empty := ""
	prefs, err = svc.UpdatePreferences(ctx, userID, UpdatePreferencesRequest{CurrentWorkspace: &empty})
	if err != nil || prefs.Theme != "dark" || prefs.CurrentWorkspace != nil {
		t.Fatalf("clear workspace failed: %+v, err=%v", prefs, err)
	}
}
