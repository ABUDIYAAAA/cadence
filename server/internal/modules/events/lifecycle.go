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
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

var (
	ErrInvalidEventTransition = errors.New("event cannot transition from its current status")
)

type LifecycleResult struct {
	Event                  *Event
	CancelledRegistrations int
	DeactivatedGates       int
	ClosedRounds           int
	DeactivatedForms       int
	ArchivedChannels       int
	ArchivedChannelIDs     []string
	CancelledRegs          []Registration
}

func (s *Service) authorizeEventOwner(ctx context.Context, festSlug, eventSlug, userID string) (*Event, string, string, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, "", "", mapFestErr(err)
	}
	if access == nil || !access.IsOwner {
		return nil, "", "", ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug, true)
	if err != nil {
		return nil, "", "", err
	}
	return ev, fest.ID, fest.Name, nil
}

// CancelEvent cancels an event (owner-only) from draft, pending_approval, or published.
// All DB state changes and cross-module propagations run inside a single Postgres transaction;
// notifications and WebSocket revocations execute best-effort after commit.
func (s *Service) CancelEvent(ctx context.Context, festSlug, eventSlug, userID string, reason *string) (*LifecycleResult, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil || !access.IsOwner {
		return nil, ErrForbidden
	}
	var trimmedReason *string
	if reason != nil {
		r := strings.TrimSpace(*reason)
		if r != "" {
			if len(r) > 500 {
				r = r[:500]
			}
			trimmedReason = &r
		}
	}
	res, err := s.repo.CancelEventTx(ctx, fest.ID, fest.Slug, eventSlug, userID, trimmedReason)
	if err != nil {
		return nil, err
	}

	if s.onChannelArchived != nil {
		for _, chID := range res.ArchivedChannelIDs {
			s.onChannelArchived(ctx, chID)
		}
	}
	if len(res.CancelledRegs) > 0 && (s.regStatusNotifier != nil || s.onAccessChanged != nil) {
		sysReason := "Event cancelled"
		if trimmedReason != nil {
			sysReason = "Event cancelled: " + *trimmedReason
		}
		for i := range res.CancelledRegs {
			reg := &res.CancelledRegs[i]
			if s.onAccessChanged != nil {
				s.notifyAccessChangedForReg(ctx, res.Event.ID, reg)
			}
			if s.regStatusNotifier != nil && s.repo.outboxWriter == nil {
				if uids, uErr := s.repo.ResolveRegistrationRecipientUserIDs(ctx, reg); uErr == nil && len(uids) > 0 {
					s.regStatusNotifier(ctx, fest, res.Event, reg, RegStatusCancelled, &sysReason, uids)
				}
			}
		}
	}
	return res, nil
}

