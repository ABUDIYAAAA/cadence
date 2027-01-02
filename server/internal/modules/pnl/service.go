package pnl

import (
	"context"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/jackc/pgx/v5"
)

// BudgetReversedNotifier notifies budget item requesters when an approved P&L entry is reversed.
type BudgetReversedNotifier func(ctx context.Context, fest *fests.Fest, notice RevertedBudgetNotice, reason, actorID string)

type Service struct {
	repo                  *Repository
	festsSvc              *fests.Service
	auditor               pkgAudit.Recorder
	budgetReversedNotifier BudgetReversedNotifier
}

// WithBudgetReversedNotifier wires post-commit reversal notifications (V2-HIGH-08).
func (s *Service) WithBudgetReversedNotifier(fn BudgetReversedNotifier) *Service {
	s.budgetReversedNotifier = fn
	return s
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
	}
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	if s.repo != nil {
		s.repo.WithAuditor(rec)
	}
	return s
}

func (s *Service) recordAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetID, desc string, details map[string]any) {
	pkgAudit.Emit(ctx, s.auditor, festID, actorID, action, pkgAudit.TargetPnLEntry, targetID, desc, pkgAudit.ModuleMutationMetadata{
		FestID:   festID,
		Module:   "pnl",
		EntityID: targetID,
		Details:  details,
	})
}

func isValidEntryType(t string) bool {
	return t == EntryTypeIncome || t == EntryTypeExpense
}

func isValidReimbursementStatus(s string) bool {
	return s == ReimbursementNotApplicable || s == ReimbursementPending || s == ReimbursementReimbursed
}

func (s *Service) List(ctx context.Context, festSlug, userID string, f ListFilter) ([]Entry, int, int, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLRead)
	if err != nil {
		return nil, 0, 0, err
	}
	if f.EntryType != "" && !isValidEntryType(f.EntryType) {
		return nil, 0, 0, ErrInvalidEntryType
	}
	if f.ReimbursementStatus != "" && !isValidReimbursementStatus(f.ReimbursementStatus) {
		return nil, 0, 0, ErrInvalidReimbursement
	}
	return s.repo.List(ctx, fest.ID, f)
}

func (s *Service) Get(ctx context.Context, festSlug, entryID, userID string) (*Entry, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLRead)
	if err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, fest.ID, entryID)
}

func (s *Service) Summary(ctx context.Context, festSlug, userID string) (*SummaryResponse, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLRead)
	if err != nil {
		return nil, err
	}
	return s.repo.Summary(ctx, fest.ID)
}

func (s *Service) Create(ctx context.Context, festSlug, userID string, req CreateEntryRequest) (*Entry, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLCreate)
	if err != nil {
		return nil, err
	}

	entryType := strings.ToLower(strings.TrimSpace(req.EntryType))
	if !isValidEntryType(entryType) {
		return nil, ErrInvalidEntryType
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 200 {
		return nil, ErrInvalidTitle
	}
	if req.ActualAmount < 0 || (req.BudgetAmount != nil && *req.BudgetAmount < 0) {
		return nil, ErrInvalidAmount
	}
	if err := s.repo.ValidateLinksInFest(ctx, fest.ID, req.IncurredByMemberID, req.TaskID); err != nil {
		return nil, err
	}

	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = "general"
	}
	reimbStatus := strings.ToLower(strings.TrimSpace(req.ReimbursementStatus))
	if reimbStatus == "" {
		if entryType == EntryTypeExpense && req.IncurredByMemberID != nil && *req.IncurredByMemberID != "" {
			reimbStatus = ReimbursementPending
		} else {
			reimbStatus = ReimbursementNotApplicable
		}
	}
	if !isValidReimbursementStatus(reimbStatus) {
		return nil, ErrInvalidReimbursement
	}

	incurredAt := time.Now().UTC()
	if req.IncurredAt != nil {
		incurredAt = req.IncurredAt.UTC()
	}

	var proofURL *string
	if req.ProofURL != nil {
		safeURL, err := utils.ValidateSafeURL(*req.ProofURL)
		if err != nil {
			return nil, err
		}
		if safeURL != "" {
			proofURL = &safeURL
		}
	}

	createdBy := userID
	entry, err := s.repo.Create(ctx, Entry{
		FestID:              fest.ID,
		TaskID:              req.TaskID,
		EntryType:           entryType,
		Title:               title,
		Category:            category,
		Description:         strings.TrimSpace(req.Description),
		BudgetAmount:        req.BudgetAmount,
		ActualAmount:        req.ActualAmount,
		ProofURL:            proofURL,
		IncurredByMemberID:  req.IncurredByMemberID,
		IncurredAt:          incurredAt,
		ReimbursementStatus: reimbStatus,
		CreatedBy:           &createdBy,
	})
	if err == nil && (s.repo == nil || s.repo.auditor == nil) {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionPnLEntryCreated, entry.ID,
			fmt.Sprintf("Created P&L %s entry %q (%.2f)", entry.EntryType, entry.Title, entry.ActualAmount),
			map[string]any{"entry_type": entry.EntryType, "title": entry.Title, "actual_amount": entry.ActualAmount, "category": entry.Category},
		)
	}
	return entry, err
}

