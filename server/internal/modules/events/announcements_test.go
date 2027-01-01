package events

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"devclubxnst.com/cadence/pkg/utils"
)

func TestAnnouncementValidationAndNormalization(t *testing.T) {
	cat, err := validateAnnouncementCategory("")
	if err != nil || cat != "general" {
		t.Fatalf("empty category = (%q, %v), want (general, nil)", cat, err)
	}
	cat, err = validateAnnouncementCategory("  Problem_Statement ")
	if err != nil || cat != "problem_statement" {
		t.Fatalf("category = (%q, %v), want (problem_statement, nil)", cat, err)
	}
	if _, err := validateAnnouncementCategory("invalid_cat"); !errors.Is(err, ErrInvalidAnnouncementCat) {
		t.Fatalf("expected ErrInvalidAnnouncementCat, got %v", err)
	}

	atts, err := normalizeAnnouncementAttachments([]AnnouncementAttachment{
		{Label: "", URL: "  https://example.com/ps.pdf  "},
		{Label: "Rules", URL: "https://example.com/rules"},
		{Label: "Empty", URL: "   "},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(atts) != 2 {
		t.Fatalf("len(atts) = %d, want 2", len(atts))
	}
	if atts[0].Label != "https://example.com/ps.pdf" {
		t.Fatalf("expected blank label to fall back to URL, got %q", atts[0].Label)
	}
	if _, err := normalizeAnnouncementAttachments([]AnnouncementAttachment{{Label: "XSS", URL: "javascript:alert(1)"}}); !errors.Is(err, utils.ErrInvalidURLScheme) {
		t.Fatalf("expected ErrInvalidURLScheme for javascript: URL, got %v", err)
	}
}

func TestAnnouncementHandlers_RejectUnauthenticated(t *testing.T) {
	h := NewHandler(NewService(nil, nil, nil))
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"list pending", h.HandleListPendingAnnouncements},
		{"list event", h.HandleListEventAnnouncements},
		{"create", h.HandleCreateAnnouncement},
		{"update", h.HandleUpdateAnnouncement},
		{"delete", h.HandleDeleteAnnouncement},
		{"approve", h.HandleApproveAnnouncement},
		{"reject", h.HandleRejectAnnouncement},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/fests/demo/events/hack/announcements", nil)
			rr := httptest.NewRecorder()
			tc.handler(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rr.Code)
			}
		})
	}
}
