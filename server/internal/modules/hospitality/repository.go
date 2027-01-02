package hospitality

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/pnl"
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

// --- POC Eligibility & Ownership Check ---

type eligibleMemberInfo struct {
	MemberID string
	UserID   *string
	Name     string
	Email    string
}

// ResolveEligiblePOC verifies memberID belongs to festID and holds a role with is_organiser = TRUE
// (i.e. owner, organiser, volunteer — never participant or judge).
func (r *Repository) ResolveEligiblePOC(ctx context.Context, festID, memberID string) (*eligibleMemberInfo, error) {
	var m eligibleMemberInfo
	var isOrganiser bool
	err := r.db.QueryRow(ctx, `
		SELECT fm.id::text, fm.user_id::text,
		       COALESCE(NULLIF(fm.invited_name, ''), u.name, ''),
		       COALESCE(NULLIF(fm.email, ''), u.email, ''),
		       BOOL_OR(g.is_organiser)
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1::uuid AND fm.id = $2::uuid
		GROUP BY fm.id, u.name, u.email
	`, festID, memberID).Scan(&m.MemberID, &m.UserID, &m.Name, &m.Email, &isOrganiser)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPOCNotEligible
	}
	if err != nil {
		return nil, fmt.Errorf("resolve eligible POC: %w", err)
	}
	if !isOrganiser {
		return nil, ErrPOCNotEligible
	}
	return &m, nil
}

func (r *Repository) IsGuestPOC(ctx context.Context, guestID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM hospitality_guest_pocs p
			JOIN fest_members fm ON fm.id = p.member_id
			WHERE p.guest_id = $1::uuid AND fm.user_id = $2::uuid
		)
	`, guestID, userID).Scan(&ok)
	return ok, err
}

// --- Guests ---

func (r *Repository) ListGuests(ctx context.Context, festID string, onlyForUserID string) ([]Guest, error) {
	q := `
		SELECT g.id::text, g.fest_id::text, g.name, g.role_title, g.organization,
		       g.phone, g.email, g.arriving_at, g.departing_at,
		       g.travel_mode, g.travel_details, g.accommodation, g.notes, g.status,
		       (SELECT COUNT(*) FROM hospitality_guest_pocs p WHERE p.guest_id = g.id) AS poc_count,
		       g.event_id::text, g.created_by::text, g.created_at, g.updated_at
		FROM hospitality_guests g
		WHERE g.fest_id = $1::uuid
	`
	args := []any{festID}
	if onlyForUserID != "" {
		q += ` AND EXISTS (SELECT 1 FROM hospitality_guest_pocs p JOIN fest_members fm ON fm.id = p.member_id WHERE p.guest_id = g.id AND fm.user_id = $2::uuid)`
		args = append(args, onlyForUserID)
	}
	q += ` ORDER BY g.arriving_at ASC NULLS LAST, g.created_at DESC`

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list guests: %w", err)
	}
	defer rows.Close()

	guests := make([]Guest, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var g Guest
		g.POCs = []GuestPOC{}
		if err := rows.Scan(
			&g.ID, &g.FestID, &g.Name, &g.RoleTitle, &g.Organization,
			&g.Phone, &g.Email, &g.ArrivingAt, &g.DepartingAt,
			&g.TravelMode, &g.TravelDetails, &g.Accommodation, &g.Notes, &g.Status,
			&g.POCCount, &g.EventID, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, err
		}
		byID[g.ID] = len(guests)
		guests = append(guests, g)
	}
	if err := rows.Err(); err != nil || len(guests) == 0 {
		return guests, err
	}

	pRows, err := r.db.Query(ctx, `
		SELECT p.id::text, p.fest_id::text, p.guest_id::text, p.member_id::text, p.user_id::text,
		       COALESCE(NULLIF(fm.invited_name, ''), u.name, fm.email, ''),
		       p.phone, p.whatsapp, p.alt_phone, p.email, p.shift_notes, p.is_primary,
		       p.assigned_by::text, p.created_at, p.updated_at
		FROM hospitality_guest_pocs p
		JOIN fest_members fm ON fm.id = p.member_id
		LEFT JOIN users u ON u.id = p.user_id
		WHERE p.fest_id = $1::uuid
		ORDER BY p.is_primary DESC, p.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list guest POCs: %w", err)
	}
	defer pRows.Close()

	for pRows.Next() {
		var poc GuestPOC
		if err := pRows.Scan(
			&poc.ID, &poc.FestID, &poc.GuestID, &poc.MemberID, &poc.UserID,
			&poc.MemberName, &poc.Phone, &poc.WhatsApp, &poc.AltPhone, &poc.Email,
			&poc.ShiftNotes, &poc.IsPrimary, &poc.AssignedBy, &poc.CreatedAt, &poc.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if idx, ok := byID[poc.GuestID]; ok {
			guests[idx].POCs = append(guests[idx].POCs, poc)
		}
	}
	return guests, pRows.Err()
}

