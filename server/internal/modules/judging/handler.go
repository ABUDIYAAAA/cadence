package judging

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

const maxImportBytes = 5 << 20 // 5 MiB

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// --- Fest-level Judge Endpoints ---

func (h *Handler) HandleListFestJudges(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	judges, err := h.service.ListFestJudges(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"judges": judges})
}

func (h *Handler) HandleListMyPanels(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	panels, err := h.service.ListMyPanels(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"panels": panels})
}

// --- Tracks ---

func (h *Handler) HandleListTracks(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	tracks, err := h.service.ListTracks(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"tracks": tracks})
}

func (h *Handler) HandleCreateTrack(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateTrackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tr, err := h.service.CreateTrack(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, tr)
}

func (h *Handler) HandleUpdateTrack(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateTrackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tr, err := h.service.UpdateTrack(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, tr)
}

func (h *Handler) HandleDeleteTrack(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteTrack(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleListTrackEntries(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entries, err := h.service.ListTrackEntries(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (h *Handler) HandleAssignTrackEntries(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AssignEntriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.AssignTrackEntries(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleRemoveTrackEntry(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.RemoveTrackEntry(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), chi.URLParam(r, "entryId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleImportSingleTrack(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	raw, err := readUploadBody(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	col := strings.TrimSpace(r.URL.Query().Get("column"))
	res, err := h.service.ImportSingleTrackEntries(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID, raw, col)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleImportMultiTrack(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	raw, err := readUploadBody(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	res, err := h.service.ImportMultiTrackEntries(
		r.Context(),
		chi.URLParam(r, "slug"),
		chi.URLParam(r, "eventSlug"),
		userID,
		raw,
		strings.TrimSpace(q.Get("entry_column")),
		strings.TrimSpace(q.Get("track_column")),
	)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleAssignTracksFromForm(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AssignTracksFromFormRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.AssignTracksFromForm(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

// --- Rounds ---

func (h *Handler) HandleListRounds(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var trackID *string
	if t := strings.TrimSpace(r.URL.Query().Get("track_id")); t != "" {
		trackID = &t
	}
	rounds, err := h.service.ListRounds(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, trackID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"rounds": rounds})
}

func (h *Handler) HandleCreateRound(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateRoundRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rd, err := h.service.CreateRound(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, rd)
}

func (h *Handler) HandleUpdateRound(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateRoundRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rd, err := h.service.UpdateRound(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, rd)
}

func (h *Handler) HandleDeleteRound(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteRound(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Panels & Judges ---

func (h *Handler) HandleListPanels(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	panels, err := h.service.ListPanels(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"panels": panels})
}

func (h *Handler) HandleCreatePanel(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreatePanelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p, err := h.service.CreatePanel(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, p)
}

func (h *Handler) HandleUpdatePanel(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdatePanelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p, err := h.service.UpdatePanel(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, p)
}

func (h *Handler) HandleDeletePanel(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeletePanel(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleCopyPanels(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CopyPanelsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	panels, err := h.service.CopyPanelsFromRound(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), req.SourceRoundID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"panels": panels})
}

func (h *Handler) HandleAssignPanelJudges(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AssignJudgesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	panel, err := h.service.AssignPanelJudges(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, panel)
}

func (h *Handler) HandleRemovePanelJudge(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.RemovePanelJudge(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), chi.URLParam(r, "userId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Panel Entries & Distribution ---

func (h *Handler) HandleListPanelEntries(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entries, err := h.service.ListPanelEntries(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (h *Handler) HandleAssignPanelEntries(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AssignEntriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	entries, err := h.service.AssignPanelEntries(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (h *Handler) HandleRemovePanelEntry(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.RemovePanelEntry(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), chi.URLParam(r, "panelId"), chi.URLParam(r, "entryId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleAutoDistribute(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AutoDistributeRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	res, err := h.service.AutoDistributeEntries(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

// readUploadBody supports both multipart/form-data (`file` field) and raw text/csv bodies.
func readUploadBody(r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxImportBytes+1)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxImportBytes); err != nil {
			return nil, ErrInvalidImportData
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			return nil, ErrInvalidImportData
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxImportBytes+1))
		if err != nil || int64(len(data)) > maxImportBytes {
			return nil, ErrInvalidImportData
		}
		return data, nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxImportBytes+1))
	if err != nil || int64(len(data)) > maxImportBytes {
		return nil, ErrInvalidImportData
	}
	return data, nil
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound),
		errors.Is(err, ErrEventNotFound),
		errors.Is(err, ErrTrackNotFound),
		errors.Is(err, ErrRoundNotFound),
		errors.Is(err, ErrPanelNotFound),
		errors.Is(err, ErrEntryNotFound),
		errors.Is(err, ErrFormNotFound),
		errors.Is(err, ErrRubricNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden), errors.Is(err, fests.ErrForbidden), errors.Is(err, ErrLeaderboardNotPublic):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrDuplicateTrackName),
		errors.Is(err, ErrDuplicatePanelName),
		errors.Is(err, ErrRoundNotActive),
		errors.Is(err, ErrLineupNotPublished),
		errors.Is(err, ErrScoresLocked):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidTrackName),
		errors.Is(err, ErrInvalidRoundName),
		errors.Is(err, ErrInvalidPanelName),
		errors.Is(err, ErrInvalidRoundType),
		errors.Is(err, ErrInvalidRoundStatus),
		errors.Is(err, ErrNotJudgeRole),
		errors.Is(err, ErrCrossEventReference),
		errors.Is(err, ErrInvalidSubject),
		errors.Is(err, ErrEntryNotConfirmed),
		errors.Is(err, ErrNoPanelsToDistribute),
		errors.Is(err, ErrInvalidImportData),
		errors.Is(err, ErrSameRoundCopy),
		errors.Is(err, ErrInvalidRubric),
		errors.Is(err, ErrInvalidScoringMode),
		errors.Is(err, ErrInvalidQueueStatus),
		errors.Is(err, ErrInvalidScoreValue),
		errors.Is(err, ErrMissingRequiredScore),
		errors.Is(err, ErrInvalidLeaderboardCfg):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
