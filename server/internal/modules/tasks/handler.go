package tasks

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) HandleListTasks(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	filter := ListFilter{
		Status:           strings.ToLower(strings.TrimSpace(q.Get("status"))),
		Priority:         strings.ToLower(strings.TrimSpace(q.Get("priority"))),
		LinkedType:       strings.ToLower(strings.TrimSpace(q.Get("linked_type"))),
		LinkedID:         strings.TrimSpace(q.Get("linked_id")),
		DepartmentID:     strings.TrimSpace(q.Get("department_id")),
		AssigneeMemberID: strings.TrimSpace(q.Get("assignee_member_id")),
		Limit:            limit,
		Offset:           offset,
	}
	if filter.DepartmentID != "" {
		if _, err := uuid.Parse(filter.DepartmentID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid department_id")
			return
		}
	}
	if filter.LinkedID != "" {
		if _, err := uuid.Parse(filter.LinkedID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid linked_id")
			return
		}
	}
	if filter.AssigneeMemberID != "" {
		if _, err := uuid.Parse(filter.AssigneeMemberID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid assignee_member_id")
			return
		}
	}
	mineOnly := strings.EqualFold(strings.TrimSpace(q.Get("mine")), "true")

	items, limit, offset, err := h.service.ListTasks(r.Context(), chi.URLParam(r, "slug"), userID, filter, mineOnly)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]TaskResponse, 0, len(items))
	for _, t := range items {
		out = append(out, toTaskResponse(t))
	}
	utils.JSON(w, http.StatusOK, TasksResponse{Tasks: out, Limit: limit, Offset: offset})
}

func (h *Handler) HandleCreateTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	task, err := h.service.CreateTask(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toTaskResponse(*task))
}

func (h *Handler) HandleGetTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	task, err := h.service.GetTask(r.Context(), chi.URLParam(r, "slug"), taskID, userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTaskResponse(*task))
}

func (h *Handler) HandleUpdateTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req UpdateTaskRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		_, req.HasDeadline = raw["deadline"]
		_, hasLT := raw["linked_type"]
		_, hasLID := raw["linked_id"]
		req.HasLink = hasLT || hasLID
		_, req.HasDepartment = raw["department_id"]
		_, req.HasAssignees = raw["assignee_member_ids"]
	}

	task, err := h.service.UpdateTask(r.Context(), chi.URLParam(r, "slug"), taskID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTaskResponse(*task))
}

func (h *Handler) HandleUpdateTaskFinance(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	var req UpdateTaskFinanceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	task, err := h.service.UpdateTaskFinance(r.Context(), chi.URLParam(r, "slug"), taskID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTaskResponse(*task))
}

func (h *Handler) HandleToggleTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	task, err := h.service.ToggleTask(r.Context(), chi.URLParam(r, "slug"), taskID, userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTaskResponse(*task))
}

func (h *Handler) HandleDeleteTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if err := h.service.DeleteTask(r.Context(), chi.URLParam(r, "slug"), taskID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "task deleted"})
}

// --- Subtask Handlers ---

func (h *Handler) HandleAddSubtask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	var req CreateSubtaskItem
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	st, err := h.service.AddSubtask(r.Context(), chi.URLParam(r, "slug"), taskID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toSubtaskResponse(*st))
}

func (h *Handler) HandleUpdateSubtask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	subtaskID := chi.URLParam(r, "subtaskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(subtaskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid subtask id")
		return
	}
	var req UpdateSubtaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	st, err := h.service.UpdateSubtask(r.Context(), chi.URLParam(r, "slug"), taskID, subtaskID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toSubtaskResponse(*st))
}

func (h *Handler) HandleToggleSubtask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	subtaskID := chi.URLParam(r, "subtaskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(subtaskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid subtask id")
		return
	}
	st, err := h.service.ToggleSubtask(r.Context(), chi.URLParam(r, "slug"), taskID, subtaskID, userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toSubtaskResponse(*st))
}

func (h *Handler) HandleDeleteSubtask(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	subtaskID := chi.URLParam(r, "subtaskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(subtaskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid subtask id")
		return
	}
	if err := h.service.DeleteSubtask(r.Context(), chi.URLParam(r, "slug"), taskID, subtaskID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "subtask deleted"})
}

// --- Comment Handlers ---

