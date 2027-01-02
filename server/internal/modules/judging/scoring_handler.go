package judging

import (
	"encoding/json"
	"net/http"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// --- Rubrics ---

func (h *Handler) HandleGetRubric(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	rub, err := h.service.GetRubric(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, rub)
}

func (h *Handler) HandleDeleteRubric(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteRubric(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleUpsertRubric(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpsertRubricRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rub, err := h.service.UpsertRubric(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, rub)
}

func (h *Handler) HandleCopyRubric(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CopyRubricRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rub, err := h.service.CopyRubricFromRound(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), req.SourceRoundID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, rub)
}

// --- Round Transfer ---

func (h *Handler) HandleAdvanceEntries(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AdvanceEntriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.AdvanceEntriesToRound(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

// --- Lineup & Queue ---

func (h *Handler) HandleGetRoundLineup(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetRoundLineup(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleGetMyLineup(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetMyLineup(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleReorderQueue(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req ReorderQueueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.service.ReorderPanelQueue(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID, req); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleUpdateQueueStatus(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateQueueStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.service.UpdatePanelEntryQueueStatus(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), chi.URLParam(r, "entryId"), userID, req); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Judge Scoring ---

func (h *Handler) HandleListPanelScorecards(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.ListPanelScorecards(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleStartScoringEntry(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sc, err := h.service.StartScoringEntry(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), chi.URLParam(r, "entryId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, sc)
}

func (h *Handler) HandleSubmitScorecard(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SubmitScorecardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sc, err := h.service.SubmitScorecard(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), chi.URLParam(r, "entryId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, sc)
}

// --- Analytics & Leaderboards ---

func (h *Handler) HandleGetRoundAnalytics(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetRoundAnalytics(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleGetRoundLeaderboard(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetRoundLeaderboard(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleGetTrackLeaderboard(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetTrackLeaderboard(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleRotatePublicLeaderboardToken(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	token, err := h.service.RotatePublicLeaderboardToken(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{
		"token": token,
		"path":  "/api/v3/public/judging/leaderboards/" + token,
	})
}

func (h *Handler) HandlePublicLeaderboard(w http.ResponseWriter, r *http.Request) {
	res, err := h.service.GetPublicLeaderboardByToken(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}
