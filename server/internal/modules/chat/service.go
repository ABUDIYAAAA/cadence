package chat

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/realtime"
	"devclubxnst.com/cadence/internal/storage"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/google/uuid"
)

// Publisher delivers live events to chat:<channelID> via the WebSocket Hub + Redis Pub/Sub.
type Publisher interface {
	Publish(ctx context.Context, topic string, env realtime.Envelope) error
}

type Service struct {
	repo      *Repository
	festsSvc  *fests.Service
	store     storage.ObjectStore
	limiter   *ratelimit.Limiter
	publisher Publisher
	logger             *slog.Logger
	auditor            pkgAudit.Recorder
	onChannelRevoked   func(ctx context.Context, userID, channelID string)
	onChannelRevokeAll func(ctx context.Context, channelID string)
}

// WithChannelRevokeHook registers a callback invoked when a user loses read access to a chat channel
// (used to immediately revoke live WebSocket subscriptions).
func (s *Service) WithChannelRevokeHook(fn func(ctx context.Context, userID, channelID string)) *Service {
	s.onChannelRevoked = fn
	return s
}

// WithChannelRevokeAllHook registers a callback invoked when channel access rules are tightened
// (used to immediately drop all live WebSocket subscribers for that channel).
func (s *Service) WithChannelRevokeAllHook(fn func(ctx context.Context, channelID string)) *Service {
	s.onChannelRevokeAll = fn
	return s
}

func NewService(
	repo *Repository,
	festsSvc *fests.Service,
	store storage.ObjectStore,
	limiter *ratelimit.Limiter,
	publisher Publisher,
	logger *slog.Logger,
) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		repo:      repo,
		festsSvc:  festsSvc,
		store:     store,
		limiter:   limiter,
		publisher: publisher,
		logger:    logger.With(slog.String("component", "chat")),
	}
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	return s
}

func (s *Service) recordAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetType pkgAudit.TargetType, targetID, desc string, details map[string]any) {
	pkgAudit.Emit(ctx, s.auditor, festID, actorID, action, targetType, targetID, desc, pkgAudit.ModuleMutationMetadata{
		FestID:   festID,
		Module:   "chat",
		EntityID: targetID,
		Details:  details,
	})
}

func (s *Service) CanReadChannel(ctx context.Context, channelID, userID string) (bool, error) {
	return s.repo.CanReadChannel(ctx, channelID, userID)
}

func (s *Service) authorizeChannel(ctx context.Context, festSlug, channelID, userID string) (*fests.Fest, *Channel, ChannelAccess, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, ChannelAccess{}, err
	}
	if access == nil {
		return nil, nil, ChannelAccess{}, ErrForbidden
	}
	hasManage := access.HasPermission(fests.PermFestChatManage)
	ch, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, hasManage)
	if err != nil {
		return nil, nil, ChannelAccess{}, err
	}
	chAccess, err := s.repo.ResolveAccess(ctx, fest, ch, userID, hasManage)
	if err != nil {
		return nil, nil, ChannelAccess{}, err
	}
	ch.MyAccess = chAccess
	return fest, ch, chAccess, nil
}

func (s *Service) ListChannels(ctx context.Context, festSlug, userID string) ([]Channel, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil {
		return nil, ErrForbidden
	}
	hasManage := access.HasPermission(fests.PermFestChatManage)
	all, err := s.repo.ListChannels(ctx, fest.ID, userID)
	if err != nil {
		return nil, err
	}

	visible := make([]Channel, 0, len(all))
	for i := range all {
		chAccess, err := s.repo.ResolveAccess(ctx, fest, &all[i], userID, hasManage)
		if err != nil {
			continue
		}
		if !chAccess.CanRead && !chAccess.CanModerate {
			continue
		}
		all[i].MyAccess = chAccess
		visible = append(visible, all[i])
	}
	return visible, nil
}

