package chat

import (
	"net/http"

	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts fest-scoped mini-Discord chat endpoints under /fests/{slug}/chat.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/fests/{slug}/chat", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/channels", h.HandleListChannels)
		r.Post("/channels", h.HandleCreateChannel)
		r.Route("/channels/{channelId}", func(r chi.Router) {
			r.Use(utils.RequireUUIDParams("channelId"))
			r.Get("/", h.HandleGetChannel)
			r.Patch("/", h.HandleUpdateChannel)

			r.Put("/rules", h.HandleReplaceRules)
			r.Post("/members", h.HandleUpsertMember)
			r.With(utils.RequireUUIDParams("userId")).Delete("/members/{userId}", h.HandleRemoveMember)

			r.Get("/messages", h.HandleListMessages)
			r.Post("/messages", h.HandleSendMessage)
			r.Route("/messages/{messageId}", func(r chi.Router) {
				r.Use(utils.RequireUUIDParams("messageId"))
				r.Patch("/", h.HandleEditMessage)
				r.Delete("/", h.HandleDeleteMessage)
				r.Put("/reactions/{emoji}", h.HandleAddReaction)
				r.Delete("/reactions/{emoji}", h.HandleRemoveReaction)
				r.Post("/pin", h.HandlePinMessage)
				r.Delete("/pin", h.HandleUnpinMessage)
			})

			r.Get("/pins", h.HandleListPins)
			r.Post("/read", h.HandleMarkRead)
		})
	})
}
