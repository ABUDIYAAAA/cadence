DROP INDEX IF EXISTS idx_event_reg_pending_email;
DROP INDEX IF EXISTS uq_event_reg_active_email;

ALTER TABLE event_registrations
    DROP CONSTRAINT IF EXISTS chk_event_registrations_subject;

DELETE FROM event_registrations WHERE user_id IS NULL AND team_id IS NULL AND team_name_snapshot IS NULL;

ALTER TABLE event_registrations
    ADD CONSTRAINT chk_event_registrations_subject CHECK (
        (user_id IS NOT NULL AND team_id IS NULL)
        OR (user_id IS NULL AND (team_id IS NOT NULL OR team_name_snapshot IS NOT NULL))
    ),
    DROP COLUMN IF EXISTS participant_name,
    DROP COLUMN IF EXISTS participant_email;

DROP INDEX IF EXISTS idx_event_team_members_pending_email;
DROP INDEX IF EXISTS idx_event_team_members_event_email;
DROP INDEX IF EXISTS uq_event_team_members_team_user;
DROP INDEX IF EXISTS uq_event_team_members_team_email;

DELETE FROM event_team_members WHERE user_id IS NULL;

ALTER TABLE event_team_members
    DROP CONSTRAINT IF EXISTS event_team_members_pkey,
    DROP COLUMN IF EXISTS invited_name,
    DROP COLUMN IF EXISTS email,
    DROP COLUMN IF EXISTS id,
    ALTER COLUMN user_id SET NOT NULL,
    ADD PRIMARY KEY (team_id, user_id);

DROP INDEX IF EXISTS idx_event_teams_pending_leader_email;

DELETE FROM event_teams WHERE leader_id IS NULL;

ALTER TABLE event_teams
    DROP COLUMN IF EXISTS leader_email,
    ALTER COLUMN leader_id SET NOT NULL;
