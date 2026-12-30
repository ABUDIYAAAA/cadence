-- Replace coarse member/group permissions with granular permissions and group them by category.

ALTER TABLE permissions
    ADD COLUMN IF NOT EXISTS category VARCHAR(40) NOT NULL DEFAULT 'fest',
    ADD COLUMN IF NOT EXISTS category_label VARCHAR(80) NOT NULL DEFAULT 'Fest',
    ADD COLUMN IF NOT EXISTS sort_order INT NOT NULL DEFAULT 0;

-- Insert/update full granular permission catalog.
INSERT INTO permissions (key, description, category, category_label, sort_order) VALUES
    ('fest.read',           'View fest details',                             'fest',    'Fest',              10),
    ('fest.update',         'Update fest details, slug, and dates',          'fest',    'Fest',              20),
    ('fest.delete',         'Delete the fest',                               'fest',    'Fest',              30),
    ('fest.logo.upload',    'Upload or replace fest logo',                   'fest',    'Fest',              40),

    ('fest.members.read',   'View fest members and pending invites',         'members', 'Member Management', 110),
    ('fest.members.add',    'Add or bulk-invite members to the fest',        'members', 'Member Management', 120),
    ('fest.members.update', 'Change roles assigned to fest members',         'members', 'Member Management', 130),
    ('fest.members.remove', 'Remove members from the fest',                  'members', 'Member Management', 140),

    ('fest.roles.read',     'View fest roles and their permissions',         'roles',   'Role Management',   210),
    ('fest.roles.create',   'Create custom roles in the fest',               'roles',   'Role Management',   220),
    ('fest.roles.update',   'Edit custom roles and their permissions',       'roles',   'Role Management',   230),
    ('fest.roles.delete',   'Delete custom roles from the fest',             'roles',   'Role Management',   240)
ON CONFLICT (key) DO UPDATE
SET description    = EXCLUDED.description,
    category       = EXCLUDED.category,
    category_label = EXCLUDED.category_label,
    sort_order     = EXCLUDED.sort_order;

-- Migrate existing groups that held fest.members.manage to the granular member permissions + fest.roles.read.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT gp.group_id, new_perm.key
FROM fest_group_permissions gp
CROSS JOIN (VALUES
    ('fest.members.read'),
    ('fest.members.add'),
    ('fest.members.update'),
    ('fest.members.remove'),
    ('fest.roles.read')
) AS new_perm(key)
WHERE gp.permission_key = 'fest.members.manage'
ON CONFLICT DO NOTHING;

-- Migrate existing groups that held fest.groups.manage to the granular role permissions.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT gp.group_id, new_perm.key
FROM fest_group_permissions gp
CROSS JOIN (VALUES
    ('fest.roles.read'),
    ('fest.roles.create'),
    ('fest.roles.update'),
    ('fest.roles.delete')
) AS new_perm(key)
WHERE gp.permission_key = 'fest.groups.manage'
ON CONFLICT DO NOTHING;

-- Ensure every system owner group holds all permissions.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN permissions p
WHERE g.is_system = TRUE AND g.name = 'owner'
  AND p.key NOT IN ('fest.members.manage', 'fest.groups.manage')
ON CONFLICT DO NOTHING;

-- Remove superseded coarse permissions (cascades out of fest_group_permissions).
DELETE FROM permissions WHERE key IN ('fest.members.manage', 'fest.groups.manage');
