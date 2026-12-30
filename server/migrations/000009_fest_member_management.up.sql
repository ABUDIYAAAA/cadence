-- Store invited_name on pending fest_members and grant organiser group fest.read + fest.members.manage
ALTER TABLE fest_members
    ADD COLUMN IF NOT EXISTS invited_name VARCHAR(255) NULL;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.read'), ('fest.members.manage')) AS p(key)
WHERE g.is_system = TRUE
  AND g.name = 'organiser'
ON CONFLICT DO NOTHING;
