package tasks

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts fest-wide task, subtask, comment, and budget-item endpoints under /fests/{slug}.
func RegisterRoutes(r chi.Router, h *Handler, authMiddleware func(http.Handler) http.Handler) {
	r.With(authMiddleware).Get("/fests/{slug}/budget-items/pending", h.HandleListPendingBudgetItems)

	r.Route("/fests/{slug}/tasks", func(r chi.Router) {
		r.Use(authMiddleware)

		r.Get("/", h.HandleListTasks)
		r.Post("/", h.HandleCreateTask)
		r.Get("/calendar", h.HandleTaskCalendar)

		r.Route("/{taskId}", func(r chi.Router) {
			r.Get("/", h.HandleGetTask)
			r.Patch("/", h.HandleUpdateTask)
			r.Patch("/finance", h.HandleUpdateTaskFinance)
			r.Delete("/", h.HandleDeleteTask)
			r.Post("/toggle", h.HandleToggleTask)

			r.Route("/subtasks", func(r chi.Router) {
				r.Post("/", h.HandleAddSubtask)
				r.Patch("/{subtaskId}", h.HandleUpdateSubtask)
				r.Post("/{subtaskId}/toggle", h.HandleToggleSubtask)
				r.Delete("/{subtaskId}", h.HandleDeleteSubtask)
			})

			r.Route("/comments", func(r chi.Router) {
				r.Get("/", h.HandleListComments)
				r.Post("/", h.HandleAddComment)
				r.Delete("/{commentId}", h.HandleDeleteComment)
			})

			r.Route("/budget-items", func(r chi.Router) {
				r.Get("/", h.HandleListTaskBudgetItems)
				r.Post("/", h.HandleCreateBudgetItem)
				r.Patch("/{itemId}", h.HandleUpdateBudgetItem)
				r.Delete("/{itemId}", h.HandleDeleteBudgetItem)
				r.Post("/{itemId}/approve", h.HandleApproveBudgetItem)
				r.Post("/{itemId}/review", h.HandleReviewBudgetItem)
				r.Post("/{itemId}/reject", h.HandleRejectBudgetItem)
			})
		})
	})
}
