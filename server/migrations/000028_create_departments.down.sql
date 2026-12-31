DROP INDEX IF EXISTS idx_fest_tasks_department;
ALTER TABLE fest_tasks DROP COLUMN IF EXISTS department_id;

DROP TABLE IF EXISTS fest_department_members;
DROP TABLE IF EXISTS fest_departments;

DELETE FROM fest_group_permissions WHERE permission_key IN ('fest.departments.read', 'fest.departments.manage');
DELETE FROM fest_permissions WHERE key IN ('fest.departments.read', 'fest.departments.manage');
