package canvasflow

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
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
	service     *Service
	frontendURL string
}

func NewHandler(service *Service, frontendURL string) *Handler {
	return &Handler{
		service:     service,
		frontendURL: strings.TrimRight(strings.TrimSpace(frontendURL), "/"),
	}
}

// --- OAuth Connect / Callback / Connections ---

func (h *Handler) HandleConnect(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	festSlug := strings.TrimSpace(r.URL.Query().Get("fest_slug"))
	returnPath := strings.TrimSpace(r.URL.Query().Get("return_to"))

	authURL, err := h.service.StartConnect(r.Context(), userID, scope, festSlug, returnPath)
	if err != nil {
		writeError(w, err)
		return
	}
	if strings.EqualFold(r.URL.Query().Get("mode"), "json") {
		utils.JSON(w, http.StatusOK, map[string]string{"url": authURL})
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *Handler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	redirectWithStatus := func(returnPath, festSlug, result string) {
		target := "/fests"
		if strings.HasPrefix(returnPath, "/") && !strings.HasPrefix(returnPath, "//") {
			target = returnPath
		} else if festSlug != "" {
			target = "/fests/" + url.PathEscape(festSlug) + "/forms"
		}
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		http.Redirect(w, r, h.frontendURL+target+sep+"canvasflow="+url.QueryEscape(result), http.StatusFound)
	}

	if !ok || userID == "" {
		redirectWithStatus("", "", "unauthorized")
		return
	}
	if r.URL.Query().Get("error") == "access_denied" {
		redirectWithStatus("", "", "declined")
		return
	}

	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	conn, savedState, err := h.service.CompleteConnect(r.Context(), userID, userID, state, code)
	var retPath, festSlug string
	if savedState != nil {
		retPath = savedState.ReturnPath
		festSlug = savedState.FestSlug
	}
	if err != nil {
		if errors.Is(err, ErrAlreadyConnected) {
			redirectWithStatus(retPath, festSlug, "already_connected")
			return
		}
		redirectWithStatus(retPath, festSlug, "failed")
		return
	}
	status := "connected"
	if conn != nil && conn.KaelMismatch {
		status = "connected_kael_mismatch"
	}
	redirectWithStatus(retPath, festSlug, status)
}

func (h *Handler) HandleListConnections(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	conns, err := h.service.ListConnections(r.Context(), userID, strings.TrimSpace(r.URL.Query().Get("fest_slug")))
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{
		"configured":  h.service.IsConfigured(),
		"connections": conns,
	})
}

func (h *Handler) HandleDisconnect(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	connID := chi.URLParam(r, "connectionId")
	if _, err := uuid.Parse(connID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid connection id")
		return
	}
	if err := h.service.Disconnect(r.Context(), userID, strings.TrimSpace(r.URL.Query().Get("fest_slug")), connID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "disconnected"})
}

// --- Fest Forms ---

func (h *Handler) HandleListForms(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var eventID *string
	if raw := strings.TrimSpace(r.URL.Query().Get("event_id")); raw != "" {
		if _, err := uuid.Parse(raw); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid event_id")
			return
		}
		eventID = &raw
	}
	forms, err := h.service.ListForms(r.Context(), chi.URLParam(r, "slug"), userID, eventID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"forms": forms})
}

func (h *Handler) HandleListRemoteForms(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	connID := strings.TrimSpace(r.URL.Query().Get("connection_id"))
	if connID != "" {
		if _, err := uuid.Parse(connID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid connection_id")
			return
		}
	}
	forms, err := h.service.ListRemoteForms(r.Context(), chi.URLParam(r, "slug"), userID, connID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"forms": forms})
}

func (h *Handler) HandleCreateOrAttachForm(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateOrAttachFormRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if req.EventID != nil && *req.EventID != "" {
		if _, err := uuid.Parse(*req.EventID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid event_id")
			return
		}
	}
	created, err := h.service.CreateOrAttachForm(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, created)
}

