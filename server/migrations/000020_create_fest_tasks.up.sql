-- Fest-wide Tasks with polymorphic entity links, subtasks, organiser/volunteer assignees, comments, and granular permissions.

-- 1. Granular task permissions (with default_roles so CreateFest seeds them automatically)
INSERT INTO permissions (key, description, category, category_label, sort_order, default_roles) VALUES
    ('fest.tasks.read',   'View fest tasks, subtasks, and comments',           'tasks', 'Task Management', 810, ARRAY['owner', 'organiser', 'volunteer']),
    ('fest.tasks.create', 'Create tasks and assign organiser members',         'tasks', 'Task Management', 820, ARRAY['owner', 'organiser']),
    ('fest.tasks.update', 'Edit tasks, subtasks, assignees, and deadlines',    'tasks', 'Task Management', 830, ARRAY['owner', 'organiser']),
    ('fest.tasks.delete', 'Delete tasks from the fest',                        'tasks', 'Task Management', 840, ARRAY['owner', 'organiser'])
ON CONFLICT (key) DO UPDATE
SET description    = EXCLUDED.description,
    category       = EXCLUDED.category,
    category_label = EXCLUDED.category_label,
    sort_order     = EXCLUDED.sort_order,
    default_roles  = EXCLUDED.default_roles;

-- Backfill existing fests' default system roles.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
JOIN permissions p ON g.name = ANY(p.default_roles)
WHERE g.is_system = TRUE
  AND p.category = 'tasks'
ON CONFLICT DO NOTHING;

-- 2. Fest-wide Tasks
CREATE TABLE IF NOT EXISTS fest_tasks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    title VARCHAR(200) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status VARCHAR(20) NOT NULL DEFAULT 'todo' CHECK (status IN ('todo', 'in_progress', 'done')),
    priority VARCHAR(20) NOT NULL DEFAULT 'medium' CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    deadline TIMESTAMPTZ NULL,
    linked_type VARCHAR(40) NULL,
    linked_id UUID NULL,
    completed_at TIMESTAMPTZ NULL,
    completed_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_fest_tasks_link_pair CHECK (
        (linked_type IS NULL AND linked_id IS NULL) OR (linked_type IS NOT NULL AND linked_id IS NOT NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_fest_tasks_fest_status_deadline
    ON fest_tasks (fest_id, status, deadline ASC NULLS LAST, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_fest_tasks_linked
    ON fest_tasks (fest_id, linked_type, linked_id)
    WHERE linked_type IS NOT NULL;

-- 3. Task Assignees (organiser/volunteer fest members)
CREATE TABLE IF NOT EXISTS fest_task_assignees (
    task_id UUID NOT NULL REFERENCES fest_tasks(id) ON DELETE CASCADE,
    member_id UUID NOT NULL REFERENCES fest_members(id) ON DELETE CASCADE,
    assigned_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (task_id, member_id)
);

CREATE INDEX IF NOT EXISTS idx_fest_task_assignees_member_id
    ON fest_task_assignees (member_id);

-- 4. Task Subtasks (checkable checklist items)
CREATE TABLE IF NOT EXISTS fest_task_subtasks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL REFERENCES fest_tasks(id) ON DELETE CASCADE,
    title VARCHAR(240) NOT NULL,
    is_completed BOOLEAN NOT NULL DEFAULT FALSE,
    completed_at TIMESTAMPTZ NULL,
    completed_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_fest_task_subtasks_task_order
    ON fest_task_subtasks (task_id, sort_order ASC, created_at ASC);

-- 5. Task Comments
CREATE TABLE IF NOT EXISTS fest_task_comments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL REFERENCES fest_tasks(id) ON DELETE CASCADE,
    author_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_fest_task_comments_task_created
    ON fest_task_comments (task_id, created_at ASC);
