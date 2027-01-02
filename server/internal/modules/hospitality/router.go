package hospitality

import (
	"net/http"

	"devclubxnst.com/cadence/pkg/utils"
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
				r.Use(utils.RequireUUIDParams("guestId"))
				r.Get("/", h.HandleGetGuest)
				r.Patch("/", h.HandleUpdateGuest)
				r.Delete("/", h.HandleDeleteGuest)

				// POCs (organisers & volunteers) with detailed contact details
				r.Post("/pocs", h.HandleAssignPOC)
				r.With(utils.RequireUUIDParams("pocId")).Patch("/pocs/{pocId}", h.HandleUpdatePOC)
				r.With(utils.RequireUUIDParams("pocId")).Delete("/pocs/{pocId}", h.HandleRemovePOC)

				// Guest arrival/itinerary timeline
				r.Get("/timeline", h.HandleListTimeline)
				r.Post("/timeline", h.HandleCreateTimelineItem)
				r.With(utils.RequireUUIDParams("itemId")).Patch("/timeline/{itemId}", h.HandleUpdateTimelineItem)
				r.With(utils.RequireUUIDParams("itemId")).Delete("/timeline/{itemId}", h.HandleDeleteTimelineItem)
				r.Post("/generate-tasks", h.HandleGenerateGuestTasks)

				// Guest-linked budget items (merge into P&L on approval)
				r.Get("/budget-items", h.HandleListGuestBudgetItems)
				r.Post("/budget-items", h.HandleCreateBudgetItem)
				r.With(utils.RequireUUIDParams("itemId")).Patch("/budget-items/{itemId}", h.HandleUpdateBudgetItem)
				r.With(utils.RequireUUIDParams("itemId")).Delete("/budget-items/{itemId}", h.HandleDeleteBudgetItem)
				r.With(utils.RequireUUIDParams("itemId")).Post("/budget-items/{itemId}/approve", h.HandleApproveBudgetItem)
				r.With(utils.RequireUUIDParams("itemId")).Post("/budget-items/{itemId}/request-revision", h.HandleRequestRevisionBudgetItem)
				r.With(utils.RequireUUIDParams("itemId")).Post("/budget-items/{itemId}/reject", h.HandleRejectBudgetItem)
			})
		})
	})
}
