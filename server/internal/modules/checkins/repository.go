package checkins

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

func (r *Repository) GetMemberID(ctx context.Context, festID, userID string) (string, error) {
	var memberID string
	err := r.db.QueryRow(ctx, `
		SELECT id::text FROM fest_members
		WHERE fest_id = $1::uuid AND user_id = $2::uuid
		LIMIT 1
	`, festID, userID).Scan(&memberID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrForbidden
		}
		return "", fmt.Errorf("lookup fest member id: %w", err)
	}
	return memberID, nil
}

// --- Gate CRUD ---

func (r *Repository) ListGates(ctx context.Context, festID string) ([]Gate, error) {
	rows, err := r.db.Query(ctx, `
		SELECT g.id::text, g.fest_id::text, g.name, g.description, g.scan_mode,
		       g.requires_gate_id::text, COALESCE(p.name, ''),
		       g.event_id::text, g.timeline_item_id::text, g.task_id::text,
		       g.allow_self_checkin, g.is_active, g.code_mode,
		       g.static_code, g.rotating_secret, g.code_rotation_seconds,
		       g.opens_at, g.closes_at,
		       (SELECT COUNT(*)::int FROM checkin_records cr WHERE cr.gate_id = g.id AND cr.reversed_at IS NULL) AS checked_in_count,
		       g.created_by::text, g.created_at, g.updated_at
		FROM checkin_gates g
		LEFT JOIN checkin_gates p ON p.id = g.requires_gate_id
		WHERE g.fest_id = $1::uuid
		ORDER BY g.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list checkin gates: %w", err)
	}
	defer rows.Close()

	out := make([]Gate, 0)
	for rows.Next() {
		var g Gate
		if err := rows.Scan(
			&g.ID, &g.FestID, &g.Name, &g.Description, &g.ScanMode,
			&g.RequiresGateID, &g.RequiresGateName,
			&g.EventID, &g.TimelineItemID, &g.TaskID,
			&g.AllowSelfCheckin, &g.IsActive, &g.CodeMode,
			&g.StaticCode, &g.RotatingSecret, &g.CodeRotationSeconds,
			&g.OpensAt, &g.ClosesAt, &g.CheckedInCount,
			&g.CreatedBy, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan checkin gate: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CountActiveGatesForEvent returns the number of active check-in gates linked to eventID.
func (r *Repository) CountActiveGatesForEvent(ctx context.Context, eventID string) (int, error) {
	var count int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM checkin_gates WHERE event_id = $1::uuid AND is_active = TRUE
	`, eventID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count active checkin gates for event: %w", err)
	}
	return count, nil
}

