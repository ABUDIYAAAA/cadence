package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrTaskNotFound    = errors.New("task not found")
	ErrSubtaskNotFound = errors.New("subtask not found")
	ErrCommentNotFound = errors.New("comment not found")
	ErrInvalidAssignee = errors.New("all task assignees must be organiser or volunteer members of this fest")
)

type Repository struct {
	db      *pgxpool.Pool
	auditor pkgAudit.Recorder
}

func NewRepository(db *pgxpool.Pool, auditor pkgAudit.Recorder) *Repository {
	return &Repository{
		db:      db,
		auditor: auditor,
	}
}

func (r *Repository) CreateTask(
	ctx context.Context,
	fest *fests.Fest,
	t Task,
	assigneeMemberIDs []string,
	subtasks []CreateSubtaskItem,
) (*Task, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create task tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var completedAt *time.Time
	var completedBy *string
	if t.Status == StatusDone {
		now := time.Now().UTC()
		completedAt = &now
		cb := t.CreatedBy
		completedBy = &cb
	}

	var out Task
	err = tx.QueryRow(ctx, `
		INSERT INTO fest_tasks (
			fest_id, title, description, status, priority, deadline,
			linked_type, linked_id, department_id, budget_type, budget_amount, actual_amount,
			completed_at, completed_by, created_by
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		RETURNING id, fest_id, title, description, status, priority, deadline,
		          linked_type, linked_id, department_id::text, budget_type, budget_amount, actual_amount,
		          completed_at, completed_by, COALESCE(created_by::text, ''), created_at, updated_at
	`,
		fest.ID, t.Title, t.Description, t.Status, t.Priority, t.Deadline,
		t.LinkedType, t.LinkedID, t.DepartmentID, t.BudgetType, t.BudgetAmount, t.ActualAmount,
		completedAt, completedBy, t.CreatedBy,
	).Scan(
		&out.ID, &out.FestID, &out.Title, &out.Description, &out.Status, &out.Priority, &out.Deadline,
		&out.LinkedType, &out.LinkedID, &out.DepartmentID, &out.BudgetType, &out.BudgetAmount, &out.ActualAmount,
		&out.CompletedAt, &out.CompletedBy, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert fest task: %w", err)
	}

	if err := replaceAssigneesTx(ctx, tx, fest.ID, fest.OwnerID, out.ID, assigneeMemberIDs); err != nil {
		return nil, err
	}
	for i, st := range subtasks {
		order := st.SortOrder
		if order == 0 {
			order = (i + 1) * 10
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO fest_task_subtasks (task_id, title, sort_order)
			VALUES ($1, $2, $3)
		`, out.ID, strings.TrimSpace(st.Title), order); err != nil {
			return nil, fmt.Errorf("insert initial subtask: %w", err)
		}
	}

	if err := hydrateTaskTx(ctx, tx, &out); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		meta := pkgAudit.FestTaskMetadata{FestID: fest.ID, Slug: fest.Slug, TaskID: out.ID, Title: out.Title, Status: out.Status}
		if out.LinkedType != nil {
			meta.LinkedType = *out.LinkedType
		}
		if out.LinkedID != nil {
			meta.LinkedID = *out.LinkedID
		}
		ev, err := pkgAudit.NewEvent(pkgAudit.ActionFestTaskCreated, pkgAudit.TargetFestTask, out.ID,
			fmt.Sprintf("Created task %s in fest %s", out.Title, fest.Name), meta)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record task create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create task tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) GetTaskByID(ctx context.Context, festID, taskID string) (*Task, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin get task tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out Task
	err = tx.QueryRow(ctx, `
		SELECT id, fest_id, title, description, status, priority, deadline,
		       linked_type, linked_id, department_id::text, budget_type, budget_amount, actual_amount,
		       completed_at, completed_by, COALESCE(created_by::text, ''), created_at, updated_at
		FROM fest_tasks
		WHERE id = $1 AND fest_id = $2
	`, taskID, festID).Scan(
		&out.ID, &out.FestID, &out.Title, &out.Description, &out.Status, &out.Priority, &out.Deadline,
		&out.LinkedType, &out.LinkedID, &out.DepartmentID, &out.BudgetType, &out.BudgetAmount, &out.ActualAmount,
		&out.CompletedAt, &out.CompletedBy, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, fmt.Errorf("get task by id: %w", err)
	}
	if err := hydrateTaskTx(ctx, tx, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *Repository) IsUserAssigned(ctx context.Context, festID, taskID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM fest_task_assignees ta
			JOIN fest_members fm ON fm.id = ta.member_id
			WHERE ta.task_id = $1
			  AND fm.fest_id = $2
			  AND fm.user_id = $3::uuid
		)
	`, taskID, festID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check task assignee: %w", err)
	}
	return ok, nil
}

func (r *Repository) ListTasks(ctx context.Context, festID string, f ListFilter) ([]Task, error) {
	limit, offset := clampPage(f.Limit, f.Offset)
	where := []string{"t.fest_id = $1"}
	args := []any{festID}
	idx := 2

	if f.Status != "" {
		where = append(where, fmt.Sprintf("t.status = $%d", idx))
		args = append(args, f.Status)
		idx++
	}
	if f.Priority != "" {
		where = append(where, fmt.Sprintf("t.priority = $%d", idx))
		args = append(args, f.Priority)
		idx++
	}
	if f.LinkedType != "" {
		where = append(where, fmt.Sprintf("t.linked_type = $%d", idx))
		args = append(args, f.LinkedType)
		idx++
	}
	if f.LinkedID != "" {
		where = append(where, fmt.Sprintf("t.linked_id = $%d::uuid", idx))
		args = append(args, f.LinkedID)
		idx++
	}
	if f.DepartmentID != "" {
		where = append(where, fmt.Sprintf("t.department_id = $%d::uuid", idx))
		args = append(args, f.DepartmentID)
		idx++
	}
	if f.AssigneeMemberID != "" {
		where = append(where, fmt.Sprintf("EXISTS(SELECT 1 FROM fest_task_assignees ta WHERE ta.task_id = t.id AND ta.member_id = $%d::uuid)", idx))
		args = append(args, f.AssigneeMemberID)
		idx++
	}
	if f.OnlyUserID != "" {
		where = append(where, fmt.Sprintf("EXISTS(SELECT 1 FROM fest_task_assignees ta JOIN fest_members fm ON fm.id = ta.member_id WHERE ta.task_id = t.id AND fm.user_id = $%d::uuid)", idx))
		args = append(args, f.OnlyUserID)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT t.id, t.fest_id, t.title, t.description, t.status, t.priority, t.deadline,
		       t.linked_type, t.linked_id, t.department_id::text, t.budget_type, t.budget_amount, t.actual_amount,
		       t.completed_at, t.completed_by, COALESCE(t.created_by::text, ''), t.created_at, t.updated_at
		FROM fest_tasks t
		WHERE %s
		ORDER BY (t.status = 'done') ASC, t.deadline ASC NULLS LAST, t.created_at DESC
		LIMIT $%d OFFSET $%d
	`, strings.Join(where, " AND "), idx, idx+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list fest tasks: %w", err)
	}
	defer rows.Close()

	tasks := make([]Task, 0)
	for rows.Next() {
		var t Task
		if err := rows.Scan(
			&t.ID, &t.FestID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.Deadline,
			&t.LinkedType, &t.LinkedID, &t.DepartmentID, &t.BudgetType, &t.BudgetAmount, &t.ActualAmount,
			&t.CompletedAt, &t.CompletedBy, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan fest task: %w", err)
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fest tasks: %w", err)
	}
	rows.Close()

	if len(tasks) == 0 {
		return tasks, nil
	}

	if err := r.batchHydrateTasks(ctx, tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

func (r *Repository) UpdateTask(
	ctx context.Context,
	fest *fests.Fest,
	t Task,
	actorID string,
	hasAssignees bool,
	assigneeMemberIDs []string,
) (*Task, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update task tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prevStatus string
	var prevDeadline *time.Time
	var prevCompletedAt *time.Time
	var prevCompletedBy *string
	err = tx.QueryRow(ctx, `
		SELECT status, deadline, completed_at, completed_by
		FROM fest_tasks
		WHERE id = $1 AND fest_id = $2
		FOR UPDATE
	`, t.ID, fest.ID).Scan(&prevStatus, &prevDeadline, &prevCompletedAt, &prevCompletedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, fmt.Errorf("lock fest task: %w", err)
	}

	completedAt := prevCompletedAt
	completedBy := prevCompletedBy
	if t.Status == StatusDone && prevStatus != StatusDone {
		now := time.Now().UTC()
		completedAt = &now
		cb := actorID
		completedBy = &cb
	} else if t.Status != StatusDone {
		completedAt = nil
		completedBy = nil
	}

	var out Task
	err = tx.QueryRow(ctx, `
		UPDATE fest_tasks
		SET title = $3,
		    description = $4,
		    status = $5,
		    priority = $6,
		    deadline = $7,
		    linked_type = $8,
		    linked_id = $9,
		    department_id = $10,
		    budget_type = $11,
		    budget_amount = $12,
		    actual_amount = $13,
		    completed_at = $14,
		    completed_by = $15,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND fest_id = $2
		RETURNING id, fest_id, title, description, status, priority, deadline,
		          linked_type, linked_id, department_id::text, budget_type, budget_amount, actual_amount,
		          completed_at, completed_by, COALESCE(created_by::text, ''), created_at, updated_at
	`,
		t.ID, fest.ID, t.Title, t.Description, t.Status, t.Priority, t.Deadline,
		t.LinkedType, t.LinkedID, t.DepartmentID, t.BudgetType, t.BudgetAmount, t.ActualAmount,
		completedAt, completedBy,
	).Scan(
		&out.ID, &out.FestID, &out.Title, &out.Description, &out.Status, &out.Priority, &out.Deadline,
		&out.LinkedType, &out.LinkedID, &out.DepartmentID, &out.BudgetType, &out.BudgetAmount, &out.ActualAmount,
		&out.CompletedAt, &out.CompletedBy, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("update fest task: %w", err)
	}

	if hasAssignees {
		if err := replaceAssigneesTx(ctx, tx, fest.ID, fest.OwnerID, out.ID, assigneeMemberIDs); err != nil {
			return nil, err
		}
	}
	// Reset deadline reminders whenever the task's deadline is rescheduled (SYS-LOW-06).
	deadlineChanged := (prevDeadline == nil) != (t.Deadline == nil) ||
		(prevDeadline != nil && t.Deadline != nil && !prevDeadline.Equal(*t.Deadline))
	if deadlineChanged {
		if _, err := tx.Exec(ctx, `DELETE FROM task_deadline_reminders_sent WHERE task_id = $1::uuid`, out.ID); err != nil {
			return nil, fmt.Errorf("reset task deadline reminders: %w", err)
		}
	}

	if err := hydrateTaskTx(ctx, tx, &out); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(pkgAudit.ActionFestTaskUpdated, pkgAudit.TargetFestTask, out.ID,
			fmt.Sprintf("Updated task %s in fest %s", out.Title, fest.Name),
			pkgAudit.FestTaskMetadata{FestID: fest.ID, Slug: fest.Slug, TaskID: out.ID, Title: out.Title, Status: out.Status})
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record task update audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update task tx: %w", err)
	}
	return &out, nil
}

// ToggleTask checks off (done) or unchecks (todo) the full task without forcing subtask state.
func (r *Repository) ToggleTask(ctx context.Context, fest *fests.Fest, taskID, actorID string) (*Task, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin toggle task tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prevStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM fest_tasks WHERE id = $1 AND fest_id = $2 FOR UPDATE`, taskID, fest.ID).Scan(&prevStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, fmt.Errorf("lock task for toggle: %w", err)
	}

	if prevStatus == StatusCancelled {
		return nil, ErrInvalidStatus
	}

	newStatus := StatusDone
	now := time.Now().UTC()
	var completedAt *time.Time = &now
	var completedBy *string = &actorID
	isDone := true
	if prevStatus == StatusDone {
		newStatus = StatusTodo
		completedAt = nil
		completedBy = nil
		isDone = false
	}

	var out Task
	err = tx.QueryRow(ctx, `
		UPDATE fest_tasks
		SET status = $3, completed_at = $4, completed_by = $5, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND fest_id = $2
		RETURNING id, fest_id, title, description, status, priority, deadline,
		          linked_type, linked_id, department_id::text, budget_type, budget_amount, actual_amount,
		          completed_at, completed_by, COALESCE(created_by::text, ''), created_at, updated_at
	`, taskID, fest.ID, newStatus, completedAt, completedBy).Scan(
		&out.ID, &out.FestID, &out.Title, &out.Description, &out.Status, &out.Priority, &out.Deadline,
		&out.LinkedType, &out.LinkedID, &out.DepartmentID, &out.BudgetType, &out.BudgetAmount, &out.ActualAmount,
		&out.CompletedAt, &out.CompletedBy, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("toggle task: %w", err)
	}

	if err := hydrateTaskTx(ctx, tx, &out); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(pkgAudit.ActionFestTaskToggled, pkgAudit.TargetFestTask, out.ID,
			fmt.Sprintf("Marked task %s as %s", out.Title, out.Status),
			pkgAudit.FestTaskMetadata{FestID: fest.ID, Slug: fest.Slug, TaskID: out.ID, Title: out.Title, Status: out.Status, IsCompleted: &isDone})
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record task toggle audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit toggle task tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) DeleteTask(ctx context.Context, fest *fests.Fest, taskID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete task tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var hasApproved bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM task_budget_items
			WHERE fest_id = $1::uuid AND task_id = $2::uuid AND status = 'approved'
		)
	`, fest.ID, taskID).Scan(&hasApproved); err != nil {
		return fmt.Errorf("check approved task budget items: %w", err)
	}
	if hasApproved {
		return ErrBudgetAlreadyApproved
	}

	var title string
	err = tx.QueryRow(ctx, `DELETE FROM fest_tasks WHERE id = $1 AND fest_id = $2 RETURNING title`, taskID, fest.ID).Scan(&title)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTaskNotFound
		}
		return fmt.Errorf("delete task: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(pkgAudit.ActionFestTaskDeleted, pkgAudit.TargetFestTask, taskID,
			fmt.Sprintf("Deleted task %s from fest %s", title, fest.Name),
			pkgAudit.FestTaskMetadata{FestID: fest.ID, Slug: fest.Slug, TaskID: taskID, Title: title})
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record task delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete task tx: %w", err)
	}
	return nil
}

// --- Subtasks ---

func (r *Repository) AddSubtask(ctx context.Context, festID, taskID, title string, sortOrder int) (*Subtask, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM fest_tasks WHERE id = $1 AND fest_id = $2)`, taskID, festID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check task exists: %w", err)
	}
	if !exists {
		return nil, ErrTaskNotFound
	}
	var st Subtask
	err := r.db.QueryRow(ctx, `
		INSERT INTO fest_task_subtasks (task_id, title, sort_order)
		VALUES ($1, $2, $3)
		RETURNING id, task_id, title, is_completed, completed_at, completed_by, sort_order, created_at, updated_at
	`, taskID, title, sortOrder).Scan(
		&st.ID, &st.TaskID, &st.Title, &st.IsCompleted, &st.CompletedAt, &st.CompletedBy, &st.SortOrder, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert subtask: %w", err)
	}
	return &st, nil
}

