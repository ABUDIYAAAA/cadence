-- Unify team & registration lifecycle (Design A):
-- 1. event_registrations is the single source of truth for approval, capacity, waitlist, and lock state.
-- 2. event_teams is pure roster (no duplicate status/review columns).
-- 3. event_registrations.team_id uses ON DELETE SET NULL + team_name_snapshot so disbanding a team
--    never silently wipes registration history or bypasses cancellation/waitlist logic.

ALTER TABLE event_registrations
    ADD COLUMN IF NOT EXISTS team_name_snapshot VARCHAR(120) NULL;

UPDATE event_registrations er
SET team_name_snapshot = t.name
FROM event_teams t
WHERE er.team_id = t.id
  AND er.team_name_snapshot IS NULL;

ALTER TABLE event_registrations
    DROP CONSTRAINT IF EXISTS event_registrations_team_id_fkey,
    DROP CONSTRAINT IF EXISTS chk_event_registrations_subject;

ALTER TABLE event_registrations
    ADD CONSTRAINT event_registrations_team_id_fkey
        FOREIGN KEY (team_id) REFERENCES event_teams(id) ON DELETE SET NULL,
    ADD CONSTRAINT chk_event_registrations_subject CHECK (
        (user_id IS NOT NULL AND team_id IS NULL)
        OR (user_id IS NULL AND (team_id IS NOT NULL OR team_name_snapshot IS NOT NULL))
    );

DROP INDEX IF EXISTS idx_event_teams_event_status;

ALTER TABLE event_teams
    DROP COLUMN IF EXISTS reviewed_at,
    DROP COLUMN IF EXISTS reviewed_by,
    DROP COLUMN IF EXISTS rejection_reason,
    DROP COLUMN IF EXISTS status;
