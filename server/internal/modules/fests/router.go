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
			r.Post("/activate", h.HandleActivateFest)
			r.Post("/archive", h.HandleArchiveFest)
			r.Post("/restore", h.HandleRestoreFest)
			r.Post("/logo", h.HandleUploadLogo)
			r.Get("/preferences", h.HandleGetPreferences)
			r.Patch("/preferences", h.HandleUpdatePreferences)

			r.Get("/permissions", h.HandleListPermissions)
			r.Get("/roles", h.HandleListRoles)
			r.Post("/roles", h.HandleCreateRole)
			r.Patch("/roles/{roleId}", h.HandleUpdateRole)
			r.Delete("/roles/{roleId}", h.HandleDeleteRole)
			r.Get("/audit-logs", h.HandleListAuditLogs)

			r.Get("/sponsors", h.HandleListSponsors)
			r.Post("/sponsors", h.HandleCreateSponsor)
			r.Patch("/sponsors/{sponsorId}", h.HandleUpdateSponsor)
			r.Delete("/sponsors/{sponsorId}", h.HandleDeleteSponsor)
			r.Post("/sponsors/{sponsorId}/logo", h.HandleUploadSponsorLogo)

			r.Route("/announcements", func(r chi.Router) {
				r.Get("/", h.HandleListFestAnnouncements)
				r.Get("/pending", h.HandleListPendingFestAnnouncements)
				r.Post("/", h.HandleCreateFestAnnouncement)
				r.Patch("/{announcementId}", h.HandleUpdateFestAnnouncement)
				r.Delete("/{announcementId}", h.HandleDeleteFestAnnouncement)
				r.Post("/{announcementId}/approve", h.HandleApproveFestAnnouncement)
				r.Post("/{announcementId}/reject", h.HandleRejectFestAnnouncement)
			})

			r.Get("/groups", h.HandleListGroups)
			r.Get("/members", h.HandleListMembers)
			r.Post("/members", h.HandleAddMember)
			r.Post("/members/bulk", h.HandleBulkAddMembers)
			r.Patch("/members/{memberId}", h.HandleUpdateMemberRoles)
			r.Delete("/members/{memberId}", h.HandleRemoveMember)
			r.Post("/transfer-ownership", h.HandleTransferOwnership)
		})
	})
}
