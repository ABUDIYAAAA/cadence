-- Event Registrations, Event Preferences, registration windows/capacity/waitlists, and granular permissions.

-- 1. Granular registration permissions
INSERT INTO permissions (key, description, category, category_label, sort_order) VALUES
    ('fest.registrations.read',   'View event registrations and waitlists',                'registrations', 'Registration Management', 710),
    ('fest.registrations.manage', 'Approve, reject, cancel, or promote event registrations', 'registrations', 'Registration Management', 720)
ON CONFLICT (key) DO UPDATE
SET description    = EXCLUDED.description,
    category       = EXCLUDED.category,
    category_label = EXCLUDED.category_label,
    sort_order     = EXCLUDED.sort_order;

-- Backfill default system roles on existing fests:
-- owner & organiser get both; volunteer gets read-only.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN permissions p
WHERE g.is_system = TRUE AND g.name IN ('owner', 'organiser')
  AND p.category = 'registrations'
ON CONFLICT DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.registrations.read'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name = 'volunteer'
ON CONFLICT DO NOTHING;

-- 2. Registration window, capacity, and waitlist columns on events
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS reg_start TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS reg_end TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS max_capacity INT NULL,
    ADD COLUMN IF NOT EXISTS waitlist_enabled BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE events
    DROP CONSTRAINT IF EXISTS chk_events_max_capacity,
    DROP CONSTRAINT IF EXISTS chk_events_reg_window,
    DROP CONSTRAINT IF EXISTS chk_events_reg_end_within_event;

ALTER TABLE events
    ADD CONSTRAINT chk_events_max_capacity CHECK (max_capacity IS NULL OR max_capacity >= 1),
    ADD CONSTRAINT chk_events_reg_window CHECK (reg_start IS NULL OR reg_end IS NULL OR reg_end >= reg_start),
    ADD CONSTRAINT chk_events_reg_end_within_event CHECK (reg_end IS NULL OR reg_end <= end_time);

-- 3. Per-event preferences table
CREATE TABLE IF NOT EXISTS event_preferences (
    event_id UUID PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
    waitlist_promotion_mode VARCHAR(20) NOT NULL DEFAULT 'manual' CHECK (waitlist_promotion_mode IN ('manual', 'auto_fifo')),
    allow_reregister BOOLEAN NOT NULL DEFAULT TRUE,
    disband_team_on_cancel BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO event_preferences (event_id)
SELECT id FROM events
ON CONFLICT (event_id) DO NOTHING;

-- 4. Event Registrations (solo user OR team)
CREATE TABLE IF NOT EXISTS event_registrations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    user_id UUID NULL REFERENCES users(id) ON DELETE CASCADE,
    team_id UUID NULL REFERENCES event_teams(id) ON DELETE CASCADE,
    registered_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    status VARCHAR(25) NOT NULL CHECK (status IN ('pending_approval', 'confirmed', 'waitlisted', 'cancelled', 'rejected')),
    rejection_reason TEXT NULL,
    reviewed_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at TIMESTAMPTZ NULL,
    cancelled_at TIMESTAMPTZ NULL,
    cancelled_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    promoted_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_event_registrations_subject CHECK (
        (user_id IS NOT NULL AND team_id IS NULL) OR (user_id IS NULL AND team_id IS NOT NULL)
    )
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_reg_active_user
    ON event_registrations (event_id, user_id)
    WHERE user_id IS NOT NULL AND status IN ('pending_approval', 'confirmed', 'waitlisted');

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_reg_active_team
    ON event_registrations (event_id, team_id)
    WHERE team_id IS NOT NULL AND status IN ('pending_approval', 'confirmed', 'waitlisted');

CREATE INDEX IF NOT EXISTS idx_event_reg_event_status_created
    ON event_registrations (event_id, status, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_event_reg_registered_by
    ON event_registrations (event_id, registered_by);
