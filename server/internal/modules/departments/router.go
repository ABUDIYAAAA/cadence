package departments

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts fest-scoped department, department-head, and analytics endpoints under /fests/{slug}/departments.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/departments", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/", h.HandleList)
		r.Post("/", h.HandleCreate)
		r.Get("/analytics", h.HandleAnalytics)
		r.Get("/{deptId}", h.HandleGet)
		r.Patch("/{deptId}", h.HandleUpdate)
		r.Delete("/{deptId}", h.HandleDelete)

		r.Post("/{deptId}/members", h.HandleUpsertMember)
		r.Patch("/{deptId}/members/{memberId}", h.HandleUpdateMemberHead)
		r.Delete("/{deptId}/members/{memberId}", h.HandleRemoveMember)
	})
}
