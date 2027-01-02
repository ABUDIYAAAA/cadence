package tasks

import (
	"context"
	"errors"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/pnl"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// EventOrganiserChecker reports whether userID is an Event Organiser for the given linked resource
// (e.g. linkedType="event" with linkedID=eventID, or linkedType="timeline_item" with linkedID=timelineItemID).
type EventOrganiserChecker func(ctx context.Context, festID, linkedType, linkedID, userID string) (bool, error)

// TaskAssignedNotifier is invoked when users are assigned to a task.
type TaskAssignedNotifier func(ctx context.Context, fest *fests.Fest, task *Task, assigneeUserIDs []string, assignedBy string)

// CommentMentionNotifier is invoked when users are tagged/mentioned in a task comment.
type CommentMentionNotifier func(ctx context.Context, fest *fests.Fest, taskID, taskTitle string, comment *Comment, mentionedUserIDs []string)

// TaskFinanceSyncFunc is invoked whenever a task's budget or actual amount changes to keep the central P&L sheet in sync.
type TaskFinanceSyncFunc func(ctx context.Context, fest *fests.Fest, task *Task, actorID string, proofURL *string, note string)

// BudgetPnLMergerFunc merges an approved task budget item into the central P&L sheet inside the caller's transaction
// and returns the created pnl_entry_id.
type BudgetPnLMergerFunc func(ctx context.Context, tx pgx.Tx, festID, taskID, entryType, title string, amount float64, reason string, proofURL *string, actorID string) (string, error)

// ApprovalNotifier is invoked when a task budget item enters pending_approval.
type ApprovalNotifier func(ctx context.Context, fest *fests.Fest, taskID, itemID, title string, amount float64, requestedBy string)

// BudgetReviewedNotifier is invoked when a task budget item is approved, rejected, or sent back for revision.
type BudgetReviewedNotifier func(ctx context.Context, fest *fests.Fest, item *BudgetItem, taskID, decision, comment, reviewerID string)

// TaskUnassignedNotifier is invoked when users are removed from a task's assignees.
type TaskUnassignedNotifier func(ctx context.Context, fest *fests.Fest, task *Task, removedUserIDs []string, actorID string)

type Service struct {
	repo                   *Repository
	festsSvc               *fests.Service
	eventOrganiserChecker  EventOrganiserChecker
	taskAssignedNotifier   TaskAssignedNotifier
	taskUnassignedNotifier TaskUnassignedNotifier
	commentMentionNotifier CommentMentionNotifier
	taskFinanceSync        TaskFinanceSyncFunc
	budgetPnLMerger        BudgetPnLMergerFunc
	approvalNotifier       ApprovalNotifier
	budgetReviewedNotifier BudgetReviewedNotifier
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
	}
}

// WithEventOrganiserChecker injects the cross-module seam so Event Organisers have full access
// to tasks linked to their event or any of its timeline items without fest-wide task perms.
func (s *Service) WithEventOrganiserChecker(fn EventOrganiserChecker) *Service {
	s.eventOrganiserChecker = fn
	return s
}

// WithApprovalNotifier wires a callback invoked when a task budget item enters the approval queue.
func (s *Service) WithApprovalNotifier(fn ApprovalNotifier) *Service {
	s.approvalNotifier = fn
	return s
}

// WithBudgetReviewedNotifier wires a callback invoked when a task budget item is reviewed.
func (s *Service) WithBudgetReviewedNotifier(fn BudgetReviewedNotifier) *Service {
	s.budgetReviewedNotifier = fn
	return s
}

// WithTaskAssignedNotifier injects a callback invoked when users are assigned to a task.
func (s *Service) WithTaskAssignedNotifier(fn TaskAssignedNotifier) *Service {
	s.taskAssignedNotifier = fn
	return s
}

// WithTaskUnassignedNotifier injects a callback invoked when users are removed from a task.
func (s *Service) WithTaskUnassignedNotifier(fn TaskUnassignedNotifier) *Service {
	s.taskUnassignedNotifier = fn
	return s
}

// WithBudgetPnLMerger wires the callback that merges approved task budget items into pnl_entries.
func (s *Service) WithBudgetPnLMerger(fn BudgetPnLMergerFunc) *Service {
	s.budgetPnLMerger = fn
	return s
}

