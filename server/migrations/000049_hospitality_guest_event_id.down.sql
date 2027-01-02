DROP INDEX IF EXISTS idx_hospitality_guests_event_id;

ALTER TABLE hospitality_guests
    DROP COLUMN IF EXISTS event_id;
