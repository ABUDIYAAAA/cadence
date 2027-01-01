-- Event Judging Phase 1: default judge system role, event tracks, judging/submission/hybrid rounds,
-- per-round panels with venues and judge assignment, and manual + balanced entry distribution.

INSERT INTO permissions (key, category, description, default_roles) VALUES
    ('fest.judging.manage', 'judging', 'Manage event tracks, judging rounds, panels, and team distribution', ARRAY['owner', 'organiser']),
    ('fest.judging.score',  'judging', 'Access assigned judging panels and score assigned entries', ARRAY['judge'])
ON CONFLICT (key) DO NOTHING;

-- Ensure new fests also grant fest.read to the judge default role automatically.
UPDATE permissions
SET default_roles = array_append(default_roles, 'judge')
WHERE key = 'fest.read'
  AND NOT ('judge' = ANY(default_roles));

-- Grant fest.judging.manage to existing owner & organiser groups.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.judging.manage'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name IN ('owner', 'organiser')
ON CONFLICT (group_id, permission_key) DO NOTHING;

-- Backfill the default judge system role on all existing fests (non-organiser).
INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
SELECT f.id, 'judge', TRUE, FALSE
FROM fests f
ON CONFLICT (fest_id, name) DO NOTHING;

-- Grant fest.read and fest.judging.score to all judge groups.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.read'), ('fest.judging.score')) AS p(key)
WHERE g.is_system = TRUE AND g.name = 'judge'
ON CONFLICT (group_id, permission_key) DO NOTHING;

-- 1. Optional Event Tracks
CREATE TABLE IF NOT EXISTS event_tracks (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id     UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id    UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    sort_order  INT NOT NULL DEFAULT 0,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_tracks_event_name
    ON event_tracks (event_id, LOWER(name));
CREATE INDEX IF NOT EXISTS idx_event_tracks_event
    ON event_tracks (event_id, sort_order, created_at);

-- 2. Track Entry Assignments (1:1 per team or solo user per event)
CREATE TABLE IF NOT EXISTS event_track_entries (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id      UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id     UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    track_id     UUID NOT NULL REFERENCES event_tracks(id) ON DELETE CASCADE,
    team_id      UUID REFERENCES event_teams(id) ON DELETE CASCADE,
    user_id      UUID REFERENCES users(id) ON DELETE CASCADE,
    assigned_via TEXT NOT NULL DEFAULT 'manual'
                 CHECK (assigned_via IN ('manual', 'form', 'import')),
    assigned_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_event_track_entries_one_subject CHECK ((team_id IS NOT NULL) <> (user_id IS NOT NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_track_entries_event_team
    ON event_track_entries (event_id, team_id)
    WHERE team_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_event_track_entries_event_user
    ON event_track_entries (event_id, user_id)
    WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_event_track_entries_track
    ON event_track_entries (track_id, created_at);

-- 3. Judging Rounds (submission, judging, or hybrid; optional track_id and linked CanvasFlow form)
CREATE TABLE IF NOT EXISTS event_judging_rounds (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id             UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id            UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    track_id            UUID REFERENCES event_tracks(id) ON DELETE SET NULL,
    form_id             UUID REFERENCES canvasflow_forms(id) ON DELETE SET NULL,
    previous_round_id   UUID REFERENCES event_judging_rounds(id) ON DELETE SET NULL,
    name                TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    round_type          TEXT NOT NULL DEFAULT 'judging'
                        CHECK (round_type IN ('submission', 'judging', 'hybrid')),
    round_order         INT NOT NULL DEFAULT 1,
    status              TEXT NOT NULL DEFAULT 'draft'
                        CHECK (status IN ('draft', 'active', 'closed')),
    start_time          TIMESTAMPTZ,
    end_time            TIMESTAMPTZ,
    submission_deadline TIMESTAMPTZ,
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_event_judging_rounds_event
    ON event_judging_rounds (event_id, round_order, created_at);
CREATE INDEX IF NOT EXISTS idx_event_judging_rounds_track
    ON event_judging_rounds (track_id)
    WHERE track_id IS NOT NULL;

-- 4. Judging Panels (per round, with name and venue)
CREATE TABLE IF NOT EXISTS judging_panels (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id     UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id    UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    round_id    UUID NOT NULL REFERENCES event_judging_rounds(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    venue       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    sort_order  INT NOT NULL DEFAULT 0,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_judging_panels_round_name
    ON judging_panels (round_id, LOWER(name));
CREATE INDEX IF NOT EXISTS idx_judging_panels_round
    ON judging_panels (round_id, sort_order, created_at);

-- 5. Judges Assigned to Panels (multiple judges per panel; strictly judge system role)
CREATE TABLE IF NOT EXISTS judging_panel_judges (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    panel_id    UUID NOT NULL REFERENCES judging_panels(id) ON DELETE CASCADE,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    assigned_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (panel_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_judging_panel_judges_user
    ON judging_panel_judges (user_id);

-- 6. Team/Solo Entry Assignments to Panels (exactly 1 panel per entry per round)
CREATE TABLE IF NOT EXISTS judging_panel_entries (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id      UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id     UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    round_id     UUID NOT NULL REFERENCES event_judging_rounds(id) ON DELETE CASCADE,
    panel_id     UUID NOT NULL REFERENCES judging_panels(id) ON DELETE CASCADE,
    team_id      UUID REFERENCES event_teams(id) ON DELETE CASCADE,
    user_id      UUID REFERENCES users(id) ON DELETE CASCADE,
    assigned_via TEXT NOT NULL DEFAULT 'manual'
                 CHECK (assigned_via IN ('manual', 'auto')),
    assigned_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_judging_panel_entries_one_subject CHECK ((team_id IS NOT NULL) <> (user_id IS NOT NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_judging_panel_entries_round_team
    ON judging_panel_entries (round_id, team_id)
    WHERE team_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_judging_panel_entries_round_user
    ON judging_panel_entries (round_id, user_id)
    WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_judging_panel_entries_panel
    ON judging_panel_entries (panel_id, created_at);
