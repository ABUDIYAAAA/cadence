package pnl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db      *pgxpool.Pool
	auditor pkgAudit.Recorder
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) WithAuditor(rec pkgAudit.Recorder) *Repository {
	r.auditor = rec
	return r
}

func (r *Repository) recordAuditTx(ctx context.Context, tx pgx.Tx, festID, actorID string, action pkgAudit.Action, targetID, desc string, details map[string]any) error {
	if r.auditor == nil {
		return nil
	}
	ev, err := pkgAudit.NewEvent(action, pkgAudit.TargetPnLEntry, targetID, desc, pkgAudit.ModuleMutationMetadata{
		FestID:   festID,
		Module:   "pnl",
		EntityID: targetID,
		Details:  details,
	})
	if err != nil {
		return err
	}
	ev.FestID = &festID
	if actorID != "" {
		ev.Actor.ID = &actorID
	}
	return r.auditor.RecordTx(ctx, tx, ev)
}

const entrySelectColumns = `
	p.id, p.fest_id, p.task_id, p.entry_type, p.title, p.category, p.description,
	p.budget_amount, p.actual_amount, p.proof_url,
	p.incurred_by_member_id, fm.email, COALESCE(u.name, fm.invited_name),
	p.incurred_at, p.reimbursement_status, p.created_by, p.created_at, p.updated_at
`

const entryFromJoins = `
	FROM fest_pnl_entries p
	LEFT JOIN fest_members fm ON fm.id = p.incurred_by_member_id AND fm.fest_id = p.fest_id
	LEFT JOIN users u ON u.id = fm.user_id
`

func scanEntry(row pgx.Row) (Entry, error) {
	var e Entry
	err := row.Scan(
		&e.ID, &e.FestID, &e.TaskID, &e.EntryType, &e.Title, &e.Category, &e.Description,
		&e.BudgetAmount, &e.ActualAmount, &e.ProofURL,
		&e.IncurredByMemberID, &e.IncurredByEmail, &e.IncurredByName,
		&e.IncurredAt, &e.ReimbursementStatus, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt,
	)
	return e, err
}

