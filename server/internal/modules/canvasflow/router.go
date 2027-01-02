package canvasflow

import (
	"net/http"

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
		r.Delete("/connections/{connectionId}", h.HandleDisconnect)
	})

	// Fest-scoped forms & responses.
	r.Route("/fests/{slug}/forms", func(r chi.Router) {
		// Shareable form metadata, fill link & post-submit confirm support public + signed-in/team respondents.
		r.With(optionalAuthMiddleware).Get("/{formId}/public", h.HandleGetPublicForm)
		r.With(optionalAuthMiddleware).Post("/{formId}/fill-link", h.HandleCreateFillLink)
		r.With(optionalAuthMiddleware).Post("/{formId}/responses/confirm", h.HandleConfirmSubmission)

		r.Group(func(r chi.Router) {
			r.Use(authMiddleware)
			r.Get("/", h.HandleListForms)
			r.Get("/remote", h.HandleListRemoteForms)
			r.Post("/", h.HandleCreateOrAttachForm)
			r.Patch("/{formId}", h.HandleUpdateForm)
			r.Delete("/{formId}", h.HandleDeleteForm)
			r.Post("/{formId}/sync-schema", h.HandleSyncFormSchema)
			r.Post("/{formId}/sync-responses", h.HandleSyncFormResponses)
			r.Get("/{formId}/viewers", h.HandleListFormViewers)
			r.Post("/{formId}/viewers", h.HandleAddFormViewers)
			r.Delete("/{formId}/viewers/{userId}", h.HandleRemoveFormViewer)

			r.Get("/{formId}/responses", h.HandleListResponses)
			r.Post("/{formId}/responses/import-members", h.HandleImportResponsesAsMembers)
			r.Post("/{formId}/responses/import-event", h.HandleImportResponsesToEvent)
			r.Patch("/{formId}/responses/{responseId}", h.HandleUpdateResponseShortlist)
			r.Post("/{formId}/responses/{responseId}/retry-sync", h.HandleRetryResponseSync)
		})
	})
}
