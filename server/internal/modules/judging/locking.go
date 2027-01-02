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
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	now := time.Now().UTC()
	var lockedBy *string
	var lockedAt *time.Time
	reason := ""
	if locked {
		lockedBy = &actorID
		lockedAt = &now
		reason = LockReasonManual
	}
	tag, err := tx.Exec(ctx, `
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
	action := pkgAudit.ActionJudgingScoresUnlocked
	desc := fmt.Sprintf("Unlocked entry %s on panel %s", entryID, panelID)
	if locked {
		action = pkgAudit.ActionJudgingScoresLocked
		desc = fmt.Sprintf("Locked entry %s on panel %s", entryID, panelID)
	}
	if err := r.recordAuditTx(ctx, tx, festID, actorID, action, pkgAudit.TargetJudgingLock, entryID, desc,
		pkgAudit.JudgingMetadata{EventID: eventID, RoundID: roundID, PanelID: panelID, EntityID: entryID, Scope: "entry"},
	); err != nil {
		return 0, fmt.Errorf("record panel entry lock audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit panel entry lock tx: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (r *Repository) SetRoundLock(ctx context.Context, eventID, roundID string, locked, canOverrideFestLock bool, actorID string) (int64, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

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
	var festID string
	var curScope *string
	err = tx.QueryRow(ctx, `
		SELECT fest_id::text, scores_lock_scope FROM event_judging_rounds
		WHERE event_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, eventID, roundID).Scan(&festID, &curScope)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrRoundNotFound
		}
		return 0, fmt.Errorf("lock round for score lock update: %w", err)
	}
	if !locked && !canOverrideFestLock && curScope != nil && *curScope == "fest" {
		return 0, ErrForbidden
	}
	tag, err := tx.Exec(ctx, `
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
	action := pkgAudit.ActionJudgingScoresUnlocked
	desc := fmt.Sprintf("Unlocked round %s", roundID)
	if locked {
		action = pkgAudit.ActionJudgingScoresLocked
		desc = fmt.Sprintf("Locked round %s", roundID)
	}
	if err := r.recordAuditTx(ctx, tx, festID, actorID, action, pkgAudit.TargetJudgingLock, roundID, desc,
		pkgAudit.JudgingMetadata{EventID: eventID, RoundID: roundID, Scope: "round"},
	); err != nil {
		return 0, fmt.Errorf("record round lock audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit round lock tx: %w", err)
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

func (r *Repository) ListJudgeUserIDsByPanel(ctx context.Context, panelID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT DISTINCT user_id::text FROM judging_panel_judges WHERE panel_id = $1::uuid`, panelID)
	if err != nil {
		return nil, fmt.Errorf("list panel judge user ids: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan panel judge user id: %w", err)
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

func (r *Repository) ListJudgeUserIDsByRound(ctx context.Context, roundID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT pj.user_id::text
		FROM judging_panel_judges pj
		JOIN judging_panels p ON p.id = pj.panel_id
		WHERE p.round_id = $1::uuid
	`, roundID)
	if err != nil {
		return nil, fmt.Errorf("list round judge user ids: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan round judge user id: %w", err)
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

func (s *Service) SetPanelEntryLock(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, actorID string, locked bool) (*LockResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	n, err := s.repo.SetPanelEntryLock(ctx, fest.ID, ev.ID, roundID, panelID, entryID, locked, actorID)
	if err != nil {
		return nil, err
	}
	if s.repo == nil || s.repo.auditor == nil {
		s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, entryID,
			fmt.Sprintf("Set score lock=%v on panel entry %s", locked, entryID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID, Scope: "entry", Details: map[string]any{"locked": locked}},
		)
	}
	if !locked && n > 0 && s.scoresUnlockedNotifier != nil {
		if uids, qErr := s.repo.ListJudgeUserIDsByPanel(ctx, panelID); qErr == nil && len(uids) > 0 {
			panelName := ""
			if p, pErr := s.repo.GetPanelByID(ctx, roundID, panelID); pErr == nil && p != nil {
				panelName = p.Name
			}
			s.scoresUnlockedNotifier(ctx, fest, ev, round, "entry", entryID, panelName, uids)
		}
	}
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
	if s.repo == nil || s.repo.auditor == nil {
		s.recordAudit(ctx, fest.ID, actorID, lockAction(locked), pkgAudit.TargetJudgingLock, roundID,
			fmt.Sprintf("Set score lock=%v on round %s", locked, roundID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, Scope: "round", Details: map[string]any{"locked": locked}},
		)
	}
	if !locked && n > 0 && s.scoresUnlockedNotifier != nil {
		if round, rErr := s.repo.GetRoundByID(ctx, ev.ID, roundID); rErr == nil && round != nil {
			if uids, qErr := s.repo.ListJudgeUserIDsByRound(ctx, roundID); qErr == nil && len(uids) > 0 {
				s.scoresUnlockedNotifier(ctx, fest, ev, round, "round", roundID, "", uids)
			}
		}
	}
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

// PanelHasLockedEntriesOrScorecards reports whether panelID has any locked entry or any existing scorecard (V2-HIGH-02).
func (r *Repository) PanelHasLockedEntriesOrScorecards(ctx context.Context, panelID string) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM judging_panel_entries
			WHERE panel_id = $1::uuid AND scores_locked = TRUE
		) OR EXISTS (
			SELECT 1 FROM judging_scorecards
			WHERE panel_id = $1::uuid
		)
	`, panelID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check panel locked entries/scorecards: %w", err)
	}
	return exists, nil
}

// JudgeHasLockedScoresOnPanel reports whether judgeUserID has any scorecard on a locked entry in panelID (V2-HIGH-02).
func (r *Repository) JudgeHasLockedScoresOnPanel(ctx context.Context, panelID, judgeUserID string) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM judging_scorecards sc
			JOIN judging_panel_entries pe ON pe.id = sc.panel_entry_id
			WHERE sc.panel_id = $1::uuid
			  AND sc.judge_user_id = $2::uuid
			  AND pe.scores_locked = TRUE
		)
	`, panelID, judgeUserID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check judge locked scores on panel: %w", err)
	}
	return exists, nil
}
