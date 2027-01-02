DROP INDEX IF EXISTS idx_checkin_records_active;

ALTER TABLE checkin_records
    DROP COLUMN IF EXISTS reversal_reason,
    DROP COLUMN IF EXISTS reversed_by,
    DROP COLUMN IF EXISTS reversed_at;

ALTER TABLE judging_panel_entries
    DROP CONSTRAINT IF EXISTS judging_panel_entries_queue_status_check;
ALTER TABLE judging_panel_entries
    ADD CONSTRAINT judging_panel_entries_queue_status_check
    CHECK (queue_status IN ('waiting', 'on_call', 'in_progress', 'completed', 'skipped'));

ALTER TABLE fest_tasks
    DROP CONSTRAINT IF EXISTS fest_tasks_status_check;
ALTER TABLE fest_tasks
    ADD CONSTRAINT fest_tasks_status_check
    CHECK (status IN ('todo', 'in_progress', 'done'));

ALTER TABLE event_registrations
    DROP CONSTRAINT IF EXISTS event_registrations_status_check;
ALTER TABLE event_registrations
    ADD CONSTRAINT event_registrations_status_check
    CHECK (status IN ('pending_approval', 'confirmed', 'waitlisted', 'cancelled', 'rejected'));