func (s *Service) CreateChannel(ctx context.Context, festSlug, userID string, req CreateChannelRequest) (*Channel, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestChatManage)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 80 {
		return nil, ErrInvalidChannelName
	}
	scope := strings.ToLower(strings.TrimSpace(req.ScopeType))
	if scope != ScopeFest && scope != ScopeEvent && scope != ScopeCustom {
		return nil, ErrInvalidScope
	}
	if scope == ScopeEvent && (req.EventID == nil || strings.TrimSpace(*req.EventID) == "") {
		return nil, ErrEventIDRequired
	}
	if req.EventID != nil && strings.TrimSpace(*req.EventID) != "" {
		if s.repo.eventAudience == nil {
			return nil, ErrAudienceUnavailable
		}
		ok, evErr := s.repo.eventAudience.EventBelongsToFest(ctx, fest.ID, strings.TrimSpace(*req.EventID))
		if evErr != nil {
			return nil, evErr
		}
		if !ok {
			return nil, ErrForbidden
		}
	}

	slug := fests.NormalizeSlug(req.Slug)
	if slug == "" {
		slug = fests.Slugify(name)
	}

	allowReadAll := scope == ScopeFest
	if req.AllowReadAllFest != nil {
		allowReadAll = *req.AllowReadAllFest
	}
	allowSendAll := true
	if req.AllowSendAllReaders != nil {
		allowSendAll = *req.AllowSendAllReaders
	}
	allowMentionEveryone := false
	if req.AllowMentionEveryoneReaders != nil {
		allowMentionEveryone = *req.AllowMentionEveryoneReaders
	}

	if err := s.validateChannelRules(ctx, fest.ID, req.Rules); err != nil {
		return nil, err
	}
	for _, member := range req.Members {
		if err := s.validateChannelMember(ctx, fest.ID, member.UserID); err != nil {
			return nil, err
		}
	}

	createdBy := userID
	ch, err := s.repo.CreateChannel(ctx, Channel{
		FestID:                      fest.ID,
		EventID:                     req.EventID,
		Slug:                        slug,
		Name:                        name,
		Description:                 strings.TrimSpace(req.Description),
		ScopeType:                   scope,
		AllowReadAllFest:            allowReadAll,
		AllowSendAllReaders:         allowSendAll,
		AllowMentionEveryoneReaders: allowMentionEveryone,
		CreatedBy:                   &createdBy,
	}, req.Rules, req.Members)
	if err != nil {
		return nil, err
	}
	ch.MyAccess = ChannelAccess{CanRead: true, CanSend: true, CanMentionEveryone: true, CanModerate: true}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionChatChannelCreated, pkgAudit.TargetChatChannel, ch.ID,
		fmt.Sprintf("Created chat channel #%s (scope=%s)", ch.Slug, ch.ScopeType),
		map[string]any{"name": ch.Name, "slug": ch.Slug, "scope_type": ch.ScopeType},
	)
	return ch, nil
}

func (s *Service) GetChannel(ctx context.Context, festSlug, channelID, userID string) (*Channel, error) {
	_, ch, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
		return nil, ErrForbidden
	}
	return ch, nil
}

func (s *Service) UpdateChannel(ctx context.Context, festSlug, channelID, userID string, req UpdateChannelRequest) (*Channel, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestChatManage)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, true)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 80 {
			return nil, ErrInvalidChannelName
		}
		existing.Name = n
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.IsArchived != nil {
		existing.IsArchived = *req.IsArchived
	}
	if req.AllowReadAllFest != nil {
		existing.AllowReadAllFest = *req.AllowReadAllFest
	}
	if req.AllowSendAllReaders != nil {
		existing.AllowSendAllReaders = *req.AllowSendAllReaders
	}
	if req.AllowMentionEveryoneReaders != nil {
		existing.AllowMentionEveryoneReaders = *req.AllowMentionEveryoneReaders
	}
	updated, err := s.repo.UpdateChannel(ctx, *existing)
	if err == nil {
		if s.onChannelRevokeAll != nil && ((req.AllowReadAllFest != nil && !*req.AllowReadAllFest) || (req.IsArchived != nil && *req.IsArchived)) {
			s.onChannelRevokeAll(ctx, updated.ID)
		}
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionChatChannelUpdated, pkgAudit.TargetChatChannel, updated.ID,
			fmt.Sprintf("Updated chat channel #%s (archived=%v)", updated.Slug, updated.IsArchived),
			map[string]any{"name": updated.Name, "is_archived": updated.IsArchived},
		)
	}
	return updated, err
}

func (s *Service) validateChannelRules(ctx context.Context, festID string, rules []ChannelRule) error {
	for _, rule := range rules {
		if rule.TargetType != RuleTargetRole && rule.TargetType != RuleTargetEventParticipants && rule.TargetType != RuleTargetEventOrganisers {
			return ErrInvalidRuleTarget
		}
		if _, err := uuid.Parse(rule.TargetID); err != nil {
			return ErrInvalidRuleTarget
		}
		if rule.TargetType == RuleTargetEventParticipants || rule.TargetType == RuleTargetEventOrganisers {
			if s.repo.eventAudience == nil {
				return ErrAudienceUnavailable
			}
			ok, evErr := s.repo.eventAudience.EventBelongsToFest(ctx, festID, rule.TargetID)
			if evErr != nil {
				return evErr
			}
			if !ok {
				return ErrForbidden
			}
		} else if rule.TargetType == RuleTargetRole {
			roleChecker, ok := s.repo.festAudience.(interface {
				RoleBelongsToFest(ctx context.Context, festID, groupID string) (bool, error)
			})
			if !ok {
				return ErrAudienceUnavailable
			}
			roleExists, err := roleChecker.RoleBelongsToFest(ctx, festID, rule.TargetID)
			if err != nil {
				return err
			}
			if !roleExists {
				return ErrForbidden
			}
		}
	}
	return nil
}

