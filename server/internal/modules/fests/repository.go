package fests

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/outbox"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const MaxDraftFestsPerOwner = 5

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
	ErrMaxDraftFests           = errors.New("owner already has the maximum of 5 draft fests")
	ErrInvalidStatusTransition = errors.New("invalid fest status transition")
	ErrRoleNotFound            = errors.New("fest role not found")
	ErrRoleAlreadyExists       = errors.New("a role with this name already exists in this fest")
	ErrPrivilegeEscalation     = errors.New("cannot grant or modify permissions/organiser status that you do not hold")
	ErrInvalidPermission       = errors.New("one or more permissions are invalid")
	ErrMultipleRolesNotAllowed = errors.New("a member can only hold one role at a time")
	ErrSponsorNotFound         = errors.New("fest sponsor not found")
	ErrEventsOutsideFestDates  = errors.New("cannot update fest dates: one or more existing events fall outside the new date range")
)

// FestAuditReader is the narrow read port implemented by internal/modules/audit.Repository.
type FestAuditReader interface {
	ListByFest(ctx context.Context, festID string, filter auditMod.FestLogFilter) ([]auditMod.LogEntry, int64, error)
}

// EventBoundsChecker reports whether any child events in festID fall outside [start, end].
type EventBoundsChecker func(ctx context.Context, tx pgx.Tx, festID string, start, end *time.Time) (bool, error)

// ExtraMediaKeysCollector gathers R2 object keys owned by child modules (e.g. event banners) before fest deletion.
type ExtraMediaKeysCollector func(ctx context.Context, tx pgx.Tx, festID string) ([]string, error)

// Repository owns PostgreSQL persistence for fests, RBAC groups, members, sponsors, and outbox jobs.
type Repository struct {
	db                  *pgxpool.Pool
	outboxWriter        *outbox.Writer
	auditor             pkgAudit.Recorder
	auditReader         FestAuditReader
	eventBoundsChecker  EventBoundsChecker
	extraMediaCollector ExtraMediaKeysCollector
}

func NewRepository(db *pgxpool.Pool, outboxWriter *outbox.Writer, auditor pkgAudit.Recorder) *Repository {
	return &Repository{
		db:           db,
		outboxWriter: outboxWriter,
		auditor:      auditor,
		auditReader:  auditMod.NewRepository(db),
	}
}

// WithAuditReader overrides the audit log reader port (defaults to audit.NewRepository(db)).
func (r *Repository) WithAuditReader(reader FestAuditReader) *Repository {
	if reader != nil {
		r.auditReader = reader
	}
	return r
}

// WithEventBoundsChecker registers a callback to validate child events when fest dates change.
func (r *Repository) WithEventBoundsChecker(fn EventBoundsChecker) *Repository {
	r.eventBoundsChecker = fn
	return r
}

