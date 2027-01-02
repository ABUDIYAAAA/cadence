package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// --- Event Preferences Repository ---

func upsertEventPreferencesTx(
	ctx context.Context,
	tx pgx.Tx,
	eventID string,
	waitlistMode *string,
	allowReregister, disbandOnCancel *bool,
) (*EventPreferences, error) {
	var ep EventPreferences
	err := tx.QueryRow(ctx, `
		INSERT INTO event_preferences (event_id, waitlist_promotion_mode, allow_reregister, disband_team_on_cancel)
		VALUES ($1, COALESCE($2, 'manual'), COALESCE($3, TRUE), COALESCE($4, FALSE))
		ON CONFLICT (event_id) DO UPDATE
		SET waitlist_promotion_mode = COALESCE($2, event_preferences.waitlist_promotion_mode),
		    allow_reregister = COALESCE($3, event_preferences.allow_reregister),
		    disband_team_on_cancel = COALESCE($4, event_preferences.disband_team_on_cancel),
		    updated_at = CURRENT_TIMESTAMP
		RETURNING event_id, waitlist_promotion_mode, allow_reregister, disband_team_on_cancel, updated_at
	`, eventID, waitlistMode, allowReregister, disbandOnCancel).Scan(
		&ep.EventID, &ep.WaitlistPromotionMode, &ep.AllowReregister, &ep.DisbandTeamOnCancel, &ep.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("upsert event preferences: %w", err)
	}
	return &ep, nil
}

func getEventPreferencesTx(ctx context.Context, tx pgx.Tx, eventID string, fallbackUpdated time.Time) (*EventPreferences, error) {
	var ep EventPreferences
	err := tx.QueryRow(ctx, `
		SELECT event_id, waitlist_promotion_mode, allow_reregister, disband_team_on_cancel, updated_at
		FROM event_preferences
		WHERE event_id = $1
	`, eventID).Scan(&ep.EventID, &ep.WaitlistPromotionMode, &ep.AllowReregister, &ep.DisbandTeamOnCancel, &ep.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &EventPreferences{
				EventID:               eventID,
				WaitlistPromotionMode: WaitlistPromoteManual,
				AllowReregister:       true,
				DisbandTeamOnCancel:   false,
				UpdatedAt:             fallbackUpdated,
			}, nil
		}
		return nil, fmt.Errorf("get event preferences: %w", err)
	}
	return &ep, nil
}

func (r *Repository) UpdateEventPreferences(ctx context.Context, fest *fests.Fest, ev *Event, req EventPreferencesRequest) (*EventPreferences, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update event preferences tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent event row so preference updates serialize cleanly with registrations/cancellations.
	if _, err := tx.Exec(ctx, `SELECT id FROM events WHERE id = $1 FOR UPDATE`, ev.ID); err != nil {
		return nil, fmt.Errorf("lock event for preferences update: %w", err)
	}

	ep, err := upsertEventPreferencesTx(ctx, tx, ev.ID, req.WaitlistPromotionMode, req.AllowReregister, req.DisbandTeamOnCancel)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventPrefsUpdated,
			pkgAudit.TargetFestEventPrefs,
			ev.ID,
			fmt.Sprintf("Updated preferences for event %s", ev.Name),
			pkgAudit.FestEventPreferencesMetadata{
				FestID:                fest.ID,
				Slug:                  fest.Slug,
				EventID:               ev.ID,
				EventSlug:             ev.Slug,
				WaitlistPromotionMode: ep.WaitlistPromotionMode,
				AllowReregister:       ep.AllowReregister,
				DisbandTeamOnCancel:   ep.DisbandTeamOnCancel,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record event prefs audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update event preferences tx: %w", err)
	}
	return ep, nil
}

// lockEventForWriteTx locks the events row FOR UPDATE and returns fresh, authoritative
// event & preference fields so write decisions never rely on stale pre-transaction reads.
func lockEventForWriteTx(ctx context.Context, tx pgx.Tx, base *Event) (*Event, error) {
	live := *base
	err := tx.QueryRow(ctx, `
		SELECT e.status, e.start_time, e.end_time, e.reg_start, e.reg_end,
		       e.max_capacity, e.waitlist_enabled, e.participation_mode,
		       e.can_form_teams, e.min_team_size, e.max_team_size,
		       e.teams_require_approval, e.allow_multiple_teams,
		       COALESCE(ep.waitlist_promotion_mode, 'manual'),
		       COALESCE(ep.allow_reregister, TRUE),
		       COALESCE(ep.disband_team_on_cancel, FALSE)
		FROM events e
		LEFT JOIN event_preferences ep ON ep.event_id = e.id
		WHERE e.id = $1
		FOR UPDATE OF e
	`, base.ID).Scan(
		&live.Status, &live.StartTime, &live.EndTime, &live.RegStart, &live.RegEnd,
		&live.MaxCapacity, &live.WaitlistEnabled, &live.ParticipationMode,
		&live.CanFormTeams, &live.MinTeamSize, &live.MaxTeamSize,
		&live.TeamsRequireApproval, &live.AllowMultipleTeams,
		&live.Preferences.WaitlistPromotionMode, &live.Preferences.AllowReregister, &live.Preferences.DisbandTeamOnCancel,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, fmt.Errorf("lock event for write: %w", err)
	}
	return &live, nil
}

// --- Registrations Repository ---

