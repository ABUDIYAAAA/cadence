package fests

import (
	"context"
	"errors"
	"fmt"
	"strings"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
)

// ListOwnerAndOrganiserUserIDs returns distinct user IDs for the fest owner and all fest-level organisers.
func (r *Repository) ListOwnerAndOrganiserUserIDs(ctx context.Context, festID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT fm.user_id::text
		FROM fest_members fm
		JOIN fest_member_groups mg ON mg.member_id = fm.id
		JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1::uuid
		  AND fm.user_id IS NOT NULL
		  AND g.is_system = TRUE
		  AND g.name IN ($2, $3)
	`, festID, SystemGroupOwner, SystemGroupOrganiser)
	if err != nil {
		return nil, fmt.Errorf("list owner and organiser user ids: %w", err)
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

func (r *Repository) ListMembers(ctx context.Context, festID string, limit, offset int) ([]Member, error) {
	limit, offset = clampPage(limit, offset)
	const q = `
		SELECT fm.id, fm.fest_id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name), fm.created_at,
		       g.id, g.name, g.is_system, g.is_organiser
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1
		ORDER BY fm.created_at ASC
		LIMIT $2 OFFSET $3
	`
	rows, err := r.db.Query(ctx, q, festID, limit, offset)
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

// ValidateAssignableRole checks that roleID belongs to festID, is not the owner role,
// and (for non-owners) is dominated by caller.
func (r *Repository) ValidateAssignableRole(ctx context.Context, festID, roleID string, caller *MemberAccess) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin validate assignable role tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	groups, err := validateAssignableGroupsTx(ctx, tx, festID, []string{roleID})
	if err != nil {
		return err
	}
	if caller != nil && !caller.IsOwner {
		for _, g := range groups {
			if err := ensureCallerDominatesRoleTx(ctx, tx, g.ID, g.IsOrganiser, caller); err != nil {
				return err
			}
		}
	}
	return nil
}

// GetSystemGroupID returns the ID of a built-in system permission group (e.g. participant, judge)
// belonging to festID.
func (r *Repository) GetSystemGroupID(ctx context.Context, festID, groupName string) (string, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		SELECT id::text
		FROM fest_permission_groups
		WHERE fest_id = $1::uuid AND is_system = TRUE AND name = $2
		LIMIT 1
	`, festID, groupName).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrInvalidGroup
		}
		return "", fmt.Errorf("lookup system group %q: %w", groupName, err)
	}
	return id, nil
}