func (s *Service) validateChannelMember(ctx context.Context, festID, userID string) error {
	if _, err := uuid.Parse(strings.TrimSpace(userID)); err != nil {
		return ErrForbidden
	}
	if s.repo.festAudience == nil {
		return ErrAudienceUnavailable
	}
	isMember, err := s.repo.festAudience.IsMemberUser(ctx, festID, strings.TrimSpace(userID))
	if err != nil {
		return err
	}
	if !isMember {
		return ErrForbidden
	}
	return nil
}

func (s *Service) ReplaceRules(ctx context.Context, festSlug, channelID, userID string, rules []ChannelRule) ([]ChannelRule, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestChatManage)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, false); err != nil {
		return nil, err
	}
	if err := s.validateChannelRules(ctx, fest.ID, rules); err != nil {
		return nil, err
	}
	out, err := s.repo.ReplaceRules(ctx, channelID, rules)
	if err == nil {
		if s.onChannelRevokeAll != nil {
			s.onChannelRevokeAll(ctx, channelID)
		}
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionChatRulesReplaced, pkgAudit.TargetChatChannel, channelID,
			fmt.Sprintf("Replaced %d permission rule(s) on channel %s", len(out), channelID),
			map[string]any{"rule_count": len(out)},
		)
	}
	return out, err
}

func (s *Service) UpsertMember(ctx context.Context, festSlug, channelID, actorID string, req UpsertMemberRequest) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestChatManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, false); err != nil {
		return err
	}
	if err := s.validateChannelMember(ctx, fest.ID, req.UserID); err != nil {
		return err
	}
	canRead, canSend, canMention := true, true, false
	if req.CanRead != nil {
		canRead = *req.CanRead
	}
	if req.CanSend != nil {
		canSend = *req.CanSend
	}
	if req.CanMentionEveryone != nil {
		canMention = *req.CanMentionEveryone
	}
	addedBy := actorID
	if err := s.repo.UpsertMember(ctx, ChannelMember{
		ChannelID:          channelID,
		UserID:             req.UserID,
		CanRead:            canRead,
		CanSend:            canSend,
		CanMentionEveryone: canMention,
		AddedBy:            &addedBy,
	}); err != nil {
		return err
	}
	if !canRead && s.onChannelRevoked != nil {
		s.onChannelRevoked(ctx, req.UserID, channelID)
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionChatMemberUpserted, pkgAudit.TargetChatChannel, channelID,
		fmt.Sprintf("Updated explicit member override for user %s in channel %s", req.UserID, channelID),
		map[string]any{"target_user_id": req.UserID, "can_read": canRead, "can_send": canSend, "can_mention_everyone": canMention},
	)
	return nil
}

func (s *Service) RemoveMember(ctx context.Context, festSlug, channelID, actorID, targetUserID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestChatManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, false); err != nil {
		return err
	}
	if err := s.repo.RemoveMember(ctx, channelID, targetUserID); err != nil {
		return err
	}
	if s.onChannelRevoked != nil {
		s.onChannelRevoked(ctx, targetUserID, channelID)
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionChatMemberRemoved, pkgAudit.TargetChatChannel, channelID,
		fmt.Sprintf("Removed member override for user %s from channel %s", targetUserID, channelID),
		map[string]any{"target_user_id": targetUserID},
	)
	return nil
}

// --- Messages ---

func (s *Service) ListMessages(ctx context.Context, festSlug, channelID, userID, beforeCursor string, limit int) (*MessagesPageResponse, error) {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
		return nil, ErrForbidden
	}
	return s.repo.ListMessages(ctx, channelID, userID, beforeCursor, limit)
}

// AuthorizeSendMessage verifies the caller has permission to send messages in channelID
// before the HTTP handler buffers a large multipart attachment upload.
func (s *Service) AuthorizeSendMessage(ctx context.Context, festSlug, channelID, userID string) error {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return err
	}
	if !chAccess.CanSend && !chAccess.CanModerate {
		return ErrForbidden
	}
	return nil
}

