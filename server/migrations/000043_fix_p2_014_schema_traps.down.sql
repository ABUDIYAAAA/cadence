DROP INDEX IF EXISTS idx_fest_pnl_entries_unique_task;

CREATE UNIQUE INDEX IF NOT EXISTS idx_fest_pnl_entries_unique_task
    ON fest_pnl_entries (task_id)
    WHERE task_id IS NOT NULL;

ALTER TABLE canvasflow_forms
    DROP CONSTRAINT IF EXISTS canvasflow_forms_connection_id_fkey;

ALTER TABLE canvasflow_forms
    ADD CONSTRAINT canvasflow_forms_connection_id_fkey
        FOREIGN KEY (connection_id) REFERENCES canvasflow_connections(id) ON DELETE RESTRICT;
