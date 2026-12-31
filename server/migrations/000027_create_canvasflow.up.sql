-- CanvasFlow OAuth connections, first-class forms, webhook idempotency log, and normalized responses.

INSERT INTO permissions (key, category, description, default_roles) VALUES
    ('fest.forms.read',   'forms', 'View CanvasFlow forms and responses within the fest', ARRAY['owner', 'organiser']),
    ('fest.forms.manage', 'forms', 'Connect CanvasFlow accounts, create/link forms, configure auto-sync, and shortlist responses', ARRAY['owner', 'organiser'])
ON CONFLICT (key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.forms.read'), ('fest.forms.manage')) AS p(key)
WHERE g.name IN ('owner', 'organiser')
ON CONFLICT (group_id, permission_key) DO NOTHING;

CREATE TABLE IF NOT EXISTS canvasflow_connections (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    scope              TEXT NOT NULL CHECK (scope IN ('fest', 'user')),
    fest_id            UUID REFERENCES fests(id) ON DELETE CASCADE,
    owner_user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    canvasflow_user_id TEXT NOT NULL,
    canvasflow_kael_id TEXT,
    kael_mismatch      BOOLEAN NOT NULL DEFAULT FALSE,
    scopes             TEXT[] NOT NULL DEFAULT '{}',
    access_token_enc   BYTEA NOT NULL,
    refresh_token_enc  BYTEA NOT NULL,
    expires_at         TIMESTAMPTZ NOT NULL,
    last_refreshed_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    status             TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'needs_reconnect', 'disconnected')),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_cf_conn_fest_scope CHECK (scope <> 'fest' OR fest_id IS NOT NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_cf_conn_active_fest
    ON canvasflow_connections (fest_id)
    WHERE scope = 'fest' AND status <> 'disconnected';

CREATE UNIQUE INDEX IF NOT EXISTS uq_cf_conn_active_user
    ON canvasflow_connections (owner_user_id)
    WHERE scope = 'user' AND status <> 'disconnected';

CREATE INDEX IF NOT EXISTS idx_cf_conn_keepalive
    ON canvasflow_connections (last_refreshed_at)
    WHERE status = 'active';

CREATE TABLE IF NOT EXISTS canvasflow_forms (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id             UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id            UUID REFERENCES events(id) ON DELETE SET NULL,
    connection_id       UUID NOT NULL REFERENCES canvasflow_connections(id) ON DELETE RESTRICT,
    remote_form_id      TEXT NOT NULL,
    title               TEXT NOT NULL,
    builder_url         TEXT NOT NULL DEFAULT '',
    purpose             TEXT NOT NULL DEFAULT 'custom'
                        CHECK (purpose IN ('recruitment', 'registration', 'shortlisting', 'round_submission', 'feedback', 'custom')),
    access_mode         TEXT NOT NULL DEFAULT 'signed_in'
                        CHECK (access_mode IN ('public', 'signed_in', 'team')),
    is_active           BOOLEAN NOT NULL DEFAULT TRUE,
    schema_json         JSONB NOT NULL DEFAULT '{}'::jsonb,
    schema_synced_at    TIMESTAMPTZ,
    auto_sync_action    TEXT NOT NULL DEFAULT 'none'
                        CHECK (auto_sync_action IN ('none', 'add_fest_member', 'add_event_user', 'register_event')),
    field_mappings_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (fest_id, remote_form_id)
);

CREATE INDEX IF NOT EXISTS idx_cf_forms_fest ON canvasflow_forms (fest_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_cf_forms_event ON canvasflow_forms (event_id) WHERE event_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_cf_forms_remote ON canvasflow_forms (remote_form_id);

CREATE TABLE IF NOT EXISTS canvasflow_webhook_events (
    event_id           TEXT PRIMARY KEY,
    event_type         TEXT NOT NULL,
    remote_form_id     TEXT,
    remote_response_id TEXT,
    payload_json       JSONB NOT NULL,
    received_at        TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    processed_at       TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS canvasflow_responses (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    form_id            UUID NOT NULL REFERENCES canvasflow_forms(id) ON DELETE CASCADE,
    fest_id            UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    remote_response_id TEXT NOT NULL UNIQUE,
    external_id        TEXT,
    user_id            UUID REFERENCES users(id) ON DELETE SET NULL,
    team_id            UUID REFERENCES event_teams(id) ON DELETE SET NULL,
    answers_json       JSONB NOT NULL DEFAULT '[]'::jsonb,
    files_json         JSONB NOT NULL DEFAULT '[]'::jsonb,
    shortlist_status   TEXT NOT NULL DEFAULT 'pending'
                       CHECK (shortlist_status IN ('pending', 'shortlisted', 'waitlisted', 'rejected')),
    shortlist_note     TEXT NOT NULL DEFAULT '',
    sync_status        TEXT NOT NULL DEFAULT 'skipped'
                       CHECK (sync_status IN ('skipped', 'synced', 'failed')),
    sync_error         TEXT,
    submitted_at       TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_cf_responses_form ON canvasflow_responses (form_id, submitted_at DESC);
CREATE INDEX IF NOT EXISTS idx_cf_responses_shortlist ON canvasflow_responses (form_id, shortlist_status);
CREATE INDEX IF NOT EXISTS idx_cf_responses_user ON canvasflow_responses (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_cf_responses_team ON canvasflow_responses (team_id) WHERE team_id IS NOT NULL;