func (r *Repository) RegisterSolo(ctx context.Context, fest *fests.Fest, ev *Event, userID string) (*Registration, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin solo register tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock event row and reload authoritative capacity/window/preferences inside the tx.
	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, err
	}
	if liveEv.ParticipationMode != ParticipationSolo {
		return nil, ErrSoloEventOnly
	}
	if err := checkRegistrationOpen(liveEv, time.Now().UTC()); err != nil {
		return nil, err
	}

	if !liveEv.Preferences.AllowReregister {
		var priorCancelled bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM event_registrations
				WHERE event_id = $1 AND user_id = $2 AND status = 'cancelled'
			)
		`, liveEv.ID, userID).Scan(&priorCancelled); err != nil {
			return nil, fmt.Errorf("check prior solo cancellation: %w", err)
		}
		if priorCancelled {
			return nil, ErrReregisterNotAllowed
		}
	}

	status, err := claimCapacitySlotTx(ctx, tx, liveEv)
	if err != nil {
		return nil, err
	}

	var regID string
	err = tx.QueryRow(ctx, `
		INSERT INTO event_registrations (event_id, user_id, registered_by, status)
		VALUES ($1, $2, $2, $3)
		RETURNING id
	`, ev.ID, userID, status).Scan(&regID)
	if err != nil {
		return nil, mapPgError(err, "insert solo registration")
	}

	reg, err := loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegCreated,
			pkgAudit.TargetFestRegistration,
			reg.ID,
			fmt.Sprintf("Registered for event %s (%s)", ev.Name, reg.Status),
			pkgAudit.FestRegistrationMetadata{
				FestID:         fest.ID,
				Slug:           fest.Slug,
				EventID:        ev.ID,
				EventSlug:      ev.Slug,
				RegistrationID: reg.ID,
				UserID:         userID,
				Status:         reg.Status,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record solo registration audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit solo register tx: %w", err)
	}
	return reg, nil
}

func (r *Repository) RegisterTeam(ctx context.Context, fest *fests.Fest, ev *Event, teamID, leaderID string) (*Registration, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin team register tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: events -> event_teams -> event_registrations
	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, err
	}
	if liveEv.ParticipationMode != ParticipationTeam {
		return nil, ErrTeamEventOnly
	}
	if err := checkRegistrationOpen(liveEv, time.Now().UTC()); err != nil {
		return nil, err
	}

	var (
		teamLeaderID string
		teamName     string
	)
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(leader_id::text, ''), name
		FROM event_teams
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, teamID, liveEv.ID).Scan(&teamLeaderID, &teamName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, fmt.Errorf("lock team for register: %w", err)
	}
	if teamLeaderID != leaderID {
		return nil, ErrOnlyLeaderOrOrganiser
	}

	var memberCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, teamID).Scan(&memberCount); err != nil {
		return nil, fmt.Errorf("count team members for register: %w", err)
	}
	if memberCount < liveEv.MinTeamSize || memberCount > liveEv.MaxTeamSize {
		return nil, ErrTeamSizeOutOfBounds
	}

	if !liveEv.Preferences.AllowReregister {
		var priorCancelled bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM event_registrations
				WHERE event_id = $1 AND team_id = $2 AND status = 'cancelled'
			)
		`, liveEv.ID, teamID).Scan(&priorCancelled); err != nil {
			return nil, fmt.Errorf("check prior team cancellation: %w", err)
		}
		if priorCancelled {
			return nil, ErrReregisterNotAllowed
		}
	}

	var status string
	if liveEv.TeamsRequireApproval {
		// Pending approval does NOT consume capacity yet; slot is claimed on organiser approval.
		status = RegStatusPendingApproval
	} else {
		status, err = claimCapacitySlotTx(ctx, tx, liveEv)
		if err != nil {
			return nil, err
		}
	}

	var regID string
	err = tx.QueryRow(ctx, `
		INSERT INTO event_registrations (event_id, team_id, team_name_snapshot, registered_by, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id
	`, ev.ID, teamID, teamName, leaderID, status).Scan(&regID)
	if err != nil {
		return nil, mapPgError(err, "insert team registration")
	}

	reg, err := loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegCreated,
			pkgAudit.TargetFestRegistration,
			reg.ID,
			fmt.Sprintf("Submitted team registration for event %s (%s)", ev.Name, reg.Status),
			pkgAudit.FestRegistrationMetadata{
				FestID:         fest.ID,
				Slug:           fest.Slug,
				EventID:        ev.ID,
				EventSlug:      ev.Slug,
				RegistrationID: reg.ID,
				TeamID:         teamID,
				Status:         reg.Status,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record team registration audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit team register tx: %w", err)
	}
	return reg, nil
}

