package fests

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
)

func (r *Repository) ListGroups(ctx context.Context, festID string) ([]PermissionGroup, error) {
	const q = `
		SELECT g.id, g.fest_id, g.name, g.is_system, g.is_organiser, g.created_at, gp.permission_key
		FROM fest_permission_groups g
		LEFT JOIN fest_group_permissions gp ON gp.group_id = g.id
		WHERE g.fest_id = $1
		  AND NOT (g.is_system = TRUE AND g.name = $2)
		ORDER BY g.is_system DESC, g.name ASC
	`
	rows, err := r.db.Query(ctx, q, festID, SystemGroupOwner)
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

// UpdateRole updates a non-owner role's name, organiser flag, and/or permissions atomically,
// enforcing no-escalation when callerAccess is non-owner.
func (r *Repository) UpdateRole(
	ctx context.Context,
	fest *Fest,
	callerAccess *MemberAccess,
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
	if g.IsSystem && g.Name == SystemGroupOwner {
		return nil, ErrOwnerGroupProtected
	}
	if g.IsSystem && name != nil && strings.TrimSpace(*name) != g.Name {
		return nil, ErrOwnerGroupProtected
	}

	// Non-owners cannot modify a role that currently holds organiser status or permissions they lack.
	if callerAccess != nil && !callerAccess.IsOwner {
		if err := ensureCallerDominatesRoleTx(ctx, tx, g.ID, g.IsOrganiser, callerAccess); err != nil {
			return nil, err
		}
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

// DeleteRole deletes a non-owner role from a fest and audits the deletion,
// enforcing no-escalation when callerAccess is non-owner.
func (r *Repository) DeleteRole(ctx context.Context, fest *Fest, callerAccess *MemberAccess, roleID string) error {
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
		return ErrOwnerGroupProtected
	}
	if callerAccess != nil && !callerAccess.IsOwner {
		if err := ensureCallerDominatesRoleTx(ctx, tx, roleID, isOrganiser, callerAccess); err != nil {
			return err
		}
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

func ensureCallerDominatesRoleTx(ctx context.Context, tx pgx.Tx, roleID string, roleIsOrganiser bool, caller *MemberAccess) error {
	if roleIsOrganiser && !caller.IsOrganiser {
		return ErrPrivilegeEscalation
	}
	rows, err := tx.Query(ctx, `SELECT permission_key FROM fest_group_permissions WHERE group_id = $1`, roleID)
	if err != nil {
		return fmt.Errorf("load role permissions for escalation check: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var pk string
		if err := rows.Scan(&pk); err != nil {
			return fmt.Errorf("scan role permission for escalation check: %w", err)
		}
		if !caller.HasPermission(pk) {
			return ErrPrivilegeEscalation
		}
	}
	return rows.Err()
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

// ListAuditLogs delegates fest-scoped audit log queries to the audit module's reader port.
func (r *Repository) ListAuditLogs(ctx context.Context, festID string, filter AuditLogFilter) ([]AuditLogEntry, int64, error) {
	if r.auditReader == nil {
		return nil, 0, errors.New("fests: audit reader not configured")
	}
	rows, total, err := r.auditReader.ListByFest(ctx, festID, auditMod.FestLogFilter{
		Action:       filter.Action,
		ActionPrefix: filter.ActionPrefix,
		ActorID:      filter.ActorID,
		TargetType: filter.TargetType,
		From:       filter.From,
		To:         filter.To,
		Limit:      filter.Limit,
		Offset:     filter.Offset,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]AuditLogEntry, 0, len(rows))
	for _, row := range rows {
		fid := festID
		if row.FestID != nil {
			fid = *row.FestID
		}
		out = append(out, AuditLogEntry{
			ID:          row.ID,
			FestID:      fid,
			ActorID:     row.ActorID,
			ActorEmail:  row.ActorEmail,
			Action:      row.Action,
			TargetType:  row.TargetType,
			TargetID:    row.TargetID,
			Description: row.Description,
			Metadata:    row.Metadata,
			DeviceID:    row.DeviceID,
			UserAgent:   row.UserAgent,
			IPAddress:   row.IPAddress,
			CreatedAt:   row.CreatedAt,
		})
	}
	return out, total, nil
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

// ListMembers returns paginated members (including lazy pending invites) and their assigned role.