func (r *Repository) GetGuestByID(ctx context.Context, festID, guestID string) (*Guest, error) {
	var g Guest
	g.POCs = []GuestPOC{}
	err := r.db.QueryRow(ctx, `
		SELECT g.id::text, g.fest_id::text, g.name, g.role_title, g.organization,
		       g.phone, g.email, g.arriving_at, g.departing_at,
		       g.travel_mode, g.travel_details, g.accommodation, g.notes, g.status,
		       (SELECT COUNT(*) FROM hospitality_guest_pocs p WHERE p.guest_id = g.id) AS poc_count,
		       g.event_id::text, g.created_by::text, g.created_at, g.updated_at
		FROM hospitality_guests g
		WHERE g.fest_id = $1::uuid AND g.id = $2::uuid
	`, festID, guestID).Scan(
		&g.ID, &g.FestID, &g.Name, &g.RoleTitle, &g.Organization,
		&g.Phone, &g.Email, &g.ArrivingAt, &g.DepartingAt,
		&g.TravelMode, &g.TravelDetails, &g.Accommodation, &g.Notes, &g.Status,
		&g.POCCount, &g.EventID, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrGuestNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get guest: %w", err)
	}

	pocs, err := r.ListPOCs(ctx, g.ID)
	if err != nil {
		return nil, err
	}
	g.POCs = pocs
	return &g, nil
}

func (r *Repository) EventBelongsToFest(ctx context.Context, festID, eventID string) (bool, error) {
	var ok bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM events WHERE id = $1::uuid AND fest_id = $2::uuid)
	`, eventID, festID).Scan(&ok); err != nil {
		return false, err
	}
	return ok, nil
}

func (r *Repository) CreateGuest(ctx context.Context, g Guest) (*Guest, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO hospitality_guests (
			fest_id, event_id, name, role_title, organization, phone, email,
			arriving_at, departing_at, travel_mode, travel_details,
			accommodation, notes, status, created_by
		)
		VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::uuid)
		RETURNING id::text
	`, g.FestID, ptrStr(g.EventID), g.Name, g.RoleTitle, g.Organization, g.Phone, g.Email,
		g.ArrivingAt, g.DepartingAt, g.TravelMode, g.TravelDetails,
		g.Accommodation, g.Notes, g.Status, g.CreatedBy,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create guest: %w", err)
	}
	return r.GetGuestByID(ctx, g.FestID, id)
}

func (r *Repository) UpdateGuest(ctx context.Context, g Guest) (*Guest, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE hospitality_guests
		SET event_id = NULLIF($3, '')::uuid, name = $4, role_title = $5, organization = $6, phone = $7, email = $8,
		    arriving_at = $9, departing_at = $10, travel_mode = $11, travel_details = $12,
		    accommodation = $13, notes = $14, status = $15, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, g.FestID, g.ID, ptrStr(g.EventID), g.Name, g.RoleTitle, g.Organization, g.Phone, g.Email,
		g.ArrivingAt, g.DepartingAt, g.TravelMode, g.TravelDetails,
		g.Accommodation, g.Notes, g.Status,
	)
	if err != nil {
		return nil, fmt.Errorf("update guest: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrGuestNotFound
	}
	return r.GetGuestByID(ctx, g.FestID, g.ID)
}

func ptrStr(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func (r *Repository) DeleteGuest(ctx context.Context, festID, guestID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM hospitality_guests
		WHERE fest_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, festID, guestID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGuestNotFound
		}
		return fmt.Errorf("lock guest for delete: %w", err)
	}
	var hasApproved bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM hospitality_budget_items
			WHERE fest_id = $1::uuid AND guest_id = $2::uuid AND status = 'approved'
		)
	`, festID, guestID).Scan(&hasApproved); err != nil {
		return fmt.Errorf("check approved hospitality budget items: %w", err)
	}
	if hasApproved {
		return ErrBudgetAlreadyApproved
	}
	if _, err := tx.Exec(ctx, `DELETE FROM hospitality_guests WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, guestID); err != nil {
		return fmt.Errorf("delete guest: %w", err)
	}
	if r.auditor != nil {
		ev, evErr := pkgAudit.NewEvent(pkgAudit.ActionHospitalityGuestDeleted, pkgAudit.TargetHospitalityGuest, guestID,
			fmt.Sprintf("Deleted hospitality guest %s", guestID),
			pkgAudit.ModuleMutationMetadata{FestID: festID, Module: "hospitality", EntityID: guestID},
		)
		if evErr == nil {
			ev.FestID = &festID
			if meta, ok := pkgAudit.RequestMetaFromContext(ctx); ok && meta.ActorID != nil {
				ev.Actor.ID = meta.ActorID
			}
			if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
				return fmt.Errorf("record hospitality guest delete audit: %w", err)
			}
		}
	}
	return tx.Commit(ctx)
}

