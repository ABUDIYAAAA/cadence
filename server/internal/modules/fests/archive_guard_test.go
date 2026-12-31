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
		// Restoring an archived fest back to draft (PATCH /fests/{slug}).
		{http.MethodPatch, "/api/v3/fests/hackx", true},
		// Post-event feedback forms stay open.
		{http.MethodPost, "/api/v3/fests/hackx/forms", true},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/fill-link", true},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/responses/confirm", true},
		{http.MethodPost, "/api/v3/fests/hackx/forms/abc/sync-responses", true},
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

	for _, tc := range cases {
		if got := isAllowedWhenArchived(tc.method, tc.path); got != tc.want {
			t.Errorf("isAllowedWhenArchived(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
