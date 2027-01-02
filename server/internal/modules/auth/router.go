package auth

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes registers Kael-backed v3 auth routes.
// Logout only clears our cookies (no OIDC revoke or back-channel logout).
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/auth", func(r chi.Router) {
		r.Get("/login", h.HandleLogin)
		r.Get("/callback", h.HandleCallback)
		r.Post("/refresh", h.HandleRefresh)
		r.Post("/logout", h.HandleLogout)

		r.Group(func(r chi.Router) {
			r.Use(authMiddleware)
			r.Get("/me", h.HandleMe)
			r.Patch("/preferences", h.HandleUpdatePreferences)
			r.Get("/sessions", h.HandleListSessions)
			r.Delete("/sessions", h.HandleRevokeSessions)
			r.Delete("/sessions/{id}", h.HandleRevokeSession)
			r.Get("/audit-logs", h.HandleListMyAuditLogs)
		})
	})
}
