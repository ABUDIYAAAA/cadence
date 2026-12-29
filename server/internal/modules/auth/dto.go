package auth

import "time"

// AuthURLResponse returns the Kael OIDC authorization URL for the client.
type AuthURLResponse struct {
	URL string `json:"url"`
}

// UserResponse represents the minimal public user profile.
type UserResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// AuthResponse is returned on successful authentication.
type AuthResponse struct {
	User    UserResponse `json:"user"`
	Message string       `json:"message"`
}

// MessageResponse represents simple status responses.
type MessageResponse struct {
	Message string `json:"message"`
}
