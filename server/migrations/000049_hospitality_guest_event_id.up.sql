-- Hospitality <-> Events: link guests (speakers, VIPs, external judges) to an optional event
ALTER TABLE hospitality_guests
    ADD COLUMN IF NOT EXISTS event_id UUID REFERENCES events(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_hospitality_guests_event_id
    ON hospitality_guests (event_id)
    WHERE event_id IS NOT NULL;
