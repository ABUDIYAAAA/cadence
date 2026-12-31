package tasks

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestValidateBudgetEntryType(t *testing.T) {
	if got, err := validateBudgetEntryType(""); err != nil || got != BudgetTypeExpense {
		t.Fatalf("empty = (%q, %v), want (expense, nil)", got, err)
	}
	if got, err := validateBudgetEntryType(" INCOME "); err != nil || got != BudgetTypeIncome {
		t.Fatalf("income = (%q, %v), want (income, nil)", got, err)
	}
	if _, err := validateBudgetEntryType("grant"); !errors.Is(err, ErrInvalidBudgetEntryType) {
		t.Fatalf("expected ErrInvalidBudgetEntryType, got %v", err)
	}
}

func TestWriteBudgetErr_StatusMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{ErrBudgetItemNotFound, http.StatusNotFound},
		{fests.ErrForbidden, http.StatusForbidden},
		{ErrBudgetAlreadyApproved, http.StatusConflict},
		{ErrInvalidBudgetAmount, http.StatusBadRequest},
		{ErrInvalidBudgetTitle, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rr := httptest.NewRecorder()
		writeBudgetErr(rr, tc.err)
		if rr.Code != tc.want {
			t.Fatalf("writeBudgetErr(%v) = %d, want %d", tc.err, rr.Code, tc.want)
		}
	}
}

func TestBudgetItemHandlers_RejectUnauthenticated(t *testing.T) {
	h := NewHandler(NewService(nil, nil))
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"list pending", h.HandleListPendingBudgetItems},
		{"list task items", h.HandleListTaskBudgetItems},
		{"create", h.HandleCreateBudgetItem},
		{"update", h.HandleUpdateBudgetItem},
		{"delete", h.HandleDeleteBudgetItem},
		{"approve", h.HandleApproveBudgetItem},
		{"review", h.HandleReviewBudgetItem},
		{"reject", h.HandleRejectBudgetItem},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/fests/demo/tasks/123/budget-items", nil)
			rr := httptest.NewRecorder()
			tc.handler(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rr.Code)
			}
		})
	}
}
