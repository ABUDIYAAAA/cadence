DROP TABLE IF EXISTS event_registrations;
DROP TABLE IF EXISTS event_preferences;

ALTER TABLE events
    DROP CONSTRAINT IF EXISTS chk_events_reg_end_within_event,
    DROP CONSTRAINT IF EXISTS chk_events_reg_window,
    DROP CONSTRAINT IF EXISTS chk_events_max_capacity,
    DROP COLUMN IF EXISTS waitlist_enabled,
    DROP COLUMN IF EXISTS max_capacity,
    DROP COLUMN IF EXISTS reg_end,
    DROP COLUMN IF EXISTS reg_start;

DELETE FROM permissions WHERE key IN ('fest.registrations.read', 'fest.registrations.manage');