// WithCommentMentionNotifier injects a callback invoked when users are mentioned in a task comment.
func (s *Service) WithCommentMentionNotifier(fn CommentMentionNotifier) *Service {
	s.commentMentionNotifier = fn
	return s
}

// WithTaskFinanceSync injects a callback that mirrors task budget/actual amounts into the central P&L sheet.
func (s *Service) WithTaskFinanceSync(fn TaskFinanceSyncFunc) *Service {
	s.taskFinanceSync = fn
	return s
}

func canSyncTaskFinance(access *fests.MemberAccess) bool {
	if access == nil {
		return false
	}
	return access.HasPermission(fests.PermFestPnLCreate) || access.HasPermission(fests.PermFestPnLUpdate)
}

func (s *Service) isEventOrganiserForLink(ctx context.Context, festID string, linkedType, linkedID *string, userID string) (bool, error) {
	if s.eventOrganiserChecker == nil || linkedType == nil || linkedID == nil || *linkedType == "" || *linkedID == "" {
		return false, nil
	}
	return s.eventOrganiserChecker(ctx, festID, *linkedType, *linkedID, userID)
}

func (s *Service) CreateTask(ctx context.Context, festSlug, userID string, req CreateTaskRequest) (*Task, error) {
	linkedType, linkedID, err := normalizeLink(req.LinkedType, req.LinkedID)
	if err != nil {
		return nil, err
	}

	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	if !(access.HasPermission(fests.PermFestTasksCreate) && fests.CanViewFest(fest, access)) {
		isEvOrg, err := s.isEventOrganiserForLink(ctx, fest.ID, linkedType, linkedID, userID)
		if err != nil {
			return nil, err
		}
		if !isEvOrg {
			return nil, ErrForbidden
		}
	}
	if linkedType != nil && linkedID != nil {
		ok, err := s.repo.ValidateLinkInFest(ctx, fest.ID, *linkedType, *linkedID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrInvalidLink
		}
	}
	var departmentID *string
	if req.DepartmentID != nil && strings.TrimSpace(*req.DepartmentID) != "" {
		did := strings.TrimSpace(*req.DepartmentID)
		ok, err := s.repo.ValidateDepartmentInFest(ctx, fest.ID, did)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrInvalidLink
		}
		departmentID = &did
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

	for _, st := range req.Subtasks {
		stTitle := strings.TrimSpace(st.Title)
		if len(stTitle) < 1 || len(stTitle) > 240 {
			return nil, ErrInvalidSubtaskTitle
		}
	}

	var budgetType *string
	if req.BudgetType != nil && strings.TrimSpace(*req.BudgetType) != "" {
		bt := strings.ToLower(strings.TrimSpace(*req.BudgetType))
		if bt != BudgetTypeIncome && bt != BudgetTypeExpense {
			return nil, errors.New("budget_type must be income or expense")
		}
		budgetType = &bt
	}
	if req.BudgetAmount != nil && *req.BudgetAmount < 0 {
		return nil, errors.New("budget_amount must be >= 0")
	}
	if req.ActualAmount != nil && *req.ActualAmount < 0 {
		return nil, errors.New("actual_amount must be >= 0")
	}

	t := Task{
		Title:        title,
		Description:  req.Description,
		Status:       status,
		Priority:     priority,
		Deadline:     req.Deadline,
		LinkedType:   linkedType,
		LinkedID:     linkedID,
		DepartmentID: departmentID,
		BudgetType:   budgetType,
		BudgetAmount: req.BudgetAmount,
		ActualAmount: req.ActualAmount,
		CreatedBy:    userID,
	}
	created, err := s.repo.CreateTask(ctx, fest, t, req.AssigneeMemberIDs, req.Subtasks)
	if err != nil {
		return nil, err
	}
	if s.taskFinanceSync != nil && created.BudgetType != nil && canSyncTaskFinance(access) {
		s.taskFinanceSync(ctx, fest, created, userID, nil, "")
	}
	if s.taskAssignedNotifier != nil && len(created.Assignees) > 0 {
		ids := make([]string, 0, len(created.Assignees))
		for _, a := range created.Assignees {
			if a.UserID != nil && *a.UserID != "" {
				ids = append(ids, *a.UserID)
			}
		}
		if len(ids) > 0 {
			s.taskAssignedNotifier(ctx, fest, created, ids, userID)
		}
	}
	return created, nil
}

