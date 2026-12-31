package notifications

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts user notification endpoints under /notifications.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/notifications", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/", h.HandleList)
		r.Post("/read-all", h.HandleMarkAllRead)
		r.Post("/{id}/read", h.HandleMarkRead)
		r.Get("/preferences", h.HandleGetPreferences)
		r.Patch("/preferences", h.HandleUpdatePreferences)
	})
}
