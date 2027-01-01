package fests

import (
	"net/http"
	"testing"
)

func TestIsAllowedWhenArchived(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		// Read-only always allowed.
		{http.MethodGet, "/api/v3/fests/hackx/events", true},
		{http.MethodGet, "/api/v3/fests/hackx/pnl", true},
		// Creating a new fest is not scoped to an archived fest.
		{http.MethodPost, "/api/v3/fests/", true},
		// Deleting an archived fest is allowed; PATCH metadata/preferences is FROZEN.
		{http.MethodDelete, "/api/v3/fests/hackx", true},
		{http.MethodPatch, "/api/v3/fests/hackx", false},
		// Strictly only post-event respondent submission routes stay open.
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/fill-link", true},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/responses/confirm", true},
		// Form management / member-import / response-editing mutations are FROZEN when archived.
		{http.MethodPost, "/api/v3/fests/hackx/forms", false},
		{http.MethodPatch, "/api/v3/fests/hackx/forms/abc", false},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/sync-responses", false},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/responses/import-members", false},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/responses/import-event", false},
		{http.MethodPatch, "/api/v3/fests/hackx/forms/abc/responses/r1", false},
		// All other mutations are FROZEN when archived.
		{http.MethodPost, "/api/v3/fests/hackx/events", false},
		{http.MethodPatch, "/api/v3/fests/hackx/events/ev1", false},
		{http.MethodPost, "/api/v3/fests/hackx/members", false},
		{http.MethodPost, "/api/v3/fests/hackx/tasks", false},
		{http.MethodPost, "/api/v3/fests/hackx/pnl", false},
		{http.MethodPost, "/api/v3/fests/hackx/departments", false},
		{http.MethodPost, "/api/v3/fests/hackx/announcements", false},
		{http.MethodPost, "/api/v3/fests/hackx/chat/channels/ch1/messages", false},
	}

	cfg := ArchivedFreezeConfig{
		FestPathPrefix: "/api/v3/fests/",
		AllowedRoutes: []ArchivedAllowedRoute{
			{Method: http.MethodPost, Pattern: "/forms/*/fill-link"},
			{Method: http.MethodPost, Pattern: "/forms/*/responses/confirm"},
		},
	}

	for _, tc := range cases {
		if got := isAllowedWhenArchived(tc.method, tc.path, cfg); got != tc.want {
			t.Errorf("isAllowedWhenArchived(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}

	// Verify API version prefix and exemptions are genuinely driven by config.
	v4Cfg := ArchivedFreezeConfig{
		FestPathPrefix: "/api/v4/fests/",
		AllowedRoutes: []ArchivedAllowedRoute{
			{Method: http.MethodPost, Pattern: "/feedback/*"},
		},
	}
	if !isAllowedWhenArchived(http.MethodPost, "/api/v4/fests/hackx/feedback/123", v4Cfg) {
		t.Error("expected configured POST /feedback/* route on /api/v4/fests/ to be allowed")
	}
	if isAllowedWhenArchived(http.MethodDelete, "/api/v4/fests/hackx/feedback/123", v4Cfg) {
		t.Error("expected DELETE /feedback/* NOT to be allowed when only POST is exempted")
	}
	if isAllowedWhenArchived(http.MethodPost, "/api/v4/fests/hackx/forms/abc/fill-link", v4Cfg) {
		t.Error("expected /forms NOT to be allowed when omitted from AllowedRoutes")
	}
}

func TestCanViewFest_VisibilityByStatus(t *testing.T) {
	owner := &MemberAccess{IsOwner: true}
	festOrg := &MemberAccess{IsOrganiser: true, Permissions: map[string]bool{PermFestEventsUpdate: true}}
	volunteer := &MemberAccess{IsOrganiser: true, Permissions: map[string]bool{PermFestRead: true}}
	participant := &MemberAccess{IsOrganiser: false}

	draft := &Fest{Status: StatusDraft}
	active := &Fest{Status: StatusActive}
	archived := &Fest{Status: StatusArchived}

	// Draft: volunteers and up can view; participants cannot.
	if !CanViewFest(draft, owner) || !CanViewFest(draft, festOrg) || !CanViewFest(draft, volunteer) {
		t.Fatal("expected owner, fest organiser, and volunteer to view draft fest")
	}
	if CanViewFest(draft, participant) {
		t.Fatal("expected participant NOT to view draft fest")
	}

	// Active/published: everyone added to the fest can view.
	if !CanViewFest(active, owner) || !CanViewFest(active, festOrg) || !CanViewFest(active, volunteer) || !CanViewFest(active, participant) {
		t.Fatal("expected all fest members to view active fest")
	}

	// Archived: strictly fest-level organisers and up.
	if !CanViewFest(archived, owner) || !CanViewFest(archived, festOrg) {
		t.Fatal("expected owner and fest organiser to view archived fest")
	}
	if CanViewFest(archived, volunteer) || CanViewFest(archived, participant) {
		t.Fatal("expected volunteer and participant NOT to view archived fest")
	}
}

func TestFilterAnnouncementsByRoleIDs(t *testing.T) {
	items := []Announcement{
		{ID: "all", TargetRoleIDs: []string{}},
		{ID: "org-only", TargetRoleIDs: []string{"role-org"}},
		{ID: "part-and-vol", TargetRoleIDs: []string{"role-part", "role-vol"}},
	}

	got := filterAnnouncementsByRoleIDs(items, map[string]struct{}{"role-part": {}})
	if len(got) != 2 || got[0].ID != "all" || got[1].ID != "part-and-vol" {
		t.Fatalf("AUD-011: unexpected filtered announcements for participant: %+v", got)
	}
}