func (r *Repository) UpdateSubtask(ctx context.Context, festID, taskID, subtaskID, actorID string, title *string, isCompleted *bool, sortOrder *int) (*Subtask, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update subtask tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prevCompleted bool
	var prevCompletedAt *time.Time
	var prevCompletedBy *string
	err = tx.QueryRow(ctx, `
		SELECT s.is_completed, s.completed_at, s.completed_by
		FROM fest_task_subtasks s
		JOIN fest_tasks t ON t.id = s.task_id
		WHERE s.id = $1 AND s.task_id = $2 AND t.fest_id = $3
		FOR UPDATE OF s
	`, subtaskID, taskID, festID).Scan(&prevCompleted, &prevCompletedAt, &prevCompletedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubtaskNotFound
		}
		return nil, fmt.Errorf("lock subtask: %w", err)
	}

	nextCompleted := prevCompleted
	completedAt := prevCompletedAt
	completedBy := prevCompletedBy
	if isCompleted != nil {
		nextCompleted = *isCompleted
		if nextCompleted && !prevCompleted {
			now := time.Now().UTC()
			completedAt = &now
			cb := actorID
			completedBy = &cb
		} else if !nextCompleted {
			completedAt = nil
			completedBy = nil
		}
	}

	var st Subtask
	err = tx.QueryRow(ctx, `
		UPDATE fest_task_subtasks
		SET title = COALESCE($2, title),
		    is_completed = $3,
		    completed_at = $4,
		    completed_by = $5,
		    sort_order = COALESCE($6, sort_order),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, task_id, title, is_completed, completed_at, completed_by, sort_order, created_at, updated_at
	`, subtaskID, title, nextCompleted, completedAt, completedBy, sortOrder).Scan(
		&st.ID, &st.TaskID, &st.Title, &st.IsCompleted, &st.CompletedAt, &st.CompletedBy, &st.SortOrder, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("update subtask: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update subtask tx: %w", err)
	}
	return &st, nil
}

