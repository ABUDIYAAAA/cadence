-- Revert SYS-HIGH-15 event cancellation & completion lifecycle columns and constraint.

UPDATE events SET status = 'archived' WHERE status IN ('completed', 'cancelled');

ALTER TABLE events DROP CONSTRAINT IF EXISTS events_status_check;
ALTER TABLE events
    ADD CONSTRAINT events_status_check
    CHECK (status IN ('draft', 'pending_approval', 'published', 'archived'));

ALTER TABLE events
    DROP COLUMN IF EXISTS cancelled_at,
    DROP COLUMN IF EXISTS cancelled_by,
    DROP COLUMN IF EXISTS cancellation_reason,
    DROP COLUMN IF EXISTS completed_at,
    DROP COLUMN IF EXISTS completed_by;
