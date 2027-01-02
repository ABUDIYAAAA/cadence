package fests

import (
	"context"
	"fmt"
)

// IsMemberUser reports whether userID belongs to festID.
func (r *Repository) IsMemberUser(ctx context.Context, festID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM fest_members
			WHERE fest_id = $1::uuid AND user_id = $2::uuid
		)
	`, festID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check fest membership: %w", err)
	}
	return ok, nil
}

// EligibleMemberInfo is the narrow member snapshot returned by fests for cross-module seams.
type EligibleMemberInfo struct {
	MemberID    string
	UserID      *string
	Name        string
	Email       string
	IsOrganiser bool
}

// SystemRoleMember describes a claimed fest member belonging to a specific system role (e.g. "judge").
type SystemRoleMember struct {
	MemberID string
	UserID   string
	Name     string
	Email    string
}

// GetSlugByID returns a fest's slug from its ID (used by cross-module adapters such as CanvasFlow auto-sync).
func (r *Repository) GetSlugByID(ctx context.Context, festID string) (string, error) {
	var slug string
	if err := r.db.QueryRow(ctx, `SELECT slug FROM fests WHERE id = $1::uuid`, festID).Scan(&slug); err != nil {
		return "", err
	}
	return slug, nil
}

// IsMemberIDInFest reports whether memberID belongs to festID.
func (r *Repository) IsMemberIDInFest(ctx context.Context, festID, memberID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM fest_members WHERE id = $1::uuid AND fest_id = $2::uuid)
	`, memberID, festID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("verify fest member id: %w", err)
	}
	return ok, nil
}

// GetMemberIDByUser returns the fest_members.id for userID in festID.
func (r *Repository) GetMemberIDByUser(ctx context.Context, festID, userID string) (string, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		SELECT id::text FROM fest_members WHERE fest_id = $1::uuid AND user_id = $2::uuid LIMIT 1
	`, festID, userID).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

// ResolveEligibleMember returns member metadata and whether the member holds any organiser-flagged role.
func (r *Repository) ResolveEligibleMember(ctx context.Context, festID, memberID string) (*EligibleMemberInfo, error) {
	var m EligibleMemberInfo
	err := r.db.QueryRow(ctx, `
		SELECT fm.id::text, fm.user_id::text,
		       COALESCE(NULLIF(fm.invited_name, ''), u.name, ''),
		       COALESCE(NULLIF(fm.email, ''), u.email, ''),
		       COALESCE(BOOL_OR(g.is_organiser), FALSE)
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1::uuid AND fm.id = $2::uuid
		GROUP BY fm.id, u.name, u.email
	`, festID, memberID).Scan(&m.MemberID, &m.UserID, &m.Name, &m.Email, &m.IsOrganiser)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// UserHasSystemRole reports whether userID holds the given system role (e.g. SystemGroupJudge) in festID.
func (r *Repository) UserHasSystemRole(ctx context.Context, festID, userID, roleName string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM fest_members fm
			JOIN fest_member_groups mg ON mg.member_id = fm.id
			JOIN fest_permission_groups g ON g.id = mg.group_id
			WHERE fm.fest_id = $1::uuid
			  AND fm.user_id = $2::uuid
			  AND g.is_system = TRUE
			  AND g.name = $3
		)
	`, festID, userID, roleName).Scan(&ok)
	return ok, err
}

