package events

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) HandleListEvents(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	items, limit, offset, err := h.service.ListEvents(r.Context(), chi.URLParam(r, "slug"), claims.UserID, claims.Email, r.URL.Query().Get("status"), limit, offset)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]EventResponse, 0, len(items))
	for _, ev := range items {
		out = append(out, toEventResponse(ev))
	}
	utils.JSON(w, http.StatusOK, EventsResponse{Events: out, Limit: limit, Offset: offset})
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

func (h *Handler) HandleCreateEvent(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateEventRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	ev, err := h.service.CreateEvent(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toEventResponse(*ev))
}

func (h *Handler) HandleGetEvent(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ev, err := h.service.GetEvent(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toEventResponse(*ev))
}

func (h *Handler) HandleUpdateEvent(w http.ResponseWriter, r *http.Request) {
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
	var req UpdateEventRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		_, req.HasRegStart = raw["reg_start"]
		_, req.HasRegEnd = raw["reg_end"]
		_, req.HasMaxCapacity = raw["max_capacity"]
		_, req.HasFirstPrize = raw["first_prize"]
		_, req.HasSecondPrize = raw["second_prize"]
		_, req.HasThirdPrize = raw["third_prize"]
		_, req.HasPOCs = raw["poc_member_ids"]
		_, req.HasSponsors = raw["sponsor_ids"]
		_, req.HasAllowedEmails = raw["allowed_emails"]
		_, req.HasAllowedRoles = raw["allowed_role_ids"]
		_, req.HasDepartment = raw["department_id"]
	}
	ev, err := h.service.UpdateEvent(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toEventResponse(*ev))
}

func (h *Handler) HandleDeleteEvent(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.DeleteEvent(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "event deleted"})
}

func (h *Handler) HandleUploadBanner(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	rawBytes, err := media.ReadMultipartImage(w, r, "banner")
	if err != nil {
		if errors.Is(err, media.ErrImageTooLarge) {
			utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	resp, err := h.service.QueueBannerUpload(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, rawBytes)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusAccepted, resp)
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound),
		errors.Is(err, ErrEventNotFound),
		errors.Is(err, ErrTeamNotFound),
		errors.Is(err, ErrInvalidJoinCode),
		errors.Is(err, ErrNotTeamMember),
		errors.Is(err, ErrRegistrationNotFound),
		errors.Is(err, ErrEventOrganiserNotFound),
		errors.Is(err, ErrEventLinkNotFound),
		errors.Is(err, ErrEventFileNotFound),
		errors.Is(err, ErrTimelineItemNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden),
		errors.Is(err, fests.ErrForbidden),
		errors.Is(err, ErrOnlyLeaderOrOrganiser):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrEventSlugTaken),
		errors.Is(err, ErrTeamNameTaken),
		errors.Is(err, ErrTeamFull),
		errors.Is(err, ErrTeamLocked),
		errors.Is(err, ErrTeamRejected),
		errors.Is(err, ErrAlreadyInTeam),
		errors.Is(err, ErrMultipleTeamsBlocked),
		errors.Is(err, ErrLeaderMustTransfer),
		errors.Is(err, ErrCannotKickLeader),
		errors.Is(err, ErrTeamSizeOutOfBounds),
		errors.Is(err, ErrAlreadyRegistered),
		errors.Is(err, ErrReregisterNotAllowed),
		errors.Is(err, ErrEventFull),
		errors.Is(err, ErrNotWaitlisted),
		errors.Is(err, ErrCannotCancelStatus),
		errors.Is(err, ErrCannotReviewStatus),
		errors.Is(err, ErrInvalidEventTransition),
		errors.Is(err, ErrTimelineOutsideEventTimes):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrImageTooLarge), errors.Is(err, media.ErrImageTooLarge), errors.Is(err, ErrFileTooLarge):
		utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrMediaNotConfigured), errors.Is(err, media.ErrStorageNotConfigured):
		utils.ErrorJSON(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrInvalidEventName),
		errors.Is(err, fests.ErrInvalidSlug),
		errors.Is(err, fests.ErrReservedSlug),
		errors.Is(err, ErrInvalidEventTimes),
		errors.Is(err, ErrOutsideFestDates),
		errors.Is(err, ErrInvalidStatus),
		errors.Is(err, ErrInvalidVisibility),
		errors.Is(err, ErrInvalidParticipation),
		errors.Is(err, ErrInvalidTeamSizes),
		errors.Is(err, ErrSoloCannotFormTeams),
		errors.Is(err, ErrInvalidPOC),
		errors.Is(err, ErrInvalidSponsor),
		errors.Is(err, ErrInvalidAllowedRole),
		errors.Is(err, ErrInvalidAllowedEmail),
		errors.Is(err, ErrInvalidImageType),
		errors.Is(err, media.ErrInvalidImageType),
		errors.Is(err, ErrInvalidTeamName),
		errors.Is(err, ErrTeamsDisabled),
		errors.Is(err, ErrEventNotPublished),
		errors.Is(err, ErrInvalidReviewStatus),
		errors.Is(err, ErrInvalidRegWindow),
		errors.Is(err, ErrInvalidMaxCapacity),
		errors.Is(err, ErrInvalidWaitlistMode),
		errors.Is(err, ErrRegistrationClosed),
		errors.Is(err, ErrSoloEventOnly),
		errors.Is(err, ErrTeamEventOnly),
		errors.Is(err, ErrInvalidEventOrganiser),
		errors.Is(err, ErrInvalidLinkName),
		errors.Is(err, ErrInvalidLinkURL),
		errors.Is(err, ErrInvalidFileName),
		errors.Is(err, ErrInvalidFileType),
		errors.Is(err, ErrInvalidTimelineTitle),
		errors.Is(err, ErrInvalidTimelineTimes),
		errors.Is(err, ErrInvalidTimelineFilter),
		errors.Is(err, ErrInvalidImportPayload):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}

