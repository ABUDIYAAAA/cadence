package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/pnl"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	BudgetStatusPendingApproval = pnl.BudgetStatusPendingApproval
	BudgetStatusNeedsRevision   = pnl.BudgetStatusNeedsRevision
	BudgetStatusApproved        = pnl.BudgetStatusApproved
	BudgetStatusRejected        = pnl.BudgetStatusRejected
)

var (
	ErrBudgetItemNotFound     = errors.New("budget item not found")
	ErrInvalidBudgetEntryType = errors.New("entry_type must be expense or income")
	ErrInvalidBudgetAmount    = errors.New("amount must be >= 0")
	ErrInvalidBudgetTitle     = errors.New("budget item title must be between 2 and 200 characters")
	ErrBudgetAlreadyApproved  = errors.New("approved budget items cannot be edited or deleted")
	ErrBudgetNotReviewable    = errors.New("budget item is not awaiting approval or revision")
)

type BudgetItem struct {
	ID            string     `json:"id"`
	FestID        string     `json:"fest_id"`
	TaskID        string     `json:"task_id"`
	TaskTitle     string     `json:"task_title,omitempty"`
	Title         string     `json:"title"`
	EntryType     string     `json:"entry_type"`
	Amount        float64    `json:"amount"`
	Reason        string     `json:"reason"`
	ProofURL      *string    `json:"proof_url,omitempty"`
	Status        string     `json:"status"`
	ReviewComment *string    `json:"review_comment,omitempty"`
	CreatedBy     *string    `json:"created_by,omitempty"`
	ReviewedBy    *string    `json:"reviewed_by,omitempty"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
	PnLEntryID    *string    `json:"pnl_entry_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type CreateBudgetItemRequest struct {
	Title     string  `json:"title"`
	EntryType string  `json:"entry_type,omitempty"` // "expense" (default) | "income"
	Amount    float64 `json:"amount"`
	Reason    string  `json:"reason"`
	ProofURL  *string `json:"proof_url,omitempty"`
}

type UpdateBudgetItemRequest struct {
	Title     *string  `json:"title,omitempty"`
	EntryType *string  `json:"entry_type,omitempty"`
	Amount    *float64 `json:"amount,omitempty"`
	Reason    *string  `json:"reason,omitempty"`
	ProofURL  *string  `json:"proof_url,omitempty"`
}

type ReviewBudgetItemRequest struct {
	Comment string `json:"comment"`
}

// --- Repository ---

func (r *Repository) ListTaskBudgetItems(ctx context.Context, taskID string) ([]BudgetItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.id::text, b.fest_id::text, b.task_id::text, t.title, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM task_budget_items b
		JOIN fest_tasks t ON t.id = b.task_id
		WHERE b.task_id = $1::uuid
		ORDER BY b.created_at DESC
	`, taskID)
	if err != nil {
		return nil, fmt.Errorf("list task budget items: %w", err)
	}
	defer rows.Close()
	return scanBudgetItems(rows)
}

func (r *Repository) ListPendingBudgetItems(ctx context.Context, festID string) ([]BudgetItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.id::text, b.fest_id::text, b.task_id::text, t.title, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM task_budget_items b
		JOIN fest_tasks t ON t.id = b.task_id
		WHERE b.fest_id = $1::uuid AND b.status = 'pending_approval'
		ORDER BY b.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending budget items: %w", err)
	}
	defer rows.Close()
	return scanBudgetItems(rows)
}

func (r *Repository) GetBudgetItemByID(ctx context.Context, taskID, itemID string) (*BudgetItem, error) {
	var b BudgetItem
	err := r.db.QueryRow(ctx, `
		SELECT b.id::text, b.fest_id::text, b.task_id::text, t.title, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM task_budget_items b
		JOIN fest_tasks t ON t.id = b.task_id
		WHERE b.task_id = $1::uuid AND b.id = $2::uuid
	`, taskID, itemID).Scan(
		&b.ID, &b.FestID, &b.TaskID, &b.TaskTitle, &b.Title, &b.EntryType,
		&b.Amount, &b.Reason, &b.ProofURL, &b.Status, &b.ReviewComment,
		&b.CreatedBy, &b.ReviewedBy, &b.ReviewedAt, &b.PnLEntryID,
		&b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBudgetItemNotFound
		}
		return nil, fmt.Errorf("get budget item: %w", err)
	}
	return &b, nil
}

func (r *Repository) CreateBudgetItem(ctx context.Context, b BudgetItem, mergeFn BudgetPnLMergerFunc) (*BudgetItem, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create budget item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if b.Status == BudgetStatusApproved && b.PnLEntryID == nil && mergeFn != nil {
		actorID := ""
		if b.ReviewedBy != nil {
			actorID = *b.ReviewedBy
		} else if b.CreatedBy != nil {
			actorID = *b.CreatedBy
		}
		pnlID, mErr := mergeFn(ctx, tx, b.FestID, b.TaskID, b.EntryType, b.Title, b.Amount, b.Reason, b.ProofURL, actorID)
		if mErr != nil {
			return nil, fmt.Errorf("merge budget item into P&L: %w", mErr)
		}
		b.PnLEntryID = &pnlID
	}

	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO task_budget_items (
			fest_id, task_id, title, entry_type, amount, reason, proof_url,
			status, created_by, reviewed_by, reviewed_at, pnl_entry_id
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id::text
	`, b.FestID, b.TaskID, b.Title, b.EntryType, b.Amount, b.Reason, b.ProofURL,
		b.Status, b.CreatedBy, b.ReviewedBy, b.ReviewedAt, b.PnLEntryID,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create budget item: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create budget item tx: %w", err)
	}
	return r.GetBudgetItemByID(ctx, b.TaskID, id)
}

