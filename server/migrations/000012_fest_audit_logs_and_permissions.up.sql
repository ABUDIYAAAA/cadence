-- Scope audit_logs by fest_id for fast fest-level queries and add fest.audit.read permission.

ALTER TABLE audit_logs
    ADD COLUMN IF NOT EXISTS fest_id UUID NULL;

-- Backfill fest_id from existing JSONB metadata where present.
UPDATE audit_logs
SET fest_id = (metadata->>'fest_id')::uuid
WHERE fest_id IS NULL
  AND metadata IS NOT NULL
  AND metadata ? 'fest_id'
  AND (metadata->>'fest_id') ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$';

CREATE INDEX IF NOT EXISTS idx_audit_logs_fest_created_at
    ON audit_logs (fest_id, created_at DESC)
    WHERE fest_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_audit_logs_fest_action_created_at
    ON audit_logs (fest_id, action, created_at DESC)
    WHERE fest_id IS NOT NULL;

-- Add Audit Logs permission category.
INSERT INTO permissions (key, description, category, category_label, sort_order) VALUES
    ('fest.audit.read', 'View fest audit logs', 'audit', 'Audit Logs', 310)
ON CONFLICT (key) DO UPDATE
SET description    = EXCLUDED.description,
    category       = EXCLUDED.category,
    category_label = EXCLUDED.category_label,
    sort_order     = EXCLUDED.sort_order;

-- Grant fest.audit.read to all existing system owner groups.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.audit.read'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name = 'owner'
ON CONFLICT DO NOTHING;
