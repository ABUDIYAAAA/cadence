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
		var isFestMember bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM fest_members WHERE fest_id = $1 AND user_id = $2::uuid)
		`, festID, userID).Scan(&isFestMember); err != nil {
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
		inEvent, err := r.isUserInEvent(ctx, festID, *ch.EventID, userID)
		if err != nil {
			return ChannelAccess{}, err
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
	rows, err := r.db.Query(ctx, `
		SELECT r.can_read, r.can_send, r.can_mention_everyone
		FROM chat_channel_rules r
		WHERE r.channel_id = $1
		  AND (
		      (r.target_type = 'role' AND EXISTS (
		          SELECT 1 FROM fest_members fm
		          JOIN fest_member_groups fmg ON fmg.member_id = fm.id
		          WHERE fm.fest_id = $2 AND fm.user_id = $3::uuid AND fmg.group_id = r.target_id
		      ))
		      OR (r.target_type = 'event_participants' AND EXISTS (
		          SELECT 1 FROM event_registrations er
		          WHERE er.event_id = r.target_id
		            AND er.status = 'confirmed'
		            AND (
		                er.user_id = $3::uuid
		                OR EXISTS (
		                    SELECT 1 FROM event_team_members tm
		                    WHERE tm.team_id = er.team_id AND tm.user_id = $3::uuid
		                )
		            )
		      ))
		      OR (r.target_type = 'event_organisers' AND EXISTS (
		          SELECT 1 FROM event_organisers eo
		          JOIN fest_members fm ON fm.id = eo.member_id
		          WHERE eo.event_id = r.target_id AND fm.user_id = $3::uuid
		      ))
		  )
	`, ch.ID, festID, userID)
	if err != nil {
		return ChannelAccess{}, fmt.Errorf("evaluate chat channel rules: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var cr, cs, cm bool
		if err := rows.Scan(&cr, &cs, &cm); err != nil {
			return ChannelAccess{}, fmt.Errorf("scan chat rule access: %w", err)
		}
		if cr {
			access.CanRead = true
		}
		if cs {
			access.CanSend = true
		}
		if cm {
			access.CanMentionEveryone = true
		}
	}
	return access, rows.Err()
}

func (r *Repository) isUserInEvent(ctx context.Context, festID, eventID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM event_registrations er
			WHERE er.event_id = $1::uuid
			  AND er.status = 'confirmed'
			  AND (
			      er.user_id = $3::uuid
			      OR EXISTS (
			          SELECT 1 FROM event_team_members tm
			          WHERE tm.team_id = er.team_id AND tm.user_id = $3::uuid
			      )
			  )
		) OR EXISTS (
			SELECT 1 FROM event_organisers eo
			JOIN fest_members fm ON fm.id = eo.member_id
			WHERE eo.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id = $3::uuid
		) OR EXISTS (
			SELECT 1 FROM event_pocs ep
			JOIN fest_members fm ON fm.id = ep.member_id
			WHERE ep.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id = $3::uuid
		)
	`, eventID, festID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check user in event for chat: %w", err)
	}
	return ok, nil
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

// CanReadChannel checks if userID may subscribe to chat:<channelID> (used by WebSocket TopicAuthorizer).
func (r *Repository) CanReadChannel(ctx context.Context, channelID, userID string) (bool, error) {
	var (
		ch       Channel
		ownerID  string
		hasAdmin bool
	)
	err := r.db.QueryRow(ctx, `
		SELECT c.id, c.fest_id, c.event_id, c.slug, c.name, c.description, c.scope_type,
		       c.is_archived, c.allow_read_all_fest, c.allow_send_all_readers, c.allow_mention_everyone_readers,
		       f.owner_id,
		       EXISTS (
		           SELECT 1 FROM fest_members fm
		           JOIN fest_member_groups fmg ON fmg.member_id = fm.id
		           JOIN fest_group_permissions fgp ON fgp.group_id = fmg.group_id
		           WHERE fm.fest_id = c.fest_id
		             AND fm.user_id = $2::uuid
		             AND fgp.permission_key = $3
		       )
		FROM chat_channels c
		JOIN fests f ON f.id = c.fest_id
		WHERE c.id = $1::uuid
	`, channelID, userID, fests.PermFestChatManage).Scan(
		&ch.ID, &ch.FestID, &ch.EventID, &ch.Slug, &ch.Name, &ch.Description, &ch.ScopeType,
		&ch.IsArchived, &ch.AllowReadAllFest, &ch.AllowSendAllReaders, &ch.AllowMentionEveryoneReaders,
		&ownerID, &hasAdmin,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrChannelNotFound
		}
		return false, err
	}
	if ownerID == userID || hasAdmin {
		return true, nil
	}
	access, err := r.ResolveAccess(ctx, &fests.Fest{ID: ch.FestID, OwnerID: ownerID}, &ch, userID, false)
	if err != nil {
		return false, err
	}
	return access.CanRead, nil
}

// ResolveMentionRecipients resolves all unique user IDs to notify for @user, @role, and @everyone in a channel.
func (r *Repository) ResolveMentionRecipients(ctx context.Context, job NotificationJob) ([]struct {
	UserID string
	Kind   string
}, error) {
	byUser := make(map[string]string)

	// 1. @everyone / @here -> all users with read access to the channel.
	if job.MentionEveryone {
		rows, err := r.db.Query(ctx, `
			SELECT DISTINCT fm.user_id
			FROM fest_members fm
			WHERE fm.fest_id = $1::uuid AND fm.user_id IS NOT NULL
		`, job.FestID)
		if err == nil {
			for rows.Next() {
				var uid string
				if rows.Scan(&uid) == nil && uid != "" && uid != job.AuthorID {
					byUser[uid] = "everyone"
				}
			}
			rows.Close()
		}
	}

	// 2. @role -> all users belonging to the mentioned roles in this fest.
	if len(job.MentionedRoleIDs) > 0 {
		rows, err := r.db.Query(ctx, `
			SELECT DISTINCT fm.user_id
			FROM fest_members fm
			JOIN fest_member_groups fmg ON fmg.member_id = fm.id
			WHERE fm.fest_id = $1::uuid
			  AND fmg.group_id = ANY($2::uuid[])
			  AND fm.user_id IS NOT NULL
		`, job.FestID, job.MentionedRoleIDs)
		if err == nil {
			for rows.Next() {
				var uid string
				if rows.Scan(&uid) == nil && uid != "" && uid != job.AuthorID {
					byUser[uid] = "role"
				}
			}
			rows.Close()
		}
	}

	// 3. Explicit @user mentions (highest priority label).
	for _, uid := range job.MentionedUserIDs {
		if uid != "" && uid != job.AuthorID {
			byUser[uid] = "user"
		}
	}

	out := make([]struct {
		UserID string
		Kind   string
	}, 0, len(byUser))
	for uid, kind := range byUser {
		out = append(out, struct {
			UserID string
			Kind   string
		}{UserID: uid, Kind: kind})
	}
	return out, nil
}