func (r *Repository) ReviewBudgetItemTx(
	ctx context.Context,
	festID, taskID, itemID, reviewerID, decision, comment string,
	idempotentIfApproved bool,
	mergeFn BudgetPnLMergerFunc,
) (*BudgetItem, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin review budget item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existing BudgetItem
	err = tx.QueryRow(ctx, `
		SELECT b.id::text, b.fest_id::text, b.task_id::text, t.title, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM task_budget_items b
		JOIN fest_tasks t ON t.id = b.task_id
		WHERE b.task_id = $1::uuid AND b.id = $2::uuid
		FOR UPDATE OF b
	`, taskID, itemID).Scan(
		&existing.ID, &existing.FestID, &existing.TaskID, &existing.TaskTitle, &existing.Title, &existing.EntryType,
		&existing.Amount, &existing.Reason, &existing.ProofURL, &existing.Status, &existing.ReviewComment,
		&existing.CreatedBy, &existing.ReviewedBy, &existing.ReviewedAt, &existing.PnLEntryID,
		&existing.CreatedAt, &existing.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBudgetItemNotFound
		}
		return nil, fmt.Errorf("lock budget item: %w", err)
	}
	if existing.FestID != festID {
		return nil, ErrBudgetItemNotFound
	}
	if idempotentIfApproved && decision == BudgetStatusApproved && existing.Status == BudgetStatusApproved {
		return &existing, nil
	}

	if err := pnl.CheckBudgetReviewSeparationOfDuties(existing.CreatedBy, reviewerID, decision); err != nil {
		return nil, ErrForbidden
	}

	nextStatus, revBy, revAt, revComment, shouldMerge, err := pnl.TransitionBudgetReview(existing.Status, decision, comment, reviewerID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, pnl.ErrBudgetAlreadyApproved) {
			return nil, ErrBudgetAlreadyApproved
		}
		return nil, ErrBudgetNotReviewable
	}
	existing.Status = nextStatus
	existing.ReviewedBy = revBy
	existing.ReviewedAt = revAt
	existing.ReviewComment = revComment

	if shouldMerge && existing.PnLEntryID == nil && mergeFn != nil {
		pnlID, mErr := mergeFn(ctx, tx, festID, taskID, existing.EntryType, existing.Title, existing.Amount, existing.Reason, existing.ProofURL, reviewerID)
		if mErr != nil {
			return nil, fmt.Errorf("merge budget item into P&L: %w", mErr)
		}
		existing.PnLEntryID = &pnlID
	}

	tag, err := tx.Exec(ctx, `
		UPDATE task_budget_items
		SET status = $3, review_comment = $4, reviewed_by = $5, reviewed_at = $6,
		    pnl_entry_id = $7, updated_at = CURRENT_TIMESTAMP
		WHERE task_id = $1::uuid AND id = $2::uuid
	`, existing.TaskID, existing.ID, existing.Status, existing.ReviewComment, existing.ReviewedBy, existing.ReviewedAt, existing.PnLEntryID)
	if err != nil {
		return nil, fmt.Errorf("update reviewed budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrBudgetItemNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit review budget item tx: %w", err)
	}
	return r.GetBudgetItemByID(ctx, taskID, itemID)
}