func (r *Repository) ListRegistrations(ctx context.Context, eventID, statusFilter, onlyUserID string, limit, offset int) ([]Registration, error) {
	limit, offset = clampPage(limit, offset)
	var (
		rows pgx.Rows
		err  error
	)
	const baseSelect = `
		SELECT er.id, er.event_id, er.user_id, COALESCE(u.email, er.participant_email), COALESCE(u.name, er.participant_name), er.team_id, COALESCE(t.name, er.team_name_snapshot),
		       er.registered_by, er.status, er.rejection_reason,
		       er.reviewed_by, er.reviewed_at, er.cancelled_at, er.cancelled_by,
		       er.promoted_at, er.attended, er.attended_at, er.created_at, er.updated_at
		FROM event_registrations er
		LEFT JOIN users u ON u.id = er.user_id
		LEFT JOIN event_teams t ON t.id = er.team_id
	`
	if onlyUserID != "" {
		rows, err = r.db.Query(ctx, baseSelect+`
			WHERE er.event_id = $1
			  AND (
			      er.user_id = $2::uuid
			      OR er.registered_by = $2::uuid
			      OR EXISTS (
			          SELECT 1 FROM event_team_members tm
			          WHERE tm.team_id = er.team_id AND tm.user_id = $2::uuid
			      )
			  )
			ORDER BY er.created_at DESC
			LIMIT $3 OFFSET $4
		`, eventID, onlyUserID, limit, offset)
	} else if statusFilter != "" {
		rows, err = r.db.Query(ctx, baseSelect+`
			WHERE er.event_id = $1 AND er.status = $2
			ORDER BY er.created_at ASC
			LIMIT $3 OFFSET $4
		`, eventID, statusFilter, limit, offset)
	} else {
		rows, err = r.db.Query(ctx, baseSelect+`
			WHERE er.event_id = $1
			ORDER BY er.created_at ASC
			LIMIT $2 OFFSET $3
		`, eventID, limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("list registrations: %w", err)
	}
	defer rows.Close()

	out := make([]Registration, 0)
	for rows.Next() {
		var reg Registration
		if err := rows.Scan(
			&reg.ID, &reg.EventID, &reg.UserID, &reg.UserEmail, &reg.UserName, &reg.TeamID, &reg.TeamName,
			&reg.RegisteredBy, &reg.Status, &reg.RejectionReason,
			&reg.ReviewedBy, &reg.ReviewedAt, &reg.CancelledAt, &reg.CancelledBy,
			&reg.PromotedAt, &reg.Attended, &reg.AttendedAt, &reg.CreatedAt, &reg.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan registration: %w", err)
		}
		out = append(out, reg)
	}
	return out, rows.Err()
}

func (r *Repository) CancelRegistration(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	regID, callerID string,
	isOrganiser bool,
) (cancelled *Registration, autoPromoted *Registration, teamDisbanded bool, err error) {
	cancelled, autoPromoted, teamDisbanded, _, err = r.cancelRegistrationWithAffected(ctx, fest, ev, regID, callerID, isOrganiser)
	return cancelled, autoPromoted, teamDisbanded, err
}

func (r *Repository) cancelRegistrationWithAffected(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	regID, callerID string,
	isOrganiser bool,
) (cancelled *Registration, autoPromoted *Registration, teamDisbanded bool, affectedUserIDs []string, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, false, nil, fmt.Errorf("begin cancel registration tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: events -> event_teams -> event_registrations
	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, nil, false, nil, err
	}

	// Pre-read team_id (without locking) so if it's a team registration we lock event_teams BEFORE event_registrations.
	var maybeTeamID *string
	if err := tx.QueryRow(ctx, `SELECT team_id FROM event_registrations WHERE id = $1 AND event_id = $2`, regID, liveEv.ID).Scan(&maybeTeamID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, false, nil, ErrRegistrationNotFound
		}
		return nil, nil, false, nil, fmt.Errorf("lookup registration team: %w", err)
	}
	if maybeTeamID != nil {
		if _, err := tx.Exec(ctx, `SELECT id FROM event_teams WHERE id = $1 FOR UPDATE`, *maybeTeamID); err != nil {
			return nil, nil, false, nil, fmt.Errorf("lock team for cancel: %w", err)
		}
		// Capture team member user IDs BEFORE cancelRegistrationTx may delete event_teams (ON DELETE SET NULL clears team_id).
		mRows, mErr := tx.Query(ctx, `SELECT user_id FROM event_team_members WHERE team_id = $1 AND user_id IS NOT NULL`, *maybeTeamID)
		if mErr == nil {
			for mRows.Next() {
				var uid string
				if mRows.Scan(&uid) == nil && uid != "" {
					affectedUserIDs = append(affectedUserIDs, uid)
				}
			}
			mRows.Close()
		}
	}

	cancelled, autoPromoted, teamDisbanded, err = r.cancelRegistrationTx(ctx, tx, fest, liveEv, regID, callerID, isOrganiser, false)
	if err != nil {
		return nil, nil, false, nil, err
	}
	if len(affectedUserIDs) == 0 && cancelled != nil && cancelled.UserID != nil && *cancelled.UserID != "" {
		affectedUserIDs = append(affectedUserIDs, *cancelled.UserID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, false, nil, fmt.Errorf("commit cancel registration tx: %w", err)
	}
	return cancelled, autoPromoted, teamDisbanded, affectedUserIDs, nil
}

// cancelRegistrationTx executes cancellation + optional team disband + auto_fifo promotion inside an active tx
// (caller must already hold FOR UPDATE lock on events).
func (r *Repository) cancelRegistrationTx(
	ctx context.Context,
	tx pgx.Tx,
	fest *fests.Fest,
	ev *Event,
	regID, callerID string,
	isOrganiser bool,
	skipTeamDisband bool,
) (cancelled *Registration, autoPromoted *Registration, teamDisbanded bool, err error) {
	var (
		userID       *string
		teamID       *string
		registeredBy string
		prevStatus   string
	)
	err = tx.QueryRow(ctx, `
		SELECT user_id, team_id, registered_by, status
		FROM event_registrations
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, regID, ev.ID).Scan(&userID, &teamID, &registeredBy, &prevStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, false, ErrRegistrationNotFound
		}
		return nil, nil, false, fmt.Errorf("lock registration for cancel: %w", err)
	}

	if prevStatus == RegStatusCancelled || prevStatus == RegStatusRejected || prevStatus == RegStatusNoShow {
		return nil, nil, false, ErrCannotCancelStatus
	}

	// Authorization: solo owner, current team leader, or organiser with fest.registrations.manage.
	if !isOrganiser {
		if userID == nil && teamID == nil {
			return nil, nil, false, ErrForbidden
		}
		if userID != nil && *userID != callerID {
			return nil, nil, false, ErrForbidden
		}
		if teamID != nil {
			var leaderID *string
			if err := tx.QueryRow(ctx, `SELECT leader_id FROM event_teams WHERE id = $1`, *teamID).Scan(&leaderID); err != nil {
				return nil, nil, false, fmt.Errorf("lookup team leader for cancel: %w", err)
			}
			if leaderID == nil || *leaderID != callerID {
				return nil, nil, false, ErrOnlyLeaderOrOrganiser
			}
		}
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE event_registrations
		SET status = $2, cancelled_at = $3, cancelled_by = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`, regID, RegStatusCancelled, now, callerID); err != nil {
		return nil, nil, false, fmt.Errorf("mark registration cancelled: %w", err)
	}

	// Remove any unlocked judging panel entries for the cancelled registrant/team inside the same
	// transaction while preserving locked entries and their historical scorecards.
	if teamID != nil && *teamID != "" {
		if _, err := tx.Exec(ctx, `
			DELETE FROM judging_panel_entries
			WHERE event_id = $1::uuid AND team_id = $2::uuid AND scores_locked = FALSE
		`, ev.ID, *teamID); err != nil {
			return nil, nil, false, fmt.Errorf("remove unlocked judging entries for cancelled team: %w", err)
		}
	} else if userID != nil && *userID != "" {
		if _, err := tx.Exec(ctx, `
			DELETE FROM judging_panel_entries
			WHERE event_id = $1::uuid AND user_id = $2::uuid AND scores_locked = FALSE
		`, ev.ID, *userID); err != nil {
			return nil, nil, false, fmt.Errorf("remove unlocked judging entries for cancelled user: %w", err)
		}
	}

	// Handle team disband per event_preferences.disband_team_on_cancel.
	// ON DELETE SET NULL preserves the cancelled registration row and team_name_snapshot!
	if teamID != nil && !skipTeamDisband && ev.Preferences.DisbandTeamOnCancel {
		if _, err := tx.Exec(ctx, `DELETE FROM event_teams WHERE id = $1`, *teamID); err != nil {
			return nil, nil, false, fmt.Errorf("disband team on cancel: %w", err)
		}
		teamDisbanded = true
	}

	cancelled, err = loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, nil, false, err
	}

	if r.auditor != nil {
		meta := pkgAudit.FestRegistrationMetadata{
			FestID:         fest.ID,
			Slug:           fest.Slug,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			RegistrationID: cancelled.ID,
			Status:         RegStatusCancelled,
		}
		if teamID != nil {
			meta.TeamID = *teamID
		}
		if userID != nil {
			meta.UserID = *userID
		}
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegCancelled,
			pkgAudit.TargetFestRegistration,
			cancelled.ID,
			fmt.Sprintf("Cancelled registration for event %s", ev.Name),
			meta,
		)
		if err != nil {
			return nil, nil, false, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, nil, false, fmt.Errorf("record cancel registration audit: %w", err)
		}
	}

	// Auto-FIFO waitlist promotion if a confirmed slot was freed and event preference is auto_fifo.
	if prevStatus == RegStatusConfirmed && ev.Preferences.WaitlistPromotionMode == WaitlistPromoteAutoFIFO {
		var nextID string
		err := tx.QueryRow(ctx, `
			SELECT id FROM event_registrations
			WHERE event_id = $1 AND status = $2
			ORDER BY created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		`, ev.ID, RegStatusWaitlisted).Scan(&nextID)
		if err == nil {
			if _, err := tx.Exec(ctx, `
				UPDATE event_registrations
				SET status = $2, promoted_at = $3, updated_at = CURRENT_TIMESTAMP
				WHERE id = $1
			`, nextID, RegStatusConfirmed, now); err != nil {
				return nil, nil, false, fmt.Errorf("auto-promote waitlisted registration: %w", err)
			}
			promoted, err := loadRegistrationTx(ctx, tx, nextID)
			if err != nil {
				return nil, nil, false, err
			}
			autoPromoted = promoted

			if r.auditor != nil {
				pmeta := pkgAudit.FestRegistrationMetadata{
					FestID:         fest.ID,
					Slug:           fest.Slug,
					EventID:        ev.ID,
					EventSlug:      ev.Slug,
					RegistrationID: promoted.ID,
					Status:         RegStatusConfirmed,
					AutoPromoted:   true,
				}
				if promoted.TeamID != nil {
					pmeta.TeamID = *promoted.TeamID
				}
				if promoted.UserID != nil {
					pmeta.UserID = *promoted.UserID
				}
				pev, err := pkgAudit.NewEvent(
					pkgAudit.ActionFestRegPromoted,
					pkgAudit.TargetFestRegistration,
					promoted.ID,
					fmt.Sprintf("Auto-promoted waitlisted registration for event %s", ev.Name),
					pmeta,
				)
				if err != nil {
					return nil, nil, false, err
				}
				if err := r.auditor.RecordTx(ctx, tx, pev); err != nil {
					return nil, nil, false, fmt.Errorf("record auto-promote audit: %w", err)
				}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, false, fmt.Errorf("find next waitlisted registration: %w", err)
		}
	}

	return cancelled, autoPromoted, teamDisbanded, nil
}

