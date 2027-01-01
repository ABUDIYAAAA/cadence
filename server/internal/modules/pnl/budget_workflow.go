package pnl

import (
	"context"
	"errors"
	"strings"
	"time"

	"devclubxnst.com/cadence/pkg/utils"
	"github.com/jackc/pgx/v5"
)

const (
	BudgetSourceTask        = "task"
	BudgetSourceHospitality = "hospitality"

	BudgetStatusPendingApproval = "pending_approval"
	BudgetStatusNeedsRevision   = "needs_revision"
	BudgetStatusApproved        = "approved"
	BudgetStatusRejected        = "rejected"
)

var (
	ErrBudgetAlreadyApproved = errors.New("approved budget items cannot be edited or deleted")
	ErrBudgetNotReviewable   = errors.New("budget item is not awaiting approval or revision")
	ErrBudgetSelfApproval    = errors.New("cannot approve a budget item you created")
)

// CheckBudgetReviewSeparationOfDuties prevents a creator from approving their own budget item.
func CheckBudgetReviewSeparationOfDuties(createdBy *string, reviewerID, decision string) error {
	if decision == BudgetStatusApproved && createdBy != nil && *createdBy != "" && *createdBy == reviewerID {
		return ErrBudgetSelfApproval
	}
	return nil
}

// BudgetMergeRequest is the single canonical input for merging any approved budget item
// (from tasks, hospitality, or future modules) into fest_pnl_entries.
type BudgetMergeRequest struct {
	FestID     string
	SourceType string // BudgetSourceTask | BudgetSourceHospitality
	SourceID   string
	EntryType  string
	Title      string
	Amount     float64
	Reason     string
	ProofURL   *string
	ActorID    string
}

// ValidateOptionalProofURL validates a nullable proof_url using utils.ValidateSafeURL.
// Empty or whitespace-only values normalize to nil.
func ValidateOptionalProofURL(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	safeURL, err := utils.ValidateSafeURL(*raw)
	if err != nil {
		return nil, err
	}
	if safeURL == "" {
		return nil, nil
	}
	return &safeURL, nil
}

// ValidateBudgetItemInput validates title, entry_type (defaulting to expense), and amount.
func ValidateBudgetItemInput(rawTitle, rawEntryType string, amount float64) (title, entryType string, err error) {
	title = strings.TrimSpace(rawTitle)
	if len(title) < 2 || len(title) > 200 {
		return "", "", ErrInvalidTitle
	}
	entryType = strings.ToLower(strings.TrimSpace(rawEntryType))
	if entryType == "" {
		entryType = EntryTypeExpense
	}
	if !isValidEntryType(entryType) {
		return "", "", ErrInvalidEntryType
	}
	if amount < 0 {
		return "", "", ErrInvalidAmount
	}
	return title, entryType, nil
}

// ResolveInitialBudgetStatus always queues newly created budget items as pending_approval
// to enforce separation of duties (creators cannot self-approve at creation time).
func ResolveInitialBudgetStatus(_ bool, _ string, _ time.Time) (status string, reviewedBy *string, reviewedAt *time.Time, shouldMerge bool) {
	return BudgetStatusPendingApproval, nil, nil, false
}

// CanEditOrDeleteBudgetItem enforces that approved budget items are immutable.
func CanEditOrDeleteBudgetItem(status string) error {
	if status == BudgetStatusApproved {
		return ErrBudgetAlreadyApproved
	}
	return nil
}

// TransitionBudgetReview validates and produces the next review state for a budget item.
func TransitionBudgetReview(currentStatus, decision, comment, reviewerID string, now time.Time) (nextStatus string, revBy *string, revAt *time.Time, revComment *string, shouldMerge bool, err error) {
	if currentStatus == BudgetStatusApproved {
		return "", nil, nil, nil, false, ErrBudgetAlreadyApproved
	}
	if currentStatus != BudgetStatusPendingApproval && currentStatus != BudgetStatusNeedsRevision {
		return "", nil, nil, nil, false, ErrBudgetNotReviewable
	}
	r := reviewerID
	t := now.UTC()
	var c *string
	if trimmed := strings.TrimSpace(comment); trimmed != "" {
		c = &trimmed
	}
	return decision, &r, &t, c, decision == BudgetStatusApproved, nil
}

func buildBudgetMergeEntry(req BudgetMergeRequest) Entry {
	amt := req.Amount
	var createdBy *string
	if req.ActorID != "" {
		a := req.ActorID
		createdBy = &a
	}
	var taskID *string
	category := "general"
	switch req.SourceType {
	case BudgetSourceTask:
		category = "task_budget"
		if req.SourceID != "" {
			tid := req.SourceID
			taskID = &tid
		}
	case BudgetSourceHospitality:
		category = "hospitality"
	}

	return Entry{
		FestID:              req.FestID,
		TaskID:              taskID,
		EntryType:           req.EntryType,
		Title:               req.Title,
		Category:            category,
		Description:         strings.TrimSpace(req.Reason),
		BudgetAmount:        &amt,
		ActualAmount:        req.Amount,
		ProofURL:            req.ProofURL,
		IncurredAt:          time.Now().UTC(),
		ReimbursementStatus: ReimbursementNotApplicable,
		CreatedBy:           createdBy,
	}
}

// MergeBudgetSource creates the corresponding fest_pnl_entries record for any approved budget source.
func (s *Service) MergeBudgetSource(ctx context.Context, req BudgetMergeRequest) (string, error) {
	safeProofURL, err := ValidateOptionalProofURL(req.ProofURL)
	if err != nil {
		return "", err
	}
	req.ProofURL = safeProofURL
	entry, err := s.repo.Create(ctx, buildBudgetMergeEntry(req))
	if err != nil {
		return "", err
	}
	return entry.ID, nil
}

// MergeBudgetSourceTx creates the corresponding fest_pnl_entries record inside the caller's
// PostgreSQL transaction so source-item status transitions and P&L inserts commit or roll back atomically.
func (s *Service) MergeBudgetSourceTx(ctx context.Context, tx pgx.Tx, req BudgetMergeRequest) (string, error) {
	safeProofURL, err := ValidateOptionalProofURL(req.ProofURL)
	if err != nil {
		return "", err
	}
	req.ProofURL = safeProofURL
	return s.repo.CreateTx(ctx, tx, buildBudgetMergeEntry(req))
}
