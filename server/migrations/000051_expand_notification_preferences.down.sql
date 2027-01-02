ALTER TABLE user_notification_preferences
    DROP COLUMN IF EXISTS canvasflow_alert_enabled,
    DROP COLUMN IF EXISTS judging_enabled,
    DROP COLUMN IF EXISTS budget_reviewed_enabled,
    DROP COLUMN IF EXISTS approval_requested_enabled,
    DROP COLUMN IF EXISTS fest_announcement_enabled,
    DROP COLUMN IF EXISTS event_access_granted_enabled,
    DROP COLUMN IF EXISTS event_registration_status_enabled,
    DROP COLUMN IF EXISTS event_announcement_enabled,
    DROP COLUMN IF EXISTS chat_mention_enabled,
    DROP COLUMN IF EXISTS task_comment_mention_enabled,
    DROP COLUMN IF EXISTS task_unassigned_enabled;