func toEventResponse(ev Event) EventResponse {
	pocs := make([]POCResponse, 0, len(ev.POCs))
	for _, p := range ev.POCs {
		pocs = append(pocs, POCResponse{
			MemberID: p.MemberID,
			UserID:   p.UserID,
			Email:    p.Email,
			Name:     p.Name,
		})
	}
	sponsors := make([]LinkedSponsorResponse, 0, len(ev.Sponsors))
	for _, sp := range ev.Sponsors {
		sponsors = append(sponsors, LinkedSponsorResponse{
			ID:         sp.ID,
			Name:       sp.Name,
			Title:      sp.Title,
			WebsiteURL: sp.WebsiteURL,
			LogoURL:    sp.LogoURL,
			LogoStatus: sp.LogoStatus,
			SortOrder:  sp.SortOrder,
		})
	}
	var allowedUsers []AllowedUserResponse
	if ev.AllowedUsers != nil {
		allowedUsers = make([]AllowedUserResponse, 0, len(ev.AllowedUsers))
		for _, u := range ev.AllowedUsers {
			allowedUsers = append(allowedUsers, AllowedUserResponse{
				ID:      u.ID,
				UserID:  u.UserID,
				Email:   u.Email,
				Pending: u.Pending,
			})
		}
	}
	var allowedRoles []AllowedRoleResponse
	if ev.AllowedRoles != nil {
		allowedRoles = make([]AllowedRoleResponse, 0, len(ev.AllowedRoles))
		for _, rl := range ev.AllowedRoles {
			allowedRoles = append(allowedRoles, AllowedRoleResponse{
				ID:   rl.ID,
				Name: rl.Name,
			})
		}
	}
	return EventResponse{
		ID:                   ev.ID,
		FestID:               ev.FestID,
		Slug:                 ev.Slug,
		Name:                 ev.Name,
		Description:          ev.Description,
		Venue:                ev.Venue,
		StartTime:            ev.StartTime,
		EndTime:              ev.EndTime,
		RegStart:             ev.RegStart,
		RegEnd:               ev.RegEnd,
		MaxCapacity:          ev.MaxCapacity,
		WaitlistEnabled:      ev.WaitlistEnabled,
		BannerURL:            ev.BannerURL,
		BannerStatus:         ev.BannerStatus,
		FirstPrize:           ev.FirstPrize,
		SecondPrize:          ev.SecondPrize,
		ThirdPrize:           ev.ThirdPrize,
		TimelinePublic:       ev.TimelinePublic,
		Status:               ev.Status,
		Visibility:           ev.Visibility,
		ParticipationMode:    ev.ParticipationMode,
		CanFormTeams:         ev.CanFormTeams,
		MinTeamSize:          ev.MinTeamSize,
		MaxTeamSize:          ev.MaxTeamSize,
		TeamsRequireApproval: ev.TeamsRequireApproval,
		AllowMultipleTeams:   ev.AllowMultipleTeams,
		Preferences:          toEventPreferencesResponse(ev.Preferences),
		POCs:                 pocs,
		Sponsors:             sponsors,
		Links:                toEventLinkResponses(ev.Links),
		Files:                toEventFileResponses(ev.Files),
		AllowedUsers:         allowedUsers,
		AllowedRoles:         allowedRoles,
		CancelledAt:          ev.CancelledAt,
		CancelledBy:          ev.CancelledBy,
		CancellationReason:   ev.CancellationReason,
		CompletedAt:            ev.CompletedAt,
		CompletedBy:            ev.CompletedBy,
		EligibilityRules:       ev.EligibilityRules,
		DepartmentID:           ev.DepartmentID,
		PublishRequestedBy:     ev.PublishRequestedBy,
		PublishRequestedAt:     ev.PublishRequestedAt,
		PublishApprovedBy:      ev.PublishApprovedBy,
		PublishApprovedAt:      ev.PublishApprovedAt,
		PublishRejectionReason: ev.PublishRejectionReason,
		CreatedAt:              ev.CreatedAt,
		UpdatedAt:              ev.UpdatedAt,
	}
}
