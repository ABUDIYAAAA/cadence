package auth

import "time"

const DefaultTheme = "system"

// UserPreferences holds cross-device synced UI/workspace preferences for a user.
type UserPreferences struct {
	Theme            string
	CurrentWorkspace *string
	UpdatedAt        time.Time
}

// User represents the minimal Kael-backed identity stored in the users table.
type User struct {
	ID           string
	Email        string
	Name         string
	TokenVersion int
	Preferences  UserPreferences
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// RefreshToken represents a Cadence-owned rotating refresh token session bound to a device ID.
type RefreshToken struct {
	ID        string
	UserID    string
	DeviceID  string
	TokenHash string
	FamilyID  string
	UserAgent *string
	IPAddress *string
	IsRevoked bool
	ExpiresAt time.Time
	CreatedAt time.Time
	RevokedAt *time.Time
}

// Session represents an active login session (one refresh token family) for a user.
type Session struct {
	ID        string
	DeviceID  string
	UserAgent *string
	IPAddress *string
	CreatedAt time.Time
	ExpiresAt time.Time
	IsCurrent bool
}

// TokenPair holds a newly issued Cadence access JWT and opaque refresh token.
type TokenPair struct {
	AccessToken  string
	RefreshToken string
}
