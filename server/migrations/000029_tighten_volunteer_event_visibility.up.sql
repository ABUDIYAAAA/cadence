-- Volunteers (and anyone below organiser) must not see hidden/restricted or non-published events
-- unless explicitly allowlisted or assigned as an event organiser.
-- Remove fest.events.read from the default volunteer system role.

UPDATE permissions
SET default_roles = array_remove(default_roles, 'volunteer')
WHERE key = 'fest.events.read';

DELETE FROM fest_group_permissions fgp
USING fest_permission_groups g
WHERE fgp.group_id = g.id
  AND g.is_system = TRUE
  AND g.name = 'volunteer'
  AND fgp.permission_key = 'fest.events.read';
