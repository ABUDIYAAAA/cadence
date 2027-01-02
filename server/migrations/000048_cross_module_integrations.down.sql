DROP INDEX IF EXISTS idx_event_registrations_attended;

ALTER TABLE event_registrations
    DROP COLUMN IF EXISTS attended_at,
    DROP COLUMN IF EXISTS attended;

DROP INDEX IF EXISTS idx_events_department_id;

ALTER TABLE events
    DROP COLUMN IF EXISTS department_id;
