-- Fest departments, department heads, and optional task department tagging for analytics & mentions.

INSERT INTO permissions (key, category, description, default_roles) VALUES
    ('fest.departments.read',   'departments', 'View fest departments, members, heads, and department analytics', ARRAY['owner', 'organiser', 'volunteer']),
    ('fest.departments.manage', 'departments', 'Create/update/delete departments, assign members, and designate department heads', ARRAY['owner', 'organiser'])
ON CONFLICT (key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.departments.read')) AS p(key)
WHERE g.name IN ('owner', 'organiser', 'volunteer')
ON CONFLICT (group_id, permission_key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.departments.manage')) AS p(key)
WHERE g.name IN ('owner', 'organiser')
ON CONFLICT (group_id, permission_key) DO NOTHING;

CREATE TABLE IF NOT EXISTS fest_departments (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id     UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    slug        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    color       TEXT NOT NULL DEFAULT '',
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (fest_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_fest_departments_fest ON fest_departments (fest_id, name);

CREATE TABLE IF NOT EXISTS fest_department_members (
    department_id UUID NOT NULL REFERENCES fest_departments(id) ON DELETE CASCADE,
    member_id     UUID NOT NULL REFERENCES fest_members(id) ON DELETE CASCADE,
    is_head       BOOLEAN NOT NULL DEFAULT FALSE,
    added_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (department_id, member_id)
);

CREATE INDEX IF NOT EXISTS idx_fest_dept_members_member ON fest_department_members (member_id);
CREATE INDEX IF NOT EXISTS idx_fest_dept_members_heads ON fest_department_members (department_id) WHERE is_head = TRUE;

ALTER TABLE fest_tasks
    ADD COLUMN IF NOT EXISTS department_id UUID REFERENCES fest_departments(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_fest_tasks_department ON fest_tasks (department_id) WHERE department_id IS NOT NULL;
