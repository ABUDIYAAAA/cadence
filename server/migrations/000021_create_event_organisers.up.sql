-- Dedicated event_organisers table granting full event-scoped management (except deleting the event itself).

CREATE TABLE IF NOT EXISTS event_organisers (
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    member_id UUID NOT NULL REFERENCES fest_members(id) ON DELETE CASCADE,
    added_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (event_id, member_id)
);

CREATE INDEX IF NOT EXISTS idx_event_organisers_member_id
    ON event_organisers (member_id);
