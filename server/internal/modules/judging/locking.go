package judging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// ShouldAutoLockPanelEntry reports whether all assigned judges on a panel have submitted scores.
func ShouldAutoLockPanelEntry(assignedJudgesCount, submittedPanelJudgesCount int) bool {
	return assignedJudgesCount > 0 && submittedPanelJudgesCount >= assignedJudgesCount
}

// --- Repository Lock Methods ---

func (r *Repository) CheckAndAutoLockPanelEntry(ctx context.Context, panelID, panelEntryID string) (bool, error) {
	var assignedCount, submittedCount int
	err := r.db.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(DISTINCT user_id) FROM judging_panel_judges WHERE panel_id = $1::uuid) AS assigned_cnt,
			(SELECT COUNT(DISTINCT sc.judge_user_id)
			 FROM judging_scorecards sc
			 JOIN judging_panel_judges pj ON pj.panel_id = sc.panel_id AND pj.user_id = sc.judge_user_id
			 WHERE sc.panel_id = $1::uuid
			   AND sc.panel_entry_id = $2::uuid
			   AND sc.status = 'submitted') AS submitted_cnt
	`, panelID, panelEntryID).Scan(&assignedCount, &submittedCount)
	if err != nil {
		return false, fmt.Errorf("check auto-lock panel entry: %w", err)
	}
	if !ShouldAutoLockPanelEntry(assignedCount, submittedCount) {
		return false, nil
	}
	now := time.Now().UTC()
	tag, err := r.db.Exec(ctx, `
		UPDATE judging_panel_entries
		SET scores_locked = TRUE,
		    scores_locked_reason = $2,
		    scores_locked_at = $3,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND scores_locked = FALSE
	`, panelEntryID, LockReasonAllJudgesSubmitted, now)
	if err != nil {
		return false, fmt.Errorf("auto-lock panel entry: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (r *Repository) SetPanelEntryLock(ctx context.Context, festID, eventID, roundID, panelID, entryID string, locked bool, actorID string) (int64, error) {
	now := time.Now().UTC()
	var lockedBy *string
	var lockedAt *time.Time
	reason := ""
	if locked {
		lockedBy = &actorID
		lockedAt = &now
		reason = LockReasonManual
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE judging_panel_entries
		SET scores_locked = $4,
		    scores_locked_reason = $5,
		    scores_locked_by = $6::uuid,
		    scores_locked_at = $7,
		    updated_at = CURRENT_TIMESTAMP
		WHERE round_id = $1::uuid
		  AND panel_id = $2::uuid
		  AND id = $3::uuid
		  AND EXISTS (
		      SELECT 1 FROM event_judging_rounds rd
		      WHERE rd.id = judging_panel_entries.round_id
		        AND rd.fest_id = $8::uuid
		        AND rd.event_id = $9::uuid
		  )
	`, roundID, panelID, entryID, locked, reason, lockedBy, lockedAt, festID, eventID)
	if err != nil {
		return 0, fmt.Errorf("set panel entry lock: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrEntryNotFound
	}
	return tag.RowsAffected(), nil
}