func (r *Repository) PromoteRegistration(ctx context.Context, fest *fests.Fest, ev *Event, regID string) (*Registration, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin promote registration tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, err
	}

	var status string
	var teamID *string
	err = tx.QueryRow(ctx, `
		SELECT status, team_id FROM event_registrations
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, regID, liveEv.ID).Scan(&status, &teamID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, fmt.Errorf("lock registration for promote: %w", err)
	}
	if status != RegStatusWaitlisted {
		return nil, ErrNotWaitlisted
	}

	if teamID != nil && *teamID != "" && liveEv.ParticipationMode == ParticipationTeam {
		var memberCount int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, *teamID).Scan(&memberCount); err != nil {
			return nil, fmt.Errorf("count team members for promote: %w", err)
		}
		if memberCount < liveEv.MinTeamSize || memberCount > liveEv.MaxTeamSize {
			return nil, ErrTeamSizeOutOfBounds
		}
	}

	if liveEv.MaxCapacity != nil {
		var confirmed int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_registrations WHERE event_id = $1 AND status = $2`, liveEv.ID, RegStatusConfirmed).Scan(&confirmed); err != nil {
			return nil, fmt.Errorf("count confirmed registrations: %w", err)
		}
		if confirmed >= *liveEv.MaxCapacity {
			return nil, ErrEventFull
		}
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE event_registrations
		SET status = $2, promoted_at = $3, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`, regID, RegStatusConfirmed, now); err != nil {
		return nil, fmt.Errorf("promote registration: %w", err)
	}

	reg, err := loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		meta := pkgAudit.FestRegistrationMetadata{
			FestID:         fest.ID,
			Slug:           fest.Slug,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			RegistrationID: reg.ID,
			Status:         RegStatusConfirmed,
		}
		if reg.TeamID != nil {
			meta.TeamID = *reg.TeamID
		}
		if reg.UserID != nil {
			meta.UserID = *reg.UserID
		}
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegPromoted,
			pkgAudit.TargetFestRegistration,
			reg.ID,
			fmt.Sprintf("Promoted waitlisted registration for event %s", ev.Name),
			meta,
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record promote audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit promote registration tx: %w", err)
	}
	return reg, nil
}

func (r *Repository) ReviewRegistration(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	regID, reviewerID, decision string,
	rejectionReason *string,
) (*Registration, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin review registration tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, err
	}

	var maybeTeamID *string
	if err := tx.QueryRow(ctx, `SELECT team_id FROM event_registrations WHERE id = $1 AND event_id = $2`, regID, liveEv.ID).Scan(&maybeTeamID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, fmt.Errorf("lookup registration team for review: %w", err)
	}
	if maybeTeamID != nil {
		if _, err := tx.Exec(ctx, `SELECT id FROM event_teams WHERE id = $1 FOR SHARE`, *maybeTeamID); err != nil {
			return nil, fmt.Errorf("lock team for review: %w", err)
		}
	}

	var (
		teamID *string
		status string
	)
	err = tx.QueryRow(ctx, `
		SELECT team_id, status
		FROM event_registrations
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, regID, liveEv.ID).Scan(&teamID, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, fmt.Errorf("lock registration for review: %w", err)
	}
	if status != RegStatusPendingApproval {
		return nil, ErrCannotReviewStatus
	}

	now := time.Now().UTC()
	var (
		newStatus string
		rej       *string
	)
	if decision == "approved" {
		if teamID != nil {
			var memberCount int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, *teamID).Scan(&memberCount); err != nil {
				return nil, fmt.Errorf("count team members on reg approval: %w", err)
			}
			if memberCount < liveEv.MinTeamSize || memberCount > liveEv.MaxTeamSize {
				return nil, ErrTeamSizeOutOfBounds
			}
		}
		newStatus, err = claimCapacitySlotTx(ctx, tx, liveEv)
		if err != nil {
			return nil, err
		}
	} else if decision == "waitlisted" {
		newStatus = RegStatusWaitlisted
		if rejectionReason != nil {
			if trimmed := strings.TrimSpace(*rejectionReason); trimmed != "" {
				rej = &trimmed
			}
		}
	} else {
		newStatus = RegStatusRejected
		if rejectionReason != nil {
			if trimmed := strings.TrimSpace(*rejectionReason); trimmed != "" {
				rej = &trimmed
			}
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE event_registrations
		SET status = $2, rejection_reason = $3, reviewed_by = $4, reviewed_at = $5, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`, regID, newStatus, rej, reviewerID, now); err != nil {
		return nil, fmt.Errorf("update reviewed registration: %w", err)
	}

	reg, err := loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		reasonStr := ""
		if rej != nil {
			reasonStr = *rej
		}
		meta := pkgAudit.FestRegistrationMetadata{
			FestID:         fest.ID,
			Slug:           fest.Slug,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			RegistrationID: reg.ID,
			Status:         reg.Status,
			Reason:         reasonStr,
		}
		if teamID != nil {
			meta.TeamID = *teamID
		}
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegReviewed,
			pkgAudit.TargetFestRegistration,
			reg.ID,
			fmt.Sprintf("Reviewed registration for event %s -> %s", ev.Name, reg.Status),
			meta,
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record review registration audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit review registration tx: %w", err)
	}
	return reg, nil
}

func claimCapacitySlotTx(ctx context.Context, tx pgx.Tx, ev *Event) (string, error) {
	if ev.MaxCapacity == nil {
		return RegStatusConfirmed, nil
	}
	var confirmed int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM event_registrations WHERE event_id = $1 AND status = $2
	`, ev.ID, RegStatusConfirmed).Scan(&confirmed); err != nil {
		return "", fmt.Errorf("count confirmed registrations: %w", err)
	}
	if confirmed < *ev.MaxCapacity {
		return RegStatusConfirmed, nil
	}
	if ev.WaitlistEnabled {
		return RegStatusWaitlisted, nil
	}
	return "", ErrEventFull
}

