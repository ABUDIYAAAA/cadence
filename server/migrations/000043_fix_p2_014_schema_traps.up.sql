-- P2-014: Fix DeleteFest 23503 FK trap and 2nd task budget item 23505 unique-index trap.

-- 1. Allow cascading delete of canvasflow_forms when a fest's canvasflow_connection is deleted.
ALTER TABLE canvasflow_forms
    DROP CONSTRAINT IF EXISTS canvasflow_forms_connection_id_fkey;

ALTER TABLE canvasflow_forms
    ADD CONSTRAINT canvasflow_forms_connection_id_fkey
        FOREIGN KEY (connection_id) REFERENCES canvasflow_connections(id) ON DELETE CASCADE;

-- 2. Scope idx_fest_pnl_entries_unique_task strictly to task_sync rows (category = 'tasks')
--    so multiple approved task budget items (category = 'task_budget') can reference the same task.
DROP INDEX IF EXISTS idx_fest_pnl_entries_unique_task;

CREATE UNIQUE INDEX IF NOT EXISTS idx_fest_pnl_entries_unique_task
    ON fest_pnl_entries (task_id)
    WHERE task_id IS NOT NULL AND category = 'tasks';