func (r *Repository) SetRoundLock(ctx context.Context, eventID, roundID string, locked, canOverrideFestLock bool, actorID string) (int64, error) {
	now := time.Now().UTC()
	var lockedBy *string
	var lockedAt *time.Time
	var lockScope *string
	if locked {
		lockedBy = &actorID
		lockedAt = &now
		sc := "event"
		lockScope = &sc
	}
	if !locked && !canOverrideFestLock {
		var curScope *string
		err := r.db.QueryRow(ctx, `
			SELECT scores_lock_scope FROM event_judging_rounds
			WHERE event_id = $1::uuid AND id = $2::uuid
		`, eventID, roundID).Scan(&curScope)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, ErrRoundNotFound
			}
			return 0, fmt.Errorf("check round lock scope: %w", err)
		}
		if curScope != nil && *curScope == "fest" {
			return 0, ErrForbidden
		}
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE event_judging_rounds
		SET scores_locked = $3,
		    scores_locked_by = $4::uuid,
		    scores_locked_at = $5,
		    scores_lock_scope = CASE
		        WHEN $3 = FALSE THEN NULL
		        WHEN scores_lock_scope = 'fest' THEN 'fest'
		        ELSE $6
		    END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid AND id = $2::uuid
	`, eventID, roundID, locked, lockedBy, lockedAt, lockScope)
	if err != nil {
		return 0, fmt.Errorf("set round lock: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrRoundNotFound
	}
	return tag.RowsAffected(), nil
}

func (r *Repository) SetTrackRoundsLock(ctx context.Context, eventID, trackID string, locked, canOverrideFestLock bool, actorID string) (int64, error) {
	now := time.Now().UTC()
	var lockedBy *string
	var lockedAt *time.Time
	var lockScope *string
	if locked {
		lockedBy = &actorID
		lockedAt = &now
		sc := "event"
		lockScope = &sc
	}
	query := `
		UPDATE event_judging_rounds
		SET scores_locked = $3,
		    scores_locked_by = $4::uuid,
		    scores_locked_at = $5,
		    scores_lock_scope = CASE
		        WHEN $3 = FALSE THEN NULL
		        WHEN scores_lock_scope = 'fest' THEN 'fest'
		        ELSE $6
		    END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid AND track_id = $2::uuid
	`
	if !locked && !canOverrideFestLock {
		query += ` AND COALESCE(scores_lock_scope, '') <> 'fest'`
	}
	tag, err := r.db.Exec(ctx, query, eventID, trackID, locked, lockedBy, lockedAt, lockScope)
	if err != nil {
		return 0, fmt.Errorf("set track lock: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (r *Repository) SetEventRoundsLock(ctx context.Context, eventID string, locked, canOverrideFestLock bool, actorID string) (int64, error) {
	now := time.Now().UTC()
	var lockedBy *string
	var lockedAt *time.Time
	var lockScope *string
	if locked {
		lockedBy = &actorID
		lockedAt = &now
		sc := "event"
		lockScope = &sc
	}
	query := `
		UPDATE event_judging_rounds
		SET scores_locked = $2,
		    scores_locked_by = $3::uuid,
		    scores_locked_at = $4,
		    scores_lock_scope = CASE
		        WHEN $2 = FALSE THEN NULL
		        WHEN scores_lock_scope = 'fest' THEN 'fest'
		        ELSE $5
		    END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid
	`
	if !locked && !canOverrideFestLock {
		query += ` AND COALESCE(scores_lock_scope, '') <> 'fest'`
	}
	tag, err := r.db.Exec(ctx, query, eventID, locked, lockedBy, lockedAt, lockScope)
	if err != nil {
		return 0, fmt.Errorf("set event lock: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (r *Repository) SetFestRoundsLock(ctx context.Context, festID string, locked bool, actorID string) (int64, error) {
	now := time.Now().UTC()
	var lockedBy *string
	var lockedAt *time.Time
	var lockScope *string
	if locked {
		lockedBy = &actorID
		lockedAt = &now
		sc := "fest"
		lockScope = &sc
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE event_judging_rounds
		SET scores_locked = $2,
		    scores_locked_by = $3::uuid,
		    scores_locked_at = $4,
		    scores_lock_scope = $5,
		    updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid
	`, festID, locked, lockedBy, lockedAt, lockScope)
	if err != nil {
		return 0, fmt.Errorf("set fest lock: %w", err)
	}
	return tag.RowsAffected(), nil
}

// --- Service Lock Methods ---

func lockAction(locked bool) pkgAudit.Action {
	if locked {
		return pkgAudit.ActionJudgingScoresLocked
	}
	return pkgAudit.ActionJudgingScoresUnlocked
}