func loadRegistrationTx(ctx context.Context, tx pgx.Tx, regID string) (*Registration, error) {
	var reg Registration
	err := tx.QueryRow(ctx, `
		SELECT er.id, er.event_id, er.user_id, COALESCE(u.email, er.participant_email), COALESCE(u.name, er.participant_name), er.team_id, COALESCE(t.name, er.team_name_snapshot),
		       er.registered_by, er.status, er.rejection_reason,
		       er.reviewed_by, er.reviewed_at, er.cancelled_at, er.cancelled_by,
		       er.promoted_at, er.attended, er.attended_at, er.created_at, er.updated_at
		FROM event_registrations er
		LEFT JOIN users u ON u.id = er.user_id
		LEFT JOIN event_teams t ON t.id = er.team_id
		WHERE er.id = $1
	`, regID).Scan(
		&reg.ID, &reg.EventID, &reg.UserID, &reg.UserEmail, &reg.UserName, &reg.TeamID, &reg.TeamName,
		&reg.RegisteredBy, &reg.Status, &reg.RejectionReason,
		&reg.ReviewedBy, &reg.ReviewedAt, &reg.CancelledAt, &reg.CancelledBy,
		&reg.PromotedAt, &reg.Attended, &reg.AttendedAt, &reg.CreatedAt, &reg.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("load registration %s: %w", regID, err)
	}
	return &reg, nil
}

