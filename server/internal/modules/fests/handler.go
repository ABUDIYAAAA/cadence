package fests

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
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

func (h *Handler) HandleCheckSlug(w http.ResponseWriter, r *http.Request) {
	rawSlug := r.URL.Query().Get("slug")
	resp, err := h.service.CheckSlug(r.Context(), rawSlug)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to check slug")
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleCreateFest(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req CreateFestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	fest, err := h.service.CreateFest(r.Context(), claims.UserID, claims.Email, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toFestResponse(*fest))
}

func (h *Handler) HandleMyFests(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	items, err := h.service.ListMyFests(r.Context(), userID)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to load fests")
		return
	}

	resp := make([]MyFestResponse, 0, len(items))
	for _, it := range items {
		groups := it.Groups
		if groups == nil {
			groups = []string{}
		}
		perms := it.Permissions
		if perms == nil {
			perms = []string{}
		}
		resp = append(resp, MyFestResponse{
			FestResponse: toFestResponse(it.Fest),
			IsOwner:      it.IsOwner,
			IsOrganiser:  it.IsOrganiser,
			Groups:       groups,
			Permissions:  perms,
		})
	}
	utils.JSON(w, http.StatusOK, MyFestsResponse{Fests: resp})
}

func (h *Handler) HandleGetFest(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	fest, err := h.service.GetFest(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toFestResponse(*fest))
}

func (h *Handler) HandleUpdateFest(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req UpdateFestRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		_, req.HasStart = raw["start_date"]
		_, req.HasEnd = raw["end_date"]
	}

	fest, err := h.service.UpdateFest(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toFestResponse(*fest))
}

func (h *Handler) HandleGetPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	prefs, err := h.service.GetPreferences(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toFestPreferencesResponse(*prefs))
}

func (h *Handler) HandleUpdatePreferences(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req UpdateFestPreferencesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	prefs, err := h.service.UpdatePreferences(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toFestPreferencesResponse(*prefs))
}

func (h *Handler) HandleActivateFest(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fest, err := h.service.ActivateFest(r.Context(), chi.URLParam(r, "slug"), claims.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, fest)
}

func (h *Handler) HandleArchiveFest(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fest, err := h.service.ArchiveFest(r.Context(), chi.URLParam(r, "slug"), claims.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, fest)
}

func (h *Handler) HandleRestoreFest(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fest, err := h.service.RestoreFest(r.Context(), chi.URLParam(r, "slug"), claims.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, fest)
}

func (h *Handler) HandleDeleteFest(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	if err := h.service.DeleteFest(r.Context(), chi.URLParam(r, "slug"), claims.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "fest deleted"})
}