func (s *Service) SetPanelEntryLock(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, actorID string, locked bool) (*LockResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	n, err := s.repo.SetPanelEntryLock(ctx, fest.ID, ev.ID, roundID, panelID, entryID, locked, actorID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, entryID,
		fmt.Sprintf("Set score lock=%v on panel entry %s", locked, entryID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID, Scope: "entry", Details: map[string]any{"locked": locked}},
	)
	return &LockResult{Scope: "entry", TargetID: entryID, Locked: locked, AffectedCount: n}, nil
}

func (s *Service) hasFestJudgingManage(ctx context.Context, festSlug, actorID string) bool {
	_, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestJudgingManage)
	return err == nil
}

func (s *Service) SetRoundLock(ctx context.Context, festSlug, eventSlug, roundID, actorID string, locked bool) (*LockResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	n, err := s.repo.SetRoundLock(ctx, ev.ID, roundID, locked, s.hasFestJudgingManage(ctx, festSlug, actorID), actorID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, roundID,
		fmt.Sprintf("Set score lock=%v on round %s", locked, roundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, Scope: "round", Details: map[string]any{"locked": locked}},
	)
	return &LockResult{Scope: "round", TargetID: roundID, Locked: locked, AffectedCount: n}, nil
}

func (s *Service) SetTrackLock(ctx context.Context, festSlug, eventSlug, trackID, actorID string, locked bool) (*LockResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetTrackByID(ctx, ev.ID, trackID); err != nil {
		return nil, err
	}
	n, err := s.repo.SetTrackRoundsLock(ctx, ev.ID, trackID, locked, s.hasFestJudgingManage(ctx, festSlug, actorID), actorID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, trackID,
		fmt.Sprintf("Set score lock=%v across track %s (%d rounds)", locked, trackID, n),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: trackID, Scope: "track", Details: map[string]any{"locked": locked, "affected_rounds": n}},
	)
	return &LockResult{Scope: "track", TargetID: trackID, Locked: locked, AffectedCount: n}, nil
}

func (s *Service) SetEventLock(ctx context.Context, festSlug, eventSlug, actorID string, locked bool) (*LockResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	n, err := s.repo.SetEventRoundsLock(ctx, ev.ID, locked, s.hasFestJudgingManage(ctx, festSlug, actorID), actorID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, ev.ID,
		fmt.Sprintf("Set score lock=%v across event %s (%d rounds)", locked, ev.Slug, n),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, Scope: "event", Details: map[string]any{"locked": locked, "affected_rounds": n}},
	)
	return &LockResult{Scope: "event", TargetID: ev.ID, Locked: locked, AffectedCount: n}, nil
}

// SetFestLock locks/unlocks all judging rounds across the entire fest (strictly fest.judging.manage).
func (s *Service) SetFestLock(ctx context.Context, festSlug, actorID string, locked bool) (*LockResult, error) {
	fest, err := s.authorizeFestJudgingManage(ctx, festSlug, actorID)
	if err != nil {
		return nil, err
	}
	n, err := s.repo.SetFestRoundsLock(ctx, fest.ID, locked, actorID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, fest.ID,
		fmt.Sprintf("Set score lock=%v across entire fest (%d rounds)", locked, n),
		pkgAudit.JudgingMetadata{Scope: "fest", Details: map[string]any{"locked": locked, "affected_rounds": n}},
	)
	return &LockResult{Scope: "fest", TargetID: fest.ID, Locked: locked, AffectedCount: n}, nil
}

// --- Lock HTTP Handlers ---

func (h *Handler) HandleSetPanelEntryLock(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SetLockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.SetPanelEntryLock(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), chi.URLParam(r, "entryId"), userID, req.Locked)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleSetRoundLock(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SetLockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.SetRoundLock(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, req.Locked)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleSetTrackLock(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SetLockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.SetTrackLock(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID, req.Locked)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleSetEventLock(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SetLockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.SetEventLock(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req.Locked)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleSetFestLock(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SetLockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.SetFestLock(r.Context(), chi.URLParam(r, "slug"), userID, req.Locked)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}
