DROP TABLE IF EXISTS fest_pnl_entries;

ALTER TABLE fest_task_comments
    DROP COLUMN IF EXISTS mentioned_user_ids;

ALTER TABLE fest_tasks
    DROP COLUMN IF EXISTS actual_amount,
    DROP COLUMN IF EXISTS budget_amount,
    DROP COLUMN IF EXISTS budget_type;

DELETE FROM fest_group_permissions
WHERE permission_key IN ('fest.pnl.read', 'fest.pnl.create', 'fest.pnl.update', 'fest.pnl.delete');

DELETE FROM permissions
WHERE key IN ('fest.pnl.read', 'fest.pnl.create', 'fest.pnl.update', 'fest.pnl.delete');
