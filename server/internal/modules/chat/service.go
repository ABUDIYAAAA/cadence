package chat

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/realtime"
	"devclubxnst.com/cadence/internal/storage"
	"github.com/google/uuid"
)

// Publisher delivers live events to chat:<channelID> via the WebSocket Hub + Redis Pub/Sub.
type Publisher interface {
	Publish(ctx context.Context, topic string, env realtime.Envelope) error
}

// NotificationEnqueuer enqueues async mention fan-out jobs (RabbitMQ in prod).
type NotificationEnqueuer func(ctx context.Context, job NotificationJob) error

type Service struct {
	repo      *Repository
	festsSvc  *fests.Service
	store     storage.ObjectStore
	limiter   *ratelimit.Limiter
	publisher Publisher
	enqueue   NotificationEnqueuer
	logger    *slog.Logger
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

func (s *Service) WithNotificationEnqueuer(fn NotificationEnqueuer) *Service {
	s.enqueue = fn
	return s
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

	for _, rule := range req.Rules {
		if rule.TargetType != RuleTargetRole && rule.TargetType != RuleTargetEventParticipants && rule.TargetType != RuleTargetEventOrganisers {
			return nil, ErrInvalidRuleTarget
		}
		if _, err := uuid.Parse(rule.TargetID); err != nil {
			return nil, ErrInvalidRuleTarget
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
	return s.repo.UpdateChannel(ctx, *existing)
}

func (s *Service) ReplaceRules(ctx context.Context, festSlug, channelID, userID string, rules []ChannelRule) ([]ChannelRule, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestChatManage)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, false); err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if rule.TargetType != RuleTargetRole && rule.TargetType != RuleTargetEventParticipants && rule.TargetType != RuleTargetEventOrganisers {
			return nil, ErrInvalidRuleTarget
		}
		if _, err := uuid.Parse(rule.TargetID); err != nil {
			return nil, ErrInvalidRuleTarget
		}
	}
	return s.repo.ReplaceRules(ctx, channelID, rules)
}

func (s *Service) UpsertMember(ctx context.Context, festSlug, channelID, actorID string, req UpsertMemberRequest) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestChatManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, false); err != nil {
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
	return s.repo.UpsertMember(ctx, ChannelMember{
		ChannelID:          channelID,
		UserID:             req.UserID,
		CanRead:            canRead,
		CanSend:            canSend,
		CanMentionEveryone: canMention,
		AddedBy:            &addedBy,
	})
}

func (s *Service) RemoveMember(ctx context.Context, festSlug, channelID, actorID, targetUserID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestChatManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetChannelByID(ctx, fest.ID, channelID, false); err != nil {
		return err
	}
	return s.repo.RemoveMember(ctx, channelID, targetUserID)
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
	if req.MentionEveryone && !chAccess.CanMentionEveryone && !chAccess.CanModerate {
		return nil, ErrMentionEveryoneBlock
	}

	// Per-user-per-channel sliding window rate limit (15 msgs / 10s).
	if s.limiter != nil {
		rlKey := fmt.Sprintf("ratelimit:chat:%s:%s", channelID, userID)
		if res, rlErr := s.limiter.Allow(ctx, rlKey, SendRateLimitCount, SendRateLimitWindow); rlErr == nil && !res.Allowed {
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

	// Upload attachments to R2 if provided.
	attachments := make([]Attachment, 0, len(uploads))
	for _, up := range uploads {
		safeName, ct, valErr := ValidateAttachment(up.FileName, int64(len(up.Data)))
		if valErr != nil {
			return nil, valErr
		}
		if s.store == nil {
			return nil, ErrStorageUnavailable
		}
		key := fmt.Sprintf("chat/%s/%s/%s-%s", fest.ID, ch.ID, uuid.NewString(), safeName)
		if putErr := s.store.Put(ctx, key, bytes.NewReader(up.Data), int64(len(up.Data)), ct, "public, max-age=31536000, immutable"); putErr != nil {
			return nil, fmt.Errorf("upload chat attachment: %w", putErr)
		}
		url := s.store.PublicURL(key)
		attachments = append(attachments, Attachment{
			FileName:    safeName,
			FileURL:     url,
			StorageKey:  key,
			ContentType: ct,
			SizeBytes:   int64(len(up.Data)),
		})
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
	}, attachments)
	if err != nil {
		return nil, err
	}

	// 1. Immediate live delivery over WebSocket + Redis Pub/Sub.
	s.broadcast(ctx, ch.ID, "message.created", saved)

	// 2. Async mention fan-out via RabbitMQ worker (keeps HTTP POST latency flat).
	if s.enqueue != nil && (saved.MentionEveryone || len(saved.MentionedUserIDs) > 0 || len(saved.MentionedRoleIDs) > 0) {
		job := NotificationJob{
			FestID:           fest.ID,
			FestSlug:         fest.Slug,
			FestName:         fest.Name,
			ChannelID:        ch.ID,
			ChannelName:      ch.Name,
			MessageID:        saved.ID,
			AuthorID:         userID,
			AuthorName:       saved.AuthorName,
			Snippet:          TruncateSnippet(saved.Body, 120),
			MentionedUserIDs: saved.MentionedUserIDs,
			MentionedRoleIDs: saved.MentionedRoleIDs,
			MentionEveryone:  saved.MentionEveryone,
		}
		if err := s.enqueue(ctx, job); err != nil {
			s.logger.Warn("failed to enqueue chat notification job", slog.String("channel_id", ch.ID), slog.Any("error", err))
		}
	}
	return saved, nil
}

func (s *Service) EditMessage(ctx context.Context, festSlug, channelID, messageID, userID, rawBody string) (*Message, error) {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return nil, err
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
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
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return err
	}
	if err := s.repo.SoftDeleteMessage(ctx, channelID, messageID, userID, chAccess.CanModerate); err != nil {
		return err
	}
	s.broadcast(ctx, channelID, "message.deleted", map[string]string{"id": messageID, "channel_id": channelID})
	return nil
}

func (s *Service) SetReaction(ctx context.Context, festSlug, channelID, messageID, userID, rawEmoji string, add bool) error {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
	if err != nil {
		return err
	}
	if !chAccess.CanRead && !chAccess.CanModerate {
		return ErrForbidden
	}
	emoji, err := ValidateEmoji(rawEmoji)
	if err != nil {
		return err
	}
	if err := s.repo.SetReaction(ctx, messageID, userID, emoji, add); err != nil {
		return err
	}
	updated, err := s.repo.GetMessageByID(ctx, channelID, messageID, userID)
	if err == nil {
		s.broadcast(ctx, channelID, "reaction.updated", map[string]any{
			"message_id": messageID,
			"reactions":  updated.Reactions,
		})
	}
	return nil
}

func (s *Service) SetPinned(ctx context.Context, festSlug, channelID, messageID, userID string, pin bool) (*Message, error) {
	_, _, chAccess, err := s.authorizeChannel(ctx, festSlug, channelID, userID)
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
	_ = s.publisher.Publish(ctx, realtime.ChatTopic(channelID), env)
}
