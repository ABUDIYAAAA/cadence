package tasks

import (
	"context"
	"fmt"
	"time"
)

// DashboardTask is a compact task projection for the participant hub.
type DashboardTask struct {
	ID       string
	Title    string
	Status   string
	Priority string
	Deadline *time.Time
}

// PendingBudgetApproval represents a task budget item awaiting approval or revision.
type PendingBudgetApproval struct {
	ID          string
	Title       string
	TaskTitle   string
	TaskID      string
	Amount      float64
	Status      string
	RequestedBy *string
	CreatedAt   time.Time
}

// TaskSearchResult is a compact task projection returned by global search.
type TaskSearchResult struct {
	ID     string
	Title  string
	Status string
}

// ListUserDashboardTasks returns tasks in festID assigned to userID.
func (r *Repository) ListUserDashboardTasks(ctx context.Context, festID, userID string) ([]DashboardTask, error) {
	rows, err := r.db.Query(ctx, `
		SELECT tk.id::text, tk.title, tk.status, tk.priority, tk.deadline
		FROM fest_tasks tk
		JOIN fest_task_assignees ta ON ta.task_id = tk.id
		JOIN fest_members fm ON fm.id = ta.member_id
		WHERE tk.fest_id = $1::uuid AND fm.user_id = $2::uuid
		ORDER BY tk.deadline ASC NULLS LAST, tk.created_at DESC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list user dashboard tasks: %w", err)
	}
	defer rows.Close()

	out := make([]DashboardTask, 0)
	for rows.Next() {
		var item DashboardTask
		if err := rows.Scan(&item.ID, &item.Title, &item.Status, &item.Priority, &item.Deadline); err != nil {
			return nil, fmt.Errorf("scan user dashboard task: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user dashboard tasks: %w", err)
	}
	return out, nil
}

// ListPendingBudgetApprovals returns task budget items awaiting approval or revision in festID.
func (r *Repository) ListPendingBudgetApprovals(ctx context.Context, festID string) ([]PendingBudgetApproval, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.id::text, b.title, COALESCE(t.title, ''), b.task_id::text,
		       b.amount::float8, b.status, b.created_by::text, b.created_at
		FROM task_budget_items b
		JOIN fest_tasks t ON t.id = b.task_id
		WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
		ORDER BY b.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending task budget approvals: %w", err)
	}
	defer rows.Close()

	out := make([]PendingBudgetApproval, 0)
	for rows.Next() {
		var it PendingBudgetApproval
		if err := rows.Scan(&it.ID, &it.Title, &it.TaskTitle, &it.TaskID, &it.Amount, &it.Status, &it.RequestedBy, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pending task budget approval: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending task budget approvals: %w", err)
	}
	return out, nil
}

// CountOverdueTasksForEvent returns the count of open overdue tasks linked to eventID.
func (r *Repository) CountOverdueTasksForEvent(ctx context.Context, festID, eventID string) (int, error) {
	var count int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM fest_tasks
		WHERE fest_id = $1::uuid
		  AND linked_type = 'event' AND linked_id = $2::uuid
		  AND status NOT IN ('done', 'cancelled')
		  AND deadline IS NOT NULL AND deadline < CURRENT_TIMESTAMP
	`, festID, eventID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count overdue tasks for event: %w", err)
	}
	return count, nil
}

// SearchTasks searches tasks in festID using an escaped ILIKE pattern.
func (r *Repository) SearchTasks(ctx context.Context, festID, pattern string, limit int) ([]TaskSearchResult, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, title, status
		FROM fest_tasks
		WHERE fest_id = $1::uuid
		  AND (title ILIKE $2 ESCAPE '\' OR description ILIKE $2 ESCAPE '\')
		ORDER BY updated_at DESC
		LIMIT $3
	`, festID, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search tasks: %w", err)
	}
	defer rows.Close()

	out := make([]TaskSearchResult, 0)
	for rows.Next() {
		var it TaskSearchResult
		if err := rows.Scan(&it.ID, &it.Title, &it.Status); err != nil {
			return nil, fmt.Errorf("scan task search result: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate task search results: %w", err)
	}
	return out, nil
}
