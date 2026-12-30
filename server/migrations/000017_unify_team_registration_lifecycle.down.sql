ALTER TABLE event_teams
    ADD COLUMN IF NOT EXISTS status VARCHAR(20) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    ADD COLUMN IF NOT EXISTS rejection_reason TEXT NULL,
    ADD COLUMN IF NOT EXISTS reviewed_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS reviewed_at TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS idx_event_teams_event_status
    ON event_teams (event_id, status, created_at ASC);

DELETE FROM event_registrations WHERE user_id IS NULL AND team_id IS NULL;

ALTER TABLE event_registrations
    DROP CONSTRAINT IF EXISTS event_registrations_team_id_fkey,
    DROP CONSTRAINT IF EXISTS chk_event_registrations_subject,
    DROP COLUMN IF EXISTS team_name_snapshot;

ALTER TABLE event_registrations
    ADD CONSTRAINT event_registrations_team_id_fkey
        FOREIGN KEY (team_id) REFERENCES event_teams(id) ON DELETE CASCADE,
    ADD CONSTRAINT chk_event_registrations_subject CHECK (
        (user_id IS NOT NULL AND team_id IS NULL) OR (user_id IS NULL AND team_id IS NOT NULL)
    );
