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
		r.Post("/lock", h.HandleSetFestLock)
		r.Get("/audit-logs", h.HandleListJudgingAuditLogs)
	})

	r.Route("/fests/{slug}/events/{eventSlug}", func(r chi.Router) {
		r.Use(authMiddleware)

		// Event-wide score lock/unlock across all tracks/rounds
		r.Post("/judging/lock", h.HandleSetEventLock)

		// Tracks & track entry assignments (manual, TXT/CSV, CanvasFlow form) + track leaderboard/lock/export
		r.Route("/tracks", func(r chi.Router) {
			r.Get("/", h.HandleListTracks)
			r.Post("/", h.HandleCreateTrack)
			r.Post("/import", h.HandleImportMultiTrack)
			r.Post("/assign-from-form", h.HandleAssignTracksFromForm)

			r.Route("/{trackId}", func(r chi.Router) {
				r.Patch("/", h.HandleUpdateTrack)
				r.Delete("/", h.HandleDeleteTrack)
				r.Post("/lock", h.HandleSetTrackLock)
				r.Get("/entries", h.HandleListTrackEntries)
				r.Post("/entries", h.HandleAssignTrackEntries)
				r.Delete("/entries/{entryId}", h.HandleRemoveTrackEntry)
				r.Post("/import", h.HandleImportSingleTrack)
				r.Get("/leaderboard", h.HandleGetTrackLeaderboard)
				r.Get("/leaderboard/export.csv", h.HandleExportTrackLeaderboardCSV)
			})
		})

		// Judging / submission / hybrid rounds, rubrics, lineup/ETA, scoring, locking, CSV import, analytics & exports
		r.Route("/rounds", func(r chi.Router) {
			r.Get("/", h.HandleListRounds)
			r.Post("/", h.HandleCreateRound)

			r.Route("/{roundId}", func(r chi.Router) {
				r.Patch("/", h.HandleUpdateRound)
				r.Delete("/", h.HandleDeleteRound)
				r.Post("/lock", h.HandleSetRoundLock)

				// Rubrics
				r.Get("/rubric", h.HandleGetRubric)
				r.Put("/rubric", h.HandleUpsertRubric)
				r.Delete("/rubric", h.HandleDeleteRubric)
				r.Post("/rubric/copy-from", h.HandleCopyRubric)

				// Round transfers / advancement
				r.Post("/advance-from", h.HandleAdvanceEntries)

				// Lineup & participant schedule
				r.Get("/lineup", h.HandleGetRoundLineup)
				r.Get("/my-lineup", h.HandleGetMyLineup)

				// CSV score upload & raw scorecard export
				r.Post("/scores/import-csv", h.HandleImportScoresCSV)
				r.Get("/scores/export.csv", h.HandleExportRawScorecardsCSV)

				// Analytics, leaderboards & exports
				r.Get("/analytics", h.HandleGetRoundAnalytics)
				r.Get("/analytics/export.csv", h.HandleExportRoundAnalyticsCSV)
				r.Get("/analytics/judges/export.csv", h.HandleExportJudgeAnalyticsCSV)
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
						r.Post("/entries/{entryId}/lock", h.HandleSetPanelEntryLock)
					})
				})
			})
		})
	})
}
