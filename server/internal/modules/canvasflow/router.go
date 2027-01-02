package canvasflow

import (
	"net/http"

	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts CanvasFlow OAuth, webhook, fest form management, response shortlisting,
// and fill-link endpoints under /api/v3.
func RegisterRoutes(
	r chi.Router,
	h *Handler,
	authMiddleware func(http.Handler) http.Handler,
	optionalAuthMiddleware func(http.Handler) http.Handler,
) {
	// Signature-verified webhook receiver (no user auth middleware; raw body verified via HMAC-SHA256).
	r.Post("/canvasflow/webhook", h.HandleWebhook)

	// Authenticated OAuth account-linking routes.
	r.Route("/canvasflow", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Get("/connect", h.HandleConnect)
		r.Get("/callback", h.HandleCallback)
		r.Get("/connections", h.HandleListConnections)
		r.With(utils.RequireUUIDParams("connectionId")).Delete("/connections/{connectionId}", h.HandleDisconnect)
	})

	// Fest-scoped forms & responses.
	r.Route("/fests/{slug}/forms", func(r chi.Router) {
		// Shareable form metadata, fill link & post-submit confirm support public + signed-in/team respondents.
		r.With(optionalAuthMiddleware, utils.RequireUUIDParams("formId")).Get("/{formId}/public", h.HandleGetPublicForm)
		r.With(optionalAuthMiddleware, utils.RequireUUIDParams("formId")).Post("/{formId}/fill-link", h.HandleCreateFillLink)
		r.With(optionalAuthMiddleware, utils.RequireUUIDParams("formId")).Post("/{formId}/responses/confirm", h.HandleConfirmSubmission)

		r.Group(func(r chi.Router) {
			r.Use(authMiddleware)
			r.Get("/", h.HandleListForms)
			r.Get("/remote", h.HandleListRemoteForms)
			r.Post("/", h.HandleCreateOrAttachForm)
			r.Route("/{formId}", func(r chi.Router) {
				r.Use(utils.RequireUUIDParams("formId"))
				r.Patch("/", h.HandleUpdateForm)
				r.Delete("/", h.HandleDeleteForm)
				r.Post("/sync-schema", h.HandleSyncFormSchema)
				r.Post("/sync-responses", h.HandleSyncFormResponses)
				r.Get("/viewers", h.HandleListFormViewers)
				r.Post("/viewers", h.HandleAddFormViewers)
				r.With(utils.RequireUUIDParams("userId")).Delete("/viewers/{userId}", h.HandleRemoveFormViewer)

				r.Get("/responses", h.HandleListResponses)
				r.Post("/responses/import-members", h.HandleImportResponsesAsMembers)
				r.Post("/responses/import-event", h.HandleImportResponsesToEvent)
				r.With(utils.RequireUUIDParams("responseId")).Patch("/responses/{responseId}", h.HandleUpdateResponseShortlist)
				r.With(utils.RequireUUIDParams("responseId")).Post("/responses/{responseId}/retry-sync", h.HandleRetryResponseSync)
			})
		})
	})
}