// ensureCallerDominatesMemberRolesTx verifies that a non-owner caller dominates every role
// currently assigned to targetMemberID (preventing lower-privileged roles from demoting or removing superiors).
func ensureCallerDominatesMemberRolesTx(ctx context.Context, tx pgx.Tx, memberID string, caller *MemberAccess) error {
	if caller == nil || caller.IsOwner {
		return nil
	}
	rows, err := tx.Query(ctx, `
		SELECT g.id, g.is_organiser
		FROM fest_member_groups mg
		JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE mg.member_id = $1
	`, memberID)
	if err != nil {
		return fmt.Errorf("load target member roles: %w", err)
	}
	type roleRef struct {
		id          string
		isOrganiser bool
	}
	var refs []roleRef
	for rows.Next() {
		var ref roleRef
		if err := rows.Scan(&ref.id, &ref.isOrganiser); err != nil {
			rows.Close()
			return fmt.Errorf("scan target member role: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate target member roles: %w", err)
	}
	rows.Close()

	for _, ref := range refs {
		if err := ensureCallerDominatesRoleTx(ctx, tx, ref.id, ref.isOrganiser, caller); err != nil {
			return err
		}
	}
	return nil
}

// AddMemberByEmail adds a user (or creates a lazy pending invite if they haven't logged in yet),
// assigns the specified groupIDs (defaulting strictly to the least-privilege participant group if empty),
// enforces caller role dominance for non-owners, and audits it. Assigning the system owner group is rejected.
func (r *Repository) AddMemberByEmail(
	ctx context.Context,
	fest *Fest,
	email string,
	invitedName *string,
	groupIDs []string,
	caller *MemberAccess,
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

	// Least-privilege default: assign the non-organiser participant system group when no groups are supplied.
	if len(groupIDs) == 0 {
		participantGroupID, err := r.GetSystemGroupID(ctx, fest.ID, SystemGroupParticipant)
		if err != nil {
			return nil, err
		}
		groupIDs = []string{participantGroupID}
	}

	groups, err := validateAssignableGroupsTx(ctx, tx, fest.ID, groupIDs)
	if err != nil {
		return nil, err
	}
	if caller != nil && !caller.IsOwner {
		for _, g := range groups {
			if err := ensureCallerDominatesRoleTx(ctx, tx, g.ID, g.IsOrganiser, caller); err != nil {
				return nil, err
			}
		}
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

// UpdateMemberGroups replaces a non-owner member's assigned groups atomically,
// forbidding self-modification and enforcing caller role dominance on both current and target roles.
func (r *Repository) UpdateMemberGroups(ctx context.Context, fest *Fest, memberID string, groupIDs []string, caller *MemberAccess) (*Member, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update member groups tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if caller != nil && !caller.IsOwner && caller.MemberID != "" && memberID == caller.MemberID {
		return nil, ErrPrivilegeEscalation
	}

	var liveOwnerID string
	if err := tx.QueryRow(ctx, `SELECT owner_id FROM fests WHERE id = $1 FOR SHARE`, fest.ID).Scan(&liveOwnerID); err != nil {
		return nil, fmt.Errorf("lock fest owner: %w", err)
	}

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
	if m.UserID != nil && *m.UserID == liveOwnerID {
		return nil, ErrCannotModifyOwner
	}
	if err := ensureCallerDominatesMemberRolesTx(ctx, tx, m.ID, caller); err != nil {
		return nil, err
	}

	groups, err := validateAssignableGroupsTx(ctx, tx, fest.ID, groupIDs)
	if err != nil {
		return nil, err
	}
	if caller != nil && !caller.IsOwner {
		for _, g := range groups {
			if err := ensureCallerDominatesRoleTx(ctx, tx, g.ID, g.IsOrganiser, caller); err != nil {
				return nil, err
			}
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_member_groups WHERE member_id = $1`, m.ID); err != nil {
		return nil, fmt.Errorf("clear member groups: %w", err)
	}
	hasOrg := false
	for _, g := range groups {
		if g.IsOrganiser {
			hasOrg = true
		}
		if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2)`, m.ID, g.ID); err != nil {
			return nil, fmt.Errorf("insert member group: %w", err)
		}
	}
	if !hasOrg {
		if _, err := tx.Exec(ctx, `
			UPDATE fest_department_members
			SET is_head = FALSE
			WHERE member_id = $1::uuid AND is_head = TRUE
		`, m.ID); err != nil {
			return nil, fmt.Errorf("clear department head on role demotion: %w", err)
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
func (r *Repository) BulkAddMembers(ctx context.Context, fest *Fest, rows []BulkAddRow, preErrors []BulkAddMemberError, caller *MemberAccess) (*BulkAddResult, error) {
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
	var defaultParticipantGroup *PermissionGroup
	for gRows.Next() {
		var g PermissionGroup
		g.FestID = fest.ID
		if err := gRows.Scan(&g.ID, &g.Name, &g.IsSystem, &g.IsOrganiser); err != nil {
			gRows.Close()
			return nil, fmt.Errorf("scan fest group: %w", err)
		}
		groupByID[g.ID] = g
		if g.IsSystem && g.Name == SystemGroupParticipant {
			cp := g
			defaultParticipantGroup = &cp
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
			if defaultParticipantGroup == nil {
				res.Errors = append(res.Errors, BulkAddMemberError{Index: row.Index, Email: row.Email, Reason: "default participant group not found"})
				continue
			}
			assigned = append(assigned, *defaultParticipantGroup)
		} else {
			uniqueIDs := dedupeStrings(row.GroupIDs)
			if len(uniqueIDs) > 1 {
				res.Errors = append(res.Errors, BulkAddMemberError{Index: row.Index, Email: row.Email, Reason: ErrMultipleRolesNotAllowed.Error()})
				continue
			}
			invalidReason := ""
			for _, gid := range uniqueIDs {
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
			if caller != nil && !caller.IsOwner {
				denied := false
				for _, g := range assigned {
					if err := ensureCallerDominatesRoleTx(ctx, tx, g.ID, g.IsOrganiser, caller); err != nil {
						res.Errors = append(res.Errors, BulkAddMemberError{Index: row.Index, Email: row.Email, Reason: ErrPrivilegeEscalation.Error()})
						denied = true
						break
					}
				}
				if denied {
					continue
				}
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

	// Resolve owner system group ID (and preferred fallback role for demoting previous owner).
	var ownerGroupID string
	if err := tx.QueryRow(ctx, `SELECT id FROM fest_permission_groups WHERE fest_id = $1 AND is_system = TRUE AND name = $2`, festID, SystemGroupOwner).Scan(&ownerGroupID); err != nil {
		return nil, fmt.Errorf("lookup owner group: %w", err)
	}
	var fallbackRoleID *string
	var fid string
	if err := tx.QueryRow(ctx, `
		SELECT id FROM fest_permission_groups
		WHERE fest_id = $1
		  AND NOT (is_system = TRUE AND name = $2)
		ORDER BY (name = $3) DESC, is_organiser DESC, created_at ASC
		LIMIT 1
	`, festID, SystemGroupOwner, SystemGroupOrganiser).Scan(&fid); err == nil {
		fallbackRoleID = &fid
	}

	// Replace target member's role with owner group (single role per member).
	if _, err := tx.Exec(ctx, `DELETE FROM fest_member_groups WHERE member_id = $1`, targetMemberID); err != nil {
		return nil, fmt.Errorf("clear target member role: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2)`, targetMemberID, ownerGroupID); err != nil {
		return nil, fmt.Errorf("assign owner group to target: %w", err)
	}

	// Move previous owner from owner group to organiser/fallback role.
	var prevOwnerMemberID string
	if err := tx.QueryRow(ctx, `SELECT id FROM fest_members WHERE fest_id = $1 AND user_id = $2`, festID, currentOwnerID).Scan(&prevOwnerMemberID); err == nil {
		if _, err := tx.Exec(ctx, `DELETE FROM fest_member_groups WHERE member_id = $1`, prevOwnerMemberID); err != nil {
			return nil, fmt.Errorf("remove owner group from previous owner: %w", err)
		}
		if fallbackRoleID != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2)`, prevOwnerMemberID, *fallbackRoleID); err != nil {
				return nil, fmt.Errorf("assign fallback role to previous owner: %w", err)
			}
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
	if len(uniqueIDs) > 1 {
		return nil, ErrMultipleRolesNotAllowed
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

// RemoveMember removes a non-owner member from a fest (enforcing caller role dominance), audits the removal,
// and returns the removed member's user_id (nil if pending invite) for live WS revocation.
func (r *Repository) RemoveMember(ctx context.Context, fest *Fest, memberID string, caller *MemberAccess) (*string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin remove member tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent fest row FOR SHARE (canonical lock order: fests -> fest_members) and check live owner_id
	// so concurrent TransferOwnership can never race with RemoveMember.
	var liveOwnerID string
	if err := tx.QueryRow(ctx, `SELECT owner_id FROM fests WHERE id = $1 FOR SHARE`, fest.ID).Scan(&liveOwnerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFestNotFound
		}
		return nil, fmt.Errorf("lock fest for remove member: %w", err)
	}

	var (
		targetUserID *string
		targetEmail  string
	)
	err = tx.QueryRow(ctx, `SELECT user_id, email FROM fest_members WHERE id = $1 AND fest_id = $2 FOR UPDATE`, memberID, fest.ID).
		Scan(&targetUserID, &targetEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMemberNotFound
		}
		return nil, fmt.Errorf("lookup fest member: %w", err)
	}
	if targetUserID != nil && *targetUserID == liveOwnerID {
		return nil, ErrCannotRemoveOwner
	}
	if err := ensureCallerDominatesMemberRolesTx(ctx, tx, memberID, caller); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM fest_members WHERE id = $1 AND fest_id = $2`, memberID, fest.ID); err != nil {
		return nil, fmt.Errorf("delete fest member: %w", err)
	}

	// Purge downstream per-user grants scoped to this fest so removed members cannot retain access.
	if targetUserID != nil && *targetUserID != "" {
		if _, err := tx.Exec(ctx, `
			DELETE FROM chat_channel_members cm
			USING chat_channels c
			WHERE cm.channel_id = c.id AND c.fest_id = $1::uuid AND cm.user_id = $2::uuid
		`, fest.ID, *targetUserID); err != nil {
			return nil, fmt.Errorf("purge removed member chat channel overrides: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM judging_panel_judges pj
			USING judging_panels p
			WHERE pj.panel_id = p.id AND p.fest_id = $1::uuid AND pj.user_id = $2::uuid
		`, fest.ID, *targetUserID); err != nil {
			return nil, fmt.Errorf("purge removed member judging panel assignments: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM canvasflow_form_viewers fv
			USING canvasflow_forms f
			WHERE fv.form_id = f.id AND f.fest_id = $1::uuid AND fv.user_id = $2::uuid
		`, fest.ID, *targetUserID); err != nil {
			return nil, fmt.Errorf("purge removed member form viewer grants: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM checkin_gate_staff gs
			USING checkin_gates g
			WHERE gs.gate_id = g.id AND g.fest_id = $1::uuid AND gs.user_id = $2::uuid
		`, fest.ID, *targetUserID); err != nil {
			return nil, fmt.Errorf("purge removed member checkin gate staff: %w", err)
		}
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
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record remove member audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit remove member tx: %w", err)
	}
	return targetUserID, nil
}

// ClaimPendingMemberships binds any lazy/pending email invites matching email to userID.
func (r *Repository) ClaimPendingMemberships(ctx context.Context, userID, email string) (int64, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if userID == "" || email == "" {
		return 0, nil
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin claim pending memberships tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const q = `
		UPDATE fest_members
		SET user_id = $1
		WHERE LOWER(email) = $2
		  AND user_id IS NULL
		  AND NOT EXISTS (
		      SELECT 1
		      FROM fest_members existing
		      WHERE existing.fest_id = fest_members.fest_id
		        AND existing.user_id = $1
		  )
	`
	tag, err := tx.Exec(ctx, q, userID, email)
	if err != nil {
		return 0, fmt.Errorf("claim pending fest memberships: %w", err)
	}

	// Propagate claimed user_id into denormalized hospitality_guest_pocs rows so pending-invite
	// POCs are not locked out with 403 after login (SYS-HIGH-06).
	if _, err := tx.Exec(ctx, `
		UPDATE hospitality_guest_pocs p
		SET user_id = $1
		FROM fest_members fm
		WHERE p.member_id = fm.id
		  AND fm.user_id = $1
		  AND p.user_id IS NULL
	`, userID); err != nil {
		return 0, fmt.Errorf("claim pending hospitality pocs: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit claim pending memberships tx: %w", err)
	}
	return tag.RowsAffected(), nil
}