func isValidReimbursementTransition(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case ReimbursementNotApplicable:
		return to == ReimbursementPending
	case ReimbursementPending:
		return to == ReimbursementReimbursed || to == ReimbursementNotApplicable
	case ReimbursementReimbursed:
		return false // reimbursed is terminal for audit integrity
	default:
		return false
	}
}

func (s *Service) Update(ctx context.Context, festSlug, entryID, userID string, req UpdateEntryRequest) (*Entry, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLUpdate)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetByID(ctx, fest.ID, entryID)
	if err != nil {
		return nil, err
	}

	updated := *existing
	if req.EntryType != nil {
		et := strings.ToLower(strings.TrimSpace(*req.EntryType))
		if !isValidEntryType(et) {
			return nil, ErrInvalidEntryType
		}
		updated.EntryType = et
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if len(t) < 2 || len(t) > 200 {
			return nil, ErrInvalidTitle
		}
		updated.Title = t
	}
	if req.Category != nil {
		c := strings.TrimSpace(*req.Category)
		if c == "" {
			c = "general"
		}
		updated.Category = c
	}
	if req.Description != nil {
		updated.Description = strings.TrimSpace(*req.Description)
	}
	if req.BudgetAmount != nil {
		if *req.BudgetAmount < 0 {
			return nil, ErrInvalidAmount
		}
		updated.BudgetAmount = req.BudgetAmount
	}
	if req.ActualAmount != nil {
		if *req.ActualAmount < 0 {
			return nil, ErrInvalidAmount
		}
		updated.ActualAmount = *req.ActualAmount
	}
	if req.ProofURL != nil {
		safeURL, err := utils.ValidateSafeURL(*req.ProofURL)
		if err != nil {
			return nil, err
		}
		if safeURL == "" {
			updated.ProofURL = nil
		} else {
			updated.ProofURL = &safeURL
		}
	}
	if req.IncurredByMemberID != nil {
		trimmed := strings.TrimSpace(*req.IncurredByMemberID)
		if trimmed == "" {
			updated.IncurredByMemberID = nil
		} else {
			updated.IncurredByMemberID = &trimmed
		}
	}
	if err := s.repo.ValidateLinksInFest(ctx, fest.ID, updated.IncurredByMemberID, updated.TaskID); err != nil {
		return nil, err
	}
	if req.IncurredAt != nil {
		updated.IncurredAt = req.IncurredAt.UTC()
	}
	if req.ReimbursementStatus != nil {
		rs := strings.ToLower(strings.TrimSpace(*req.ReimbursementStatus))
		if !isValidReimbursementStatus(rs) || !isValidReimbursementTransition(existing.ReimbursementStatus, rs) {
			return nil, ErrInvalidReimbursement
		}
		updated.ReimbursementStatus = rs
	}

	res, err := s.repo.Update(ctx, updated)
	if err == nil && (s.repo == nil || s.repo.auditor == nil) {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionPnLEntryUpdated, res.ID,
			fmt.Sprintf("Updated P&L entry %q (%.2f, reimbursement=%s)", res.Title, res.ActualAmount, res.ReimbursementStatus),
			map[string]any{"entry_type": res.EntryType, "actual_amount": res.ActualAmount, "reimbursement_status": res.ReimbursementStatus},
		)
	}
	return res, err
}

func (s *Service) ListPendingBudgetItems(ctx context.Context, festSlug, userID, sourceType string) ([]PendingBudgetItem, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPendingBudgetItems(ctx, fest.ID, sourceType)
}

