DROP INDEX IF EXISTS idx_event_announcements_publish_at;
DROP INDEX IF EXISTS idx_fest_announcements_publish_at;

ALTER TABLE event_announcements
    DROP COLUMN IF EXISTS publish_at;

ALTER TABLE fest_announcements
    DROP COLUMN IF EXISTS publish_at;
