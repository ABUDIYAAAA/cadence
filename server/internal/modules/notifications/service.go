package notifications

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/realtime"
)

// Publisher is the minimal realtime seam used to push live notifications to a user's topic.
type Publisher interface {
	Publish(ctx context.Context, topic string, env realtime.Envelope) error
}

// MemberChecker verifies whether userID is still an active member of festID at delivery time.
type MemberChecker func(ctx context.Context, festID, userID string) (bool, error)

type Service struct {
	repo          *Repository
	publisher     Publisher
	outbox        *outbox.Writer
	memberChecker MemberChecker
	logger        *slog.Logger
}

func (s *Service) WithMemberChecker(fn MemberChecker) *Service {
	s.memberChecker = fn
	return s
}

func NewService(repo *Repository, publisher Publisher, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		repo:      repo,
		publisher: publisher,
		logger:    logger.With(slog.String("component", "notifications")),
	}
}

// Send persists a typed notification in Postgres and pushes it live over WebSockets to user:<userID>.
func (s *Service) Send(
	ctx context.Context,
	userID string,
	festID *string,
	notifType NotificationType,
	title, body string,
	meta any,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}

	var rawMeta json.RawMessage
	if meta != nil {
		if pre, ok := meta.(json.RawMessage); ok {
			rawMeta = pre
		} else {
			b, err := json.Marshal(meta)
			if err != nil {
				return nil, fmt.Errorf("marshal notification metadata: %w", err)
			}
			rawMeta = b
		}
	}

	n, err := s.repo.Create(ctx, userID, festID, notifType, title, body, rawMeta)
	if err != nil {
		return nil, err
	}

	if s.publisher != nil {
		env, envErr := realtime.NewEnvelope(
			realtime.MsgEvent,
			realtime.UserTopic(userID),
			RealtimeNotificationEvent{
				Event:        "notification.created",
				Notification: *n,
			},
		)
		if envErr == nil {
			if pubErr := s.publisher.Publish(ctx, realtime.UserTopic(userID), env); pubErr != nil {
				s.logger.Warn("notification live WS publish failed",
					slog.String("user_id", userID),
					slog.String("notification_type", string(notifType)),
					slog.Any("error", pubErr),
				)
			}
		}
	}
	return n, nil
}

// SendTaskAssigned sends a strongly-typed "You have been assigned this task" notification
// if the user has task_assigned_enabled set to true.
func (s *Service) SendTaskAssigned(
	ctx context.Context,
	userID, festID string,
	meta TaskAssignedMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	prefs, err := s.repo.GetPreferences(ctx, userID)
	if err == nil && !prefs.TaskAssignedEnabled {
		return nil, nil
	}

	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := "New task assigned"
	body := fmt.Sprintf("You have been assigned \"%s\"", meta.TaskTitle)
	if meta.FestName != "" {
		body = fmt.Sprintf("You have been assigned \"%s\" in %s", meta.TaskTitle, meta.FestName)
	}
	return s.Send(ctx, userID, fID, TypeTaskAssigned, title, body, meta)
}

