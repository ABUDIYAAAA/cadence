DELETE FROM fest_group_permissions gp
USING fest_permission_groups g
WHERE gp.group_id = g.id
  AND g.is_system = TRUE
  AND g.name = 'organiser'
  AND gp.permission_key IN ('fest.read', 'fest.members.manage');

ALTER TABLE fest_members
    DROP COLUMN IF EXISTS invited_name;