// --- Service ---

func (s *Service) GetEventPreferences(ctx context.Context, festSlug, eventSlug, userID string) (*EventPreferences, error) {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsRead)
	if err != nil {
		return nil, err
	}
	ep := ev.Preferences
	return &ep, nil
}

func (s *Service) UpdateEventPreferences(ctx context.Context, festSlug, eventSlug, userID string, req EventPreferencesRequest) (*EventPreferences, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	if req.WaitlistPromotionMode != nil {
		m := strings.ToLower(strings.TrimSpace(*req.WaitlistPromotionMode))
		if m != WaitlistPromoteManual && m != WaitlistPromoteAutoFIFO {
			return nil, ErrInvalidWaitlistMode
		}
		req.WaitlistPromotionMode = &m
	}
	return s.repo.UpdateEventPreferences(ctx, fest, ev, req)
}

func (s *Service) RegisterSolo(ctx context.Context, festSlug, eventSlug, userID, userEmail string) (*Registration, error) {
	fest, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	if ev.ParticipationMode != ParticipationSolo {
		return nil, ErrSoloEventOnly
	}
	if err := checkRegistrationOpen(ev, time.Now().UTC()); err != nil {
		return nil, err
	}
	reg, err := s.repo.RegisterSolo(ctx, fest, ev, userID)
	if err != nil {
		return nil, err
	}
	if s.onAccessChanged != nil {
		s.onAccessChanged(ctx, ev.ID, userID)
	}
	return reg, nil
}

func (s *Service) RegisterTeam(ctx context.Context, festSlug, eventSlug, teamID, userID, userEmail string) (*Registration, error) {
	fest, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	if ev.ParticipationMode != ParticipationTeam {
		return nil, ErrTeamEventOnly
	}
	if err := checkRegistrationOpen(ev, time.Now().UTC()); err != nil {
		return nil, err
	}
	reg, err := s.repo.RegisterTeam(ctx, fest, ev, teamID, userID)
	if err != nil {
		return nil, err
	}
	s.notifyAccessChangedForReg(ctx, ev.ID, reg)
	return reg, nil
}

func (s *Service) ListRegistrations(ctx context.Context, festSlug, eventSlug, userID, userEmail, statusFilter string, mineOnly bool, limit, offset int) ([]Registration, int, int, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, 0, 0, err
	}
	limit, offset = clampPage(limit, offset)
	canReadAll := access != nil && access.HasPermission(fests.PermFestRegistrationsRead)
	if !canReadAll {
		if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID); err == nil && isEvOrg {
			canReadAll = true
		}
	}
	if mineOnly || !canReadAll {
		items, err := s.repo.ListRegistrations(ctx, ev.ID, "", userID, limit, offset)
		return items, limit, offset, err
	}
	items, err := s.repo.ListRegistrations(ctx, ev.ID, strings.ToLower(strings.TrimSpace(statusFilter)), "", limit, offset)
	return items, limit, offset, err
}

func (s *Service) CancelRegistration(ctx context.Context, festSlug, eventSlug, regID, callerID, callerEmail string) (*Registration, *Registration, bool, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return nil, nil, false, err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestRegistrationsManage)
	if !isOrganiser {
		if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, callerID); err == nil && isEvOrg {
			isOrganiser = true
		}
	}
	cancelled, promoted, teamDisbanded, affectedUserIDs, err := s.repo.cancelRegistrationWithAffected(ctx, fest, ev, regID, callerID, isOrganiser)
	if err != nil {
		return nil, nil, false, err
	}
	if s.onAccessChanged != nil {
		for _, uid := range affectedUserIDs {
			s.onAccessChanged(ctx, ev.ID, uid)
		}
		if promoted != nil {
			s.notifyAccessChangedForReg(ctx, ev.ID, promoted)
		}
	}
	if promoted != nil && s.regStatusNotifier != nil {
		if userIDs, nErr := s.repo.ResolveRegistrationRecipientUserIDs(ctx, promoted); nErr == nil && len(userIDs) > 0 {
			s.regStatusNotifier(ctx, fest, ev, promoted, "promoted", nil, userIDs)
		}
	}
	return cancelled, promoted, teamDisbanded, nil
}

func (s *Service) notifyAccessChangedForReg(ctx context.Context, eventID string, reg *Registration) {
	if s.onAccessChanged == nil || reg == nil {
		return
	}
	if uids, err := s.repo.ResolveRegistrationRecipientUserIDs(ctx, reg); err == nil {
		for _, uid := range uids {
			s.onAccessChanged(ctx, eventID, uid)
		}
	}
}

