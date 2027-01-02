package pnl

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts strictly-scoped fest Profit & Loss endpoints under /fests/{slug}/pnl.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/pnl", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/summary", h.HandleSummary)
		r.Get("/pending-budget-items", h.HandleListPendingBudgetItems)
		r.Get("/", h.HandleList)
		r.Post("/", h.HandleCreate)
		r.Get("/{entryId}", h.HandleGet)
		r.Patch("/{entryId}", h.HandleUpdate)
		r.Delete("/{entryId}", h.HandleDelete)
		r.Post("/{entryId}/reverse-budget", h.HandleReverseBudgetApproval)
	})
}
