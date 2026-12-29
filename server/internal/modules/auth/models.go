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