func (s *Service) SendMessage(ctx context.Context, festSlug, channelID, userID string, req SendMessageRequest, uploads []UploadedAttachment) (*Message, error) {
	fest, ch, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if ch.IsArchived && !chAccess.CanModerate {
		return nil, ErrChannelArchived
	}
	if !chAccess.CanSend && !chAccess.CanModerate {
		return nil, ErrForbidden
	}
	if (req.MentionEveryone || len(req.MentionedRoleIDs) > 0) && !chAccess.CanMentionEveryone && !chAccess.CanModerate {
		return nil, ErrMentionEveryoneBlock
	}

	// Per-user-per-channel sliding window rate limit (15 msgs / 10s).
	if s.limiter != nil {
		rlKey := fmt.Sprintf("ratelimit:chat:%s:%s", channelID, userID)
		if res := s.limiter.AllowOrLocal(ctx, rlKey, SendRateLimitCount, SendRateLimitWindow); !res.Allowed {
			return nil, ErrRateLimited
		}
	}

	if len(uploads) > MaxAttachmentsPerMsg {
		return nil, ErrTooManyAttachments
	}
	body, err := SanitizeMessageBody(req.Body, len(uploads) > 0)
	if err != nil {
		return nil, err
	}
	mUsers, mRoles, err := ValidateMentions(req.MentionedUserIDs, req.MentionedRoleIDs, userID)
	if err != nil {
		return nil, err
	}

	// Validate all attachments (extension, size, and magic-byte sniffing) before uploading any to R2.
	type preparedUpload struct {
		safeName    string
		contentType string
		data        []byte
	}
	prepared := make([]preparedUpload, 0, len(uploads))
	for _, up := range uploads {
		safeName, ct, valErr := ValidateAttachmentContent(up.FileName, up.Data)
		if valErr != nil {
			return nil, valErr
		}
		if s.store == nil {
			return nil, ErrStorageUnavailable
		}
		prepared = append(prepared, preparedUpload{safeName: safeName, contentType: ct, data: up.Data})
	}

	// Upload attachments to R2 and track keys so we can delete orphans on any subsequent failure.
	attachments := make([]Attachment, 0, len(prepared))
	uploadedKeys := make([]string, 0, len(prepared))
	cleanupUploads := func() {
		if len(uploadedKeys) == 0 || s.store == nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		for _, k := range uploadedKeys {
			if delErr := s.store.Delete(cleanupCtx, k); delErr != nil && s.logger != nil {
				s.logger.Warn("failed to clean up orphaned chat attachment", slog.String("key", k), slog.Any("error", delErr))
			}
		}
	}
	for _, up := range prepared {
		key := fmt.Sprintf("chat/%s/%s/%s-%s", fest.ID, ch.ID, uuid.NewString(), up.safeName)
		if putErr := s.store.Put(ctx, key, bytes.NewReader(up.data), int64(len(up.data)), up.contentType, "public, max-age=31536000, immutable"); putErr != nil {
			cleanupUploads()
			return nil, fmt.Errorf("upload chat attachment: %w", putErr)
		}
		uploadedKeys = append(uploadedKeys, key)
		url := s.store.PublicURL(key)
		attachments = append(attachments, Attachment{
			FileName:    up.safeName,
			FileURL:     url,
			StorageKey:  key,
			ContentType: up.contentType,
			SizeBytes:   int64(len(up.data)),
		})
	}

	var notifJob *NotificationJob
	if req.MentionEveryone || len(mUsers) > 0 || len(mRoles) > 0 {
		notifJob = &NotificationJob{
			FestID:           fest.ID,
			FestSlug:         fest.Slug,
			FestName:         fest.Name,
			ChannelID:        ch.ID,
			ChannelName:      ch.Name,
			AuthorID:         userID,
			Snippet:          TruncateSnippet(body, 120),
			MentionedUserIDs: mUsers,
			MentionedRoleIDs: mRoles,
			MentionEveryone:  req.MentionEveryone,
		}
	}

	authorID := userID
	saved, err := s.repo.CreateMessage(ctx, Message{
		ChannelID:        ch.ID,
		AuthorID:         &authorID,
		ReplyToID:        req.ReplyToID,
		Body:             body,
		MentionedUserIDs: mUsers,
		MentionedRoleIDs: mRoles,
		MentionEveryone:  req.MentionEveryone,
	}, attachments, notifJob)
	if err != nil {
		cleanupUploads()
		return nil, err
	}

	// Immediate live delivery over WebSocket + Redis Pub/Sub.
	// Mention fan-out is committed atomically via the transactional outbox in CreateMessage.
	s.broadcast(ctx, ch.ID, "message.created", saved)
	return saved, nil
}

