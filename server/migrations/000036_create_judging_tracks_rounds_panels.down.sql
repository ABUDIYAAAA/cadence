DROP TABLE IF EXISTS judging_panel_entries;
DROP TABLE IF EXISTS judging_panel_judges;
DROP TABLE IF EXISTS judging_panels;
DROP TABLE IF EXISTS event_judging_rounds;
DROP TABLE IF EXISTS event_track_entries;
DROP TABLE IF EXISTS event_tracks;

DELETE FROM fest_group_permissions
WHERE permission_key IN ('fest.judging.manage', 'fest.judging.score');

DELETE FROM fest_permission_groups
WHERE is_system = TRUE AND name = 'judge';

UPDATE permissions
SET default_roles = array_remove(default_roles, 'judge')
WHERE key = 'fest.read';

DELETE FROM permissions
WHERE key IN ('fest.judging.manage', 'fest.judging.score');
