-- Event Announcements: publish problem statements, schedule/rule changes, and results
-- with fest-level organiser approval for subordinate authors and automatic notifications
-- to all confirmed participants of the event.

CREATE TABLE IF NOT EXISTS event_announcements (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id          UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id         UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    timeline_item_id UUID REFERENCES event_timeline_items(id) ON DELETE SET NULL,
    title            TEXT NOT NULL,
    body             TEXT NOT NULL DEFAULT '',
    category         TEXT NOT NULL DEFAULT 'general'
                     CHECK (category IN ('general', 'problem_statement', 'schedule_change', 'rules_update', 'results', 'deadline')),
    attachments_json JSONB NOT NULL DEFAULT '[]'::jsonb,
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

CREATE INDEX IF NOT EXISTS idx_event_announcements_event ON event_announcements (event_id, status, published_at DESC, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_event_announcements_pending ON event_announcements (fest_id, requested_at ASC) WHERE status = 'pending_approval';
