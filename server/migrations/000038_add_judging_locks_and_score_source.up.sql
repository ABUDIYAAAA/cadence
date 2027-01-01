-- Event Judging Phase 3: multi-scope score locking, auto-lock on full panel submission,
-- and scorecard source tracking (judge UI vs CSV upload).

ALTER TABLE event_judging_rounds
    ADD COLUMN IF NOT EXISTS scores_locked    BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS scores_locked_by UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS scores_locked_at TIMESTAMPTZ;

ALTER TABLE judging_panel_entries
    ADD COLUMN IF NOT EXISTS scores_locked        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS scores_locked_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS scores_locked_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS scores_locked_at     TIMESTAMPTZ;

ALTER TABLE judging_scorecards
    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'judge_ui'
        CHECK (source IN ('judge_ui', 'csv_upload'));