func (r *Repository) UpdateBudgetItem(ctx context.Context, b BudgetItem) (*BudgetItem, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE task_budget_items
		SET title = $3, entry_type = $4, amount = $5, reason = $6, proof_url = $7,
		    status = $8,
		    review_comment = CASE WHEN $8 = 'pending_approval' THEN '' ELSE $9 END,
		    reviewed_by = CASE WHEN $8 = 'pending_approval' THEN NULL ELSE $10 END,
		    reviewed_at = CASE WHEN $8 = 'pending_approval' THEN NULL ELSE $11 END,
		    pnl_entry_id = $12, updated_at = CURRENT_TIMESTAMP
		WHERE task_id = $1::uuid AND id = $2::uuid AND status <> 'approved'
	`, b.TaskID, b.ID, b.Title, b.EntryType, b.Amount, b.Reason, b.ProofURL,
		b.Status, b.ReviewComment, b.ReviewedBy, b.ReviewedAt, b.PnLEntryID,
	)
	if err != nil {
		return nil, fmt.Errorf("update budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrBudgetAlreadyApproved
	}
	return r.GetBudgetItemByID(ctx, b.TaskID, b.ID)
}

func (r *Repository) DeleteBudgetItem(ctx context.Context, taskID, itemID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM task_budget_items WHERE task_id = $1::uuid AND id = $2::uuid AND status <> 'approved'`, taskID, itemID)
	if err != nil {
		return fmt.Errorf("delete budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrBudgetItemNotFound
	}
	return nil
}

func scanBudgetItems(rows pgx.Rows) ([]BudgetItem, error) {
	out := make([]BudgetItem, 0)
	for rows.Next() {
		var b BudgetItem
		if err := rows.Scan(
			&b.ID, &b.FestID, &b.TaskID, &b.TaskTitle, &b.Title, &b.EntryType,
			&b.Amount, &b.Reason, &b.ProofURL, &b.Status, &b.ReviewComment,
			&b.CreatedBy, &b.ReviewedBy, &b.ReviewedAt, &b.PnLEntryID,
			&b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan budget item: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// --- Service ---

func validateBudgetEntryType(raw string) (string, error) {
	et := strings.ToLower(strings.TrimSpace(raw))
	if et == "" {
		return BudgetTypeExpense, nil
	}
	if et != BudgetTypeExpense && et != BudgetTypeIncome {
		return "", ErrInvalidBudgetEntryType
	}
	return et, nil
}

func (s *Service) ListTaskBudgetItems(ctx context.Context, festSlug, taskID, userID string) ([]BudgetItem, error) {
	if _, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksRead, true); err != nil {
		return nil, err
	}
	return s.repo.ListTaskBudgetItems(ctx, taskID)
}

func (s *Service) ListPendingBudgetItems(ctx context.Context, festSlug, userID string) ([]BudgetItem, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLUpdate)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPendingBudgetItems(ctx, fest.ID)
}

func (s *Service) CreateBudgetItem(ctx context.Context, festSlug, taskID, userID string, req CreateBudgetItemRequest) (*BudgetItem, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, true)
	if err != nil {
		return nil, err
	}
	_, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil {
		return nil, ErrForbidden
	}
	title, entryType, err := pnl.ValidateBudgetItemInput(req.Title, req.EntryType, req.Amount)
	if err != nil {
		if errors.Is(err, pnl.ErrInvalidTitle) {
			return nil, ErrInvalidBudgetTitle
		}
		if errors.Is(err, pnl.ErrInvalidEntryType) {
			return nil, ErrInvalidBudgetEntryType
		}
		return nil, ErrInvalidBudgetAmount
	}

	proofURL, err := pnl.ValidateOptionalProofURL(req.ProofURL)
	if err != nil {
		return nil, err
	}

	initStatus, revBy, revAt, shouldMerge := pnl.ResolveInitialBudgetStatus(access.HasPermission(fests.PermFestPnLCreate), userID, time.Now().UTC())
	b := BudgetItem{
		FestID:     fest.ID,
		TaskID:     taskID,
		Title:      title,
		EntryType:  entryType,
		Amount:     req.Amount,
		Reason:     strings.TrimSpace(req.Reason),
		ProofURL:   proofURL,
		Status:     initStatus,
		CreatedBy:  &userID,
		ReviewedBy: revBy,
		ReviewedAt: revAt,
	}

	var mergeFn BudgetPnLMergerFunc
	if shouldMerge {
		mergeFn = s.budgetPnLMerger
	}
	created, err := s.repo.CreateBudgetItem(ctx, b, mergeFn)
	if err != nil {
		return nil, err
	}
	s.recordBudgetAudit(ctx, fest.ID, userID, pkgAudit.ActionTaskBudgetCreated, created.ID,
		fmt.Sprintf("Created budget item %q on task %s", created.Title, taskID),
		map[string]any{"task_id": taskID, "status": created.Status, "amount": created.Amount},
	)
	if created.Status == BudgetStatusPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, taskID, created.ID, created.Title, created.Amount, userID)
	}
	return created, nil
}

