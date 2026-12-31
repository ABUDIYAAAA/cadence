-- 1. CanvasFlow form deadline (auto-closes form and syncs to linked event's reg_end).
ALTER TABLE canvasflow_forms
    ADD COLUMN IF NOT EXISTS deadline TIMESTAMPTZ NULL;

-- 2. Event eligibility rules, POC contact phone, and publish approval queue fields.
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS eligibility_rules TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS publish_requested_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS publish_requested_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS publish_approved_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS publish_approved_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS publish_rejection_reason TEXT NULL;

ALTER TABLE events DROP CONSTRAINT IF EXISTS events_status_check;
ALTER TABLE events
    ADD CONSTRAINT events_status_check
    CHECK (status IN ('draft', 'pending_approval', 'published', 'archived'));

CREATE INDEX IF NOT EXISTS idx_events_pending_approval
    ON events (fest_id, publish_requested_at DESC)
    WHERE status = 'pending_approval';

ALTER TABLE event_pocs
    ADD COLUMN IF NOT EXISTS phone TEXT NULL;