// --- POCs ---

func (r *Repository) ListPOCs(ctx context.Context, guestID string) ([]GuestPOC, error) {
	rows, err := r.db.Query(ctx, `
		SELECT p.id::text, p.fest_id::text, p.guest_id::text, p.member_id::text, p.user_id::text,
		       COALESCE(NULLIF(fm.invited_name, ''), u.name, fm.email, ''),
		       p.phone, p.whatsapp, p.alt_phone, p.email, p.shift_notes, p.is_primary,
		       p.assigned_by::text, p.created_at, p.updated_at
		FROM hospitality_guest_pocs p
		JOIN fest_members fm ON fm.id = p.member_id
		LEFT JOIN users u ON u.id = p.user_id
		WHERE p.guest_id = $1::uuid
		ORDER BY p.is_primary DESC, p.created_at ASC
	`, guestID)
	if err != nil {
		return nil, fmt.Errorf("list POCs: %w", err)
	}
	defer rows.Close()

	out := make([]GuestPOC, 0)
	for rows.Next() {
		var poc GuestPOC
		if err := rows.Scan(
			&poc.ID, &poc.FestID, &poc.GuestID, &poc.MemberID, &poc.UserID,
			&poc.MemberName, &poc.Phone, &poc.WhatsApp, &poc.AltPhone, &poc.Email,
			&poc.ShiftNotes, &poc.IsPrimary, &poc.AssignedBy, &poc.CreatedAt, &poc.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, poc)
	}
	return out, rows.Err()
}

func (r *Repository) GetPOCByID(ctx context.Context, guestID, pocID string) (*GuestPOC, error) {
	var poc GuestPOC
	err := r.db.QueryRow(ctx, `
		SELECT p.id::text, p.fest_id::text, p.guest_id::text, p.member_id::text, p.user_id::text,
		       COALESCE(NULLIF(fm.invited_name, ''), u.name, fm.email, ''),
		       p.phone, p.whatsapp, p.alt_phone, p.email, p.shift_notes, p.is_primary,
		       p.assigned_by::text, p.created_at, p.updated_at
		FROM hospitality_guest_pocs p
		JOIN fest_members fm ON fm.id = p.member_id
		LEFT JOIN users u ON u.id = p.user_id
		WHERE p.guest_id = $1::uuid AND p.id = $2::uuid
	`, guestID, pocID).Scan(
		&poc.ID, &poc.FestID, &poc.GuestID, &poc.MemberID, &poc.UserID,
		&poc.MemberName, &poc.Phone, &poc.WhatsApp, &poc.AltPhone, &poc.Email,
		&poc.ShiftNotes, &poc.IsPrimary, &poc.AssignedBy, &poc.CreatedAt, &poc.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPOCNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get POC: %w", err)
	}
	return &poc, nil
}

func (r *Repository) CreatePOC(ctx context.Context, poc GuestPOC) (*GuestPOC, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO hospitality_guest_pocs (
			fest_id, guest_id, member_id, user_id, phone, whatsapp, alt_phone,
			email, shift_notes, is_primary, assigned_by
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11::uuid)
		RETURNING id::text
	`, poc.FestID, poc.GuestID, poc.MemberID, poc.UserID, poc.Phone, poc.WhatsApp,
		poc.AltPhone, poc.Email, poc.ShiftNotes, poc.IsPrimary, poc.AssignedBy,
	).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicatePOC
		}
		return nil, fmt.Errorf("create POC: %w", err)
	}
	return r.GetPOCByID(ctx, poc.GuestID, id)
}

func (r *Repository) UpdatePOC(ctx context.Context, poc GuestPOC) (*GuestPOC, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE hospitality_guest_pocs
		SET phone = $3, whatsapp = $4, alt_phone = $5, email = $6,
		    shift_notes = $7, is_primary = $8, updated_at = CURRENT_TIMESTAMP
		WHERE guest_id = $1::uuid AND id = $2::uuid
	`, poc.GuestID, poc.ID, poc.Phone, poc.WhatsApp, poc.AltPhone, poc.Email, poc.ShiftNotes, poc.IsPrimary)
	if err != nil {
		return nil, fmt.Errorf("update POC: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrPOCNotFound
	}
	return r.GetPOCByID(ctx, poc.GuestID, poc.ID)
}

