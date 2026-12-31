-- Task Budget Items: non-fest-level organisers propose budget items on a task
-- with amount & reason, reviewers approve / request revision with comments / reject,
-- and approved items automatically merge into the central P&L sheet (pnl_entries).

CREATE TABLE IF NOT EXISTS task_budget_items (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id        UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    task_id        UUID NOT NULL REFERENCES fest_tasks(id) ON DELETE CASCADE,
    title          TEXT NOT NULL,
    entry_type     TEXT NOT NULL DEFAULT 'expense' CHECK (entry_type IN ('expense', 'income')),
    amount         NUMERIC(12,2) NOT NULL CHECK (amount >= 0),
    reason         TEXT NOT NULL DEFAULT '',
    proof_url      TEXT,
    status         TEXT NOT NULL DEFAULT 'pending_approval'
                   CHECK (status IN ('pending_approval', 'needs_revision', 'approved', 'rejected')),
    review_comment TEXT,
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at    TIMESTAMPTZ,
    pnl_entry_id   UUID REFERENCES fest_pnl_entries(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_task_budget_items_task ON task_budget_items (task_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_task_budget_items_pending ON task_budget_items (fest_id, created_at ASC) WHERE status = 'pending_approval';