func (s *Service) ListTasks(ctx context.Context, festSlug, userID string, filter ListFilter, mineOnly bool) ([]Task, int, int, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, 0, 0, mapFestErr(err)
	}
	if access == nil {
		return nil, 0, 0, ErrForbidden
	}
	if !(access.HasPermission(fests.PermFestTasksRead) && fests.CanViewFest(fest, access)) {
		lt := filter.LinkedType
		lid := filter.LinkedID
		isEvOrg, err := s.isEventOrganiserForLink(ctx, fest.ID, &lt, &lid, userID)
		if err != nil {
			return nil, 0, 0, err
		}
		if !isEvOrg {
			return nil, 0, 0, ErrForbidden
		}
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
	fest, task, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksRead, true)
	if err != nil {
		return nil, err
	}
	_ = fest
	return task, nil
}

func (s *Service) UpdateTask(ctx context.Context, festSlug, taskID, userID string, req UpdateTaskRequest) (*Task, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	existing, err := s.repo.GetTaskByID(ctx, fest.ID, taskID)
	if err != nil {
		return nil, err
	}

	hasFestUpdate := access.HasPermission(fests.PermFestTasksUpdate) && fests.CanViewFest(fest, access)
	if !hasFestUpdate {
		isEvOrg, err := s.isEventOrganiserForLink(ctx, fest.ID, existing.LinkedType, existing.LinkedID, userID)
		if err != nil {
			return nil, err
		}
		if !isEvOrg {
			return nil, ErrForbidden
		}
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
		// Event-only organisers can move a task between their event and its timeline items,
		// but cannot detach it or re-link it to a resource they do not organise.
		if !hasFestUpdate {
			ok, err := s.isEventOrganiserForLink(ctx, fest.ID, lt, lid, userID)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrForbidden
			}
		} else if lt != nil && lid != nil {
			ok, err := s.repo.ValidateLinkInFest(ctx, fest.ID, *lt, *lid)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrInvalidLink
			}
		}
		updated.LinkedType = lt
		updated.LinkedID = lid
	}
	if req.HasDepartment {
		if req.DepartmentID == nil || strings.TrimSpace(*req.DepartmentID) == "" {
			updated.DepartmentID = nil
		} else {
			did := strings.TrimSpace(*req.DepartmentID)
			ok, err := s.repo.ValidateDepartmentInFest(ctx, fest.ID, did)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrInvalidLink
			}
			updated.DepartmentID = &did
		}
	}

	prevUsers := make(map[string]struct{}, len(existing.Assignees))
	for _, a := range existing.Assignees {
		if a.UserID != nil && *a.UserID != "" {
			prevUsers[*a.UserID] = struct{}{}
		}
	}

	if req.BudgetType != nil {
		if strings.TrimSpace(*req.BudgetType) == "" {
			updated.BudgetType = nil
		} else {
			bt := strings.ToLower(strings.TrimSpace(*req.BudgetType))
			if bt != BudgetTypeIncome && bt != BudgetTypeExpense {
				return nil, errors.New("budget_type must be income or expense")
			}
			updated.BudgetType = &bt
		}
	}
	if req.BudgetAmount != nil {
		if *req.BudgetAmount < 0 {
			return nil, errors.New("budget_amount must be >= 0")
		}
		updated.BudgetAmount = req.BudgetAmount
	}
	if req.ActualAmount != nil {
		if *req.ActualAmount < 0 {
			return nil, errors.New("actual_amount must be >= 0")
		}
		updated.ActualAmount = req.ActualAmount
	}

	res, err := s.repo.UpdateTask(ctx, fest, updated, userID, req.HasAssignees, req.AssigneeMemberIDs)
	if err != nil {
		return nil, err
	}
	if s.taskFinanceSync != nil && res.BudgetType != nil {
		if _, callerAccess, aErr := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID); aErr == nil && canSyncTaskFinance(callerAccess) {
			s.taskFinanceSync(ctx, fest, res, userID, nil, "")
		}
	}
	if req.HasAssignees && (s.taskAssignedNotifier != nil || s.taskUnassignedNotifier != nil) {
		currentUsers := make(map[string]struct{}, len(res.Assignees))
		added := make([]string, 0, len(res.Assignees))
		for _, a := range res.Assignees {
			if a.UserID != nil && *a.UserID != "" {
				currentUsers[*a.UserID] = struct{}{}
				if _, existed := prevUsers[*a.UserID]; !existed {
					added = append(added, *a.UserID)
				}
			}
		}
		if s.taskAssignedNotifier != nil && len(added) > 0 {
			s.taskAssignedNotifier(ctx, fest, res, added, userID)
		}
		if s.taskUnassignedNotifier != nil && len(prevUsers) > 0 {
			removed := make([]string, 0, len(prevUsers))
			for uid := range prevUsers {
				if _, stillAssigned := currentUsers[uid]; !stillAssigned {
					removed = append(removed, uid)
				}
			}
			if len(removed) > 0 {
				s.taskUnassignedNotifier(ctx, fest, res, removed, userID)
			}
		}
	}
	return res, nil
}

