package tasks

import (
	"context"
	"errors"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
	"github.com/google/uuid"
)

var (
	ErrForbidden           = errors.New("insufficient permissions for this task")
	ErrInvalidTitle        = errors.New("task title must be between 2 and 200 characters")
	ErrInvalidSubtaskTitle = errors.New("subtask title must be between 1 and 240 characters")
	ErrInvalidCommentBody  = errors.New("comment body must be between 1 and 4000 characters")
	ErrInvalidStatus       = errors.New("status must be todo, in_progress, or done")
	ErrInvalidPriority     = errors.New("priority must be low, medium, high, or urgent")
	ErrInvalidLink         = errors.New("linked_type and linked_id must both be provided (or both omitted), with a valid UUID linked_id")
)

type Service struct {
	repo     *Repository
	festsSvc *fests.Service
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
	}
}

func (s *Service) CreateTask(ctx context.Context, festSlug, userID string, req CreateTaskRequest) (*Task, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksCreate)
	if err != nil {
		return nil, mapFestErr(err)
	}

	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 200 {
		return nil, ErrInvalidTitle
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = StatusTodo
	}
	if !isValidStatus(status) {
		return nil, ErrInvalidStatus
	}
	priority := strings.ToLower(strings.TrimSpace(req.Priority))
	if priority == "" {
		priority = PriorityMedium
	}
	if !isValidPriority(priority) {
		return nil, ErrInvalidPriority
	}

	linkedType, linkedID, err := normalizeLink(req.LinkedType, req.LinkedID)
	if err != nil {
		return nil, err
	}

	for _, st := range req.Subtasks {
		stTitle := strings.TrimSpace(st.Title)
		if len(stTitle) < 1 || len(stTitle) > 240 {
			return nil, ErrInvalidSubtaskTitle
		}
	}

	t := Task{
		Title:       title,
		Description: req.Description,
		Status:      status,
		Priority:    priority,
		Deadline:    req.Deadline,
		LinkedType:  linkedType,
		LinkedID:    linkedID,
		CreatedBy:   userID,
	}
	return s.repo.CreateTask(ctx, fest, t, req.AssigneeMemberIDs, req.Subtasks)
}

func (s *Service) ListTasks(ctx context.Context, festSlug, userID string, filter ListFilter, mineOnly bool) ([]Task, int, int, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksRead)
	if err != nil {
		return nil, 0, 0, mapFestErr(err)
	}
	if filter.Status != "" && !isValidStatus(filter.Status) {
		return nil, 0, 0, ErrInvalidStatus
	}
	if filter.Priority != "" && !isValidPriority(filter.Priority) {
		return nil, 0, 0, ErrInvalidPriority
	}
	if mineOnly {
		filter.OnlyUserID = userID
	}
	limit, offset := clampPage(filter.Limit, filter.Offset)
	filter.Limit = limit
	filter.Offset = offset
	items, err := s.repo.ListTasks(ctx, fest.ID, filter)
	return items, limit, offset, err
}

func (s *Service) GetTask(ctx context.Context, festSlug, taskID, userID string) (*Task, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if !fests.CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	if !access.HasPermission(fests.PermFestTasksRead) {
		assigned, err := s.repo.IsUserAssigned(ctx, fest.ID, taskID, userID)
		if err != nil {
			return nil, err
		}
		if !assigned {
			return nil, ErrForbidden
		}
	}
	return s.repo.GetTaskByID(ctx, fest.ID, taskID)
}

func (s *Service) UpdateTask(ctx context.Context, festSlug, taskID, userID string, req UpdateTaskRequest) (*Task, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	existing, err := s.repo.GetTaskByID(ctx, fest.ID, taskID)
	if err != nil {
		return nil, err
	}

	updated := *existing
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if len(trimmed) < 2 || len(trimmed) > 200 {
			return nil, ErrInvalidTitle
		}
		updated.Title = trimmed
	}
	if req.Description != nil {
		updated.Description = *req.Description
	}
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if !isValidStatus(st) {
			return nil, ErrInvalidStatus
		}
		updated.Status = st
	}
	if req.Priority != nil {
		pr := strings.ToLower(strings.TrimSpace(*req.Priority))
		if !isValidPriority(pr) {
			return nil, ErrInvalidPriority
		}
		updated.Priority = pr
	}
	if req.HasDeadline {
		updated.Deadline = req.Deadline
	}
	if req.HasLink {
		lt, lid, err := normalizeLink(req.LinkedType, req.LinkedID)
		if err != nil {
			return nil, err
		}
		updated.LinkedType = lt
		updated.LinkedID = lid
	}

	return s.repo.UpdateTask(ctx, fest, updated, userID, req.HasAssignees, req.AssigneeMemberIDs)
}

// ToggleTask allows anyone with fest.tasks.update OR any assignee of the task to check/uncheck it.
func (s *Service) ToggleTask(ctx context.Context, festSlug, taskID, userID string) (*Task, error) {
	fest, err := s.authorizeTaskCheckOrManage(ctx, festSlug, taskID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ToggleTask(ctx, fest, taskID, userID)
}

func (s *Service) DeleteTask(ctx context.Context, festSlug, taskID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksDelete)
	if err != nil {
		return mapFestErr(err)
	}
	return s.repo.DeleteTask(ctx, fest, taskID)
}

