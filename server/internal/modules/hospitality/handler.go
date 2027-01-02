package hospitality

import (
	"encoding/json"
	"errors"
	"net/http"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func requireUUIDParam(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	val := chi.URLParam(r, name)
	if _, err := uuid.Parse(val); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid "+name)
		return "", false
	}
	return val, true
}

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// --- Guests ---

func (h *Handler) HandleListGuests(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	guests, err := h.service.ListGuests(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"guests": guests})
}

func (h *Handler) HandleGetGuest(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	guestID, ok := requireUUIDParam(w, r, "guestId")
	if !ok {
		return
	}
	guest, err := h.service.GetGuest(r.Context(), chi.URLParam(r, "slug"), guestID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, guest)
}

func (h *Handler) HandleCreateGuest(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateGuestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	guest, err := h.service.CreateGuest(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, guest)
}

func (h *Handler) HandleUpdateGuest(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateGuestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	guestID, ok := requireUUIDParam(w, r, "guestId")
	if !ok {
		return
	}
	guest, err := h.service.UpdateGuest(r.Context(), chi.URLParam(r, "slug"), guestID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, guest)
}

func (h *Handler) HandleDeleteGuest(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	guestID, ok := requireUUIDParam(w, r, "guestId")
	if !ok {
		return
	}
	if err := h.service.DeleteGuest(r.Context(), chi.URLParam(r, "slug"), guestID, userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- POCs ---

func (h *Handler) HandleAssignPOC(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AssignPOCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	poc, err := h.service.AssignPOC(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, poc)
}

func (h *Handler) HandleUpdatePOC(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdatePOCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	poc, err := h.service.UpdatePOC(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "pocId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, poc)
}

func (h *Handler) HandleRemovePOC(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.RemovePOC(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "pocId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Timeline ---

func (h *Handler) HandleListTimeline(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListTimeline(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) HandleCreateTimelineItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateTimelineItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, err := h.service.CreateTimelineItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, item)
}

func (h *Handler) HandleUpdateTimelineItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateTimelineItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, err := h.service.UpdateTimelineItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "itemId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, item)
}

func (h *Handler) HandleDeleteTimelineItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteTimelineItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "itemId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Budget Items ---

func (h *Handler) HandleListGuestBudgetItems(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListGuestBudgetItems(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"budget_items": items})
}

func (h *Handler) HandleListPendingBudgetItems(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListPendingBudgetItems(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"budget_items": items})
}

func (h *Handler) HandleCreateBudgetItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateBudgetItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, err := h.service.CreateBudgetItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, item)
}

func (h *Handler) HandleUpdateBudgetItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateBudgetItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, err := h.service.UpdateBudgetItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "itemId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, item)
}

func (h *Handler) HandleDeleteBudgetItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteBudgetItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "itemId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleApproveBudgetItem(w http.ResponseWriter, r *http.Request) {
	h.reviewBudget(w, r, BudgetStatusApproved)
}

func (h *Handler) HandleRequestRevisionBudgetItem(w http.ResponseWriter, r *http.Request) {
	h.reviewBudget(w, r, BudgetStatusNeedsRevision)
}

func (h *Handler) HandleRejectBudgetItem(w http.ResponseWriter, r *http.Request) {
	h.reviewBudget(w, r, BudgetStatusRejected)
}

func (h *Handler) reviewBudget(w http.ResponseWriter, r *http.Request, decision string) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req ReviewBudgetItemRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	item, err := h.service.ReviewBudgetItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "guestId"), chi.URLParam(r, "itemId"), userID, decision, req.Comment)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, item)
}

func (h *Handler) HandleGenerateGuestTasks(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	guestID := chi.URLParam(r, "guestId")
	if _, err := uuid.Parse(guestID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid guest id")
		return
	}
	res, err := h.service.GenerateTasksFromGuest(r.Context(), chi.URLParam(r, "slug"), guestID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound),
		errors.Is(err, ErrGuestNotFound),
		errors.Is(err, ErrPOCNotFound),
		errors.Is(err, ErrTimelineItemNotFound),
		errors.Is(err, ErrBudgetItemNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden), errors.Is(err, fests.ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrDuplicatePOC),
		errors.Is(err, ErrBudgetAlreadyApproved),
		errors.Is(err, ErrBudgetNotReviewable):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrPOCNotEligible),
		errors.Is(err, ErrInvalidGuestName),
		errors.Is(err, ErrInvalidGuestStatus),
		errors.Is(err, ErrInvalidTimelineTitle),
		errors.Is(err, ErrInvalidTimelineStatus),
		errors.Is(err, ErrInvalidTimelineTime),
		errors.Is(err, ErrInvalidBudgetTitle),
		errors.Is(err, ErrInvalidBudgetEntryType),
		errors.Is(err, ErrInvalidBudgetAmount),
		errors.Is(err, utils.ErrInvalidURLScheme):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
