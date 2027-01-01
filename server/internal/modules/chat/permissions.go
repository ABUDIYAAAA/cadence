package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"github.com/jackc/pgx/v5"
)

const (
	permCachePrefix = "chat:perm:"
	permCacheTTL    = 60 * time.Second
)

// ErrAudienceUnavailable is returned when chat permission resolution is invoked
// without wiring the fests/events audience seams.
var ErrAudienceUnavailable = errors.New("chat audience readers are not configured")

// FestAudienceReader is the consumer-defined seam through which chat inspects fest membership,
// roles, and permissions without querying fests tables directly.
type FestAudienceReader interface {
	IsMemberUser(ctx context.Context, festID, userID string) (bool, error)
	HasMemberPermission(ctx context.Context, festID, userID, permKey string) (bool, error)
	UserHasAnyRole(ctx context.Context, festID, userID string, roleIDs []string) (bool, error)
	ListMemberUserIDs(ctx context.Context, festID string) ([]string, error)
	ListRoleMemberUserIDs(ctx context.Context, festID string, roleIDs []string) ([]string, error)
	ListPermissionHolderUserIDs(ctx context.Context, festID, permKey string) ([]string, error)
}

// EventAudienceReader is the consumer-defined seam through which chat inspects event participants,
// organisers, and POCs without querying events tables directly.
type EventAudienceReader interface {
	EventBelongsToFest(ctx context.Context, festID, eventID string) (bool, error)
	IsUserInEvent(ctx context.Context, festID, eventID, userID string) (bool, error)
	IsConfirmedParticipant(ctx context.Context, eventID, userID string) (bool, error)
	IsEventOrganiser(ctx context.Context, festID, eventID, userID string) (bool, error)
	ListEventAudienceUserIDs(ctx context.Context, festID, eventID string) ([]string, error)
	ListConfirmedParticipantUserIDs(ctx context.Context, eventID string) ([]string, error)
	ListEventOrganiserUserIDs(ctx context.Context, festID, eventID string) ([]string, error)
}

// MentionRecipient is a single resolved, authorized notification target.
type MentionRecipient struct {
	UserID string
	Kind   string // "user" | "role" | "everyone"
}

type channelAudienceConfig struct {
	Channel         Channel
	Rules           []ChannelRule
	ExplicitMembers []ChannelMember
}

func permCacheKey(channelID, userID string) string {
	return permCachePrefix + channelID + ":" + userID
}

// ResolveAccess computes effective per-channel permissions using Postgres as source of truth
// and Redis strictly as a short-TTL read-through cache.
func (r *Repository) ResolveAccess(ctx context.Context, fest *fests.Fest, ch *Channel, userID string, hasFestManage bool) (ChannelAccess, error) {
	if hasFestManage || fest.OwnerID == userID {
		return ChannelAccess{
			CanRead:            true,
			CanSend:            true,
			CanMentionEveryone: true,
			CanModerate:        true,
		}, nil
	}

	if r.redis != nil {
		if raw, err := r.redis.Get(ctx, permCacheKey(ch.ID, userID)).Bytes(); err == nil {
			var cached ChannelAccess
			if json.Unmarshal(raw, &cached) == nil {
				if ch.IsArchived {
					cached.CanSend = false
				}
				return cached, nil
			}
		}
	}

	access, err := r.resolveAccessFromDB(ctx, fest.ID, ch, userID)
	if err != nil {
		return ChannelAccess{}, err
	}

	if r.redis != nil {
		if raw, err := json.Marshal(access); err == nil {
			_ = r.redis.Set(ctx, permCacheKey(ch.ID, userID), raw, permCacheTTL).Err()
		}
	}
	if ch.IsArchived {
		access.CanSend = false
	}
	return access, nil
}

