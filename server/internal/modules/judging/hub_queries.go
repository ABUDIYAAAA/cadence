package judging

import (
	"context"
	"fmt"
)

// DashboardPanel is a compact panel assignment projection for the participant hub.
type DashboardPanel struct {
	PanelID   string
	PanelName string
	Venue     string
	RoundID   string
	RoundName string
	EventID   string
	EventSlug string
	EventName string
}

// EventRubricReadiness summarizes judging round and rubric coverage for an event.
type EventRubricReadiness struct {
	RoundCount          int
	RoundsMissingRubric int
}

// ListUserDashboardPanels returns non-draft judging panels in festID assigned to userID.
func (r *Repository) ListUserDashboardPanels(ctx context.Context, festID, userID string) ([]DashboardPanel, error) {
	rows, err := r.db.Query(ctx, `
		SELECT p.id::text, p.name, p.venue, rd.id::text, rd.name,
		       e.id::text, e.slug, e.name
		FROM judging_panel_judges pj
		JOIN judging_panels p ON p.id = pj.panel_id
		JOIN event_judging_rounds rd ON rd.id = p.round_id
		JOIN events e ON e.id = rd.event_id
		WHERE e.fest_id = $1::uuid AND pj.user_id = $2::uuid AND rd.status <> 'draft'
		ORDER BY rd.round_order ASC, p.name ASC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list user dashboard judging panels: %w", err)
	}
	defer rows.Close()

	out := make([]DashboardPanel, 0)
	for rows.Next() {
		var item DashboardPanel
		if err := rows.Scan(
			&item.PanelID, &item.PanelName, &item.Venue,
			&item.RoundID, &item.RoundName,
			&item.EventID, &item.EventSlug, &item.EventName,
		); err != nil {
			return nil, fmt.Errorf("scan user dashboard judging panel: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user dashboard judging panels: %w", err)
	}
	return out, nil
}

// GetEventRubricReadiness counts total rounds and rounds lacking any rubric criterion.
// Criteria belong to judging_rubrics (via rubric_id), which links to event_judging_rounds (via round_id).
func (r *Repository) GetEventRubricReadiness(ctx context.Context, eventID string) (EventRubricReadiness, error) {
	var res EventRubricReadiness
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)::int,
		       COUNT(*) FILTER (
		           WHERE NOT EXISTS (
		               SELECT 1
		               FROM judging_rubrics jr
		               JOIN judging_rubric_criteria c ON c.rubric_id = jr.id
		               WHERE jr.round_id = rd.id
		           )
		       )::int
		FROM event_judging_rounds rd
		WHERE rd.event_id = $1::uuid
	`, eventID).Scan(&res.RoundCount, &res.RoundsMissingRubric); err != nil {
		return EventRubricReadiness{}, fmt.Errorf("get event rubric readiness: %w", err)
	}
	return res, nil
}