// --- Subtasks ---

func (s *Service) AddSubtask(ctx context.Context, festSlug, taskID, userID string, req CreateSubtaskItem) (*Subtask, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 1 || len(title) > 240 {
		return nil, ErrInvalidSubtaskTitle
	}
	return s.repo.AddSubtask(ctx, fest.ID, taskID, title, req.SortOrder)
}

func (s *Service) UpdateSubtask(ctx context.Context, festSlug, taskID, subtaskID, userID string, req UpdateSubtaskRequest) (*Subtask, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	var title *string
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if len(trimmed) < 1 || len(trimmed) > 240 {
			return nil, ErrInvalidSubtaskTitle
		}
		title = &trimmed
	}
	return s.repo.UpdateSubtask(ctx, fest.ID, taskID, subtaskID, userID, title, req.IsCompleted, req.SortOrder)
}

// ToggleSubtask allows anyone with fest.tasks.update OR any assignee of the task to check/uncheck a subtask.
func (s *Service) ToggleSubtask(ctx context.Context, festSlug, taskID, subtaskID, userID string) (*Subtask, error) {
	fest, err := s.authorizeTaskCheckOrManage(ctx, festSlug, taskID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ToggleSubtask(ctx, fest, taskID, subtaskID, userID)
}

func (s *Service) DeleteSubtask(ctx context.Context, festSlug, taskID, subtaskID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestTasksUpdate)
	if err != nil {
		return mapFestErr(err)
	}
	return s.repo.DeleteSubtask(ctx, fest.ID, taskID, subtaskID)
}

// --- Comments ---

func (s *Service) ListComments(ctx context.Context, festSlug, taskID, userID string, limit, offset int) ([]Comment, int, int, error) {
	fest, err := s.authorizeTaskReadOrAssignee(ctx, festSlug, taskID, userID)
	if err != nil {
		return nil, 0, 0, err
	}
	limit, offset = clampPage(limit, offset)
	comments, err := s.repo.ListComments(ctx, fest.ID, taskID, limit, offset)
	return comments, limit, offset, err
}

func (s *Service) AddComment(ctx context.Context, festSlug, taskID, userID string, req CreateCommentRequest) (*Comment, error) {
	fest, err := s.authorizeTaskReadOrAssignee(ctx, festSlug, taskID, userID)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(req.Body)
	if len(body) < 1 || len(body) > 4000 {
		return nil, ErrInvalidCommentBody
	}
	return s.repo.AddComment(ctx, fest, taskID, userID, body)
}

func (s *Service) DeleteComment(ctx context.Context, festSlug, taskID, commentID, userID string) error {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return mapFestErr(err)
	}
	if !fests.CanViewFest(fest, access) {
		return ErrForbidden
	}
	canManage := access.HasPermission(fests.PermFestTasksUpdate) || access.HasPermission(fests.PermFestTasksDelete)
	return s.repo.DeleteComment(ctx, fest.ID, taskID, commentID, userID, canManage)
}

// --- Auth & validation helpers ---

func (s *Service) authorizeTaskCheckOrManage(ctx context.Context, festSlug, taskID, userID string) (*fests.Fest, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if !fests.CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	if access.HasPermission(fests.PermFestTasksUpdate) {
		return fest, nil
	}
	assigned, err := s.repo.IsUserAssigned(ctx, fest.ID, taskID, userID)
	if err != nil {
		return nil, err
	}
	if !assigned {
		return nil, ErrForbidden
	}
	return fest, nil
}

func (s *Service) authorizeTaskReadOrAssignee(ctx context.Context, festSlug, taskID, userID string) (*fests.Fest, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if !fests.CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	if access.HasPermission(fests.PermFestTasksRead) {
		return fest, nil
	}
	assigned, err := s.repo.IsUserAssigned(ctx, fest.ID, taskID, userID)
	if err != nil {
		return nil, err
	}
	if !assigned {
		return nil, ErrForbidden
	}
	return fest, nil
}

func isValidStatus(st string) bool {
	return st == StatusTodo || st == StatusInProgress || st == StatusDone
}

func isValidPriority(pr string) bool {
	return pr == PriorityLow || pr == PriorityMedium || pr == PriorityHigh || pr == PriorityUrgent
}

func normalizeLink(lt, lid *string) (*string, *string, error) {
	var tStr, idStr string
	if lt != nil {
		tStr = strings.ToLower(strings.TrimSpace(*lt))
	}
	if lid != nil {
		idStr = strings.TrimSpace(*lid)
	}
	if tStr == "" && idStr == "" {
		return nil, nil, nil
	}
	if tStr == "" || idStr == "" || len(tStr) > 40 {
		return nil, nil, ErrInvalidLink
	}
	if _, err := uuid.Parse(idStr); err != nil {
		return nil, nil, ErrInvalidLink
	}
	return &tStr, &idStr, nil
}

func mapFestErr(err error) error {
	if errors.Is(err, fests.ErrForbidden) {
		return ErrForbidden
	}
	return err
}
