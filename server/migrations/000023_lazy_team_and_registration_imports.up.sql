-- Support lazy-email team members, team leaders, and solo registrations for organiser CSV/bulk imports
-- (even on draft/hidden/restricted events before participants sign in via Kael).

-- 1. event_teams: allow nullable leader_id + store leader_email for lazy binding on Kael sign-in.
ALTER TABLE event_teams
    ALTER COLUMN leader_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS leader_email VARCHAR(255) NOT NULL DEFAULT '';

UPDATE event_teams t
SET leader_email = LOWER(u.email)
FROM users u
WHERE t.leader_id = u.id
  AND t.leader_email = '';

CREATE INDEX IF NOT EXISTS idx_event_teams_pending_leader_email
    ON event_teams (LOWER(leader_email))
    WHERE leader_id IS NULL AND leader_email <> '';

-- 2. event_team_members: surrogate UUID PK, nullable user_id, email + invited_name for lazy binding.
ALTER TABLE event_team_members
    DROP CONSTRAINT IF EXISTS event_team_members_pkey;

ALTER TABLE event_team_members
    ADD COLUMN IF NOT EXISTS id UUID DEFAULT gen_random_uuid(),
    ADD COLUMN IF NOT EXISTS email VARCHAR(255) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS invited_name VARCHAR(255) NULL;

UPDATE event_team_members
SET id = gen_random_uuid()
WHERE id IS NULL;

UPDATE event_team_members tm
SET email = LOWER(u.email)
FROM users u
WHERE tm.user_id = u.id
  AND tm.email = '';

ALTER TABLE event_team_members
    ALTER COLUMN id SET NOT NULL,
    ALTER COLUMN user_id DROP NOT NULL;

ALTER TABLE event_team_members
    ADD PRIMARY KEY (id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_team_members_team_email
    ON event_team_members (team_id, LOWER(email))
    WHERE email <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_team_members_team_user
    ON event_team_members (team_id, user_id)
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_event_team_members_event_email
    ON event_team_members (event_id, LOWER(email));

CREATE INDEX IF NOT EXISTS idx_event_team_members_pending_email
    ON event_team_members (LOWER(email))
    WHERE user_id IS NULL AND email <> '';

-- 3. event_registrations: optional participant_email + participant_name for lazy solo imports.
ALTER TABLE event_registrations
    ADD COLUMN IF NOT EXISTS participant_email VARCHAR(255) NULL,
    ADD COLUMN IF NOT EXISTS participant_name VARCHAR(255) NULL;

ALTER TABLE event_registrations
    DROP CONSTRAINT IF EXISTS chk_event_registrations_subject;

ALTER TABLE event_registrations
    ADD CONSTRAINT chk_event_registrations_subject CHECK (
        ((user_id IS NOT NULL OR participant_email IS NOT NULL) AND team_id IS NULL AND team_name_snapshot IS NULL)
        OR (user_id IS NULL AND participant_email IS NULL AND (team_id IS NOT NULL OR team_name_snapshot IS NOT NULL))
    );

CREATE UNIQUE INDEX IF NOT EXISTS uq_event_reg_active_email
    ON event_registrations (event_id, LOWER(participant_email))
    WHERE participant_email IS NOT NULL AND status IN ('pending_approval', 'confirmed', 'waitlisted');

CREATE INDEX IF NOT EXISTS idx_event_reg_pending_email
    ON event_registrations (LOWER(participant_email))
    WHERE user_id IS NULL AND participant_email IS NOT NULL;
