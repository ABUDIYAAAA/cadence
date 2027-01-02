package notifications

import (
	"encoding/json"
	"errors"
	"time"
)

// NotificationType enumerates all strongly-typed notification events in Cadence.
type NotificationType string

const (
	TypeTaskAssigned         NotificationType = "task.assigned"
	TypeTaskUnassigned       NotificationType = "task.unassigned"
	TypeTaskDeadlineReminder NotificationType = "task.deadline_reminder"
	TypeTaskCommentMention   NotificationType = "task.comment_mention"
	TypeChatMention          NotificationType = "chat.mention"
	TypeEventAnnouncement       NotificationType = "event.announcement"
	TypeEventRegistrationStatus NotificationType = "event.registration_status"
	TypeEventAccessGranted      NotificationType = "event.access_granted"
	TypeFestAnnouncement        NotificationType = "fest.announcement"
	TypeApprovalRequested           NotificationType = "approval.requested"
	TypeBudgetItemReviewed          NotificationType = "budget.reviewed"
	TypeJudgingPanelsReleased       NotificationType = "judging.panels_released"
	TypeJudgingLeaderboardReleased  NotificationType = "judging.leaderboard_released"
	TypeJudgingSubmissionFormOpen   NotificationType = "judging.submission_form_released"
	TypeJudgingPanelAssigned        NotificationType = "judging.panel_assigned"
	TypeJudgingScoresUnlocked       NotificationType = "judging.scores_unlocked"
	TypeCanvasFlowAlert             NotificationType = "canvasflow.alert"
)

var (
	ErrNotificationNotFound = errors.New("notification not found")
)

// TaskAssignedMetadata is the strongly-typed payload for TypeTaskAssigned.
type TaskAssignedMetadata struct {
	TaskID     string     `json:"task_id"`
	TaskTitle  string     `json:"task_title"`
	FestSlug   string     `json:"fest_slug"`
	FestName   string     `json:"fest_name,omitempty"`
	Priority   string     `json:"priority,omitempty"`
	Deadline   *time.Time `json:"deadline,omitempty"`
	AssignedBy string     `json:"assigned_by,omitempty"`
}

// TaskUnassignedMetadata is the strongly-typed payload for TypeTaskUnassigned.
type TaskUnassignedMetadata struct {
	TaskID    string `json:"task_id"`
	TaskTitle string `json:"task_title"`
	FestSlug  string `json:"fest_slug"`
	FestName  string `json:"fest_name,omitempty"`
	RemovedBy string `json:"removed_by,omitempty"`
}

// TaskDeadlineReminderMetadata is the strongly-typed payload for TypeTaskDeadlineReminder.
type TaskDeadlineReminderMetadata struct {
	TaskID    string    `json:"task_id"`
	TaskTitle string    `json:"task_title"`
	FestSlug  string    `json:"fest_slug"`
	FestName  string    `json:"fest_name,omitempty"`
	Deadline  time.Time `json:"deadline"`
}

// TaskCommentMentionMetadata is the strongly-typed payload for TypeTaskCommentMention.
type TaskCommentMentionMetadata struct {
	TaskID     string `json:"task_id"`
	TaskTitle  string `json:"task_title"`
	CommentID  string `json:"comment_id"`
	FestSlug   string `json:"fest_slug"`
	FestName   string `json:"fest_name,omitempty"`
	AuthorID   string `json:"author_id"`
	AuthorName string `json:"author_name,omitempty"`
	Snippet    string `json:"snippet,omitempty"`
}

// ChatMentionMetadata is the strongly-typed payload for TypeChatMention.
type ChatMentionMetadata struct {
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	MessageID   string `json:"message_id"`
	FestSlug    string `json:"fest_slug"`
	FestName    string `json:"fest_name,omitempty"`
	AuthorID    string `json:"author_id"`
	AuthorName  string `json:"author_name,omitempty"`
	MentionKind string `json:"mention_kind"` // "user" | "role" | "everyone"
	Snippet     string `json:"snippet,omitempty"`
}

// EventAnnouncementMetadata is the strongly-typed payload for TypeEventAnnouncement.
type EventAnnouncementMetadata struct {
	AnnouncementID string `json:"announcement_id"`
	EventID        string `json:"event_id"`
	EventSlug      string `json:"event_slug"`
	EventName      string `json:"event_name"`
	FestSlug       string `json:"fest_slug"`
	FestName       string `json:"fest_name,omitempty"`
	Category       string `json:"category"`
	Title          string `json:"title"`
}