// WithExtraMediaKeysCollector registers a callback to collect child-module R2 keys on fest deletion.
func (r *Repository) WithExtraMediaKeysCollector(fn ExtraMediaKeysCollector) *Repository {
	r.extraMediaCollector = fn
	return r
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

	// Serialize per-owner draft fest creation and enforce the per-user draft cap to prevent slug squatting.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('fests:draft:' || $1, 0))`, ownerID); err != nil {
		return nil, fmt.Errorf("lock owner draft fest quota: %w", err)
	}
	var draftCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM fests WHERE owner_id = $1::uuid AND status = 'draft'`, ownerID).Scan(&draftCount); err != nil {
		return nil, fmt.Errorf("count owner draft fests: %w", err)
	}
	if draftCount >= MaxDraftFestsPerOwner {
		return nil, ErrMaxDraftFests
	}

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

	// 0. Seed default fest_preferences row (draft & archived hidden from non-organisers by default)
	if err := tx.QueryRow(ctx, `
		INSERT INTO fest_preferences (fest_id)
		VALUES ($1)
		RETURNING fest_id, show_in_draft_to_non_organisers, show_in_archived_to_non_organisers, updated_at
	`, f.ID).Scan(
		&f.Preferences.FestID,
		&f.Preferences.ShowInDraftToNonOrganisers,
		&f.Preferences.ShowInArchivedToNonOrganisers,
		&f.Preferences.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("create fest preferences: %w", err)
	}

	// 1. Default Owner, Organiser, Volunteer, and Participant groups (permissions driven by permissions.default_roles)
	const insertGroupQ = `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1, $2, TRUE, TRUE)
		RETURNING id
	`
	const grantDefaultRolePermsQ = `
		INSERT INTO fest_group_permissions (group_id, permission_key)
		SELECT $1, key FROM permissions WHERE $2 = ANY(default_roles)
	`

	var ownerGroupID string
	if err := tx.QueryRow(ctx, insertGroupQ, f.ID, SystemGroupOwner).Scan(&ownerGroupID); err != nil {
		return nil, fmt.Errorf("create owner group: %w", err)
	}
	if _, err := tx.Exec(ctx, grantDefaultRolePermsQ, ownerGroupID, SystemGroupOwner); err != nil {
		return nil, fmt.Errorf("grant owner group permissions: %w", err)
	}

	var organiserGroupID string
	if err := tx.QueryRow(ctx, insertGroupQ, f.ID, SystemGroupOrganiser).Scan(&organiserGroupID); err != nil {
		return nil, fmt.Errorf("create organiser group: %w", err)
	}
	if _, err := tx.Exec(ctx, grantDefaultRolePermsQ, organiserGroupID, SystemGroupOrganiser); err != nil {
		return nil, fmt.Errorf("grant organiser group permissions: %w", err)
	}

	var volunteerGroupID string
	if err := tx.QueryRow(ctx, insertGroupQ, f.ID, SystemGroupVolunteer).Scan(&volunteerGroupID); err != nil {
		return nil, fmt.Errorf("create volunteer group: %w", err)
	}
	if _, err := tx.Exec(ctx, grantDefaultRolePermsQ, volunteerGroupID, SystemGroupVolunteer); err != nil {
		return nil, fmt.Errorf("grant volunteer group permissions: %w", err)
	}

	// 4. Default Judge group (non-organiser, permissions driven by permissions.default_roles: fest.read + fest.judging.score)
	var judgeGroupID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1, $2, TRUE, FALSE)
		RETURNING id
	`, f.ID, SystemGroupJudge).Scan(&judgeGroupID); err != nil {
		return nil, fmt.Errorf("create judge group: %w", err)
	}
	if _, err := tx.Exec(ctx, grantDefaultRolePermsQ, judgeGroupID, SystemGroupJudge); err != nil {
		return nil, fmt.Errorf("grant judge group permissions: %w", err)
	}

	// 5. Default Participant group (no organiser flag, no permissions)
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

// GetFestBySlug retrieves a fest and its preferences by unique slug.
func (r *Repository) GetFestBySlug(ctx context.Context, slug string) (*Fest, error) {
	const q = `
		SELECT f.id, f.slug, f.name, f.logo_url, f.logo_key, f.logo_status,
		       f.start_date, f.end_date, f.status, f.owner_id, f.created_at, f.updated_at,
		       COALESCE(fp.show_in_draft_to_non_organisers, FALSE),
		       COALESCE(fp.show_in_archived_to_non_organisers, FALSE),
		       COALESCE(fp.updated_at, f.updated_at)
		FROM fests f
		LEFT JOIN fest_preferences fp ON fp.fest_id = f.id
		WHERE f.slug = $1
	`
	var f Fest
	err := r.db.QueryRow(ctx, q, slug).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
		&f.Preferences.ShowInDraftToNonOrganisers,
		&f.Preferences.ShowInArchivedToNonOrganisers,
		&f.Preferences.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFestNotFound
		}
		return nil, fmt.Errorf("get fest by slug: %w", err)
	}
	f.Preferences.FestID = f.ID
	return &f, nil
}

