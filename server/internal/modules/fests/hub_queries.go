package fests

import (
	"context"
	"fmt"
	"time"
)

// PendingAnnouncementApproval represents a fest announcement awaiting approval.
type PendingAnnouncementApproval struct {
	ID          string
	Title       string
	Category    string
	Status      string
	RequestedBy *string
	CreatedAt   time.Time
}

// MemberSearchResult is a compact projection of a fest member for global search.
type MemberSearchResult struct {
	ID    string
	Name  string
	Email string
}

// ListPendingAnnouncementApprovals returns fest announcements in pending_approval status.
func (r *Repository) ListPendingAnnouncementApprovals(ctx context.Context, festID string) ([]PendingAnnouncementApproval, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, title, category, status, created_by::text, created_at
		FROM fest_announcements
		WHERE fest_id = $1::uuid AND status = 'pending_approval'
		ORDER BY created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending fest announcement approvals: %w", err)
	}
	defer rows.Close()

	out := make([]PendingAnnouncementApproval, 0)
	for rows.Next() {
		var it PendingAnnouncementApproval
		if err := rows.Scan(&it.ID, &it.Title, &it.Category, &it.Status, &it.RequestedBy, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pending fest announcement approval: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending fest announcement approvals: %w", err)
	}
	return out, nil
}

// SearchMembers searches fest members by email or display name using an escaped ILIKE pattern.
func (r *Repository) SearchMembers(ctx context.Context, festID, pattern string, limit int) ([]MemberSearchResult, error) {
	rows, err := r.db.Query(ctx, `
		SELECT fm.id::text, COALESCE(NULLIF(fm.invited_name, ''), u.name, fm.email), fm.email
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.fest_id = $1::uuid
		  AND (fm.email ILIKE $2 ESCAPE '\' OR COALESCE(fm.invited_name, '') ILIKE $2 ESCAPE '\' OR COALESCE(u.name, '') ILIKE $2 ESCAPE '\')
		ORDER BY fm.email ASC
		LIMIT $3
	`, festID, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search fest members: %w", err)
	}
	defer rows.Close()

	out := make([]MemberSearchResult, 0)
	for rows.Next() {
		var it MemberSearchResult
		if err := rows.Scan(&it.ID, &it.Name, &it.Email); err != nil {
			return nil, fmt.Errorf("scan member search result: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate member search results: %w", err)
	}
	return out, nil
}
