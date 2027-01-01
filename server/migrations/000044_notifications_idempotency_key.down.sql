DROP INDEX IF EXISTS uq_notifications_user_idempotency_key;

ALTER TABLE notifications
    DROP COLUMN IF EXISTS idempotency_key;