// ListAvailableSelfCheckinGates returns ONLY active gates where allow_self_checkin = TRUE.
// Staff-only gates and secret codes are never exposed to participants.
func (r *Repository) ListAvailableSelfCheckinGates(ctx context.Context, festID, userID string) ([]AvailableGate, error) {
	rows, err := r.db.Query(ctx, `
		SELECT g.id::text, g.name, g.description,
		       g.requires_gate_id::text, COALESCE(p.name, ''),
		       g.event_id::text, g.timeline_item_id::text, g.task_id::text,
		       g.code_mode, g.opens_at, g.closes_at,
		       cr.checked_in_at
		FROM checkin_gates g
		LEFT JOIN checkin_gates p ON p.id = g.requires_gate_id
		LEFT JOIN checkin_records cr ON cr.gate_id = g.id AND cr.user_id = $2::uuid AND cr.reversed_at IS NULL
		WHERE g.fest_id = $1::uuid
		  AND g.allow_self_checkin = TRUE
		  AND g.is_active = TRUE
		ORDER BY g.created_at ASC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list available self-checkin gates: %w", err)
	}
	defer rows.Close()

	out := make([]AvailableGate, 0)
	for rows.Next() {
		var g AvailableGate
		var checkedInAt *time.Time
		if err := rows.Scan(
			&g.ID, &g.Name, &g.Description,
			&g.RequiresGateID, &g.RequiresGateName,
			&g.EventID, &g.TimelineItemID, &g.TaskID,
			&g.CodeMode, &g.OpensAt, &g.ClosesAt,
			&checkedInAt,
		); err != nil {
			return nil, fmt.Errorf("scan available gate: %w", err)
		}
		if checkedInAt != nil {
			g.AlreadyCheckedIn = true
			g.CheckedInAt = checkedInAt
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *Repository) GetGateByID(ctx context.Context, festID, gateID string) (*Gate, error) {
	var g Gate
	err := r.db.QueryRow(ctx, `
		SELECT g.id::text, g.fest_id::text, g.name, g.description, g.scan_mode,
		       g.requires_gate_id::text, COALESCE(p.name, ''),
		       g.event_id::text, g.timeline_item_id::text, g.task_id::text,
		       g.allow_self_checkin, g.is_active, g.code_mode,
		       g.static_code, g.rotating_secret, g.code_rotation_seconds,
		       g.opens_at, g.closes_at,
		       (SELECT COUNT(*)::int FROM checkin_records cr WHERE cr.gate_id = g.id AND cr.reversed_at IS NULL) AS checked_in_count,
		       g.created_by::text, g.created_at, g.updated_at
		FROM checkin_gates g
		LEFT JOIN checkin_gates p ON p.id = g.requires_gate_id
		WHERE g.fest_id = $1::uuid AND g.id = $2::uuid
	`, festID, gateID).Scan(
		&g.ID, &g.FestID, &g.Name, &g.Description, &g.ScanMode,
		&g.RequiresGateID, &g.RequiresGateName,
		&g.EventID, &g.TimelineItemID, &g.TaskID,
		&g.AllowSelfCheckin, &g.IsActive, &g.CodeMode,
		&g.StaticCode, &g.RotatingSecret, &g.CodeRotationSeconds,
		&g.OpensAt, &g.ClosesAt, &g.CheckedInCount,
		&g.CreatedBy, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrGateNotFound
		}
		return nil, fmt.Errorf("get checkin gate: %w", err)
	}
	return &g, nil
}

func (r *Repository) CreateGate(ctx context.Context, g Gate) (*Gate, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO checkin_gates (
			fest_id, name, description, scan_mode, requires_gate_id,
			event_id, timeline_item_id, task_id,
			allow_self_checkin, is_active, code_mode,
			static_code, rotating_secret, code_rotation_seconds,
			opens_at, closes_at, created_by
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING id::text
	`, g.FestID, g.Name, g.Description, g.ScanMode, g.RequiresGateID,
		g.EventID, g.TimelineItemID, g.TaskID,
		g.AllowSelfCheckin, g.IsActive, g.CodeMode,
		g.StaticCode, g.RotatingSecret, g.CodeRotationSeconds,
		g.OpensAt, g.ClosesAt, g.CreatedBy,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create checkin gate: %w", err)
	}
	return r.GetGateByID(ctx, g.FestID, id)
}

func (r *Repository) UpdateGate(ctx context.Context, g Gate) (*Gate, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE checkin_gates
		SET name = $3, description = $4, scan_mode = $5, requires_gate_id = $6,
		    event_id = $7, timeline_item_id = $8, task_id = $9,
		    allow_self_checkin = $10, is_active = $11, code_mode = $12,
		    static_code = $13, rotating_secret = $14, code_rotation_seconds = $15,
		    opens_at = $16, closes_at = $17, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, g.FestID, g.ID, g.Name, g.Description, g.ScanMode, g.RequiresGateID,
		g.EventID, g.TimelineItemID, g.TaskID,
		g.AllowSelfCheckin, g.IsActive, g.CodeMode,
		g.StaticCode, g.RotatingSecret, g.CodeRotationSeconds,
		g.OpensAt, g.ClosesAt,
	)
	if err != nil {
		return nil, fmt.Errorf("update checkin gate: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrGateNotFound
	}
	return r.GetGateByID(ctx, g.FestID, g.ID)
}