func (h *Handler) HandleUploadLogo(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	rawBytes, err := media.ReadMultipartImage(w, r, "logo")
	if err != nil {
		if errors.Is(err, media.ErrImageTooLarge) {
			utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	resp, err := h.service.QueueLogoUpload(r.Context(), chi.URLParam(r, "slug"), claims.UserID, rawBytes)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusAccepted, resp)
}

func (h *Handler) HandleListGroups(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	groups, err := h.service.ListGroups(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	out := make([]GroupResponse, 0, len(groups))
	for _, g := range groups {
		out = append(out, toGroupResponse(g))
	}
	utils.JSON(w, http.StatusOK, GroupsResponse{Groups: out})
}

func (h *Handler) HandleListPermissions(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	perms, err := h.service.ListPermissions(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	categories := make([]PermissionCategoryResponse, 0)
	byCat := make(map[string]int)
	for _, p := range perms {
		idx, exists := byCat[p.Category]
		if !exists {
			idx = len(categories)
			byCat[p.Category] = idx
			categories = append(categories, PermissionCategoryResponse{
				Key:         p.Category,
				Label:       p.CategoryLabel,
				Permissions: make([]PermissionResponse, 0),
			})
		}
		categories[idx].Permissions = append(categories[idx].Permissions, PermissionResponse{
			Key:         p.Key,
			Description: p.Description,
		})
	}
	utils.JSON(w, http.StatusOK, PermissionsResponse{Categories: categories})
}

func (h *Handler) HandleListRoles(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	groups, err := h.service.ListGroups(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	out := make([]GroupResponse, 0, len(groups))
	for _, g := range groups {
		out = append(out, toGroupResponse(g))
	}
	utils.JSON(w, http.StatusOK, RolesResponse{Roles: out})
}

func (h *Handler) HandleCreateRole(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req CreateRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	role, err := h.service.CreateRole(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toGroupResponse(*role))
}

func (h *Handler) HandleUpdateRole(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	roleID := chi.URLParam(r, "roleId")
	if _, err := uuid.Parse(roleID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid role id")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req UpdateRoleRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		_, req.HasPermissions = raw["permissions"]
	}

	role, err := h.service.UpdateRole(r.Context(), chi.URLParam(r, "slug"), roleID, claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toGroupResponse(*role))
}

func (h *Handler) HandleDeleteRole(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	roleID := chi.URLParam(r, "roleId")
	if _, err := uuid.Parse(roleID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid role id")
		return
	}

	if err := h.service.DeleteRole(r.Context(), chi.URLParam(r, "slug"), roleID, claims.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "role deleted"})
}

func (h *Handler) HandleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	q := r.URL.Query()
	filter := AuditLogFilter{
		Action:     strings.TrimSpace(q.Get("action")),
		TargetType: strings.TrimSpace(q.Get("target_type")),
	}
	if actorID := strings.TrimSpace(q.Get("actor_id")); actorID != "" {
		if _, err := uuid.Parse(actorID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid actor_id")
			return
		}
		filter.ActorID = actorID
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v <= 0 {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid limit")
			return
		}
		filter.Limit = v
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		v, err := strconv.Atoi(rawOffset)
		if err != nil || v < 0 {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid offset")
			return
		}
		filter.Offset = v
	}
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid from timestamp; expected RFC3339")
			return
		}
		filter.From = &t
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid to timestamp; expected RFC3339")
			return
		}
		filter.To = &t
	}

	filter.ActionPrefix = strings.TrimSpace(q.Get("action_prefix"))
	entries, total, limit, offset, err := h.service.ListAuditLogs(r.Context(), chi.URLParam(r, "slug"), userID, filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	logs := make([]AuditLogResponse, 0, len(entries))
	for _, e := range entries {
		var meta json.RawMessage
		if len(e.Metadata) > 0 {
			meta = json.RawMessage(e.Metadata)
		}
		logs = append(logs, AuditLogResponse{
			ID:          e.ID,
			FestID:      e.FestID,
			ActorID:     e.ActorID,
			ActorEmail:  e.ActorEmail,
			Action:      e.Action,
			TargetType:  e.TargetType,
			TargetID:    e.TargetID,
			Description: e.Description,
			Metadata:    meta,
			DeviceID:    e.DeviceID,
			UserAgent:   e.UserAgent,
			IPAddress:   e.IPAddress,
			CreatedAt:   e.CreatedAt,
		})
	}
	utils.JSON(w, http.StatusOK, AuditLogsResponse{
		Logs:   logs,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	})
}

func (h *Handler) HandleListMembers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	members, limit, offset, err := h.service.ListMembers(r.Context(), chi.URLParam(r, "slug"), userID, limit, offset)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	out := make([]MemberResponse, 0, len(members))
	for _, m := range members {
		out = append(out, toMemberResponse(m))
	}
	utils.JSON(w, http.StatusOK, MembersResponse{Members: out, Limit: limit, Offset: offset})
}

func parsePageParams(r *http.Request) (int, int, error) {
	q := r.URL.Query()
	var limit, offset int
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return 0, 0, errors.New("invalid limit")
		}
		limit = v
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, errors.New("invalid offset")
		}
		offset = v
	}
	return limit, offset, nil
}

func (h *Handler) HandleAddMember(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req AddMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	member, err := h.service.AddMember(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toMemberResponse(*member))
}

func (h *Handler) HandleRemoveMember(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	memberID := chi.URLParam(r, "memberId")
	if _, err := uuid.Parse(memberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member id")
		return
	}

	if err := h.service.RemoveMember(r.Context(), chi.URLParam(r, "slug"), memberID, claims.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "member removed"})
}

func (h *Handler) HandleUpdateMemberRoles(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	memberID := chi.URLParam(r, "memberId")
	if _, err := uuid.Parse(memberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member id")
		return
	}

	var req UpdateMemberRolesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	member, err := h.service.UpdateMemberRoles(r.Context(), chi.URLParam(r, "slug"), memberID, claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toMemberResponse(*member))
}

