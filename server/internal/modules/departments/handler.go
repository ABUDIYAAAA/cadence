package departments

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
	depts, err := h.service.List(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"departments": depts})
}

func (h *Handler) HandleAnalytics(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	analytics, err := h.service.Analytics(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"analytics": analytics})
}

func (h *Handler) HandleGet(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deptID := chi.URLParam(r, "deptId")
	if _, err := uuid.Parse(deptID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid department id")
		return
	}
	dept, err := h.service.Get(r.Context(), chi.URLParam(r, "slug"), deptID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, dept)
}

func (h *Handler) HandleCreate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateDepartmentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	dept, err := h.service.Create(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, dept)
}

func (h *Handler) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deptID := chi.URLParam(r, "deptId")
	if _, err := uuid.Parse(deptID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid department id")
		return
	}
	var req UpdateDepartmentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	dept, err := h.service.Update(r.Context(), chi.URLParam(r, "slug"), deptID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, dept)
}

func (h *Handler) HandleDelete(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deptID := chi.URLParam(r, "deptId")
	if _, err := uuid.Parse(deptID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid department id")
		return
	}
	if err := h.service.Delete(r.Context(), chi.URLParam(r, "slug"), deptID, userID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) HandleUpsertMember(w http.ResponseWriter, r *http.Request) {
	actorID, ok := auth.GetUserID(r.Context())
	if !ok || actorID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deptID := chi.URLParam(r, "deptId")
	if _, err := uuid.Parse(deptID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid department id")
		return
	}
	var req UpsertMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.MemberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member_id")
		return
	}
	if err := h.service.UpsertMember(r.Context(), chi.URLParam(r, "slug"), deptID, actorID, req); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) HandleUpdateMemberHead(w http.ResponseWriter, r *http.Request) {
	actorID, ok := auth.GetUserID(r.Context())
	if !ok || actorID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deptID := chi.URLParam(r, "deptId")
	memberID := chi.URLParam(r, "memberId")
	if _, err := uuid.Parse(deptID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid department id")
		return
	}
	if _, err := uuid.Parse(memberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member id")
		return
	}
	var req UpdateMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if err := h.service.UpdateMemberHead(r.Context(), chi.URLParam(r, "slug"), deptID, memberID, actorID, req.IsHead); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) HandleRemoveMember(w http.ResponseWriter, r *http.Request) {
	actorID, ok := auth.GetUserID(r.Context())
	if !ok || actorID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deptID := chi.URLParam(r, "deptId")
	memberID := chi.URLParam(r, "memberId")
	if _, err := uuid.Parse(deptID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid department id")
		return
	}
	if _, err := uuid.Parse(memberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member id")
		return
	}
	if err := h.service.RemoveMember(r.Context(), chi.URLParam(r, "slug"), deptID, memberID, actorID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound), errors.Is(err, ErrDepartmentNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, fests.ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrSlugTaken):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidName), errors.Is(err, ErrInvalidMember):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
