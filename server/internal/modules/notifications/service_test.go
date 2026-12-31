package notifications

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestService_EmptyUserIDNoOp(t *testing.T) {
	svc := NewService(nil, nil, nil)
	ctx := context.Background()

	if n, err := svc.Send(ctx, "", nil, TypeChatMention, "t", "b", nil); err != nil || n != nil {
		t.Fatalf("Send with empty userID = (%v, %v), want (nil, nil)", n, err)
	}
	if n, err := svc.SendTaskAssigned(ctx, "", "fest-1", TaskAssignedMetadata{}); err != nil || n != nil {
		t.Fatalf("SendTaskAssigned with empty userID = (%v, %v), want (nil, nil)", n, err)
	}
	if n, err := svc.SendTaskDeadlineReminder(ctx, "", "fest-1", TaskDeadlineReminderMetadata{Deadline: time.Now()}); err != nil || n != nil {
		t.Fatalf("SendTaskDeadlineReminder with empty userID = (%v, %v), want (nil, nil)", n, err)
	}
	if n, err := svc.SendTaskCommentMention(ctx, "", "fest-1", TaskCommentMentionMetadata{}); err != nil || n != nil {
		t.Fatalf("SendTaskCommentMention with empty userID = (%v, %v), want (nil, nil)", n, err)
	}
	if n, err := svc.SendChatMention(ctx, "", "fest-1", ChatMentionMetadata{}); err != nil || n != nil {
		t.Fatalf("SendChatMention with empty userID = (%v, %v), want (nil, nil)", n, err)
	}
}

func TestHandler_RejectsUnauthenticatedRequests(t *testing.T) {
	h := NewHandler(NewService(nil, nil, nil))

	cases := []struct {
		name    string
		method  string
		path    string
		body    string
		handler http.HandlerFunc
	}{
		{"list", http.MethodGet, "/notifications", "", h.HandleList},
		{"mark read", http.MethodPatch, "/notifications/123/read", "", h.HandleMarkRead},
		{"mark all read", http.MethodPost, "/notifications/read-all", "", h.HandleMarkAllRead},
		{"get prefs", http.MethodGet, "/notifications/preferences", "", h.HandleGetPreferences},
		{"update prefs", http.MethodPut, "/notifications/preferences", `{}`, h.HandleUpdatePreferences},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			rr := httptest.NewRecorder()
			tc.handler(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rr.Code)
			}
		})
	}
}