// ListMembersBySystemRole returns all claimed fest members holding the given system role.
func (r *Repository) ListMembersBySystemRole(ctx context.Context, festID, roleName string) ([]SystemRoleMember, error) {
	rows, err := r.db.Query(ctx, `
		SELECT fm.id::text, fm.user_id::text, COALESCE(NULLIF(fm.invited_name, ''), u.name, ''), fm.email
		FROM fest_members fm
		JOIN fest_member_groups mg ON mg.member_id = fm.id
		JOIN fest_permission_groups g ON g.id = mg.group_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.fest_id = $1::uuid
		  AND fm.user_id IS NOT NULL
		  AND g.is_system = TRUE
		  AND g.name = $2
		ORDER BY COALESCE(NULLIF(fm.invited_name, ''), u.name, fm.email) ASC
	`, festID, roleName)
	if err != nil {
		return nil, fmt.Errorf("list fest members by system role %q: %w", roleName, err)
	}
	defer rows.Close()

	out := make([]SystemRoleMember, 0)
	for rows.Next() {
		var m SystemRoleMember
		if err := rows.Scan(&m.MemberID, &m.UserID, &m.Name, &m.Email); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// HasMemberPermission reports whether userID holds permKey in festID via any assigned role.
func (r *Repository) HasMemberPermission(ctx context.Context, festID, userID, permKey string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM fest_members fm
			JOIN fest_member_groups fmg ON fmg.member_id = fm.id
			JOIN fest_group_permissions fgp ON fgp.group_id = fmg.group_id
			WHERE fm.fest_id = $1::uuid
			  AND fm.user_id = $2::uuid
			  AND fgp.permission_key = $3
		)
	`, festID, userID, permKey).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check fest member permission: %w", err)
	}
	return ok, nil
}

// RoleBelongsToFest reports whether groupID exists as a permission group in festID.
func (r *Repository) RoleBelongsToFest(ctx context.Context, festID, groupID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM fest_permission_groups WHERE id = $1::uuid AND fest_id = $2::uuid)
	`, groupID, festID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check role belongs to fest: %w", err)
	}
	return ok, nil
}

// ListMemberUserIDs returns all claimed user IDs belonging to festID.
func (r *Repository) ListMemberUserIDs(ctx context.Context, festID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT user_id
		FROM fest_members
		WHERE fest_id = $1::uuid AND user_id IS NOT NULL
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list fest member user ids: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan fest member user id: %w", err)
		}
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}

// ListRoleMemberUserIDs returns all claimed user IDs belonging to any of roleIDs in festID.
func (r *Repository) ListRoleMemberUserIDs(ctx context.Context, festID string, roleIDs []string) ([]string, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT fm.user_id
		FROM fest_members fm
		JOIN fest_member_groups fmg ON fmg.member_id = fm.id
		WHERE fm.fest_id = $1::uuid
		  AND fmg.group_id = ANY($2::uuid[])
		  AND fm.user_id IS NOT NULL
	`, festID, roleIDs)
	if err != nil {
		return nil, fmt.Errorf("list fest role member user ids: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan role member user id: %w", err)
		}
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}

// UserHasAnyRole reports whether userID holds at least one role in roleIDs within festID.
func (r *Repository) UserHasAnyRole(ctx context.Context, festID, userID string, roleIDs []string) (bool, error) {
	if len(roleIDs) == 0 {
		return false, nil
	}
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM fest_members fm
			JOIN fest_member_groups fmg ON fmg.member_id = fm.id
			WHERE fm.fest_id = $1::uuid
			  AND fm.user_id = $2::uuid
			  AND fmg.group_id = ANY($3::uuid[])
		)
	`, festID, userID, roleIDs).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check user role membership: %w", err)
	}
	return ok, nil
}

// ListPermissionHolderUserIDs returns the fest owner plus all members holding permKey.
func (r *Repository) ListPermissionHolderUserIDs(ctx context.Context, festID, permKey string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT owner_id::text FROM fests WHERE id = $1::uuid
		UNION
		SELECT DISTINCT fm.user_id::text
		FROM fest_members fm
		JOIN fest_member_groups fmg ON fmg.member_id = fm.id
		JOIN fest_group_permissions fgp ON fgp.group_id = fmg.group_id
		WHERE fm.fest_id = $1::uuid
		  AND fm.user_id IS NOT NULL
		  AND fgp.permission_key = $2
	`, festID, permKey)
	if err != nil {
		return nil, fmt.Errorf("list permission holder user ids: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan permission holder user id: %w", err)
		}
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}
