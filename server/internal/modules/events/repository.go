package events

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/outbox"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrEventNotFound         = errors.New("event not found")
	ErrEventSlugTaken        = errors.New("an event with this slug already exists in this fest")
	ErrInvalidPOC            = errors.New("all event POCs must be organiser members of this fest")
	ErrInvalidSponsor        = errors.New("one or more sponsors do not belong to this fest")
	ErrInvalidAllowedRole    = errors.New("one or more allowed roles do not belong to this fest")
	ErrTeamNotFound          = errors.New("team not found")
	ErrTeamNameTaken         = errors.New("a team with this name already exists in this event")
	ErrInvalidJoinCode       = errors.New("invalid team join code")
	ErrTeamFull              = errors.New("team has reached its maximum size")
	ErrTeamLocked            = errors.New("team membership is locked after approval")
	ErrAlreadyInTeam         = errors.New("user is already a member of this team")
	ErrMultipleTeamsBlocked  = errors.New("this event does not allow being in more than one team")
	ErrNotTeamMember         = errors.New("user is not a member of this team")
	ErrLeaderMustTransfer    = errors.New("team leader must transfer leadership before leaving")
	ErrCannotKickLeader      = errors.New("cannot kick the team leader; transfer leadership or disband instead")
	ErrTeamSizeOutOfBounds   = errors.New("team member count does not satisfy event min/max team size")
	ErrOnlyLeaderOrOrganiser = errors.New("only the team leader or an event organiser can perform this action")
	ErrRegistrationNotFound  = errors.New("registration not found")
	ErrAlreadyRegistered     = errors.New("already registered for this event")
	ErrReregisterNotAllowed  = errors.New("re-registration is not allowed for this event after cancellation")
	ErrEventFull             = errors.New("event has reached maximum capacity")
	ErrRegistrationClosed    = errors.New("event registration is not currently open")
	ErrSoloEventOnly         = errors.New("direct user registration is only for solo events; create or join a team instead")
	ErrTeamEventOnly         = errors.New("team registration is only for team events")
	ErrNotWaitlisted         = errors.New("registration is not waitlisted")
	ErrCannotCancelStatus    = errors.New("registration cannot be cancelled in its current status")
	ErrCannotReviewStatus    = errors.New("registration is not pending approval")
)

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

// EnsureEventChatChannel creates an event-scoped chat channel for eventID if one does not already exist.
func (r *Repository) EnsureEventChatChannel(ctx context.Context, festID, eventID, slug, name, createdBy string) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO chat_channels (fest_id, event_id, slug, name, description, scope_type, created_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'event', NULLIF($6, '')::uuid)
		ON CONFLICT (fest_id, slug) DO NOTHING
	`, festID, eventID, slug, name, "Event discussion channel for "+name, createdBy)
	if err != nil {
		return fmt.Errorf("ensure event chat channel: %w", err)
	}
	return nil
}

func (r *Repository) ValidateDepartmentInFest(ctx context.Context, festID, departmentID string) (bool, error) {
	if _, err := uuid.Parse(departmentID); err != nil {
		return false, nil
	}
	var exists bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM fest_departments WHERE id = $1::uuid AND fest_id = $2::uuid)
	`, departmentID, festID).Scan(&exists); err != nil {
		return false, fmt.Errorf("validate department in fest: %w", err)
	}
	return exists, nil
}