func (r *Repository) ToggleSubtask(ctx context.Context, fest *fests.Fest, taskID, subtaskID, actorID string) (*Subtask, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin toggle subtask tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prevCompleted bool
	var taskTitle string
	err = tx.QueryRow(ctx, `
		SELECT s.is_completed, t.title
		FROM fest_task_subtasks s
		JOIN fest_tasks t ON t.id = s.task_id
		WHERE s.id = $1 AND s.task_id = $2 AND t.fest_id = $3
		FOR UPDATE OF s
	`, subtaskID, taskID, fest.ID).Scan(&prevCompleted, &taskTitle)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubtaskNotFound
		}
		return nil, fmt.Errorf("lock subtask for toggle: %w", err)
	}

	next := !prevCompleted
	var completedAt *time.Time
	var completedBy *string
	if next {
		now := time.Now().UTC()
		completedAt = &now
		cb := actorID
		completedBy = &cb
	}

	var st Subtask
	err = tx.QueryRow(ctx, `
		UPDATE fest_task_subtasks
		SET is_completed = $2, completed_at = $3, completed_by = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, task_id, title, is_completed, completed_at, completed_by, sort_order, created_at, updated_at
	`, subtaskID, next, completedAt, completedBy).Scan(
		&st.ID, &st.TaskID, &st.Title, &st.IsCompleted, &st.CompletedAt, &st.CompletedBy, &st.SortOrder, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("toggle subtask: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(pkgAudit.ActionFestSubtaskToggled, pkgAudit.TargetFestTask, taskID,
			fmt.Sprintf("Toggled subtask %q on task %s", st.Title, taskTitle),
			pkgAudit.FestTaskMetadata{FestID: fest.ID, Slug: fest.Slug, TaskID: taskID, Title: taskTitle, SubtaskID: st.ID, IsCompleted: &next})
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record subtask toggle audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit toggle subtask tx: %w", err)
	}
	return &st, nil
}

