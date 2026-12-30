DROP TABLE IF EXISTS event_timeline_items;
DROP TABLE IF EXISTS event_files;
DROP TABLE IF EXISTS event_links;

ALTER TABLE events
    DROP COLUMN IF EXISTS timeline_public,
    DROP COLUMN IF EXISTS third_prize,
    DROP COLUMN IF EXISTS second_prize,
    DROP COLUMN IF EXISTS first_prize;