func (h *Handler) HandleBulkAddMembers(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req BulkAddMembersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	res, err := h.service.BulkAddMembers(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	added := make([]MemberResponse, 0, len(res.Added))
	for _, m := range res.Added {
		added = append(added, toMemberResponse(m))
	}
	skipped := res.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	errs := res.Errors
	if errs == nil {
		errs = []BulkAddMemberError{}
	}
	utils.JSON(w, http.StatusOK, BulkAddMembersResponse{
		Added:   added,
		Skipped: skipped,
		Errors:  errs,
	})
}

func (h *Handler) HandleTransferOwnership(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req TransferOwnershipRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.MemberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member_id")
		return
	}

	fest, err := h.service.TransferOwnership(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req.MemberID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toFestResponse(*fest))
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrFestNotFound), errors.Is(err, ErrMemberNotFound), errors.Is(err, ErrRoleNotFound), errors.Is(err, ErrSponsorNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden),
		errors.Is(err, ErrCannotModifyOwner),
		errors.Is(err, ErrOwnerGroupProtected),
		errors.Is(err, ErrOnlyOwnerCanTransfer),
		errors.Is(err, ErrPrivilegeEscalation):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrSlugTaken),
		errors.Is(err, ErrMemberAlreadyExists),
		errors.Is(err, ErrMaxActiveFests),
		errors.Is(err, ErrMaxDraftFests),
		errors.Is(err, ErrInvalidStatusTransition),
		errors.Is(err, ErrCannotRemoveOwner),
		errors.Is(err, ErrRoleAlreadyExists),
		errors.Is(err, ErrEventsOutsideFestDates):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrImageTooLarge), errors.Is(err, media.ErrImageTooLarge):
		utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrMediaNotConfigured), errors.Is(err, media.ErrStorageNotConfigured):
		utils.ErrorJSON(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrInvalidFestName),
		errors.Is(err, ErrInvalidSlug),
		errors.Is(err, ErrReservedSlug),
		errors.Is(err, ErrInvalidDates),
		errors.Is(err, ErrInvalidEmail),
		errors.Is(err, ErrInvalidName),
		errors.Is(err, ErrInvalidGroup),
		errors.Is(err, ErrInvalidImageType),
		errors.Is(err, media.ErrInvalidImageType),
		errors.Is(err, ErrTransferTargetPending),
		errors.Is(err, ErrTransferToSelf),
		errors.Is(err, ErrBatchTooLarge),
		errors.Is(err, ErrEmptyRoles),
		errors.Is(err, ErrInvalidRoleName),
		errors.Is(err, ErrInvalidPermission),
		errors.Is(err, ErrMultipleRolesNotAllowed),
		errors.Is(err, ErrInvalidSponsorName),
		errors.Is(err, ErrInvalidSponsorTitle),
		errors.Is(err, utils.ErrInvalidURLScheme):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}

func toFestPreferencesResponse(p FestPreferences) FestPreferencesResponse {
	return FestPreferencesResponse{
		ShowInDraftToNonOrganisers:    p.ShowInDraftToNonOrganisers,
		ShowInArchivedToNonOrganisers: p.ShowInArchivedToNonOrganisers,
		UpdatedAt:                     p.UpdatedAt,
	}
}

func toFestResponse(f Fest) FestResponse {
	return FestResponse{
		ID:          f.ID,
		Slug:        f.Slug,
		Name:        f.Name,
		LogoURL:     f.LogoURL,
		LogoStatus:  f.LogoStatus,
		StartDate:   f.StartDate,
		EndDate:     f.EndDate,
		Status:      f.Status,
		OwnerID:     f.OwnerID,
		Preferences: toFestPreferencesResponse(f.Preferences),
		CreatedAt:   f.CreatedAt,
		UpdatedAt:   f.UpdatedAt,
	}
}

func toGroupResponse(g PermissionGroup) GroupResponse {
	perms := g.Permissions
	if perms == nil {
		perms = []string{}
	}
	return GroupResponse{
		ID:          g.ID,
		Name:        g.Name,
		IsSystem:    g.IsSystem,
		IsOrganiser: g.IsOrganiser,
		Permissions: perms,
		CreatedAt:   g.CreatedAt,
	}
}

func toMemberResponse(m Member) MemberResponse {
	groups := make([]GroupResponse, 0, len(m.Groups))
	for _, g := range m.Groups {
		groups = append(groups, toGroupResponse(g))
	}
	var role *GroupResponse
	if len(groups) > 0 {
		r := groups[0]
		role = &r
	}
	return MemberResponse{
		ID:        m.ID,
		UserID:    m.UserID,
		Email:     m.Email,
		Name:      m.Name,
		Pending:   m.Pending,
		Role:      role,
		Groups:    groups,
		CreatedAt: m.CreatedAt,
	}
}
