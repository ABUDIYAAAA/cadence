-- SYS-LOW-14: Align fest_tasks.created_by FK with pnl/hospitality/task_budget_items (ON DELETE SET NULL)
-- so future user hard-deletions are not blocked by historical task authorship.

ALTER TABLE fest_tasks
    ALTER COLUMN created_by DROP NOT NULL;

ALTER TABLE fest_tasks
    DROP CONSTRAINT IF EXISTS fest_tasks_created_by_fkey;

ALTER TABLE fest_tasks
    ADD CONSTRAINT fest_tasks_created_by_fkey
        FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE SET NULL;