// ToggleTask allows fest.tasks.update, Event Organisers of the linked event, or task assignees to check/uncheck it.
func (s *Service) ToggleTask(ctx context.Context, festSlug, taskID, userID string) (*Task, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, true)
	if err != nil {
		return nil, err
	}
	return s.repo.ToggleTask(ctx, fest, taskID, userID)
}

func (s *Service) DeleteTask(ctx context.Context, festSlug, taskID, userID string) error {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksDelete, false)
	if err != nil {
		return err
	}
	return s.repo.DeleteTask(ctx, fest, taskID)
}

// --- Subtasks ---

func (s *Service) AddSubtask(ctx context.Context, festSlug, taskID, userID string, req CreateSubtaskItem) (*Subtask, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, false)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 1 || len(title) > 240 {
		return nil, ErrInvalidSubtaskTitle
	}
	return s.repo.AddSubtask(ctx, fest.ID, taskID, title, req.SortOrder)
}

func (s *Service) UpdateSubtask(ctx context.Context, festSlug, taskID, subtaskID, userID string, req UpdateSubtaskRequest) (*Subtask, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, false)
	if err != nil {
		return nil, err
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

// ToggleSubtask allows fest.tasks.update, Event Organisers of the linked event, or task assignees.
func (s *Service) ToggleSubtask(ctx context.Context, festSlug, taskID, subtaskID, userID string) (*Subtask, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, true)
	if err != nil {
		return nil, err
	}
	return s.repo.ToggleSubtask(ctx, fest, taskID, subtaskID, userID)
}

func (s *Service) DeleteSubtask(ctx context.Context, festSlug, taskID, subtaskID, userID string) error {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, false)
	if err != nil {
		return err
	}
	return s.repo.DeleteSubtask(ctx, fest.ID, taskID, subtaskID)
}

// --- Comments ---

func (s *Service) ListComments(ctx context.Context, festSlug, taskID, userID string, limit, offset int) ([]Comment, int, int, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksRead, true)
	if err != nil {
		return nil, 0, 0, err
	}
	limit, offset = clampPage(limit, offset)
	comments, err := s.repo.ListComments(ctx, fest.ID, taskID, limit, offset)
	return comments, limit, offset, err
}