func (r *Repository) ResolveRegistrationRecipientUserIDs(ctx context.Context, reg *Registration) ([]string, error) {
	if reg == nil {
		return nil, nil
	}
	if reg.TeamID != nil && *reg.TeamID != "" {
		rows, err := r.db.Query(ctx, `
			SELECT user_id
			FROM event_team_members
			WHERE team_id = $1
		`, *reg.TeamID)
		if err != nil {
			return nil, fmt.Errorf("list team member user ids for notification: %w", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err == nil && uid != "" {
				out = append(out, uid)
			}
		}
		return out, rows.Err()
	}
	if reg.UserID != nil && *reg.UserID != "" {
		return []string{*reg.UserID}, nil
	}
	return nil, nil
}

func (s *Service) PromoteRegistration(ctx context.Context, festSlug, eventSlug, regID, organiserID string) (*Registration, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, organiserID, fests.PermFestRegistrationsManage)
	if err != nil {
		return nil, err
	}
	if ev.Status != StatusPublished {
		return nil, ErrRegistrationClosed
	}
	reg, err := s.repo.PromoteRegistration(ctx, fest, ev, regID)
	if err != nil {
		return nil, err
	}
	s.notifyAccessChangedForReg(ctx, ev.ID, reg)
	if s.regStatusNotifier != nil {
		if userIDs, uErr := s.repo.ResolveRegistrationRecipientUserIDs(ctx, reg); uErr == nil && len(userIDs) > 0 {
			s.regStatusNotifier(ctx, fest, ev, reg, "promoted", nil, userIDs)
		}
	}
	return reg, nil
}

func (s *Service) ReviewRegistration(ctx context.Context, festSlug, eventSlug, regID, reviewerID string, req ReviewRegistrationRequest) (*Registration, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, reviewerID, fests.PermFestRegistrationsManage)
	if err != nil {
		return nil, err
	}
	if ev.Status != StatusPublished {
		return nil, ErrRegistrationClosed
	}
	decision := strings.ToLower(strings.TrimSpace(req.Status))
	if decision != "approved" && decision != "rejected" && decision != "waitlisted" {
		return nil, ErrInvalidReviewStatus
	}
	reg, err := s.repo.ReviewRegistration(ctx, fest, ev, regID, reviewerID, decision, req.RejectionReason)
	if err != nil {
		return nil, err
	}
	s.notifyAccessChangedForReg(ctx, ev.ID, reg)
	if s.regStatusNotifier != nil {
		if userIDs, uErr := s.repo.ResolveRegistrationRecipientUserIDs(ctx, reg); uErr == nil && len(userIDs) > 0 {
			notifStatus := decision
			if reg.Status == RegStatusWaitlisted {
				notifStatus = "waitlisted"
			}
			s.regStatusNotifier(ctx, fest, ev, reg, notifStatus, reg.RejectionReason, userIDs)
		}
	}
	return reg, nil
}

func checkRegistrationOpen(ev *Event, now time.Time) error {
	if ev.Status != StatusPublished {
		return ErrRegistrationClosed
	}
	if ev.RegStart != nil && now.Before(*ev.RegStart) {
		return ErrRegistrationClosed
	}
	if ev.RegEnd != nil && now.After(*ev.RegEnd) {
		return ErrRegistrationClosed
	}
	if now.After(ev.EndTime) {
		return ErrRegistrationClosed
	}
	return nil
}

// --- Handlers ---

func (h *Handler) HandleGetEventPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ep, err := h.service.GetEventPreferences(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toEventPreferencesResponse(*ep))
}

func (h *Handler) HandleUpdateEventPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req EventPreferencesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	ep, err := h.service.UpdateEventPreferences(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toEventPreferencesResponse(*ep))
}

func (h *Handler) HandleListRegistrations(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	regs, limit, offset, err := h.service.ListRegistrations(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email, r.URL.Query().Get("status"), false, limit, offset)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]RegistrationResponse, 0, len(regs))
	for _, rg := range regs {
		out = append(out, toRegistrationResponse(rg))
	}
	utils.JSON(w, http.StatusOK, RegistrationsResponse{Registrations: out, Limit: limit, Offset: offset})
}

func (h *Handler) HandleMyRegistrations(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	regs, limit, offset, err := h.service.ListRegistrations(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email, "", true, limit, offset)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]RegistrationResponse, 0, len(regs))
	for _, rg := range regs {
		out = append(out, toRegistrationResponse(rg))
	}
	utils.JSON(w, http.StatusOK, RegistrationsResponse{Registrations: out, Limit: limit, Offset: offset})
}

func (h *Handler) HandleRegisterSolo(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	reg, err := h.service.RegisterSolo(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toRegistrationResponse(*reg))
}

func (h *Handler) HandleRegisterTeam(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	teamID := chi.URLParam(r, "teamId")
	if _, err := uuid.Parse(teamID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid team id")
		return
	}
	reg, err := h.service.RegisterTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toRegistrationResponse(*reg))
}

func (h *Handler) HandleCancelRegistration(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	regID := chi.URLParam(r, "regId")
	if _, err := uuid.Parse(regID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid registration id")
		return
	}
	cancelled, autoPromoted, disbanded, err := h.service.CancelRegistration(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), regID, claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	resp := CancelRegistrationResponse{
		Registration:  toRegistrationResponse(*cancelled),
		TeamDisbanded: disbanded,
	}
	if autoPromoted != nil {
		pr := toRegistrationResponse(*autoPromoted)
		resp.AutoPromoted = &pr
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandlePromoteRegistration(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	regID := chi.URLParam(r, "regId")
	if _, err := uuid.Parse(regID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid registration id")
		return
	}
	reg, err := h.service.PromoteRegistration(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), regID, claims.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toRegistrationResponse(*reg))
}

func (h *Handler) HandleReviewRegistration(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	regID := chi.URLParam(r, "regId")
	if _, err := uuid.Parse(regID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid registration id")
		return
	}
	var req ReviewRegistrationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	reg, err := h.service.ReviewRegistration(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), regID, claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toRegistrationResponse(*reg))
}