func (r *Repository) List(ctx context.Context, festID string, f ListFilter) ([]Entry, int, int, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	where := []string{"p.fest_id = $1"}
	args := []any{festID}
	idx := 2

	if f.EntryType != "" {
		where = append(where, fmt.Sprintf("p.entry_type = $%d", idx))
		args = append(args, f.EntryType)
		idx++
	}
	if f.Category != "" {
		where = append(where, fmt.Sprintf("LOWER(p.category) = LOWER($%d)", idx))
		args = append(args, f.Category)
		idx++
	}
	if f.TaskID != "" {
		where = append(where, fmt.Sprintf("p.task_id = $%d::uuid", idx))
		args = append(args, f.TaskID)
		idx++
	}
	if f.ReimbursementStatus != "" {
		where = append(where, fmt.Sprintf("p.reimbursement_status = $%d", idx))
		args = append(args, f.ReimbursementStatus)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT %s %s
		WHERE %s
		ORDER BY p.incurred_at DESC, p.created_at DESC
		LIMIT $%d OFFSET $%d
	`, entrySelectColumns, entryFromJoins, strings.Join(where, " AND "), idx, idx+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list pnl entries: %w", err)
	}
	defer rows.Close()

	out := make([]Entry, 0)
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("scan pnl entry: %w", err)
		}
		out = append(out, e)
	}
	return out, limit, offset, rows.Err()
}

// ValidateLinksInFest verifies that optional incurred_by_member_id and task_id belong to festID.
func (r *Repository) ValidateLinksInFest(ctx context.Context, festID string, incurredByMemberID, taskID *string) error {
	if incurredByMemberID != nil && strings.TrimSpace(*incurredByMemberID) != "" {
		var exists bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM fest_members WHERE id = $1::uuid AND fest_id = $2::uuid)
		`, strings.TrimSpace(*incurredByMemberID), festID).Scan(&exists); err != nil {
			return fmt.Errorf("validate incurred_by_member_id: %w", err)
		}
		if !exists {
			return ErrForbidden
		}
	}
	if taskID != nil && strings.TrimSpace(*taskID) != "" {
		var exists bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM fest_tasks WHERE id = $1::uuid AND fest_id = $2::uuid)
		`, strings.TrimSpace(*taskID), festID).Scan(&exists); err != nil {
			return fmt.Errorf("validate task_id: %w", err)
		}
		if !exists {
			return ErrForbidden
		}
	}
	return nil
}

func (r *Repository) GetByID(ctx context.Context, festID, entryID string) (*Entry, error) {
	q := fmt.Sprintf(`SELECT %s %s WHERE p.fest_id = $1 AND p.id = $2`, entrySelectColumns, entryFromJoins)
	e, err := scanEntry(r.db.QueryRow(ctx, q, festID, entryID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEntryNotFound
		}
		return nil, fmt.Errorf("get pnl entry: %w", err)
	}
	return &e, nil
}

func (r *Repository) Create(ctx context.Context, e Entry) (*Entry, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create pnl entry tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	id, err := r.insertEntry(ctx, tx, e)
	if err != nil {
		return nil, err
	}
	if err := r.recordAuditTx(ctx, tx, e.FestID, actorIDFromCtx(ctx), pkgAudit.ActionPnLEntryCreated, id,
		fmt.Sprintf("Created P&L %s entry %q (%.2f)", e.EntryType, e.Title, e.ActualAmount),
		map[string]any{"entry_type": e.EntryType, "title": e.Title, "actual_amount": e.ActualAmount, "category": e.Category},
	); err != nil {
		return nil, fmt.Errorf("record pnl create audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create pnl entry tx: %w", err)
	}
	return r.GetByID(ctx, e.FestID, id)
}

// CreateTx inserts a new fest_pnl_entries record inside the caller's transaction and returns its ID.
func (r *Repository) CreateTx(ctx context.Context, tx pgx.Tx, e Entry) (string, error) {
	if tx == nil {
		return "", errors.New("pnl: transaction cannot be nil")
	}
	return r.insertEntry(ctx, tx, e)
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (r *Repository) insertEntry(ctx context.Context, q queryRower, e Entry) (string, error) {
	var id string
	err := q.QueryRow(ctx, `
		INSERT INTO fest_pnl_entries (
			fest_id, task_id, entry_type, title, category, description,
			budget_amount, actual_amount, proof_url,
			incurred_by_member_id, incurred_at, reimbursement_status, created_by
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id
	`,
		e.FestID, e.TaskID, e.EntryType, e.Title, e.Category, e.Description,
		e.BudgetAmount, e.ActualAmount, e.ProofURL,
		e.IncurredByMemberID, e.IncurredAt, e.ReimbursementStatus, e.CreatedBy,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("insert pnl entry: %w", err)
	}
	return id, nil
}

func (r *Repository) Update(ctx context.Context, e Entry) (*Entry, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update pnl entry tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var linked bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM task_budget_items WHERE pnl_entry_id = $1::uuid
		) OR EXISTS (
			SELECT 1 FROM hospitality_budget_items WHERE pnl_entry_id = $1::uuid
		)
	`, e.ID).Scan(&linked); err != nil {
		return nil, fmt.Errorf("check linked budget items for pnl update: %w", err)
	}
	if linked {
		return nil, ErrLinkedBudgetItem
	}

	ct, err := tx.Exec(ctx, `
		UPDATE fest_pnl_entries
		SET entry_type = $3,
		    title = $4,
		    category = $5,
		    description = $6,
		    budget_amount = $7,
		    actual_amount = $8,
		    proof_url = $9,
		    incurred_by_member_id = $10,
		    incurred_at = $11,
		    reimbursement_status = $12,
		    updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1 AND id = $2
	`,
		e.FestID, e.ID, e.EntryType, e.Title, e.Category, e.Description,
		e.BudgetAmount, e.ActualAmount, e.ProofURL,
		e.IncurredByMemberID, e.IncurredAt, e.ReimbursementStatus,
	)
	if err != nil {
		return nil, fmt.Errorf("update pnl entry: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrEntryNotFound
	}
	if err := r.recordAuditTx(ctx, tx, e.FestID, actorIDFromCtx(ctx), pkgAudit.ActionPnLEntryUpdated, e.ID,
		fmt.Sprintf("Updated P&L entry %q (%.2f, reimbursement=%s)", e.Title, e.ActualAmount, e.ReimbursementStatus),
		map[string]any{"entry_type": e.EntryType, "actual_amount": e.ActualAmount, "reimbursement_status": e.ReimbursementStatus},
	); err != nil {
		return nil, fmt.Errorf("record pnl update audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update pnl entry tx: %w", err)
	}
	return r.GetByID(ctx, e.FestID, e.ID)
}