// CompleteEvent marks a published event completed (owner-only).
// Registrations stay intact as historical records while gates, rounds, non-feedback forms,
// and event chat channels are frozen inside a single Postgres transaction.
func (s *Service) CompleteEvent(ctx context.Context, festSlug, eventSlug, userID string) (*LifecycleResult, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil || !access.IsOwner {
		return nil, ErrForbidden
	}
	res, err := s.repo.CompleteEventTx(ctx, fest.ID, fest.Slug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if s.onChannelArchived != nil {
		for _, chID := range res.ArchivedChannelIDs {
			s.onChannelArchived(ctx, chID)
		}
	}
	return res, nil
}

func (r *Repository) CancelEventTx(ctx context.Context, festID, festSlug, eventSlug, actorID string, reason *string) (*LifecycleResult, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin cancel event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var eventID, curStatus, eventName string
	if err := tx.QueryRow(ctx, `
		SELECT id::text, status, name
		FROM events
		WHERE fest_id = $1::uuid AND slug = $2
		FOR UPDATE
	`, festID, eventSlug).Scan(&eventID, &curStatus, &eventName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, fmt.Errorf("lock event for cancel: %w", err)
	}

	if curStatus != StatusDraft && curStatus != StatusPendingApproval && curStatus != StatusPublished {
		return nil, ErrInvalidEventTransition
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE events
		SET status = $3,
		    cancelled_at = $4,
		    cancelled_by = $5::uuid,
		    cancellation_reason = $6,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND fest_id = $2::uuid
	`, eventID, festID, StatusCancelled, now, actorID, reason); err != nil {
		return nil, fmt.Errorf("mark event cancelled: %w", err)
	}

	sysReason := "Event cancelled by organiser"
	if reason != nil && *reason != "" {
		sysReason = "Event cancelled: " + *reason
	}

	regRows, err := tx.Query(ctx, `
		UPDATE event_registrations
		SET status = $2,
		    cancelled_at = $3,
		    cancelled_by = $4::uuid,
		    rejection_reason = $5,
		    updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid
		  AND status IN ('pending_approval', 'confirmed', 'waitlisted')
		RETURNING id::text, event_id::text, user_id::text, team_id::text, registered_by::text, status
	`, eventID, RegStatusCancelled, now, actorID, sysReason)
	if err != nil {
		return nil, fmt.Errorf("cancel event registrations: %w", err)
	}
	cancelledRegs := make([]Registration, 0)
	for regRows.Next() {
		var reg Registration
		if err := regRows.Scan(&reg.ID, &reg.EventID, &reg.UserID, &reg.TeamID, &reg.RegisteredBy, &reg.Status); err != nil {
			regRows.Close()
			return nil, fmt.Errorf("scan cancelled registration: %w", err)
		}
		cancelledRegs = append(cancelledRegs, reg)
	}
	if err := regRows.Err(); err != nil {
		regRows.Close()
		return nil, fmt.Errorf("iterate cancelled registrations: %w", err)
	}
	regRows.Close()

	gatesTag, err := tx.Exec(ctx, `
		UPDATE checkin_gates
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND is_active = TRUE
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("deactivate event checkin gates: %w", err)
	}

	roundsTag, err := tx.Exec(ctx, `
		UPDATE event_judging_rounds
		SET status = 'closed', updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND status <> 'closed'
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("close event judging rounds: %w", err)
	}

	formsTag, err := tx.Exec(ctx, `
		UPDATE canvasflow_forms
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND is_active = TRUE
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("deactivate event canvasflow forms: %w", err)
	}

	chIDs, err := archiveEventChatChannelsTx(ctx, tx, festID, eventID)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		meta := pkgAudit.FestEventMetadata{
			FestID:    festID,
			Slug:      festSlug,
			EventID:   eventID,
			EventSlug: eventSlug,
			Name:      eventName,
		}
		evAudit, aErr := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventCancelled,
			pkgAudit.TargetFestEvent,
			eventID,
			fmt.Sprintf("Cancelled event %q (%s)", eventName, sysReason),
			meta,
		)
		if aErr != nil {
			return nil, aErr
		}
		if err := r.auditor.RecordTx(ctx, tx, evAudit); err != nil {
			return nil, fmt.Errorf("record event cancelled audit: %w", err)
		}
	}

	if r.outboxWriter != nil {
		// Enqueue cancellation notifications atomically inside the same DB transaction so a crash
		// between commit and enqueue can never lose notifications (including hospitality POCs even when
		// len(cancelledRegs) == 0, V2-HIGH-12).
		seenUID := make(map[string]struct{}, len(cancelledRegs))
		uids := make([]string, 0, len(cancelledRegs))
		for _, reg := range cancelledRegs {
			if reg.UserID != nil && *reg.UserID != "" {
				if _, ok := seenUID[*reg.UserID]; !ok {
					seenUID[*reg.UserID] = struct{}{}
					uids = append(uids, *reg.UserID)
				}
			}
			if reg.TeamID != nil && *reg.TeamID != "" {
				mRows, mErr := tx.Query(ctx, `
					SELECT DISTINCT user_id::text FROM event_team_members
					WHERE team_id = $1::uuid AND user_id IS NOT NULL
				`, *reg.TeamID)
				if mErr == nil {
					for mRows.Next() {
						var uid string
						if sErr := mRows.Scan(&uid); sErr == nil && uid != "" {
							if _, ok := seenUID[uid]; !ok {
								seenUID[uid] = struct{}{}
								uids = append(uids, uid)
							}
						}
					}
					mRows.Close()
				}
			}
		}
		// Also notify POCs of hospitality guests linked to the cancelled event.
		if pRows, pErr := tx.Query(ctx, `
			SELECT DISTINCT fm.user_id::text
			FROM hospitality_guests g
			JOIN hospitality_guest_pocs p ON p.guest_id = g.id
			JOIN fest_members fm ON fm.id = p.member_id
			WHERE g.fest_id = $1::uuid AND g.event_id = $2::uuid AND fm.user_id IS NOT NULL
		`, festID, eventID); pErr == nil {
			for pRows.Next() {
				var uid string
				if sErr := pRows.Scan(&uid); sErr == nil && uid != "" {
					if _, ok := seenUID[uid]; !ok {
						seenUID[uid] = struct{}{}
						uids = append(uids, uid)
					}
				}
			}
			pRows.Close()
		}

		if len(uids) > 0 {
			metaRaw, _ := json.Marshal(map[string]any{
				"event_id":   eventID,
				"event_slug": eventSlug,
				"event_name": eventName,
				"fest_slug":  festSlug,
				"status":     RegStatusCancelled,
				"reason":     sysReason,
			})
			job := map[string]any{
				"type":     "event_registration_status",
				"fest_id":  festID,
				"user_ids": uids,
				"title":    fmt.Sprintf("%s has been cancelled", eventName),
				"body":     sysReason,
				"meta":     json.RawMessage(metaRaw),
			}
			if err := r.outboxWriter.EnqueueTx(ctx, tx, "", "notifications.fanout", "notification.fanout", job); err != nil {
				return nil, fmt.Errorf("enqueue event cancel notifications: %w", err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit cancel event tx: %w", err)
	}

	ev, err := r.GetEventBySlug(ctx, festID, eventSlug, true)
	if err != nil {
		return nil, err
	}
	return &LifecycleResult{
		Event:                  ev,
		CancelledRegistrations: len(cancelledRegs),
		DeactivatedGates:       int(gatesTag.RowsAffected()),
		ClosedRounds:           int(roundsTag.RowsAffected()),
		DeactivatedForms:       int(formsTag.RowsAffected()),
		ArchivedChannels:       len(chIDs),
		ArchivedChannelIDs:     chIDs,
		CancelledRegs:          cancelledRegs,
	}, nil
}

func (r *Repository) CompleteEventTx(ctx context.Context, festID, festSlug, eventSlug, actorID string) (*LifecycleResult, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin complete event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var eventID, curStatus, eventName string
	if err := tx.QueryRow(ctx, `
		SELECT id::text, status, name
		FROM events
		WHERE fest_id = $1::uuid AND slug = $2
		FOR UPDATE
	`, festID, eventSlug).Scan(&eventID, &curStatus, &eventName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, fmt.Errorf("lock event for complete: %w", err)
	}

	if curStatus != StatusPublished {
		return nil, ErrInvalidEventTransition
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE events
		SET status = $3,
		    completed_at = $4,
		    completed_by = $5::uuid,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND fest_id = $2::uuid
	`, eventID, festID, StatusCompleted, now, actorID); err != nil {
		return nil, fmt.Errorf("mark event completed: %w", err)
	}

	gatesTag, err := tx.Exec(ctx, `
		UPDATE checkin_gates
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND is_active = TRUE
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("deactivate event checkin gates: %w", err)
	}

	roundsTag, err := tx.Exec(ctx, `
		UPDATE event_judging_rounds
		SET status = 'closed', updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND status <> 'closed'
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("close event judging rounds: %w", err)
	}

	formsTag, err := tx.Exec(ctx, `
		UPDATE canvasflow_forms
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND is_active = TRUE AND purpose <> 'feedback'
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("deactivate non-feedback event forms: %w", err)
	}

	chIDs, err := archiveEventChatChannelsTx(ctx, tx, festID, eventID)
	if err != nil {
		return nil, err
	}

	if r.auditor != nil {
		meta := pkgAudit.FestEventMetadata{
			FestID:    festID,
			Slug:      festSlug,
			EventID:   eventID,
			EventSlug: eventSlug,
			Name:      eventName,
		}
		evAudit, aErr := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventCompleted,
			pkgAudit.TargetFestEvent,
			eventID,
			fmt.Sprintf("Completed event %q", eventName),
			meta,
		)
		if aErr != nil {
			return nil, aErr
		}
		if err := r.auditor.RecordTx(ctx, tx, evAudit); err != nil {
			return nil, fmt.Errorf("record event completed audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit complete event tx: %w", err)
	}

	ev, err := r.GetEventBySlug(ctx, festID, eventSlug, true)
	if err != nil {
		return nil, err
	}
	return &LifecycleResult{
		Event:              ev,
		DeactivatedGates:   int(gatesTag.RowsAffected()),
		ClosedRounds:       int(roundsTag.RowsAffected()),
		DeactivatedForms:   int(formsTag.RowsAffected()),
		ArchivedChannels:   len(chIDs),
		ArchivedChannelIDs: chIDs,
	}, nil
}

func archiveEventChatChannelsTx(ctx context.Context, tx pgx.Tx, festID, eventID string) ([]string, error) {
	rows, err := tx.Query(ctx, `
		UPDATE chat_channels
		SET is_archived = TRUE, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND event_id = $2::uuid AND is_archived = FALSE
		RETURNING id::text
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("archive event chat channels: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan archived channel id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (h *Handler) HandleCancelEvent(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CancelEventRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
	}
	res, err := h.service.CancelEvent(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req.Reason)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, EventLifecycleResponse{
		Event:                  toEventResponse(*res.Event),
		CancelledRegistrations: res.CancelledRegistrations,
		DeactivatedGates:       res.DeactivatedGates,
		ClosedRounds:           res.ClosedRounds,
		DeactivatedForms:       res.DeactivatedForms,
		ArchivedChannels:       res.ArchivedChannels,
	})
}

func (h *Handler) HandleCompleteEvent(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.CompleteEvent(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, EventLifecycleResponse{
		Event:            toEventResponse(*res.Event),
		DeactivatedGates: res.DeactivatedGates,
		ClosedRounds:     res.ClosedRounds,
		DeactivatedForms: res.DeactivatedForms,
		ArchivedChannels: res.ArchivedChannels,
	})
}
