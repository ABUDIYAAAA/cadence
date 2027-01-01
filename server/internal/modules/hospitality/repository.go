package hospitality

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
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
		       COALESCE(NULLIF(fm.name, ''), u.name, ''),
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
			SELECT 1 FROM hospitality_guest_pocs
			WHERE guest_id = $1::uuid AND user_id = $2::uuid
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
		       g.created_by::text, g.created_at, g.updated_at
		FROM hospitality_guests g
		WHERE g.fest_id = $1::uuid
	`
	args := []any{festID}
	if onlyForUserID != "" {
		q += ` AND EXISTS (SELECT 1 FROM hospitality_guest_pocs p WHERE p.guest_id = g.id AND p.user_id = $2::uuid)`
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
			&g.POCCount, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt,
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
		       COALESCE(NULLIF(fm.name, ''), u.name, fm.email, ''),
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
		       g.created_by::text, g.created_at, g.updated_at
		FROM hospitality_guests g
		WHERE g.fest_id = $1::uuid AND g.id = $2::uuid
	`, festID, guestID).Scan(
		&g.ID, &g.FestID, &g.Name, &g.RoleTitle, &g.Organization,
		&g.Phone, &g.Email, &g.ArrivingAt, &g.DepartingAt,
		&g.TravelMode, &g.TravelDetails, &g.Accommodation, &g.Notes, &g.Status,
		&g.POCCount, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt,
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

func (r *Repository) CreateGuest(ctx context.Context, g Guest) (*Guest, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO hospitality_guests (
			fest_id, name, role_title, organization, phone, email,
			arriving_at, departing_at, travel_mode, travel_details,
			accommodation, notes, status, created_by
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14::uuid)
		RETURNING id::text
	`, g.FestID, g.Name, g.RoleTitle, g.Organization, g.Phone, g.Email,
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
		SET name = $3, role_title = $4, organization = $5, phone = $6, email = $7,
		    arriving_at = $8, departing_at = $9, travel_mode = $10, travel_details = $11,
		    accommodation = $12, notes = $13, status = $14, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, g.FestID, g.ID, g.Name, g.RoleTitle, g.Organization, g.Phone, g.Email,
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

func (r *Repository) DeleteGuest(ctx context.Context, festID, guestID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM hospitality_guests WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, guestID)
	if err != nil {
		return fmt.Errorf("delete guest: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrGuestNotFound
	}
	return nil
}

// --- POCs ---

func (r *Repository) ListPOCs(ctx context.Context, guestID string) ([]GuestPOC, error) {
	rows, err := r.db.Query(ctx, `
		SELECT p.id::text, p.fest_id::text, p.guest_id::text, p.member_id::text, p.user_id::text,
		       COALESCE(NULLIF(fm.name, ''), u.name, fm.email, ''),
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
		       COALESCE(NULLIF(fm.name, ''), u.name, fm.email, ''),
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

func (r *Repository) CreateBudgetItem(ctx context.Context, b BudgetItem) (*BudgetItem, error) {
	var id string
	err := r.db.QueryRow(ctx, `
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
	return r.GetBudgetItemByID(ctx, b.GuestID, id)
}

func (r *Repository) UpdateBudgetItem(ctx context.Context, b BudgetItem) (*BudgetItem, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE hospitality_budget_items
		SET title = $3, entry_type = $4, amount = $5, reason = $6, proof_url = $7,
		    status = $8, review_comment = $9, reviewed_by = $10::uuid, reviewed_at = $11,
		    pnl_entry_id = $12::uuid, updated_at = CURRENT_TIMESTAMP
		WHERE guest_id = $1::uuid AND id = $2::uuid
	`, b.GuestID, b.ID, b.Title, b.EntryType, b.Amount, b.Reason, b.ProofURL,
		b.Status, b.ReviewComment, b.ReviewedBy, b.ReviewedAt, b.PnLEntryID,
	)
	if err != nil {
		return nil, fmt.Errorf("update guest budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrBudgetItemNotFound
	}
	return r.GetBudgetItemByID(ctx, b.GuestID, b.ID)
}

func (r *Repository) DeleteBudgetItem(ctx context.Context, guestID, itemID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM hospitality_budget_items WHERE guest_id = $1::uuid AND id = $2::uuid`, guestID, itemID)
	if err != nil {
		return fmt.Errorf("delete guest budget item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrBudgetItemNotFound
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

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
