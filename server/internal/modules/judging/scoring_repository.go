package judging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// --- Rubrics ---

func (r *Repository) GetRubricByRound(ctx context.Context, roundID string) (*Rubric, error) {
	var rub Rubric
	rub.Criteria = []RubricCriterion{}
	err := r.db.QueryRow(ctx, `
		SELECT id::text, fest_id::text, event_id::text, round_id::text,
		       scoring_mode, target_max_score::float8, allow_empty_default, negative_marking,
		       created_by::text, created_at, updated_at
		FROM judging_rubrics
		WHERE round_id = $1::uuid
	`, roundID).Scan(
		&rub.ID, &rub.FestID, &rub.EventID, &rub.RoundID,
		&rub.ScoringMode, &rub.TargetMaxScore, &rub.AllowEmptyDefault, &rub.NegativeMarking,
		&rub.CreatedBy, &rub.CreatedAt, &rub.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRubricNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get rubric: %w", err)
	}

	cRows, err := r.db.Query(ctx, `
		SELECT id::text, rubric_id::text, name, description,
		       min_score::float8, max_score::float8, weight::float8,
		       allow_empty, default_value::float8, sort_order, created_at, updated_at
		FROM judging_rubric_criteria
		WHERE rubric_id = $1::uuid
		ORDER BY sort_order ASC, created_at ASC
	`, rub.ID)
	if err != nil {
		return nil, fmt.Errorf("list rubric criteria: %w", err)
	}
	defer cRows.Close()

	for cRows.Next() {
		var c RubricCriterion
		if err := cRows.Scan(
			&c.ID, &c.RubricID, &c.Name, &c.Description,
			&c.MinScore, &c.MaxScore, &c.Weight,
			&c.AllowEmpty, &c.DefaultValue, &c.SortOrder, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rub.Criteria = append(rub.Criteria, c)
	}
	return &rub, cRows.Err()
}

func (r *Repository) UpsertRubric(ctx context.Context, rub Rubric) (*Rubric, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: lock parent round FOR UPDATE before checking lock flags or scorecards.
	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM event_judging_rounds
		WHERE id = $1::uuid
		FOR UPDATE
	`, rub.RoundID).Scan(&roundLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoundNotFound
		}
		return nil, fmt.Errorf("lock round for rubric upsert: %w", err)
	}
	if roundLocked {
		return nil, ErrScoresLocked
	}

	// Block destructive criterion replacement (which cascades to judging_criterion_scores)
	// whenever any submitted scorecard already exists for this round.
	var hasSubmitted bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM judging_scorecards WHERE round_id = $1::uuid AND status = 'submitted')
	`, rub.RoundID).Scan(&hasSubmitted); err != nil {
		return nil, fmt.Errorf("check submitted scorecards: %w", err)
	}
	if hasSubmitted {
		return nil, ErrScoresLocked
	}

	var rubricID string
	err = tx.QueryRow(ctx, `
		INSERT INTO judging_rubrics (
			fest_id, event_id, round_id, scoring_mode, target_max_score,
			allow_empty_default, negative_marking, created_by
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::uuid)
		ON CONFLICT (round_id)
		DO UPDATE SET scoring_mode = EXCLUDED.scoring_mode,
		              target_max_score = EXCLUDED.target_max_score,
		              allow_empty_default = EXCLUDED.allow_empty_default,
		              negative_marking = EXCLUDED.negative_marking,
		              updated_at = CURRENT_TIMESTAMP
		RETURNING id::text
	`, rub.FestID, rub.EventID, rub.RoundID, rub.ScoringMode, rub.TargetMaxScore,
		rub.AllowEmptyDefault, rub.NegativeMarking, rub.CreatedBy,
	).Scan(&rubricID)
	if err != nil {
		return nil, fmt.Errorf("upsert rubric: %w", err)
	}

	// Replace criteria cleanly.
	if _, err := tx.Exec(ctx, `DELETE FROM judging_rubric_criteria WHERE rubric_id = $1::uuid`, rubricID); err != nil {
		return nil, fmt.Errorf("clear rubric criteria: %w", err)
	}
	for idx, c := range rub.Criteria {
		sortOrder := c.SortOrder
		if sortOrder == 0 {
			sortOrder = idx + 1
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO judging_rubric_criteria (
				rubric_id, name, description, min_score, max_score, weight,
				allow_empty, default_value, sort_order
			)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9)
		`, rubricID, c.Name, c.Description, c.MinScore, c.MaxScore, c.Weight,
			c.AllowEmpty, c.DefaultValue, sortOrder,
		); err != nil {
			return nil, fmt.Errorf("insert rubric criterion: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return r.GetRubricByRound(ctx, rub.RoundID)
}

// --- Queue & Lineup ---

func (r *Repository) ReorderPanelQueue(ctx context.Context, roundID, panelID string, orderedEntryIDs []string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for idx, entryID := range orderedEntryIDs {
		if _, err := tx.Exec(ctx, `
			UPDATE judging_panel_entries
			SET queue_position = $4, updated_at = CURRENT_TIMESTAMP
			WHERE round_id = $1::uuid AND panel_id = $2::uuid AND id = $3::uuid
		`, roundID, panelID, entryID, idx+1); err != nil {
			return fmt.Errorf("reorder queue entry: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) UpdatePanelEntryQueueStatus(ctx context.Context, roundID, panelID, entryID, status string) error {
	now := time.Now().UTC()
	var startedAt, completedAt *time.Time
	if status == QueueStatusInProgress {
		startedAt = &now
	}
	if status == QueueStatusCompleted {
		completedAt = &now
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE judging_panel_entries
		SET queue_status = $4,
		    started_at = CASE
		        WHEN $4 = 'waiting' THEN NULL
		        WHEN $4 = 'on_call' THEN NULL
		        ELSE COALESCE($5, started_at)
		    END,
		    completed_at = CASE
		        WHEN $4 IN ('waiting', 'on_call', 'in_progress') THEN NULL
		        ELSE COALESCE($6, completed_at)
		    END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE round_id = $1::uuid AND panel_id = $2::uuid AND id = $3::uuid
	`, roundID, panelID, entryID, status, startedAt, completedAt)
	if err != nil {
		return fmt.Errorf("update queue status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEntryNotFound
	}
	return nil
}

// ListTeamMembersMap loads member names & emails for all teams in an event via the events owner seam.
func (r *Repository) ListTeamMembersMap(ctx context.Context, eventID string) (map[string][]TeamMemberContact, error) {
	if r.readers.ListTeamMembersMap != nil {
		return r.readers.ListTeamMembersMap(ctx, eventID)
	}
	return nil, errors.New("judging: ListTeamMembersMap seam reader not wired")
}

// ListUserTeamIDsInEvent returns team IDs that userID belongs to in eventID via the events owner seam.
func (r *Repository) ListUserTeamIDsInEvent(ctx context.Context, eventID, userID string) (map[string]bool, error) {
	if r.readers.ListUserTeamIDsInEvent != nil {
		return r.readers.ListUserTeamIDsInEvent(ctx, eventID, userID)
	}
	return nil, errors.New("judging: ListUserTeamIDsInEvent seam reader not wired")
}

// --- Scorecards ---

func (r *Repository) GetPanelEntryByID(ctx context.Context, roundID, panelID, entryID string) (*PanelEntry, error) {
	var item PanelEntry
	err := r.db.QueryRow(ctx, `
		SELECT pe.id::text, pe.round_id::text, pe.panel_id::text, p.name,
		       pe.team_id::text, COALESCE(t.name, ''),
		       pe.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       pe.queue_position, pe.queue_status, pe.started_at, pe.completed_at,
		       pe.scores_locked, pe.scores_locked_reason, pe.scores_locked_by::text, pe.scores_locked_at,
		       pe.assigned_via, pe.assigned_by::text, pe.created_at, pe.updated_at
		FROM judging_panel_entries pe
		JOIN judging_panels p ON p.id = pe.panel_id
		LEFT JOIN event_teams t ON t.id = pe.team_id
		LEFT JOIN users u ON u.id = pe.user_id
		WHERE pe.round_id = $1::uuid AND pe.panel_id = $2::uuid AND pe.id = $3::uuid
	`, roundID, panelID, entryID).Scan(
		&item.ID, &item.RoundID, &item.PanelID, &item.PanelName,
		&item.TeamID, &item.TeamName,
		&item.UserID, &item.UserName, &item.UserEmail,
		&item.QueuePosition, &item.QueueStatus, &item.StartedAt, &item.CompletedAt,
		&item.ScoresLocked, &item.ScoresLockedReason, &item.ScoresLockedBy, &item.ScoresLockedAt,
		&item.AssignedVia, &item.AssignedBy, &item.CreatedAt, &item.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEntryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get panel entry: %w", err)
	}
	return &item, nil
}

// StartScorecardTimer creates a draft scorecard with started_at = NOW() if one does not exist yet
// (or sets started_at if it was NULL) for non-enforced countdown & timing analytics.
func (r *Repository) DeleteRubric(ctx context.Context, roundID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM event_judging_rounds
		WHERE id = $1::uuid
		FOR UPDATE
	`, roundID).Scan(&roundLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoundNotFound
		}
		return fmt.Errorf("lock round for rubric delete: %w", err)
	}
	if roundLocked {
		return ErrScoresLocked
	}
	var hasSubmitted bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM judging_scorecards WHERE round_id = $1::uuid AND status = 'submitted')
	`, roundID).Scan(&hasSubmitted); err != nil {
		return fmt.Errorf("check submitted scorecards for rubric delete: %w", err)
	}
	if hasSubmitted {
		return ErrScoresLocked
	}
	if _, err := tx.Exec(ctx, `DELETE FROM judging_scorecards WHERE round_id = $1::uuid AND status = 'draft'`, roundID); err != nil {
		return fmt.Errorf("clear draft scorecards for rubric reset: %w", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM judging_rubrics WHERE round_id = $1::uuid`, roundID)
	if err != nil {
		return fmt.Errorf("delete rubric: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRubricNotFound
	}
	return tx.Commit(ctx)
}

// IsJudgeParticipantInEntry checks conflict-of-interest: whether judgeUserID is the solo
// registrant or a member of the team assigned to panelEntryID.
func (r *Repository) IsJudgeParticipantInEntry(ctx context.Context, panelEntryID, judgeUserID string) (bool, error) {
	var conflict bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM judging_panel_entries pe
			WHERE pe.id = $1::uuid
			  AND (
			      pe.user_id = $2::uuid
			      OR (pe.team_id IS NOT NULL AND EXISTS (
			          SELECT 1 FROM event_team_members tm
			          WHERE tm.team_id = pe.team_id AND tm.user_id = $2::uuid
			      ))
			  )
		)
	`, panelEntryID, judgeUserID).Scan(&conflict)
	if err != nil {
		return false, fmt.Errorf("check judge conflict of interest: %w", err)
	}
	return conflict, nil
}

func (r *Repository) StartScorecardTimer(ctx context.Context, festID, eventID, roundID, panelID, panelEntryID, judgeUserID string) (*Scorecard, error) {
	now := time.Now().UTC()
	var scID string
	err := r.db.QueryRow(ctx, `
		INSERT INTO judging_scorecards (
			fest_id, event_id, round_id, panel_id, panel_entry_id, judge_user_id, status, started_at
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, 'draft', $7)
		ON CONFLICT (panel_entry_id, judge_user_id)
		DO UPDATE SET started_at = COALESCE(judging_scorecards.started_at, EXCLUDED.started_at),
		              updated_at = CURRENT_TIMESTAMP
		RETURNING id::text
	`, festID, eventID, roundID, panelID, panelEntryID, judgeUserID, now).Scan(&scID)
	if err != nil {
		return nil, fmt.Errorf("start scorecard timer: %w", err)
	}
	return r.GetScorecardByID(ctx, scID)
}

func (r *Repository) UpsertScorecard(
	ctx context.Context,
	festID, eventID, roundID, panelID, panelEntryID, judgeUserID string,
	status, notes string,
	totalScore float64,
	explicitDuration *int,
	scores []ComputedCriterionScore,
) (*Scorecard, error) {
	return r.upsertScorecardTx(ctx, festID, eventID, roundID, panelID, panelEntryID, judgeUserID, status, notes, totalScore, explicitDuration, scores, false)
}

func (r *Repository) upsertScorecardTx(
	ctx context.Context,
	festID, eventID, roundID, panelID, panelEntryID, judgeUserID string,
	status, notes string,
	totalScore float64,
	explicitDuration *int,
	scores []ComputedCriterionScore,
	overrideLocked bool,
) (*Scorecard, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	now := time.Now().UTC()

	// Re-verify round status and lock flags inside the transaction to eliminate TOCTOU races.
	var roundStatus string
	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT status, scores_locked FROM event_judging_rounds
		WHERE id = $1::uuid
		FOR SHARE
	`, roundID).Scan(&roundStatus, &roundLocked); err != nil {
		return nil, fmt.Errorf("lock round for scorecard upsert: %w", err)
	}
	if roundStatus != RoundStatusActive {
		return nil, ErrRoundNotActive
	}
	if roundLocked && !overrideLocked {
		return nil, ErrScoresLocked
	}

	var entryLocked bool
	var entryQueueStatus string
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked, queue_status FROM judging_panel_entries
		WHERE id = $1::uuid
		FOR UPDATE
	`, panelEntryID).Scan(&entryLocked, &entryQueueStatus); err != nil {
		return nil, fmt.Errorf("lock panel entry for scorecard upsert: %w", err)
	}
	if entryQueueStatus == QueueStatusDisqualified {
		return nil, ErrInvalidQueueStatus
	}
	if entryLocked && !overrideLocked {
		return nil, ErrScoresLocked
	}

	var existingStarted *time.Time
	var existingStatus string
	if scanErr := tx.QueryRow(ctx, `
		SELECT started_at, status FROM judging_scorecards
		WHERE panel_entry_id = $1::uuid AND judge_user_id = $2::uuid
		FOR UPDATE
	`, panelEntryID, judgeUserID).Scan(&existingStarted, &existingStatus); scanErr == nil {
		if existingStatus == ScorecardStatusSubmitted && status == ScorecardStatusDraft && !overrideLocked {
			return nil, ErrScoresLocked
		}
	}

	durationSecs := 0
	if explicitDuration != nil && *explicitDuration >= 0 {
		durationSecs = *explicitDuration
	} else if existingStarted != nil {
		if d := int(now.Sub(*existingStarted).Seconds()); d > 0 {
			durationSecs = d
		}
	}

	var submittedAt *time.Time
	if status == ScorecardStatusSubmitted {
		submittedAt = &now
	}

	var scID string
	err = tx.QueryRow(ctx, `
		INSERT INTO judging_scorecards (
			fest_id, event_id, round_id, panel_id, panel_entry_id, judge_user_id,
			status, total_score, notes, started_at, submitted_at, duration_seconds
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, $7, $8, $9, COALESCE($10, $11), $12, $13)
		ON CONFLICT (panel_entry_id, judge_user_id)
		DO UPDATE SET status = EXCLUDED.status,
		              total_score = EXCLUDED.total_score,
		              notes = EXCLUDED.notes,
		              submitted_at = COALESCE(EXCLUDED.submitted_at, judging_scorecards.submitted_at),
		              duration_seconds = CASE WHEN EXCLUDED.duration_seconds > 0 THEN EXCLUDED.duration_seconds ELSE judging_scorecards.duration_seconds END,
		              updated_at = CURRENT_TIMESTAMP
		RETURNING id::text
	`, festID, eventID, roundID, panelID, panelEntryID, judgeUserID,
		status, totalScore, notes, existingStarted, now, submittedAt, durationSecs,
	).Scan(&scID)
	if err != nil {
		return nil, fmt.Errorf("upsert scorecard: %w", err)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM judging_criterion_scores WHERE scorecard_id = $1::uuid`, scID); err != nil {
		return nil, fmt.Errorf("clear criterion scores: %w", err)
	}
	for _, cs := range scores {
		if _, err := tx.Exec(ctx, `
			INSERT INTO judging_criterion_scores (scorecard_id, criterion_id, raw_value, effective_value, was_empty)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5)
		`, scID, cs.CriterionID, cs.RawValue, cs.EffectiveValue, cs.WasEmpty); err != nil {
			return nil, fmt.Errorf("insert criterion score: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return r.GetScorecardByID(ctx, scID)
}

func (r *Repository) GetScorecardByID(ctx context.Context, scorecardID string) (*Scorecard, error) {
	var sc Scorecard
	sc.Criteria = []CriterionScore{}
	err := r.db.QueryRow(ctx, `
		SELECT sc.id::text, sc.round_id::text, sc.panel_id::text, sc.panel_entry_id::text,
		       sc.judge_user_id::text, COALESCE(u.name, ''), sc.source, sc.status, sc.total_score::float8,
		       sc.notes, sc.started_at, sc.submitted_at, sc.duration_seconds, sc.updated_at
		FROM judging_scorecards sc
		LEFT JOIN users u ON u.id = sc.judge_user_id
		WHERE sc.id = $1::uuid
	`, scorecardID).Scan(
		&sc.ID, &sc.RoundID, &sc.PanelID, &sc.PanelEntryID,
		&sc.JudgeUserID, &sc.JudgeName, &sc.Source, &sc.Status, &sc.TotalScore,
		&sc.Notes, &sc.StartedAt, &sc.SubmittedAt, &sc.DurationSeconds, &sc.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEntryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get scorecard: %w", err)
	}

	rows, err := r.db.Query(ctx, `
		SELECT cs.criterion_id::text, COALESCE(c.name, ''), cs.raw_value::float8, cs.effective_value::float8, cs.was_empty
		FROM judging_criterion_scores cs
		LEFT JOIN judging_rubric_criteria c ON c.id = cs.criterion_id
		WHERE cs.scorecard_id = $1::uuid
		ORDER BY c.sort_order ASC
	`, sc.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cs CriterionScore
		if err := rows.Scan(&cs.CriterionID, &cs.CriterionName, &cs.RawValue, &cs.EffectiveValue, &cs.WasEmpty); err != nil {
			return nil, err
		}
		sc.Criteria = append(sc.Criteria, cs)
	}
	return &sc, rows.Err()
}

func (r *Repository) ListPanelScorecards(ctx context.Context, panelID string, onlyJudgeID string) ([]Scorecard, error) {
	q := `
		SELECT sc.id::text, sc.round_id::text, sc.panel_id::text, sc.panel_entry_id::text,
		       sc.judge_user_id::text, COALESCE(u.name, ''), sc.source, sc.status, sc.total_score::float8,
		       sc.notes, sc.started_at, sc.submitted_at, sc.duration_seconds, sc.updated_at
		FROM judging_scorecards sc
		LEFT JOIN users u ON u.id = sc.judge_user_id
		WHERE sc.panel_id = $1::uuid
	`
	args := []any{panelID}
	if onlyJudgeID != "" {
		q += ` AND sc.judge_user_id = $2::uuid`
		args = append(args, onlyJudgeID)
	}
	q += ` ORDER BY sc.updated_at DESC`

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list panel scorecards: %w", err)
	}
	defer rows.Close()

	out := make([]Scorecard, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var sc Scorecard
		sc.Criteria = []CriterionScore{}
		if err := rows.Scan(
			&sc.ID, &sc.RoundID, &sc.PanelID, &sc.PanelEntryID,
			&sc.JudgeUserID, &sc.JudgeName, &sc.Source, &sc.Status, &sc.TotalScore,
			&sc.Notes, &sc.StartedAt, &sc.SubmittedAt, &sc.DurationSeconds, &sc.UpdatedAt,
		); err != nil {
			return nil, err
		}
		byID[sc.ID] = len(out)
		out = append(out, sc)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}

	cRows, err := r.db.Query(ctx, `
		SELECT cs.scorecard_id::text, cs.criterion_id::text, COALESCE(c.name, ''),
		       cs.raw_value::float8, cs.effective_value::float8, cs.was_empty
		FROM judging_criterion_scores cs
		JOIN judging_scorecards sc ON sc.id = cs.scorecard_id
		LEFT JOIN judging_rubric_criteria c ON c.id = cs.criterion_id
		WHERE sc.panel_id = $1::uuid
		ORDER BY c.sort_order ASC
	`, panelID)
	if err != nil {
		return nil, err
	}
	defer cRows.Close()
	for cRows.Next() {
		var scID string
		var cs CriterionScore
		if err := cRows.Scan(&scID, &cs.CriterionID, &cs.CriterionName, &cs.RawValue, &cs.EffectiveValue, &cs.WasEmpty); err != nil {
			return nil, err
		}
		if idx, ok := byID[scID]; ok {
			out[idx].Criteria = append(out[idx].Criteria, cs)
		}
	}
	return out, cRows.Err()
}

// --- Analytics & Leaderboard Queries ---

type rawSubmittedScorecard struct {
	ScorecardID     string
	PanelEntryID    string
	PanelID         string
	PanelName       string
	TeamID          *string
	TeamName        string
	UserID          *string
	UserName        string
	TrackID         *string
	TrackName       string
	JudgeUserID     string
	JudgeName       string
	JudgeEmail      string
	TotalScore      float64
	DurationSeconds int
}

type rawCriterionRow struct {
	ScorecardID    string
	CriterionID    string
	CriterionName  string
	EffectiveValue float64
}

func (r *Repository) ListSubmittedScorecardsForRound(ctx context.Context, roundID string) ([]rawSubmittedScorecard, []rawCriterionRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT sc.id::text, sc.panel_entry_id::text, sc.panel_id::text, p.name,
		       pe.team_id::text, COALESCE(t.name, ''),
		       pe.user_id::text, COALESCE(u.name, ''),
		       rd.track_id::text, COALESCE(tr.name, ''),
		       sc.judge_user_id::text, COALESCE(ju.name, ''), COALESCE(ju.email, ''),
		       sc.total_score::float8, sc.duration_seconds
		FROM judging_scorecards sc
		JOIN judging_panel_entries pe ON pe.id = sc.panel_entry_id
		JOIN judging_panels p ON p.id = sc.panel_id
		JOIN event_judging_rounds rd ON rd.id = sc.round_id
		LEFT JOIN event_tracks tr ON tr.id = rd.track_id
		LEFT JOIN event_teams t ON t.id = pe.team_id
		LEFT JOIN users u ON u.id = pe.user_id
		LEFT JOIN users ju ON ju.id = sc.judge_user_id
		WHERE sc.round_id = $1::uuid
		  AND sc.status = 'submitted'
		  AND pe.queue_status <> 'disqualified'
		  AND (sc.source = 'csv_upload' OR EXISTS (
		      SELECT 1 FROM judging_panel_judges pj
		      WHERE pj.panel_id = sc.panel_id AND pj.user_id = sc.judge_user_id
		  ))
	`, roundID)
	if err != nil {
		return nil, nil, fmt.Errorf("list submitted scorecards for round: %w", err)
	}
	defer rows.Close()

	var cards []rawSubmittedScorecard
	for rows.Next() {
		var c rawSubmittedScorecard
		if err := rows.Scan(
			&c.ScorecardID, &c.PanelEntryID, &c.PanelID, &c.PanelName,
			&c.TeamID, &c.TeamName,
			&c.UserID, &c.UserName,
			&c.TrackID, &c.TrackName,
			&c.JudgeUserID, &c.JudgeName, &c.JudgeEmail,
			&c.TotalScore, &c.DurationSeconds,
		); err != nil {
			return nil, nil, err
		}
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	cRows, err := r.db.Query(ctx, `
		SELECT cs.scorecard_id::text, cs.criterion_id::text, COALESCE(c.name, ''), cs.effective_value::float8
		FROM judging_criterion_scores cs
		JOIN judging_scorecards sc ON sc.id = cs.scorecard_id
		JOIN judging_panel_entries pe ON pe.id = sc.panel_entry_id
		LEFT JOIN judging_rubric_criteria c ON c.id = cs.criterion_id
		WHERE sc.round_id = $1::uuid
		  AND sc.status = 'submitted'
		  AND pe.queue_status <> 'disqualified'
		  AND (sc.source = 'csv_upload' OR EXISTS (
		      SELECT 1 FROM judging_panel_judges pj
		      WHERE pj.panel_id = sc.panel_id AND pj.user_id = sc.judge_user_id
		  ))
	`, roundID)
	if err != nil {
		return nil, nil, err
	}
	defer cRows.Close()

	var crits []rawCriterionRow
	for cRows.Next() {
		var cr rawCriterionRow
		if err := cRows.Scan(&cr.ScorecardID, &cr.CriterionID, &cr.CriterionName, &cr.EffectiveValue); err != nil {
			return nil, nil, err
		}
		crits = append(crits, cr)
	}
	return cards, crits, cRows.Err()
}