// SendTaskDeadlineReminder sends a strongly-typed 24-hour deadline reminder notification.
func (s *Service) SendTaskDeadlineReminder(
	ctx context.Context,
	userID, festID string,
	meta TaskDeadlineReminderMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	if s.repo != nil {
		if prefs, err := s.repo.GetPreferences(ctx, userID); err == nil && prefs != nil && !prefs.TaskDeadlineReminderEnabled {
			return nil, nil
		}
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := "Task due within 24 hours"
	body := fmt.Sprintf("\"%s\" is due on %s", meta.TaskTitle, meta.Deadline.UTC().Format("Jan 2, 15:04 UTC"))
	return s.Send(ctx, userID, fID, TypeTaskDeadlineReminder, title, body, meta)
}

// SendTaskCommentMention sends a strongly-typed notification when a user is tagged in a task comment.
func (s *Service) SendTaskCommentMention(
	ctx context.Context,
	userID, festID string,
	meta TaskCommentMentionMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := "You were mentioned in a comment"
	author := meta.AuthorName
	if author == "" {
		author = "A teammate"
	}
	body := fmt.Sprintf("%s mentioned you on \"%s\"", author, meta.TaskTitle)
	return s.Send(ctx, userID, fID, TypeTaskCommentMention, title, body, meta)
}

// SendChatMention sends a strongly-typed notification for @user, @role, or @everyone chat mentions.
func (s *Service) SendChatMention(
	ctx context.Context,
	userID, festID string,
	meta ChatMentionMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	author := meta.AuthorName
	if author == "" {
		author = "Someone"
	}
	title := fmt.Sprintf("Mention in #%s", meta.ChannelName)
	body := fmt.Sprintf("%s mentioned you in #%s", author, meta.ChannelName)
	if meta.MentionKind == "everyone" {
		body = fmt.Sprintf("%s mentioned @everyone in #%s", author, meta.ChannelName)
	} else if meta.MentionKind == "role" {
		body = fmt.Sprintf("%s mentioned your role in #%s", author, meta.ChannelName)
	}
	if meta.Snippet != "" {
		body += ": " + meta.Snippet
	}
	return s.Send(ctx, userID, fID, TypeChatMention, title, body, meta)
}

// SendEventAnnouncement notifies a confirmed participant when an event announcement is published.
func (s *Service) SendEventAnnouncement(
	ctx context.Context,
	userID, festID string,
	meta EventAnnouncementMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := fmt.Sprintf("New update for %s", meta.EventName)
	body := meta.Title
	if meta.Category == "problem_statement" {
		title = fmt.Sprintf("Problem statement released: %s", meta.EventName)
	}
	return s.Send(ctx, userID, fID, TypeEventAnnouncement, title, body, meta)
}

// SendFestAnnouncement notifies a fest member when a fest-level announcement is published.
func (s *Service) SendFestAnnouncement(
	ctx context.Context,
	userID, festID string,
	meta FestAnnouncementMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := fmt.Sprintf("Announcement from %s", meta.FestName)
	if meta.Category == "emergency" {
		title = fmt.Sprintf("Urgent: %s", meta.FestName)
	}
	return s.Send(ctx, userID, fID, TypeFestAnnouncement, title, meta.Title, meta)
}

func (s *Service) List(ctx context.Context, userID string, unreadOnly bool, limit, offset int) (*NotificationsListResponse, error) {
	items, unread, err := s.repo.ListByUser(ctx, userID, unreadOnly, limit, offset)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	if offset < 0 {
		offset = 0
	}
	return &NotificationsListResponse{
		Notifications: items,
		UnreadCount:   unread,
		Limit:         limit,
		Offset:        offset,
	}, nil
}

func (s *Service) MarkRead(ctx context.Context, userID, notificationID string) error {
	return s.repo.MarkRead(ctx, userID, notificationID)
}

func (s *Service) MarkAllRead(ctx context.Context, userID string) error {
	return s.repo.MarkAllRead(ctx, userID)
}

func (s *Service) GetPreferences(ctx context.Context, userID string) (*Preferences, error) {
	return s.repo.GetPreferences(ctx, userID)
}

func (s *Service) UpdatePreferences(ctx context.Context, userID string, req UpdatePreferencesRequest) (*Preferences, error) {
	return s.repo.UpsertPreferences(ctx, userID, req)
}

// SendEventRegistrationStatus notifies a user (or team member) when their registration
// is approved, promoted from the waitlist, waitlisted, or rejected.
func (s *Service) SendEventRegistrationStatus(
	ctx context.Context,
	userID, festID string,
	meta EventRegistrationStatusMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}

	subject := "Your registration"
	if meta.TeamName != "" {
		subject = fmt.Sprintf("Team %q", meta.TeamName)
	}

	var title, body string
	switch meta.Status {
	case "approved", "confirmed":
		title = fmt.Sprintf("%s approved", meta.EventName)
		body = fmt.Sprintf("%s has been approved for %s.", subject, meta.EventName)
	case "promoted":
		title = fmt.Sprintf("Promoted from waitlist: %s", meta.EventName)
		body = fmt.Sprintf("%s has been moved off the waitlist and confirmed for %s.", subject, meta.EventName)
	case "waitlisted":
		title = fmt.Sprintf("Waitlisted: %s", meta.EventName)
		body = fmt.Sprintf("%s has been placed on the waitlist for %s.", subject, meta.EventName)
	case "rejected":
		title = fmt.Sprintf("Registration update: %s", meta.EventName)
		body = fmt.Sprintf("%s was not approved for %s.", subject, meta.EventName)
	default:
		title = fmt.Sprintf("Registration update: %s", meta.EventName)
		body = fmt.Sprintf("%s status for %s is now %s.", subject, meta.EventName, meta.Status)
	}
	if meta.Reason != "" {
		body = fmt.Sprintf("%s Reason: %s", body, meta.Reason)
	}
	return s.Send(ctx, userID, fID, TypeEventRegistrationStatus, title, body, meta)
}

// SendEventAccessGranted notifies a user when they are added to an event (e.g. a hidden/restricted event).
func (s *Service) SendEventAccessGranted(
	ctx context.Context,
	userID, festID string,
	meta EventAccessGrantedMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := fmt.Sprintf("Added to %s", meta.EventName)
	body := fmt.Sprintf("You have been added to %s.", meta.EventName)
	if meta.FestName != "" {
		body = fmt.Sprintf("You have been added to %s in %s.", meta.EventName, meta.FestName)
	}
	return s.Send(ctx, userID, fID, TypeEventAccessGranted, title, body, meta)
}