// UpdateFest updates fest fields (and optional inline preferences) and records strongly-typed audit event(s) in one transaction.
func (r *Repository) UpdateFest(
	ctx context.Context,
	festID string,
	name, slug *string,
	hasStart bool, startDate *time.Time,
	hasEnd bool, endDate *time.Time,
	prefs *UpdateFestPreferencesRequest,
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
		    start_date = CASE WHEN $4 THEN $5 ELSE start_date END,
		    end_date = CASE WHEN $6 THEN $7 ELSE end_date END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
	`
	var f Fest
	err = tx.QueryRow(ctx, q, festID, name, slug, hasStart, startDate, hasEnd, endDate).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFestNotFound
		}
		return nil, mapPgError(err, "update fest")
	}

	// Reject fest date updates if any existing child events fall outside the updated fest boundary.
	if (hasStart || hasEnd) && r.eventBoundsChecker != nil {
		outside, err := r.eventBoundsChecker(ctx, tx, f.ID, f.StartDate, f.EndDate)
		if err != nil {
			return nil, fmt.Errorf("check event fest boundaries: %w", err)
		}
		if outside {
			return nil, ErrEventsOutsideFestDates
		}
	}

	if prefs != nil && (prefs.ShowInDraftToNonOrganisers != nil || prefs.ShowInArchivedToNonOrganisers != nil) {
		p, err := upsertPreferencesTx(ctx, tx, f.ID, prefs.ShowInDraftToNonOrganisers, prefs.ShowInArchivedToNonOrganisers)
		if err != nil {
			return nil, err
		}
		f.Preferences = *p
	} else {
		p, err := getPreferencesTx(ctx, tx, f.ID, f.UpdatedAt)
		if err != nil {
			return nil, err
		}
		f.Preferences = *p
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
		if prefs != nil && (prefs.ShowInDraftToNonOrganisers != nil || prefs.ShowInArchivedToNonOrganisers != nil) {
			pev, err := pkgAudit.NewEvent(
				pkgAudit.ActionFestPreferencesSet,
				pkgAudit.TargetFestPreferences,
				f.ID,
				fmt.Sprintf("Updated preferences for fest %s", f.Name),
				pkgAudit.FestPreferencesMetadata{
					FestID:                        f.ID,
					Slug:                          f.Slug,
					ShowInDraftToNonOrganisers:    f.Preferences.ShowInDraftToNonOrganisers,
					ShowInArchivedToNonOrganisers: f.Preferences.ShowInArchivedToNonOrganisers,
				},
			)
			if err != nil {
				return nil, err
			}
			if err := r.auditor.RecordTx(ctx, tx, pev); err != nil {
				return nil, fmt.Errorf("record fest preferences audit: %w", err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update fest tx: %w", err)
	}
	return &f, nil
}

// UpdatePreferences updates a fest's visibility preferences and records a strongly-typed audit event.
func (r *Repository) UpdatePreferences(
	ctx context.Context,
	fest *Fest,
	showInDraft, showInArchived *bool,
) (*FestPreferences, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update fest preferences tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	p, err := upsertPreferencesTx(ctx, tx, fest.ID, showInDraft, showInArchived)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestPreferencesSet,
			pkgAudit.TargetFestPreferences,
			fest.ID,
			fmt.Sprintf("Updated preferences for fest %s", fest.Name),
			pkgAudit.FestPreferencesMetadata{
				FestID:                        fest.ID,
				Slug:                          fest.Slug,
				ShowInDraftToNonOrganisers:    p.ShowInDraftToNonOrganisers,
				ShowInArchivedToNonOrganisers: p.ShowInArchivedToNonOrganisers,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record fest preferences audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update fest preferences tx: %w", err)
	}
	return p, nil
}

func upsertPreferencesTx(ctx context.Context, tx pgx.Tx, festID string, showInDraft, showInArchived *bool) (*FestPreferences, error) {
	const q = `
		INSERT INTO fest_preferences (fest_id, show_in_draft_to_non_organisers, show_in_archived_to_non_organisers)
		VALUES ($1, COALESCE($2, FALSE), COALESCE($3, FALSE))
		ON CONFLICT (fest_id) DO UPDATE
		SET show_in_draft_to_non_organisers = COALESCE($2, fest_preferences.show_in_draft_to_non_organisers),
		    show_in_archived_to_non_organisers = COALESCE($3, fest_preferences.show_in_archived_to_non_organisers),
		    updated_at = CURRENT_TIMESTAMP
		RETURNING fest_id, show_in_draft_to_non_organisers, show_in_archived_to_non_organisers, updated_at
	`
	var p FestPreferences
	if err := tx.QueryRow(ctx, q, festID, showInDraft, showInArchived).Scan(
		&p.FestID,
		&p.ShowInDraftToNonOrganisers,
		&p.ShowInArchivedToNonOrganisers,
		&p.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("upsert fest preferences: %w", err)
	}
	return &p, nil
}

func getPreferencesTx(ctx context.Context, tx pgx.Tx, festID string, fallbackUpdated time.Time) (*FestPreferences, error) {
	var p FestPreferences
	err := tx.QueryRow(ctx, `
		SELECT fest_id, show_in_draft_to_non_organisers, show_in_archived_to_non_organisers, updated_at
		FROM fest_preferences
		WHERE fest_id = $1
	`, festID).Scan(&p.FestID, &p.ShowInDraftToNonOrganisers, &p.ShowInArchivedToNonOrganisers, &p.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &FestPreferences{FestID: festID, UpdatedAt: fallbackUpdated}, nil
		}
		return nil, fmt.Errorf("get fest preferences: %w", err)
	}
	return &p, nil
}

// TransitionFestStatus atomically transitions a fest from fromStatus to toStatus,
// fires trg_fests_max_two_active when moving to 'active', and records a transactional audit event.
func (r *Repository) TransitionFestStatus(ctx context.Context, festID, fromStatus, toStatus, actorID string) (*Fest, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transition fest status tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const updateQ = `
		UPDATE fests
		SET status = $2::fest_status,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND status = $3::fest_status
		RETURNING id, slug, name, logo_url, logo_key, logo_status, start_date, end_date, status, owner_id, created_at, updated_at
	`
	var f Fest
	err = tx.QueryRow(ctx, updateQ, festID, toStatus, fromStatus).Scan(
		&f.ID, &f.Slug, &f.Name, &f.LogoURL, &f.LogoKey, &f.LogoStatus,
		&f.StartDate, &f.EndDate, &f.Status, &f.OwnerID, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if qErr := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM fests WHERE id = $1::uuid)`, festID).Scan(&exists); qErr == nil && exists {
				return nil, ErrInvalidStatusTransition
			}
			return nil, ErrFestNotFound
		}
		return nil, mapPgError(err, "transition fest status")
	}

	if toStatus == StatusArchived {
		if _, err := tx.Exec(ctx, `
			UPDATE chat_channels
			SET is_archived = TRUE, updated_at = CURRENT_TIMESTAMP
			WHERE fest_id = $1::uuid AND is_archived = FALSE
		`, f.ID); err != nil {
			return nil, fmt.Errorf("archive fest chat channels: %w", err)
		}
	}

	_ = tx.QueryRow(ctx, `
		SELECT fest_id, show_in_draft_to_non_organisers, show_in_archived_to_non_organisers, updated_at
		FROM fest_preferences
		WHERE fest_id = $1::uuid
	`, f.ID).Scan(
		&f.Preferences.FestID,
		&f.Preferences.ShowInDraftToNonOrganisers,
		&f.Preferences.ShowInArchivedToNonOrganisers,
		&f.Preferences.UpdatedAt,
	)

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestUpdate,
			pkgAudit.TargetFest,
			f.ID,
			fmt.Sprintf("Changed fest %s status (%s -> %s)", f.Name, fromStatus, toStatus),
			pkgAudit.FestMetadata{FestID: f.ID, Slug: f.Slug, Name: f.Name},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record fest status transition audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit transition fest status tx: %w", err)
	}
	return &f, nil
}

