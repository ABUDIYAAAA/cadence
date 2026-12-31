package departments

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestValidateDepartmentName(t *testing.T) {
	got, err := validateDepartmentName("  Tech & Infra  ")
	if err != nil || got != "Tech & Infra" {
		t.Fatalf("got (%q, %v), want (Tech & Infra, nil)", got, err)
	}
	if _, err := validateDepartmentName("A"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("expected ErrInvalidName for 1 char, got %v", err)
	}
	if _, err := validateDepartmentName(strings.Repeat("x", 81)); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("expected ErrInvalidName for 81 chars, got %v", err)
	}
}

func TestWriteError_StatusMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{fests.ErrFestNotFound, http.StatusNotFound},
		{ErrDepartmentNotFound, http.StatusNotFound},
		{fests.ErrForbidden, http.StatusForbidden},
		{ErrSlugTaken, http.StatusConflict},
		{ErrInvalidName, http.StatusBadRequest},
		{ErrInvalidMember, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rr := httptest.NewRecorder()
		writeError(rr, tc.err)
		if rr.Code != tc.want {
			t.Fatalf("writeError(%v) = %d, want %d", tc.err, rr.Code, tc.want)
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
		{"analytics", h.HandleAnalytics},
		{"get", h.HandleGet},
		{"create", h.HandleCreate},
		{"update", h.HandleUpdate},
		{"delete", h.HandleDelete},
		{"upsert member", h.HandleUpsertMember},
		{"update head", h.HandleUpdateMemberHead},
		{"remove member", h.HandleRemoveMember},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/fests/demo/departments", nil)
			rr := httptest.NewRecorder()
			tc.handler(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rr.Code)
			}
		})
	}
}