// SendApprovalRequested notifies the fest owner and fest organisers when an item enters an approval queue.
func (s *Service) SendApprovalRequested(
	ctx context.Context,
	userID, festID string,
	meta ApprovalRequestedMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}

	var title, body string
	switch meta.Kind {
	case "event_publish":
		title = "Event publish approval needed"
		body = fmt.Sprintf("%q is waiting for approval to be published.", meta.Title)
	case "event_announcement":
		title = "Event announcement approval needed"
		body = fmt.Sprintf("Announcement %q for %s is waiting for approval.", meta.Title, meta.EventName)
	case "fest_announcement":
		title = "Fest announcement approval needed"
		body = fmt.Sprintf("Fest announcement %q is waiting for approval.", meta.Title)
	case "budget_item":
		title = "Budget item approval needed"
		body = fmt.Sprintf("Budget item %q (%.2f) is waiting for approval.", meta.Title, meta.Amount)
	case "hospitality_budget_item":
		title = "Hospitality budget approval needed"
		body = fmt.Sprintf("Guest budget item %q (%.2f) is waiting for approval.", meta.Title, meta.Amount)
	default:
		title = "Approval needed"
		body = fmt.Sprintf("%q is waiting for approval.", meta.Title)
	}
	return s.Send(ctx, userID, fID, TypeApprovalRequested, title, body, meta)
}

// SendJudgingPanelsReleased notifies assigned participants or judges when a round's lineup/panels are released.
func (s *Service) SendJudgingPanelsReleased(
	ctx context.Context,
	userID, festID string,
	meta JudgingReleaseMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := fmt.Sprintf("Judging panels released: %s", meta.RoundName)
	var body string
	if meta.Role == "judge" {
		body = fmt.Sprintf("You are assigned to %s (%s) for %s — %s.", meta.PanelName, meta.Venue, meta.EventName, meta.RoundName)
	} else if meta.PanelName != "" {
		body = fmt.Sprintf("Your judging slot is ready for %s (%s): %s at %s.", meta.EventName, meta.RoundName, meta.PanelName, meta.Venue)
	} else {
		body = fmt.Sprintf("The judging lineup for %s — %s is now live.", meta.EventName, meta.RoundName)
	}
	return s.Send(ctx, userID, fID, TypeJudgingPanelsReleased, title, body, meta)
}

// SendJudgingLeaderboardReleased notifies participants when a round's leaderboard becomes public.
func (s *Service) SendJudgingLeaderboardReleased(
	ctx context.Context,
	userID, festID string,
	meta JudgingReleaseMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := fmt.Sprintf("Leaderboard live: %s", meta.EventName)
	body := fmt.Sprintf("The leaderboard for %s — %s has been published.", meta.EventName, meta.RoundName)
	return s.Send(ctx, userID, fID, TypeJudgingLeaderboardReleased, title, body, meta)
}

// SendJudgingSubmissionFormReleased notifies participants when a round's submission form opens.
func (s *Service) SendJudgingSubmissionFormReleased(
	ctx context.Context,
	userID, festID string,
	meta JudgingReleaseMetadata,
) (*Notification, error) {
	if userID == "" {
		return nil, nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	title := fmt.Sprintf("Submission form open: %s", meta.RoundName)
	body := fmt.Sprintf("Submissions are now open for %s — %s.", meta.EventName, meta.RoundName)
	return s.Send(ctx, userID, fID, TypeJudgingSubmissionFormOpen, title, body, meta)
}

// RunDeadlineRemindersOnce finds tasks due within 24h and sends idempotent reminders.
func (s *Service) RunDeadlineRemindersOnce(ctx context.Context) error {
	due, err := s.repo.ClaimDueTaskDeadlineReminders(ctx)
	if err != nil {
		return err
	}
	for _, item := range due {
		_, sendErr := s.SendTaskDeadlineReminder(ctx, item.UserID, item.FestID, TaskDeadlineReminderMetadata{
			TaskID:    item.TaskID,
			TaskTitle: item.TaskTitle,
			FestSlug:  item.FestSlug,
			FestName:  item.FestName,
			Deadline:  item.Deadline,
		})
		if sendErr != nil {
			s.logger.Warn("failed to send deadline reminder; releasing claim for retry", slog.String("task_id", item.TaskID), slog.Any("error", sendErr))
			if relErr := s.repo.ReleaseTaskDeadlineReminderClaim(ctx, item.TaskID, item.UserID); relErr != nil {
				s.logger.Warn("failed to release deadline reminder claim", slog.String("task_id", item.TaskID), slog.Any("error", relErr))
			}
		}
	}
	return nil
}

// StartDeadlineReminderWorker polls periodically for tasks due within 24 hours.
func (s *Service) StartDeadlineReminderWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	go func() {
		// Short initial delay so startup stays snappy and DB can settle.
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}

		if err := s.RunDeadlineRemindersOnce(ctx); err != nil && ctx.Err() == nil {
			s.logger.Debug("deadline reminder tick skipped", slog.Any("error", err))
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.RunDeadlineRemindersOnce(ctx); err != nil && ctx.Err() == nil {
					s.logger.Warn("deadline reminder tick failed", slog.Any("error", err))
				}
			}
		}
	}()
}
