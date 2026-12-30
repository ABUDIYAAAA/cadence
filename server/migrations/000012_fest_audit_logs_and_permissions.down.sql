DELETE FROM permissions WHERE key = 'fest.audit.read';

DROP INDEX IF EXISTS idx_audit_logs_fest_action_created_at;
DROP INDEX IF EXISTS idx_audit_logs_fest_created_at;

ALTER TABLE audit_logs
    DROP COLUMN IF EXISTS fest_id;
