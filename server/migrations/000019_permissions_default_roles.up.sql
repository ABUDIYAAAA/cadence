-- Make migrations the single source of truth for default system-role permission grants.

ALTER TABLE permissions
    ADD COLUMN IF NOT EXISTS default_roles TEXT[] NOT NULL DEFAULT '{}';

-- Owner gets every permission by default.
UPDATE permissions
SET default_roles = ARRAY['owner'];

-- Organiser default permissions.
UPDATE permissions
SET default_roles = array_append(default_roles, 'organiser')
WHERE key IN (
    'fest.read',
    'fest.members.read', 'fest.members.add', 'fest.members.update', 'fest.members.remove',
    'fest.roles.read',
    'fest.sponsors.read', 'fest.sponsors.create', 'fest.sponsors.update', 'fest.sponsors.delete',
    'fest.events.read', 'fest.events.create', 'fest.events.update', 'fest.events.delete',
    'fest.teams.read', 'fest.teams.manage',
    'fest.registrations.read', 'fest.registrations.manage'
);

-- Volunteer default permissions (read-only).
UPDATE permissions
SET default_roles = array_append(default_roles, 'volunteer')
WHERE key IN (
    'fest.read',
    'fest.sponsors.read',
    'fest.events.read',
    'fest.teams.read',
    'fest.registrations.read'
);
