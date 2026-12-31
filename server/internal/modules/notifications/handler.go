package notifications

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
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

func (h *Handler) HandleList(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()
	unreadOnly := strings.EqualFold(strings.TrimSpace(q.Get("unread")), "true")
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))

	resp, err := h.service.List(r.Context(), userID, unreadOnly, limit, offset)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to load notifications")
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleMarkRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid notification id")
		return
	}
	if err := h.service.MarkRead(r.Context(), userID, id); err != nil {
		if errors.Is(err, ErrNotificationNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, err.Error())
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to update notification")
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "marked as read"})
}

func (h *Handler) HandleMarkAllRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.MarkAllRead(r.Context(), userID); err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to mark all read")
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "all notifications marked as read"})
}

func (h *Handler) HandleGetPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	prefs, err := h.service.GetPreferences(r.Context(), userID)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to load notification preferences")
		return
	}
	utils.JSON(w, http.StatusOK, prefs)
}

func (h *Handler) HandleUpdatePreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdatePreferencesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	prefs, err := h.service.UpdatePreferences(r.Context(), userID, req)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to update notification preferences")
		return
	}
	utils.JSON(w, http.StatusOK, prefs)
}
