package pnl

import (
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/pkg/utils"
)

func TestBudgetWorkflow_Validation(t *testing.T) {
	title, et, err := ValidateBudgetItemInput("  Stage Lighting  ", "", 1500.5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if title != "Stage Lighting" || et != EntryTypeExpense {
		t.Fatalf("unexpected normalized values: title=%q et=%q", title, et)
	}
	if _, _, err := ValidateBudgetItemInput("x", "expense", 10); !errors.Is(err, ErrInvalidTitle) {
		t.Fatalf("expected ErrInvalidTitle, got %v", err)
	}
	if _, _, err := ValidateBudgetItemInput("Valid", "bogus", 10); !errors.Is(err, ErrInvalidEntryType) {
		t.Fatalf("expected ErrInvalidEntryType, got %v", err)
	}
	if _, _, err := ValidateBudgetItemInput("Valid", "income", -5); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount, got %v", err)
	}
}

func TestBudgetWorkflow_InitialStatusAndTransitions(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	// Without fest.pnl.create -> pending_approval
	st, by, at, merge := ResolveInitialBudgetStatus(false, "u1", now)
	if st != BudgetStatusPendingApproval || by != nil || at != nil || merge {
		t.Fatalf("expected pending_approval without merge, got st=%s by=%v at=%v merge=%v", st, by, at, merge)
	}

	// Both with and without fest.pnl.create -> pending_approval (separation of duties prevents self-approval).
	st, by, at, merge = ResolveInitialBudgetStatus(true, "u1", now)
	if st != BudgetStatusPendingApproval || by != nil || at != nil || merge {
		t.Fatalf("expected pending_approval without merge under SoD even with fest.pnl.create, got st=%s by=%v at=%v merge=%v", st, by, at, merge)
	}

	// Approved items cannot be edited/deleted or re-reviewed.
	if err := CanEditOrDeleteBudgetItem(BudgetStatusApproved); !errors.Is(err, ErrBudgetAlreadyApproved) {
		t.Fatalf("expected ErrBudgetAlreadyApproved, got %v", err)
	}
	if _, _, _, _, _, err := TransitionBudgetReview(BudgetStatusApproved, BudgetStatusRejected, "no", "r1", now); !errors.Is(err, ErrBudgetAlreadyApproved) {
		t.Fatalf("expected ErrBudgetAlreadyApproved on review, got %v", err)
	}

	// Rejected items cannot be reviewed again directly.
	if _, _, _, _, _, err := TransitionBudgetReview(BudgetStatusRejected, BudgetStatusApproved, "", "r1", now); !errors.Is(err, ErrBudgetNotReviewable) {
		t.Fatalf("expected ErrBudgetNotReviewable, got %v", err)
	}

	// pending_approval -> needs_revision (no merge)
	next, revBy, _, comment, shouldMerge, err := TransitionBudgetReview(BudgetStatusPendingApproval, BudgetStatusNeedsRevision, " add invoice ", "r1", now)
	if err != nil || next != BudgetStatusNeedsRevision || *revBy != "r1" || comment == nil || *comment != "add invoice" || shouldMerge {
		t.Fatalf("unexpected needs_revision transition: next=%s err=%v merge=%v", next, err, shouldMerge)
	}

	// needs_revision -> approved (triggers merge)
	next, _, _, _, shouldMerge, err = TransitionBudgetReview(BudgetStatusNeedsRevision, BudgetStatusApproved, "", "r1", now)
	if err != nil || next != BudgetStatusApproved || !shouldMerge {
		t.Fatalf("expected approved + merge from needs_revision, got next=%s err=%v merge=%v", next, err, shouldMerge)
	}

	// AUD-049: separation-of-duties prevents creator from approving their own submission.
	creator := "u1"
	if err := CheckBudgetReviewSeparationOfDuties(&creator, "u1", BudgetStatusApproved); !errors.Is(err, ErrBudgetSelfApproval) {
		t.Fatalf("expected ErrBudgetSelfApproval for self-approval, got %v", err)
	}
	if err := CheckBudgetReviewSeparationOfDuties(&creator, "u2", BudgetStatusApproved); err != nil {
		t.Fatalf("expected different reviewer approval to succeed, got %v", err)
	}
	if err := CheckBudgetReviewSeparationOfDuties(&creator, "u1", BudgetStatusRejected); err != nil {
		t.Fatalf("expected creator rejection/withdrawal to succeed, got %v", err)
	}
}

func TestBudgetWorkflow_ProofURLValidation(t *testing.T) {
	if got, err := ValidateOptionalProofURL(nil); err != nil || got != nil {
		t.Fatalf("expected nil,nil for nil proof_url, got %v,%v", got, err)
	}
	empty := "   "
	if got, err := ValidateOptionalProofURL(&empty); err != nil || got != nil {
		t.Fatalf("expected nil,nil for whitespace proof_url, got %v,%v", got, err)
	}
	good := " https://example.com/receipt.pdf "
	got, err := ValidateOptionalProofURL(&good)
	if err != nil || got == nil || *got != "https://example.com/receipt.pdf" {
		t.Fatalf("expected trimmed safe URL, got %v,%v", got, err)
	}
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,<script>alert(1)</script>", "vbscript:msgbox(1)"} {
		b := bad
		if _, err := ValidateOptionalProofURL(&b); !errors.Is(err, utils.ErrInvalidURLScheme) {
			t.Fatalf("expected ErrInvalidURLScheme for %q, got %v", bad, err)
		}
	}
}
