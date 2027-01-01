package chat

import (
	"encoding/json"
	"errors"
	"io"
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

func (h *Handler) HandleListChannels(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channels, err := h.service.ListChannels(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (h *Handler) HandleCreateChannel(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateChannelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	ch, err := h.service.CreateChannel(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, ch)
}

func (h *Handler) HandleGetChannel(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	ch, err := h.service.GetChannel(r.Context(), chi.URLParam(r, "slug"), channelID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, ch)
}

func (h *Handler) HandleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	var req UpdateChannelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	ch, err := h.service.UpdateChannel(r.Context(), chi.URLParam(r, "slug"), channelID, userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, ch)
}

func (h *Handler) HandleReplaceRules(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	var req ReplaceRulesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	rules, err := h.service.ReplaceRules(r.Context(), chi.URLParam(r, "slug"), channelID, userID, req.Rules)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (h *Handler) HandleUpsertMember(w http.ResponseWriter, r *http.Request) {
	actorID, ok := auth.GetUserID(r.Context())
	if !ok || actorID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	var req UpsertMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.UserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	if err := h.service.UpsertMember(r.Context(), chi.URLParam(r, "slug"), channelID, actorID, req); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) HandleRemoveMember(w http.ResponseWriter, r *http.Request) {
	actorID, ok := auth.GetUserID(r.Context())
	if !ok || actorID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	targetUserID := chi.URLParam(r, "userId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	if _, err := uuid.Parse(targetUserID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if err := h.service.RemoveMember(r.Context(), chi.URLParam(r, "slug"), channelID, actorID, targetUserID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) HandleListMessages(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	before := strings.TrimSpace(r.URL.Query().Get("before"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	page, err := h.service.ListMessages(r.Context(), chi.URLParam(r, "slug"), channelID, userID, before, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, page)
}

func (h *Handler) HandleSendMessage(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}

	var (
		req     SendMessageRequest
		uploads []UploadedAttachment
	)

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		// Authorize before buffering up to 75 MiB of multipart attachments in memory/disk.
		if err := h.service.AuthorizeSendMessage(r.Context(), chi.URLParam(r, "slug"), channelID, userID); err != nil {
			writeError(w, err)
			return
		}
		// Allow slow links and sequential R2 uploads (up to 5x15 MB) to finish beyond the global 15s server timeout.
		rc := http.NewResponseController(w)
		deadline := time.Now().Add(2 * time.Minute)
		_ = rc.SetReadDeadline(deadline)
		_ = rc.SetWriteDeadline(deadline)

		const maxMultipartBody = int64(MaxAttachmentsPerMsg*MaxAttachmentBytes) + (1 << 20)
		r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBody)
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, "request body exceeds maximum upload size")
				return
			}
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid multipart form payload")
			return
		}
		req.Body = r.FormValue("body")
		if replyID := strings.TrimSpace(r.FormValue("reply_to_id")); replyID != "" {
			if _, err := uuid.Parse(replyID); err != nil {
				utils.ErrorJSON(w, http.StatusBadRequest, "invalid reply_to_id")
				return
			}
			req.ReplyToID = &replyID
		}
		if raw := strings.TrimSpace(r.FormValue("mention_everyone")); raw != "" {
			req.MentionEveryone = raw == "true" || raw == "1"
		}
		req.MentionedUserIDs = parseIDListField(r.MultipartForm.Value["mentioned_user_ids"])
		req.MentionedRoleIDs = parseIDListField(r.MultipartForm.Value["mentioned_role_ids"])

		files := r.MultipartForm.File["files"]
		if len(files) == 0 {
			files = r.MultipartForm.File["attachments"]
		}
		if len(files) > MaxAttachmentsPerMsg {
			utils.ErrorJSON(w, http.StatusBadRequest, ErrTooManyAttachments.Error())
			return
		}
		uploads = make([]UploadedAttachment, 0, len(files))
		for _, fh := range files {
			if fh.Size > MaxAttachmentBytes {
				utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, ErrAttachmentTooLarge.Error())
				return
			}
			f, err := fh.Open()
			if err != nil {
				utils.ErrorJSON(w, http.StatusBadRequest, "failed to read uploaded file")
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(f, MaxAttachmentBytes+1))
			_ = f.Close()
			if readErr != nil {
				utils.ErrorJSON(w, http.StatusBadRequest, "failed to read uploaded file")
				return
			}
			if int64(len(data)) > MaxAttachmentBytes {
				utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, ErrAttachmentTooLarge.Error())
				return
			}
			uploads = append(uploads, UploadedAttachment{
				FileName:    fh.Filename,
				ContentType: fh.Header.Get("Content-Type"),
				Data:        data,
			})
		}
	} else {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if req.ReplyToID != nil && *req.ReplyToID != "" {
			if _, err := uuid.Parse(*req.ReplyToID); err != nil {
				utils.ErrorJSON(w, http.StatusBadRequest, "invalid reply_to_id")
				return
			}
		}
	}

	saved, err := h.service.SendMessage(r.Context(), chi.URLParam(r, "slug"), channelID, userID, req, uploads)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, saved)
}

