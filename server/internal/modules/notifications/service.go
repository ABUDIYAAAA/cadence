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

	n, created, err := s.repo.CreateWithStatus(ctx, userID, festID, notifType, title, body, rawMeta)
	if err != nil {
		return nil, err
	}

	if created && s.publisher != nil {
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
	if prefs, err := s.repo.GetPreferences(ctx, userID); err == nil && !prefs.IsEnabled(TypeChatMention) {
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
	var payload any = meta
	if meta.MessageID != "" {
		if raw, err := json.Marshal(meta); err == nil {
			payload = stampIdempotencyKey(raw, fmt.Sprintf("chat_mention:%s:%s", meta.MessageID, userID))
		}
	}
	return s.Send(ctx, userID, fID, TypeChatMention, title, body, payload)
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
			// Use a fresh timeout context so shutdown cancellation never permanently drops a reminder.
			relCtx, relCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if relErr := s.repo.ReleaseTaskDeadlineReminderClaim(relCtx, item.TaskID, item.UserID); relErr != nil {
				s.logger.Warn("failed to release deadline reminder claim", slog.String("task_id", item.TaskID), slog.Any("error", relErr))
			}
			relCancel()
		}
	}
	return nil
}

// DeadlineReminderWorker is a first-class worker.Worker that periodically sends task deadline reminders.
type DeadlineReminderWorker struct {
	svc      *Service
	interval time.Duration
}

// NewDeadlineReminderWorker returns a worker.Worker managed by worker.Registry and worker.Run's WaitGroup.
func (s *Service) NewDeadlineReminderWorker(interval time.Duration) *DeadlineReminderWorker {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	return &DeadlineReminderWorker{svc: s, interval: interval}
}

func (w *DeadlineReminderWorker) Name() string {
	return "deadline_reminders"
}

func (w *DeadlineReminderWorker) Run(ctx context.Context) error {
	// Short initial delay so startup stays snappy and DB can settle.
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(15 * time.Second):
	}

	if err := w.svc.RunDeadlineRemindersOnce(ctx); err != nil && ctx.Err() == nil {
		w.svc.logger.Debug("deadline reminder tick skipped", slog.Any("error", err))
	}

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := w.svc.RunDeadlineRemindersOnce(ctx); err != nil && ctx.Err() == nil {
				w.svc.logger.Warn("deadline reminder tick failed", slog.Any("error", err))
			}
		}
	}
}

// StartDeadlineReminderWorker polls periodically for tasks due within 24 hours.
func (s *Service) StartDeadlineReminderWorker(ctx context.Context, interval time.Duration) {
	w := s.NewDeadlineReminderWorker(interval)
	go func() {
		_ = w.Run(ctx)
	}()
}
