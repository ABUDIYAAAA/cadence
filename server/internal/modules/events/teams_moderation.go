package events

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrBannedFromTeam = errors.New("you have been banned from joining this team")
	ErrCannotBanSelf  = errors.New("cannot ban the team leader")
)

type TeamBan struct {
	TeamID    string    `json:"team_id"`
	UserID    string    `json:"user_id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	BannedBy  *string   `json:"banned_by,omitempty"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

type BanTeamMemberRequest struct {
	Reason string `json:"reason,omitempty"`
}

// --- Repository helpers ---

func (r *Repository) BanTeamMember(ctx context.Context, ev *Event, teamID, callerID string, isOrganiser bool, targetUserID, reason string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Canonical lock order: events -> event_teams -> event_registrations
	var liveParticipationMode string
	var liveMinTeamSize int
	if err := tx.QueryRow(ctx, `
		SELECT participation_mode, min_team_size FROM events WHERE id = $1::uuid FOR SHARE
	`, ev.ID).Scan(&liveParticipationMode, &liveMinTeamSize); err != nil {
		return fmt.Errorf("lock event for ban: %w", err)
	}

	var leaderID string
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(leader_id::text, '') FROM event_teams WHERE id = $1::uuid AND event_id = $2::uuid FOR UPDATE
	`, teamID, ev.ID).Scan(&leaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTeamNotFound
		}
		return err
	}
	if !isOrganiser && leaderID != callerID {
		return ErrForbidden
	}
	activeRegID, _, err := findActiveTeamRegistrationTx(ctx, tx, teamID)
	if err != nil {
		return err
	}
	if !isOrganiser && activeRegID != "" {
		return ErrTeamLocked
	}
	if targetUserID == leaderID {
		return ErrCannotBanSelf
	}
	if activeRegID != "" && liveParticipationMode == ParticipationTeam {
		var isMember bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_team_members WHERE team_id = $1::uuid AND user_id = $2::uuid)`, teamID, targetUserID).Scan(&isMember); err != nil {
			return fmt.Errorf("check team membership before ban: %w", err)
		}
		if isMember {
			var memberCount int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1::uuid`, teamID).Scan(&memberCount); err != nil {
				return fmt.Errorf("count team members before ban: %w", err)
			}
			if memberCount-1 < liveMinTeamSize {
				return ErrTeamSizeOutOfBounds
			}
		}
	}

	// Remove from team if currently a member.
	_, _ = tx.Exec(ctx, `DELETE FROM event_team_members WHERE team_id = $1::uuid AND user_id = $2::uuid`, teamID, targetUserID)

	if _, err := tx.Exec(ctx, `
		INSERT INTO event_team_bans (team_id, user_id, banned_by, reason)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4)
		ON CONFLICT (team_id, user_id) DO UPDATE
		SET reason = EXCLUDED.reason, banned_by = EXCLUDED.banned_by, created_at = CURRENT_TIMESTAMP
	`, teamID, targetUserID, callerID, strings.TrimSpace(reason)); err != nil {
		return fmt.Errorf("insert team ban: %w", err)
	}
	return tx.Commit(ctx)
}

func (r *Repository) UnbanTeamMember(ctx context.Context, ev *Event, teamID, callerID string, isOrganiser bool, targetUserID string) error {
	var leaderID string
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(leader_id::text, '') FROM event_teams WHERE id = $1::uuid AND event_id = $2::uuid
	`, teamID, ev.ID).Scan(&leaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTeamNotFound
		}
		return err
	}
	if !isOrganiser && leaderID != callerID {
		return ErrForbidden
	}
	_, err = r.db.Exec(ctx, `DELETE FROM event_team_bans WHERE team_id = $1::uuid AND user_id = $2::uuid`, teamID, targetUserID)
	return err
}

func (r *Repository) ListTeamBans(ctx context.Context, ev *Event, teamID, callerID string, isOrganiser bool) ([]TeamBan, error) {
	var leaderID string
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(leader_id::text, '') FROM event_teams WHERE id = $1::uuid AND event_id = $2::uuid
	`, teamID, ev.ID).Scan(&leaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, err
	}
	if !isOrganiser && leaderID != callerID {
		return nil, ErrForbidden
	}

	rows, err := r.db.Query(ctx, `
		SELECT b.team_id::text, b.user_id::text, COALESCE(u.email, ''), COALESCE(u.name, ''),
		       b.banned_by::text, b.reason, b.created_at
		FROM event_team_bans b
		LEFT JOIN users u ON u.id = b.user_id
		WHERE b.team_id = $1::uuid
		ORDER BY b.created_at DESC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TeamBan, 0)
	for rows.Next() {
		var tb TeamBan
		if err := rows.Scan(&tb.TeamID, &tb.UserID, &tb.Email, &tb.Name, &tb.BannedBy, &tb.Reason, &tb.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, tb)
	}
	return out, rows.Err()
}

