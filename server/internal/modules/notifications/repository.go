package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(
	ctx context.Context,
	userID string,
	festID *string,
	notifType NotificationType,
	title, body string,
	metadata json.RawMessage,
) (*Notification, error) {
	n, _, err := r.CreateWithStatus(ctx, userID, festID, notifType, title, body, metadata)
	return n, err
}

// CreateWithStatus inserts a notification and reports created=false when an existing row
// matched (user_id, idempotency_key) via ON CONFLICT DO NOTHING (V2-CRIT-09).
func (r *Repository) CreateWithStatus(
	ctx context.Context,
	userID string,
	festID *string,
	notifType NotificationType,
	title, body string,
	metadata json.RawMessage,
) (*Notification, bool, error) {
	if len(metadata) == 0 {
		metadata = json.RawMessage(`{}`)
	}
	var n Notification
	err := r.db.QueryRow(ctx, `
		INSERT INTO notifications (user_id, fest_id, type, title, body, metadata, idempotency_key)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, NULLIF($6::jsonb->>'idempotency_key', ''))
		ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING id, user_id, fest_id, type, title, body, metadata, read_at, created_at
	`, userID, festID, string(notifType), title, body, []byte(metadata)).Scan(
		&n.ID, &n.UserID, &n.FestID, &n.Type, &n.Title, &n.Body, &n.Metadata, &n.ReadAt, &n.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		// Duplicate idempotency_key: fetch and return the existing notification cleanly.
		if qErr := r.db.QueryRow(ctx, `
			SELECT id, user_id, fest_id, type, title, body, metadata, read_at, created_at
			FROM notifications
			WHERE user_id = $1 AND idempotency_key = NULLIF($2::jsonb->>'idempotency_key', '')
			LIMIT 1
		`, userID, []byte(metadata)).Scan(
			&n.ID, &n.UserID, &n.FestID, &n.Type, &n.Title, &n.Body, &n.Metadata, &n.ReadAt, &n.CreatedAt,
		); qErr == nil {
			return &n, false, nil
		}
	}
	if err != nil {
		return nil, false, fmt.Errorf("insert notification: %w", err)
	}
	return &n, true, nil
}

func (r *Repository) ListByUser(ctx context.Context, userID string, unreadOnly bool, limit, offset int) ([]Notification, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	if offset < 0 {
		offset = 0
	}

	var unreadCount int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL
	`, userID).Scan(&unreadCount); err != nil {
		return nil, 0, fmt.Errorf("count unread notifications: %w", err)
	}

	query := `
		SELECT id, user_id, fest_id, type, title, body, metadata, read_at, created_at
		FROM notifications
		WHERE user_id = $1
	`
	if unreadOnly {
		query += ` AND read_at IS NULL`
	}
	query += ` ORDER BY created_at DESC LIMIT $2 OFFSET $3`

	rows, err := r.db.Query(ctx, query, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()

	out := make([]Notification, 0)
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.UserID, &n.FestID, &n.Type, &n.Title, &n.Body, &n.Metadata, &n.ReadAt, &n.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan notification: %w", err)
		}
		out = append(out, n)
	}
	return out, unreadCount, rows.Err()
}

// CountUnreadForFest returns the number of unread notifications for userID scoped to festID
// (including global notifications with NULL fest_id).
func (r *Repository) CountUnreadForFest(ctx context.Context, userID, festID string) (int, error) {
	var count int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM notifications
		WHERE user_id = $1::uuid AND read_at IS NULL
		  AND (fest_id = $2::uuid OR fest_id IS NULL)
	`, userID, festID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count unread notifications for fest: %w", err)
	}
	return count, nil
}

