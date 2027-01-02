ALTER TABLE fest_announcements
    ADD COLUMN IF NOT EXISTS publish_at TIMESTAMPTZ NULL;

ALTER TABLE event_announcements
    ADD COLUMN IF NOT EXISTS publish_at TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS idx_fest_announcements_publish_at
    ON fest_announcements (publish_at)
    WHERE publish_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_event_announcements_publish_at
    ON event_announcements (publish_at)
    WHERE publish_at IS NOT NULL;