func (r *Repository) Delete(ctx context.Context, festID, entryID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete pnl entry tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM fest_pnl_entries
		WHERE fest_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, festID, entryID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEntryNotFound
		}
		return fmt.Errorf("lock pnl entry for delete: %w", err)
	}

	var linked bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM task_budget_items WHERE pnl_entry_id = $1::uuid
		) OR EXISTS (
			SELECT 1 FROM hospitality_budget_items WHERE pnl_entry_id = $1::uuid
		)
	`, entryID).Scan(&linked); err != nil {
		return fmt.Errorf("check linked budget items for pnl delete: %w", err)
	}
	if linked {
		return ErrLinkedBudgetItem
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_pnl_entries WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, entryID); err != nil {
		return fmt.Errorf("delete pnl entry: %w", err)
	}
	if err := r.recordAuditTx(ctx, tx, festID, actorIDFromCtx(ctx), pkgAudit.ActionPnLEntryDeleted, entryID,
		fmt.Sprintf("Deleted P&L entry %s", entryID), nil,
	); err != nil {
		return fmt.Errorf("record pnl delete audit: %w", err)
	}
	return tx.Commit(ctx)
}

// PendingBudgetItem represents a task or hospitality budget item awaiting finance review.
type PendingBudgetItem struct {
	SourceType    string    `json:"source_type"` // "task" | "hospitality"
	ID            string    `json:"id"`
	ParentID      string    `json:"parent_id"`
	ParentTitle   string    `json:"parent_title"`
	Title         string    `json:"title"`
	EntryType     string    `json:"entry_type"`
	Amount        float64   `json:"amount"`
	Reason        string    `json:"reason"`
	ProofURL      *string   `json:"proof_url,omitempty"`
	Status        string    `json:"status"`
	ReviewComment *string   `json:"review_comment,omitempty"`
	CreatedBy     *string   `json:"created_by,omitempty"`
	CreatedByName string    `json:"created_by_name,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (r *Repository) ListPendingBudgetItems(ctx context.Context, festID, sourceType string) ([]PendingBudgetItem, error) {
	st := strings.ToLower(strings.TrimSpace(sourceType))
	var q string
	switch st {
	case "task":
		q = `
			SELECT 'task' AS source_type, b.id::text, b.task_id::text AS parent_id, COALESCE(t.title, '') AS parent_title,
			       b.title, b.entry_type, b.amount::float8, b.reason, b.proof_url, b.status,
			       b.review_comment, b.created_by::text, COALESCE(u.name, '') AS created_by_name,
			       b.created_at, b.updated_at
			FROM task_budget_items b
			JOIN fest_tasks t ON t.id = b.task_id
			LEFT JOIN users u ON u.id = b.created_by
			WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
			ORDER BY b.created_at ASC
		`
	case "hospitality":
		q = `
			SELECT 'hospitality' AS source_type, b.id::text, b.guest_id::text AS parent_id, COALESCE(g.name, '') AS parent_title,
			       b.title, b.entry_type, b.amount::float8, b.reason, b.proof_url, b.status,
			       b.review_comment, b.created_by::text, COALESCE(u.name, '') AS created_by_name,
			       b.created_at, b.updated_at
			FROM hospitality_budget_items b
			JOIN hospitality_guests g ON g.id = b.guest_id
			LEFT JOIN users u ON u.id = b.created_by
			WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
			ORDER BY b.created_at ASC
		`
	default:
		q = `
			SELECT source_type, id, parent_id, parent_title, title, entry_type, amount, reason,
			       proof_url, status, review_comment, created_by, created_by_name, created_at, updated_at
			FROM (
				SELECT 'task' AS source_type, b.id::text AS id, b.task_id::text AS parent_id, COALESCE(t.title, '') AS parent_title,
				       b.title, b.entry_type, b.amount::float8 AS amount, b.reason, b.proof_url, b.status,
				       b.review_comment, b.created_by::text AS created_by, COALESCE(u.name, '') AS created_by_name,
				       b.created_at, b.updated_at
				FROM task_budget_items b
				JOIN fest_tasks t ON t.id = b.task_id
				LEFT JOIN users u ON u.id = b.created_by
				WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
				UNION ALL
				SELECT 'hospitality' AS source_type, b.id::text AS id, b.guest_id::text AS parent_id, COALESCE(g.name, '') AS parent_title,
				       b.title, b.entry_type, b.amount::float8 AS amount, b.reason, b.proof_url, b.status,
				       b.review_comment, b.created_by::text AS created_by, COALESCE(u.name, '') AS created_by_name,
				       b.created_at, b.updated_at
				FROM hospitality_budget_items b
				JOIN hospitality_guests g ON g.id = b.guest_id
				LEFT JOIN users u ON u.id = b.created_by
				WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
			) combined
			ORDER BY created_at ASC
		`
	}

	rows, err := r.db.Query(ctx, q, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending budget items: %w", err)
	}
	defer rows.Close()

	out := make([]PendingBudgetItem, 0)
	for rows.Next() {
		var item PendingBudgetItem
		if err := rows.Scan(
			&item.SourceType, &item.ID, &item.ParentID, &item.ParentTitle,
			&item.Title, &item.EntryType, &item.Amount, &item.Reason,
			&item.ProofURL, &item.Status, &item.ReviewComment,
			&item.CreatedBy, &item.CreatedByName,
			&item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan pending budget item: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// RevertedBudgetNotice holds metadata for notifying a budget item's requester on reversal.
type RevertedBudgetNotice struct {
	Kind      string
	EntityID  string
	ParentID  string
	Title     string
	Amount    float64
	CreatedBy string
}

// ReverseBudgetResult describes the budget item(s) reverted by ReverseBudgetApprovalTx.
type ReverseBudgetResult struct {
	EntryID               string                 `json:"entry_id"`
	RevertedTaskItems     []string               `json:"reverted_task_items"`
	RevertedHospitalItems []string               `json:"reverted_hospitality_items"`
	Notices               []RevertedBudgetNotice `json:"-"`
}

// ReverseBudgetApprovalTx atomically unlocks any task/hospitality budget items linked to entryID
// (reverting them to 'needs_revision' and clearing pnl_entry_id), deletes the merged P&L entry,
// and records a transactional audit event.
func (r *Repository) ReverseBudgetApprovalTx(ctx context.Context, festID, entryID, actorID, reason string) (*ReverseBudgetResult, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin reverse budget tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var reimbStatus string
	if err := tx.QueryRow(ctx, `
		SELECT reimbursement_status FROM fest_pnl_entries
		WHERE fest_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, festID, entryID).Scan(&reimbStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEntryNotFound
		}
		return nil, fmt.Errorf("lock pnl entry for reversal: %w", err)
	}
	if reimbStatus == ReimbursementReimbursed {
		return nil, ErrInvalidReimbursement
	}

	note := strings.TrimSpace(reason)
	if note == "" {
		note = "Approval reversed from P&L ledger"
	}

	res := &ReverseBudgetResult{
		EntryID:               entryID,
		RevertedTaskItems:     []string{},
		RevertedHospitalItems: []string{},
	}

	tRows, err := tx.Query(ctx, `
		UPDATE task_budget_items
		SET status = 'needs_revision',
		    pnl_entry_id = NULL,
		    review_comment = $2,
		    reviewed_by = NULLIF($3, '')::uuid,
		    reviewed_at = CURRENT_TIMESTAMP,
		    updated_at = CURRENT_TIMESTAMP
		WHERE pnl_entry_id = $1::uuid AND fest_id = $4::uuid
		RETURNING id::text, task_id::text, title, amount::float8, COALESCE(created_by::text, '')
	`, entryID, note, actorID, festID)
	if err != nil {
		return nil, fmt.Errorf("revert task budget items: %w", err)
	}
	for tRows.Next() {
		var id, parentID, title, createdBy string
		var amount float64
		if err := tRows.Scan(&id, &parentID, &title, &amount, &createdBy); err != nil {
			tRows.Close()
			return nil, err
		}
		res.RevertedTaskItems = append(res.RevertedTaskItems, id)
		if createdBy != "" {
			res.Notices = append(res.Notices, RevertedBudgetNotice{
				Kind:      "budget_item",
				EntityID:  id,
				ParentID:  parentID,
				Title:     title,
				Amount:    amount,
				CreatedBy: createdBy,
			})
		}
	}
	tRows.Close()
	if err := tRows.Err(); err != nil {
		return nil, err
	}

	hRows, err := tx.Query(ctx, `
		UPDATE hospitality_budget_items
		SET status = 'needs_revision',
		    pnl_entry_id = NULL,
		    review_comment = $2,
		    reviewed_by = NULLIF($3, '')::uuid,
		    reviewed_at = CURRENT_TIMESTAMP,
		    updated_at = CURRENT_TIMESTAMP
		WHERE pnl_entry_id = $1::uuid AND fest_id = $4::uuid
		RETURNING id::text, guest_id::text, title, amount::float8, COALESCE(created_by::text, '')
	`, entryID, note, actorID, festID)
	if err != nil {
		return nil, fmt.Errorf("revert hospitality budget items: %w", err)
	}
	for hRows.Next() {
		var id, parentID, title, createdBy string
		var amount float64
		if err := hRows.Scan(&id, &parentID, &title, &amount, &createdBy); err != nil {
			hRows.Close()
			return nil, err
		}
		res.RevertedHospitalItems = append(res.RevertedHospitalItems, id)
		if createdBy != "" {
			res.Notices = append(res.Notices, RevertedBudgetNotice{
				Kind:      "hospitality_budget_item",
				EntityID:  id,
				ParentID:  parentID,
				Title:     title,
				Amount:    amount,
				CreatedBy: createdBy,
			})
		}
	}
	hRows.Close()
	if err := hRows.Err(); err != nil {
		return nil, err
	}

	if len(res.RevertedTaskItems) == 0 && len(res.RevertedHospitalItems) == 0 {
		return nil, fmt.Errorf("pnl entry %s is not linked to any budget item", entryID)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_pnl_entries WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, entryID); err != nil {
		return nil, fmt.Errorf("delete pnl entry on reversal: %w", err)
	}

	if err := r.recordAuditTx(ctx, tx, festID, actorID, pkgAudit.ActionPnLEntryDeleted, entryID,
		fmt.Sprintf("Reversed budget approval and removed P&L entry %s", entryID),
		map[string]any{
			"reason":                     note,
			"reverted_task_items":        res.RevertedTaskItems,
			"reverted_hospitality_items": res.RevertedHospitalItems,
		},
	); err != nil {
		return nil, fmt.Errorf("record pnl reversal audit: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit reverse budget tx: %w", err)
	}
	return res, nil
}

func actorIDFromCtx(ctx context.Context) string {
	if meta, ok := pkgAudit.RequestMetaFromContext(ctx); ok && meta.ActorID != nil {
		return *meta.ActorID
	}
	return ""
}

// UpsertTaskEntry syncs a task's budget/actual amount into the central P&L sheet idempotently.
func (r *Repository) UpsertTaskEntry(
	ctx context.Context,
	festID, taskID, entryType, title string,
	budgetAmount *float64,
	actualAmount float64,
	proofURL *string,
	note, actorID string,
) error {
	if entryType == "" {
		entryType = EntryTypeExpense
	}
	reimbStatus := ReimbursementNotApplicable
	if entryType == EntryTypeExpense && actualAmount > 0 {
		reimbStatus = ReimbursementPending
	}

	var incurredByMemberID *string
	if actorID != "" {
		var mid string
		if err := r.db.QueryRow(ctx, `
			SELECT id FROM fest_members WHERE fest_id = $1 AND user_id = $2::uuid LIMIT 1
		`, festID, actorID).Scan(&mid); err == nil {
			incurredByMemberID = &mid
		}
	}

	_, err := r.db.Exec(ctx, `
		INSERT INTO fest_pnl_entries (
			fest_id, task_id, entry_type, title, category, description,
			budget_amount, actual_amount, proof_url,
			incurred_by_member_id, incurred_at, reimbursement_status, created_by
		)
		VALUES ($1, $2::uuid, $3, $4, 'tasks', $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (task_id) WHERE task_id IS NOT NULL AND category = 'tasks'
		DO UPDATE SET
			entry_type = EXCLUDED.entry_type,
			title = EXCLUDED.title,
			budget_amount = COALESCE(EXCLUDED.budget_amount, fest_pnl_entries.budget_amount),
			actual_amount = EXCLUDED.actual_amount,
			proof_url = COALESCE(EXCLUDED.proof_url, fest_pnl_entries.proof_url),
			description = CASE
				WHEN EXCLUDED.description <> '' THEN EXCLUDED.description
				ELSE fest_pnl_entries.description
			END,
			incurred_by_member_id = COALESCE(EXCLUDED.incurred_by_member_id, fest_pnl_entries.incurred_by_member_id),
			reimbursement_status = CASE
				WHEN fest_pnl_entries.reimbursement_status = 'reimbursed' THEN 'reimbursed'
				ELSE EXCLUDED.reimbursement_status
			END,
			updated_at = CURRENT_TIMESTAMP
	`,
		festID, taskID, entryType, title, note,
		budgetAmount, actualAmount, proofURL,
		incurredByMemberID, time.Now().UTC(), reimbStatus, nullIfEmpty(actorID),
	)
	if err != nil {
		return fmt.Errorf("upsert task pnl entry: %w", err)
	}
	return nil
}

func (r *Repository) Summary(ctx context.Context, festID string) (*SummaryResponse, error) {
	var s SummaryResponse
	err := r.db.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN entry_type = 'income' THEN COALESCE(budget_amount, 0) ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN entry_type = 'expense' THEN COALESCE(budget_amount, 0) ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN entry_type = 'income' THEN actual_amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN entry_type = 'expense' THEN actual_amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN entry_type = 'expense' AND reimbursement_status = 'pending' THEN actual_amount ELSE 0 END), 0),
			COUNT(*)
		FROM fest_pnl_entries
		WHERE fest_id = $1
	`, festID).Scan(
		&s.BudgetedIncome, &s.BudgetedExpense,
		&s.ActualIncome, &s.ActualExpense,
		&s.PendingReimbursement, &s.TotalEntries,
	)
	if err != nil {
		return nil, fmt.Errorf("compute pnl summary: %w", err)
	}
	s.NetBudgeted = s.BudgetedIncome - s.BudgetedExpense
	s.NetActual = s.ActualIncome - s.ActualExpense

	rows, err := r.db.Query(ctx, `
		SELECT LOWER(category), entry_type,
		       COALESCE(SUM(COALESCE(budget_amount, 0)), 0),
		       COALESCE(SUM(actual_amount), 0),
		       COUNT(*)
		FROM fest_pnl_entries
		WHERE fest_id = $1
		GROUP BY LOWER(category), entry_type
		ORDER BY entry_type ASC, LOWER(category) ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("compute pnl category breakdown: %w", err)
	}
	defer rows.Close()

	s.Categories = make([]CategorySummary, 0)
	for rows.Next() {
		var c CategorySummary
		if err := rows.Scan(&c.Category, &c.EntryType, &c.BudgetTotal, &c.ActualTotal, &c.EntriesCount); err != nil {
			return nil, fmt.Errorf("scan pnl category summary: %w", err)
		}
		s.Categories = append(s.Categories, c)
	}
	return &s, rows.Err()
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