func (r *Repository) DeletePOC(ctx context.Context, guestID, pocID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM hospitality_guest_pocs WHERE guest_id = $1::uuid AND id = $2::uuid`, guestID, pocID)
	if err != nil {
		return fmt.Errorf("delete POC: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrPOCNotFound
	}
	return nil
}

// --- Guest Timeline ---

func (r *Repository) ListTimeline(ctx context.Context, guestID string) ([]TimelineItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, fest_id::text, guest_id::text, title, description, location,
		       scheduled_at, end_at, status, sort_order, created_by::text, created_at, updated_at
		FROM hospitality_guest_timeline
		WHERE guest_id = $1::uuid
		ORDER BY scheduled_at ASC, sort_order ASC, created_at ASC
	`, guestID)
	if err != nil {
		return nil, fmt.Errorf("list guest timeline: %w", err)
	}
	defer rows.Close()

	out := make([]TimelineItem, 0)
	for rows.Next() {
		var it TimelineItem
		if err := rows.Scan(
			&it.ID, &it.FestID, &it.GuestID, &it.Title, &it.Description, &it.Location,
			&it.ScheduledAt, &it.EndAt, &it.Status, &it.SortOrder, &it.CreatedBy, &it.CreatedAt, &it.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (r *Repository) GetTimelineItemByID(ctx context.Context, guestID, itemID string) (*TimelineItem, error) {
	var it TimelineItem
	err := r.db.QueryRow(ctx, `
		SELECT id::text, fest_id::text, guest_id::text, title, description, location,
		       scheduled_at, end_at, status, sort_order, created_by::text, created_at, updated_at
		FROM hospitality_guest_timeline
		WHERE guest_id = $1::uuid AND id = $2::uuid
	`, guestID, itemID).Scan(
		&it.ID, &it.FestID, &it.GuestID, &it.Title, &it.Description, &it.Location,
		&it.ScheduledAt, &it.EndAt, &it.Status, &it.SortOrder, &it.CreatedBy, &it.CreatedAt, &it.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTimelineItemNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get guest timeline item: %w", err)
	}
	return &it, nil
}

func (r *Repository) CreateTimelineItem(ctx context.Context, it TimelineItem) (*TimelineItem, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO hospitality_guest_timeline (
			fest_id, guest_id, title, description, location, scheduled_at, end_at, status, sort_order, created_by
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10::uuid)
		RETURNING id::text
	`, it.FestID, it.GuestID, it.Title, it.Description, it.Location,
		it.ScheduledAt, it.EndAt, it.Status, it.SortOrder, it.CreatedBy,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create guest timeline item: %w", err)
	}
	return r.GetTimelineItemByID(ctx, it.GuestID, id)
}

func (r *Repository) UpdateTimelineItem(ctx context.Context, it TimelineItem) (*TimelineItem, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE hospitality_guest_timeline
		SET title = $3, description = $4, location = $5, scheduled_at = $6,
		    end_at = $7, status = $8, sort_order = $9, updated_at = CURRENT_TIMESTAMP
		WHERE guest_id = $1::uuid AND id = $2::uuid
	`, it.GuestID, it.ID, it.Title, it.Description, it.Location, it.ScheduledAt, it.EndAt, it.Status, it.SortOrder)
	if err != nil {
		return nil, fmt.Errorf("update guest timeline item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrTimelineItemNotFound
	}
	return r.GetTimelineItemByID(ctx, it.GuestID, it.ID)
}

func (r *Repository) DeleteTimelineItem(ctx context.Context, guestID, itemID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM hospitality_guest_timeline WHERE guest_id = $1::uuid AND id = $2::uuid`, guestID, itemID)
	if err != nil {
		return fmt.Errorf("delete guest timeline item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTimelineItemNotFound
	}
	return nil
}

// --- Guest Budget Items ---

func (r *Repository) ListGuestBudgetItems(ctx context.Context, guestID string) ([]BudgetItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.id::text, b.fest_id::text, b.guest_id::text, g.name, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM hospitality_budget_items b
		JOIN hospitality_guests g ON g.id = b.guest_id
		WHERE b.guest_id = $1::uuid
		ORDER BY b.created_at DESC
	`, guestID)
	if err != nil {
		return nil, fmt.Errorf("list guest budget items: %w", err)
	}
	defer rows.Close()
	return scanBudgetItems(rows)
}

func (r *Repository) ListPendingBudgetItems(ctx context.Context, festID string) ([]BudgetItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.id::text, b.fest_id::text, b.guest_id::text, g.name, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM hospitality_budget_items b
		JOIN hospitality_guests g ON g.id = b.guest_id
		WHERE b.fest_id = $1::uuid AND b.status = 'pending_approval'
		ORDER BY b.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending hospitality budget items: %w", err)
	}
	defer rows.Close()
	return scanBudgetItems(rows)
}

