package fests

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/outbox"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrFestNotFound          = errors.New("fest not found")
	ErrMemberNotFound        = errors.New("fest member not found")
	ErrMemberAlreadyExists   = errors.New("user is already a member of this fest")
	ErrCannotRemoveOwner     = errors.New("cannot remove fest owner")
	ErrCannotModifyOwner     = errors.New("cannot modify fest owner roles; use ownership transfer")
	ErrOwnerGroupProtected   = errors.New("owner group can only be assigned via ownership transfer")
	ErrOnlyOwnerCanTransfer  = errors.New("only the current fest owner can transfer ownership")
	ErrTransferTargetPending = errors.New("cannot transfer ownership to a pending invite; user must sign in first")
	ErrTransferToSelf        = errors.New("user is already the owner of this fest")
	ErrInvalidGroup          = errors.New("one or more permission groups do not belong to this fest")
	ErrMaxActiveFests        = errors.New("owner already has the maximum of 2 active fests")
	ErrRoleNotFound          = errors.New("fest role not found")
	ErrRoleAlreadyExists     = errors.New("a role with this name already exists in this fest")
	ErrSystemRoleProtected   = errors.New("system roles cannot be modified or deleted")
	ErrInvalidPermission     = errors.New("one or more permissions are invalid")
)

// Repository owns PostgreSQL persistence for fests, RBAC groups, members, and outbox jobs.
type Repository struct {
	db           *pgxpool.Pool
	outboxWriter *outbox.Writer
	auditor      pkgAudit.Recorder
}

func NewRepository(db *pgxpool.Pool, outboxWriter *outbox.Writer, auditor pkgAudit.Recorder) *Repository {
	return &Repository{
		db:           db,
		outboxWriter: outboxWriter,
		auditor:      auditor,
	}
}

// SlugExists reports whether a fest with the given slug already exists.
func (r *Repository) SlugExists(ctx context.Context, slug string) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM fests WHERE slug = $1)`, slug).Scan(&exists); err != nil {
		return false, fmt.Errorf("check slug exists: %w", err)
	}
	return exists, nil
}

// CreateFest atomically creates the fest (draft), seeds default owner & organiser groups,
// binds the owner as a member of the owner group, and writes a strongly-typed audit event.
func (r *Repository) CreateFest(
	ctx context.Context,
	festID, slug, name, ownerID, ownerEmail string,
	startDate, endDate *time.Time,
) (*Fest, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create fest tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const insertFestQ = `
		INSERT INTO fests (id, slug, name, start_date, end_date, status, owner_id)
		VALUES ($1, $2, $3, $4, $5, 'draft', $6)
		RETURNING id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
	`
	var f Fest
	err = tx.QueryRow(ctx, insertFestQ, festID, slug, name, startDate, endDate, ownerID).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		return nil, mapPgError(err, "insert fest")
	}

	// 1. Default Owner group (all permissions + organiser flag)
	var ownerGroupID string
	const insertGroupQ = `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1, $2, TRUE, TRUE)
		RETURNING id
	`
	if err := tx.QueryRow(ctx, insertGroupQ, f.ID, SystemGroupOwner).Scan(&ownerGroupID); err != nil {
		return nil, fmt.Errorf("create owner group: %w", err)
	}
	const grantAllPermsQ = `
		INSERT INTO fest_group_permissions (group_id, permission_key)
		SELECT $1, key FROM permissions
	`
	if _, err := tx.Exec(ctx, grantAllPermsQ, ownerGroupID); err != nil {
		return nil, fmt.Errorf("grant owner group permissions: %w", err)
	}

	// 2. Default Organiser group (organiser flag + fest.read + full member management + roles.read)
	var organiserGroupID string
	if err := tx.QueryRow(ctx, insertGroupQ, f.ID, SystemGroupOrganiser).Scan(&organiserGroupID); err != nil {
		return nil, fmt.Errorf("create organiser group: %w", err)
	}
	const grantOrganiserPermsQ = `
		INSERT INTO fest_group_permissions (group_id, permission_key)
		VALUES
			($1, 'fest.read'),
			($1, 'fest.members.read'),
			($1, 'fest.members.add'),
			($1, 'fest.members.update'),
			($1, 'fest.members.remove'),
			($1, 'fest.roles.read')
	`
	if _, err := tx.Exec(ctx, grantOrganiserPermsQ, organiserGroupID); err != nil {
		return nil, fmt.Errorf("grant organiser group permissions: %w", err)
	}

	// 3. Default Volunteer group (organiser flag + fest.read, NO member management)
	var volunteerGroupID string
	if err := tx.QueryRow(ctx, insertGroupQ, f.ID, SystemGroupVolunteer).Scan(&volunteerGroupID); err != nil {
		return nil, fmt.Errorf("create volunteer group: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO fest_group_permissions (group_id, permission_key) VALUES ($1, 'fest.read')`, volunteerGroupID); err != nil {
		return nil, fmt.Errorf("grant volunteer group permissions: %w", err)
	}

	// 4. Default Participant group (no organiser flag, no permissions)
	if _, err := tx.Exec(ctx, `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1, $2, TRUE, FALSE)
	`, f.ID, SystemGroupParticipant); err != nil {
		return nil, fmt.Errorf("create participant group: %w", err)
	}

	// 5. Add owner to fest_members and link to owner group
	var memberID string
	const insertMemberQ = `
		INSERT INTO fest_members (fest_id, user_id, email)
		VALUES ($1, $2, $3)
		RETURNING id
	`
	if err := tx.QueryRow(ctx, insertMemberQ, f.ID, ownerID, strings.ToLower(strings.TrimSpace(ownerEmail))).Scan(&memberID); err != nil {
		return nil, fmt.Errorf("insert owner member: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2)`, memberID, ownerGroupID); err != nil {
		return nil, fmt.Errorf("link owner member group: %w", err)
	}

	// 4. Transactional strongly-typed audit event (fail closed)
	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestCreate,
			pkgAudit.TargetFest,
			f.ID,
			fmt.Sprintf("Created fest %s", f.Name),
			pkgAudit.FestMetadata{FestID: f.ID, Slug: f.Slug, Name: f.Name, Status: f.Status},
		)
		if err != nil {
			return nil, err
		}
		ev.Actor = pkgAudit.Actor{ID: &ownerID, Email: ownerEmail}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record fest create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create fest tx: %w", err)
	}
	return &f, nil
}

