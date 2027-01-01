-- Event Judging Phase 2: rubrics, criteria, scorecards, queue/lineup & dynamic ETA,
-- waiting rooms, volunteer+ coordination permission, analytics, and live leaderboards.

INSERT INTO permissions (key, category, description, default_roles) VALUES
    ('fest.judging.coordinate', 'judging', 'Coordinate judging lineups, waiting rooms, queue order, team contacts, and internal leaderboards', ARRAY['owner', 'organiser', 'volunteer'])
ON CONFLICT (key) DO NOTHING;

-- Grant fest.judging.coordinate to existing owner, organiser, and volunteer system groups (never judge/participant).
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.judging.coordinate'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name IN ('owner', 'organiser', 'volunteer')
ON CONFLICT (group_id, permission_key) DO NOTHING;

-- Per-track waiting room override (falls back to round waiting_room when empty or no tracks).
ALTER TABLE event_tracks
    ADD COLUMN IF NOT EXISTS waiting_room TEXT NOT NULL DEFAULT '';

-- Round-level queue, ETA, lineup visibility, and leaderboard preferences.
ALTER TABLE event_judging_rounds
    ADD COLUMN IF NOT EXISTS expected_minutes_per_team INT NOT NULL DEFAULT 10
        CHECK (expected_minutes_per_team >= 1 AND expected_minutes_per_team <= 240),
    ADD COLUMN IF NOT EXISTS on_call_count INT NOT NULL DEFAULT 2
        CHECK (on_call_count >= 0 AND on_call_count <= 50),
    ADD COLUMN IF NOT EXISTS waiting_room TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS lineup_published BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS leaderboard_visibility TEXT NOT NULL DEFAULT 'organisers_only'
        CHECK (leaderboard_visibility IN ('organisers_only', 'public')),
    ADD COLUMN IF NOT EXISTS leaderboard_live BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS ranking_metric TEXT NOT NULL DEFAULT 'avg'
        CHECK (ranking_metric IN ('avg', 'sum')),
    ADD COLUMN IF NOT EXISTS tie_breaker_mode TEXT NOT NULL DEFAULT 'competition'
        CHECK (tie_breaker_mode IN ('competition', 'dense', 'row_number')),
    ADD COLUMN IF NOT EXISTS public_leaderboard_token TEXT UNIQUE;

-- Queue ordering & live judging status on panel entries.
ALTER TABLE judging_panel_entries
    ADD COLUMN IF NOT EXISTS queue_position INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS queue_status TEXT NOT NULL DEFAULT 'waiting'
        CHECK (queue_status IN ('waiting', 'on_call', 'in_progress', 'completed', 'skipped')),
    ADD COLUMN IF NOT EXISTS started_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS completed_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_judging_panel_entries_queue
    ON judging_panel_entries (panel_id, queue_position ASC, created_at ASC);

-- 1. Round Rubrics (simple added or weighted out of configurable target_max_score)
CREATE TABLE IF NOT EXISTS judging_rubrics (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id             UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id            UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    round_id            UUID NOT NULL UNIQUE REFERENCES event_judging_rounds(id) ON DELETE CASCADE,
    scoring_mode        TEXT NOT NULL DEFAULT 'simple'
                        CHECK (scoring_mode IN ('simple', 'weighted')),
    target_max_score    NUMERIC(8,2) NOT NULL DEFAULT 100.00
                        CHECK (target_max_score > 0),
    allow_empty_default BOOLEAN NOT NULL DEFAULT FALSE,
    negative_marking    BOOLEAN NOT NULL DEFAULT FALSE,
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 2. Rubric Criteria (decimals supported; per-criterion min/max/weight/empty-default)
CREATE TABLE IF NOT EXISTS judging_rubric_criteria (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rubric_id     UUID NOT NULL REFERENCES judging_rubrics(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    min_score     NUMERIC(8,2) NOT NULL DEFAULT 0.00,
    max_score     NUMERIC(8,2) NOT NULL CHECK (max_score > 0),
    weight        NUMERIC(8,2) NOT NULL DEFAULT 1.00 CHECK (weight >= 0),
    allow_empty   BOOLEAN NOT NULL DEFAULT FALSE,
    default_value NUMERIC(8,2) NOT NULL DEFAULT 0.00,
    sort_order    INT NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_rubric_criterion_bounds CHECK (min_score < max_score)
);

CREATE INDEX IF NOT EXISTS idx_judging_rubric_criteria_rubric
    ON judging_rubric_criteria (rubric_id, sort_order ASC, created_at ASC);

-- 3. Judge Scorecards (1 per judge per panel entry; tracks non-enforced timing for analytics)
CREATE TABLE IF NOT EXISTS judging_scorecards (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id          UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id         UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    round_id         UUID NOT NULL REFERENCES event_judging_rounds(id) ON DELETE CASCADE,
    panel_id         UUID NOT NULL REFERENCES judging_panels(id) ON DELETE CASCADE,
    panel_entry_id   UUID NOT NULL REFERENCES judging_panel_entries(id) ON DELETE CASCADE,
    judge_user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status           TEXT NOT NULL DEFAULT 'draft'
                     CHECK (status IN ('draft', 'submitted')),
    total_score      NUMERIC(10,4) NOT NULL DEFAULT 0,
    notes            TEXT NOT NULL DEFAULT '',
    started_at       TIMESTAMPTZ,
    submitted_at     TIMESTAMPTZ,
    duration_seconds INT NOT NULL DEFAULT 0 CHECK (duration_seconds >= 0),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (panel_entry_id, judge_user_id)
);

CREATE INDEX IF NOT EXISTS idx_judging_scorecards_round
    ON judging_scorecards (round_id, status);
CREATE INDEX IF NOT EXISTS idx_judging_scorecards_panel_judge
    ON judging_scorecards (panel_id, judge_user_id);

-- 4. Per-Criterion Scores inside a Scorecard
CREATE TABLE IF NOT EXISTS judging_criterion_scores (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    scorecard_id    UUID NOT NULL REFERENCES judging_scorecards(id) ON DELETE CASCADE,
    criterion_id    UUID NOT NULL REFERENCES judging_rubric_criteria(id) ON DELETE CASCADE,
    raw_value       NUMERIC(8,2),
    effective_value NUMERIC(8,2) NOT NULL,
    was_empty       BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (scorecard_id, criterion_id)
);

CREATE INDEX IF NOT EXISTS idx_judging_criterion_scores_scorecard
    ON judging_criterion_scores (scorecard_id);
CREATE INDEX IF NOT EXISTS idx_judging_criterion_scores_criterion
    ON judging_criterion_scores (criterion_id);