func (r *Repository) GetBudgetItemByID(ctx context.Context, guestID, itemID string) (*BudgetItem, error) {
	var b BudgetItem
	err := r.db.QueryRow(ctx, `
		SELECT b.id::text, b.fest_id::text, b.guest_id::text, g.name, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM hospitality_budget_items b
		JOIN hospitality_guests g ON g.id = b.guest_id
		WHERE b.guest_id = $1::uuid AND b.id = $2::uuid
	`, guestID, itemID).Scan(
		&b.ID, &b.FestID, &b.GuestID, &b.GuestName, &b.Title, &b.EntryType,
		&b.Amount, &b.Reason, &b.ProofURL, &b.Status, &b.ReviewComment,
		&b.CreatedBy, &b.ReviewedBy, &b.ReviewedAt, &b.PnLEntryID,
		&b.CreatedAt, &b.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBudgetItemNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get guest budget item: %w", err)
	}
	return &b, nil
}

func (r *Repository) CreateBudgetItem(ctx context.Context, b BudgetItem, mergeFn BudgetPnLMergerFunc) (*BudgetItem, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create guest budget item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if b.Status == BudgetStatusApproved && b.PnLEntryID == nil && mergeFn != nil {
		actorID := ""
		if b.ReviewedBy != nil {
			actorID = *b.ReviewedBy
		} else if b.CreatedBy != nil {
			actorID = *b.CreatedBy
		}
		pnlID, mErr := mergeFn(ctx, tx, b.FestID, b.EntryType, b.Title, b.Amount, b.Reason, b.ProofURL, actorID)
		if mErr != nil {
			return nil, fmt.Errorf("merge guest budget item into P&L: %w", mErr)
		}
		b.PnLEntryID = &pnlID
	}

	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO hospitality_budget_items (
			fest_id, guest_id, title, entry_type, amount, reason, proof_url,
			status, created_by, reviewed_by, reviewed_at, pnl_entry_id
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9::uuid, $10::uuid, $11, $12::uuid)
		RETURNING id::text
	`, b.FestID, b.GuestID, b.Title, b.EntryType, b.Amount, b.Reason, b.ProofURL,
		b.Status, b.CreatedBy, b.ReviewedBy, b.ReviewedAt, b.PnLEntryID,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create guest budget item: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create guest budget item tx: %w", err)
	}
	return r.GetBudgetItemByID(ctx, b.GuestID, id)
}

func (r *Repository) ReviewBudgetItemTx(
	ctx context.Context,
	festID, guestID, itemID, reviewerID, decision, comment string,
	mergeFn BudgetPnLMergerFunc,
) (*BudgetItem, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin review guest budget item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existing BudgetItem
	err = tx.QueryRow(ctx, `
		SELECT b.id::text, b.fest_id::text, b.guest_id::text, g.name, b.title, b.entry_type,
		       b.amount::float8, b.reason, b.proof_url, b.status, b.review_comment,
		       b.created_by::text, b.reviewed_by::text, b.reviewed_at, b.pnl_entry_id::text,
		       b.created_at, b.updated_at
		FROM hospitality_budget_items b
		JOIN hospitality_guests g ON g.id = b.guest_id
		WHERE b.guest_id = $1::uuid AND b.id = $2::uuid
		FOR UPDATE OF b
	`, guestID, itemID).Scan(
		&existing.ID, &existing.FestID, &existing.GuestID, &existing.GuestName, &existing.Title, &existing.EntryType,
		&existing.Amount, &existing.Reason, &existing.ProofURL, &existing.Status, &existing.ReviewComment,
		&existing.CreatedBy, &existing.ReviewedBy, &existing.ReviewedAt, &existing.PnLEntryID,
		&existing.CreatedAt, &existing.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBudgetItemNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock guest budget item: %w", err)
	}
	if existing.FestID != festID {
		return nil, ErrBudgetItemNotFound
	}

	if err := pnl.CheckBudgetReviewSeparationOfDuties(existing.CreatedBy, reviewerID, decision); err != nil {
		return nil, ErrForbidden
	}

	nextStatus, revBy, revAt, revComment, shouldMerge, err := pnl.TransitionBudgetReview(existing.Status, decision, comment, reviewerID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, pnl.ErrBudgetAlreadyApproved) {
			return nil, ErrBudgetAlreadyApproved
		}
		return nil, ErrBudgetNotReviewable
	}
	existing.Status = nextStatus
	existing.ReviewedBy = revBy
	existing.ReviewedAt = revAt
	existing.ReviewComment = revComment

	if shouldMerge && mergeFn != nil && existing.PnLEntryID == nil {
		reason := fmt.Sprintf("[Guest: %s] %s", existing.GuestName, existing.Reason)
		pnlID, mErr := mergeFn(ctx, tx, festID, existing.EntryType, existing.Title, existing.Amount, reason, existing.ProofURL, reviewerID)
		if mErr != nil {
			return nil, fmt.Errorf("merge guest budget item into P&L: %w", mErr)
		}
		existing.PnLEntryID = &pnlID
	}

	tag, err := tx.Exec(ctx, `
		UPDATE hospitality_budget_items
		SET status = $3, review_comment = $4, reviewed_by = $5::uuid, reviewed_at = $6,
		    pnl_entry_id = $7::uuid, updated_at = CURRENT_TIMESTAMP
		WHERE guest_id = $1::uuid AND id = $2::uuid
	`, existing.GuestID, existing.ID, existing.Status, existing.ReviewComment, existing.ReviewedBy, existing.ReviewedAt, existing.PnLEntryID)
	if err != nil {
		return nil, fmt.Errorf("update reviewed guest budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrBudgetItemNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit review guest budget item tx: %w", err)
	}
	return r.GetBudgetItemByID(ctx, guestID, itemID)
}

func (r *Repository) UpdateBudgetItem(ctx context.Context, b BudgetItem) (*BudgetItem, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE hospitality_budget_items
		SET title = $3, entry_type = $4, amount = $5, reason = $6, proof_url = $7,
		    status = $8,
		    review_comment = CASE WHEN $8 = 'pending_approval' THEN '' ELSE $9 END,
		    reviewed_by = CASE WHEN $8 = 'pending_approval' THEN NULL ELSE $10::uuid END,
		    reviewed_at = CASE WHEN $8 = 'pending_approval' THEN NULL ELSE $11::timestamptz END,
		    pnl_entry_id = $12::uuid, updated_at = CURRENT_TIMESTAMP
		WHERE guest_id = $1::uuid AND id = $2::uuid AND status <> 'approved'
	`, b.GuestID, b.ID, b.Title, b.EntryType, b.Amount, b.Reason, b.ProofURL,
		b.Status, b.ReviewComment, b.ReviewedBy, b.ReviewedAt, b.PnLEntryID,
	)
	if err != nil {
		return nil, fmt.Errorf("update guest budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrBudgetAlreadyApproved
	}
	return r.GetBudgetItemByID(ctx, b.GuestID, b.ID)
}

