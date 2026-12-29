package auth

import "time"

// User represents the minimal Kael-backed identity stored in the users table.
type User struct {
	ID        string
	Email     string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// RefreshToken represents a Cadence-owned rotating refresh token session.
type RefreshToken struct {
	ID        string
	UserID    string
	TokenHash string
	FamilyID  string
	IsRevoked bool
	ExpiresAt time.Time
	CreatedAt time.Time
	RevokedAt *time.Time
}

// TokenPair holds a newly issued Cadence access JWT and opaque refresh token.
type TokenPair struct {
	AccessToken  string
	RefreshToken string
}