func (r *Repository) DeleteSubtask(ctx context.Context, festID, taskID, subtaskID string) error {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM fest_task_subtasks s
		USING fest_tasks t
		WHERE s.id = $1 AND s.task_id = $2 AND t.id = s.task_id AND t.fest_id = $3
	`, subtaskID, taskID, festID)
	if err != nil {
		return fmt.Errorf("delete subtask: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrSubtaskNotFound
	}
	return nil
}

// --- Comments ---

func (r *Repository) ListComments(ctx context.Context, festID, taskID string, limit, offset int) ([]Comment, error) {
	limit, offset = clampPage(limit, offset)
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM fest_tasks WHERE id = $1 AND fest_id = $2)`, taskID, festID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check task exists for comments: %w", err)
	}
	if !exists {
		return nil, ErrTaskNotFound
	}

	rows, err := r.db.Query(ctx, `
		SELECT c.id, c.task_id, c.author_id, u.email, u.name, c.body, c.mentioned_user_ids, c.created_at, c.updated_at
		FROM fest_task_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.task_id = $1
		ORDER BY c.created_at ASC
		LIMIT $2 OFFSET $3
	`, taskID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list task comments: %w", err)
	}
	defer rows.Close()

	out := make([]Comment, 0)
	for rows.Next() {
		var c Comment
		if err := rows.Scan(&c.ID, &c.TaskID, &c.AuthorID, &c.AuthorEmail, &c.AuthorName, &c.Body, &c.MentionedUserIDs, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan task comment: %w", err)
		}
		if c.MentionedUserIDs == nil {
			c.MentionedUserIDs = []string{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) UpdateTaskFinance(ctx context.Context, festID, taskID string, actualAmount float64) (*Task, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update task finance tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out Task
	err = tx.QueryRow(ctx, `
		UPDATE fest_tasks
		SET actual_amount = $3,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND fest_id = $2
		RETURNING id, fest_id, title, description, status, priority, deadline,
		          linked_type, linked_id, department_id::text, budget_type, budget_amount, actual_amount,
		          completed_at, completed_by, COALESCE(created_by::text, ''), created_at, updated_at
	`, taskID, festID, actualAmount).Scan(
		&out.ID, &out.FestID, &out.Title, &out.Description, &out.Status, &out.Priority, &out.Deadline,
		&out.LinkedType, &out.LinkedID, &out.DepartmentID, &out.BudgetType, &out.BudgetAmount, &out.ActualAmount,
		&out.CompletedAt, &out.CompletedBy, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, fmt.Errorf("update task finance: %w", err)
	}
	if err := hydrateTaskTx(ctx, tx, &out); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update task finance tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) ValidateDepartmentInFest(ctx context.Context, festID, departmentID string) (bool, error) {
	if _, err := uuid.Parse(departmentID); err != nil {
		return false, nil
	}
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM fest_departments WHERE id = $1::uuid AND fest_id = $2::uuid)
	`, departmentID, festID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("validate department in fest: %w", err)
	}
	return ok, nil
}

func (r *Repository) AddComment(ctx context.Context, fest *fests.Fest, taskID, authorID, body string, mentionedUserIDs []string) (*Comment, string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("begin add comment tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var taskTitle string
	if err := tx.QueryRow(ctx, `SELECT title FROM fest_tasks WHERE id = $1 AND fest_id = $2`, taskID, fest.ID).Scan(&taskTitle); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrTaskNotFound
		}
		return nil, "", fmt.Errorf("lookup task for comment: %w", err)
	}

	if mentionedUserIDs == nil {
		mentionedUserIDs = []string{}
	}

	var c Comment
	err = tx.QueryRow(ctx, `
		INSERT INTO fest_task_comments (task_id, author_id, body, mentioned_user_ids)
		VALUES ($1, $2, $3, $4::uuid[])
		RETURNING id, task_id, author_id, body, mentioned_user_ids, created_at, updated_at
	`, taskID, authorID, body, mentionedUserIDs).Scan(&c.ID, &c.TaskID, &c.AuthorID, &c.Body, &c.MentionedUserIDs, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, "", fmt.Errorf("insert task comment: %w", err)
	}
	if c.MentionedUserIDs == nil {
		c.MentionedUserIDs = []string{}
	}

	if err := tx.QueryRow(ctx, `SELECT email, name FROM users WHERE id = $1`, authorID).Scan(&c.AuthorEmail, &c.AuthorName); err != nil {
		return nil, "", fmt.Errorf("load comment author: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(pkgAudit.ActionFestTaskCommentAdded, pkgAudit.TargetFestTask, taskID,
			fmt.Sprintf("Commented on task %s", taskTitle),
			pkgAudit.FestTaskMetadata{FestID: fest.ID, Slug: fest.Slug, TaskID: taskID, Title: taskTitle, CommentID: c.ID})
		if err != nil {
			return nil, "", err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, "", fmt.Errorf("record task comment audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, "", fmt.Errorf("commit add comment tx: %w", err)
	}
	return &c, taskTitle, nil
}

// ValidateLinkInFest verifies that event-scoped polymorphic task links (event, timeline_item)
// belong to festID. Unknown/custom link types return true.
func (r *Repository) ValidateLinkInFest(ctx context.Context, festID, linkedType, linkedID string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(linkedType)) {
	case "event":
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM events WHERE id = $1::uuid AND fest_id = $2::uuid
			)
		`, linkedID, festID).Scan(&ok)
		if err != nil {
			return false, fmt.Errorf("validate event link in fest: %w", err)
		}
		return ok, nil
	case "timeline_item":
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM event_timeline_items ti
				JOIN events e ON e.id = ti.event_id
				WHERE ti.id = $1::uuid AND e.fest_id = $2::uuid
			)
		`, linkedID, festID).Scan(&ok)
		if err != nil {
			return false, fmt.Errorf("validate timeline item link in fest: %w", err)
		}
		return ok, nil
	case "hospitality_guest":
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM hospitality_guests WHERE id = $1::uuid AND fest_id = $2::uuid
			)
		`, linkedID, festID).Scan(&ok)
		if err != nil {
			return false, fmt.Errorf("validate hospitality guest link in fest: %w", err)
		}
		return ok, nil
	case "hospitality_timeline_item":
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM hospitality_guest_timeline WHERE id = $1::uuid AND fest_id = $2::uuid
			)
		`, linkedID, festID).Scan(&ok)
		if err != nil {
			return false, fmt.Errorf("validate hospitality timeline link in fest: %w", err)
		}
		return ok, nil
	default:
		return false, nil
	}
}

// FilterFestMemberUserIDs returns the subset of userIDs that are active members of festID.
func (r *Repository) FilterFestMemberUserIDs(ctx context.Context, festID string, userIDs []string) ([]string, error) {
	if len(userIDs) == 0 {
		return []string{}, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT user_id::text
		FROM fest_members
		WHERE fest_id = $1::uuid AND user_id = ANY($2::uuid[])
	`, festID, userIDs)
	if err != nil {
		return nil, fmt.Errorf("filter fest member user ids: %w", err)
	}
	defer rows.Close()

	valid := make([]string, 0, len(userIDs))
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		valid = append(valid, uid)
	}
	return valid, rows.Err()
}

