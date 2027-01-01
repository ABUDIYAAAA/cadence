package judging

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	// Public unauthenticated projector leaderboard feed (only succeeds when round leaderboard is public).
	r.Get("/public/judging/leaderboards/{token}", h.HandlePublicLeaderboard)

	r.Route("/fests/{slug}/judging", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Get("/judges", h.HandleListFestJudges)
		r.Get("/my-panels", h.HandleListMyPanels)
	})

	r.Route("/fests/{slug}/events/{eventSlug}", func(r chi.Router) {
		r.Use(authMiddleware)

		// Tracks & track entry assignments (manual, TXT/CSV, CanvasFlow form) + track leaderboard
		r.Route("/tracks", func(r chi.Router) {
			r.Get("/", h.HandleListTracks)
			r.Post("/", h.HandleCreateTrack)
			r.Post("/import", h.HandleImportMultiTrack)
			r.Post("/assign-from-form", h.HandleAssignTracksFromForm)

			r.Route("/{trackId}", func(r chi.Router) {
				r.Patch("/", h.HandleUpdateTrack)
				r.Delete("/", h.HandleDeleteTrack)
				r.Get("/entries", h.HandleListTrackEntries)
				r.Post("/entries", h.HandleAssignTrackEntries)
				r.Delete("/entries/{entryId}", h.HandleRemoveTrackEntry)
				r.Post("/import", h.HandleImportSingleTrack)
				r.Get("/leaderboard", h.HandleGetTrackLeaderboard)
			})
		})

		// Judging / submission / hybrid rounds, rubrics, lineup/ETA, scoring, analytics & leaderboards
		r.Route("/rounds", func(r chi.Router) {
			r.Get("/", h.HandleListRounds)
			r.Post("/", h.HandleCreateRound)

			r.Route("/{roundId}", func(r chi.Router) {
				r.Patch("/", h.HandleUpdateRound)
				r.Delete("/", h.HandleDeleteRound)

				// Rubrics
				r.Get("/rubric", h.HandleGetRubric)
				r.Put("/rubric", h.HandleUpsertRubric)
				r.Post("/rubric/copy-from", h.HandleCopyRubric)

				// Round transfers / advancement
				r.Post("/advance-from", h.HandleAdvanceEntries)

				// Lineup & participant schedule
				r.Get("/lineup", h.HandleGetRoundLineup)
				r.Get("/my-lineup", h.HandleGetMyLineup)

				// Analytics & leaderboards
				r.Get("/analytics", h.HandleGetRoundAnalytics)
				r.Get("/leaderboard", h.HandleGetRoundLeaderboard)
				r.Post("/leaderboard/public-token", h.HandleRotatePublicLeaderboardToken)

				r.Route("/panels", func(r chi.Router) {
					r.Get("/", h.HandleListPanels)
					r.Post("/", h.HandleCreatePanel)
					r.Post("/copy-from", h.HandleCopyPanels)
					r.Post("/auto-distribute", h.HandleAutoDistribute)

					r.Route("/{panelId}", func(r chi.Router) {
						r.Patch("/", h.HandleUpdatePanel)
						r.Delete("/", h.HandleDeletePanel)
						r.Post("/judges", h.HandleAssignPanelJudges)
						r.Delete("/judges/{userId}", h.HandleRemovePanelJudge)
						r.Patch("/queue", h.HandleReorderQueue)
						r.Get("/scorecards", h.HandleListPanelScorecards)
						r.Get("/entries", h.HandleListPanelEntries)
						r.Post("/entries", h.HandleAssignPanelEntries)
						r.Delete("/entries/{entryId}", h.HandleRemovePanelEntry)
						r.Patch("/entries/{entryId}/status", h.HandleUpdateQueueStatus)
						r.Post("/entries/{entryId}/start", h.HandleStartScoringEntry)
						r.Put("/entries/{entryId}/score", h.HandleSubmitScorecard)
					})
				})
			})
		})
	})
}