func (s *Service) UpdateBudgetItem(ctx context.Context, festSlug, taskID, itemID, userID string, req UpdateBudgetItemRequest) (*BudgetItem, error) {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, true)
	if err != nil {
		return nil, err
	}
	_, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetBudgetItemByID(ctx, taskID, itemID)
	if err != nil {
		return nil, err
	}
	if existing.FestID != fest.ID {
		return nil, ErrBudgetItemNotFound
	}
	isCreator := existing.CreatedBy != nil && *existing.CreatedBy == userID
	if !isCreator && (access == nil || !access.HasPermission(fests.PermFestPnLUpdate)) {
		return nil, ErrForbidden
	}
	if existing.Status == BudgetStatusApproved {
		return nil, ErrBudgetAlreadyApproved
	}

	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if len(t) < 2 || len(t) > 200 {
			return nil, ErrInvalidBudgetTitle
		}
		existing.Title = t
	}
	if req.EntryType != nil {
		et, err := validateBudgetEntryType(*req.EntryType)
		if err != nil {
			return nil, err
		}
		existing.EntryType = et
	}
	if req.Amount != nil {
		if *req.Amount < 0 {
			return nil, ErrInvalidBudgetAmount
		}
		existing.Amount = *req.Amount
	}
	if req.Reason != nil {
		existing.Reason = strings.TrimSpace(*req.Reason)
	}
	if req.ProofURL != nil {
		proofURL, err := pnl.ValidateOptionalProofURL(req.ProofURL)
		if err != nil {
			return nil, err
		}
		existing.ProofURL = proofURL
	}

	// Editing a needs_revision/rejected item automatically resubmits it for approval.
	existing.Status = BudgetStatusPendingApproval
	updated, err := s.repo.UpdateBudgetItem(ctx, *existing)
	if err != nil {
		return nil, err
	}
	s.recordBudgetAudit(ctx, fest.ID, userID, pkgAudit.ActionTaskBudgetUpdated, updated.ID,
		fmt.Sprintf("Updated budget item %q on task %s", updated.Title, taskID),
		map[string]any{"task_id": taskID, "status": updated.Status, "amount": updated.Amount},
	)
	if s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, taskID, updated.ID, updated.Title, updated.Amount, userID)
	}
	return updated, nil
}

func (s *Service) DeleteBudgetItem(ctx context.Context, festSlug, taskID, itemID, userID string) error {
	fest, _, err := s.authorizeTaskAccess(ctx, festSlug, taskID, userID, fests.PermFestTasksUpdate, true)
	if err != nil {
		return err
	}
	_, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return err
	}
	existing, err := s.repo.GetBudgetItemByID(ctx, taskID, itemID)
	if err != nil {
		return err
	}
	if existing.FestID != fest.ID {
		return ErrBudgetItemNotFound
	}
	isCreator := existing.CreatedBy != nil && *existing.CreatedBy == userID
	if !isCreator && (access == nil || !access.HasPermission(fests.PermFestPnLUpdate)) {
		return ErrForbidden
	}
	if existing.Status == BudgetStatusApproved {
		return ErrBudgetAlreadyApproved
	}
	if err := s.repo.DeleteBudgetItem(ctx, taskID, itemID); err != nil {
		return err
	}
	s.recordBudgetAudit(ctx, fest.ID, userID, pkgAudit.ActionTaskBudgetDeleted, itemID,
		fmt.Sprintf("Deleted budget item %s on task %s", itemID, taskID),
		map[string]any{"task_id": taskID},
	)
	return nil
}

func (s *Service) ApproveBudgetItem(ctx context.Context, festSlug, taskID, itemID, reviewerID string) (*BudgetItem, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, reviewerID, fests.PermFestPnLUpdate)
	if err != nil {
		return nil, err
	}
	item, err := s.repo.ReviewBudgetItemTx(ctx, fest.ID, taskID, itemID, reviewerID, BudgetStatusApproved, "", true, s.budgetPnLMerger)
	if err == nil {
		s.recordBudgetAudit(ctx, fest.ID, reviewerID, pkgAudit.ActionTaskBudgetReviewed, itemID,
			fmt.Sprintf("Approved budget item %s on task %s", itemID, taskID),
			map[string]any{"task_id": taskID, "status": BudgetStatusApproved},
		)
		if s.budgetReviewedNotifier != nil && item != nil && item.CreatedBy != nil && *item.CreatedBy != "" {
			s.budgetReviewedNotifier(ctx, fest, item, taskID, BudgetStatusApproved, "", reviewerID)
		}
	}
	return item, err
}