func (r *Repository) RotatePublicLeaderboardToken(ctx context.Context, eventID, roundID string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate leaderboard token: %w", err)
	}
	token := "lb_" + hex.EncodeToString(b)
	tag, err := r.db.Exec(ctx, `
		UPDATE event_judging_rounds
		SET public_leaderboard_token = $3, updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid AND id = $2::uuid
	`, eventID, roundID, token)
	if err != nil {
		return "", fmt.Errorf("rotate public leaderboard token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", ErrRoundNotFound
	}
	return token, nil
}

func (r *Repository) GetRoundByPublicToken(ctx context.Context, token string) (*Round, error) {
	var rd Round
	err := r.db.QueryRow(ctx, `
		SELECT rd.id::text, rd.fest_id::text, rd.event_id::text,
		       rd.track_id::text, COALESCE(tr.name, ''), COALESCE(tr.waiting_room, ''),
		       rd.form_id::text, COALESCE(cf.title, ''),
		       rd.previous_round_id::text,
		       rd.name, rd.description, rd.round_type, rd.round_order, rd.status,
		       rd.start_time, rd.end_time, rd.submission_deadline,
		       rd.expected_minutes_per_team, rd.on_call_count, rd.waiting_room,
		       rd.lineup_published, rd.leaderboard_visibility, rd.leaderboard_live,
		       rd.ranking_metric, rd.tie_breaker_mode, rd.public_leaderboard_token,
		       rd.scores_locked, rd.scores_locked_by::text, rd.scores_locked_at,
		       (SELECT COUNT(*) FROM judging_panels p WHERE p.round_id = rd.id) AS panel_count,
		       (SELECT COUNT(*) FROM judging_panel_entries pe WHERE pe.round_id = rd.id) AS assigned_entry_count,
		       rd.created_by::text, rd.created_at, rd.updated_at
		FROM event_judging_rounds rd
		JOIN fests f ON f.id = rd.fest_id
		JOIN events e ON e.id = rd.event_id
		LEFT JOIN event_tracks tr ON tr.id = rd.track_id
		LEFT JOIN canvasflow_forms cf ON cf.id = rd.form_id
		WHERE rd.public_leaderboard_token = $1
		  AND rd.status <> 'draft'
		  AND f.status <> 'draft'
		  AND e.status IN ('published', 'completed', 'cancelled')
	`, token).Scan(
		&rd.ID, &rd.FestID, &rd.EventID,
		&rd.TrackID, &rd.TrackName, &rd.TrackWaitingRoom,
		&rd.FormID, &rd.FormTitle,
		&rd.PreviousRoundID,
		&rd.Name, &rd.Description, &rd.RoundType, &rd.RoundOrder, &rd.Status,
		&rd.StartTime, &rd.EndTime, &rd.SubmissionDeadline,
		&rd.ExpectedMinutesPerTeam, &rd.OnCallCount, &rd.WaitingRoom,
		&rd.LineupPublished, &rd.LeaderboardVisibility, &rd.LeaderboardLive,
		&rd.RankingMetric, &rd.TieBreakerMode, &rd.PublicLeaderboardToken,
		&rd.ScoresLocked, &rd.ScoresLockedBy, &rd.ScoresLockedAt,
		&rd.PanelCount, &rd.AssignedEntryCount,
		&rd.CreatedBy, &rd.CreatedAt, &rd.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRoundNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get round by public token: %w", err)
	}
	return &rd, nil
}
