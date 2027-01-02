package events

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts fest-scoped timeline, event, and team endpoints under /fests/{slug}.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.With(authMiddleware).Get("/fests/{slug}/timeline", h.HandleGetFestTimeline)

	r.Route("/fests/{slug}/events", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/", h.HandleListEvents)
		r.Post("/", h.HandleCreateEvent)
		r.Get("/pending-approvals", h.HandleListPendingApprovals)
		r.Get("/pending-announcements", h.HandleListPendingAnnouncements)

		r.Route("/{eventSlug}", func(r chi.Router) {
			r.Get("/", h.HandleGetEvent)
			r.Patch("/", h.HandleUpdateEvent)
			r.Delete("/", h.HandleDeleteEvent)
			r.Post("/request-publish", h.HandleRequestPublish)
			r.Post("/approve-publish", h.HandleApprovePublish)
			r.Post("/reject-publish", h.HandleRejectPublish)
			r.Post("/cancel", h.HandleCancelEvent)
			r.Post("/complete", h.HandleCompleteEvent)
			r.Post("/banner", h.HandleUploadBanner)
			r.Get("/preferences", h.HandleGetEventPreferences)
			r.Patch("/preferences", h.HandleUpdateEventPreferences)

			r.Route("/organisers", func(r chi.Router) {
				r.Get("/", h.HandleListEventOrganisers)
				r.Post("/", h.HandleAddEventOrganiser)
				r.Delete("/{memberId}", h.HandleRemoveEventOrganiser)
			})

			r.Route("/users", func(r chi.Router) {
				r.Get("/", h.HandleListEventUsers)
				r.Post("/", h.HandleAddEventUser)
				r.Post("/import", h.HandleImportEventUsers)
				r.Delete("/{allowId}", h.HandleRemoveEventUser)
			})

			r.Route("/links", func(r chi.Router) {
				r.Get("/", h.HandleListEventLinks)
				r.Post("/", h.HandleCreateEventLink)
				r.Patch("/{linkId}", h.HandleUpdateEventLink)
				r.Delete("/{linkId}", h.HandleDeleteEventLink)
			})

			r.Route("/files", func(r chi.Router) {
				r.Get("/", h.HandleListEventFiles)
				r.Get("/{fileId}/download", h.HandleDownloadEventFile)
				r.Post("/", h.HandleUploadEventFile)
				r.Delete("/{fileId}", h.HandleDeleteEventFile)
			})

			r.Route("/timeline", func(r chi.Router) {
				r.Get("/", h.HandleGetEventTimeline)
				r.Post("/", h.HandleCreateTimelineItem)
				r.Patch("/visibility", h.HandleUpdateTimelineVisibility)
				r.Patch("/{itemId}", h.HandleUpdateTimelineItem)
				r.Delete("/{itemId}", h.HandleDeleteTimelineItem)
			})

			r.Route("/announcements", func(r chi.Router) {
				r.Get("/", h.HandleListEventAnnouncements)
				r.Post("/", h.HandleCreateAnnouncement)
				r.Patch("/{announcementId}", h.HandleUpdateAnnouncement)
				r.Delete("/{announcementId}", h.HandleDeleteAnnouncement)
				r.Post("/{announcementId}/approve", h.HandleApproveAnnouncement)
				r.Post("/{announcementId}/reject", h.HandleRejectAnnouncement)
			})

			r.Route("/registrations", func(r chi.Router) {
				r.Get("/", h.HandleListRegistrations)
				r.Get("/mine", h.HandleMyRegistrations)
				r.Post("/", h.HandleRegisterSolo)
				r.Post("/import", h.HandleImportSoloRegistrations)

				r.Route("/{regId}", func(r chi.Router) {
					r.Post("/cancel", h.HandleCancelRegistration)
					r.Post("/promote", h.HandlePromoteRegistration)
					r.Patch("/review", h.HandleReviewRegistration)
					r.Post("/no-show", h.HandleMarkRegistrationNoShow)
					r.Post("/revert-no-show", h.HandleRevertRegistrationNoShow)
				})
			})

			r.Route("/teams", func(r chi.Router) {
				r.Get("/", h.HandleListTeams)
				r.Get("/mine", h.HandleMyTeams)
				r.Post("/", h.HandleCreateTeam)
				r.Post("/join", h.HandleJoinTeam)
				r.Post("/import", h.HandleImportTeams)
				r.Post("/approve-import", h.HandleBulkApproveTeams)

				r.Route("/{teamId}", func(r chi.Router) {
					r.Get("/", h.HandleGetTeam)
					r.Delete("/", h.HandleDisbandTeam)
					r.Post("/register", h.HandleRegisterTeam)
					r.Post("/leave", h.HandleLeaveTeam)
					r.Delete("/members/{userId}", h.HandleKickTeamMember)
					r.Post("/transfer-leadership", h.HandleTransferLeadership)
					r.Get("/bans", h.HandleListTeamBans)
					r.Post("/bans/{userId}", h.HandleBanTeamMember)
					r.Delete("/bans/{userId}", h.HandleUnbanTeamMember)
					r.Post("/lock", h.HandleLockTeam)
					r.Post("/unlock", h.HandleUnlockTeam)
					r.Post("/regenerate-code", h.HandleRegenerateJoinCode)
				})
			})
		})
	})
}
