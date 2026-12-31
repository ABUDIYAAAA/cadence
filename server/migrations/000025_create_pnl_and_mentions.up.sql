-- P&L permissions (strictly scoped: granted ONLY to owner by default).
INSERT INTO permissions (key, category, description, default_roles)
VALUES
    ('fest.pnl.read',   'pnl', 'View the fest profit & loss sheet and financial summary', ARRAY['owner']),
    ('fest.pnl.create', 'pnl', 'Add income and expense entries to the fest P&L sheet',    ARRAY['owner']),
    ('fest.pnl.update', 'pnl', 'Edit P&L entries, proof URLs, and reimbursement status',  ARRAY['owner']),
    ('fest.pnl.delete', 'pnl', 'Delete entries from the fest P&L sheet',                  ARRAY['owner'])
ON CONFLICT (key) DO UPDATE
SET category = EXCLUDED.category,
    description = EXCLUDED.description,
    default_roles = EXCLUDED.default_roles;

-- Ensure existing owner system roles receive the new P&L permissions.
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
JOIN permissions p ON p.key IN ('fest.pnl.read', 'fest.pnl.create', 'fest.pnl.update', 'fest.pnl.delete')
WHERE g.is_system = TRUE AND g.name = 'owner'
ON CONFLICT (group_id, permission_key) DO NOTHING;

-- Task-level budget & actual spend/income tracking.
ALTER TABLE fest_tasks
    ADD COLUMN IF NOT EXISTS budget_type   TEXT CHECK (budget_type IS NULL OR budget_type IN ('income', 'expense')),
    ADD COLUMN IF NOT EXISTS budget_amount NUMERIC(14, 2) CHECK (budget_amount IS NULL OR budget_amount >= 0),
    ADD COLUMN IF NOT EXISTS actual_amount NUMERIC(14, 2) CHECK (actual_amount IS NULL OR actual_amount >= 0);

-- User mentions in task comments.
ALTER TABLE fest_task_comments
    ADD COLUMN IF NOT EXISTS mentioned_user_ids UUID[] NOT NULL DEFAULT '{}';

-- Central fest Profit & Loss sheet.
CREATE TABLE IF NOT EXISTS fest_pnl_entries (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id              UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    task_id              UUID REFERENCES fest_tasks(id) ON DELETE SET NULL,
    entry_type           TEXT NOT NULL CHECK (entry_type IN ('income', 'expense')),
    title                TEXT NOT NULL,
    category             TEXT NOT NULL DEFAULT 'general',
    description          TEXT NOT NULL DEFAULT '',
    budget_amount        NUMERIC(14, 2) CHECK (budget_amount IS NULL OR budget_amount >= 0),
    actual_amount        NUMERIC(14, 2) NOT NULL DEFAULT 0 CHECK (actual_amount >= 0),
    proof_url            TEXT,
    incurred_by_member_id UUID REFERENCES fest_members(id) ON DELETE SET NULL,
    incurred_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    reimbursement_status TEXT NOT NULL DEFAULT 'not_applicable'
                         CHECK (reimbursement_status IN ('not_applicable', 'pending', 'reimbursed')),
    created_by           UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_fest_pnl_entries_fest_created
    ON fest_pnl_entries (fest_id, incurred_at DESC, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_fest_pnl_entries_fest_type
    ON fest_pnl_entries (fest_id, entry_type);

CREATE UNIQUE INDEX IF NOT EXISTS idx_fest_pnl_entries_unique_task
    ON fest_pnl_entries (task_id)
    WHERE task_id IS NOT NULL;
