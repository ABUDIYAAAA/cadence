package checkins

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) HandleGetMyTicket(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	resp, err := h.service.GetMyTicket(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleListAvailableGates(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	gates, err := h.service.ListAvailableSelfCheckinGates(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"gates": gates})
}

func (h *Handler) HandleSelfCheckin(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req SelfCheckinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.SelfCheckin(r.Context(), chi.URLParam(r, "slug"), userID, strings.TrimSpace(req.GateID), req.Code)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleListGates(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	gates, err := h.service.ListGates(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"gates": gates})
}

func (h *Handler) HandleCreateGate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateGateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	gate, err := h.service.CreateGate(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, gate)
}

func (h *Handler) HandleUpdateGate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateGateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	gate, err := h.service.UpdateGate(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, gate)
}

func (h *Handler) HandleDeleteGate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteGate(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleGetGateCode(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	resp, err := h.service.GetGateCode(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleRegenerateGateCode(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	resp, err := h.service.RegenerateGateCode(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleScanTicket(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req ScanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.ScanTicket(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID, req.Ticket)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleFestAnalytics(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	resp, err := h.service.FestAnalytics(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleGateAnalytics(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	resp, err := h.service.GateAnalytics(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleListRecords(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	recs, err := h.service.ListRecords(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID, strings.TrimSpace(q.Get("search")), limit, offset)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"records": recs})
}

func (h *Handler) HandleExportGateCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	gate, cur, err := h.service.OpenGateCSVExport(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "gateId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	defer cur.Close()

	safeName := utils.SanitizeFilePart(gate.Name)
	if safeName == "export" && gate.ID != "" {
		safeName = utils.SanitizeFilePart(gate.ID)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="checkins-%s.csv"`, safeName))
	w.WriteHeader(http.StatusOK)

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"gate_name", "user_name", "email", "team_name", "method", "scanned_by", "checked_in_at"})
	written := 0
	if err := cur.ForEach(func(rec Record) error {
		if err := cw.Write(utils.SanitizeCSVRow([]string{
			gate.Name,
			rec.UserName,
			rec.UserEmail,
			rec.TeamName,
			rec.Method,
			rec.ScannerName,
			rec.CheckedInAt.UTC().Format(time.RFC3339),
		})); err != nil {
			return err
		}
		written++
		if written%256 == 0 {
			cw.Flush()
		}
		return nil
	}); err != nil {
		slog.Warn("check-in CSV export stream aborted mid-response",
			slog.String("gate_id", gate.ID),
			slog.Int("rows_written", written),
			slog.Any("error", err),
		)
	}
	cw.Flush()
}

func (h *Handler) HandleListGateStaff(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	gateID := chi.URLParam(r, "gateId")
	if _, err := uuid.Parse(gateID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid gate id")
		return
	}
	staff, err := h.service.ListGateStaff(r.Context(), chi.URLParam(r, "slug"), gateID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"staff": staff})
}

func (h *Handler) HandleAssignGateStaff(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	gateID := chi.URLParam(r, "gateId")
	if _, err := uuid.Parse(gateID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid gate id")
		return
	}
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.UserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user id")
		return
	}
	staff, err := h.service.AssignGateStaff(r.Context(), chi.URLParam(r, "slug"), gateID, req.UserID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"staff": staff})
}

func (h *Handler) HandleRemoveGateStaff(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	gateID := chi.URLParam(r, "gateId")
	if _, err := uuid.Parse(gateID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid gate id")
		return
	}
	targetUserID := chi.URLParam(r, "userId")
	if _, err := uuid.Parse(targetUserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if err := h.service.RemoveGateStaff(r.Context(), chi.URLParam(r, "slug"), gateID, targetUserID, userID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "gate staff removed"})
}

func (h *Handler) HandleReverseRecord(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	recordID := chi.URLParam(r, "recordId")
	if _, err := uuid.Parse(recordID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid record id")
		return
	}
	var req struct {
		Reason string `json:"reason,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if err := h.service.ReverseRecord(r.Context(), chi.URLParam(r, "slug"), recordID, userID, req.Reason); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "check-in record reversed"})
}

func writeError(w http.ResponseWriter, err error) {
	var prereqErr *PrerequisiteNotMetError
	if errors.As(err, &prereqErr) {
		utils.JSON(w, http.StatusConflict, map[string]any{
			"error":              prereqErr.Error(),
			"required_gate_id":   prereqErr.RequiredGateID,
			"required_gate_name": prereqErr.RequiredGateName,
		})
		return
	}

	switch {
	case errors.Is(err, ErrGateNotFound), errors.Is(err, ErrRecordNotFound), errors.Is(err, fests.ErrFestNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden), errors.Is(err, fests.ErrForbidden), errors.Is(err, ErrWrongFestTicket):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrTooManyAttempts):
		utils.ErrorJSON(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, ErrGateInactive),
		errors.Is(err, ErrGateClosed),
		errors.Is(err, ErrSelfCheckinOff),
		errors.Is(err, ErrPrerequisiteCycle):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidGateName),
		errors.Is(err, ErrInvalidScanMode),
		errors.Is(err, ErrInvalidGateWindow),
		errors.Is(err, ErrInvalidCodeMode),
		errors.Is(err, ErrInvalidTicket),
		errors.Is(err, ErrInvalidGateCode),
		errors.Is(err, ErrTeamEventRequired),
		errors.Is(err, ErrNotInTeam):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
