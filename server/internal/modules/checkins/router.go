package checkins

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/checkins", func(r chi.Router) {
		r.Use(authMiddleware)

		// Member self-service
		r.Get("/my-ticket", h.HandleGetMyTicket)
		r.Get("/gates/available", h.HandleListAvailableGates)
		r.Post("/self-checkin", h.HandleSelfCheckin)

		// Gate management & scanning (permission checks enforced in service)
		r.Get("/gates", h.HandleListGates)
		r.Post("/gates", h.HandleCreateGate)
		r.Patch("/gates/{gateId}", h.HandleUpdateGate)
		r.Delete("/gates/{gateId}", h.HandleDeleteGate)
		r.Get("/gates/{gateId}/code", h.HandleGetGateCode)
		r.Post("/gates/{gateId}/regenerate-code", h.HandleRegenerateGateCode)
		r.Post("/gates/{gateId}/scan", h.HandleScanTicket)
		r.Get("/gates/{gateId}/staff", h.HandleListGateStaff)
		r.Post("/gates/{gateId}/staff", h.HandleAssignGateStaff)
		r.Delete("/gates/{gateId}/staff/{userId}", h.HandleRemoveGateStaff)

		// Analytics & export
		r.Get("/analytics", h.HandleFestAnalytics)
		r.Get("/gates/{gateId}/analytics", h.HandleGateAnalytics)
		r.Get("/gates/{gateId}/records", h.HandleListRecords)
		r.Get("/gates/{gateId}/export.csv", h.HandleExportGateCSV)
		r.Post("/records/{recordId}/reverse", h.HandleReverseRecord)
	})
}