// EventRegistrationStatusMetadata is the strongly-typed payload for TypeEventRegistrationStatus.
type EventRegistrationStatusMetadata struct {
	RegistrationID string `json:"registration_id"`
	EventID        string `json:"event_id"`
	EventSlug      string `json:"event_slug"`
	EventName      string `json:"event_name"`
	FestSlug       string `json:"fest_slug"`
	FestName       string `json:"fest_name,omitempty"`
	TeamID         string `json:"team_id,omitempty"`
	TeamName       string `json:"team_name,omitempty"`
	Status         string `json:"status"` // "approved" | "waitlisted" | "rejected" | "promoted"
	Reason         string `json:"reason,omitempty"`
}

// EventAccessGrantedMetadata is the strongly-typed payload for TypeEventAccessGranted.
type EventAccessGrantedMetadata struct {
	EventID    string `json:"event_id"`
	EventSlug  string `json:"event_slug"`
	EventName  string `json:"event_name"`
	FestSlug   string `json:"fest_slug"`
	FestName   string `json:"fest_name,omitempty"`
	Visibility string `json:"visibility,omitempty"`
}

// FestAnnouncementMetadata is the strongly-typed payload for TypeFestAnnouncement.
type FestAnnouncementMetadata struct {
	AnnouncementID string `json:"announcement_id"`
	FestSlug       string `json:"fest_slug"`
	FestName       string `json:"fest_name,omitempty"`
	Category       string `json:"category"`
	Title          string `json:"title"`
}

// ApprovalRequestedMetadata is the strongly-typed payload for TypeApprovalRequested.
type ApprovalRequestedMetadata struct {
	Kind        string  `json:"kind"` // "event_publish" | "event_announcement" | "fest_announcement" | "budget_item"
	EntityID    string  `json:"entity_id"`
	Title       string  `json:"title"`
	FestSlug    string  `json:"fest_slug"`
	FestName    string  `json:"fest_name,omitempty"`
	EventSlug   string  `json:"event_slug,omitempty"`
	EventName   string  `json:"event_name,omitempty"`
	TaskID      string  `json:"task_id,omitempty"`
	Amount      float64 `json:"amount,omitempty"`
	RequestedBy string  `json:"requested_by,omitempty"`
}

// BudgetItemReviewedMetadata is the strongly-typed payload for TypeBudgetItemReviewed.
type BudgetItemReviewedMetadata struct {
	Kind       string  `json:"kind"` // "budget_item" | "hospitality_budget_item"
	EntityID   string  `json:"entity_id"`
	ParentID   string  `json:"parent_id,omitempty"` // task_id or guest_id
	Title      string  `json:"title"`
	FestSlug   string  `json:"fest_slug"`
	FestName   string  `json:"fest_name,omitempty"`
	Amount     float64 `json:"amount,omitempty"`
	Status     string  `json:"status"` // "approved" | "rejected" | "needs_revision"
	Comment    string  `json:"comment,omitempty"`
	ReviewedBy string  `json:"reviewed_by,omitempty"`
}

// CanvasFlowAlertMetadata is the strongly-typed payload for TypeCanvasFlowAlert.
type CanvasFlowAlertMetadata struct {
	Kind         string `json:"kind"` // "needs_reconnect" | "sync_failed" | "auto_registered"
	FestSlug     string `json:"fest_slug,omitempty"`
	FestName     string `json:"fest_name,omitempty"`
	FormID       string `json:"form_id,omitempty"`
	FormTitle    string `json:"form_title,omitempty"`
	EventID      string `json:"event_id,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	Message      string `json:"message,omitempty"`
}

// JudgingReleaseMetadata is the strongly-typed payload for judging release notifications
// (panels/lineup released, leaderboard released, submission form released).
type JudgingReleaseMetadata struct {
	FestSlug   string     `json:"fest_slug"`
	FestName   string     `json:"fest_name,omitempty"`
	EventID    string     `json:"event_id"`
	EventSlug  string     `json:"event_slug"`
	EventName  string     `json:"event_name"`
	RoundID    string     `json:"round_id"`
	RoundName  string     `json:"round_name"`
	TrackID    string     `json:"track_id,omitempty"`
	TrackName  string     `json:"track_name,omitempty"`
	PanelName  string     `json:"panel_name,omitempty"`
	Venue      string     `json:"venue,omitempty"`
	ETA        *time.Time `json:"eta,omitempty"`
	FormID     string     `json:"form_id,omitempty"`
	Role       string     `json:"role,omitempty"` // "participant" | "judge"
}

type Notification struct {
	ID        string           `json:"id"`
	UserID    string           `json:"user_id"`
	FestID    *string          `json:"fest_id,omitempty"`
	Type      NotificationType `json:"type"`
	Title     string           `json:"title"`
	Body      string           `json:"body"`
	Metadata  json.RawMessage  `json:"metadata"`
	ReadAt    *time.Time       `json:"read_at,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
}

