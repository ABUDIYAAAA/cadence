package hospitality

import (
	"context"
	"fmt"
	"time"
)

// PendingBudgetApproval represents a hospitality budget item awaiting approval or revision.
type PendingBudgetApproval struct {
	ID          string
	Title       string
	GuestName   string
	GuestID     string
	Amount      float64
	Status      string
	RequestedBy *string
	CreatedAt   time.Time
}

// GuestSearchResult is a compact hospitality guest projection returned by global search.
type GuestSearchResult struct {
	ID           string
	Name         string
	Organization string
}

// ListPendingBudgetApprovals returns hospitality budget items awaiting approval or revision in festID.
func (r *Repository) ListPendingBudgetApprovals(ctx context.Context, festID string) ([]PendingBudgetApproval, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.id::text, b.title, COALESCE(g.name, ''), b.guest_id::text,
		       b.amount::float8, b.status, b.created_by::text, b.created_at
		FROM hospitality_budget_items b
		JOIN hospitality_guests g ON g.id = b.guest_id
		WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
		ORDER BY b.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending hospitality budget approvals: %w", err)
	}
	defer rows.Close()

	out := make([]PendingBudgetApproval, 0)
	for rows.Next() {
		var it PendingBudgetApproval
		if err := rows.Scan(&it.ID, &it.Title, &it.GuestName, &it.GuestID, &it.Amount, &it.Status, &it.RequestedBy, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pending hospitality budget approval: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending hospitality budget approvals: %w", err)
	}
	return out, nil
}

// SearchGuests searches hospitality guests in festID using an escaped ILIKE pattern.
func (r *Repository) SearchGuests(ctx context.Context, festID, pattern string, limit int) ([]GuestSearchResult, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, name, COALESCE(organization, '')
		FROM hospitality_guests
		WHERE fest_id = $1::uuid
		  AND (name ILIKE $2 ESCAPE '\' OR organization ILIKE $2 ESCAPE '\' OR email ILIKE $2 ESCAPE '\')
		ORDER BY name ASC
		LIMIT $3
	`, festID, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search hospitality guests: %w", err)
	}
	defer rows.Close()

	out := make([]GuestSearchResult, 0)
	for rows.Next() {
		var it GuestSearchResult
		if err := rows.Scan(&it.ID, &it.Name, &it.Organization); err != nil {
			return nil, fmt.Errorf("scan guest search result: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate guest search results: %w", err)
	}
	return out, nil
}