func (r *Repository) DeleteGate(ctx context.Context, festID, gateID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `DELETE FROM checkin_gates WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, gateID)
	if err != nil {
		return fmt.Errorf("delete checkin gate: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrGateNotFound
	}
	if r.auditor != nil {
		ev, evErr := pkgAudit.NewEvent(pkgAudit.ActionCheckinGateDeleted, pkgAudit.TargetCheckinGate, gateID,
			fmt.Sprintf("Deleted check-in gate %s", gateID),
			pkgAudit.ModuleMutationMetadata{FestID: festID, Module: "checkins", EntityID: gateID},
		)
		if evErr == nil {
			ev.FestID = &festID
			if meta, ok := pkgAudit.RequestMetaFromContext(ctx); ok && meta.ActorID != nil {
				ev.Actor.ID = meta.ActorID
			}
			if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
				return fmt.Errorf("record checkin gate delete audit: %w", err)
			}
		}
	}
	return tx.Commit(ctx)
}

// HasPrerequisiteCycle checks whether setting gateID.requires_gate_id = reqGateID creates a cycle.
func (r *Repository) HasPrerequisiteCycle(ctx context.Context, festID, gateID, reqGateID string) (bool, error) {
	if gateID != "" && gateID == reqGateID {
		return true, nil
	}
	var cur *string
	next := reqGateID
	visited := make(map[string]struct{})
	for i := 0; i < 32 && next != ""; i++ {
		if _, seen := visited[next]; seen {
			return true, nil
		}
		visited[next] = struct{}{}
		err := r.db.QueryRow(ctx, `
			SELECT requires_gate_id::text FROM checkin_gates WHERE fest_id = $1::uuid AND id = $2::uuid
		`, festID, next).Scan(&cur)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, ErrGateNotFound
			}
			return false, err
		}
		if cur == nil || *cur == "" {
			return false, nil
		}
		if gateID != "" && *cur == gateID {
			return true, nil
		}
		next = *cur
	}
	return false, nil
}

// --- Scanning / Check-In Persistence ---

func (r *Repository) HasCheckedIn(ctx context.Context, gateID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM checkin_records WHERE gate_id = $1::uuid AND user_id = $2::uuid AND reversed_at IS NULL)
	`, gateID, userID).Scan(&ok)
	return ok, err
}

// TeamCheckinMember holds one resolved team member ready for atomic check-in.
type TeamCheckinMember struct {
	UserID   string
	MemberID *string
}

func (r *Repository) RecordSingleCheckin(ctx context.Context, festID, gateID, userID string, memberID, teamID, scannedBy *string, method string) (*ScanMemberOutcome, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin checkin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	outcome, err := recordSingleCheckinTx(ctx, tx, festID, gateID, userID, memberID, teamID, scannedBy, method)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit checkin tx: %w", err)
	}
	return outcome, nil
}

// RecordTeamCheckinTx checks prerequisite gates and inserts check-in records for every member
// inside a single database transaction so a failing prerequisite never leaves partial check-ins.
func (r *Repository) RecordTeamCheckinTx(
	ctx context.Context,
	festID string,
	gate *Gate,
	members []TeamCheckinMember,
	teamID, scannedBy, method string,
) ([]ScanMemberOutcome, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin team checkin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, m := range members {
		if gate.RequiresGateID != nil && *gate.RequiresGateID != "" {
			var ok bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM checkin_records WHERE gate_id = $1::uuid AND user_id = $2::uuid AND reversed_at IS NULL)
			`, *gate.RequiresGateID, m.UserID).Scan(&ok); err != nil {
				return nil, fmt.Errorf("check team prerequisite gate: %w", err)
			}
			if !ok {
				return nil, &PrerequisiteNotMetError{
					RequiredGateID:   *gate.RequiresGateID,
					RequiredGateName: gate.RequiresGateName,
				}
			}
		}
	}

	teamPtr := teamID
	scannerPtr := scannedBy
	outcomes := make([]ScanMemberOutcome, 0, len(members))
	for _, m := range members {
		outcome, err := recordSingleCheckinTx(ctx, tx, festID, gate.ID, m.UserID, m.MemberID, &teamPtr, &scannerPtr, method)
		if err != nil {
			return nil, err
		}
		outcomes = append(outcomes, *outcome)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit team checkin tx: %w", err)
	}
	return outcomes, nil
}

func recordSingleCheckinTx(ctx context.Context, tx pgx.Tx, festID, gateID, userID string, memberID, teamID, scannedBy *string, method string) (*ScanMemberOutcome, error) {
	var (
		outcome   ScanMemberOutcome
		inserted  bool
		checkedAt time.Time
	)

	// Step 1: Attempt insert. On conflict under READ COMMITTED, DO NOTHING yields ErrNoRows
	// without exposing uncommitted concurrent rows.
	err := tx.QueryRow(ctx, `
		INSERT INTO checkin_records (fest_id, gate_id, user_id, member_id, team_id, method, scanned_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7)
		ON CONFLICT (gate_id, user_id) WHERE reversed_at IS NULL DO NOTHING
		RETURNING checked_in_at
	`, festID, gateID, userID, memberID, teamID, method, scannedBy).Scan(&checkedAt)
	if err == nil {
		inserted = true
	} else if errors.Is(err, pgx.ErrNoRows) {
		// Step 2: Separate SELECT sees the committed winning row cleanly under READ COMMITTED.
		if err := tx.QueryRow(ctx, `
			SELECT checked_in_at
			FROM checkin_records
			WHERE gate_id = $1::uuid AND user_id = $2::uuid AND reversed_at IS NULL
		`, gateID, userID).Scan(&checkedAt); err != nil {
			return nil, fmt.Errorf("load existing checkin: %w", err)
		}
		inserted = false
	} else {
		return nil, fmt.Errorf("record checkin: %w", err)
	}

	var name, email string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(name, ''), COALESCE(email, '')
		FROM users
		WHERE id = $1::uuid
	`, userID).Scan(&name, &email); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("load checkin user: %w", err)
	}

	outcome.UserID = userID
	outcome.UserName = name
	outcome.UserEmail = email
	outcome.CheckedInAt = checkedAt
	outcome.AlreadyCheckedIn = !inserted
	return &outcome, nil
}

