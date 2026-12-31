-- Fest-wide Check-ins: gates, chained prerequisite gates, individual & team-leader scans,
-- static/rotating self-checkin codes, and analytics.

INSERT INTO permissions (key, category, description, default_roles) VALUES
    ('fest.checkins.manage', 'checkins', 'Create/manage check-in gates, codes, analytics, and CSV exports', ARRAY['owner', 'organiser']),
    ('fest.checkins.scan',   'checkins', 'Scan tickets and view check-in gate status/records', ARRAY['owner', 'organiser', 'volunteer'])
ON CONFLICT (key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.checkins.manage'), ('fest.checkins.scan')) AS p(key)
WHERE g.name IN ('owner', 'organiser')
ON CONFLICT (group_id, permission_key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.checkins.scan'
FROM fest_permission_groups g
WHERE g.name = 'volunteer'
ON CONFLICT (group_id, permission_key) DO NOTHING;

CREATE TABLE IF NOT EXISTS checkin_gates (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id               UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    name                  TEXT NOT NULL,
    description           TEXT NOT NULL DEFAULT '',
    scan_mode             TEXT NOT NULL DEFAULT 'individual'
                          CHECK (scan_mode IN ('individual', 'team_leader')),
    requires_gate_id      UUID REFERENCES checkin_gates(id) ON DELETE SET NULL,
    event_id              UUID REFERENCES events(id) ON DELETE SET NULL,
    timeline_item_id      UUID REFERENCES event_timeline_items(id) ON DELETE SET NULL,
    task_id               UUID REFERENCES fest_tasks(id) ON DELETE SET NULL,
    allow_self_checkin    BOOLEAN NOT NULL DEFAULT FALSE,
    is_active             BOOLEAN NOT NULL DEFAULT TRUE,
    code_mode             TEXT NOT NULL DEFAULT 'static'
                          CHECK (code_mode IN ('static', 'rotating')),
    static_code           TEXT,
    rotating_secret       TEXT,
    code_rotation_seconds INT NOT NULL DEFAULT 120 CHECK (code_rotation_seconds >= 30 AND code_rotation_seconds <= 3600),
    opens_at              TIMESTAMPTZ,
    closes_at             TIMESTAMPTZ,
    created_by            UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_checkin_gates_fest ON checkin_gates (fest_id, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_checkin_gates_self ON checkin_gates (fest_id) WHERE allow_self_checkin = TRUE AND is_active = TRUE;

CREATE TABLE IF NOT EXISTS checkin_records (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id       UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    gate_id       UUID NOT NULL REFERENCES checkin_gates(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    member_id     UUID REFERENCES fest_members(id) ON DELETE SET NULL,
    team_id       UUID REFERENCES event_teams(id) ON DELETE SET NULL,
    method        TEXT NOT NULL CHECK (method IN ('scan', 'team_leader', 'self_code')),
    scanned_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    checked_in_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (gate_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_checkin_records_gate_time ON checkin_records (gate_id, checked_in_at DESC);
CREATE INDEX IF NOT EXISTS idx_checkin_records_fest_user ON checkin_records (fest_id, user_id);
CREATE INDEX IF NOT EXISTS idx_checkin_records_gate_team ON checkin_records (gate_id, team_id) WHERE team_id IS NOT NULL;