func (s *Service) ReverseBudgetApproval(ctx context.Context, festSlug, entryID, userID, reason string) (*ReverseBudgetResult, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLDelete)
	if err != nil {
		return nil, err
	}
	res, err := s.repo.ReverseBudgetApprovalTx(ctx, fest.ID, entryID, userID, reason)
	if err != nil {
		return nil, err
	}
	if s.budgetReversedNotifier != nil {
		for _, n := range res.Notices {
			s.budgetReversedNotifier(ctx, fest, n, reason, userID)
		}
	}
	return res, nil
}

func (s *Service) Delete(ctx context.Context, festSlug, entryID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLDelete)
	if err != nil {
		return err
	}
	existing, err := s.repo.GetByID(ctx, fest.ID, entryID)
	if err != nil {
		return err
	}
	if existing.ReimbursementStatus == ReimbursementReimbursed {
		return ErrInvalidReimbursement
	}
	if err := s.repo.Delete(ctx, fest.ID, entryID); err != nil {
		return err
	}
	if s.repo == nil || s.repo.auditor == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionPnLEntryDeleted, entryID,
			fmt.Sprintf("Deleted P&L entry %s", entryID), nil,
		)
	}
	return nil
}

// SyncFromTask keeps the central P&L sheet synchronized whenever a task's budget or actual spend/income changes.
func (s *Service) SyncFromTask(
	ctx context.Context,
	festID, taskID, entryType, title string,
	budgetAmount *float64,
	actualAmount float64,
	proofURL *string,
	note, actorID string,
) error {
	safeProofURL, err := ValidateOptionalProofURL(proofURL)
	if err != nil {
		return err
	}
	return s.repo.UpsertTaskEntry(ctx, festID, taskID, entryType, title, budgetAmount, actualAmount, safeProofURL, note, actorID)
}

// CreateFromBudgetItem merges an approved task budget item directly into the central P&L sheet.
func (s *Service) CreateFromBudgetItem(
	ctx context.Context,
	festID, taskID, entryType, title string,
	amount float64,
	reason string,
	proofURL *string,
	actorID string,
) (string, error) {
	return s.MergeBudgetSource(ctx, BudgetMergeRequest{
		FestID:     festID,
		SourceType: BudgetSourceTask,
		SourceID:   taskID,
		EntryType:  entryType,
		Title:      title,
		Amount:     amount,
		Reason:     reason,
		ProofURL:   proofURL,
		ActorID:    actorID,
	})
}

// CreateFromBudgetItemTx merges an approved task budget item into fest_pnl_entries inside tx.
func (s *Service) CreateFromBudgetItemTx(
	ctx context.Context,
	tx pgx.Tx,
	festID, taskID, entryType, title string,
	amount float64,
	reason string,
	proofURL *string,
	actorID string,
) (string, error) {
	return s.MergeBudgetSourceTx(ctx, tx, BudgetMergeRequest{
		FestID:     festID,
		SourceType: BudgetSourceTask,
		SourceID:   taskID,
		EntryType:  entryType,
		Title:      title,
		Amount:     amount,
		Reason:     reason,
		ProofURL:   proofURL,
		ActorID:    actorID,
	})
}

// CreateFromHospitalityBudget merges an approved hospitality guest budget item into the central P&L sheet.
func (s *Service) CreateFromHospitalityBudget(
	ctx context.Context,
	festID, entryType, title string,
	amount float64,
	reason string,
	proofURL *string,
	actorID string,
) (string, error) {
	return s.MergeBudgetSource(ctx, BudgetMergeRequest{
		FestID:     festID,
		SourceType: BudgetSourceHospitality,
		EntryType:  entryType,
		Title:      title,
		Amount:     amount,
		Reason:     reason,
		ProofURL:   proofURL,
		ActorID:    actorID,
	})
}

// CreateFromHospitalityBudgetTx merges an approved hospitality guest budget item into fest_pnl_entries inside tx.
func (s *Service) CreateFromHospitalityBudgetTx(
	ctx context.Context,
	tx pgx.Tx,
	festID, entryType, title string,
	amount float64,
	reason string,
	proofURL *string,
	actorID string,
) (string, error) {
	return s.MergeBudgetSourceTx(ctx, tx, BudgetMergeRequest{
		FestID:     festID,
		SourceType: BudgetSourceHospitality,
		EntryType:  entryType,
		Title:      title,
		Amount:     amount,
		Reason:     reason,
		ProofURL:   proofURL,
		ActorID:    actorID,
	})
}
