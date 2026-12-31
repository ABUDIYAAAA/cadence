DROP INDEX IF EXISTS idx_event_team_bans_user;
DROP TABLE IF EXISTS event_team_bans;
ALTER TABLE event_teams DROP COLUMN IF EXISTS is_locked;