// DeleteFest deletes a fest, enqueues R2 cleanup for all fest/sponsor/event/chat media keys,
// and records a strongly-typed audit event in one transaction.
func (r *Repository) DeleteFest(ctx context.Context, fest *Fest) error {
	_, err := r.deleteFestWithMembers(ctx, fest)
	return err
}

func (r *Repository) deleteFestWithMembers(ctx context.Context, fest *Fest) ([]string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin delete fest tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Collect all member user IDs (plus owner) before cascade delete so callers can revoke WS/cache state.
	seenUsers := make(map[string]struct{})
	var memberUserIDs []string
	addUser := func(uid string) {
		if uid == "" {
			return
		}
		if _, ok := seenUsers[uid]; ok {
			return
		}
		seenUsers[uid] = struct{}{}
		memberUserIDs = append(memberUserIDs, uid)
	}
	addUser(fest.OwnerID)
	if uRows, uErr := tx.Query(ctx, `SELECT DISTINCT user_id::text FROM fest_members WHERE fest_id = $1 AND user_id IS NOT NULL`, fest.ID); uErr == nil {
		for uRows.Next() {
			var uid string
			if uRows.Scan(&uid) == nil {
				addUser(uid)
			}
		}
		uRows.Close()
	}

	// Collect all R2 media keys belonging to this fest (plus chat attachments & child modules via hook) before cascading delete.
	var deleteKeys []string
	if fest.LogoKey != nil && *fest.LogoKey != "" {
		deleteKeys = append(deleteKeys, *fest.LogoKey)
	}
	if rows, err := tx.Query(ctx, `SELECT logo_key FROM fest_sponsors WHERE fest_id = $1 AND logo_key IS NOT NULL`, fest.ID); err == nil {
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err == nil && k != "" {
				deleteKeys = append(deleteKeys, k)
			}
		}
		rows.Close()
	}
	if cRows, cErr := tx.Query(ctx, `
		SELECT a.storage_key
		FROM chat_message_attachments a
		JOIN chat_messages m ON m.id = a.message_id
		JOIN chat_channels c ON c.id = m.channel_id
		WHERE c.fest_id = $1::uuid AND a.storage_key IS NOT NULL AND a.storage_key <> ''
	`, fest.ID); cErr == nil {
		for cRows.Next() {
			var k string
			if cRows.Scan(&k) == nil && k != "" {
				deleteKeys = append(deleteKeys, k)
			}
		}
		cRows.Close()
	}
	if r.extraMediaCollector != nil {
		if extra, err := r.extraMediaCollector(ctx, tx, fest.ID); err == nil {
			deleteKeys = append(deleteKeys, extra...)
		}
	}

	tag, err := tx.Exec(ctx, `DELETE FROM fests WHERE id = $1`, fest.ID)
	if err != nil {
		return nil, fmt.Errorf("delete fest: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrFestNotFound
	}

	if r.outboxWriter != nil && len(deleteKeys) > 0 {
		jobID := fest.ID // deterministic per deleted fest
		if err := r.outboxWriter.EnqueueTx(ctx, tx, jobID, media.QueueName, "media.delete_objects", media.FestLogoJob{
			JobID:      jobID,
			Kind:       media.KindDeleteObjects,
			FestID:     fest.ID,
			DeleteKeys: dedupeStrings(deleteKeys),
		}); err != nil {
			return nil, fmt.Errorf("enqueue fest media cleanup job: %w", err)
		}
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
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record fest delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit delete fest tx: %w", err)
	}
	return memberUserIDs, nil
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

	if _, err := tx.Exec(ctx, `UPDATE fests SET logo_status = $2, logo_job_id = $3, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, fest.ID, LogoStatusProcessing, job.JobID); err != nil {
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

// MarkLogoReady implements media.FestLogoUpdater with a job_id guard against out-of-order overwrites.
func (r *Repository) MarkLogoReady(ctx context.Context, festID, jobID, logoURL, logoKey string) (bool, error) {
	const q = `
		UPDATE fests
		SET logo_url = $2, logo_key = $3, logo_status = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND (logo_job_id = $5 OR logo_job_id IS NULL)
	`
	tag, err := r.db.Exec(ctx, q, festID, logoURL, logoKey, LogoStatusReady, jobID)
	if err != nil {
		return false, fmt.Errorf("mark fest logo ready: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// MarkLogoFailed implements media.FestLogoUpdater with a job_id guard.
func (r *Repository) MarkLogoFailed(ctx context.Context, festID, jobID string) error {
	const q = `
		UPDATE fests
		SET logo_status = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND (logo_job_id = $3 OR logo_job_id IS NULL)
	`
	_, err := r.db.Exec(ctx, q, festID, LogoStatusFailed, jobID)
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

// ListMyFests returns all fests the user is a member of and allowed to see,
// respecting draft/archived visibility preferences for non-organisers.
func (r *Repository) ListMyFests(ctx context.Context, userID string) ([]MyFestItem, error) {
	const q = `
		SELECT f.id, f.slug, f.name, f.logo_url, f.logo_key, f.logo_status,
		       f.start_date, f.end_date, f.status, f.owner_id, f.created_at, f.updated_at,
		       COALESCE(fp.show_in_draft_to_non_organisers, FALSE),
		       COALESCE(fp.show_in_archived_to_non_organisers, FALSE),
		       COALESCE(fp.updated_at, f.updated_at),
		       g.name, g.is_organiser, gp.permission_key
		FROM fest_members fm
		JOIN fests f ON f.id = fm.fest_id
		LEFT JOIN fest_preferences fp ON fp.fest_id = f.id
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
			&f.Preferences.ShowInDraftToNonOrganisers,
			&f.Preferences.ShowInArchivedToNonOrganisers,
			&f.Preferences.UpdatedAt,
			&groupName, &isOrganiser, &permKey,
		); err != nil {
			return nil, fmt.Errorf("scan my fest: %w", err)
		}
		f.Preferences.FestID = f.ID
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
		perms := make(map[string]bool, len(entry.permSet))
		for p := range entry.permSet {
			perms[p] = true
		}
		if !CanViewFest(&entry.item.Fest, &MemberAccess{
			IsOwner:     entry.item.IsOwner,
			IsOrganiser: entry.item.IsOrganiser,
			Permissions: perms,
		}) {
			continue
		}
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

// ListGroups returns all assignable/editable permission groups (roles) for a fest,
// excluding the implicit system owner role.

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
			case "uq_fest_member_groups_member_id":
				return ErrMultipleRolesNotAllowed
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
