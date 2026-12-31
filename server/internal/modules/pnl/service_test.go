package pnl

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestValidationHelpers(t *testing.T) {
	if !isValidEntryType(EntryTypeIncome) || !isValidEntryType(EntryTypeExpense) {
		t.Fatal("expected income and expense to be valid entry types")
	}
	if isValidEntryType("transfer") || isValidEntryType("") {
		t.Fatal("expected transfer and empty string to be invalid entry types")
	}

	for _, valid := range []string{ReimbursementNotApplicable, ReimbursementPending, ReimbursementReimbursed} {
		if !isValidReimbursementStatus(valid) {
			t.Fatalf("expected %q to be valid reimbursement status", valid)
		}
	}
	if isValidReimbursementStatus("approved") || isValidReimbursementStatus("") {
		t.Fatal("expected invalid reimbursement status to return false")
	}
}

func TestWriteError_StatusMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{fests.ErrFestNotFound, http.StatusNotFound},
		{ErrEntryNotFound, http.StatusNotFound},
		{fests.ErrForbidden, http.StatusForbidden},
		{ErrInvalidEntryType, http.StatusBadRequest},
		{ErrInvalidTitle, http.StatusBadRequest},
		{ErrInvalidAmount, http.StatusBadRequest},
		{ErrInvalidReimbursement, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rr := httptest.NewRecorder()
		writeError(rr, tc.err)
		if rr.Code != tc.want {
			t.Fatalf("writeError(%v) status = %d, want %d", tc.err, rr.Code, tc.want)
		}
	}
}

func TestHandler_RejectsUnauthenticatedRequests(t *testing.T) {
	h := NewHandler(NewService(nil, nil))
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"list", h.HandleList},
		{"summary", h.HandleSummary},
		{"get", h.HandleGet},
		{"create", h.HandleCreate},
		{"update", h.HandleUpdate},
		{"delete", h.HandleDelete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/fests/demo/pnl", nil)
			rr := httptest.NewRecorder()
			tc.handler(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rr.Code)
			}
		})
	}
}
