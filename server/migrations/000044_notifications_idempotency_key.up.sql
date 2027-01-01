-- Add optional idempotency_key to notifications so retried AMQP fan-out/mention deliveries cannot create duplicates.
ALTER TABLE notifications
    ADD COLUMN IF NOT EXISTS idempotency_key TEXT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_notifications_user_idempotency_key
    ON notifications (user_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