type Preferences struct {
	UserID                         string    `json:"-"`
	TaskAssignedEnabled            bool      `json:"task_assigned_enabled"`
	TaskDeadlineReminderEnabled    bool      `json:"task_deadline_reminder_enabled"`
	TaskUnassignedEnabled          bool      `json:"task_unassigned_enabled"`
	TaskCommentMentionEnabled      bool      `json:"task_comment_mention_enabled"`
	ChatMentionEnabled             bool      `json:"chat_mention_enabled"`
	EventAnnouncementEnabled       bool      `json:"event_announcement_enabled"`
	EventRegistrationStatusEnabled bool      `json:"event_registration_status_enabled"`
	EventAccessGrantedEnabled      bool      `json:"event_access_granted_enabled"`
	FestAnnouncementEnabled        bool      `json:"fest_announcement_enabled"`
	ApprovalRequestedEnabled       bool      `json:"approval_requested_enabled"`
	BudgetReviewedEnabled          bool      `json:"budget_reviewed_enabled"`
	JudgingEnabled                 bool      `json:"judging_enabled"`
	CanvasFlowAlertEnabled         bool      `json:"canvasflow_alert_enabled"`
	UpdatedAt                      time.Time `json:"updated_at"`
}

// IsEnabled reports whether the user allows receiving notifications of type t.
func (p *Preferences) IsEnabled(t NotificationType) bool {
	if p == nil {
		return true
	}
	switch t {
	case TypeTaskAssigned:
		return p.TaskAssignedEnabled
	case TypeTaskDeadlineReminder:
		return p.TaskDeadlineReminderEnabled
	case TypeTaskUnassigned:
		return p.TaskUnassignedEnabled
	case TypeTaskCommentMention:
		return p.TaskCommentMentionEnabled
	case TypeChatMention:
		return p.ChatMentionEnabled
	case TypeEventAnnouncement:
		return p.EventAnnouncementEnabled
	case TypeEventRegistrationStatus:
		return p.EventRegistrationStatusEnabled
	case TypeEventAccessGranted:
		return p.EventAccessGrantedEnabled
	case TypeFestAnnouncement:
		return p.FestAnnouncementEnabled
	case TypeApprovalRequested:
		return p.ApprovalRequestedEnabled
	case TypeBudgetItemReviewed:
		return p.BudgetReviewedEnabled
	case TypeJudgingPanelsReleased, TypeJudgingLeaderboardReleased, TypeJudgingSubmissionFormOpen,
		TypeJudgingPanelAssigned, TypeJudgingScoresUnlocked:
		return p.JudgingEnabled
	case TypeCanvasFlowAlert:
		return p.CanvasFlowAlertEnabled
	default:
		return true
	}
}

type UpdatePreferencesRequest struct {
	TaskAssignedEnabled            *bool `json:"task_assigned_enabled,omitempty"`
	TaskDeadlineReminderEnabled    *bool `json:"task_deadline_reminder_enabled,omitempty"`
	TaskUnassignedEnabled          *bool `json:"task_unassigned_enabled,omitempty"`
	TaskCommentMentionEnabled      *bool `json:"task_comment_mention_enabled,omitempty"`
	ChatMentionEnabled             *bool `json:"chat_mention_enabled,omitempty"`
	EventAnnouncementEnabled       *bool `json:"event_announcement_enabled,omitempty"`
	EventRegistrationStatusEnabled *bool `json:"event_registration_status_enabled,omitempty"`
	EventAccessGrantedEnabled      *bool `json:"event_access_granted_enabled,omitempty"`
	FestAnnouncementEnabled        *bool `json:"fest_announcement_enabled,omitempty"`
	ApprovalRequestedEnabled       *bool `json:"approval_requested_enabled,omitempty"`
	BudgetReviewedEnabled          *bool `json:"budget_reviewed_enabled,omitempty"`
	JudgingEnabled                 *bool `json:"judging_enabled,omitempty"`
	CanvasFlowAlertEnabled         *bool `json:"canvasflow_alert_enabled,omitempty"`
}

type NotificationsListResponse struct {
	Notifications []Notification `json:"notifications"`
	UnreadCount   int            `json:"unread_count"`
	Limit         int            `json:"limit"`
	Offset        int            `json:"offset"`
}

// RealtimeNotificationEvent is wrapped inside realtime.Envelope{Type: "event"} for user:<id>.
type RealtimeNotificationEvent struct {
	Event        string       `json:"event"`
	Notification Notification `json:"notification"`
}
