package auth

import "time"

// AuthURLResponse returns the Kael OIDC authorization URL for the client.
type AuthURLResponse struct {
	URL string `json:"url"`
}

// PreferencesResponse represents synced user preferences returned on /me and PATCH /preferences.
type PreferencesResponse struct {
	Theme            string  `json:"theme"`
	CurrentWorkspace *string `json:"current_workspace"`
}

// UpdatePreferencesRequest allows partial updates to synced user preferences.
// Omitting a field leaves it unchanged; setting current_workspace to "" clears it.
type UpdatePreferencesRequest struct {
	Theme            *string `json:"theme,omitempty"`
	CurrentWorkspace *string `json:"current_workspace,omitempty"`
}

// UserResponse represents the minimal public user profile with synced preferences.
type UserResponse struct {
	ID          string              `json:"id"`
	Email       string              `json:"email"`
	Name        string              `json:"name"`
	Preferences PreferencesResponse `json:"preferences"`
	CreatedAt   time.Time           `json:"created_at"`
}

// AuthResponse is returned on successful authentication (tokens are only set via HttpOnly cookies).
type AuthResponse struct {
	User    UserResponse `json:"user"`
	Message string       `json:"message"`
}

// SessionResponse represents an active user session (never exposes token hashes).
type SessionResponse struct {
	ID        string    `json:"id"`
	DeviceID  string    `json:"device_id"`
	UserAgent *string   `json:"user_agent,omitempty"`
	IPAddress *string   `json:"ip_address,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	IsCurrent bool      `json:"is_current"`
}

// SessionsResponse wraps the caller's active sessions list.
type SessionsResponse struct {
	Sessions []SessionResponse `json:"sessions"`
}

// RevokeSessionsResponse reports how many sessions were revoked.
type RevokeSessionsResponse struct {
	Revoked int64  `json:"revoked"`
	Message string `json:"message"`
}

// MessageResponse represents simple status responses.
type MessageResponse struct {
	Message string `json:"message"`
}
