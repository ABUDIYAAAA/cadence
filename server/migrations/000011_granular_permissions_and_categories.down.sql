-- Restore coarse permissions and drop category metadata columns.

INSERT INTO permissions (key, description) VALUES
    ('fest.members.manage', 'Add or remove fest members and assign groups'),
    ('fest.groups.manage', 'Create, edit, or delete fest permission groups')
ON CONFLICT (key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT DISTINCT group_id, 'fest.members.manage'
FROM fest_group_permissions
WHERE permission_key IN ('fest.members.add', 'fest.members.update', 'fest.members.remove')
ON CONFLICT DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT DISTINCT group_id, 'fest.groups.manage'
FROM fest_group_permissions
WHERE permission_key IN ('fest.roles.create', 'fest.roles.update', 'fest.roles.delete')
ON CONFLICT DO NOTHING;

DELETE FROM permissions WHERE key IN (
    'fest.members.read', 'fest.members.add', 'fest.members.update', 'fest.members.remove',
    'fest.roles.read', 'fest.roles.create', 'fest.roles.update', 'fest.roles.delete'
);

ALTER TABLE permissions
    DROP COLUMN IF EXISTS sort_order,
    DROP COLUMN IF EXISTS category_label,
    DROP COLUMN IF EXISTS category;
