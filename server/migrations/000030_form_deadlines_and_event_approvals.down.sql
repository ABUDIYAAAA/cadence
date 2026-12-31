ALTER TABLE event_pocs DROP COLUMN IF EXISTS phone;
DROP INDEX IF EXISTS idx_events_pending_approval;

UPDATE events SET status = 'draft' WHERE status = 'pending_approval';
ALTER TABLE events DROP CONSTRAINT IF EXISTS events_status_check;
ALTER TABLE events
    ADD CONSTRAINT events_status_check
    CHECK (status IN ('draft', 'published', 'archived'));

ALTER TABLE events
    DROP COLUMN IF EXISTS eligibility_rules,
    DROP COLUMN IF EXISTS publish_requested_by,
    DROP COLUMN IF EXISTS publish_requested_at,
    DROP COLUMN IF EXISTS publish_approved_by,
    DROP COLUMN IF EXISTS publish_approved_at,
    DROP COLUMN IF EXISTS publish_rejection_reason;

ALTER TABLE canvasflow_forms DROP COLUMN IF EXISTS deadline;