func (r *Repository) CreateEvent(
	ctx context.Context,
	fest *fests.Fest,
	ev Event,
	prefs *EventPreferencesRequest,
	pocMemberIDs, sponsorIDs, allowedEmails, allowedRoleIDs []string,
) (*Event, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent fest row FOR SHARE and re-validate event timings against live fest date bounds
	// so concurrent UpdateFest cannot race past the boundary check.
	if err := validateLiveFestBoundsTx(ctx, tx, fest.ID, ev.StartTime, ev.EndTime); err != nil {
		return nil, err
	}

	var out Event
	err = tx.QueryRow(ctx, `
		INSERT INTO events (
			id, fest_id, slug, name, description, eligibility_rules, department_id, venue, start_time, end_time,
			reg_start, reg_end, max_capacity, waitlist_enabled,
			first_prize, second_prize, third_prize, timeline_public,
			status, visibility, participation_mode, can_form_teams,
			min_team_size, max_team_size, teams_require_approval, allow_multiple_teams, created_by
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)
		RETURNING id, fest_id, slug, name, description, eligibility_rules, department_id::text, venue, start_time, end_time,
		          reg_start, reg_end, max_capacity, waitlist_enabled,
		          banner_url, banner_key, banner_status,
		          first_prize, second_prize, third_prize, timeline_public,
		          status, visibility,
		          participation_mode, can_form_teams, min_team_size, max_team_size,
		          teams_require_approval, allow_multiple_teams, created_by, created_at, updated_at
	`,
		ev.ID, fest.ID, ev.Slug, ev.Name, ev.Description, ev.EligibilityRules, ev.DepartmentID, ev.Venue, ev.StartTime, ev.EndTime,
		ev.RegStart, ev.RegEnd, ev.MaxCapacity, ev.WaitlistEnabled,
		ev.FirstPrize, ev.SecondPrize, ev.ThirdPrize, ev.TimelinePublic,
		ev.Status, ev.Visibility, ev.ParticipationMode, ev.CanFormTeams,
		ev.MinTeamSize, ev.MaxTeamSize, ev.TeamsRequireApproval, ev.AllowMultipleTeams, ev.CreatedBy,
	).Scan(
		&out.ID, &out.FestID, &out.Slug, &out.Name, &out.Description, &out.EligibilityRules, &out.DepartmentID, &out.Venue, &out.StartTime, &out.EndTime,
		&out.RegStart, &out.RegEnd, &out.MaxCapacity, &out.WaitlistEnabled,
		&out.BannerURL, &out.BannerKey, &out.BannerStatus,
		&out.FirstPrize, &out.SecondPrize, &out.ThirdPrize, &out.TimelinePublic,
		&out.Status, &out.Visibility,
		&out.ParticipationMode, &out.CanFormTeams, &out.MinTeamSize, &out.MaxTeamSize,
		&out.TeamsRequireApproval, &out.AllowMultipleTeams, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, mapPgError(err, "insert event")
	}

	var mode *string
	var allowRereg, disbandOnCancel *bool
	if prefs != nil {
		mode = prefs.WaitlistPromotionMode
		allowRereg = prefs.AllowReregister
		disbandOnCancel = prefs.DisbandTeamOnCancel
	}
	ep, err := upsertEventPreferencesTx(ctx, tx, out.ID, mode, allowRereg, disbandOnCancel)
	if err != nil {
		return nil, err
	}
	out.Preferences = *ep

	if err := replacePOCsTx(ctx, tx, fest.ID, fest.OwnerID, out.ID, pocMemberIDs); err != nil {
		return nil, err
	}
	if err := replaceSponsorsTx(ctx, tx, fest.ID, out.ID, sponsorIDs); err != nil {
		return nil, err
	}
	if err := replaceAllowedUsersTx(ctx, tx, out.ID, allowedEmails); err != nil {
		return nil, err
	}
	if err := replaceAllowedRolesTx(ctx, tx, fest.ID, out.ID, allowedRoleIDs); err != nil {
		return nil, err
	}

	if err := hydrateEventTx(ctx, tx, &out, true); err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventCreated,
			pkgAudit.TargetFestEvent,
			out.ID,
			fmt.Sprintf("Created event %s in fest %s", out.Name, fest.Name),
			pkgAudit.FestEventMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: out.ID, EventSlug: out.Slug, Name: out.Name, Status: out.Status},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record event create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create event tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) GetEventBySlug(ctx context.Context, festID, eventSlug string, includeAllowlist bool) (*Event, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin get event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out Event
	err = tx.QueryRow(ctx, `
		SELECT e.id, e.fest_id, e.slug, e.name, e.description, e.venue, e.start_time, e.end_time,
		       e.reg_start, e.reg_end, e.max_capacity, e.waitlist_enabled,
		       e.banner_url, e.banner_key, e.banner_status,
		       e.first_prize, e.second_prize, e.third_prize, e.timeline_public,
		       e.status, e.visibility,
		       e.participation_mode, e.can_form_teams, e.min_team_size, e.max_team_size,
		       e.teams_require_approval, e.allow_multiple_teams, e.created_by,
		       e.cancelled_at, e.cancelled_by::text, e.cancellation_reason, e.completed_at, e.completed_by::text,
		       e.eligibility_rules, e.department_id::text, e.publish_requested_by::text, e.publish_requested_at,
		       e.publish_approved_by::text, e.publish_approved_at, e.publish_rejection_reason,
		       e.created_at, e.updated_at,
		       COALESCE(ep.waitlist_promotion_mode, 'manual'),
		       COALESCE(ep.allow_reregister, TRUE),
		       COALESCE(ep.disband_team_on_cancel, FALSE),
		       COALESCE(ep.updated_at, e.updated_at)
		FROM events e
		LEFT JOIN event_preferences ep ON ep.event_id = e.id
		WHERE e.fest_id = $1 AND e.slug = $2
	`, festID, eventSlug).Scan(
		&out.ID, &out.FestID, &out.Slug, &out.Name, &out.Description, &out.Venue, &out.StartTime, &out.EndTime,
		&out.RegStart, &out.RegEnd, &out.MaxCapacity, &out.WaitlistEnabled,
		&out.BannerURL, &out.BannerKey, &out.BannerStatus,
		&out.FirstPrize, &out.SecondPrize, &out.ThirdPrize, &out.TimelinePublic,
		&out.Status, &out.Visibility,
		&out.ParticipationMode, &out.CanFormTeams, &out.MinTeamSize, &out.MaxTeamSize,
		&out.TeamsRequireApproval, &out.AllowMultipleTeams, &out.CreatedBy,
		&out.CancelledAt, &out.CancelledBy, &out.CancellationReason, &out.CompletedAt, &out.CompletedBy,
		&out.EligibilityRules, &out.DepartmentID, &out.PublishRequestedBy, &out.PublishRequestedAt,
		&out.PublishApprovedBy, &out.PublishApprovedAt, &out.PublishRejectionReason,
		&out.CreatedAt, &out.UpdatedAt,
		&out.Preferences.WaitlistPromotionMode, &out.Preferences.AllowReregister, &out.Preferences.DisbandTeamOnCancel, &out.Preferences.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, fmt.Errorf("get event by slug: %w", err)
	}
	out.Preferences.EventID = out.ID

	if err := hydrateEventTx(ctx, tx, &out, includeAllowlist); err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *Repository) ListEvents(ctx context.Context, festID, statusFilter string, includeAll bool, userID, userEmail string, limit, offset int) ([]Event, error) {
	limit, offset = clampPage(limit, offset)
	var (
		rows pgx.Rows
		err  error
	)
	if includeAll {
		if statusFilter != "" {
			rows, err = r.db.Query(ctx, `
				SELECT e.id, e.fest_id, e.slug, e.name, e.description, e.venue, e.start_time, e.end_time,
				       e.reg_start, e.reg_end, e.max_capacity, e.waitlist_enabled,
				       e.banner_url, e.banner_key, e.banner_status,
				       e.first_prize, e.second_prize, e.third_prize, e.timeline_public,
				       e.status, e.visibility,
				       e.participation_mode, e.can_form_teams, e.min_team_size, e.max_team_size,
				       e.teams_require_approval, e.allow_multiple_teams, e.created_by,
			       e.cancelled_at, e.cancelled_by::text, e.cancellation_reason, e.completed_at, e.completed_by::text,
			       e.eligibility_rules, e.department_id::text, e.publish_requested_by::text, e.publish_requested_at,
			       e.publish_approved_by::text, e.publish_approved_at, e.publish_rejection_reason,
			       e.created_at, e.updated_at,
				       COALESCE(ep.waitlist_promotion_mode, 'manual'),
				       COALESCE(ep.allow_reregister, TRUE),
				       COALESCE(ep.disband_team_on_cancel, FALSE),
				       COALESCE(ep.updated_at, e.updated_at)
				FROM events e
				LEFT JOIN event_preferences ep ON ep.event_id = e.id
				WHERE e.fest_id = $1 AND e.status = $2
				ORDER BY e.start_time ASC, e.created_at ASC
				LIMIT $3 OFFSET $4
			`, festID, statusFilter, limit, offset)
		} else {
			rows, err = r.db.Query(ctx, `
				SELECT e.id, e.fest_id, e.slug, e.name, e.description, e.venue, e.start_time, e.end_time,
				       e.reg_start, e.reg_end, e.max_capacity, e.waitlist_enabled,
				       e.banner_url, e.banner_key, e.banner_status,
				       e.first_prize, e.second_prize, e.third_prize, e.timeline_public,
				       e.status, e.visibility,
				       e.participation_mode, e.can_form_teams, e.min_team_size, e.max_team_size,
				       e.teams_require_approval, e.allow_multiple_teams, e.created_by,
			       e.cancelled_at, e.cancelled_by::text, e.cancellation_reason, e.completed_at, e.completed_by::text,
			       e.eligibility_rules, e.department_id::text, e.publish_requested_by::text, e.publish_requested_at,
			       e.publish_approved_by::text, e.publish_approved_at, e.publish_rejection_reason,
			       e.created_at, e.updated_at,
				       COALESCE(ep.waitlist_promotion_mode, 'manual'),
				       COALESCE(ep.allow_reregister, TRUE),
				       COALESCE(ep.disband_team_on_cancel, FALSE),
				       COALESCE(ep.updated_at, e.updated_at)
				FROM events e
				LEFT JOIN event_preferences ep ON ep.event_id = e.id
				WHERE e.fest_id = $1
				ORDER BY e.start_time ASC, e.created_at ASC
				LIMIT $2 OFFSET $3
			`, festID, limit, offset)
		}
	} else {
		rows, err = r.db.Query(ctx, `
			SELECT e.id, e.fest_id, e.slug, e.name, e.description, e.venue, e.start_time, e.end_time,
			       e.reg_start, e.reg_end, e.max_capacity, e.waitlist_enabled,
			       e.banner_url, e.banner_key, e.banner_status,
			       e.first_prize, e.second_prize, e.third_prize, e.timeline_public,
			       e.status, e.visibility,
			       e.participation_mode, e.can_form_teams, e.min_team_size, e.max_team_size,
			       e.teams_require_approval, e.allow_multiple_teams, e.created_by,
			       e.cancelled_at, e.cancelled_by::text, e.cancellation_reason, e.completed_at, e.completed_by::text,
			       e.eligibility_rules, e.department_id::text, e.publish_requested_by::text, e.publish_requested_at,
			       e.publish_approved_by::text, e.publish_approved_at, e.publish_rejection_reason,
			       e.created_at, e.updated_at,
			       COALESCE(ep.waitlist_promotion_mode, 'manual'),
			       COALESCE(ep.allow_reregister, TRUE),
			       COALESCE(ep.disband_team_on_cancel, FALSE),
			       COALESCE(ep.updated_at, e.updated_at)
			FROM events e
			LEFT JOIN event_preferences ep ON ep.event_id = e.id
			WHERE e.fest_id = $1
			  AND (
			      EXISTS (
			          SELECT 1
			          FROM event_organisers eo
			          JOIN fest_members fm ON fm.id = eo.member_id
			          WHERE eo.event_id = e.id
			            AND fm.fest_id = $1
			            AND fm.user_id = $2::uuid
			      )
			      OR EXISTS (
			          SELECT 1
			          FROM fest_department_members dm
			          JOIN fest_members fm ON fm.id = dm.member_id
			          WHERE dm.department_id = e.department_id
			            AND dm.is_head = TRUE
			            AND e.department_id IS NOT NULL
			            AND fm.fest_id = $1
			            AND fm.user_id = $2::uuid
			      )
			      OR (
			          e.status = 'published'
			          AND (
			              e.visibility = 'public'
			              OR EXISTS (
			                  SELECT 1 FROM event_allowed_users au
			                  WHERE au.event_id = e.id
			                    AND (au.user_id = $2::uuid OR LOWER(au.email) = LOWER($3))
			              )
			              OR EXISTS (
			                  SELECT 1
			                  FROM fest_members fm
			                  JOIN fest_member_groups mg ON mg.member_id = fm.id
			                  JOIN event_allowed_roles ar ON ar.group_id = mg.group_id
			                  WHERE ar.event_id = e.id
			                    AND fm.fest_id = $1
			                    AND fm.user_id = $2::uuid
			              )
			          )
			      )
			  )
			ORDER BY e.start_time ASC, e.created_at ASC
			LIMIT $4 OFFSET $5
		`, festID, userID, strings.ToLower(strings.TrimSpace(userEmail)), limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()

	events := make([]Event, 0)
	for rows.Next() {
		var ev Event
		if err := rows.Scan(
			&ev.ID, &ev.FestID, &ev.Slug, &ev.Name, &ev.Description, &ev.Venue, &ev.StartTime, &ev.EndTime,
			&ev.RegStart, &ev.RegEnd, &ev.MaxCapacity, &ev.WaitlistEnabled,
			&ev.BannerURL, &ev.BannerKey, &ev.BannerStatus,
			&ev.FirstPrize, &ev.SecondPrize, &ev.ThirdPrize, &ev.TimelinePublic,
			&ev.Status, &ev.Visibility,
			&ev.ParticipationMode, &ev.CanFormTeams, &ev.MinTeamSize, &ev.MaxTeamSize,
			&ev.TeamsRequireApproval, &ev.AllowMultipleTeams, &ev.CreatedBy,
			&ev.CancelledAt, &ev.CancelledBy, &ev.CancellationReason, &ev.CompletedAt, &ev.CompletedBy,
			&ev.EligibilityRules, &ev.DepartmentID, &ev.PublishRequestedBy, &ev.PublishRequestedAt,
			&ev.PublishApprovedBy, &ev.PublishApprovedAt, &ev.PublishRejectionReason,
			&ev.CreatedAt, &ev.UpdatedAt,
			&ev.Preferences.WaitlistPromotionMode, &ev.Preferences.AllowReregister, &ev.Preferences.DisbandTeamOnCancel, &ev.Preferences.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		ev.Preferences.EventID = ev.ID
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}
	rows.Close()

	if len(events) == 0 {
		return events, nil
	}

	if err := r.batchHydrateEvents(ctx, events, includeAll); err != nil {
		return nil, err
	}
	return events, nil
}

// batchHydrateEvents loads POCs, sponsors, and optional allowlists for all events in O(1) batched queries
// instead of per-row N+1 queries.
func (r *Repository) batchHydrateEvents(ctx context.Context, events []Event, includeAllowlist bool) error {
	ids := make([]string, len(events))
	byID := make(map[string]*Event, len(events))
	for i := range events {
		events[i].POCs = make([]POC, 0)
		events[i].Sponsors = make([]LinkedSponsor, 0)
		events[i].Links = make([]EventLink, 0)
		events[i].Files = make([]EventFile, 0)
		if includeAllowlist {
			events[i].AllowedUsers = make([]AllowedUser, 0)
			events[i].AllowedRoles = make([]AllowedRole, 0)
		}
		ids[i] = events[i].ID
		byID[events[i].ID] = &events[i]
	}

	// 1. Batched POCs
	pocRows, err := r.db.Query(ctx, `
		SELECT ep.event_id, fm.id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name)
		FROM event_pocs ep
		JOIN fest_members fm ON fm.id = ep.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE ep.event_id = ANY($1::uuid[])
		ORDER BY fm.email ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load event pocs: %w", err)
	}
	for pocRows.Next() {
		var (
			evID string
			p    POC
		)
		if err := pocRows.Scan(&evID, &p.MemberID, &p.UserID, &p.Email, &p.Name); err != nil {
			pocRows.Close()
			return fmt.Errorf("scan batched event poc: %w", err)
		}
		if ev, ok := byID[evID]; ok {
			ev.POCs = append(ev.POCs, p)
		}
	}
	pocRows.Close()
	if err := pocRows.Err(); err != nil {
		return err
	}

	// 2. Batched sponsors
	spRows, err := r.db.Query(ctx, `
		SELECT es.event_id, s.id, s.name, s.title, s.website_url, s.logo_url, s.logo_status, es.sort_order
		FROM event_sponsors es
		JOIN fest_sponsors s ON s.id = es.sponsor_id
		WHERE es.event_id = ANY($1::uuid[])
		ORDER BY es.sort_order ASC, s.sort_order ASC, s.name ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load event sponsors: %w", err)
	}
	for spRows.Next() {
		var (
			evID string
			sp   LinkedSponsor
		)
		if err := spRows.Scan(&evID, &sp.ID, &sp.Name, &sp.Title, &sp.WebsiteURL, &sp.LogoURL, &sp.LogoStatus, &sp.SortOrder); err != nil {
			spRows.Close()
			return fmt.Errorf("scan batched event sponsor: %w", err)
		}
		if ev, ok := byID[evID]; ok {
			ev.Sponsors = append(ev.Sponsors, sp)
		}
	}
	spRows.Close()
	if err := spRows.Err(); err != nil {
		return err
	}

	// 2b. Batched links
	linkRows, err := r.db.Query(ctx, `
		SELECT event_id, id, name, url, sort_order, created_at, updated_at
		FROM event_links
		WHERE event_id = ANY($1::uuid[])
		ORDER BY sort_order ASC, created_at ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load event links: %w", err)
	}
	for linkRows.Next() {
		var l EventLink
		if err := linkRows.Scan(&l.EventID, &l.ID, &l.Name, &l.URL, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt); err != nil {
			linkRows.Close()
			return fmt.Errorf("scan batched event link: %w", err)
		}
		if ev, ok := byID[l.EventID]; ok {
			ev.Links = append(ev.Links, l)
		}
	}
	linkRows.Close()
	if err := linkRows.Err(); err != nil {
		return err
	}

	// 2c. Batched files
	fileRows, err := r.db.Query(ctx, `
		SELECT event_id, id, name, file_url, file_key, content_type, size_bytes, uploaded_by, created_at
		FROM event_files
		WHERE event_id = ANY($1::uuid[])
		ORDER BY created_at ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load event files: %w", err)
	}
	for fileRows.Next() {
		var f EventFile
		if err := fileRows.Scan(&f.EventID, &f.ID, &f.Name, &f.FileURL, &f.FileKey, &f.ContentType, &f.SizeBytes, &f.UploadedBy, &f.CreatedAt); err != nil {
			fileRows.Close()
			return fmt.Errorf("scan batched event file: %w", err)
		}
		if ev, ok := byID[f.EventID]; ok {
			ev.Files = append(ev.Files, f)
		}
	}
	fileRows.Close()
	if err := fileRows.Err(); err != nil {
		return err
	}

	if !includeAllowlist {
		return nil
	}

	// 3. Batched allowed users
	auRows, err := r.db.Query(ctx, `
		SELECT event_id, id, user_id, email
		FROM event_allowed_users
		WHERE event_id = ANY($1::uuid[])
		ORDER BY email ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load event allowed users: %w", err)
	}
	for auRows.Next() {
		var (
			evID string
			au   AllowedUser
		)
		if err := auRows.Scan(&evID, &au.ID, &au.UserID, &au.Email); err != nil {
			auRows.Close()
			return fmt.Errorf("scan batched event allowed user: %w", err)
		}
		au.Pending = au.UserID == nil
		if ev, ok := byID[evID]; ok {
			ev.AllowedUsers = append(ev.AllowedUsers, au)
		}
	}
	auRows.Close()
	if err := auRows.Err(); err != nil {
		return err
	}

	// 4. Batched allowed roles
	arRows, err := r.db.Query(ctx, `
		SELECT ar.event_id, g.id, g.name
		FROM event_allowed_roles ar
		JOIN fest_permission_groups g ON g.id = ar.group_id
		WHERE ar.event_id = ANY($1::uuid[])
		ORDER BY g.name ASC
	`, ids)
	if err != nil {
		return fmt.Errorf("batch load event allowed roles: %w", err)
	}
	for arRows.Next() {
		var (
			evID string
			ar   AllowedRole
		)
		if err := arRows.Scan(&evID, &ar.ID, &ar.Name); err != nil {
			arRows.Close()
			return fmt.Errorf("scan batched event allowed role: %w", err)
		}
		if ev, ok := byID[evID]; ok {
			ev.AllowedRoles = append(ev.AllowedRoles, ar)
		}
	}
	arRows.Close()
	return arRows.Err()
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

func (r *Repository) IsUserAllowedForRestrictedEvent(ctx context.Context, festID, eventID, userID, userEmail string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM event_allowed_users au
			WHERE au.event_id = $1
			  AND (au.user_id = $2::uuid OR LOWER(au.email) = LOWER($3))
		) OR EXISTS (
			SELECT 1
			FROM fest_members fm
			JOIN fest_member_groups mg ON mg.member_id = fm.id
			JOIN event_allowed_roles ar ON ar.group_id = mg.group_id
			WHERE ar.event_id = $1
			  AND fm.fest_id = $4
			  AND fm.user_id = $2::uuid
		)
	`, eventID, userID, strings.ToLower(strings.TrimSpace(userEmail)), festID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check restricted event access: %w", err)
	}
	return ok, nil
}

func (r *Repository) UpdateEvent(
	ctx context.Context,
	fest *fests.Fest,
	ev Event,
	prefs *EventPreferencesRequest,
	hasPOCs bool, pocMemberIDs []string,
	hasSponsors bool, sponsorIDs []string,
	hasAllowedEmails bool, allowedEmails []string,
	hasAllowedRoles bool, allowedRoleIDs []string,
) (*Event, []string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin update event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent fest row FOR SHARE and re-validate event timings against live fest date bounds.
	if err := validateLiveFestBoundsTx(ctx, tx, fest.ID, ev.StartTime, ev.EndTime); err != nil {
		return nil, nil, err
	}

	// Ensure shrinking event timings does not orphan existing timeline items outside [start_time, end_time].
	var outsideTimelineCount int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM event_timeline_items
		WHERE event_id = $1
		  AND (start_time < $2 OR COALESCE(end_time, start_time) > $3)
	`, ev.ID, ev.StartTime, ev.EndTime).Scan(&outsideTimelineCount); err != nil {
		return nil, nil, fmt.Errorf("check timeline bounds on event update: %w", err)
	}
	if outsideTimelineCount > 0 {
		return nil, nil, ErrTimelineOutsideEventTimes
	}

	var out Event
	err = tx.QueryRow(ctx, `
		UPDATE events
		SET slug = $3,
		    name = $4,
		    description = $5,
		    venue = $6,
		    start_time = $7,
		    end_time = $8,
		    reg_start = $9,
		    reg_end = $10,
		    max_capacity = $11,
		    waitlist_enabled = $12,
		    first_prize = $13,
		    second_prize = $14,
		    third_prize = $15,
		    timeline_public = $16,
		    status = $17,
		    visibility = $18,
		    participation_mode = $19,
		    can_form_teams = $20,
		    min_team_size = $21,
		    max_team_size = $22,
		    teams_require_approval = $23,
		    allow_multiple_teams = $24,
		    eligibility_rules = $25,
		    department_id = $26,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND fest_id = $2
		RETURNING id, fest_id, slug, name, description, venue, start_time, end_time,
		          reg_start, reg_end, max_capacity, waitlist_enabled,
		          banner_url, banner_key, banner_status,
		          first_prize, second_prize, third_prize, timeline_public,
		          status, visibility,
		          participation_mode, can_form_teams, min_team_size, max_team_size,
		          teams_require_approval, allow_multiple_teams, created_by,
		          cancelled_at, cancelled_by::text, cancellation_reason, completed_at, completed_by::text,
		          eligibility_rules, department_id::text, publish_requested_by::text, publish_requested_at,
		          publish_approved_by::text, publish_approved_at, publish_rejection_reason,
		          created_at, updated_at
	`,
		ev.ID, fest.ID, ev.Slug, ev.Name, ev.Description, ev.Venue, ev.StartTime, ev.EndTime,
		ev.RegStart, ev.RegEnd, ev.MaxCapacity, ev.WaitlistEnabled,
		ev.FirstPrize, ev.SecondPrize, ev.ThirdPrize, ev.TimelinePublic,
		ev.Status, ev.Visibility, ev.ParticipationMode, ev.CanFormTeams,
		ev.MinTeamSize, ev.MaxTeamSize, ev.TeamsRequireApproval, ev.AllowMultipleTeams, ev.EligibilityRules, ev.DepartmentID,
	).Scan(
		&out.ID, &out.FestID, &out.Slug, &out.Name, &out.Description, &out.Venue, &out.StartTime, &out.EndTime,
		&out.RegStart, &out.RegEnd, &out.MaxCapacity, &out.WaitlistEnabled,
		&out.BannerURL, &out.BannerKey, &out.BannerStatus,
		&out.FirstPrize, &out.SecondPrize, &out.ThirdPrize, &out.TimelinePublic,
		&out.Status, &out.Visibility,
		&out.ParticipationMode, &out.CanFormTeams, &out.MinTeamSize, &out.MaxTeamSize,
		&out.TeamsRequireApproval, &out.AllowMultipleTeams, &out.CreatedBy,
		&out.CancelledAt, &out.CancelledBy, &out.CancellationReason, &out.CompletedAt, &out.CompletedBy,
		&out.EligibilityRules, &out.DepartmentID, &out.PublishRequestedBy, &out.PublishRequestedAt,
		&out.PublishApprovedBy, &out.PublishApprovedAt, &out.PublishRejectionReason,
		&out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrEventNotFound
		}
		return nil, nil, mapPgError(err, "update event")
	}

	if prefs != nil && (prefs.WaitlistPromotionMode != nil || prefs.AllowReregister != nil || prefs.DisbandTeamOnCancel != nil) {
		ep, err := upsertEventPreferencesTx(ctx, tx, out.ID, prefs.WaitlistPromotionMode, prefs.AllowReregister, prefs.DisbandTeamOnCancel)
		if err != nil {
			return nil, nil, err
		}
		out.Preferences = *ep
	} else {
		ep, err := getEventPreferencesTx(ctx, tx, out.ID, out.UpdatedAt)
		if err != nil {
			return nil, nil, err
		}
		out.Preferences = *ep
	}

	if hasPOCs {
		if err := replacePOCsTx(ctx, tx, fest.ID, fest.OwnerID, out.ID, pocMemberIDs); err != nil {
			return nil, nil, err
		}
	}
	if hasSponsors {
		if err := replaceSponsorsTx(ctx, tx, fest.ID, out.ID, sponsorIDs); err != nil {
			return nil, nil, err
		}
	}
	if hasAllowedEmails {
		if err := replaceAllowedUsersTx(ctx, tx, out.ID, allowedEmails); err != nil {
			return nil, nil, err
		}
	}
	if hasAllowedRoles {
		if err := replaceAllowedRolesTx(ctx, tx, fest.ID, out.ID, allowedRoleIDs); err != nil {
			return nil, nil, err
		}
	}

	if err := hydrateEventTx(ctx, tx, &out, true); err != nil {
		return nil, nil, err
	}

	var archivedChannelIDs []string
	if out.Status == StatusArchived {
		archivedChannelIDs, err = archiveEventChatChannelsTx(ctx, tx, fest.ID, out.ID)
		if err != nil {
			return nil, nil, err
		}
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventUpdated,
			pkgAudit.TargetFestEvent,
			out.ID,
			fmt.Sprintf("Updated event %s in fest %s", out.Name, fest.Name),
			pkgAudit.FestEventMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: out.ID, EventSlug: out.Slug, Name: out.Name, Status: out.Status},
		)
		if err != nil {
			return nil, nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, nil, fmt.Errorf("record event update audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit update event tx: %w", err)
	}
	return &out, archivedChannelIDs, nil
}

func (r *Repository) DeleteEvent(ctx context.Context, fest *fests.Fest, ev *Event) ([]string, []string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin delete event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Collect affected users & event chat channels before cascade delete so callers can
	// invalidate chat permission caches and revoke live WebSocket subscriptions.
	var affectedUserIDs []string
	userRows, err := tx.Query(ctx, `
		SELECT DISTINCT uid FROM (
			SELECT user_id::text AS uid FROM event_registrations WHERE event_id = $1 AND user_id IS NOT NULL
			UNION
			SELECT etm.user_id::text AS uid
			FROM event_team_members etm
			JOIN event_teams et ON et.id = etm.team_id
			WHERE et.event_id = $1 AND etm.user_id IS NOT NULL
			UNION
			SELECT fm.user_id::text AS uid
			FROM event_organisers eo
			JOIN fest_members fm ON fm.id = eo.member_id
			WHERE eo.event_id = $1 AND fm.user_id IS NOT NULL
			UNION
			SELECT user_id::text AS uid FROM event_allowed_users WHERE event_id = $1 AND user_id IS NOT NULL
		) sub
		WHERE uid IS NOT NULL AND uid <> ''
	`, ev.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("collect affected users for event delete: %w", err)
	}
	for userRows.Next() {
		var uid string
		if err := userRows.Scan(&uid); err != nil {
			userRows.Close()
			return nil, nil, fmt.Errorf("scan affected user for event delete: %w", err)
		}
		affectedUserIDs = append(affectedUserIDs, uid)
	}
	userRows.Close()
	if err := userRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate affected users for event delete: %w", err)
	}

	var deletedChannelIDs []string
	chRows, err := tx.Query(ctx, `
		SELECT id::text FROM chat_channels WHERE fest_id = $1::uuid AND event_id = $2::uuid
	`, fest.ID, ev.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("collect chat channels for event delete: %w", err)
	}
	for chRows.Next() {
		var chID string
		if err := chRows.Scan(&chID); err != nil {
			chRows.Close()
			return nil, nil, fmt.Errorf("scan chat channel for event delete: %w", err)
		}
		deletedChannelIDs = append(deletedChannelIDs, chID)
	}
	chRows.Close()
	if err := chRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate chat channels for event delete: %w", err)
	}

	var deleteKeys []string
	fileRows, err := tx.Query(ctx, `SELECT file_key FROM event_files WHERE event_id = $1 AND file_key <> ''`, ev.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("collect event file keys for delete: %w", err)
	}
	for fileRows.Next() {
		var k string
		if err := fileRows.Scan(&k); err != nil {
			fileRows.Close()
			return nil, nil, fmt.Errorf("scan event file key for delete: %w", err)
		}
		deleteKeys = append(deleteKeys, k)
	}
	fileRows.Close()
	if err := fileRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate event file keys for delete: %w", err)
	}

	// Collect chat attachment storage keys from event-scoped channels before cascade delete.
	chatKeyRows, err := tx.Query(ctx, `
		SELECT a.storage_key
		FROM chat_message_attachments a
		JOIN chat_messages m ON m.id = a.message_id
		JOIN chat_channels c ON c.id = m.channel_id
		WHERE c.fest_id = $1::uuid AND c.event_id = $2::uuid AND a.storage_key <> ''
	`, fest.ID, ev.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("collect chat attachment keys for event delete: %w", err)
	}
	for chatKeyRows.Next() {
		var k string
		if err := chatKeyRows.Scan(&k); err != nil {
			chatKeyRows.Close()
			return nil, nil, fmt.Errorf("scan chat attachment key for event delete: %w", err)
		}
		deleteKeys = append(deleteKeys, k)
	}
	chatKeyRows.Close()
	if err := chatKeyRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate chat attachment keys for event delete: %w", err)
	}

	// Unlink polymorphic fest_tasks pointing to this event or its timeline items before cascading delete
	// so tasks and their approved budget/P&L history are preserved without dangling references.
	if _, err := tx.Exec(ctx, `
		UPDATE fest_tasks
		SET linked_type = NULL, linked_id = NULL, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid
		  AND (
		      (linked_type = 'event' AND linked_id = $2::uuid)
		      OR (linked_type = 'timeline_item' AND linked_id IN (
		          SELECT id FROM event_timeline_items WHERE event_id = $2::uuid
		      ))
		  )
	`, fest.ID, ev.ID); err != nil {
		return nil, nil, fmt.Errorf("unlink fest tasks on event delete: %w", err)
	}

	// Deactivate linked check-in gates before ON DELETE SET NULL clears event_id so deleted
	// events never leave orphaned active gates behind.
	if _, err := tx.Exec(ctx, `
		UPDATE checkin_gates
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND is_active = TRUE
	`, fest.ID, ev.ID); err != nil {
		return nil, nil, fmt.Errorf("deactivate checkin gates on event delete: %w", err)
	}

	var bannerKey *string
	err = tx.QueryRow(ctx, `DELETE FROM events WHERE id = $1 AND fest_id = $2 RETURNING banner_key`, ev.ID, fest.ID).Scan(&bannerKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrEventNotFound
		}
		return nil, nil, fmt.Errorf("delete event: %w", err)
	}
	if bannerKey != nil && *bannerKey != "" {
		deleteKeys = append(deleteKeys, *bannerKey)
	}

	if r.outboxWriter != nil && len(deleteKeys) > 0 {
		jobID := uuid.NewString()
		if err := r.outboxWriter.EnqueueTx(ctx, tx, jobID, media.QueueName, "media.delete_objects", media.FestLogoJob{
			JobID:      jobID,
			Kind:       media.KindDeleteObjects,
			FestID:     fest.ID,
			DeleteKeys: deleteKeys,
		}); err != nil {
			return nil, nil, fmt.Errorf("enqueue event media cleanup: %w", err)
		}
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventDeleted,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Deleted event %s from fest %s", ev.Name, fest.Name),
			pkgAudit.FestEventMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, Name: ev.Name},
		)
		if err != nil {
			return nil, nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, nil, fmt.Errorf("record event delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit delete event tx: %w", err)
	}
	return affectedUserIDs, deletedChannelIDs, nil
}

func (r *Repository) EnqueueBannerJob(ctx context.Context, fest *fests.Fest, ev *Event, job media.FestLogoJob) error {
	if r.outboxWriter == nil {
		return errors.New("events: outbox writer not configured")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin event banner enqueue tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE events SET banner_status = $2, banner_job_id = $3, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, ev.ID, BannerStatusProcessing, job.JobID); err != nil {
		return fmt.Errorf("mark event banner processing: %w", err)
	}
	if err := r.outboxWriter.EnqueueTx(ctx, tx, job.JobID, media.QueueName, "media.event_banner", job); err != nil {
		return fmt.Errorf("enqueue event banner job: %w", err)
	}
	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventBannerQueued,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Queued banner upload for event %s", ev.Name),
			pkgAudit.FestEventMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, Name: ev.Name, JobID: job.JobID},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return fmt.Errorf("record event banner audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit event banner enqueue tx: %w", err)
	}
	return nil
}

type eventBannerUpdater struct {
	repo *Repository
}

// BannerUpdater returns a media.ImageUpdater for event banners.
func (r *Repository) BannerUpdater() media.ImageUpdater {
	return eventBannerUpdater{repo: r}
}

func (u eventBannerUpdater) MarkImageReady(ctx context.Context, eventID, jobID, bannerURL, bannerKey string) (bool, error) {
	tag, err := u.repo.db.Exec(ctx, `
		UPDATE events
		SET banner_url = $2, banner_key = $3, banner_status = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND (banner_job_id = $5 OR banner_job_id IS NULL)
	`, eventID, bannerURL, bannerKey, BannerStatusReady, jobID)
	if err != nil {
		return false, fmt.Errorf("mark event banner ready: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (u eventBannerUpdater) MarkImageFailed(ctx context.Context, eventID, jobID string) error {
	_, err := u.repo.db.Exec(ctx, `
		UPDATE events
		SET banner_status = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND (banner_job_id = $3 OR banner_job_id IS NULL)
	`, eventID, BannerStatusFailed, jobID)
	if err != nil {
		return fmt.Errorf("mark event banner failed: %w", err)
	}
	return nil
}

// ClaimPendingAllowlist binds lazy email entries (event allowlist, imported teams, team members,
// and solo registrations) to userID on Kael sign-in.
func (r *Repository) ClaimPendingAllowlist(ctx context.Context, userID, email string) (int64, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if userID == "" || email == "" {
		return 0, nil
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin claim pending allowlist tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var total int64
	// Reconcile each table in order inside one transaction (SYS-CRIT-10):
	// 1) Deduplicate multiple unbound rows for the same email (keeping highest-priority / earliest).
	// 2) Bind surviving unbound rows when no bound row already exists for userID.
	// 3) Delete any remaining superseded unbound rows that conflict with an existing bound row.
	steps := []struct {
		count     bool
		emailOnly bool
		query     string
	}{
		{
			count:     false,
			emailOnly: true,
			query: `DELETE FROM event_allowed_users
			        WHERE ctid IN (
			            SELECT ctid FROM (
			                SELECT ctid, ROW_NUMBER() OVER (PARTITION BY event_id, LOWER(email) ORDER BY created_at ASC, id ASC) AS rn
			                FROM event_allowed_users
			                WHERE LOWER(email) = $1 AND user_id IS NULL
			            ) d WHERE d.rn > 1
			        )`,
		},
		{
			count: true,
			query: `UPDATE event_allowed_users a
			        SET user_id = $1
			        WHERE LOWER(a.email) = $2 AND a.user_id IS NULL
			          AND NOT EXISTS (
			              SELECT 1 FROM event_allowed_users a2
			              WHERE a2.event_id = a.event_id AND a2.user_id = $1
			          )`,
		},
		{
			count: false,
			query: `DELETE FROM event_allowed_users a
			        WHERE LOWER(a.email) = $2 AND a.user_id IS NULL
			          AND EXISTS (
			              SELECT 1 FROM event_allowed_users a2
			              WHERE a2.event_id = a.event_id AND a2.user_id = $1
			          )`,
		},
		{
			count: true,
			query: `UPDATE event_teams
			        SET leader_id = $1
			        WHERE LOWER(leader_email) = $2 AND leader_id IS NULL`,
		},
		{
			count:     false,
			emailOnly: true,
			query: `DELETE FROM event_team_members
			        WHERE ctid IN (
			            SELECT ctid FROM (
			                SELECT ctid, ROW_NUMBER() OVER (PARTITION BY team_id, LOWER(email) ORDER BY joined_at ASC, ctid ASC) AS rn
			                FROM event_team_members
			                WHERE LOWER(email) = $1 AND user_id IS NULL
			            ) d WHERE d.rn > 1
			        )`,
		},
		{
			count: true,
			query: `UPDATE event_team_members tm
			        SET user_id = $1
			        WHERE LOWER(tm.email) = $2 AND tm.user_id IS NULL
			          AND NOT EXISTS (
			              SELECT 1 FROM event_team_members tm2
			              WHERE tm2.team_id = tm.team_id AND tm2.user_id = $1
			          )`,
		},
		{
			count: false,
			query: `DELETE FROM event_team_members tm
			        WHERE LOWER(tm.email) = $2 AND tm.user_id IS NULL
			          AND EXISTS (
			              SELECT 1 FROM event_team_members tm2
			              WHERE tm2.team_id = tm.team_id AND tm2.user_id = $1
			          )`,
		},
		{
			count:     false,
			emailOnly: true,
			query: `DELETE FROM event_registrations
			        WHERE ctid IN (
			            SELECT ctid FROM (
			                SELECT ctid, ROW_NUMBER() OVER (
			                    PARTITION BY event_id, LOWER(participant_email)
			                    ORDER BY CASE status
			                        WHEN 'confirmed' THEN 1
			                        WHEN 'waitlisted' THEN 2
			                        WHEN 'pending_approval' THEN 3
			                        ELSE 4
			                    END, created_at ASC, id ASC
			                ) AS rn
			                FROM event_registrations
			                WHERE LOWER(participant_email) = $1
			                  AND user_id IS NULL
			                  AND status IN ('pending_approval', 'confirmed', 'waitlisted')
			            ) d WHERE d.rn > 1
			        )`,
		},
		{
			count: true,
			query: `UPDATE event_registrations r
			        SET user_id = $1
			        WHERE LOWER(r.participant_email) = $2 AND r.user_id IS NULL
			          AND (
			              r.status NOT IN ('pending_approval', 'confirmed', 'waitlisted')
			              OR NOT EXISTS (
			                  SELECT 1 FROM event_registrations r2
			                  WHERE r2.event_id = r.event_id
			                    AND r2.user_id = $1
			                    AND r2.status IN ('pending_approval', 'confirmed', 'waitlisted')
			              )
			          )`,
		},
		{
			count: false,
			query: `DELETE FROM event_registrations r
			        WHERE LOWER(r.participant_email) = $2
			          AND r.user_id IS NULL
			          AND r.status IN ('pending_approval', 'confirmed', 'waitlisted')
			          AND EXISTS (
			              SELECT 1 FROM event_registrations r2
			              WHERE r2.event_id = r.event_id
			                AND r2.user_id = $1
			                AND r2.status IN ('pending_approval', 'confirmed', 'waitlisted')
			          )`,
		},
	}
	for _, step := range steps {
		var (
			tag pgconn.CommandTag
			err error
		)
		if step.emailOnly {
			tag, err = tx.Exec(ctx, step.query, email)
		} else {
			tag, err = tx.Exec(ctx, step.query, userID, email)
		}
		if err != nil {
			return 0, fmt.Errorf("claim pending event email binding: %w", err)
		}
		if step.count {
			total += tag.RowsAffected()
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit claim pending allowlist tx: %w", err)
	}
	return total, nil
}

// --- Internal helpers ---

func replacePOCsTx(ctx context.Context, tx pgx.Tx, festID, ownerID, eventID string, memberIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM event_pocs WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("clear event pocs: %w", err)
	}
	unique := dedupeStrings(memberIDs)
	if len(unique) == 0 {
		return nil
	}
	var validCount int
	err := tx.QueryRow(ctx, `
		SELECT COUNT(DISTINCT fm.id)
		FROM fest_members fm
		LEFT JOIN fest_member_groups mg ON mg.member_id = fm.id
		LEFT JOIN fest_permission_groups g ON g.id = mg.group_id
		WHERE fm.fest_id = $1
		  AND fm.id = ANY($2::uuid[])
		  AND (fm.user_id = $3::uuid OR g.is_organiser = TRUE)
	`, festID, unique, ownerID).Scan(&validCount)
	if err != nil {
		return fmt.Errorf("validate event pocs: %w", err)
	}
	if validCount != len(unique) {
		return ErrInvalidPOC
	}
	for _, mid := range unique {
		if _, err := tx.Exec(ctx, `INSERT INTO event_pocs (event_id, member_id) VALUES ($1, $2)`, eventID, mid); err != nil {
			return fmt.Errorf("insert event poc: %w", err)
		}
	}
	return nil
}

func replaceSponsorsTx(ctx context.Context, tx pgx.Tx, festID, eventID string, sponsorIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM event_sponsors WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("clear event sponsors: %w", err)
	}
	unique := dedupeStrings(sponsorIDs)
	if len(unique) == 0 {
		return nil
	}
	var validCount int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM fest_sponsors WHERE fest_id = $1 AND id = ANY($2::uuid[])
	`, festID, unique).Scan(&validCount); err != nil {
		return fmt.Errorf("validate event sponsors: %w", err)
	}
	if validCount != len(unique) {
		return ErrInvalidSponsor
	}
	for i, sid := range unique {
		if _, err := tx.Exec(ctx, `INSERT INTO event_sponsors (event_id, sponsor_id, sort_order) VALUES ($1, $2, $3)`, eventID, sid, i); err != nil {
			return fmt.Errorf("insert event sponsor: %w", err)
		}
	}
	return nil
}

func replaceAllowedUsersTx(ctx context.Context, tx pgx.Tx, eventID string, emails []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM event_allowed_users WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("clear event allowed users: %w", err)
	}
	cleaned := make([]string, 0, len(emails))
	for _, em := range emails {
		if e := strings.ToLower(strings.TrimSpace(em)); e != "" {
			cleaned = append(cleaned, e)
		}
	}
	unique := dedupeStrings(cleaned)
	if len(unique) == 0 {
		return nil
	}
	userByEmail := make(map[string]string)
	rows, err := tx.Query(ctx, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) = ANY($1::text[])`, unique)
	if err != nil {
		return fmt.Errorf("lookup allowed users: %w", err)
	}
	for rows.Next() {
		var uid, em string
		if err := rows.Scan(&uid, &em); err != nil {
			rows.Close()
			return fmt.Errorf("scan allowed user: %w", err)
		}
		userByEmail[em] = uid
	}
	rows.Close()

	for _, em := range unique {
		var uid *string
		if id, ok := userByEmail[em]; ok {
			idCopy := id
			uid = &idCopy
		}
		if _, err := tx.Exec(ctx, `INSERT INTO event_allowed_users (event_id, user_id, email) VALUES ($1, $2, $3)`, eventID, uid, em); err != nil {
			return fmt.Errorf("insert event allowed user: %w", err)
		}
	}
	return nil
}

func replaceAllowedRolesTx(ctx context.Context, tx pgx.Tx, festID, eventID string, roleIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM event_allowed_roles WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("clear event allowed roles: %w", err)
	}
	unique := dedupeStrings(roleIDs)
	if len(unique) == 0 {
		return nil
	}
	var validCount int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM fest_permission_groups WHERE fest_id = $1 AND id = ANY($2::uuid[])
	`, festID, unique).Scan(&validCount); err != nil {
		return fmt.Errorf("validate event allowed roles: %w", err)
	}
	if validCount != len(unique) {
		return ErrInvalidAllowedRole
	}
	for _, gid := range unique {
		if _, err := tx.Exec(ctx, `INSERT INTO event_allowed_roles (event_id, group_id) VALUES ($1, $2)`, eventID, gid); err != nil {
			return fmt.Errorf("insert event allowed role: %w", err)
		}
	}
	return nil
}

