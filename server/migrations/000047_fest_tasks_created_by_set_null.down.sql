-- Revert SYS-LOW-14 fest_tasks.created_by FK back to ON DELETE RESTRICT.

ALTER TABLE fest_tasks
    DROP CONSTRAINT IF EXISTS fest_tasks_created_by_fkey;

ALTER TABLE fest_tasks
    ADD CONSTRAINT fest_tasks_created_by_fkey
        FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT;