func (s *Service) EditMessage(ctx context.Context, festSlug, channelID, messageID, userID, rawBody string) (*Message, error) {
	_, ch, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if ch.IsArchived && !chAccess.CanModerate {
		return nil, ErrChannelArchived
	}
	if !chAccess.CanSend && !chAccess.CanModerate {
		return nil, ErrForbidden
	}
	body, err := SanitizeMessageBody(rawBody, false)
	if err != nil {
		return nil, err
	}
	updated, err := s.repo.EditMessage(ctx, channelID, messageID, userID, body)
	if err != nil {
		return nil, err
	}
	s.broadcast(ctx, channelID, "message.updated", updated)
	return updated, nil
}

func (s *Service) DeleteMessage(ctx context.Context, festSlug, channelID, messageID, userID string) error {
	fest, ch, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return err
	}
	if ch.IsArchived && !chAccess.CanModerate {
		return ErrChannelArchived
	}
	if !chAccess.CanSend && !chAccess.CanModerate {
		return ErrForbidden
	}
	if err := s.repo.SoftDeleteMessage(ctx, channelID, messageID, userID, chAccess.CanModerate); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionChatMessageDeleted, pkgAudit.TargetChatMessage, messageID,
		fmt.Sprintf("Deleted message %s in channel %s", messageID, channelID),
		map[string]any{"channel_id": channelID, "moderator_action": chAccess.CanModerate},
	)
	s.broadcast(ctx, channelID, "message.deleted", map[string]string{"id": messageID, "channel_id": channelID})
	return nil
}

func (s *Service) SetReaction(ctx context.Context, festSlug, channelID, messageID, userID, rawEmoji string, add bool) error {
	_, ch, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return err
	}
	if ch.IsArchived && !chAccess.CanModerate {
		return ErrChannelArchived
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
		return ErrForbidden
	}
	emoji, err := ValidateEmoji(rawEmoji)
	if err != nil {
		return err
	}
	if err := s.repo.SetReaction(ctx, channelID, messageID, userID, emoji, add); err != nil {
		return err
	}
	updated, err := s.repo.GetMessageByID(ctx, channelID, messageID, userID)
	if err == nil {
		// Strip the acting user's Reacted boolean before broadcasting to all subscribers (SYS-MED-14).
		broadcastReactions := make([]ReactionSummary, len(updated.Reactions))
		for i, rx := range updated.Reactions {
			rx.Reacted = false
			broadcastReactions[i] = rx
		}
		s.broadcast(ctx, channelID, "reaction.updated", map[string]any{
			"message_id": messageID,
			"reactions":  broadcastReactions,
			"actor_id":   userID,
			"emoji":      emoji,
			"added":      add,
		})
	}
	return nil
}

func (s *Service) SetPinned(ctx context.Context, festSlug, channelID, messageID, userID string, pin bool) (*Message, error) {
	fest, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if !chAccess.CanModerate {
		return nil, ErrForbidden
	}
	updated, err := s.repo.SetPinned(ctx, channelID, messageID, userID, pin)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionChatMessagePinned, pkgAudit.TargetChatMessage, messageID,
		fmt.Sprintf("Set pinned=%v on message %s in channel %s", pin, messageID, channelID),
		map[string]any{"channel_id": channelID, "pinned": pin},
	)
	s.broadcast(ctx, channelID, "message.pinned", updated)
	return updated, nil
}

func (s *Service) ListPins(ctx context.Context, festSlug, channelID, userID string) ([]Message, error) {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
		return nil, ErrForbidden
	}
	return s.repo.ListPins(ctx, channelID, userID)
}

func (s *Service) MarkRead(ctx context.Context, festSlug, channelID, userID, lastReadMessageID string) error {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return err
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
		return ErrForbidden
	}
	return s.repo.MarkRead(ctx, channelID, userID, lastReadMessageID)
}

func (s *Service) broadcast(ctx context.Context, channelID, event string, data any) {
	if s.publisher == nil {
		return
	}
	env, err := realtime.NewEnvelope(
		realtime.MsgEvent,
		realtime.ChatTopic(channelID),
		RealtimeChatEvent{
			Event:     event,
			ChannelID: channelID,
			Data:      data,
		},
	)
	if err != nil {
		return
	}
	if pubErr := s.publisher.Publish(ctx, realtime.ChatTopic(channelID), env); pubErr != nil {
		s.logger.Warn("chat live WS publish failed",
			slog.String("channel_id", channelID),
			slog.String("event", event),
			slog.Any("error", pubErr),
		)
	}
}