func hydrateEventTx(ctx context.Context, tx pgx.Tx, ev *Event, includeAllowlist bool) error {
	// POCs
	pocRows, err := tx.Query(ctx, `
		SELECT fm.id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name)
		FROM event_pocs ep
		JOIN fest_members fm ON fm.id = ep.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE ep.event_id = $1
		ORDER BY fm.email ASC
	`, ev.ID)
	if err != nil {
		return fmt.Errorf("load event pocs: %w", err)
	}
	ev.POCs = make([]POC, 0)
	for pocRows.Next() {
		var p POC
		if err := pocRows.Scan(&p.MemberID, &p.UserID, &p.Email, &p.Name); err != nil {
			pocRows.Close()
			return fmt.Errorf("scan event poc: %w", err)
		}
		ev.POCs = append(ev.POCs, p)
	}
	pocRows.Close()
	if err := pocRows.Err(); err != nil {
		return err
	}

	// Linked sponsors
	spRows, err := tx.Query(ctx, `
		SELECT s.id, s.name, s.title, s.website_url, s.logo_url, s.logo_status, es.sort_order
		FROM event_sponsors es
		JOIN fest_sponsors s ON s.id = es.sponsor_id
		WHERE es.event_id = $1
		ORDER BY es.sort_order ASC, s.sort_order ASC, s.name ASC
	`, ev.ID)
	if err != nil {
		return fmt.Errorf("load event sponsors: %w", err)
	}
	ev.Sponsors = make([]LinkedSponsor, 0)
	for spRows.Next() {
		var sp LinkedSponsor
		if err := spRows.Scan(&sp.ID, &sp.Name, &sp.Title, &sp.WebsiteURL, &sp.LogoURL, &sp.LogoStatus, &sp.SortOrder); err != nil {
			spRows.Close()
			return fmt.Errorf("scan event sponsor: %w", err)
		}
		ev.Sponsors = append(ev.Sponsors, sp)
	}
	spRows.Close()
	if err := spRows.Err(); err != nil {
		return err
	}

	// Links
	linkRows, err := tx.Query(ctx, `
		SELECT id, event_id, name, url, sort_order, created_at, updated_at
		FROM event_links
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, ev.ID)
	if err != nil {
		return fmt.Errorf("load event links: %w", err)
	}
	ev.Links = make([]EventLink, 0)
	for linkRows.Next() {
		var l EventLink
		if err := linkRows.Scan(&l.ID, &l.EventID, &l.Name, &l.URL, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt); err != nil {
			linkRows.Close()
			return fmt.Errorf("scan event link: %w", err)
		}
		ev.Links = append(ev.Links, l)
	}
	linkRows.Close()
	if err := linkRows.Err(); err != nil {
		return err
	}

	// Files
	fileRows, err := tx.Query(ctx, `
		SELECT id, event_id, name, file_url, file_key, content_type, size_bytes, uploaded_by, created_at
		FROM event_files
		WHERE event_id = $1
		ORDER BY created_at ASC
	`, ev.ID)
	if err != nil {
		return fmt.Errorf("load event files: %w", err)
	}
	ev.Files = make([]EventFile, 0)
	for fileRows.Next() {
		var f EventFile
		if err := fileRows.Scan(&f.ID, &f.EventID, &f.Name, &f.FileURL, &f.FileKey, &f.ContentType, &f.SizeBytes, &f.UploadedBy, &f.CreatedAt); err != nil {
			fileRows.Close()
			return fmt.Errorf("scan event file: %w", err)
		}
		ev.Files = append(ev.Files, f)
	}
	fileRows.Close()
	if err := fileRows.Err(); err != nil {
		return err
	}

	if !includeAllowlist {
		return nil
	}

	// Allowed users
	auRows, err := tx.Query(ctx, `
		SELECT id, user_id, email FROM event_allowed_users WHERE event_id = $1 ORDER BY email ASC
	`, ev.ID)
	if err != nil {
		return fmt.Errorf("load event allowed users: %w", err)
	}
	ev.AllowedUsers = make([]AllowedUser, 0)
	for auRows.Next() {
		var au AllowedUser
		if err := auRows.Scan(&au.ID, &au.UserID, &au.Email); err != nil {
			auRows.Close()
			return fmt.Errorf("scan event allowed user: %w", err)
		}
		au.Pending = au.UserID == nil
		ev.AllowedUsers = append(ev.AllowedUsers, au)
	}
	auRows.Close()
	if err := auRows.Err(); err != nil {
		return err
	}

	// Allowed roles
	arRows, err := tx.Query(ctx, `
		SELECT g.id, g.name
		FROM event_allowed_roles ar
		JOIN fest_permission_groups g ON g.id = ar.group_id
		WHERE ar.event_id = $1
		ORDER BY g.name ASC
	`, ev.ID)
	if err != nil {
		return fmt.Errorf("load event allowed roles: %w", err)
	}
	ev.AllowedRoles = make([]AllowedRole, 0)
	for arRows.Next() {
		var ar AllowedRole
		if err := arRows.Scan(&ar.ID, &ar.Name); err != nil {
			arRows.Close()
			return fmt.Errorf("scan event allowed role: %w", err)
		}
		ev.AllowedRoles = append(ev.AllowedRoles, ar)
	}
	arRows.Close()
	return arRows.Err()
}

// HasEventsOutsideBoundsTx reports whether any events in festID fall outside [start, end].
// Wired into fests.Repository via WithEventBoundsChecker so fests never queries events directly.
func (r *Repository) HasEventsOutsideBoundsTx(ctx context.Context, tx pgx.Tx, festID string, start, end *time.Time) (bool, error) {
	var count int
	err := tx.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM events
		WHERE fest_id = $1
		  AND (
		      ($2::timestamptz IS NOT NULL AND start_time < $2::timestamptz)
		   OR ($3::timestamptz IS NOT NULL AND end_time > $3::timestamptz)
		  )
	`, festID, start, end).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// CollectFestBannerKeysTx returns all R2 banner and file keys for events belonging to festID.
// Wired into fests.Repository via WithExtraMediaKeysCollector so fests never queries events directly.
func (r *Repository) CollectFestBannerKeysTx(ctx context.Context, tx pgx.Tx, festID string) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT banner_key FROM events WHERE fest_id = $1 AND banner_key IS NOT NULL
		UNION ALL
		SELECT ef.file_key FROM event_files ef JOIN events e ON e.id = ef.event_id WHERE e.fest_id = $1 AND ef.file_key <> ''
	`, festID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		if k != "" {
			keys = append(keys, k)
		}
	}
	return keys, rows.Err()
}

func validateLiveFestBoundsTx(ctx context.Context, tx pgx.Tx, festID string, start, end time.Time) error {
	var festStart, festEnd *time.Time
	if err := tx.QueryRow(ctx, `SELECT start_date, end_date FROM fests WHERE id = $1 FOR SHARE`, festID).Scan(&festStart, &festEnd); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fests.ErrFestNotFound
		}
		return fmt.Errorf("lock fest for event bounds: %w", err)
	}
	if festStart != nil && start.Before(*festStart) {
		return ErrOutsideFestDates
	}
	if festEnd != nil && end.After(*festEnd) {
		return ErrOutsideFestDates
	}
	return nil
}

func mapPgError(err error, op string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "uq_events_fest_slug":
			return ErrEventSlugTaken
		case "uq_event_teams_event_name":
			return ErrTeamNameTaken
		case "uq_event_teams_event_join_code":
			return ErrInvalidJoinCode
		case "uq_event_reg_active_user", "uq_event_reg_active_team":
			return ErrAlreadyRegistered
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// ValidateEventTeamConfigChange blocks participation_mode changes when active registrations exist
// and blocks min/max team size tightening that would invalidate existing actively registered teams.
func (r *Repository) ValidateEventTeamConfigChange(ctx context.Context, eventID, oldMode, newMode string, newMin, newMax int) error {
	if oldMode != newMode {
		var hasActive bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM event_registrations
				WHERE event_id = $1::uuid AND status IN ('pending_approval', 'confirmed', 'waitlisted')
			)
		`, eventID).Scan(&hasActive); err != nil {
			return fmt.Errorf("check active registrations for mode change: %w", err)
		}
		if hasActive {
			return ErrTeamSizeOutOfBounds
		}
	}
	if newMode == ParticipationTeam {
		var hasViolating bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM event_registrations r
				WHERE r.event_id = $1::uuid
				  AND r.team_id IS NOT NULL
				  AND r.status IN ('pending_approval', 'confirmed', 'waitlisted')
				  AND (
				      (SELECT COUNT(*) FROM event_team_members tm WHERE tm.team_id = r.team_id) < $2
				      OR (SELECT COUNT(*) FROM event_team_members tm WHERE tm.team_id = r.team_id) > $3
				  )
			)
		`, eventID, newMin, newMax).Scan(&hasViolating); err != nil {
			return fmt.Errorf("check team sizes against updated bounds: %w", err)
		}
		if hasViolating {
			return ErrTeamSizeOutOfBounds
		}
	}
	return nil
}
