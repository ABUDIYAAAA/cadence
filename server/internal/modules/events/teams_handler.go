package events

import (
	"encoding/json"
	"net/http"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (h *Handler) HandleListTeams(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	teams, err := h.service.ListTeams(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email, r.URL.Query().Get("status"), false)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]TeamResponse, 0, len(teams))
	for _, t := range teams {
		out = append(out, toTeamResponse(t))
	}
	utils.JSON(w, http.StatusOK, TeamsResponse{Teams: out})
}

func (h *Handler) HandleMyTeams(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	teams, err := h.service.ListTeams(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email, "", true)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]TeamResponse, 0, len(teams))
	for _, t := range teams {
		out = append(out, toTeamResponse(t))
	}
	utils.JSON(w, http.StatusOK, TeamsResponse{Teams: out})
}

func (h *Handler) HandleCreateTeam(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	team, err := h.service.CreateTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toTeamResponse(*team))
}

func (h *Handler) HandleJoinTeam(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req JoinTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	team, err := h.service.JoinTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email, req.JoinCode)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTeamResponse(*team))
}

func (h *Handler) HandleGetTeam(w http.ResponseWriter, r *http.Request) {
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
	team, err := h.service.GetTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTeamResponse(*team))
}

func (h *Handler) HandleLeaveTeam(w http.ResponseWriter, r *http.Request) {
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
	disbanded, err := h.service.LeaveTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if disbanded {
		utils.JSON(w, http.StatusOK, map[string]any{"message": "team disbanded", "disbanded": true})
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"message": "left team", "disbanded": false})
}

func (h *Handler) HandleKickTeamMember(w http.ResponseWriter, r *http.Request) {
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
	targetUserID := chi.URLParam(r, "userId")
	if _, err := uuid.Parse(targetUserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if err := h.service.KickTeamMember(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, claims.Email, targetUserID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "member removed from team"})
}

func (h *Handler) HandleTransferLeadership(w http.ResponseWriter, r *http.Request) {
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
	var req TransferLeaderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.UserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	team, err := h.service.TransferTeamLeadership(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, claims.Email, req.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTeamResponse(*team))
}

func (h *Handler) HandleDisbandTeam(w http.ResponseWriter, r *http.Request) {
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
	if err := h.service.DisbandTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, claims.Email); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "team disbanded"})
}

func (h *Handler) HandleReviewTeam(w http.ResponseWriter, r *http.Request) {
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
	var req ReviewTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	team, err := h.service.ReviewTeam(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), teamID, claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTeamResponse(*team))
}

func toTeamResponse(t Team) TeamResponse {
	members := make([]TeamMemberResponse, 0, len(t.Members))
	for _, m := range t.Members {
		members = append(members, TeamMemberResponse{
			UserID:   m.UserID,
			Email:    m.Email,
			Name:     m.Name,
			IsLeader: m.IsLeader,
			JoinedAt: m.JoinedAt,
		})
	}
	return TeamResponse{
		ID:              t.ID,
		EventID:         t.EventID,
		Name:            t.Name,
		JoinCode:        t.JoinCode,
		LeaderID:        t.LeaderID,
		Status:          t.Status,
		RejectionReason: t.RejectionReason,
		ReviewedBy:      t.ReviewedBy,
		ReviewedAt:      t.ReviewedAt,
		Members:         members,
		CreatedAt:       t.CreatedAt,
		UpdatedAt:       t.UpdatedAt,
	}
}
