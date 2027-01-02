package hospitality

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/hospitality", func(r chi.Router) {
		r.Use(authMiddleware)

		// Pending hospitality budget approvals (for fest PnL reviewers)
		r.Get("/budget-items/pending", h.HandleListPendingBudgetItems)

		r.Route("/guests", func(r chi.Router) {
			r.Get("/", h.HandleListGuests)
			r.Post("/", h.HandleCreateGuest)

			r.Route("/{guestId}", func(r chi.Router) {
				r.Get("/", h.HandleGetGuest)
				r.Patch("/", h.HandleUpdateGuest)
				r.Delete("/", h.HandleDeleteGuest)

				// POCs (organisers & volunteers) with detailed contact details
				r.Post("/pocs", h.HandleAssignPOC)
				r.Patch("/pocs/{pocId}", h.HandleUpdatePOC)
				r.Delete("/pocs/{pocId}", h.HandleRemovePOC)

				// Guest arrival/itinerary timeline
				r.Get("/timeline", h.HandleListTimeline)
				r.Post("/timeline", h.HandleCreateTimelineItem)
				r.Patch("/timeline/{itemId}", h.HandleUpdateTimelineItem)
				r.Delete("/timeline/{itemId}", h.HandleDeleteTimelineItem)
				r.Post("/generate-tasks", h.HandleGenerateGuestTasks)

				// Guest-linked budget items (merge into P&L on approval)
				r.Get("/budget-items", h.HandleListGuestBudgetItems)
				r.Post("/budget-items", h.HandleCreateBudgetItem)
				r.Patch("/budget-items/{itemId}", h.HandleUpdateBudgetItem)
				r.Delete("/budget-items/{itemId}", h.HandleDeleteBudgetItem)
				r.Post("/budget-items/{itemId}/approve", h.HandleApproveBudgetItem)
				r.Post("/budget-items/{itemId}/request-revision", h.HandleRequestRevisionBudgetItem)
				r.Post("/budget-items/{itemId}/reject", h.HandleRejectBudgetItem)
			})
		})
	})
}