func (r *Repository) DeleteComment(ctx context.Context, festID, taskID, commentID, callerID string, canManage bool) error {
	var authorID string
	err := r.db.QueryRow(ctx, `
		SELECT c.author_id
		FROM fest_task_comments c
		JOIN fest_tasks t ON t.id = c.task_id
		WHERE c.id = $1 AND c.task_id = $2 AND t.fest_id = $3
	`, commentID, taskID, festID).Scan(&authorID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCommentNotFound
		}
		return fmt.Errorf("lookup comment for delete: %w", err)
	}
	if !canManage && authorID != callerID {
		return ErrForbidden
	}
	_, err = r.db.Exec(ctx, `DELETE FROM fest_task_comments WHERE id = $1`, commentID)
	return err
}

// --- Internal Hydration & Helpers ---

func replaceAssigneesTx(ctx context.Context, tx pgx.Tx, festID, ownerID, taskID string, memberIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM fest_task_assignees WHERE task_id = $1`, taskID); err != nil {
		return fmt.Errorf("clear task assignees: %w", err)
	}
	unique := dedupeStrings(memberIDs)
	if len(unique) == 0 {
		return nil
	}
	var validCount int
	err := tx.QueryRow(ctx, `
		SELECT COUNT(DISTINCT fm.id)
		FROM fest_members fm
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1
		  AND fm.id = ANY($2::uuid[])
		  AND (fm.user_id = $3::uuid OR g.is_organiser = TRUE)
	`, festID, unique, ownerID).Scan(&validCount)
	if err != nil {
		return fmt.Errorf("validate task assignees: %w", err)
	}
	if validCount != len(unique) {
		return ErrInvalidAssignee
	}
	for _, mid := range unique {
		if _, err := tx.Exec(ctx, `INSERT INTO fest_task_assignees (task_id, member_id) VALUES ($1, $2)`, taskID, mid); err != nil {
			return fmt.Errorf("insert task assignee: %w", err)
		}
	}
	return nil
}

func hydrateTaskTx(ctx context.Context, tx pgx.Tx, t *Task) error {
	aRows, err := tx.Query(ctx, `
		SELECT fm.id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name), ta.assigned_at
		FROM fest_task_assignees ta
		JOIN fest_members fm ON fm.id = ta.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE ta.task_id = $1
		ORDER BY ta.assigned_at ASC
	`, t.ID)
	if err != nil {
		return fmt.Errorf("load task assignees: %w", err)
	}
	t.Assignees = make([]Assignee, 0)
	for aRows.Next() {
		var a Assignee
		if err := aRows.Scan(&a.MemberID, &a.UserID, &a.Email, &a.Name, &a.AssignedAt); err != nil {
			aRows.Close()
			return fmt.Errorf("scan task assignee: %w", err)
		}
		t.Assignees = append(t.Assignees, a)
	}
	aRows.Close()
	if err := aRows.Err(); err != nil {
		return err
	}

	sRows, err := tx.Query(ctx, `
		SELECT id, task_id, title, is_completed, completed_at, completed_by, sort_order, created_at, updated_at
		FROM fest_task_subtasks
		WHERE task_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, t.ID)
	if err != nil {
		return fmt.Errorf("load task subtasks: %w", err)
	}
	t.Subtasks = make([]Subtask, 0)
	for sRows.Next() {
		var st Subtask
		if err := sRows.Scan(&st.ID, &st.TaskID, &st.Title, &st.IsCompleted, &st.CompletedAt, &st.CompletedBy, &st.SortOrder, &st.CreatedAt, &st.UpdatedAt); err != nil {
			sRows.Close()
			return fmt.Errorf("scan task subtask: %w", err)
		}
		t.Subtasks = append(t.Subtasks, st)
	}
	sRows.Close()
	if err := sRows.Err(); err != nil {
		return err
	}

	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM fest_task_comments WHERE task_id = $1`, t.ID).Scan(&t.CommentCount); err != nil {
		return fmt.Errorf("count task comments: %w", err)
	}
	return nil
}

// batchHydrateTasks loads assignees, subtasks, and comment counts for all tasks in 3 batched queries (zero N+1).
func (r *Repository) batchHydrateTasks(ctx context.Context, tasks []Task) error {
	ids := make([]string, len(tasks))
	byID := make(map[string]*Task, len(tasks))
	for i := range tasks {
		tasks[i].Assignees = make([]Assignee, 0)
		tasks[i].Subtasks = make([]Subtask, 0)
		ids[i] = tasks[i].ID
		byID[tasks[i].ID] = &tasks[i]
	}

	aRows, err := r.db.Query(ctx, `
		SELECT ta.task_id, fm.id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name), ta.assigned_at
		FROM fest_task_assignees ta
		JOIN fest_members fm ON fm.id = ta.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE ta.task_id = ANY($1::uuid[])
		ORDER BY ta.assigned_at ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load task assignees: %w", err)
	}
	for aRows.Next() {
		var taskID string
		var a Assignee
		if err := aRows.Scan(&taskID, &a.MemberID, &a.UserID, &a.Email, &a.Name, &a.AssignedAt); err != nil {
			aRows.Close()
			return fmt.Errorf("scan batched task assignee: %w", err)
		}
		if t, ok := byID[taskID]; ok {
			t.Assignees = append(t.Assignees, a)
		}
	}
	aRows.Close()
	if err := aRows.Err(); err != nil {
		return err
	}

	sRows, err := r.db.Query(ctx, `
		SELECT id, task_id, title, is_completed, completed_at, completed_by, sort_order, created_at, updated_at
		FROM fest_task_subtasks
		WHERE task_id = ANY($1::uuid[])
		ORDER BY sort_order ASC, created_at ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load task subtasks: %w", err)
	}
	for sRows.Next() {
		var st Subtask
		if err := sRows.Scan(&st.ID, &st.TaskID, &st.Title, &st.IsCompleted, &st.CompletedAt, &st.CompletedBy, &st.SortOrder, &st.CreatedAt, &st.UpdatedAt); err != nil {
			sRows.Close()
			return fmt.Errorf("scan batched task subtask: %w", err)
		}
		if t, ok := byID[st.TaskID]; ok {
			t.Subtasks = append(t.Subtasks, st)
		}
	}
	sRows.Close()
	if err := sRows.Err(); err != nil {
		return err
	}

	cRows, err := r.db.Query(ctx, `
		SELECT task_id, COUNT(*)
		FROM fest_task_comments
		WHERE task_id = ANY($1::uuid[])
		GROUP BY task_id
	`, ids)
	if err != nil {
		return fmt.Errorf("batch count task comments: %w", err)
	}
	for cRows.Next() {
		var taskID string
		var cnt int
		if err := cRows.Scan(&taskID, &cnt); err != nil {
			cRows.Close()
			return fmt.Errorf("scan batched comment count: %w", err)
		}
		if t, ok := byID[taskID]; ok {
			t.CommentCount = cnt
		}
	}
	cRows.Close()
	return cRows.Err()
}

func clampPage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}