func (h *Handler) HandleEditMessage(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	messageID := chi.URLParam(r, "messageId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	if _, err := uuid.Parse(messageID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid message id")
		return
	}
	var req EditMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	updated, err := h.service.EditMessage(r.Context(), chi.URLParam(r, "slug"), channelID, messageID, userID, req.Body)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	messageID := chi.URLParam(r, "messageId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	if _, err := uuid.Parse(messageID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid message id")
		return
	}
	if err := h.service.DeleteMessage(r.Context(), chi.URLParam(r, "slug"), channelID, messageID, userID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

func (h *Handler) HandleAddReaction(w http.ResponseWriter, r *http.Request) {
	h.handleReaction(w, r, true)
}

func (h *Handler) HandleRemoveReaction(w http.ResponseWriter, r *http.Request) {
	h.handleReaction(w, r, false)
}

func (h *Handler) handleReaction(w http.ResponseWriter, r *http.Request, add bool) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	messageID := chi.URLParam(r, "messageId")
	emoji := chi.URLParam(r, "emoji")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	if _, err := uuid.Parse(messageID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid message id")
		return
	}
	if err := h.service.SetReaction(r.Context(), chi.URLParam(r, "slug"), channelID, messageID, userID, emoji, add); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) HandleListPins(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	pins, err := h.service.ListPins(r.Context(), chi.URLParam(r, "slug"), channelID, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"pins": pins})
}

func (h *Handler) HandlePinMessage(w http.ResponseWriter, r *http.Request) {
	h.handlePin(w, r, true)
}

func (h *Handler) HandleUnpinMessage(w http.ResponseWriter, r *http.Request) {
	h.handlePin(w, r, false)
}

func (h *Handler) handlePin(w http.ResponseWriter, r *http.Request, pin bool) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	messageID := chi.URLParam(r, "messageId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	if _, err := uuid.Parse(messageID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid message id")
		return
	}
	updated, err := h.service.SetPinned(r.Context(), chi.URLParam(r, "slug"), channelID, messageID, userID, pin)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleMarkRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	channelID := chi.URLParam(r, "channelId")
	if _, err := uuid.Parse(channelID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	var req MarkReadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.LastReadMessageID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid last_read_message_id")
		return
	}
	if err := h.service.MarkRead(r.Context(), chi.URLParam(r, "slug"), channelID, userID, req.LastReadMessageID); err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func parseIDListField(values []string) []string {
	var out []string
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			var parsed []string
			if json.Unmarshal([]byte(trimmed), &parsed) == nil {
				out = append(out, parsed...)
				continue
			}
		}
		for _, part := range strings.Split(trimmed, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound), errors.Is(err, ErrChannelNotFound), errors.Is(err, ErrMessageNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, fests.ErrForbidden), errors.Is(err, ErrForbidden), errors.Is(err, ErrMentionEveryoneBlock):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrChannelSlugTaken), errors.Is(err, ErrChannelArchived):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrRateLimited):
		utils.ErrorJSON(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, ErrAttachmentTooLarge):
		utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrStorageUnavailable):
		utils.ErrorJSON(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrInvalidScope),
		errors.Is(err, ErrEventIDRequired),
		errors.Is(err, ErrInvalidChannelName),
		errors.Is(err, ErrInvalidRuleTarget),
		errors.Is(err, ErrInvalidMessageBody),
		errors.Is(err, ErrTooManyMentions),
		errors.Is(err, ErrTooManyAttachments),
		errors.Is(err, ErrInvalidAttachment),
		errors.Is(err, ErrInvalidEmoji):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
