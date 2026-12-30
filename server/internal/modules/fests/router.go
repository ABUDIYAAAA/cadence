package fests

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts all v3 fest, RBAC, member, and logo endpoints under /fests.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/check-slug", h.HandleCheckSlug)
		r.Get("/mine", h.HandleMyFests)
		r.Post("/", h.HandleCreateFest)

		r.Route("/{slug}", func(r chi.Router) {
			r.Get("/", h.HandleGetFest)
			r.Patch("/", h.HandleUpdateFest)
			r.Delete("/", h.HandleDeleteFest)
			r.Post("/logo", h.HandleUploadLogo)

			r.Get("/groups", h.HandleListGroups)
			r.Get("/members", h.HandleListMembers)
			r.Post("/members", h.HandleAddMember)
			r.Delete("/members/{memberId}", h.HandleRemoveMember)
		})
	})
}
