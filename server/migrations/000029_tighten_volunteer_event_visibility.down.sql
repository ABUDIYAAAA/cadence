UPDATE permissions
SET default_roles = array_append(default_roles, 'volunteer')
WHERE key = 'fest.events.read'
  AND NOT ('volunteer' = ANY(default_roles));

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.events.read'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name = 'volunteer'
ON CONFLICT DO NOTHING;