func (h *Handler) HandleListComments(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	comments, limit, offset, err := h.service.ListComments(r.Context(), chi.URLParam(r, "slug"), taskID, userID, limit, offset)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]CommentResponse, 0, len(comments))
	for _, c := range comments {
		out = append(out, toCommentResponse(c))
	}
	utils.JSON(w, http.StatusOK, CommentsResponse{Comments: out, Limit: limit, Offset: offset})
}

func (h *Handler) HandleAddComment(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	var req CreateCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	comment, err := h.service.AddComment(r.Context(), chi.URLParam(r, "slug"), taskID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toCommentResponse(*comment))
}

func (h *Handler) HandleDeleteComment(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	commentID := chi.URLParam(r, "commentId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(commentID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid comment id")
		return
	}
	if err := h.service.DeleteComment(r.Context(), chi.URLParam(r, "slug"), taskID, commentID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "comment deleted"})
}

func parsePageParams(r *http.Request) (int, int, error) {
	q := r.URL.Query()
	var limit, offset int
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return 0, 0, errors.New("invalid limit")
		}
		limit = v
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, errors.New("invalid offset")
		}
		offset = v
	}
	return limit, offset, nil
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound),
		errors.Is(err, ErrTaskNotFound),
		errors.Is(err, ErrSubtaskNotFound),
		errors.Is(err, ErrCommentNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden), errors.Is(err, fests.ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrInvalidTitle),
		errors.Is(err, ErrInvalidSubtaskTitle),
		errors.Is(err, ErrInvalidCommentBody),
		errors.Is(err, ErrInvalidStatus),
		errors.Is(err, ErrInvalidPriority),
		errors.Is(err, ErrInvalidLink),
		errors.Is(err, ErrInvalidAssignee),
		errors.Is(err, ErrInvalidDateRange),
		errors.Is(err, ErrInvalidTimezone),
		errors.Is(err, utils.ErrInvalidURLScheme):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}

func toTaskResponse(t Task) TaskResponse {
	assignees := make([]AssigneeResponse, 0, len(t.Assignees))
	for _, a := range t.Assignees {
		assignees = append(assignees, AssigneeResponse{
			MemberID:   a.MemberID,
			UserID:     a.UserID,
			Email:      a.Email,
			Name:       a.Name,
			AssignedAt: a.AssignedAt,
		})
	}
	subtasks := make([]SubtaskResponse, 0, len(t.Subtasks))
	for _, st := range t.Subtasks {
		subtasks = append(subtasks, toSubtaskResponse(st))
	}
	return TaskResponse{
		ID:           t.ID,
		FestID:       t.FestID,
		Title:        t.Title,
		Description:  t.Description,
		Status:       t.Status,
		Priority:     t.Priority,
		Deadline:     t.Deadline,
		LinkedType:   t.LinkedType,
		LinkedID:     t.LinkedID,
		DepartmentID: t.DepartmentID,
		BudgetType:   t.BudgetType,
		BudgetAmount: t.BudgetAmount,
		ActualAmount: t.ActualAmount,
		CompletedAt:  t.CompletedAt,
		CompletedBy:  t.CompletedBy,
		CreatedBy:    t.CreatedBy,
		Assignees:    assignees,
		Subtasks:     subtasks,
		CommentCount: t.CommentCount,
		CreatedAt:    t.CreatedAt,
		UpdatedAt:    t.UpdatedAt,
	}
}

func toSubtaskResponse(st Subtask) SubtaskResponse {
	return SubtaskResponse{
		ID:          st.ID,
		TaskID:      st.TaskID,
		Title:       st.Title,
		IsCompleted: st.IsCompleted,
		CompletedAt: st.CompletedAt,
		CompletedBy: st.CompletedBy,
		SortOrder:   st.SortOrder,
		CreatedAt:   st.CreatedAt,
		UpdatedAt:   st.UpdatedAt,
	}
}

func toCommentResponse(c Comment) CommentResponse {
	mentions := c.MentionedUserIDs
	if mentions == nil {
		mentions = []string{}
	}
	return CommentResponse{
		ID:               c.ID,
		TaskID:           c.TaskID,
		AuthorID:         c.AuthorID,
		AuthorEmail:      c.AuthorEmail,
		AuthorName:       c.AuthorName,
		Body:             c.Body,
		MentionedUserIDs: mentions,
		CreatedAt:        c.CreatedAt,
		UpdatedAt:        c.UpdatedAt,
	}
}
