package canvasflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ResponseAnswerSnapshot is the narrow answer payload returned to downstream consumers (e.g. judging).
type ResponseAnswerSnapshot struct {
	FieldID string `json:"fieldId"`
	Status  string `json:"status"`
	Value   any    `json:"value"`
}

// ResponseMatchSnapshot is the narrow response record used for cross-module matching.
type ResponseMatchSnapshot struct {
	ID              string
	ExternalID      *string
	TeamID          *string
	UserID          *string
	ShortlistStatus string
	Answers         []ResponseAnswerSnapshot
}

// FormBelongsToFest reports whether formID is owned by festID.
func (r *Repository) FormBelongsToFest(ctx context.Context, festID, formID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM canvasflow_forms WHERE fest_id = $1::uuid AND id = $2::uuid)
	`, festID, formID).Scan(&ok)
	return ok, err
}

// FormBelongsToEvent reports whether formID is owned by festID and explicitly linked to eventID.
func (r *Repository) FormBelongsToEvent(ctx context.Context, festID, eventID, formID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM canvasflow_forms
			WHERE fest_id = $1::uuid AND event_id = $2::uuid AND id = $3::uuid
		)
	`, festID, eventID, formID).Scan(&ok)
	return ok, err
}

// ListResponsesForMatching returns response metadata & answers for matching inside downstream modules.
func (r *Repository) ListResponsesForMatching(ctx context.Context, festID, formID string, onlyShortlisted bool) ([]ResponseMatchSnapshot, error) {
	q := `
		SELECT id::text, external_id, team_id::text, user_id::text, shortlist_status, answers_json
		FROM canvasflow_responses
		WHERE fest_id = $1::uuid AND form_id = $2::uuid
	`
	if onlyShortlisted {
		q += ` AND shortlist_status = 'shortlisted'`
	}
	q += ` ORDER BY submitted_at ASC`

	rows, err := r.db.Query(ctx, q, festID, formID)
	if err != nil {
		return nil, fmt.Errorf("list canvasflow responses for matching: %w", err)
	}
	defer rows.Close()

	out := make([]ResponseMatchSnapshot, 0)
	for rows.Next() {
		var row ResponseMatchSnapshot
		var rawAnswers []byte
		if err := rows.Scan(&row.ID, &row.ExternalID, &row.TeamID, &row.UserID, &row.ShortlistStatus, &rawAnswers); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawAnswers, &row.Answers)
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListSubmittedSubjectKeys returns the set of subject keys ("team:<id>" / "user:<id>") that submitted formID.
func (r *Repository) ListSubmittedSubjectKeys(ctx context.Context, festID, formID string) (map[string]bool, error) {
	rows, err := r.db.Query(ctx, `
		SELECT external_id, team_id::text, user_id::text
		FROM canvasflow_responses
		WHERE fest_id = $1::uuid AND form_id = $2::uuid
	`, festID, formID)
	if err != nil {
		return nil, fmt.Errorf("list submitted subject keys: %w", err)
	}
	defer rows.Close()

	out := make(map[string]bool)
	for rows.Next() {
		var extID, teamID, userID *string
		if err := rows.Scan(&extID, &teamID, &userID); err != nil {
			return nil, err
		}
		if teamID != nil && *teamID != "" {
			out["team:"+*teamID] = true
		}
		if userID != nil && *userID != "" {
			out["user:"+*userID] = true
		}
		if extID != nil && *extID != "" {
			ext := strings.TrimSpace(*extID)
			out["team:"+ext] = true
			out["user:"+ext] = true
		}
	}
	return out, rows.Err()
}