// GetFestBySlug retrieves a fest by its unique slug.
func (r *Repository) GetFestBySlug(ctx context.Context, slug string) (*Fest, error) {
	const q = `
		SELECT id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
		FROM fests
		WHERE slug = $1
	`
	var f Fest
	err := r.db.QueryRow(ctx, q, slug).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFestNotFound
		}
		return nil, fmt.Errorf("get fest by slug: %w", err)
	}
	return &f, nil
}

// UpdateFest updates fest fields and records a strongly-typed audit event in one transaction.
func (r *Repository) UpdateFest(
	ctx context.Context,
	festID string,
	name, slug *string,
	startDate, endDate *time.Time,
) (*Fest, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update fest tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const q = `
		UPDATE fests
		SET name = COALESCE($2, name),
		    slug = COALESCE($3, slug),
		    start_date = COALESCE($4, start_date),
		    end_date = COALESCE($5, end_date),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
	`
	var f Fest
	err = tx.QueryRow(ctx, q, festID, name, slug, startDate, endDate).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFestNotFound
		}
		return nil, mapPgError(err, "update fest")
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestUpdate,
			pkgAudit.TargetFest,
			f.ID,
			fmt.Sprintf("Updated fest %s", f.Name),
			pkgAudit.FestMetadata{FestID: f.ID, Slug: f.Slug, Name: f.Name, Status: f.Status},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record fest update audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update fest tx: %w", err)
	}
	return &f, nil
}

// DeleteFest deletes a fest and records a strongly-typed audit event in one transaction.
func (r *Repository) DeleteFest(ctx context.Context, fest *Fest) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete fest tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `DELETE FROM fests WHERE id = $1`, fest.ID)
	if err != nil {
		return fmt.Errorf("delete fest: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrFestNotFound
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestDelete,
			pkgAudit.TargetFest,
			fest.ID,
			fmt.Sprintf("Deleted fest %s", fest.Name),
			pkgAudit.FestMetadata{FestID: fest.ID, Slug: fest.Slug, Name: fest.Name},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record fest delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete fest tx: %w", err)
	}
	return nil
}

// EnqueueLogoJob marks the fest's logo_status='processing' and inserts the media job + audit event
// atomically into outbox_events.
func (r *Repository) EnqueueLogoJob(ctx context.Context, fest *Fest, job media.FestLogoJob) error {
	if r.outboxWriter == nil {
		return errors.New("fests: outbox writer not configured")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin logo enqueue tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE fests SET logo_status = $2, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, fest.ID, LogoStatusProcessing); err != nil {
		return fmt.Errorf("mark fest logo processing: %w", err)
	}
	if err := r.outboxWriter.EnqueueTx(ctx, tx, job.JobID, media.QueueName, "media.fest_logo", job); err != nil {
		return fmt.Errorf("enqueue logo job: %w", err)
	}
	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestLogoQueued,
			pkgAudit.TargetFest,
			fest.ID,
			fmt.Sprintf("Queued logo upload for fest %s", fest.Name),
			pkgAudit.FestMetadata{FestID: fest.ID, Slug: fest.Slug, JobID: job.JobID},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record fest logo audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit logo enqueue tx: %w", err)
	}
	return nil
}

// MarkLogoReady implements media.FestLogoUpdater.
func (r *Repository) MarkLogoReady(ctx context.Context, festID, logoURL, logoKey string) error {
	const q = `
		UPDATE fests
		SET logo_url = $2, logo_key = $3, logo_status = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`
	_, err := r.db.Exec(ctx, q, festID, logoURL, logoKey, LogoStatusReady)
	if err != nil {
		return fmt.Errorf("mark fest logo ready: %w", err)
	}
	return nil
}

// MarkLogoFailed implements media.FestLogoUpdater.
func (r *Repository) MarkLogoFailed(ctx context.Context, festID string) error {
	const q = `
		UPDATE fests
		SET logo_status = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`
	_, err := r.db.Exec(ctx, q, festID, LogoStatusFailed)
	if err != nil {
		return fmt.Errorf("mark fest logo failed: %w", err)
	}
	return nil
}