func (r *Repository) resolveAccessFromDB(ctx context.Context, festID string, ch *Channel, userID string) (ChannelAccess, error) {
	if r.festAudience == nil || r.eventAudience == nil {
		return ChannelAccess{}, ErrAudienceUnavailable
	}

	// 1. Explicit per-user override in chat_channel_members takes highest precedence (after moderator).
	var override ChannelAccess
	err := r.db.QueryRow(ctx, `
		SELECT can_read, can_send, can_mention_everyone
		FROM chat_channel_members
		WHERE channel_id = $1 AND user_id = $2::uuid
	`, ch.ID, userID).Scan(&override.CanRead, &override.CanSend, &override.CanMentionEveryone)
	if err == nil {
		return override, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ChannelAccess{}, fmt.Errorf("check explicit chat member override: %w", err)
	}

	var access ChannelAccess

	// 2. Fest-wide default read flag.
	if ch.AllowReadAllFest {
		isFestMember, err := r.festAudience.IsMemberUser(ctx, festID, userID)
		if err != nil {
			return ChannelAccess{}, fmt.Errorf("check fest membership for chat: %w", err)
		}
		if isFestMember {
			access.CanRead = true
			if ch.AllowSendAllReaders {
				access.CanSend = true
			}
			if ch.AllowMentionEveryoneReaders {
				access.CanMentionEveryone = true
			}
		}
	}

	// 3. Event-scoped default: participants, organisers, and POCs of ch.EventID automatically gain access.
	if ch.ScopeType == ScopeEvent && ch.EventID != nil && *ch.EventID != "" {
		inEvent, err := r.eventAudience.IsUserInEvent(ctx, festID, *ch.EventID, userID)
		if err != nil {
			return ChannelAccess{}, fmt.Errorf("check user in event for chat: %w", err)
		}
		if inEvent {
			access.CanRead = true
			if ch.AllowSendAllReaders {
				access.CanSend = true
			}
			if ch.AllowMentionEveryoneReaders {
				access.CanMentionEveryone = true
			}
		}
	}

	// 4. Dynamic chat_channel_rules (role, event_participants, event_organisers).
	rules, err := r.loadChannelRules(ctx, ch.ID)
	if err != nil {
		return ChannelAccess{}, err
	}
	for _, rule := range rules {
		matched, err := r.userMatchesRule(ctx, festID, userID, rule)
		if err != nil {
			return ChannelAccess{}, err
		}
		if !matched {
			continue
		}
		if rule.CanRead {
			access.CanRead = true
		}
		if rule.CanSend {
			access.CanSend = true
		}
		if rule.CanMentionEveryone {
			access.CanMentionEveryone = true
		}
	}
	return access, nil
}

func (r *Repository) userMatchesRule(ctx context.Context, festID, userID string, rule ChannelRule) (bool, error) {
	switch rule.TargetType {
	case RuleTargetRole:
		return r.festAudience.UserHasAnyRole(ctx, festID, userID, []string{rule.TargetID})
	case RuleTargetEventParticipants:
		return r.eventAudience.IsConfirmedParticipant(ctx, rule.TargetID, userID)
	case RuleTargetEventOrganisers:
		return r.eventAudience.IsEventOrganiser(ctx, festID, rule.TargetID, userID)
	default:
		return false, nil
	}
}