func (s *Service) ReviewBudgetItem(ctx context.Context, festSlug, taskID, itemID, reviewerID, status, comment string) (*BudgetItem, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, reviewerID, fests.PermFestPnLUpdate)
	if err != nil {
		return nil, err
	}
	item, err := s.repo.ReviewBudgetItemTx(ctx, fest.ID, taskID, itemID, reviewerID, status, comment, false, s.budgetPnLMerger)
	if err == nil {
		s.recordBudgetAudit(ctx, fest.ID, reviewerID, pkgAudit.ActionTaskBudgetReviewed, itemID,
			fmt.Sprintf("Reviewed budget item %s on task %s (status=%s)", itemID, taskID, status),
			map[string]any{"task_id": taskID, "status": status},
		)
		if s.budgetReviewedNotifier != nil && item != nil && item.CreatedBy != nil && *item.CreatedBy != "" {
			s.budgetReviewedNotifier(ctx, fest, item, taskID, status, comment, reviewerID)
		}
	}
	return item, err
}

func (s *Service) recordBudgetAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetID, desc string, meta map[string]any) {
	if s.repo == nil || s.repo.auditor == nil {
		return
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["fest_id"] = festID
	ev, err := pkgAudit.NewEvent(action, pkgAudit.TargetType("task_budget_item"), targetID, desc, pkgAudit.GenericModuleMetadata(meta))
	if err != nil {
		return
	}
	ev.FestID = &festID
	if actorID != "" {
		ev.Actor.ID = &actorID
	}
	_ = s.repo.auditor.Record(ctx, ev)
}

// --- Handlers ---

func (h *Handler) HandleListPendingBudgetItems(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListPendingBudgetItems(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"budget_items": items})
}

func (h *Handler) HandleListTaskBudgetItems(w http.ResponseWriter, r *http.Request) {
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
	items, err := h.service.ListTaskBudgetItems(r.Context(), chi.URLParam(r, "slug"), taskID, userID)
	if err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"budget_items": items})
}

func (h *Handler) HandleCreateBudgetItem(w http.ResponseWriter, r *http.Request) {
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
	var req CreateBudgetItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	created, err := h.service.CreateBudgetItem(r.Context(), chi.URLParam(r, "slug"), taskID, userID, req)
	if err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, created)
}

func (h *Handler) HandleUpdateBudgetItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	itemID := chi.URLParam(r, "itemId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(itemID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid budget item id")
		return
	}
	var req UpdateBudgetItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	updated, err := h.service.UpdateBudgetItem(r.Context(), chi.URLParam(r, "slug"), taskID, itemID, userID, req)
	if err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleDeleteBudgetItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	itemID := chi.URLParam(r, "itemId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(itemID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid budget item id")
		return
	}
	if err := h.service.DeleteBudgetItem(r.Context(), chi.URLParam(r, "slug"), taskID, itemID, userID); err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) HandleApproveBudgetItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	itemID := chi.URLParam(r, "itemId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(itemID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid budget item id")
		return
	}
	updated, err := h.service.ApproveBudgetItem(r.Context(), chi.URLParam(r, "slug"), taskID, itemID, userID)
	if err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleReviewBudgetItem(w http.ResponseWriter, r *http.Request) {
	h.handleBudgetFeedback(w, r, BudgetStatusNeedsRevision)
}

func (h *Handler) HandleRejectBudgetItem(w http.ResponseWriter, r *http.Request) {
	h.handleBudgetFeedback(w, r, BudgetStatusRejected)
}

func (h *Handler) handleBudgetFeedback(w http.ResponseWriter, r *http.Request, targetStatus string) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	taskID := chi.URLParam(r, "taskId")
	itemID := chi.URLParam(r, "itemId")
	if _, err := uuid.Parse(taskID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if _, err := uuid.Parse(itemID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid budget item id")
		return
	}
	var req ReviewBudgetItemRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	updated, err := h.service.ReviewBudgetItem(r.Context(), chi.URLParam(r, "slug"), taskID, itemID, userID, targetStatus, req.Comment)
	if err != nil {
		writeBudgetErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func writeBudgetErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound), errors.Is(err, ErrTaskNotFound), errors.Is(err, ErrBudgetItemNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, fests.ErrForbidden), errors.Is(err, ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrBudgetAlreadyApproved), errors.Is(err, ErrBudgetNotReviewable):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidBudgetEntryType), errors.Is(err, ErrInvalidBudgetAmount), errors.Is(err, ErrInvalidBudgetTitle):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
