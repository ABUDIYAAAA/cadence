-- Fest-level Announcements: broadcast updates across the entire fest or targeted roles,
-- with approval queue for subordinate authors and automatic notifications.

CREATE TABLE IF NOT EXISTS fest_announcements (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id          UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    title            TEXT NOT NULL,
    body             TEXT NOT NULL DEFAULT '',
    category         TEXT NOT NULL DEFAULT 'general'
                     CHECK (category IN ('general', 'schedule_change', 'rules_update', 'results', 'deadline', 'emergency')),
    attachments_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    target_role_ids  UUID[] NOT NULL DEFAULT '{}',
    status           TEXT NOT NULL DEFAULT 'draft'
                     CHECK (status IN ('draft', 'pending_approval', 'published', 'rejected')),
    created_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    requested_at     TIMESTAMPTZ,
    approved_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    approved_at      TIMESTAMPTZ,
    published_at     TIMESTAMPTZ,
    rejection_reason TEXT,
    notified_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_fest_announcements_fest ON fest_announcements (fest_id, status, published_at DESC, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_fest_announcements_pending ON fest_announcements (fest_id, requested_at ASC) WHERE status = 'pending_approval';