func (r *Repository) MarkRegistrationNoShow(ctx context.Context, fest *fests.Fest, ev *Event, regID string) (*Registration, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin no-show tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	var attended bool
	if err := tx.QueryRow(ctx, `
		SELECT status, attended FROM event_registrations
		WHERE id = $1::uuid AND event_id = $2::uuid
		FOR UPDATE
	`, regID, ev.ID).Scan(&status, &attended); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, fmt.Errorf("lock registration for no-show: %w", err)
	}
	if attended {
		return nil, ErrInvalidEventTransition
	}
	if status != RegStatusConfirmed {
		return nil, ErrRegistrationNotFound
	}

	if _, err := tx.Exec(ctx, `
		UPDATE event_registrations
		SET status = $3, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND event_id = $2::uuid
	`, regID, ev.ID, RegStatusNoShow); err != nil {
		return nil, fmt.Errorf("mark registration no-show: %w", err)
	}
	reg, err := loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit no-show tx: %w", err)
	}
	return reg, nil
}

func (r *Repository) RevertRegistrationNoShow(ctx context.Context, fest *fests.Fest, ev *Event, regID string) (*Registration, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin revert no-show tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the parent event and enforce max_capacity before restoring confirmed status (V2-MED-04).
	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return nil, err
	}
	if liveEv.MaxCapacity != nil {
		var confirmedCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM event_registrations
			WHERE event_id = $1::uuid AND status = 'confirmed'
		`, liveEv.ID).Scan(&confirmedCount); err != nil {
			return nil, fmt.Errorf("count confirmed registrations: %w", err)
		}
		if confirmedCount >= *liveEv.MaxCapacity {
			return nil, ErrEventFull
		}
	}

	tag, err := tx.Exec(ctx, `
		UPDATE event_registrations
		SET status = $3, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND event_id = $2::uuid AND status = $4
	`, regID, ev.ID, RegStatusConfirmed, RegStatusNoShow)
	if err != nil {
		return nil, fmt.Errorf("revert registration no-show: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrRegistrationNotFound
	}
	reg, err := loadRegistrationTx(ctx, tx, regID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit revert no-show tx: %w", err)
	}
	return reg, nil
}

func (s *Service) MarkRegistrationNoShow(ctx context.Context, festSlug, eventSlug, regID, actorID string) (*Registration, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, actorID, fests.PermFestRegistrationsManage)
	if err != nil {
		return nil, err
	}
	if ev.Status != StatusPublished && ev.Status != StatusCompleted {
		return nil, ErrInvalidEventTransition
	}
	return s.repo.MarkRegistrationNoShow(ctx, fest, ev, regID)
}

func (s *Service) RevertRegistrationNoShow(ctx context.Context, festSlug, eventSlug, regID, actorID string) (*Registration, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, actorID, fests.PermFestRegistrationsManage)
	if err != nil {
		return nil, err
	}
	if ev.Status != StatusPublished && ev.Status != StatusCompleted {
		return nil, ErrInvalidEventTransition
	}
	return s.repo.RevertRegistrationNoShow(ctx, fest, ev, regID)
}

func (h *Handler) HandleMarkRegistrationNoShow(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	regID := chi.URLParam(r, "regId")
	if _, err := uuid.Parse(regID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid registration id")
		return
	}
	reg, err := h.service.MarkRegistrationNoShow(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), regID, claims.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toRegistrationResponse(*reg))
}

func (h *Handler) HandleRevertRegistrationNoShow(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	regID := chi.URLParam(r, "regId")
	if _, err := uuid.Parse(regID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid registration id")
		return
	}
	reg, err := h.service.RevertRegistrationNoShow(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), regID, claims.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toRegistrationResponse(*reg))
}

func toEventPreferencesResponse(ep EventPreferences) EventPreferencesResponse {
	mode := ep.WaitlistPromotionMode
	if mode == "" {
		mode = WaitlistPromoteManual
	}
	return EventPreferencesResponse{
		WaitlistPromotionMode: mode,
		AllowReregister:       ep.AllowReregister,
		DisbandTeamOnCancel:   ep.DisbandTeamOnCancel,
		UpdatedAt:             ep.UpdatedAt,
	}
}

func toRegistrationResponse(reg Registration) RegistrationResponse {
	return RegistrationResponse{
		ID:              reg.ID,
		EventID:         reg.EventID,
		UserID:          reg.UserID,
		UserEmail:       reg.UserEmail,
		UserName:        reg.UserName,
		TeamID:          reg.TeamID,
		TeamName:        reg.TeamName,
		RegisteredBy:    reg.RegisteredBy,
		Status:          reg.Status,
		RejectionReason: reg.RejectionReason,
		ReviewedBy:      reg.ReviewedBy,
		ReviewedAt:      reg.ReviewedAt,
		CancelledAt:     reg.CancelledAt,
		CancelledBy:     reg.CancelledBy,
		PromotedAt:      reg.PromotedAt,
		Attended:        reg.Attended,
		AttendedAt:      reg.AttendedAt,
		CreatedAt:       reg.CreatedAt,
		UpdatedAt:       reg.UpdatedAt,
	}
}
