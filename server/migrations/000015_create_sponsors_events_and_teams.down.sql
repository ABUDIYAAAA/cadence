DROP TABLE IF EXISTS event_team_members;
DROP TABLE IF EXISTS event_teams;
DROP TABLE IF EXISTS event_allowed_roles;
DROP TABLE IF EXISTS event_allowed_users;
DROP TABLE IF EXISTS event_sponsors;
DROP TABLE IF EXISTS event_pocs;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS fest_sponsors;

DELETE FROM permissions WHERE key IN (
    'fest.sponsors.read', 'fest.sponsors.create', 'fest.sponsors.update', 'fest.sponsors.delete',
    'fest.events.read', 'fest.events.create', 'fest.events.update', 'fest.events.delete',
    'fest.teams.read', 'fest.teams.manage'
);