func (h *Handler) HandleUpdateForm(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var req UpdateFormRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	updated, err := h.service.UpdateForm(r.Context(), chi.URLParam(r, "slug"), formID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleDeleteForm(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	if err := h.service.DeleteForm(r.Context(), chi.URLParam(r, "slug"), formID, userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) HandleSyncFormSchema(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	updated, err := h.service.SyncFormSchema(r.Context(), chi.URLParam(r, "slug"), formID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

// HandleCreateFillLink issues a scoped CanvasFlow fill link with Cache-Control: no-store.
// Accepts both authenticated and anonymous respondents depending on the form's access_mode.
func (h *Handler) HandleCreateFillLink(w http.ResponseWriter, r *http.Request) {
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	userID, _ := auth.GetUserID(r.Context())
	teamID := strings.TrimSpace(r.URL.Query().Get("team_id"))
	if teamID != "" {
		if _, err := uuid.Parse(teamID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid team_id")
			return
		}
	}

	link, err := h.service.CreateFillLink(r.Context(), chi.URLParam(r, "slug"), formID, userID, teamID)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	utils.JSON(w, http.StatusOK, link)
}

// --- Responses & Shortlisting ---

func (h *Handler) HandleListResponses(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	recs, err := h.service.ListResponses(
		r.Context(),
		chi.URLParam(r, "slug"),
		formID,
		userID,
		strings.TrimSpace(q.Get("shortlist_status")),
		strings.TrimSpace(q.Get("sync_status")),
		limit,
		offset,
	)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"responses": recs})
}

func (h *Handler) HandleUpdateResponseShortlist(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	responseID := chi.URLParam(r, "responseId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	if _, err := uuid.Parse(responseID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid response id")
		return
	}
	var req UpdateResponseShortlistRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	updated, err := h.service.UpdateResponseShortlist(r.Context(), chi.URLParam(r, "slug"), formID, responseID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleRetryResponseSync(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	responseID := chi.URLParam(r, "responseId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	if _, err := uuid.Parse(responseID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid response id")
		return
	}
	updated, err := h.service.RetryResponseSync(r.Context(), chi.URLParam(r, "slug"), formID, responseID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

// HandleConfirmSubmission triggers immediate server-side fetch & sync for a responseId
// just submitted by the browser (no webhook required).
func (h *Handler) HandleConfirmSubmission(w http.ResponseWriter, r *http.Request) {
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var req struct {
		RemoteResponseID string `json:"remote_response_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if strings.TrimSpace(req.RemoteResponseID) == "" {
		utils.ErrorJSON(w, http.StatusBadRequest, "remote_response_id is required")
		return
	}
	userID, _ := auth.GetUserID(r.Context())
	rec, err := h.service.ConfirmSubmission(r.Context(), chi.URLParam(r, "slug"), formID, userID, req.RemoteResponseID)
	if err != nil {
		writeError(w, err)
		return
	}
	// Return only minimal confirmation state — never expose respondent answers, file links, or organiser shortlist notes.
	utils.JSON(w, http.StatusOK, map[string]any{
		"confirmed":   true,
		"sync_status": rec.SyncStatus,
	})
}

// HandleSyncFormResponses pulls all responses for a form on demand from CanvasFlow.
func (h *Handler) HandleSyncFormResponses(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	count, err := h.service.SyncFormResponses(r.Context(), chi.URLParam(r, "slug"), formID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"synced_count": count})
}

// HandleImportResponsesAsMembers bulk-imports selected (or shortlisted) CanvasFlow responses
// into fest_members using a default role and optional per-response role overrides.
func (h *Handler) HandleImportResponsesAsMembers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var req ImportResponsesAsMembersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if len(req.ResponseIDs) == 0 && !req.OnlyShortlisted {
		utils.ErrorJSON(w, http.StatusBadRequest, "provide response_ids or set only_shortlisted=true")
		return
	}
	for _, id := range req.ResponseIDs {
		if _, err := uuid.Parse(id); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid response_id in list")
			return
		}
	}
	res, err := h.service.ImportResponsesAsMembers(r.Context(), chi.URLParam(r, "slug"), formID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

// HandleGetPublicForm returns safe metadata for a shareable Cadence form link.
func (h *Handler) HandleGetPublicForm(w http.ResponseWriter, r *http.Request) {
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	userID, _ := auth.GetUserID(r.Context())
	pub, err := h.service.GetPublicForm(r.Context(), chi.URLParam(r, "slug"), formID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, pub)
}

// HandleImportResponsesToEvent imports selected CanvasFlow responses into the linked Event,
// returning requires_waitlist_selection=true if a solo import exceeds remaining capacity.
func (h *Handler) HandleImportResponsesToEvent(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	formID := chi.URLParam(r, "formId")
	if _, err := uuid.Parse(formID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var req ImportEventResponsesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if len(req.ResponseIDs) == 0 && !req.OnlyShortlisted {
		utils.ErrorJSON(w, http.StatusBadRequest, "provide response_ids or set only_shortlisted=true")
		return
	}
	res, err := h.service.ImportResponsesToEvent(r.Context(), chi.URLParam(r, "slug"), formID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}

// --- Webhook Receiver (Raw Body HMAC-SHA256 + One-Time Challenge) ---

func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	if VerifyWebhookSignature(r.Header, rawBody, h.service.WebhookSecrets(), time.Now().UTC()) {
		ev, err := ParseWebhookEvent(rawBody)
		if err != nil || ev.ID == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := h.service.IngestWebhook(r.Context(), ev, rawBody); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	// One-time unsigned CanvasFlow verification challenge handshake.
	if challenge, ok := ExtractWebhookChallenge(rawBody); ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(challenge))
		return
	}

	w.WriteHeader(http.StatusUnauthorized)
}

func writeError(w http.ResponseWriter, err error) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Code == "form_not_open" || apiErr.Code == "form_requires_sign_in" || apiErr.Code == "form_limit_reached":
			utils.JSON(w, http.StatusConflict, map[string]any{"error": apiErr.Error(), "code": apiErr.Code})
			return
		case apiErr.Status == http.StatusTooManyRequests:
			utils.JSON(w, http.StatusTooManyRequests, map[string]any{"error": apiErr.Error(), "code": "rate_limited", "retry_after": apiErr.RetryAfter})
			return
		case apiErr.Reconnect || (apiErr.Status >= 400 && apiErr.Status < 500):
			utils.JSON(w, http.StatusConflict, map[string]any{"error": apiErr.Error(), "code": "unavailable"})
			return
		default:
			utils.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": apiErr.Error(), "code": "try_again"})
			return
		}
	}

	switch {
	case errors.Is(err, ErrNotConfigured):
		utils.ErrorJSON(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, fests.ErrFestNotFound), errors.Is(err, ErrConnectionNotFound), errors.Is(err, ErrFormNotFound), errors.Is(err, ErrResponseNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidEvent):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, fests.ErrForbidden), errors.Is(err, ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrSignInRequired):
		utils.ErrorJSON(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, ErrFestArchived):
		utils.ErrorJSON(w, http.StatusLocked, err.Error())
	case errors.Is(err, ErrNeedsReconnect), errors.Is(err, ErrAlreadyConnected), errors.Is(err, ErrFormInactive), errors.Is(err, ErrFormClosed):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidScope),
		errors.Is(err, ErrInvalidPurpose),
		errors.Is(err, ErrInvalidAccessMode),
		errors.Is(err, ErrInvalidAutoSync),
		errors.Is(err, ErrInvalidShortlist),
		errors.Is(err, ErrInvalidOAuthState),
		errors.Is(err, ErrTeamRequired):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