func (r *Repository) loadChannelRules(ctx context.Context, channelID string) ([]ChannelRule, error) {
	rows, err := r.db.Query(ctx, `
		SELECT target_type, target_id::text, can_read, can_send, can_mention_everyone
		FROM chat_channel_rules
		WHERE channel_id = $1::uuid
	`, channelID)
	if err != nil {
		return nil, fmt.Errorf("load chat channel rules: %w", err)
	}
	defer rows.Close()

	var rules []ChannelRule
	for rows.Next() {
		var rule ChannelRule
		if err := rows.Scan(&rule.TargetType, &rule.TargetID, &rule.CanRead, &rule.CanSend, &rule.CanMentionEveryone); err != nil {
			return nil, fmt.Errorf("scan chat channel rule: %w", err)
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

func (r *Repository) loadChannelAudienceConfig(ctx context.Context, channelID string) (*channelAudienceConfig, error) {
	var ch Channel
	err := r.db.QueryRow(ctx, `
		SELECT id, fest_id, event_id, slug, name, description, scope_type,
		       is_archived, allow_read_all_fest, allow_send_all_readers, allow_mention_everyone_readers
		FROM chat_channels
		WHERE id = $1::uuid
	`, channelID).Scan(
		&ch.ID, &ch.FestID, &ch.EventID, &ch.Slug, &ch.Name, &ch.Description, &ch.ScopeType,
		&ch.IsArchived, &ch.AllowReadAllFest, &ch.AllowSendAllReaders, &ch.AllowMentionEveryoneReaders,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrChannelNotFound
		}
		return nil, fmt.Errorf("load chat channel config: %w", err)
	}

	rules, err := r.loadChannelRules(ctx, channelID)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Query(ctx, `
		SELECT user_id::text, can_read, can_send, can_mention_everyone
		FROM chat_channel_members
		WHERE channel_id = $1::uuid
	`, channelID)
	if err != nil {
		return nil, fmt.Errorf("load chat channel members: %w", err)
	}
	defer rows.Close()

	var members []ChannelMember
	for rows.Next() {
		var m ChannelMember
		if err := rows.Scan(&m.UserID, &m.CanRead, &m.CanSend, &m.CanMentionEveryone); err != nil {
			return nil, fmt.Errorf("scan chat channel member: %w", err)
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &channelAudienceConfig{
		Channel:         ch,
		Rules:           rules,
		ExplicitMembers: members,
	}, nil
}

// InvalidateChannelPermCache drops cached permission entries for a channel when rules/members change.
func (r *Repository) InvalidateChannelPermCache(ctx context.Context, channelID string) {
	if r.redis == nil || channelID == "" {
		return
	}
	pattern := permCachePrefix + channelID + ":*"
	var cursor uint64
	for {
		keys, next, err := r.redis.Scan(ctx, cursor, pattern, 200).Result()
		if err != nil {
			return
		}
		if len(keys) > 0 {
			_ = r.redis.Del(ctx, keys...).Err()
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
}

// InvalidateUserPermCache drops a single user's cached permissions for a channel.
func (r *Repository) InvalidateUserPermCache(ctx context.Context, channelID, userID string) {
	if r.redis == nil || channelID == "" || userID == "" {
		return
	}
	_ = r.redis.Del(ctx, permCacheKey(channelID, userID)).Err()
}

// InvalidateAllUserPermCache drops cached permission entries across all channels for userID
// (called when fest role/membership, event registration, or event organiser status changes).
func (r *Repository) InvalidateAllUserPermCache(ctx context.Context, userID string) {
	if r.redis == nil || userID == "" {
		return
	}
	pattern := permCachePrefix + "*:" + userID
	var cursor uint64
	for {
		keys, next, err := r.redis.Scan(ctx, cursor, pattern, 200).Result()
		if err != nil {
			return
		}
		if len(keys) > 0 {
			_ = r.redis.Del(ctx, keys...).Err()
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
}

// CanReadChannel checks if userID may subscribe to chat:<channelID> (used by WebSocket TopicAuthorizer).
func (r *Repository) CanReadChannel(ctx context.Context, channelID, userID string) (bool, error) {
	if r.festAudience == nil || r.eventAudience == nil {
		return false, ErrAudienceUnavailable
	}

	var ch Channel
	err := r.db.QueryRow(ctx, `
		SELECT id, fest_id, event_id, slug, name, description, scope_type,
		       is_archived, allow_read_all_fest, allow_send_all_readers, allow_mention_everyone_readers
		FROM chat_channels
		WHERE id = $1::uuid
	`, channelID).Scan(
		&ch.ID, &ch.FestID, &ch.EventID, &ch.Slug, &ch.Name, &ch.Description, &ch.ScopeType,
		&ch.IsArchived, &ch.AllowReadAllFest, &ch.AllowSendAllReaders, &ch.AllowMentionEveryoneReaders,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrChannelNotFound
		}
		return false, err
	}

	hasAdmin, err := r.festAudience.HasMemberPermission(ctx, ch.FestID, userID, fests.PermFestChatManage)
	if err != nil {
		return false, err
	}
	if hasAdmin {
		return true, nil
	}

	// Owner check via permission-holder list (owner is always included in ListPermissionHolderUserIDs).
	mods, err := r.festAudience.ListPermissionHolderUserIDs(ctx, ch.FestID, fests.PermFestChatManage)
	if err != nil {
		return false, err
	}
	for _, m := range mods {
		if m == userID {
			return true, nil
		}
	}

	// Enforce active fest membership for all non-moderator/non-owner callers so removed
	// fest members can never re-subscribe via stale explicit overrides or event registrations.
	isMember, err := r.festAudience.IsMemberUser(ctx, ch.FestID, userID)
	if err != nil {
		return false, err
	}
	if !isMember {
		return false, nil
	}

	// Always resolve fresh from Postgres for WebSocket subscribe authorization so revoked
	// roles, memberships, registrations, or organiser flags can never ride a stale cache entry.
	access, err := r.resolveAccessFromDB(ctx, ch.FestID, &ch, userID)
	if err != nil {
		return false, err
	}
	return access.CanRead, nil
}

// ResolveMentionRecipients resolves all unique, AUTHORIZED user IDs to notify for
// @user, @role, and @everyone in a channel. Every candidate is strictly filtered through
// the channel's effective read audience so restricted channels never leak snippets.
func (r *Repository) ResolveMentionRecipients(ctx context.Context, job NotificationJob) ([]MentionRecipient, error) {
	if r.festAudience == nil || r.eventAudience == nil {
		return nil, ErrAudienceUnavailable
	}
	cfg, err := r.loadChannelAudienceConfig(ctx, job.ChannelID)
	if err != nil {
		return nil, err
	}
	return resolveMentionRecipientsWithAudience(ctx, cfg, job, r.festAudience, r.eventAudience)
}

// resolveMentionRecipientsWithAudience computes the authorized reader set and intersects
// @everyone, @role, and @user mention targets against it. Pure with respect to DB so it
// can be tested directly with fake audience seams.
func resolveMentionRecipientsWithAudience(
	ctx context.Context,
	cfg *channelAudienceConfig,
	job NotificationJob,
	fa FestAudienceReader,
	ea EventAudienceReader,
) ([]MentionRecipient, error) {
	readers, err := resolveAuthorizedReaders(ctx, cfg, fa, ea)
	if err != nil {
		return nil, err
	}

	byUser := make(map[string]string)

	// 1. @everyone -> strictly limited to authorized readers of this channel.
	if job.MentionEveryone {
		for uid := range readers {
			if uid != "" && uid != job.AuthorID {
				byUser[uid] = "everyone"
			}
		}
	}

	// 2. @role -> only role members who can read this channel.
	if len(job.MentionedRoleIDs) > 0 {
		roleUsers, err := fa.ListRoleMemberUserIDs(ctx, cfg.Channel.FestID, job.MentionedRoleIDs)
		if err != nil {
			return nil, fmt.Errorf("resolve @role mention members: %w", err)
		}
		for _, uid := range roleUsers {
			if uid == "" || uid == job.AuthorID {
				continue
			}
			if _, canRead := readers[uid]; canRead {
				byUser[uid] = "role"
			}
		}
	}

	// 3. Explicit @user mentions (highest priority label), still gated by channel read access.
	for _, uid := range job.MentionedUserIDs {
		if uid == "" || uid == job.AuthorID {
			continue
		}
		if _, canRead := readers[uid]; canRead {
			byUser[uid] = "user"
		}
	}

	out := make([]MentionRecipient, 0, len(byUser))
	for uid, kind := range byUser {
		out = append(out, MentionRecipient{UserID: uid, Kind: kind})
	}
	return out, nil
}

// resolveAuthorizedReaders builds the exact set of user IDs allowed to read cfg.Channel.
// Moderators (fest owner + fest.chat.manage holders) always retain access.
func resolveAuthorizedReaders(
	ctx context.Context,
	cfg *channelAudienceConfig,
	fa FestAudienceReader,
	ea EventAudienceReader,
) (map[string]struct{}, error) {
	readers := make(map[string]struct{})
	ch := cfg.Channel

	// Moderators (fest owner + fest.chat.manage holders) always have read access.
	mods, err := fa.ListPermissionHolderUserIDs(ctx, ch.FestID, fests.PermFestChatManage)
	if err != nil {
		return nil, fmt.Errorf("list chat moderators: %w", err)
	}
	modSet := make(map[string]struct{}, len(mods))
	for _, uid := range mods {
		if uid != "" {
			modSet[uid] = struct{}{}
			readers[uid] = struct{}{}
		}
	}

	// Fetch active fest members once so we strictly exclude removed/non-members from mention fan-out.
	festMembers, err := fa.ListMemberUserIDs(ctx, ch.FestID)
	if err != nil {
		return nil, fmt.Errorf("list fest members for chat: %w", err)
	}
	memberSet := make(map[string]struct{}, len(festMembers))
	for _, uid := range festMembers {
		if uid != "" {
			memberSet[uid] = struct{}{}
		}
	}

	// Fest-wide default readers.
	if ch.AllowReadAllFest {
		for uid := range memberSet {
			readers[uid] = struct{}{}
		}
	}

	// Event-scoped default readers (participants + organisers + POCs).
	if ch.ScopeType == ScopeEvent && ch.EventID != nil && *ch.EventID != "" {
		evUsers, err := ea.ListEventAudienceUserIDs(ctx, ch.FestID, *ch.EventID)
		if err != nil {
			return nil, fmt.Errorf("list event readers for chat: %w", err)
		}
		for _, uid := range evUsers {
			if uid != "" {
				readers[uid] = struct{}{}
			}
		}
	}

	// Dynamic rules granting can_read.
	for _, rule := range cfg.Rules {
		if !rule.CanRead {
			continue
		}
		var (
			uids []string
			rErr error
		)
		switch rule.TargetType {
		case RuleTargetRole:
			uids, rErr = fa.ListRoleMemberUserIDs(ctx, ch.FestID, []string{rule.TargetID})
		case RuleTargetEventParticipants:
			uids, rErr = ea.ListConfirmedParticipantUserIDs(ctx, rule.TargetID)
		case RuleTargetEventOrganisers:
			uids, rErr = ea.ListEventOrganiserUserIDs(ctx, ch.FestID, rule.TargetID)
		}
		if rErr != nil {
			return nil, fmt.Errorf("list chat rule readers (%s): %w", rule.TargetType, rErr)
		}
		for _, uid := range uids {
			if uid != "" {
				readers[uid] = struct{}{}
			}
		}
	}

	// Explicit per-user overrides take highest precedence (after moderator/owner).
	for _, m := range cfg.ExplicitMembers {
		if m.UserID == "" {
			continue
		}
		if _, isMod := modSet[m.UserID]; isMod {
			continue
		}
		if m.CanRead {
			readers[m.UserID] = struct{}{}
		} else {
			delete(readers, m.UserID)
		}
	}

	// Strictly filter out anyone who is no longer a fest member (or moderator/owner).
	for uid := range readers {
		if _, isMod := modSet[uid]; isMod {
			continue
		}
		if _, isMember := memberSet[uid]; !isMember {
			delete(readers, uid)
		}
	}

	return readers, nil
}