// --- Records, Analytics & Export ---

func (r *Repository) ListRecords(ctx context.Context, festID, gateID, search string, limit, offset int) ([]Record, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	q := `
		SELECT cr.id::text, cr.fest_id::text, cr.gate_id::text, g.name,
		       cr.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       cr.member_id::text, cr.team_id::text, COALESCE(t.name, ''),
		       cr.method, cr.scanned_by::text, COALESCE(sc.name, ''), cr.checked_in_at
		FROM checkin_records cr
		JOIN checkin_gates g ON g.id = cr.gate_id
		JOIN users u ON u.id = cr.user_id
		LEFT JOIN event_teams t ON t.id = cr.team_id
		LEFT JOIN users sc ON sc.id = cr.scanned_by
		WHERE cr.fest_id = $1::uuid AND cr.gate_id = $2::uuid AND cr.reversed_at IS NULL
		  AND ($3 = '' OR LOWER(u.name) LIKE '%' || LOWER($3) || '%' OR LOWER(u.email) LIKE '%' || LOWER($3) || '%' OR LOWER(COALESCE(t.name, '')) LIKE '%' || LOWER($3) || '%')
		ORDER BY cr.checked_in_at DESC
		LIMIT $4 OFFSET $5
	`
	rows, err := r.db.Query(ctx, q, festID, gateID, strings.TrimSpace(search), limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list checkin records: %w", err)
	}
	defer rows.Close()

	out := make([]Record, 0)
	for rows.Next() {
		var rec Record
		if err := rows.Scan(
			&rec.ID, &rec.FestID, &rec.GateID, &rec.GateName,
			&rec.UserID, &rec.UserName, &rec.UserEmail,
			&rec.MemberID, &rec.TeamID, &rec.TeamName,
			&rec.Method, &rec.ScannedBy, &rec.ScannerName, &rec.CheckedInAt,
		); err != nil {
			return nil, fmt.Errorf("scan checkin record: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// MaxExportRecords caps CSV exports to prevent unbounded memory growth while avoiding UI page truncation.
const MaxExportRecords = 50000

// ListRecordsForExport returns up to MaxExportRecords check-in records for CSV export,
// separate from the paginated UI ListRecords endpoint.
// ExportCursor streams check-in records directly from pgx.Rows without buffering the full result set.
type ExportCursor struct {
	rows pgx.Rows
}

func (c *ExportCursor) Close() {
	if c != nil && c.rows != nil {
		c.rows.Close()
	}
}

func (c *ExportCursor) ForEach(fn func(Record) error) error {
	for c.rows.Next() {
		var rec Record
		if err := c.rows.Scan(
			&rec.ID, &rec.FestID, &rec.GateID, &rec.GateName,
			&rec.UserID, &rec.UserName, &rec.UserEmail,
			&rec.MemberID, &rec.TeamID, &rec.TeamName,
			&rec.Method, &rec.ScannedBy, &rec.ScannerName, &rec.CheckedInAt,
		); err != nil {
			return fmt.Errorf("scan checkin record for export: %w", err)
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return c.rows.Err()
}

// OpenRecordsExport opens a streaming cursor over all check-in records for a gate (no row cap).
// Callers must always call cursor.Close().
func (r *Repository) OpenRecordsExport(ctx context.Context, festID, gateID string) (*ExportCursor, error) {
	const q = `
		SELECT cr.id::text, cr.fest_id::text, cr.gate_id::text, g.name,
		       cr.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       cr.member_id::text, cr.team_id::text, COALESCE(t.name, ''),
		       cr.method, cr.scanned_by::text, COALESCE(sc.name, ''), cr.checked_in_at
		FROM checkin_records cr
		JOIN checkin_gates g ON g.id = cr.gate_id
		JOIN users u ON u.id = cr.user_id
		LEFT JOIN event_teams t ON t.id = cr.team_id
		LEFT JOIN users sc ON sc.id = cr.scanned_by
		WHERE cr.fest_id = $1::uuid AND cr.gate_id = $2::uuid AND cr.reversed_at IS NULL
		ORDER BY cr.checked_in_at DESC
	`
	rows, err := r.db.Query(ctx, q, festID, gateID)
	if err != nil {
		return nil, fmt.Errorf("open checkin records export: %w", err)
	}
	return &ExportCursor{rows: rows}, nil
}

// StreamRecordsForExport streams all check-in records for a gate to fn without full-slice buffering.
func (r *Repository) StreamRecordsForExport(ctx context.Context, festID, gateID string, fn func(Record) error) error {
	cur, err := r.OpenRecordsExport(ctx, festID, gateID)
	if err != nil {
		return err
	}
	defer cur.Close()
	return cur.ForEach(fn)
}

func (r *Repository) ListRecordsForExport(ctx context.Context, festID, gateID string) ([]Record, error) {
	out := make([]Record, 0)
	if err := r.StreamRecordsForExport(ctx, festID, gateID, func(rec Record) error {
		out = append(out, rec)
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repository) GetFestAnalytics(ctx context.Context, festID string) (*FestCheckinAnalytics, error) {
	out := &FestCheckinAnalytics{
		FestID: festID,
		Gates:  make([]GateSummaryRow, 0),
	}
	_ = r.db.QueryRow(ctx, `
		SELECT COUNT(*)::int, COUNT(DISTINCT user_id)::int
		FROM checkin_records WHERE fest_id = $1::uuid AND reversed_at IS NULL
	`, festID).Scan(&out.TotalCheckins, &out.UniqueUsers)

	rows, err := r.db.Query(ctx, `
		SELECT g.id::text, g.name, g.scan_mode, g.is_active,
		       COUNT(cr.id)::int,
		       COUNT(DISTINCT cr.team_id)::int
		FROM checkin_gates g
		LEFT JOIN checkin_records cr ON cr.gate_id = g.id AND cr.reversed_at IS NULL
		WHERE g.fest_id = $1::uuid
		GROUP BY g.id
		ORDER BY g.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("fest checkin analytics: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var row GateSummaryRow
		if err := rows.Scan(&row.GateID, &row.GateName, &row.ScanMode, &row.IsActive, &row.TotalCheckedIn, &row.UniqueTeams); err != nil {
			return nil, err
		}
		out.Gates = append(out.Gates, row)
	}
	out.TotalGates = len(out.Gates)
	return out, rows.Err()
}

// GetGateAnalyticsWithRosters computes gate analytics using event team rosters supplied by the events owner seam.
func (r *Repository) GetGateAnalyticsWithRosters(ctx context.Context, gate *Gate, rosters []EventTeamRoster) (*GateAnalytics, error) {
	out, err := r.GetGateAnalytics(ctx, gate)
	if err != nil {
		return nil, err
	}
	if len(rosters) == 0 {
		return out, nil
	}

	checkedIn := make(map[string]bool)
	rows, qErr := r.db.Query(ctx, `SELECT DISTINCT user_id::text FROM checkin_records WHERE gate_id = $1::uuid AND reversed_at IS NULL`, gate.ID)
	if qErr == nil {
		for rows.Next() {
			var uid string
			if rows.Scan(&uid) == nil && uid != "" {
				checkedIn[uid] = true
			}
		}
		rows.Close()
	}

	out.Teams = make([]TeamCheckinStatus, 0, len(rosters))
	for _, tr := range rosters {
		cnt := 0
		for _, uid := range tr.MemberUserIDs {
			if checkedIn[uid] {
				cnt++
			}
		}
		status := "pending"
		if cnt > 0 && cnt >= len(tr.MemberUserIDs) {
			status = "complete"
		} else if cnt > 0 {
			status = "partial"
		}
		out.Teams = append(out.Teams, TeamCheckinStatus{
			TeamID:         tr.TeamID,
			TeamName:       tr.TeamName,
			TotalMembers:   len(tr.MemberUserIDs),
			CheckedInCount: cnt,
			Status:         status,
		})
	}
	return out, nil
}

func (r *Repository) GetGateAnalytics(ctx context.Context, gate *Gate) (*GateAnalytics, error) {
	out := &GateAnalytics{
		GateID:           gate.ID,
		GateName:         gate.Name,
		ScanMode:         gate.ScanMode,
		ByMethod:         map[string]int{},
		HourlyThroughput: []HourlyBucket{},
	}

	_ = r.db.QueryRow(ctx, `
		SELECT COUNT(*)::int, COUNT(DISTINCT user_id)::int, COUNT(DISTINCT team_id)::int
		FROM checkin_records WHERE gate_id = $1::uuid AND reversed_at IS NULL
	`, gate.ID).Scan(&out.TotalCheckedIn, &out.UniqueUsers, &out.UniqueTeams)

	methodRows, err := r.db.Query(ctx, `
		SELECT method, COUNT(*)::int FROM checkin_records WHERE gate_id = $1::uuid AND reversed_at IS NULL GROUP BY method
	`, gate.ID)
	if err == nil {
		for methodRows.Next() {
			var m string
			var c int
			if methodRows.Scan(&m, &c) == nil {
				out.ByMethod[m] = c
			}
		}
		methodRows.Close()
	}

	hourRows, err := r.db.Query(ctx, `
		SELECT date_trunc('hour', checked_in_at) AS bucket, COUNT(*)::int
		FROM checkin_records
		WHERE gate_id = $1::uuid AND reversed_at IS NULL
		GROUP BY bucket
		ORDER BY bucket ASC
	`, gate.ID)
	if err == nil {
		for hourRows.Next() {
			var hb HourlyBucket
			if hourRows.Scan(&hb.Hour, &hb.Count) == nil {
				out.HourlyThroughput = append(out.HourlyThroughput, hb)
			}
		}
		hourRows.Close()
	}

	return out, nil
}

// ValidateOptionalGateLinks verifies that optional timeline_item_id and task_id belong to festID.
func (r *Repository) ValidateOptionalGateLinks(ctx context.Context, festID string, timelineItemID, taskID *string) error {
	if timelineItemID != nil && strings.TrimSpace(*timelineItemID) != "" {
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM event_timeline_items ti
				JOIN events e ON e.id = ti.event_id
				WHERE ti.id = $1::uuid AND e.fest_id = $2::uuid
			)
		`, strings.TrimSpace(*timelineItemID), festID).Scan(&ok)
		if err != nil {
			return fmt.Errorf("validate gate timeline_item_id: %w", err)
		}
		if !ok {
			return ErrForbidden
		}
	}
	if taskID != nil && strings.TrimSpace(*taskID) != "" {
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM fest_tasks
				WHERE id = $1::uuid AND fest_id = $2::uuid
			)
		`, strings.TrimSpace(*taskID), festID).Scan(&ok)
		if err != nil {
			return fmt.Errorf("validate gate task_id: %w", err)
		}
		if !ok {
			return ErrForbidden
		}
	}
	return nil
}

// TimelineGateRow is a narrow check-in gate window projection for the fest-level unified timeline.
type TimelineGateRow struct {
	ID             string
	Title          string
	Description    string
	EventID        *string
	TimelineItemID *string
	TaskID         *string
	StartTime      time.Time
	EndTime        *time.Time
	Status         string
}

// ListGatesForFestTimeline returns check-in gates with opens_at or closes_at timestamps
// scoped to festID (or restricted to eventIDs when !canReadAll).
func (r *Repository) ListGatesForFestTimeline(
	ctx context.Context,
	festID string,
	canReadAll bool,
	eventIDs []string,
	from, to *time.Time,
) ([]TimelineGateRow, error) {
	if !canReadAll && len(eventIDs) == 0 {
		return []TimelineGateRow{}, nil
	}
	where := []string{
		"fest_id = $1::uuid",
		"(opens_at IS NOT NULL OR closes_at IS NOT NULL)",
	}
	args := []any{festID}
	idx := 2

	if !canReadAll {
		where = append(where, fmt.Sprintf("event_id = ANY($%d::uuid[])", idx))
		args = append(args, eventIDs)
		idx++
	}
	if from != nil {
		where = append(where, fmt.Sprintf("COALESCE(closes_at, opens_at) >= $%d", idx))
		args = append(args, *from)
		idx++
	}
	if to != nil {
		where = append(where, fmt.Sprintf("COALESCE(opens_at, closes_at) <= $%d", idx))
		args = append(args, *to)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT id::text, name, COALESCE(description, ''),
		       event_id::text, timeline_item_id::text, task_id::text,
		       COALESCE(opens_at, closes_at) AS start_time,
		       CASE WHEN opens_at IS NOT NULL THEN closes_at ELSE NULL END AS end_time,
		       CASE WHEN is_active THEN 'active' ELSE 'inactive' END AS status
		FROM checkin_gates
		WHERE %s
		ORDER BY COALESCE(opens_at, closes_at) ASC, name ASC
	`, strings.Join(where, " AND "))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list checkin gates for fest timeline: %w", err)
	}
	defer rows.Close()

	out := make([]TimelineGateRow, 0)
	for rows.Next() {
		var row TimelineGateRow
		if err := rows.Scan(
			&row.ID, &row.Title, &row.Description,
			&row.EventID, &row.TimelineItemID, &row.TaskID,
			&row.StartTime, &row.EndTime, &row.Status,
		); err != nil {
			return nil, fmt.Errorf("scan checkin gate for fest timeline: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// HasConfirmedEventRegistration reports whether userID has a confirmed solo or team registration for eventID.
func (r *Repository) HasConfirmedEventRegistration(ctx context.Context, eventID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM event_registrations r
			JOIN events e ON e.id = r.event_id
			WHERE r.event_id = $1::uuid AND r.user_id = $2::uuid
			  AND r.status = 'confirmed' AND e.status = 'published'
		) OR EXISTS (
			SELECT 1
			FROM event_team_members tm
			JOIN event_registrations r ON r.team_id = tm.team_id
			JOIN events e ON e.id = r.event_id
			WHERE r.event_id = $1::uuid AND r.status = 'confirmed'
			  AND e.status = 'published' AND tm.user_id = $2::uuid
		)
	`, eventID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check confirmed event registration: %w", err)
	}
	return ok, nil
}

// GateStaffMember represents a user explicitly assigned to staff a check-in gate.
type GateStaffMember struct {
	GateID     string    `json:"gate_id"`
	UserID     string    `json:"user_id"`
	UserName   string    `json:"user_name"`
	UserEmail  string    `json:"user_email"`
	AssignedBy *string   `json:"assigned_by,omitempty"`
	AssignedAt time.Time `json:"assigned_at"`
}

func (r *Repository) ListGateStaff(ctx context.Context, gateID string) ([]GateStaffMember, error) {
	rows, err := r.db.Query(ctx, `
		SELECT s.gate_id::text, s.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       s.assigned_by::text, s.assigned_at
		FROM checkin_gate_staff s
		LEFT JOIN users u ON u.id = s.user_id
		WHERE s.gate_id = $1::uuid
		ORDER BY s.assigned_at ASC
	`, gateID)
	if err != nil {
		return nil, fmt.Errorf("list gate staff: %w", err)
	}
	defer rows.Close()
	out := make([]GateStaffMember, 0)
	for rows.Next() {
		var m GateStaffMember
		if err := rows.Scan(&m.GateID, &m.UserID, &m.UserName, &m.UserEmail, &m.AssignedBy, &m.AssignedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *Repository) AssignGateStaff(ctx context.Context, gateID, userID, assignedBy string) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO checkin_gate_staff (gate_id, user_id, assigned_by)
		VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid)
		ON CONFLICT (gate_id, user_id) DO NOTHING
	`, gateID, userID, assignedBy)
	if err != nil {
		return fmt.Errorf("assign gate staff: %w", err)
	}
	return nil
}

func (r *Repository) RemoveGateStaff(ctx context.Context, gateID, userID string) error {
	_, err := r.db.Exec(ctx, `
		DELETE FROM checkin_gate_staff
		WHERE gate_id = $1::uuid AND user_id = $2::uuid
	`, gateID, userID)
	if err != nil {
		return fmt.Errorf("remove gate staff: %w", err)
	}
	return nil
}

// CanUserScanGate returns true if gateID has no explicit staff assignments (open to all scanners)
// or if userID is explicitly assigned to gateID.
func (r *Repository) CanUserScanGate(ctx context.Context, gateID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT NOT EXISTS (
			SELECT 1 FROM checkin_gate_staff WHERE gate_id = $1::uuid
		) OR EXISTS (
			SELECT 1 FROM checkin_gate_staff WHERE gate_id = $1::uuid AND user_id = $2::uuid
		)
	`, gateID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check gate staff assignment: %w", err)
	}
	return ok, nil
}

// ReverseRecord marks a check-in record as reversed inside a single transaction.
// When canManage is false, only the original scanner (scanned_by == actorID) may reverse it.
// If the gate is linked to an event and the user (or their team) has no other active check-in
// on any gate for that event, event_registrations.attended is reset to FALSE.
func (r *Repository) ReverseRecord(ctx context.Context, festID, recordID, actorID string, canManage bool, reason string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reverse checkin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		userID    string
		gateID    string
		scannedBy *string
		teamID    *string
		eventID   *string
	)
	err = tx.QueryRow(ctx, `
		SELECT cr.user_id::text, cr.gate_id::text, cr.scanned_by::text, cr.team_id::text, g.event_id::text
		FROM checkin_records cr
		JOIN checkin_gates g ON g.id = cr.gate_id
		WHERE cr.fest_id = $1::uuid AND cr.id = $2::uuid AND cr.reversed_at IS NULL
		FOR UPDATE OF cr
	`, festID, recordID).Scan(&userID, &gateID, &scannedBy, &teamID, &eventID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRecordNotFound
		}
		return fmt.Errorf("lock checkin record for reversal: %w", err)
	}

	if !canManage && (scannedBy == nil || *scannedBy != actorID) {
		return ErrForbidden
	}

	if _, err := tx.Exec(ctx, `
		UPDATE checkin_records
		SET reversed_at = CURRENT_TIMESTAMP,
		    reversed_by = NULLIF($3, '')::uuid,
		    reversal_reason = NULLIF($4, '')
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, recordID, actorID, strings.TrimSpace(reason)); err != nil {
		return fmt.Errorf("reverse checkin record: %w", err)
	}

	if eventID != nil && *eventID != "" {
		var hasOther bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM checkin_records cr
				JOIN checkin_gates g ON g.id = cr.gate_id
				WHERE g.event_id = $1::uuid
				  AND cr.reversed_at IS NULL
				  AND (
				      cr.user_id = $2::uuid
				      OR ($3::uuid IS NOT NULL AND cr.team_id = $3::uuid)
				      OR cr.user_id IN (
				          SELECT tm2.user_id
				          FROM event_team_members tm1
				          JOIN event_team_members tm2 ON tm2.team_id = tm1.team_id
				          WHERE tm1.event_id = $1::uuid AND tm1.user_id = $2::uuid
				      )
				  )
			)
		`, *eventID, userID, teamID).Scan(&hasOther); err != nil {
			return fmt.Errorf("check remaining active checkins: %w", err)
		}
		if !hasOther {
			if _, err := tx.Exec(ctx, `
				UPDATE event_registrations
				SET attended = FALSE,
				    attended_at = NULL,
				    updated_at = CURRENT_TIMESTAMP
				WHERE event_id = $1::uuid
				  AND (
				      user_id = $2::uuid
				      OR ($3::uuid IS NOT NULL AND team_id = $3::uuid)
				      OR team_id IN (SELECT team_id FROM event_team_members WHERE user_id = $2::uuid)
				  )
			`, *eventID, userID, teamID); err != nil {
				return fmt.Errorf("reset event registration attendance: %w", err)
			}
		}
	}

	return tx.Commit(ctx)
}

// MarkEventRegistrationAttended flags the confirmed solo or team registration as attended
// (idempotent; preserves the first attended_at timestamp).
func (r *Repository) MarkEventRegistrationAttended(ctx context.Context, eventID, userID string, teamID *string) error {
	if teamID != nil && *teamID != "" {
		_, err := r.db.Exec(ctx, `
			UPDATE event_registrations
			SET attended = TRUE,
			    attended_at = COALESCE(attended_at, CURRENT_TIMESTAMP),
			    updated_at = CURRENT_TIMESTAMP
			WHERE event_id = $1::uuid AND team_id = $2::uuid AND status = 'confirmed'
		`, eventID, *teamID)
		return err
	}
	_, err := r.db.Exec(ctx, `
		UPDATE event_registrations
		SET attended = TRUE,
		    attended_at = COALESCE(attended_at, CURRENT_TIMESTAMP),
		    updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid
		  AND status = 'confirmed'
		  AND (
		      user_id = $2::uuid
		      OR team_id IN (SELECT team_id FROM event_team_members WHERE user_id = $2::uuid)
		  )
	`, eventID, userID)
	return err
}
