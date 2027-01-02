package departments

import (
	"context"
	"errors"
	"fmt"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

func (r *Repository) List(ctx context.Context, festID string) ([]Department, error) {
	rows, err := r.db.Query(ctx, `
		SELECT d.id, d.fest_id, d.name, d.slug, d.description, d.color, d.created_by, d.created_at, d.updated_at,
		       (SELECT COUNT(*) FROM fest_department_members dm WHERE dm.department_id = d.id) AS member_count
		FROM fest_departments d
		WHERE d.fest_id = $1::uuid
		ORDER BY d.name ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	defer rows.Close()

	out := make([]Department, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var d Department
		if err := rows.Scan(
			&d.ID, &d.FestID, &d.Name, &d.Slug, &d.Description, &d.Color,
			&d.CreatedBy, &d.CreatedAt, &d.UpdatedAt, &d.MemberCount,
		); err != nil {
			return nil, fmt.Errorf("scan department: %w", err)
		}
		d.Heads = []DepartmentHead{}
		byID[d.ID] = len(out)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}

	// Hydrate department heads in a single query.
	headRows, err := r.db.Query(ctx, `
		SELECT dm.department_id::text, fm.id::text, fm.user_id, fm.email, COALESCE(NULLIF(fm.invited_name, ''), u.name, '')
		FROM fest_department_members dm
		JOIN fest_members fm ON fm.id = dm.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.fest_id = $1::uuid AND dm.is_head = TRUE
		ORDER BY fm.invited_name ASC, fm.email ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list department heads: %w", err)
	}
	defer headRows.Close()

	for headRows.Next() {
		var deptID string
		var h DepartmentHead
		if err := headRows.Scan(&deptID, &h.MemberID, &h.UserID, &h.Email, &h.Name); err != nil {
			return nil, fmt.Errorf("scan department head: %w", err)
		}
		if idx, ok := byID[deptID]; ok {
			out[idx].Heads = append(out[idx].Heads, h)
		}
	}
	return out, headRows.Err()
}

func (r *Repository) GetByID(ctx context.Context, festID, deptID string) (*Department, error) {
	var d Department
	err := r.db.QueryRow(ctx, `
		SELECT id, fest_id, name, slug, description, color, created_by, created_at, updated_at
		FROM fest_departments
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, deptID).Scan(
		&d.ID, &d.FestID, &d.Name, &d.Slug, &d.Description, &d.Color, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrDepartmentNotFound
		}
		return nil, fmt.Errorf("get department: %w", err)
	}

	rows, err := r.db.Query(ctx, `
		SELECT dm.department_id::text, fm.id::text, fm.user_id, fm.email,
		       COALESCE(NULLIF(fm.invited_name, ''), u.name, ''), dm.is_head, dm.added_by, dm.created_at
		FROM fest_department_members dm
		JOIN fest_members fm ON fm.id = dm.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE dm.department_id = $1::uuid
		ORDER BY dm.is_head DESC, fm.invited_name ASC, fm.email ASC
	`, deptID)
	if err != nil {
		return nil, fmt.Errorf("list department members: %w", err)
	}
	defer rows.Close()

	d.Members = make([]Member, 0)
	d.Heads = make([]DepartmentHead, 0)
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.DepartmentID, &m.MemberID, &m.UserID, &m.Email, &m.Name, &m.IsHead, &m.AddedBy, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan department member: %w", err)
		}
		d.Members = append(d.Members, m)
		if m.IsHead {
			d.Heads = append(d.Heads, DepartmentHead{
				MemberID: m.MemberID,
				UserID:   m.UserID,
				Email:    m.Email,
				Name:     m.Name,
			})
		}
	}
	d.MemberCount = len(d.Members)
	return &d, rows.Err()
}

func (r *Repository) Create(ctx context.Context, d Department) (*Department, error) {
	var out Department
	err := r.db.QueryRow(ctx, `
		INSERT INTO fest_departments (fest_id, name, slug, description, color, created_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $6)
		RETURNING id, fest_id, name, slug, description, color, created_by, created_at, updated_at
	`, d.FestID, d.Name, d.Slug, d.Description, d.Color, d.CreatedBy).Scan(
		&out.ID, &out.FestID, &out.Name, &out.Slug, &out.Description, &out.Color,
		&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrSlugTaken
		}
		return nil, fmt.Errorf("create department: %w", err)
	}
	out.Heads = []DepartmentHead{}
	return &out, nil
}

func (r *Repository) Update(ctx context.Context, d Department) (*Department, error) {
	var out Department
	err := r.db.QueryRow(ctx, `
		UPDATE fest_departments
		SET name = $3, description = $4, color = $5, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
		RETURNING id, fest_id, name, slug, description, color, created_by, created_at, updated_at
	`, d.FestID, d.ID, d.Name, d.Description, d.Color).Scan(
		&out.ID, &out.FestID, &out.Name, &out.Slug, &out.Description, &out.Color,
		&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrDepartmentNotFound
		}
		return nil, fmt.Errorf("update department: %w", err)
	}
	return r.GetByID(ctx, d.FestID, out.ID)
}

func (r *Repository) Delete(ctx context.Context, festID, deptID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `DELETE FROM fest_departments WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, deptID)
	if err != nil {
		return fmt.Errorf("delete department: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrDepartmentNotFound
	}
	if r.auditor != nil {
		ev, evErr := pkgAudit.NewEvent(pkgAudit.ActionDepartmentDeleted, pkgAudit.TargetDepartment, deptID,
			fmt.Sprintf("Deleted department %s", deptID),
			pkgAudit.ModuleMutationMetadata{FestID: festID, Module: "departments", EntityID: deptID},
		)
		if evErr == nil {
			ev.FestID = &festID
			if meta, ok := pkgAudit.RequestMetaFromContext(ctx); ok && meta.ActorID != nil {
				ev.Actor.ID = meta.ActorID
			}
			if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
				return fmt.Errorf("record department delete audit: %w", err)
			}
		}
	}
	return tx.Commit(ctx)
}

// IsEligibleHead returns true when memberID belongs to festID and holds an organiser-flagged
// group (including pending invites, excluding participants).
func (r *Repository) IsEligibleHead(ctx context.Context, festID, memberID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM fest_members fm
			JOIN fests f ON f.id = fm.fest_id
			WHERE fm.fest_id = $1::uuid
			  AND fm.id = $2::uuid
			  AND (
			      fm.user_id = f.owner_id
			      OR EXISTS (
			          SELECT 1
			          FROM fest_member_groups mg
			          JOIN fest_permission_groups g ON g.id = mg.group_id
			          WHERE mg.member_id = fm.id AND g.is_organiser = TRUE
			      )
			  )
		)
	`, festID, memberID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check eligible department head: %w", err)
	}
	return ok, nil
}

func (r *Repository) UpsertMember(ctx context.Context, festID, deptID, memberID string, isHead bool, addedBy string) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO fest_department_members (department_id, member_id, is_head, added_by)
		VALUES ($1::uuid, $2::uuid, $3, $4)
		ON CONFLICT (department_id, member_id) DO UPDATE
		SET is_head = EXCLUDED.is_head
	`, deptID, memberID, isHead, addedBy)
	if err != nil {
		return fmt.Errorf("upsert department member: %w", err)
	}
	return nil
}

