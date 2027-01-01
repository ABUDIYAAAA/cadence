ALTER TABLE event_judging_rounds
    ADD COLUMN IF NOT EXISTS scores_lock_scope TEXT;
