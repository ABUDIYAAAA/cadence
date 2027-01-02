-- 1. event_registrations.status: add 'no_show'
DO $$
DECLARE
    cname TEXT;
BEGIN
    SELECT conname INTO cname
    FROM pg_constraint
    WHERE conrelid = 'event_registrations'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) ILIKE '%status%'
      AND pg_get_constraintdef(oid) ILIKE '%waitlisted%';
    IF cname IS NOT NULL THEN
        EXECUTE format('ALTER TABLE event_registrations DROP CONSTRAINT %I', cname);
    END IF;
END $$;

ALTER TABLE event_registrations
    ADD CONSTRAINT event_registrations_status_check
    CHECK (status IN ('pending_approval', 'confirmed', 'waitlisted', 'cancelled', 'rejected', 'no_show'));

-- 2. fest_tasks.status: add 'blocked', 'cancelled'
DO $$
DECLARE
    cname TEXT;
BEGIN
    SELECT conname INTO cname
    FROM pg_constraint
    WHERE conrelid = 'fest_tasks'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) ILIKE '%status%'
      AND pg_get_constraintdef(oid) ILIKE '%in_progress%';
    IF cname IS NOT NULL THEN
        EXECUTE format('ALTER TABLE fest_tasks DROP CONSTRAINT %I', cname);
    END IF;
END $$;

ALTER TABLE fest_tasks
    ADD CONSTRAINT fest_tasks_status_check
    CHECK (status IN ('todo', 'in_progress', 'blocked', 'done', 'cancelled'));

-- 3. judging_panel_entries.queue_status: add 'disqualified'
DO $$
DECLARE
    cname TEXT;
BEGIN
    SELECT conname INTO cname
    FROM pg_constraint
    WHERE conrelid = 'judging_panel_entries'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) ILIKE '%queue_status%';
    IF cname IS NOT NULL THEN
        EXECUTE format('ALTER TABLE judging_panel_entries DROP CONSTRAINT %I', cname);
    END IF;
END $$;

ALTER TABLE judging_panel_entries
    ADD CONSTRAINT judging_panel_entries_queue_status_check
    CHECK (queue_status IN ('waiting', 'on_call', 'in_progress', 'completed', 'skipped', 'disqualified'));

-- 4. checkin_records: reversible check-in tracking
ALTER TABLE checkin_records
    ADD COLUMN IF NOT EXISTS reversed_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS reversed_by UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS reversal_reason TEXT NULL;

CREATE INDEX IF NOT EXISTS idx_checkin_records_active
    ON checkin_records (gate_id, user_id)
    WHERE reversed_at IS NULL;