// UpdateTaskFinance allows assignees, event organisers, or fest.tasks.update holders
// to report how much was actually spent or received on a task and sync it to the central P&L sheet.
func (s *Service) UpdateTaskFinance(ctx context.Context, festSlug, taskID, userID string, req UpdateTaskFinanceRequest) (*Task, error) {
	if req.ActualAmount < 0 {
		return nil, errors.New("actual_amount must be >= 0")
	}
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, true)
	if err != nil {
		return nil, err
	}
	safeProofURL, err := pnl.ValidateOptionalProofURL(req.ProofURL)
	if err != nil {
		return nil, err
	}
	updated, err := s.repo.UpdateTaskFinance(ctx, fest.ID, taskID, req.ActualAmount)
	if err != nil {
		return nil, err
	}
	// Gate direct P&L writes behind canSyncTaskFinance(access) so assignees without P&L
	// permission cannot bypass task_budget_items approval / separation of duties (V2-CRIT-10).
	if s.taskFinanceSync != nil {
		if _, callerAccess, aErr := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID); aErr == nil && canSyncTaskFinance(callerAccess) {
			s.taskFinanceSync(ctx, fest, updated, userID, safeProofURL, strings.TrimSpace(req.Note))
		}
	}
	return updated, nil
}

func (s *Service) AddComment(ctx context.Context, festSlug, taskID, userID string, req CreateCommentRequest) (*Comment, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksRead, true)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(req.Body)
	if len(body) < 1 || len(body) > 4000 {
		return nil, ErrInvalidCommentBody
	}

	seen := make(map[string]struct{}, len(req.MentionedUserIDs))
	mentions := make([]string, 0, len(req.MentionedUserIDs))
	for _, raw := range req.MentionedUserIDs {
		uid := strings.TrimSpace(raw)
		if uid == "" || uid == userID {
			continue
		}
		if _, err := uuid.Parse(uid); err != nil {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		mentions = append(mentions, uid)
	}
	if len(mentions) > 0 {
		validMentions, err := s.repo.FilterFestMemberUserIDs(ctx, fest.ID, mentions)
		if err != nil {
			return nil, err
		}
		mentions = validMentions
	}

	comment, taskTitle, err := s.repo.AddComment(ctx, fest, taskID, userID, body, mentions)
	if err != nil {
		return nil, err
	}
	if s.commentMentionNotifier != nil && len(comment.MentionedUserIDs) > 0 {
		s.commentMentionNotifier(ctx, fest, taskID, taskTitle, comment, comment.MentionedUserIDs)
	}
	return comment, nil
}

func (s *Service) DeleteComment(ctx context.Context, festSlug, taskID, commentID, userID string) error {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return mapFestErr(err)
	}
	if access == nil {
		return ErrForbidden
	}
	task, err := s.repo.GetTaskByID(ctx, fest.ID, taskID)
	if err != nil {
		return err
	}
	canManage := (access.HasPermission(fests.PermFestTasksUpdate) || access.HasPermission(fests.PermFestTasksDelete)) && fests.CanViewFest(fest, access)
	if !canManage {
		if isEvOrg, err := s.isEventOrganiserForLink(ctx, fest.ID, task.LinkedType, task.LinkedID, userID); err == nil && isEvOrg {
			canManage = true
		}
	}
	if !canManage && !fests.CanViewFest(fest, access) {
		return ErrForbidden
	}
	return s.repo.DeleteComment(ctx, fest.ID, taskID, commentID, userID, canManage)
}

// --- Auth & validation helpers ---

func (s *Service) authorizeTaskAccess(ctx context.Context, festSlug, taskID, userID, festPerm string, allowAssignee bool) (*fests.Fest, *Task, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, mapFestErr(err)
	}
	if access == nil {
		return nil, nil, ErrForbidden
	}
	task, err := s.repo.GetTaskByID(ctx, fest.ID, taskID)
	if err != nil {
		return nil, nil, err
	}
	if access.HasPermission(festPerm) && fests.CanViewFest(fest, access) {
		return fest, task, nil
	}
	if isEvOrg, err := s.isEventOrganiserForLink(ctx, fest.ID, task.LinkedType, task.LinkedID, userID); err != nil {
		return nil, nil, err
	} else if isEvOrg {
		return fest, task, nil
	}
	if allowAssignee && fests.CanViewFest(fest, access) {
		assigned, err := s.repo.IsUserAssigned(ctx, fest.ID, taskID, userID)
		if err != nil {
			return nil, nil, err
		}
		if assigned {
			return fest, task, nil
		}
	}
	return nil, nil, ErrForbidden
}

func isValidStatus(st string) bool {
	return st == StatusTodo || st == StatusInProgress || st == StatusBlocked || st == StatusDone || st == StatusCancelled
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
