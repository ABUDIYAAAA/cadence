DROP TABLE IF EXISTS judging_criterion_scores;
DROP TABLE IF EXISTS judging_scorecards;
DROP TABLE IF EXISTS judging_rubric_criteria;
DROP TABLE IF EXISTS judging_rubrics;

DROP INDEX IF EXISTS idx_judging_panel_entries_queue;

ALTER TABLE judging_panel_entries
    DROP COLUMN IF EXISTS completed_at,
    DROP COLUMN IF EXISTS started_at,
    DROP COLUMN IF EXISTS queue_status,
    DROP COLUMN IF EXISTS queue_position;

ALTER TABLE event_judging_rounds
    DROP COLUMN IF EXISTS public_leaderboard_token,
    DROP COLUMN IF EXISTS tie_breaker_mode,
    DROP COLUMN IF EXISTS ranking_metric,
    DROP COLUMN IF EXISTS leaderboard_live,
    DROP COLUMN IF EXISTS leaderboard_visibility,
    DROP COLUMN IF EXISTS lineup_published,
    DROP COLUMN IF EXISTS waiting_room,
    DROP COLUMN IF EXISTS on_call_count,
    DROP COLUMN IF EXISTS expected_minutes_per_team;

ALTER TABLE event_tracks
    DROP COLUMN IF EXISTS waiting_room;

DELETE FROM fest_group_permissions
WHERE permission_key = 'fest.judging.coordinate';

DELETE FROM permissions
WHERE key = 'fest.judging.coordinate';