// GetMemberAccess resolves a user's groups, organiser flag, and effective permissions for a fest.
func (r *Repository) GetMemberAccess(ctx context.Context, fest *Fest, userID string) (*MemberAccess, error) {
	const q = `
		SELECT fm.id, g.name, g.is_organiser, gp.permission_key
		FROM fest_members fm
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		LEFT JOIN fest_group_permissions gp ON gp.group_id = g.id
		WHERE fm.fest_id = $1 AND fm.user_id = $2
	`
	rows, err := r.db.Query(ctx, q, fest.ID, userID)
	if err != nil {
		return nil, fmt.Errorf("get member access: %w", err)
	}
	defer rows.Close()

	access := &MemberAccess{
		IsOwner:     fest.OwnerID == userID,
		Permissions: make(map[string]bool),
	}
	groupSet := make(map[string]struct{})
	found := false

	for rows.Next() {
		found = true
		var (
			memberID    string
			groupName   *string
			isOrganiser *bool
			permKey     *string
		)
		if err := rows.Scan(&memberID, &groupName, &isOrganiser, &permKey); err != nil {
			return nil, fmt.Errorf("scan member access: %w", err)
		}
		access.MemberID = memberID
		if groupName != nil {
			groupSet[*groupName] = struct{}{}
		}
		if isOrganiser != nil && *isOrganiser {
			access.IsOrganiser = true
		}
		if permKey != nil {
			access.Permissions[*permKey] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate member access: %w", err)
	}
	if !found && !access.IsOwner {
		return nil, nil
	}

	for g := range groupSet {
		access.Groups = append(access.Groups, g)
	}
	sort.Strings(access.Groups)
	return access, nil
}

// ListMyFests returns all fests the user is a member of, with their groups, organiser flag, and permissions.
func (r *Repository) ListMyFests(ctx context.Context, userID string) ([]MyFestItem, error) {
	const q = `
		SELECT f.id, f.slug, f.name, f.logo_url, f.logo_key, f.logo_status,
		       f.start_date, f.end_date, f.status, f.owner_id, f.created_at, f.updated_at,
		       g.name, g.is_organiser, gp.permission_key
		FROM fest_members fm
		JOIN fests f ON f.id = fm.fest_id
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		LEFT JOIN fest_group_permissions gp ON gp.group_id = g.id
		WHERE fm.user_id = $1
		ORDER BY f.created_at DESC
	`
	rows, err := r.db.Query(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list my fests: %w", err)
	}
	defer rows.Close()

	type acc struct {
		item     MyFestItem
		groupSet map[string]struct{}
		permSet  map[string]struct{}
	}
	order := make([]string, 0)
	byFest := make(map[string]*acc)

	for rows.Next() {
		var (
			f           Fest
			groupName   *string
			isOrganiser *bool
			permKey     *string
		)
		if err := rows.Scan(
			&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
			&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
			&groupName, &isOrganiser, &permKey,
		); err != nil {
			return nil, fmt.Errorf("scan my fest: %w", err)
		}
		entry, ok := byFest[f.ID]
		if !ok {
			entry = &acc{
				item: MyFestItem{
					Fest:    f,
					IsOwner: f.OwnerID == userID,
				},
				groupSet: make(map[string]struct{}),
				permSet:  make(map[string]struct{}),
			}
			byFest[f.ID] = entry
			order = append(order, f.ID)
		}
		if groupName != nil {
			entry.groupSet[*groupName] = struct{}{}
		}
		if isOrganiser != nil && *isOrganiser {
			entry.item.IsOrganiser = true
		}
		if permKey != nil {
			entry.permSet[*permKey] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate my fests: %w", err)
	}

	out := make([]MyFestItem, 0, len(order))
	for _, id := range order {
		entry := byFest[id]
		for g := range entry.groupSet {
			entry.item.Groups = append(entry.item.Groups, g)
		}
		sort.Strings(entry.item.Groups)
		for p := range entry.permSet {
			entry.item.Permissions = append(entry.item.Permissions, p)
		}
		sort.Strings(entry.item.Permissions)
		out = append(out, entry.item)
	}
	return out, nil
}

// ListGroups returns all permission groups for a fest along with their granted permissions.
func (r *Repository) ListGroups(ctx context.Context, festID string) ([]PermissionGroup, error) {
	const q = `
		SELECT g.id, g.fest_id, g.name, g.is_system, g.is_organiser, g.created_at, gp.permission_key
		FROM fest_permission_groups g
		LEFT JOIN fest_group_permissions gp ON gp.group_id = g.id
		WHERE g.fest_id = $1
		ORDER BY g.is_system DESC, g.name ASC
	`
	rows, err := r.db.Query(ctx, q, festID)
	if err != nil {
		return nil, fmt.Errorf("list fest groups: %w", err)
	}
	defer rows.Close()

	order := make([]string, 0)
	byID := make(map[string]*PermissionGroup)

	for rows.Next() {
		var (
			g       PermissionGroup
			permKey *string
		)
		if err := rows.Scan(&g.ID, &g.FestID, &g.Name, &g.IsSystem, &g.IsOrganiser, &g.CreatedAt, &permKey); err != nil {
			return nil, fmt.Errorf("scan fest group: %w", err)
		}
		entry, ok := byID[g.ID]
		if !ok {
			g.Permissions = make([]string, 0)
			byID[g.ID] = &g
			entry = byID[g.ID]
			order = append(order, g.ID)
		}
		if permKey != nil {
			entry.Permissions = append(entry.Permissions, *permKey)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fest groups: %w", err)
	}

	out := make([]PermissionGroup, 0, len(order))
	for _, id := range order {
		g := byID[id]
		sort.Strings(g.Permissions)
		out = append(out, *g)
	}
	return out, nil
}

// ListPermissions returns all available permission definitions ordered by category and sort_order.
func (r *Repository) ListPermissions(ctx context.Context) ([]Permission, error) {
	rows, err := r.db.Query(ctx, `
		SELECT key, description, category, category_label, sort_order
		FROM permissions
		ORDER BY sort_order ASC, key ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list permissions: %w", err)
	}
	defer rows.Close()

	out := make([]Permission, 0)
	for rows.Next() {
		var p Permission
		if err := rows.Scan(&p.Key, &p.Description, &p.Category, &p.CategoryLabel, &p.SortOrder); err != nil {
			return nil, fmt.Errorf("scan permission: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate permissions: %w", err)
	}
	return out, nil
}

// CreateRole creates a custom (non-system) role inside a fest with the requested organiser flag and permissions.
func (r *Repository) CreateRole(
	ctx context.Context,
	fest *Fest,
	name string,
	isOrganiser bool,
	perms []string,
) (*PermissionGroup, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create role tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	validPerms, err := validatePermissionsTx(ctx, tx, perms)
	if err != nil {
		return nil, err
	}

	var g PermissionGroup
	err = tx.QueryRow(ctx, `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1, $2, FALSE, $3)
		RETURNING id, fest_id, name, is_system, is_organiser, created_at
	`, fest.ID, name, isOrganiser).Scan(&g.ID, &g.FestID, &g.Name, &g.IsSystem, &g.IsOrganiser, &g.CreatedAt)
	if err != nil {
		return nil, mapPgError(err, "insert custom role")
	}

	for _, pk := range validPerms {
		if _, err := tx.Exec(ctx, `INSERT INTO fest_group_permissions (group_id, permission_key) VALUES ($1, $2)`, g.ID, pk); err != nil {
			return nil, fmt.Errorf("grant role permission: %w", err)
		}
	}
	g.Permissions = validPerms

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRoleCreated,
			pkgAudit.TargetFestRole,
			g.ID,
			fmt.Sprintf("Created custom role %s in fest %s", g.Name, fest.Name),
			pkgAudit.FestRoleMetadata{
				FestID:      fest.ID,
				Slug:        fest.Slug,
				RoleID:      g.ID,
				Name:        g.Name,
				IsOrganiser: g.IsOrganiser,
				Permissions: validPerms,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record role create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create role tx: %w", err)
	}
	return &g, nil
}

// UpdateRole updates a custom (non-system) role's name, organiser flag, and/or permissions atomically.
func (r *Repository) UpdateRole(
	ctx context.Context,
	fest *Fest,
	roleID string,
	name *string,
	isOrganiser *bool,
	setPerms bool,
	perms []string,
) (*PermissionGroup, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update role tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var g PermissionGroup
	err = tx.QueryRow(ctx, `
		SELECT id, fest_id, name, is_system, is_organiser, created_at
		FROM fest_permission_groups
		WHERE id = $1 AND fest_id = $2
		FOR UPDATE
	`, roleID, fest.ID).Scan(&g.ID, &g.FestID, &g.Name, &g.IsSystem, &g.IsOrganiser, &g.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoleNotFound
		}
		return nil, fmt.Errorf("lock fest role: %w", err)
	}
	if g.IsSystem {
		return nil, ErrSystemRoleProtected
	}

	if name != nil || isOrganiser != nil {
		err = tx.QueryRow(ctx, `
			UPDATE fest_permission_groups
			SET name = COALESCE($3, name),
			    is_organiser = COALESCE($4, is_organiser)
			WHERE id = $1 AND fest_id = $2
			RETURNING name, is_organiser
		`, g.ID, fest.ID, name, isOrganiser).Scan(&g.Name, &g.IsOrganiser)
		if err != nil {
			return nil, mapPgError(err, "update custom role")
		}
	}

	if setPerms {
		validPerms, err := validatePermissionsTx(ctx, tx, perms)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM fest_group_permissions WHERE group_id = $1`, g.ID); err != nil {
			return nil, fmt.Errorf("clear role permissions: %w", err)
		}
		for _, pk := range validPerms {
			if _, err := tx.Exec(ctx, `INSERT INTO fest_group_permissions (group_id, permission_key) VALUES ($1, $2)`, g.ID, pk); err != nil {
				return nil, fmt.Errorf("insert role permission: %w", err)
			}
		}
		g.Permissions = validPerms
	} else {
		pRows, err := tx.Query(ctx, `SELECT permission_key FROM fest_group_permissions WHERE group_id = $1 ORDER BY permission_key ASC`, g.ID)
		if err != nil {
			return nil, fmt.Errorf("load role permissions: %w", err)
		}
		g.Permissions = make([]string, 0)
		for pRows.Next() {
			var pk string
			if err := pRows.Scan(&pk); err != nil {
				pRows.Close()
				return nil, fmt.Errorf("scan role permission: %w", err)
			}
			g.Permissions = append(g.Permissions, pk)
		}
		pRows.Close()
		if err := pRows.Err(); err != nil {
			return nil, fmt.Errorf("iterate role permissions: %w", err)
		}
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRoleUpdated,
			pkgAudit.TargetFestRole,
			g.ID,
			fmt.Sprintf("Updated custom role %s in fest %s", g.Name, fest.Name),
			pkgAudit.FestRoleMetadata{
				FestID:      fest.ID,
				Slug:        fest.Slug,
				RoleID:      g.ID,
				Name:        g.Name,
				IsOrganiser: g.IsOrganiser,
				Permissions: g.Permissions,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record role update audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update role tx: %w", err)
	}
	return &g, nil
}

// DeleteRole deletes a custom (non-system) role from a fest and audits the deletion.
func (r *Repository) DeleteRole(ctx context.Context, fest *Fest, roleID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete role tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		name        string
		isSystem    bool
		isOrganiser bool
	)
	err = tx.QueryRow(ctx, `
		SELECT name, is_system, is_organiser
		FROM fest_permission_groups
		WHERE id = $1 AND fest_id = $2
		FOR UPDATE
	`, roleID, fest.ID).Scan(&name, &isSystem, &isOrganiser)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoleNotFound
		}
		return fmt.Errorf("lock fest role for delete: %w", err)
	}
	if isSystem {
		return ErrSystemRoleProtected
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_permission_groups WHERE id = $1 AND fest_id = $2`, roleID, fest.ID); err != nil {
		return fmt.Errorf("delete fest role: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRoleDeleted,
			pkgAudit.TargetFestRole,
			roleID,
			fmt.Sprintf("Deleted custom role %s from fest %s", name, fest.Name),
			pkgAudit.FestRoleMetadata{
				FestID:      fest.ID,
				Slug:        fest.Slug,
				RoleID:      roleID,
				Name:        name,
				IsOrganiser: isOrganiser,
			},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record role delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete role tx: %w", err)
	}
	return nil
}

func validatePermissionsTx(ctx context.Context, tx pgx.Tx, perms []string) ([]string, error) {
	cleaned := make([]string, 0, len(perms))
	for _, p := range perms {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	unique := dedupeStrings(cleaned)
	if len(unique) == 0 {
		return []string{}, nil
	}

	rows, err := tx.Query(ctx, `SELECT key FROM permissions WHERE key = ANY($1::text[])`, unique)
	if err != nil {
		return nil, fmt.Errorf("validate permissions: %w", err)
	}
	defer rows.Close()

	valid := make([]string, 0, len(unique))
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan valid permission: %w", err)
		}
		valid = append(valid, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate valid permissions: %w", err)
	}
	if len(valid) != len(unique) {
		return nil, ErrInvalidPermission
	}
	sort.Strings(valid)
	return valid, nil
}

// ListAuditLogs returns paginated, filtered audit log entries scoped strictly to festID.
func (r *Repository) ListAuditLogs(ctx context.Context, festID string, filter AuditLogFilter) ([]AuditLogEntry, int64, error) {
	where := []string{"fest_id = $1"}
	args := []any{festID}
	argIdx := 2

	if filter.Action != "" {
		where = append(where, fmt.Sprintf("action = $%d", argIdx))
		args = append(args, filter.Action)
		argIdx++
	}
	if filter.ActorID != "" {
		where = append(where, fmt.Sprintf("actor_id = $%d", argIdx))
		args = append(args, filter.ActorID)
		argIdx++
	}
	if filter.TargetType != "" {
		where = append(where, fmt.Sprintf("target_type = $%d", argIdx))
		args = append(args, filter.TargetType)
		argIdx++
	}
	if filter.From != nil {
		where = append(where, fmt.Sprintf("created_at >= $%d", argIdx))
		args = append(args, *filter.From)
		argIdx++
	}
	if filter.To != nil {
		where = append(where, fmt.Sprintf("created_at <= $%d", argIdx))
		args = append(args, *filter.To)
		argIdx++
	}

	whereSQL := strings.Join(where, " AND ")

	var total int64
	countSQL := `SELECT COUNT(*) FROM audit_logs WHERE ` + whereSQL
	if err := r.db.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count fest audit logs: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	listSQL := fmt.Sprintf(`
		SELECT id, fest_id, actor_id, actor_email, action, target_type, target_id,
		       description, metadata, device_id, user_agent, ip_address, created_at
		FROM audit_logs
		WHERE %s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d
	`, whereSQL, argIdx, argIdx+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list fest audit logs: %w", err)
	}
	defer rows.Close()

	entries := make([]AuditLogEntry, 0)
	for rows.Next() {
		var e AuditLogEntry
		if err := rows.Scan(
			&e.ID, &e.FestID, &e.ActorID, &e.ActorEmail, &e.Action, &e.TargetType, &e.TargetID,
			&e.Description, &e.Metadata, &e.DeviceID, &e.UserAgent, &e.IPAddress, &e.CreatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan fest audit log: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate fest audit logs: %w", err)
	}
	return entries, total, nil
}

// ListMembers returns all members (including lazy pending invites) and their assigned groups.
func (r *Repository) ListMembers(ctx context.Context, festID string) ([]Member, error) {
	const q = `
		SELECT fm.id, fm.fest_id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name), fm.created_at,
		       g.id, g.name, g.is_system, g.is_organiser
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1
		ORDER BY fm.created_at ASC
	`
	rows, err := r.db.Query(ctx, q, festID)
	if err != nil {
		return nil, fmt.Errorf("list fest members: %w", err)
	}
	defer rows.Close()

	order := make([]string, 0)
	byID := make(map[string]*Member)

	for rows.Next() {
		var (
			m            Member
			groupID      *string
			groupName    *string
			groupSystem  *bool
			groupOrg     *bool
		)
		if err := rows.Scan(
			&m.ID, &m.FestID, &m.UserID, &m.Email, &m.Name, &m.CreatedAt,
			&groupID, &groupName, &groupSystem, &groupOrg,
		); err != nil {
			return nil, fmt.Errorf("scan fest member: %w", err)
		}
		entry, ok := byID[m.ID]
		if !ok {
			m.Pending = m.UserID == nil
			m.Groups = make([]PermissionGroup, 0)
			byID[m.ID] = &m
			entry = byID[m.ID]
			order = append(order, m.ID)
		}
		if groupID != nil && groupName != nil {
			entry.Groups = append(entry.Groups, PermissionGroup{
				ID:          *groupID,
				FestID:      festID,
				Name:        *groupName,
				IsSystem:    groupSystem != nil && *groupSystem,
				IsOrganiser: groupOrg != nil && *groupOrg,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fest members: %w", err)
	}

	out := make([]Member, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// AddMemberByEmail adds a user (or creates a lazy pending invite if they haven't logged in yet),
// assigns the specified groupIDs (defaulting to the fest's organiser group if empty), and audits it.
// Assigning the system owner group is rejected.
func (r *Repository) AddMemberByEmail(
	ctx context.Context,
	fest *Fest,
	email string,
	invitedName *string,
	groupIDs []string,
) (*Member, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin add member tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	email = strings.ToLower(strings.TrimSpace(email))

	// Resolve existing user by email if registered.
	var userID *string
	var userName *string
	var uid, uname string
	err = tx.QueryRow(ctx, `SELECT id, name FROM users WHERE LOWER(email) = $1`, email).Scan(&uid, &uname)
	if err == nil {
		userID = &uid
		userName = &uname
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("lookup user by email: %w", err)
	}

	// Default to organiser group if no groups were supplied.
	if len(groupIDs) == 0 {
		var orgGroupID string
		err := tx.QueryRow(ctx,
			`SELECT id FROM fest_permission_groups WHERE fest_id = $1 AND name = $2`,
			fest.ID, SystemGroupOrganiser,
		).Scan(&orgGroupID)
		if err != nil {
			return nil, fmt.Errorf("lookup default organiser group: %w", err)
		}
		groupIDs = []string{orgGroupID}
	}

	groups, err := validateAssignableGroupsTx(ctx, tx, fest.ID, groupIDs)
	if err != nil {
		return nil, err
	}

	var m Member
	const insertMemberQ = `
		INSERT INTO fest_members (fest_id, user_id, email, invited_name)
		VALUES ($1, $2, $3, $4)
		RETURNING id, fest_id, user_id, email, created_at
	`
	if err := tx.QueryRow(ctx, insertMemberQ, fest.ID, userID, email, invitedName).Scan(
		&m.ID, &m.FestID, &m.UserID, &m.Email, &m.CreatedAt,
	); err != nil {
		return nil, mapPgError(err, "insert fest member")
	}
	if userName != nil {
		m.Name = userName
	} else {
		m.Name = invitedName
	}
	m.Pending = m.UserID == nil
	m.Groups = groups

	for _, g := range groups {
		if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, m.ID, g.ID); err != nil {
			return nil, fmt.Errorf("assign member group: %w", err)
		}
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestMemberAdded,
			pkgAudit.TargetFestMember,
			m.ID,
			fmt.Sprintf("Added %s to fest %s", email, fest.Name),
			pkgAudit.FestMemberMetadata{
				FestID:   fest.ID,
				Slug:     fest.Slug,
				Email:    email,
				Pending:  m.Pending,
				GroupIDs: dedupeStrings(groupIDs),
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record add member audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit add member tx: %w", err)
	}
	return &m, nil
}

// UpdateMemberGroups replaces a non-owner member's assigned groups atomically.
func (r *Repository) UpdateMemberGroups(ctx context.Context, fest *Fest, memberID string, groupIDs []string) (*Member, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update member groups tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var m Member
	err = tx.QueryRow(ctx, `
		SELECT fm.id, fm.fest_id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name), fm.created_at
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.id = $1 AND fm.fest_id = $2
		FOR UPDATE OF fm
	`, memberID, fest.ID).Scan(&m.ID, &m.FestID, &m.UserID, &m.Email, &m.Name, &m.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMemberNotFound
		}
		return nil, fmt.Errorf("lock fest member: %w", err)
	}
	if m.UserID != nil && *m.UserID == fest.OwnerID {
		return nil, ErrCannotModifyOwner
	}

	groups, err := validateAssignableGroupsTx(ctx, tx, fest.ID, groupIDs)
	if err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_member_groups WHERE member_id = $1`, m.ID); err != nil {
		return nil, fmt.Errorf("clear member groups: %w", err)
	}
	for _, g := range groups {
		if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2)`, m.ID, g.ID); err != nil {
			return nil, fmt.Errorf("insert member group: %w", err)
		}
	}

	m.Pending = m.UserID == nil
	m.Groups = groups

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestMemberUpdated,
			pkgAudit.TargetFestMember,
			m.ID,
			fmt.Sprintf("Updated roles for %s in fest %s", m.Email, fest.Name),
			pkgAudit.FestMemberMetadata{
				FestID:   fest.ID,
				Slug:     fest.Slug,
				Email:    m.Email,
				Pending:  m.Pending,
				GroupIDs: dedupeStrings(groupIDs),
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record update member audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update member groups tx: %w", err)
	}
	return &m, nil
}

// BulkAddRow represents a pre-validated item ready for bulk insertion.
type BulkAddRow struct {
	Index       int
	Email       string
	InvitedName *string
	GroupIDs    []string
}

// BulkAddResult summarizes the outcome of a bulk member addition.
type BulkAddResult struct {
	Added   []Member
	Skipped []string
	Errors  []BulkAddMemberError
}

// BulkAddMembers inserts valid non-duplicate members in a single transaction, skipping
// already-added emails and reporting per-row errors without failing the entire batch.
func (r *Repository) BulkAddMembers(ctx context.Context, fest *Fest, rows []BulkAddRow, preErrors []BulkAddMemberError) (*BulkAddResult, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin bulk add tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Load all fest groups once.
	gRows, err := tx.Query(ctx, `SELECT id, name, is_system, is_organiser FROM fest_permission_groups WHERE fest_id = $1`, fest.ID)
	if err != nil {
		return nil, fmt.Errorf("load fest groups: %w", err)
	}
	groupByID := make(map[string]PermissionGroup)
	var defaultOrganiserGroup *PermissionGroup
	for gRows.Next() {
		var g PermissionGroup
		g.FestID = fest.ID
		if err := gRows.Scan(&g.ID, &g.Name, &g.IsSystem, &g.IsOrganiser); err != nil {
			gRows.Close()
			return nil, fmt.Errorf("scan fest group: %w", err)
		}
		groupByID[g.ID] = g
		if g.IsSystem && g.Name == SystemGroupOrganiser {
			cp := g
			defaultOrganiserGroup = &cp
		}
	}
	gRows.Close()

	// Load existing member emails for this fest.
	existingEmails := make(map[string]struct{})
	eRows, err := tx.Query(ctx, `SELECT LOWER(email) FROM fest_members WHERE fest_id = $1`, fest.ID)
	if err != nil {
		return nil, fmt.Errorf("load existing member emails: %w", err)
	}
	for eRows.Next() {
		var em string
		if err := eRows.Scan(&em); err != nil {
			eRows.Close()
			return nil, fmt.Errorf("scan existing email: %w", err)
		}
		existingEmails[em] = struct{}{}
	}
	eRows.Close()

	// Pre-resolve existing Cadence users matching candidate emails.
	candidateEmails := make([]string, 0, len(rows))
	for _, row := range rows {
		candidateEmails = append(candidateEmails, row.Email)
	}
	type userMatch struct {
		id   string
		name string
	}
	usersByEmail := make(map[string]userMatch)
	if len(candidateEmails) > 0 {
		uRows, err := tx.Query(ctx, `SELECT id, LOWER(email), name FROM users WHERE LOWER(email) = ANY($1::text[])`, candidateEmails)
		if err != nil {
			return nil, fmt.Errorf("lookup users by emails: %w", err)
		}
		for uRows.Next() {
			var id, em, name string
			if err := uRows.Scan(&id, &em, &name); err != nil {
				uRows.Close()
				return nil, fmt.Errorf("scan user match: %w", err)
			}
			usersByEmail[em] = userMatch{id: id, name: name}
		}
		uRows.Close()
	}

	res := &BulkAddResult{
		Added:   make([]Member, 0),
		Skipped: make([]string, 0),
		Errors:  append([]BulkAddMemberError(nil), preErrors...),
	}

	for _, row := range rows {
		if _, dup := existingEmails[row.Email]; dup {
			res.Skipped = append(res.Skipped, row.Email)
			continue
		}

		assigned := make([]PermissionGroup, 0)
		if len(row.GroupIDs) == 0 {
			if defaultOrganiserGroup == nil {
				res.Errors = append(res.Errors, BulkAddMemberError{Index: row.Index, Email: row.Email, Reason: "default organiser group not found"})
				continue
			}
			assigned = append(assigned, *defaultOrganiserGroup)
		} else {
			invalidReason := ""
			for _, gid := range dedupeStrings(row.GroupIDs) {
				g, ok := groupByID[gid]
				if !ok {
					invalidReason = ErrInvalidGroup.Error()
					break
				}
				if g.IsSystem && g.Name == SystemGroupOwner {
					invalidReason = ErrOwnerGroupProtected.Error()
					break
				}
				assigned = append(assigned, g)
			}
			if invalidReason != "" {
				res.Errors = append(res.Errors, BulkAddMemberError{Index: row.Index, Email: row.Email, Reason: invalidReason})
				continue
			}
		}

		var userID *string
		var displayName *string
		if um, ok := usersByEmail[row.Email]; ok {
			uid := um.id
			uname := um.name
			userID = &uid
			displayName = &uname
		} else {
			displayName = row.InvitedName
		}

		var m Member
		if err := tx.QueryRow(ctx, `
			INSERT INTO fest_members (fest_id, user_id, email, invited_name)
			VALUES ($1, $2, $3, $4)
			RETURNING id, fest_id, user_id, email, created_at
		`, fest.ID, userID, row.Email, row.InvitedName).Scan(&m.ID, &m.FestID, &m.UserID, &m.Email, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("bulk insert member %s: %w", row.Email, err)
		}
		m.Name = displayName
		m.Pending = m.UserID == nil
		m.Groups = assigned

		for _, g := range assigned {
			if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, m.ID, g.ID); err != nil {
				return nil, fmt.Errorf("bulk assign member group: %w", err)
			}
		}

		existingEmails[row.Email] = struct{}{}
		res.Added = append(res.Added, m)
	}

	if r.auditor != nil && len(res.Added) > 0 {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestMembersBulkAdd,
			pkgAudit.TargetFest,
			fest.ID,
			fmt.Sprintf("Bulk added %d members to fest %s", len(res.Added), fest.Name),
			pkgAudit.FestBulkMembersMetadata{
				FestID:       fest.ID,
				Slug:         fest.Slug,
				AddedCount:   len(res.Added),
				SkippedCount: len(res.Skipped),
				ErrorCount:   len(res.Errors),
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record bulk add audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit bulk add tx: %w", err)
	}
	return res, nil
}

// TransferOwnership atomically transfers fest ownership from currentOwnerID to targetMemberID
// (must be a bound, non-pending fest member). The previous owner is demoted to the organiser group.
func (r *Repository) TransferOwnership(ctx context.Context, festID, currentOwnerID, targetMemberID string) (*Fest, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transfer ownership tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock fest row and verify current ownership.
	var f Fest
	err = tx.QueryRow(ctx, `
		SELECT id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
		FROM fests
		WHERE id = $1
		FOR UPDATE
	`, festID).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFestNotFound
		}
		return nil, fmt.Errorf("lock fest: %w", err)
	}
	if f.OwnerID != currentOwnerID {
		return nil, ErrOnlyOwnerCanTransfer
	}

	// Look up target member (must be bound to a real user account).
	var (
		targetUserID *string
		targetEmail  string
	)
	err = tx.QueryRow(ctx, `
		SELECT user_id, email
		FROM fest_members
		WHERE id = $1 AND fest_id = $2
		FOR UPDATE
	`, targetMemberID, festID).Scan(&targetUserID, &targetEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMemberNotFound
		}
		return nil, fmt.Errorf("lookup target member: %w", err)
	}
	if targetUserID == nil || *targetUserID == "" {
		return nil, ErrTransferTargetPending
	}
	if *targetUserID == currentOwnerID {
		return nil, ErrTransferToSelf
	}

	// Update fests.owner_id — fires trg_fests_max_two_active if fest is active!
	err = tx.QueryRow(ctx, `
		UPDATE fests
		SET owner_id = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
	`, festID, *targetUserID).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		return nil, mapPgError(err, "transfer fest ownership")
	}

	// Resolve owner & organiser system group IDs.
	var ownerGroupID, organiserGroupID string
	if err := tx.QueryRow(ctx, `SELECT id FROM fest_permission_groups WHERE fest_id = $1 AND is_system = TRUE AND name = $2`, festID, SystemGroupOwner).Scan(&ownerGroupID); err != nil {
		return nil, fmt.Errorf("lookup owner group: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fest_permission_groups WHERE fest_id = $1 AND is_system = TRUE AND name = $2`, festID, SystemGroupOrganiser).Scan(&organiserGroupID); err != nil {
		return nil, fmt.Errorf("lookup organiser group: %w", err)
	}

	// Grant owner group to target member.
	if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, targetMemberID, ownerGroupID); err != nil {
		return nil, fmt.Errorf("assign owner group to target: %w", err)
	}

	// Move previous owner from owner group to organiser group.
	var prevOwnerMemberID string
	if err := tx.QueryRow(ctx, `SELECT id FROM fest_members WHERE fest_id = $1 AND user_id = $2`, festID, currentOwnerID).Scan(&prevOwnerMemberID); err == nil {
		if _, err := tx.Exec(ctx, `DELETE FROM fest_member_groups WHERE member_id = $1 AND group_id = $2`, prevOwnerMemberID, ownerGroupID); err != nil {
			return nil, fmt.Errorf("remove owner group from previous owner: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, prevOwnerMemberID, organiserGroupID); err != nil {
			return nil, fmt.Errorf("assign organiser group to previous owner: %w", err)
		}
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestOwnerTransfer,
			pkgAudit.TargetFest,
			f.ID,
			fmt.Sprintf("Transferred ownership of fest %s to %s", f.Name, targetEmail),
			pkgAudit.FestOwnershipTransferMetadata{
				FestID:     f.ID,
				Slug:       f.Slug,
				FromUserID: currentOwnerID,
				ToUserID:   *targetUserID,
				ToEmail:    targetEmail,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record ownership transfer audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit transfer ownership tx: %w", err)
	}
	return &f, nil
}

func validateAssignableGroupsTx(ctx context.Context, tx pgx.Tx, festID string, groupIDs []string) ([]PermissionGroup, error) {
	uniqueIDs := dedupeStrings(groupIDs)
	if len(uniqueIDs) == 0 {
		return nil, ErrInvalidGroup
	}
	rows, err := tx.Query(ctx,
		`SELECT id, name, is_system, is_organiser FROM fest_permission_groups WHERE fest_id = $1 AND id = ANY($2::uuid[])`,
		festID, uniqueIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("validate groups: %w", err)
	}
	defer rows.Close()

	groups := make([]PermissionGroup, 0, len(uniqueIDs))
	for rows.Next() {
		var g PermissionGroup
		g.FestID = festID
		if err := rows.Scan(&g.ID, &g.Name, &g.IsSystem, &g.IsOrganiser); err != nil {
			return nil, fmt.Errorf("scan validated group: %w", err)
		}
		if g.IsSystem && g.Name == SystemGroupOwner {
			return nil, ErrOwnerGroupProtected
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate validated groups: %w", err)
	}
	if len(groups) != len(uniqueIDs) {
		return nil, ErrInvalidGroup
	}
	return groups, nil
}

// RemoveMember removes a non-owner member from a fest and audits the removal.
func (r *Repository) RemoveMember(ctx context.Context, fest *Fest, memberID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin remove member tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		targetUserID *string
		targetEmail  string
	)
	err = tx.QueryRow(ctx, `SELECT user_id, email FROM fest_members WHERE id = $1 AND fest_id = $2`, memberID, fest.ID).
		Scan(&targetUserID, &targetEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		return fmt.Errorf("lookup fest member: %w", err)
	}
	if targetUserID != nil && *targetUserID == fest.OwnerID {
		return ErrCannotRemoveOwner
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_members WHERE id = $1 AND fest_id = $2`, memberID, fest.ID); err != nil {
		return fmt.Errorf("delete fest member: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestMemberRemove,
			pkgAudit.TargetFestMember,
			memberID,
			fmt.Sprintf("Removed %s from fest %s", targetEmail, fest.Name),
			pkgAudit.FestMemberMetadata{FestID: fest.ID, Slug: fest.Slug, Email: targetEmail},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record remove member audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit remove member tx: %w", err)
	}
	return nil
}

// ClaimPendingMemberships binds any lazy/pending email invites matching email to userID.
func (r *Repository) ClaimPendingMemberships(ctx context.Context, userID, email string) (int64, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if userID == "" || email == "" {
		return 0, nil
	}
	const q = `
		UPDATE fest_members
		SET user_id = $1
		WHERE LOWER(email) = $2
		  AND user_id IS NULL
	`
	tag, err := r.db.Exec(ctx, q, userID, email)
	if err != nil {
		return 0, fmt.Errorf("claim pending fest memberships: %w", err)
	}
	return tag.RowsAffected(), nil
}

func mapPgError(err error, op string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			switch pgErr.ConstraintName {
			case "fests_slug_key":
				return ErrSlugTaken
			case "fest_members_fest_id_email_key", "idx_fest_members_fest_user":
				return ErrMemberAlreadyExists
			case "fest_permission_groups_fest_id_name_key":
				return ErrRoleAlreadyExists
			}
		case "23514": // check_violation
			if strings.Contains(pgErr.Message, "already has 2 active fests") {
				return ErrMaxActiveFests
			}
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
