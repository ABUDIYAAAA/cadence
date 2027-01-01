package hospitality

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidators(t *testing.T) {
	if !isValidGuestStatus(GuestStatusExpected) || !isValidGuestStatus(GuestStatusArrived) || !isValidGuestStatus(GuestStatusDeparted) || !isValidGuestStatus(GuestStatusCancelled) {
		t.Fatalf("expected valid guest statuses")
	}
	if isValidGuestStatus("unknown") {
		t.Fatalf("expected invalid guest status to fail")
	}
	if !isValidTimelineStatus(TimelineStatusPlanned) || !isValidTimelineStatus(TimelineStatusCompleted) {
		t.Fatalf("expected valid timeline statuses")
	}
	if isValidTimelineStatus("done") {
		t.Fatalf("expected invalid timeline status to fail")
	}
}

func TestHandlersRequireAuth(t *testing.T) {
	h := NewHandler(nil)
	checks := []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"ListGuests", h.HandleListGuests},
		{"GetGuest", h.HandleGetGuest},
		{"CreateGuest", h.HandleCreateGuest},
		{"UpdateGuest", h.HandleUpdateGuest},
		{"DeleteGuest", h.HandleDeleteGuest},
		{"AssignPOC", h.HandleAssignPOC},
		{"UpdatePOC", h.HandleUpdatePOC},
		{"RemovePOC", h.HandleRemovePOC},
		{"ListTimeline", h.HandleListTimeline},
		{"CreateTimelineItem", h.HandleCreateTimelineItem},
		{"UpdateTimelineItem", h.HandleUpdateTimelineItem},
		{"DeleteTimelineItem", h.HandleDeleteTimelineItem},
		{"ListGuestBudgetItems", h.HandleListGuestBudgetItems},
		{"ListPendingBudgetItems", h.HandleListPendingBudgetItems},
		{"CreateBudgetItem", h.HandleCreateBudgetItem},
		{"UpdateBudgetItem", h.HandleUpdateBudgetItem},
		{"DeleteBudgetItem", h.HandleDeleteBudgetItem},
		{"ApproveBudgetItem", h.HandleApproveBudgetItem},
		{"RequestRevisionBudgetItem", h.HandleRequestRevisionBudgetItem},
		{"RejectBudgetItem", h.HandleRejectBudgetItem},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			rec := httptest.NewRecorder()
			tc.fn(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", rec.Code)
			}
		})
	}
}
