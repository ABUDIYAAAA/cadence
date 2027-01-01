ALTER TABLE judging_scorecards
    DROP COLUMN IF EXISTS source;

ALTER TABLE judging_panel_entries
    DROP COLUMN IF EXISTS scores_locked_at,
    DROP COLUMN IF EXISTS scores_locked_by,
    DROP COLUMN IF EXISTS scores_locked_reason,
    DROP COLUMN IF EXISTS scores_locked;

ALTER TABLE event_judging_rounds
    DROP COLUMN IF EXISTS scores_locked_at,
    DROP COLUMN IF EXISTS scores_locked_by,
    DROP COLUMN IF EXISTS scores_locked;