func (r *Repository) SetTeamLocked(ctx context.Context, ev *Event, teamID, callerID string, isOrganiser, locked bool) (bool, error) {
	var leaderID string
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(leader_id::text, '') FROM event_teams WHERE id = $1::uuid AND event_id = $2::uuid
	`, teamID, ev.ID).Scan(&leaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrTeamNotFound
		}
		return false, err
	}
	if !isOrganiser && leaderID != callerID {
		return false, ErrForbidden
	}

	var out bool
	err = r.db.QueryRow(ctx, `
		UPDATE event_teams
		SET is_locked = $3, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid AND event_id = $2::uuid
		RETURNING is_locked
	`, teamID, ev.ID, locked).Scan(&out)
	return out, err
}

func (r *Repository) RegenerateTeamJoinCode(ctx context.Context, ev *Event, teamID, callerID string, isOrganiser bool) (string, error) {
	var leaderID string
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(leader_id::text, '') FROM event_teams WHERE id = $1::uuid AND event_id = $2::uuid
	`, teamID, ev.ID).Scan(&leaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrTeamNotFound
		}
		return "", err
	}
	if !isOrganiser && leaderID != callerID {
		return "", ErrForbidden
	}

	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	for attempt := 0; attempt < 5; attempt++ {
		buf := make([]byte, 8)
		for i := range buf {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				return "", fmt.Errorf("generate join code: %w", err)
			}
			buf[i] = alphabet[n.Int64()]
		}
		code := string(buf)
		var out string
		err := r.db.QueryRow(ctx, `
			UPDATE event_teams
			SET join_code = $3, updated_at = CURRENT_TIMESTAMP
			WHERE id = $1::uuid AND event_id = $2::uuid
			RETURNING join_code
		`, teamID, ev.ID, code).Scan(&out)
		if err == nil {
			return out, nil
		}
	}
	return "", fmt.Errorf("failed to generate unique join code")
}

// --- Service helper ---

func (s *Service) resolveTeamModContext(ctx context.Context, festSlug, eventSlug, callerID, callerEmail string) (*Event, bool, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return nil, false, err
	}
	isOrg := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	if !isOrg {
		if ok, _ := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, callerID); ok {
			isOrg = true
		}
	}
	return ev, isOrg, nil
}

// --- Handlers ---

func (h *Handler) HandleBanTeamMember(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	teamID := chi.URLParam(r, "teamId")
	targetUserID := chi.URLParam(r, "userId")
	if _, err := uuid.Parse(teamID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid team id")
		return
	}
	if _, err := uuid.Parse(targetUserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req BanTeamMemberRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	ev, isOrg, err := h.service.resolveTeamModContext(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	if err := h.service.repo.BanTeamMember(r.Context(), ev, teamID, claims.UserID, isOrg, targetUserID, req.Reason); err != nil {
		writeTeamModErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "banned"})
}

func (h *Handler) HandleUnbanTeamMember(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	teamID := chi.URLParam(r, "teamId")
	targetUserID := chi.URLParam(r, "userId")
	if _, err := uuid.Parse(teamID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid team id")
		return
	}
	if _, err := uuid.Parse(targetUserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user id")
		return
	}
	ev, isOrg, err := h.service.resolveTeamModContext(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	if err := h.service.repo.UnbanTeamMember(r.Context(), ev, teamID, claims.UserID, isOrg, targetUserID); err != nil {
		writeTeamModErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "unbanned"})
}

func (h *Handler) HandleListTeamBans(w http.ResponseWriter, r *http.Request) {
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
	ev, isOrg, err := h.service.resolveTeamModContext(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	bans, err := h.service.repo.ListTeamBans(r.Context(), ev, teamID, claims.UserID, isOrg)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"bans": bans})
}

func (h *Handler) HandleLockTeam(w http.ResponseWriter, r *http.Request) {
	h.handleSetTeamLocked(w, r, true)
}

func (h *Handler) HandleUnlockTeam(w http.ResponseWriter, r *http.Request) {
	h.handleSetTeamLocked(w, r, false)
}

func (h *Handler) handleSetTeamLocked(w http.ResponseWriter, r *http.Request, locked bool) {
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
	ev, isOrg, err := h.service.resolveTeamModContext(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	out, err := h.service.repo.SetTeamLocked(r.Context(), ev, teamID, claims.UserID, isOrg, locked)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]bool{"is_locked": out})
}

func (h *Handler) HandleRegenerateJoinCode(w http.ResponseWriter, r *http.Request) {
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
	ev, isOrg, err := h.service.resolveTeamModContext(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	code, err := h.service.repo.RegenerateTeamJoinCode(r.Context(), ev, teamID, claims.UserID, isOrg)
	if err != nil {
		writeTeamModErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"join_code": code})
}

func writeTeamModErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBannedFromTeam):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrCannotBanSelf):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		writeServiceError(w, err)
	}
}