func (r *Repository) DeleteBudgetItem(ctx context.Context, guestID, itemID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM hospitality_budget_items WHERE guest_id = $1::uuid AND id = $2::uuid AND status <> 'approved'`, guestID, itemID)
	if err != nil {
		return fmt.Errorf("delete guest budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrBudgetAlreadyApproved
	}
	return nil
}

func scanBudgetItems(rows pgx.Rows) ([]BudgetItem, error) {
	out := make([]BudgetItem, 0)
	for rows.Next() {
		var b BudgetItem
		if err := rows.Scan(
			&b.ID, &b.FestID, &b.GuestID, &b.GuestName, &b.Title, &b.EntryType,
			&b.Amount, &b.Reason, &b.ProofURL, &b.Status, &b.ReviewComment,
			&b.CreatedBy, &b.ReviewedBy, &b.ReviewedAt, &b.PnLEntryID,
			&b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// TimelineEntryRow is a narrow hospitality schedule projection for the fest-level unified timeline.
type TimelineEntryRow struct {
	ID          string
	GuestID     string
	Title       string
	Description string
	Venue       string
	StartTime   time.Time
	EndTime     *time.Time
	Status      string
}

// ListItemsForFestTimeline returns both guest itinerary items (hospitality_guest_timeline)
// and guest arrival/departure timestamps within the optional [from, to] window.
// When onlyForUserID is non-empty, results are restricted to guests where that user is an assigned POC.
func (r *Repository) ListItemsForFestTimeline(ctx context.Context, festID, onlyForUserID string, from, to *time.Time) ([]TimelineEntryRow, error) {
	out := make([]TimelineEntryRow, 0)

	// 1. Scheduled guest itinerary items.
	where := []string{"ti.fest_id = $1::uuid"}
	args := []any{festID}
	idx := 2
	if onlyForUserID != "" {
		where = append(where, fmt.Sprintf("EXISTS (SELECT 1 FROM hospitality_guest_pocs p JOIN fest_members fm ON fm.id = p.member_id WHERE p.guest_id = g.id AND fm.user_id = $%d::uuid)", idx))
		args = append(args, onlyForUserID)
		idx++
	}
	if from != nil {
		where = append(where, fmt.Sprintf("COALESCE(ti.end_at, ti.scheduled_at) >= $%d", idx))
		args = append(args, *from)
		idx++
	}
	if to != nil {
		where = append(where, fmt.Sprintf("ti.scheduled_at <= $%d", idx))
		args = append(args, *to)
		idx++
	}
	q := fmt.Sprintf(`
		SELECT ti.id::text, ti.guest_id::text, g.name || ': ' || ti.title,
		       COALESCE(ti.description, ''), COALESCE(ti.location, ''),
		       ti.scheduled_at, ti.end_at, ti.status
		FROM hospitality_guest_timeline ti
		JOIN hospitality_guests g ON g.id = ti.guest_id
		WHERE %s
		ORDER BY ti.scheduled_at ASC
	`, strings.Join(where, " AND "))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list hospitality timeline items for fest timeline: %w", err)
	}
	for rows.Next() {
		var row TimelineEntryRow
		if err := rows.Scan(&row.ID, &row.GuestID, &row.Title, &row.Description, &row.Venue, &row.StartTime, &row.EndTime, &row.Status); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan hospitality timeline item: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// 2. Guest arrival & departure markers.
	gWhere := []string{"fest_id = $1::uuid", "(arriving_at IS NOT NULL OR departing_at IS NOT NULL)"}
	gArgs := []any{festID}
	if onlyForUserID != "" {
		gWhere = append(gWhere, "EXISTS (SELECT 1 FROM hospitality_guest_pocs p JOIN fest_members fm ON fm.id = p.member_id WHERE p.guest_id = hospitality_guests.id AND fm.user_id = $2::uuid)")
		gArgs = append(gArgs, onlyForUserID)
	}
	gRows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT id::text, name, COALESCE(accommodation, ''), COALESCE(travel_details, ''),
		       arriving_at, departing_at, status
		FROM hospitality_guests
		WHERE %s
	`, strings.Join(gWhere, " AND ")), gArgs...)
	if err != nil {
		return nil, fmt.Errorf("list hospitality guests for fest timeline: %w", err)
	}
	defer gRows.Close()

	inWindow := func(t time.Time) bool {
		if from != nil && t.Before(*from) {
			return false
		}
		if to != nil && t.After(*to) {
			return false
		}
		return true
	}

	for gRows.Next() {
		var id, name, accommodation, travel, status string
		var arrivingAt, departingAt *time.Time
		if err := gRows.Scan(&id, &name, &accommodation, &travel, &arrivingAt, &departingAt, &status); err != nil {
			return nil, fmt.Errorf("scan hospitality guest for fest timeline: %w", err)
		}
		if arrivingAt != nil && inWindow(*arrivingAt) {
			out = append(out, TimelineEntryRow{
				ID:          id + ":arrival",
				GuestID:     id,
				Title:       "Arrival: " + name,
				Description: travel,
				Venue:       accommodation,
				StartTime:   *arrivingAt,
				Status:      status,
			})
		}
		if departingAt != nil && inWindow(*departingAt) {
			out = append(out, TimelineEntryRow{
				ID:          id + ":departure",
				GuestID:     id,
				Title:       "Departure: " + name,
				Description: travel,
				Venue:       accommodation,
				StartTime:   *departingAt,
				Status:      status,
			})
		}
	}
	return out, gRows.Err()
}