func (r *Repository) UpdateMemberHead(ctx context.Context, deptID, memberID string, isHead bool) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE fest_department_members
		SET is_head = $3
		WHERE department_id = $1::uuid AND member_id = $2::uuid
	`, deptID, memberID, isHead)
	if err != nil {
		return fmt.Errorf("update department head flag: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrInvalidMember
	}
	return nil
}

func (r *Repository) RemoveMember(ctx context.Context, deptID, memberID string) error {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM fest_department_members
		WHERE department_id = $1::uuid AND member_id = $2::uuid
	`, deptID, memberID)
	if err != nil {
		return fmt.Errorf("remove department member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrInvalidMember
	}
	return nil
}

// GetAnalytics returns per-department member, head, and task completion analytics across the fest.
func (r *Repository) GetAnalytics(ctx context.Context, festID string) ([]DepartmentAnalytics, error) {
	depts, err := r.List(ctx, festID)
	if err != nil {
		return nil, err
	}
	if len(depts) == 0 {
		return []DepartmentAnalytics{}, nil
	}

	type taskStats struct {
		total, todo, inProgress, done, overdue int
	}
	statsByDept := make(map[string]taskStats, len(depts))

	rows, err := r.db.Query(ctx, `
		SELECT department_id::text,
		       COUNT(*)::int,
		       COUNT(*) FILTER (WHERE status = 'todo')::int,
		       COUNT(*) FILTER (WHERE status = 'in_progress')::int,
		       COUNT(*) FILTER (WHERE status = 'done')::int,
		       COUNT(*) FILTER (WHERE status NOT IN ('done', 'cancelled') AND deadline IS NOT NULL AND deadline < CURRENT_TIMESTAMP)::int
		FROM fest_tasks
		WHERE fest_id = $1::uuid AND department_id IS NOT NULL
		GROUP BY department_id
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("query department task analytics: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var deptID string
		var st taskStats
		if err := rows.Scan(&deptID, &st.total, &st.todo, &st.inProgress, &st.done, &st.overdue); err != nil {
			return nil, fmt.Errorf("scan department task analytics: %w", err)
		}
		statsByDept[deptID] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]DepartmentAnalytics, 0, len(depts))
	for _, d := range depts {
		st := statsByDept[d.ID]
		rate := 0.0
		if st.total > 0 {
			rate = float64(st.done) * 100.0 / float64(st.total)
		}
		out = append(out, DepartmentAnalytics{
			DepartmentID:   d.ID,
			Name:           d.Name,
			Slug:           d.Slug,
			Color:          d.Color,
			MemberCount:    d.MemberCount,
			HeadCount:      len(d.Heads),
			Heads:          d.Heads,
			TotalTasks:     st.total,
			TodoTasks:      st.todo,
			InProgress:     st.inProgress,
			DoneTasks:      st.done,
			OverdueTasks:   st.overdue,
			CompletionRate: rate,
		})
	}
	return out, nil
}

// ListMemberUserIDsByDepartments resolves all claimed user IDs belonging to any of deptIDs
// (reusable seam for @department mentions in chat and bulk task assignment).
func (r *Repository) ListMemberUserIDsByDepartments(ctx context.Context, festID string, deptIDs []string) ([]string, error) {
	if len(deptIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT fm.user_id::text
		FROM fest_department_members dm
		JOIN fest_members fm ON fm.id = dm.member_id
		WHERE fm.fest_id = $1::uuid
		  AND dm.department_id = ANY($2::uuid[])
		  AND fm.user_id IS NOT NULL
	`, festID, deptIDs)
	if err != nil {
		return nil, fmt.Errorf("list department member user ids: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}