func (r *Repository) MarkRead(ctx context.Context, userID, notificationID string) error {
	ct, err := r.db.Exec(ctx, `
		UPDATE notifications
		SET read_at = COALESCE(read_at, CURRENT_TIMESTAMP)
		WHERE id = $1 AND user_id = $2
	`, notificationID, userID)
	if err != nil {
		return fmt.Errorf("mark notification read: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotificationNotFound
	}
	return nil
}

func (r *Repository) MarkAllRead(ctx context.Context, userID string) error {
	if _, err := r.db.Exec(ctx, `
		UPDATE notifications
		SET read_at = CURRENT_TIMESTAMP
		WHERE user_id = $1 AND read_at IS NULL
	`, userID); err != nil {
		return fmt.Errorf("mark all notifications read: %w", err)
	}
	return nil
}

func (r *Repository) GetPreferences(ctx context.Context, userID string) (*Preferences, error) {
	var p Preferences
	err := r.db.QueryRow(ctx, `
		SELECT user_id,
		       task_assigned_enabled, task_deadline_reminder_enabled,
		       task_unassigned_enabled, task_comment_mention_enabled,
		       chat_mention_enabled, event_announcement_enabled,
		       event_registration_status_enabled, event_access_granted_enabled,
		       fest_announcement_enabled, approval_requested_enabled,
		       budget_reviewed_enabled, judging_enabled, canvasflow_alert_enabled,
		       updated_at
		FROM user_notification_preferences
		WHERE user_id = $1
	`, userID).Scan(
		&p.UserID,
		&p.TaskAssignedEnabled, &p.TaskDeadlineReminderEnabled,
		&p.TaskUnassignedEnabled, &p.TaskCommentMentionEnabled,
		&p.ChatMentionEnabled, &p.EventAnnouncementEnabled,
		&p.EventRegistrationStatusEnabled, &p.EventAccessGrantedEnabled,
		&p.FestAnnouncementEnabled, &p.ApprovalRequestedEnabled,
		&p.BudgetReviewedEnabled, &p.JudgingEnabled, &p.CanvasFlowAlertEnabled,
		&p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &Preferences{
				UserID:                         userID,
				TaskAssignedEnabled:            true,
				TaskDeadlineReminderEnabled:    true,
				TaskUnassignedEnabled:          true,
				TaskCommentMentionEnabled:      true,
				ChatMentionEnabled:             true,
				EventAnnouncementEnabled:       true,
				EventRegistrationStatusEnabled: true,
				EventAccessGrantedEnabled:      true,
				FestAnnouncementEnabled:        true,
				ApprovalRequestedEnabled:       true,
				BudgetReviewedEnabled:          true,
				JudgingEnabled:                 true,
				CanvasFlowAlertEnabled:         true,
				UpdatedAt:                      time.Now().UTC(),
			}, nil
		}
		return nil, fmt.Errorf("get notification preferences: %w", err)
	}
	return &p, nil
}

func (r *Repository) UpsertPreferences(ctx context.Context, userID string, req UpdatePreferencesRequest) (*Preferences, error) {
	var p Preferences
	err := r.db.QueryRow(ctx, `
		INSERT INTO user_notification_preferences (
			user_id,
			task_assigned_enabled, task_deadline_reminder_enabled,
			task_unassigned_enabled, task_comment_mention_enabled,
			chat_mention_enabled, event_announcement_enabled,
			event_registration_status_enabled, event_access_granted_enabled,
			fest_announcement_enabled, approval_requested_enabled,
			budget_reviewed_enabled, judging_enabled, canvasflow_alert_enabled
		)
		VALUES (
			$1,
			COALESCE($2, TRUE), COALESCE($3, TRUE),
			COALESCE($4, TRUE), COALESCE($5, TRUE),
			COALESCE($6, TRUE), COALESCE($7, TRUE),
			COALESCE($8, TRUE), COALESCE($9, TRUE),
			COALESCE($10, TRUE), COALESCE($11, TRUE),
			COALESCE($12, TRUE), COALESCE($13, TRUE), COALESCE($14, TRUE)
		)
		ON CONFLICT (user_id) DO UPDATE
		SET task_assigned_enabled             = COALESCE($2, user_notification_preferences.task_assigned_enabled),
		    task_deadline_reminder_enabled    = COALESCE($3, user_notification_preferences.task_deadline_reminder_enabled),
		    task_unassigned_enabled           = COALESCE($4, user_notification_preferences.task_unassigned_enabled),
		    task_comment_mention_enabled      = COALESCE($5, user_notification_preferences.task_comment_mention_enabled),
		    chat_mention_enabled              = COALESCE($6, user_notification_preferences.chat_mention_enabled),
		    event_announcement_enabled        = COALESCE($7, user_notification_preferences.event_announcement_enabled),
		    event_registration_status_enabled = COALESCE($8, user_notification_preferences.event_registration_status_enabled),
		    event_access_granted_enabled      = COALESCE($9, user_notification_preferences.event_access_granted_enabled),
		    fest_announcement_enabled         = COALESCE($10, user_notification_preferences.fest_announcement_enabled),
		    approval_requested_enabled        = COALESCE($11, user_notification_preferences.approval_requested_enabled),
		    budget_reviewed_enabled           = COALESCE($12, user_notification_preferences.budget_reviewed_enabled),
		    judging_enabled                   = COALESCE($13, user_notification_preferences.judging_enabled),
		    canvasflow_alert_enabled          = COALESCE($14, user_notification_preferences.canvasflow_alert_enabled),
		    updated_at                        = CURRENT_TIMESTAMP
		RETURNING user_id,
		          task_assigned_enabled, task_deadline_reminder_enabled,
		          task_unassigned_enabled, task_comment_mention_enabled,
		          chat_mention_enabled, event_announcement_enabled,
		          event_registration_status_enabled, event_access_granted_enabled,
		          fest_announcement_enabled, approval_requested_enabled,
		          budget_reviewed_enabled, judging_enabled, canvasflow_alert_enabled,
		          updated_at
	`,
		userID,
		req.TaskAssignedEnabled, req.TaskDeadlineReminderEnabled,
		req.TaskUnassignedEnabled, req.TaskCommentMentionEnabled,
		req.ChatMentionEnabled, req.EventAnnouncementEnabled,
		req.EventRegistrationStatusEnabled, req.EventAccessGrantedEnabled,
		req.FestAnnouncementEnabled, req.ApprovalRequestedEnabled,
		req.BudgetReviewedEnabled, req.JudgingEnabled, req.CanvasFlowAlertEnabled,
	).Scan(
		&p.UserID,
		&p.TaskAssignedEnabled, &p.TaskDeadlineReminderEnabled,
		&p.TaskUnassignedEnabled, &p.TaskCommentMentionEnabled,
		&p.ChatMentionEnabled, &p.EventAnnouncementEnabled,
		&p.EventRegistrationStatusEnabled, &p.EventAccessGrantedEnabled,
		&p.FestAnnouncementEnabled, &p.ApprovalRequestedEnabled,
		&p.BudgetReviewedEnabled, &p.JudgingEnabled, &p.CanvasFlowAlertEnabled,
		&p.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("upsert notification preferences: %w", err)
	}
	return &p, nil
}

