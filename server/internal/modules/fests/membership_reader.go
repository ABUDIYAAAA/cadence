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
