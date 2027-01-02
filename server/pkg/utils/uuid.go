package utils

import (
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// ParseUUIDParam reads a Chi path parameter and verifies it is a valid UUID.
func ParseUUIDParam(r *http.Request, name string) (string, bool) {
	raw := chi.URLParam(r, name)
	if raw == "" {
		return "", false
	}
	if _, err := uuid.Parse(raw); err != nil {
		return "", false
	}
	return raw, true
}

// RequireUUIDParams returns a Chi middleware that rejects requests with malformed UUID
// path parameters with 400 Bad Request before they reach handlers or Postgres ::uuid casts.
// Empty/absent parameters are ignored so the middleware can safely be mounted on groups
// whose child routes only use a subset of the named parameters.
func RequireUUIDParams(names ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, name := range names {
				raw := chi.URLParam(r, name)
				if raw == "" {
					continue
				}
				if _, err := uuid.Parse(raw); err != nil {
					ErrorJSON(w, http.StatusBadRequest, fmt.Sprintf("invalid %s: must be a valid UUID", name))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
