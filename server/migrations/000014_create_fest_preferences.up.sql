-- Per-fest visibility and behavior preferences.

CREATE TABLE IF NOT EXISTS fest_preferences (
    fest_id UUID PRIMARY KEY REFERENCES fests(id) ON DELETE CASCADE,
    show_in_draft_to_non_organisers BOOLEAN NOT NULL DEFAULT FALSE,
    show_in_archived_to_non_organisers BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Seed default preferences for any existing fests.
INSERT INTO fest_preferences (fest_id)
SELECT id FROM fests
ON CONFLICT (fest_id) DO NOTHING;
