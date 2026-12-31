package chat

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts fest-scoped mini-Discord chat endpoints under /fests/{slug}/chat.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/chat", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/channels", h.HandleListChannels)
		r.Post("/channels", h.HandleCreateChannel)
		r.Get("/channels/{channelId}", h.HandleGetChannel)
		r.Patch("/channels/{channelId}", h.HandleUpdateChannel)

		r.Put("/channels/{channelId}/rules", h.HandleReplaceRules)
		r.Post("/channels/{channelId}/members", h.HandleUpsertMember)
		r.Delete("/channels/{channelId}/members/{userId}", h.HandleRemoveMember)

		r.Get("/channels/{channelId}/messages", h.HandleListMessages)
		r.Post("/channels/{channelId}/messages", h.HandleSendMessage)
		r.Patch("/channels/{channelId}/messages/{messageId}", h.HandleEditMessage)
		r.Delete("/channels/{channelId}/messages/{messageId}", h.HandleDeleteMessage)

		r.Put("/channels/{channelId}/messages/{messageId}/reactions/{emoji}", h.HandleAddReaction)
		r.Delete("/channels/{channelId}/messages/{messageId}/reactions/{emoji}", h.HandleRemoveReaction)

		r.Get("/channels/{channelId}/pins", h.HandleListPins)
		r.Post("/channels/{channelId}/messages/{messageId}/pin", h.HandlePinMessage)
		r.Delete("/channels/{channelId}/messages/{messageId}/pin", h.HandleUnpinMessage)

		r.Post("/channels/{channelId}/read", h.HandleMarkRead)
	})
}
