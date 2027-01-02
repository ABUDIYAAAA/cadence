-- Cross-module integrations:
-- 1. Departments -> Events: owning department on events (nullable, SET NULL on department delete)
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS department_id UUID REFERENCES fest_departments(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_events_department_id
    ON events (department_id)
    WHERE department_id IS NOT NULL;

-- 2. Check-ins -> Events: attendance tracking fed back into event_registrations
ALTER TABLE event_registrations
    ADD COLUMN IF NOT EXISTS attended BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS attended_at TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS idx_event_registrations_attended
    ON event_registrations (event_id, attended)
    WHERE attended = TRUE;
