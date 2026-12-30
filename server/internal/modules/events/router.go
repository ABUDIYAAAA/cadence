package events

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts fest-scoped event and team endpoints under /fests/{slug}/events.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/events", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/", h.HandleListEvents)
		r.Post("/", h.HandleCreateEvent)

		r.Route("/{eventSlug}", func(r chi.Router) {
			r.Get("/", h.HandleGetEvent)
			r.Patch("/", h.HandleUpdateEvent)
			r.Delete("/", h.HandleDeleteEvent)
			r.Post("/banner", h.HandleUploadBanner)
			r.Get("/preferences", h.HandleGetEventPreferences)
			r.Patch("/preferences", h.HandleUpdateEventPreferences)

			r.Route("/organisers", func(r chi.Router) {
				r.Get("/", h.HandleListEventOrganisers)
				r.Post("/", h.HandleAddEventOrganiser)
				r.Delete("/{memberId}", h.HandleRemoveEventOrganiser)
			})

			r.Route("/registrations", func(r chi.Router) {
				r.Get("/", h.HandleListRegistrations)
				r.Get("/mine", h.HandleMyRegistrations)
				r.Post("/", h.HandleRegisterSolo)

				r.Route("/{regId}", func(r chi.Router) {
					r.Post("/cancel", h.HandleCancelRegistration)
					r.Post("/promote", h.HandlePromoteRegistration)
					r.Patch("/review", h.HandleReviewRegistration)
				})
			})

			r.Route("/teams", func(r chi.Router) {
				r.Get("/", h.HandleListTeams)
				r.Get("/mine", h.HandleMyTeams)
				r.Post("/", h.HandleCreateTeam)
				r.Post("/join", h.HandleJoinTeam)

				r.Route("/{teamId}", func(r chi.Router) {
					r.Get("/", h.HandleGetTeam)
					r.Delete("/", h.HandleDisbandTeam)
					r.Post("/register", h.HandleRegisterTeam)
					r.Post("/leave", h.HandleLeaveTeam)
					r.Delete("/members/{userId}", h.HandleKickTeamMember)
					r.Post("/transfer-leadership", h.HandleTransferLeadership)
				})
			})
		})
	})
}