type DueTaskReminder struct {
	TaskID    string
	TaskTitle string
	FestID    string
	FestSlug  string
	FestName  string
	UserID    string
	Deadline  time.Time
}

// ClaimDueTaskDeadlineReminders atomically claims incomplete tasks due within the next 24h
// whose assignees have deadline reminders enabled and haven't been reminded yet.
func (r *Repository) ClaimDueTaskDeadlineReminders(ctx context.Context) ([]DueTaskReminder, error) {
	rows, err := r.db.Query(ctx, `
		WITH due AS (
			SELECT t.id AS task_id,
			       t.title AS task_title,
			       t.fest_id,
			       f.slug AS fest_slug,
			       f.name AS fest_name,
			       fm.user_id,
			       t.deadline
			FROM fest_tasks t
			JOIN fests f ON f.id = t.fest_id
			JOIN fest_task_assignees ta ON ta.task_id = t.id
			JOIN fest_members fm ON fm.id = ta.member_id
			LEFT JOIN user_notification_preferences p ON p.user_id = fm.user_id
			LEFT JOIN task_deadline_reminders_sent s ON s.task_id = t.id AND s.user_id = fm.user_id
			WHERE t.status NOT IN ('done', 'cancelled')
			  AND f.status <> 'archived'
			  AND t.deadline IS NOT NULL
			  AND t.deadline > CURRENT_TIMESTAMP
			  AND t.deadline <= CURRENT_TIMESTAMP + INTERVAL '24 hours'
			  AND fm.user_id IS NOT NULL
			  AND COALESCE(p.task_deadline_reminder_enabled, TRUE) = TRUE
			  AND s.task_id IS NULL
		),
		inserted AS (
			INSERT INTO task_deadline_reminders_sent (task_id, user_id)
			SELECT task_id, user_id FROM due
			ON CONFLICT (task_id, user_id) DO NOTHING
			RETURNING task_id, user_id
		)
		SELECT d.task_id, d.task_title, d.fest_id, d.fest_slug, d.fest_name, d.user_id, d.deadline
		FROM due d
		JOIN inserted i ON i.task_id = d.task_id AND i.user_id = d.user_id
	`)
	if err != nil {
		return nil, fmt.Errorf("claim due task deadline reminders: %w", err)
	}
	defer rows.Close()

	out := make([]DueTaskReminder, 0)
	for rows.Next() {
		var item DueTaskReminder
		if err := rows.Scan(
			&item.TaskID, &item.TaskTitle, &item.FestID, &item.FestSlug,
			&item.FestName, &item.UserID, &item.Deadline,
		); err != nil {
			return nil, fmt.Errorf("scan due task reminder: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ReleaseTaskDeadlineReminderClaim deletes a claimed reminder row when delivery fails
// so the next sweep retries instead of permanently dropping the reminder.
func (r *Repository) ReleaseTaskDeadlineReminderClaim(ctx context.Context, taskID, userID string) error {
	_, err := r.db.Exec(ctx, `
		DELETE FROM task_deadline_reminders_sent
		WHERE task_id = $1::uuid AND user_id = $2::uuid
	`, taskID, userID)
	return err
}