func (r *Repository) GenerateTasksFromGuest(ctx context.Context, festID string, guest *Guest, actorID string) ([]string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin generate hospitality tasks tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Collect guest POC member IDs so newly generated tasks are auto-assigned.
	var pocMemberIDs []string
	pocRows, err := tx.Query(ctx, `
		SELECT member_id::text
		FROM hospitality_guest_pocs
		WHERE fest_id = $1::uuid AND guest_id = $2::uuid
		ORDER BY is_primary DESC, created_at ASC
	`, festID, guest.ID)
	if err != nil {
		return nil, fmt.Errorf("list guest pocs for task generation: %w", err)
	}
	for pocRows.Next() {
		var mid string
		if err := pocRows.Scan(&mid); err != nil {
			pocRows.Close()
			return nil, err
		}
		pocMemberIDs = append(pocMemberIDs, mid)
	}
	pocRows.Close()
	if err := pocRows.Err(); err != nil {
		return nil, err
	}

	type candidate struct {
		title       string
		description string
		priority    string
		deadline    *time.Time
		linkedType  string
		linkedID    string
	}
	candidates := make([]candidate, 0, 4)

	if guest.ArrivingAt != nil {
		desc := strings.TrimSpace(fmt.Sprintf("Pickup for guest %s. %s", guest.Name, guest.TravelDetails))
		candidates = append(candidates, candidate{
			title:       truncateStr(fmt.Sprintf("Guest pickup: %s", guest.Name), 200),
			description: desc,
			priority:    "high",
			deadline:    guest.ArrivingAt,
			linkedType:  "hospitality_guest",
			linkedID:    guest.ID,
		})
	}
	if guest.DepartingAt != nil {
		desc := strings.TrimSpace(fmt.Sprintf("Drop-off for guest %s. %s", guest.Name, guest.TravelDetails))
		candidates = append(candidates, candidate{
			title:       truncateStr(fmt.Sprintf("Guest drop-off: %s", guest.Name), 200),
			description: desc,
			priority:    "medium",
			deadline:    guest.DepartingAt,
			linkedType:  "hospitality_guest",
			linkedID:    guest.ID,
		})
	}

	tlRows, err := tx.Query(ctx, `
		SELECT id::text, title, description, location, scheduled_at
		FROM hospitality_guest_timeline
		WHERE fest_id = $1::uuid AND guest_id = $2::uuid AND status <> 'cancelled'
		ORDER BY scheduled_at ASC
	`, festID, guest.ID)
	if err != nil {
		return nil, fmt.Errorf("list guest timeline for task generation: %w", err)
	}
	for tlRows.Next() {
		var id, title, desc, loc string
		var scheduledAt time.Time
		if err := tlRows.Scan(&id, &title, &desc, &loc, &scheduledAt); err != nil {
			tlRows.Close()
			return nil, err
		}
		if loc != "" {
			if desc != "" {
				desc += "\n"
			}
			desc += "Location: " + loc
		}
		tCopy := scheduledAt
		candidates = append(candidates, candidate{
			title:       truncateStr(fmt.Sprintf("%s: %s", guest.Name, title), 200),
			description: desc,
			priority:    "medium",
			deadline:    &tCopy,
			linkedType:  "hospitality_timeline_item",
			linkedID:    id,
		})
	}
	tlRows.Close()
	if err := tlRows.Err(); err != nil {
		return nil, err
	}

	createdIDs := make([]string, 0, len(candidates))
	for _, c := range candidates {
		// Idempotent guard: never duplicate a task with the same link + title.
		var exists bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM fest_tasks
				WHERE fest_id = $1::uuid
				  AND linked_type = $2
				  AND linked_id = $3::uuid
				  AND title = $4
			)
		`, festID, c.linkedType, c.linkedID, c.title).Scan(&exists); err != nil {
			return nil, fmt.Errorf("check existing hospitality task: %w", err)
		}
		if exists {
			continue
		}

		var taskID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO fest_tasks (
				fest_id, title, description, status, priority, deadline,
				linked_type, linked_id, created_by
			)
			VALUES ($1::uuid, $2, $3, 'todo', $4, $5, $6, $7::uuid, NULLIF($8, '')::uuid)
			RETURNING id::text
		`, festID, c.title, c.description, c.priority, c.deadline, c.linkedType, c.linkedID, actorID).Scan(&taskID); err != nil {
			return nil, fmt.Errorf("insert hospitality task: %w", err)
		}
		for _, mid := range pocMemberIDs {
			_, _ = tx.Exec(ctx, `
				INSERT INTO fest_task_assignees (task_id, member_id)
				VALUES ($1::uuid, $2::uuid)
				ON CONFLICT DO NOTHING
			`, taskID, mid)
		}
		createdIDs = append(createdIDs, taskID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit generate hospitality tasks tx: %w", err)
	}
	return createdIDs, nil
}

func truncateStr(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return strings.TrimSpace(s[:max])
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
