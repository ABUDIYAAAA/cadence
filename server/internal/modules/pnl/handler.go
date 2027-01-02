package pnl

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) HandleList(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	filter := ListFilter{
		EntryType:           strings.ToLower(strings.TrimSpace(q.Get("entry_type"))),
		Category:            strings.TrimSpace(q.Get("category")),
		TaskID:              strings.TrimSpace(q.Get("task_id")),
		ReimbursementStatus: strings.ToLower(strings.TrimSpace(q.Get("reimbursement_status"))),
		Limit:               limit,
		Offset:              offset,
	}
	if filter.TaskID != "" {
		if _, err := uuid.Parse(filter.TaskID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid task_id")
			return
		}
	}
	entries, lim, off, err := h.service.List(r.Context(), chi.URLParam(r, "slug"), userID, filter)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, EntriesResponse{Entries: entries, Limit: lim, Offset: off})
}

func (h *Handler) HandleSummary(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	summary, err := h.service.Summary(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, summary)
}

func (h *Handler) HandleGet(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entryID := chi.URLParam(r, "entryId")
	if _, err := uuid.Parse(entryID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid entry id")
		return
	}
	entry, err := h.service.Get(r.Context(), chi.URLParam(r, "slug"), entryID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, entry)
}

func (h *Handler) HandleCreate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateEntryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	entry, err := h.service.Create(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, entry)
}

func (h *Handler) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entryID := chi.URLParam(r, "entryId")
	if _, err := uuid.Parse(entryID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid entry id")
		return
	}
	var req UpdateEntryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	entry, err := h.service.Update(r.Context(), chi.URLParam(r, "slug"), entryID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, entry)
}

func (h *Handler) HandleListPendingBudgetItems(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sourceType := r.URL.Query().Get("source_type")
	items, err := h.service.ListPendingBudgetItems(r.Context(), chi.URLParam(r, "slug"), userID, sourceType)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"budget_items": items})
}

func (h *Handler) HandleReverseBudgetApproval(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entryID := chi.URLParam(r, "entryId")
	if _, err := uuid.Parse(entryID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid entry id")
		return
	}
	var req struct {
		Reason string `json:"reason,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	res, err := h.service.ReverseBudgetApproval(r.Context(), chi.URLParam(r, "slug"), entryID, userID, req.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func (h *Handler) HandleDelete(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entryID := chi.URLParam(r, "entryId")
	if _, err := uuid.Parse(entryID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid entry id")
		return
	}
	if err := h.service.Delete(r.Context(), chi.URLParam(r, "slug"), entryID, userID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "P&L entry deleted"})
}

func writeError(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		utils.ErrorJSON(w, http.StatusConflict, "a conflicting P&L entry already exists")
		return
	}
	switch {
	case errors.Is(err, fests.ErrFestNotFound), errors.Is(err, ErrEntryNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, fests.ErrForbidden), errors.Is(err, ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrLinkedBudgetItem):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidEntryType),
		errors.Is(err, ErrInvalidTitle),
		errors.Is(err, ErrInvalidAmount),
		errors.Is(err, ErrInvalidReimbursement),
		errors.Is(err, utils.ErrInvalidURLScheme):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
