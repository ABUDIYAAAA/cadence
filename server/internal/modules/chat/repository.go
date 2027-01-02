package chat

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type Repository struct {
	db            *pgxpool.Pool
	redis         *redis.Client
	festAudience  FestAudienceReader
	eventAudience EventAudienceReader
	outboxWriter  *outbox.Writer
}

func NewRepository(db *pgxpool.Pool, redisClient *redis.Client) *Repository {
	return &Repository{db: db, redis: redisClient}
}

// WithAudience wires the consumer-defined fests and events membership seams so chat never
// queries fests or events tables directly.
func (r *Repository) WithAudience(fa FestAudienceReader, ea EventAudienceReader) *Repository {
	r.festAudience = fa
	r.eventAudience = ea
	return r
}

// WithOutbox wires the transactional outbox writer so chat mention fan-out jobs commit atomically
// with the message itself.
func (r *Repository) WithOutbox(w *outbox.Writer) *Repository {
	r.outboxWriter = w
	return r
}

// --- Channels ---

func (r *Repository) ListChannels(ctx context.Context, festID, userID string) ([]Channel, error) {
	rows, err := r.db.Query(ctx, `
		SELECT c.id, c.fest_id, c.event_id, c.slug, c.name, c.description, c.scope_type,
		       c.is_archived, c.allow_read_all_fest, c.allow_send_all_readers, c.allow_mention_everyone_readers,
		       c.created_by, c.created_at, c.updated_at,
		       (
		           SELECT COUNT(*) FROM chat_messages m
		           LEFT JOIN chat_read_cursors rc ON rc.channel_id = c.id AND rc.user_id = $2::uuid
		           WHERE m.channel_id = c.id
		             AND m.deleted_at IS NULL
		             AND m.author_id IS DISTINCT FROM $2::uuid
		             AND (rc.last_read_at IS NULL OR m.created_at > rc.last_read_at)
		       ) AS unread_count
		FROM chat_channels c
		WHERE c.fest_id = $1::uuid
		ORDER BY c.is_archived ASC, c.scope_type ASC, c.name ASC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list chat channels: %w", err)
	}
	defer rows.Close()

	out := make([]Channel, 0)
	for rows.Next() {
		var ch Channel
		if err := rows.Scan(
			&ch.ID, &ch.FestID, &ch.EventID, &ch.Slug, &ch.Name, &ch.Description, &ch.ScopeType,
			&ch.IsArchived, &ch.AllowReadAllFest, &ch.AllowSendAllReaders, &ch.AllowMentionEveryoneReaders,
			&ch.CreatedBy, &ch.CreatedAt, &ch.UpdatedAt, &ch.UnreadCount,
		); err != nil {
			return nil, fmt.Errorf("scan chat channel: %w", err)
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (r *Repository) GetChannelByID(ctx context.Context, festID, channelID string, includeConfig bool) (*Channel, error) {
	var ch Channel
	err := r.db.QueryRow(ctx, `
		SELECT id, fest_id, event_id, slug, name, description, scope_type,
		       is_archived, allow_read_all_fest, allow_send_all_readers, allow_mention_everyone_readers,
		       created_by, created_at, updated_at
		FROM chat_channels
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, channelID).Scan(
		&ch.ID, &ch.FestID, &ch.EventID, &ch.Slug, &ch.Name, &ch.Description, &ch.ScopeType,
		&ch.IsArchived, &ch.AllowReadAllFest, &ch.AllowSendAllReaders, &ch.AllowMentionEveryoneReaders,
		&ch.CreatedBy, &ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrChannelNotFound
		}
		return nil, fmt.Errorf("get chat channel: %w", err)
	}

	if includeConfig {
		rules, err := r.ListRules(ctx, ch.ID)
		if err != nil {
			return nil, err
		}
		members, err := r.ListMembers(ctx, ch.ID)
		if err != nil {
			return nil, err
		}
		ch.Rules = rules
		ch.Members = members
	}
	return &ch, nil
}

func (r *Repository) CreateChannel(ctx context.Context, ch Channel, rules []ChannelRule, members []ChannelMember) (*Channel, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create channel tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	err = tx.QueryRow(ctx, `
		INSERT INTO chat_channels (
			fest_id, event_id, slug, name, description, scope_type,
			is_archived, allow_read_all_fest, allow_send_all_readers, allow_mention_everyone_readers, created_by
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING id, created_at, updated_at
	`,
		ch.FestID, ch.EventID, ch.Slug, ch.Name, ch.Description, ch.ScopeType,
		ch.IsArchived, ch.AllowReadAllFest, ch.AllowSendAllReaders, ch.AllowMentionEveryoneReaders, ch.CreatedBy,
	).Scan(&ch.ID, &ch.CreatedAt, &ch.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrChannelSlugTaken
		}
		return nil, fmt.Errorf("insert chat channel: %w", err)
	}

	if len(rules) > 0 {
		if err := replaceRulesTx(ctx, tx, ch.ID, rules); err != nil {
			return nil, err
		}
	}
	for _, m := range members {
		if _, err := tx.Exec(ctx, `
			INSERT INTO chat_channel_members (channel_id, user_id, can_read, can_send, can_mention_everyone, added_by)
			VALUES ($1, $2::uuid, $3, $4, $5, $6)
			ON CONFLICT (channel_id, user_id) DO UPDATE
			SET can_read = EXCLUDED.can_read,
			    can_send = EXCLUDED.can_send,
			    can_mention_everyone = EXCLUDED.can_mention_everyone
		`, ch.ID, m.UserID, m.CanRead, m.CanSend, m.CanMentionEveryone, ch.CreatedBy); err != nil {
			return nil, fmt.Errorf("insert initial chat member: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create channel tx: %w", err)
	}
	return r.GetChannelByID(ctx, ch.FestID, ch.ID, true)
}

func (r *Repository) UpdateChannel(ctx context.Context, ch Channel) (*Channel, error) {
	_, err := r.db.Exec(ctx, `
		UPDATE chat_channels
		SET name = $3,
		    description = $4,
		    is_archived = $5,
		    allow_read_all_fest = $6,
		    allow_send_all_readers = $7,
		    allow_mention_everyone_readers = $8,
		    updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, ch.FestID, ch.ID, ch.Name, ch.Description, ch.IsArchived,
		ch.AllowReadAllFest, ch.AllowSendAllReaders, ch.AllowMentionEveryoneReaders)
	if err != nil {
		return nil, fmt.Errorf("update chat channel: %w", err)
	}
	r.InvalidateChannelPermCache(ctx, ch.ID)
	return r.GetChannelByID(ctx, ch.FestID, ch.ID, true)
}

func (r *Repository) ListRules(ctx context.Context, channelID string) ([]ChannelRule, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, channel_id, target_type, target_id, can_read, can_send, can_mention_everyone
		FROM chat_channel_rules
		WHERE channel_id = $1::uuid
		ORDER BY target_type ASC, target_id ASC
	`, channelID)
	if err != nil {
		return nil, fmt.Errorf("list channel rules: %w", err)
	}
	defer rows.Close()

	out := make([]ChannelRule, 0)
	for rows.Next() {
		var rule ChannelRule
		if err := rows.Scan(&rule.ID, &rule.ChannelID, &rule.TargetType, &rule.TargetID,
			&rule.CanRead, &rule.CanSend, &rule.CanMentionEveryone); err != nil {
			return nil, fmt.Errorf("scan channel rule: %w", err)
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

func replaceRulesTx(ctx context.Context, tx pgx.Tx, channelID string, rules []ChannelRule) error {
	if _, err := tx.Exec(ctx, `DELETE FROM chat_channel_rules WHERE channel_id = $1::uuid`, channelID); err != nil {
		return fmt.Errorf("clear channel rules: %w", err)
	}
	for _, rule := range rules {
		if _, err := tx.Exec(ctx, `
			INSERT INTO chat_channel_rules (channel_id, target_type, target_id, can_read, can_send, can_mention_everyone)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6)
			ON CONFLICT (channel_id, target_type, target_id) DO UPDATE
			SET can_read = EXCLUDED.can_read,
			    can_send = EXCLUDED.can_send,
			    can_mention_everyone = EXCLUDED.can_mention_everyone
		`, channelID, rule.TargetType, rule.TargetID, rule.CanRead, rule.CanSend, rule.CanMentionEveryone); err != nil {
			return fmt.Errorf("insert channel rule: %w", err)
		}
	}
	return nil
}

func (r *Repository) ReplaceRules(ctx context.Context, channelID string, rules []ChannelRule) ([]ChannelRule, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin replace rules tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := replaceRulesTx(ctx, tx, channelID, rules); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit replace rules tx: %w", err)
	}
	r.InvalidateChannelPermCache(ctx, channelID)
	return r.ListRules(ctx, channelID)
}

func (r *Repository) ListMembers(ctx context.Context, channelID string) ([]ChannelMember, error) {
	rows, err := r.db.Query(ctx, `
		SELECT m.channel_id, m.user_id, u.email, u.name, m.can_read, m.can_send, m.can_mention_everyone, m.added_by, m.created_at
		FROM chat_channel_members m
		JOIN users u ON u.id = m.user_id
		WHERE m.channel_id = $1::uuid
		ORDER BY m.created_at ASC
	`, channelID)
	if err != nil {
		return nil, fmt.Errorf("list channel members: %w", err)
	}
	defer rows.Close()

	out := make([]ChannelMember, 0)
	for rows.Next() {
		var m ChannelMember
		if err := rows.Scan(&m.ChannelID, &m.UserID, &m.Email, &m.Name, &m.CanRead, &m.CanSend, &m.CanMentionEveryone, &m.AddedBy, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan channel member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *Repository) UpsertMember(ctx context.Context, m ChannelMember) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO chat_channel_members (channel_id, user_id, can_read, can_send, can_mention_everyone, added_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6)
		ON CONFLICT (channel_id, user_id) DO UPDATE
		SET can_read = EXCLUDED.can_read,
		    can_send = EXCLUDED.can_send,
		    can_mention_everyone = EXCLUDED.can_mention_everyone
	`, m.ChannelID, m.UserID, m.CanRead, m.CanSend, m.CanMentionEveryone, m.AddedBy)
	if err != nil {
		return fmt.Errorf("upsert channel member: %w", err)
	}
	r.InvalidateUserPermCache(ctx, m.ChannelID, m.UserID)
	return nil
}

func (r *Repository) RemoveMember(ctx context.Context, channelID, userID string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM chat_channel_members WHERE channel_id = $1::uuid AND user_id = $2::uuid`, channelID, userID)
	if err != nil {
		return fmt.Errorf("remove channel member: %w", err)
	}
	r.InvalidateUserPermCache(ctx, channelID, userID)
	return nil
}

// --- Cursor Helpers ---

func encodeCursor(t time.Time, id string) string {
	raw := t.UTC().Format(time.RFC3339Nano) + "|" + id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (time.Time, string, bool) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	t, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return time.Time{}, "", false
	}
	return t, parts[1], true
}

// --- Messages ---

func (r *Repository) CreateMessage(ctx context.Context, msg Message, attachments []Attachment, notifJob *NotificationJob) (*Message, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create message tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if msg.MentionedUserIDs == nil {
		msg.MentionedUserIDs = []string{}
	}
	if msg.MentionedRoleIDs == nil {
		msg.MentionedRoleIDs = []string{}
	}

	if msg.ReplyToID != nil && strings.TrimSpace(*msg.ReplyToID) != "" {
		var replyExists bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM chat_messages
				WHERE id = $1::uuid AND channel_id = $2::uuid AND deleted_at IS NULL
			)
		`, strings.TrimSpace(*msg.ReplyToID), msg.ChannelID).Scan(&replyExists); err != nil {
			return nil, fmt.Errorf("validate reply_to_id: %w", err)
		}
		if !replyExists {
			return nil, ErrMessageNotFound
		}
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO chat_messages (
			channel_id, author_id, reply_to_id, body,
			mentioned_user_ids, mentioned_role_ids, mention_everyone
		)
		VALUES ($1::uuid, $2, $3, $4, $5::uuid[], $6::uuid[], $7)
		RETURNING id, created_at
	`, msg.ChannelID, msg.AuthorID, msg.ReplyToID, msg.Body,
		msg.MentionedUserIDs, msg.MentionedRoleIDs, msg.MentionEveryone).Scan(&msg.ID, &msg.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert chat message: %w", err)
	}

	msg.Attachments = make([]Attachment, 0, len(attachments))
	for _, att := range attachments {
		var saved Attachment
		if err := tx.QueryRow(ctx, `
			INSERT INTO chat_message_attachments (message_id, file_name, file_url, storage_key, content_type, size_bytes)
			VALUES ($1::uuid, $2, $3, $4, $5, $6)
			RETURNING id, message_id, file_name, file_url, content_type, size_bytes, created_at
		`, msg.ID, att.FileName, att.FileURL, att.StorageKey, att.ContentType, att.SizeBytes).Scan(
			&saved.ID, &saved.MessageID, &saved.FileName, &saved.FileURL, &saved.ContentType, &saved.SizeBytes, &saved.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("insert chat attachment: %w", err)
		}
		msg.Attachments = append(msg.Attachments, saved)
	}

	if notifJob != nil && r.outboxWriter != nil {
		job := *notifJob
		job.MessageID = msg.ID
		if job.AuthorName == "" && job.AuthorID != "" {
			var name string
			if err := tx.QueryRow(ctx, `SELECT COALESCE(name, '') FROM users WHERE id = $1::uuid`, job.AuthorID).Scan(&name); err == nil {
				job.AuthorName = name
			}
		}
		if err := r.outboxWriter.EnqueueTx(ctx, tx, uuid.NewString(), NotificationQueueName, "chat.mention_fanout", job); err != nil {
			return nil, fmt.Errorf("enqueue chat mention outbox event: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create message tx: %w", err)
	}

	callerID := ""
	if msg.AuthorID != nil {
		callerID = *msg.AuthorID
	}
	return r.GetMessageByID(ctx, msg.ChannelID, msg.ID, callerID)
}

func (r *Repository) GetMessageByID(ctx context.Context, channelID, messageID, viewerID string) (*Message, error) {
	var m Message
	err := r.db.QueryRow(ctx, `
		SELECT m.id, m.channel_id, m.author_id, COALESCE(u.email, ''), COALESCE(u.name, ''),
		       m.reply_to_id, m.body, m.mentioned_user_ids, m.mentioned_role_ids, m.mention_everyone,
		       m.is_pinned, m.pinned_at, m.pinned_by, m.edited_at, m.deleted_at, m.created_at
		FROM chat_messages m
		LEFT JOIN users u ON u.id = m.author_id
		WHERE m.channel_id = $1::uuid AND m.id = $2::uuid
	`, channelID, messageID).Scan(
		&m.ID, &m.ChannelID, &m.AuthorID, &m.AuthorEmail, &m.AuthorName,
		&m.ReplyToID, &m.Body, &m.MentionedUserIDs, &m.MentionedRoleIDs, &m.MentionEveryone,
		&m.IsPinned, &m.PinnedAt, &m.PinnedBy, &m.EditedAt, &m.DeletedAt, &m.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMessageNotFound
		}
		return nil, fmt.Errorf("get chat message: %w", err)
	}
	list := []Message{m}
	if err := r.hydrateMessages(ctx, list, viewerID); err != nil {
		return nil, err
	}
	return &list[0], nil
}

func (r *Repository) ListMessages(ctx context.Context, channelID, viewerID, beforeCursor string, limit int) (*MessagesPageResponse, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	var (
		rows pgx.Rows
		err  error
	)
	if beforeCursor != "" {
		ct, cid, ok := decodeCursor(beforeCursor)
		if !ok {
			return nil, fmt.Errorf("invalid cursor")
		}
		rows, err = r.db.Query(ctx, `
			SELECT m.id, m.channel_id, m.author_id, COALESCE(u.email, ''), COALESCE(u.name, ''),
			       m.reply_to_id, m.body, m.mentioned_user_ids, m.mentioned_role_ids, m.mention_everyone,
			       m.is_pinned, m.pinned_at, m.pinned_by, m.edited_at, m.deleted_at, m.created_at
			FROM chat_messages m
			LEFT JOIN users u ON u.id = m.author_id
			WHERE m.channel_id = $1::uuid
			  AND (m.created_at, m.id) < ($2, $3::uuid)
			ORDER BY m.created_at DESC, m.id DESC
			LIMIT $4
		`, channelID, ct, cid, limit+1)
	} else {
		rows, err = r.db.Query(ctx, `
			SELECT m.id, m.channel_id, m.author_id, COALESCE(u.email, ''), COALESCE(u.name, ''),
			       m.reply_to_id, m.body, m.mentioned_user_ids, m.mentioned_role_ids, m.mention_everyone,
			       m.is_pinned, m.pinned_at, m.pinned_by, m.edited_at, m.deleted_at, m.created_at
			FROM chat_messages m
			LEFT JOIN users u ON u.id = m.author_id
			WHERE m.channel_id = $1::uuid
			ORDER BY m.created_at DESC, m.id DESC
			LIMIT $2
		`, channelID, limit+1)
	}
	if err != nil {
		return nil, fmt.Errorf("list chat messages: %w", err)
	}
	defer rows.Close()

	msgs := make([]Message, 0, limit+1)
	for rows.Next() {
		var m Message
		if err := rows.Scan(
			&m.ID, &m.ChannelID, &m.AuthorID, &m.AuthorEmail, &m.AuthorName,
			&m.ReplyToID, &m.Body, &m.MentionedUserIDs, &m.MentionedRoleIDs, &m.MentionEveryone,
			&m.IsPinned, &m.PinnedAt, &m.PinnedBy, &m.EditedAt, &m.DeletedAt, &m.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan chat message: %w", err)
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}

	var nextCursor *string
	if hasMore && len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		c := encodeCursor(last.CreatedAt, last.ID)
		nextCursor = &c
	}

	if err := r.hydrateMessages(ctx, msgs, viewerID); err != nil {
		return nil, err
	}

	return &MessagesPageResponse{
		Messages:   msgs,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func (r *Repository) hydrateMessages(ctx context.Context, msgs []Message, viewerID string) error {
	if len(msgs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(msgs))
	replyIDs := make([]string, 0)
	byIdx := make(map[string]int, len(msgs))
	for i := range msgs {
		msgs[i].Attachments = []Attachment{}
		msgs[i].Reactions = []ReactionSummary{}
		if msgs[i].DeletedAt != nil {
			msgs[i].Body = ""
			msgs[i].ReplyToID = nil
			msgs[i].ReplyTo = nil
			msgs[i].MentionedUserIDs = []string{}
			msgs[i].MentionedRoleIDs = []string{}
			continue
		}
		ids = append(ids, msgs[i].ID)
		byIdx[msgs[i].ID] = i
		if msgs[i].MentionedUserIDs == nil {
			msgs[i].MentionedUserIDs = []string{}
		}
		if msgs[i].MentionedRoleIDs == nil {
			msgs[i].MentionedRoleIDs = []string{}
		}
		if msgs[i].ReplyToID != nil && *msgs[i].ReplyToID != "" {
			replyIDs = append(replyIDs, *msgs[i].ReplyToID)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	// Attachments
	aRows, err := r.db.Query(ctx, `
		SELECT id, message_id, file_name, file_url, content_type, size_bytes, created_at
		FROM chat_message_attachments
		WHERE message_id = ANY($1::uuid[])
		ORDER BY created_at ASC
	`, ids)
	if err == nil {
		for aRows.Next() {
			var att Attachment
			if aRows.Scan(&att.ID, &att.MessageID, &att.FileName, &att.FileURL, &att.ContentType, &att.SizeBytes, &att.CreatedAt) == nil {
				if idx, ok := byIdx[att.MessageID]; ok {
					msgs[idx].Attachments = append(msgs[idx].Attachments, att)
				}
			}
		}
		aRows.Close()
	}

	// Reactions (aggregated)
	rRows, err := r.db.Query(ctx, `
		SELECT message_id, emoji, COUNT(*)::int,
		       COALESCE(BOOL_OR(user_id = $2::uuid), FALSE)
		FROM chat_message_reactions
		WHERE message_id = ANY($1::uuid[])
		GROUP BY message_id, emoji
		ORDER BY MIN(created_at) ASC
	`, ids, nullIfEmpty(viewerID))
	if err == nil {
		for rRows.Next() {
			var mid string
			var rs ReactionSummary
			if rRows.Scan(&mid, &rs.Emoji, &rs.Count, &rs.Reacted) == nil {
				if idx, ok := byIdx[mid]; ok {
					msgs[idx].Reactions = append(msgs[idx].Reactions, rs)
				}
			}
		}
		rRows.Close()
	}

	// Reply previews (strictly scoped to the same channel to prevent cross-channel/cross-fest disclosure)
	if len(replyIDs) > 0 {
		channelID := msgs[0].ChannelID
		pRows, err := r.db.Query(ctx, `
			SELECT m.id, m.author_id, COALESCE(u.name, ''), m.body, (m.deleted_at IS NOT NULL)
			FROM chat_messages m
			LEFT JOIN users u ON u.id = m.author_id
			WHERE m.id = ANY($1::uuid[]) AND m.channel_id = $2::uuid
		`, replyIDs, channelID)
		if err == nil {
			previews := make(map[string]*ReplyPreview, len(replyIDs))
			for pRows.Next() {
				var p ReplyPreview
				if pRows.Scan(&p.ID, &p.AuthorID, &p.AuthorName, &p.Body, &p.Deleted) == nil {
					if p.Deleted {
						p.Body = ""
					} else {
						p.Body = TruncateSnippet(p.Body, 120)
					}
					cp := p
					previews[p.ID] = &cp
				}
			}
			pRows.Close()
			for i := range msgs {
				if msgs[i].ReplyToID != nil {
					msgs[i].ReplyTo = previews[*msgs[i].ReplyToID]
				}
			}
		}
	}
	return nil
}

func (r *Repository) EditMessage(ctx context.Context, channelID, messageID, callerID, body string) (*Message, error) {
	var authorID *string
	var deletedAt *time.Time
	err := r.db.QueryRow(ctx, `
		SELECT author_id, deleted_at FROM chat_messages WHERE channel_id = $1::uuid AND id = $2::uuid
	`, channelID, messageID).Scan(&authorID, &deletedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMessageNotFound
		}
		return nil, err
	}
	if deletedAt != nil {
		return nil, ErrMessageNotFound
	}
	if authorID == nil || *authorID != callerID {
		return nil, ErrForbidden
	}

	if _, err := r.db.Exec(ctx, `
		UPDATE chat_messages SET body = $3, edited_at = CURRENT_TIMESTAMP
		WHERE channel_id = $1::uuid AND id = $2::uuid
	`, channelID, messageID, body); err != nil {
		return nil, fmt.Errorf("edit chat message: %w", err)
	}
	return r.GetMessageByID(ctx, channelID, messageID, callerID)
}

func (r *Repository) SoftDeleteMessage(ctx context.Context, channelID, messageID, callerID string, canModerate bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin soft delete chat message tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var authorID *string
	err = tx.QueryRow(ctx, `
		SELECT author_id FROM chat_messages WHERE channel_id = $1::uuid AND id = $2::uuid AND deleted_at IS NULL
	`, channelID, messageID).Scan(&authorID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMessageNotFound
		}
		return err
	}
	if !canModerate && (authorID == nil || *authorID != callerID) {
		return ErrForbidden
	}

	if _, err := tx.Exec(ctx, `
		UPDATE chat_messages
		SET body = '', reply_to_id = NULL, is_pinned = FALSE, deleted_at = CURRENT_TIMESTAMP, deleted_by = $3::uuid
		WHERE channel_id = $1::uuid AND id = $2::uuid
	`, channelID, messageID, callerID); err != nil {
		return fmt.Errorf("soft delete chat message: %w", err)
	}

	rows, err := tx.Query(ctx, `
		DELETE FROM chat_message_attachments
		WHERE message_id = $1::uuid
		RETURNING COALESCE(storage_key, '')
	`, messageID)
	if err != nil {
		return fmt.Errorf("delete chat message attachments: %w", err)
	}
	var deleteKeys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return fmt.Errorf("scan deleted attachment storage key: %w", err)
		}
		if key != "" {
			deleteKeys = append(deleteKeys, key)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if _, err := tx.Exec(ctx, `DELETE FROM chat_message_reactions WHERE message_id = $1::uuid`, messageID); err != nil {
		return fmt.Errorf("delete chat message reactions: %w", err)
	}

	if len(deleteKeys) > 0 && r.outboxWriter != nil {
		jobID := uuid.NewString()
		if err := r.outboxWriter.EnqueueTx(ctx, tx, jobID, media.QueueName, "media.delete_objects", media.FestLogoJob{
			JobID:      jobID,
			Kind:       media.KindDeleteObjects,
			DeleteKeys: deleteKeys,
		}); err != nil {
			return fmt.Errorf("enqueue chat attachment deletion: %w", err)
		}
	}

	return tx.Commit(ctx)
}

func (r *Repository) SetReaction(ctx context.Context, channelID, messageID, userID, emoji string, add bool) error {
	var exists bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM chat_messages
			WHERE id = $1::uuid AND channel_id = $2::uuid AND deleted_at IS NULL
		)
	`, messageID, channelID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrMessageNotFound
	}
	if add {
		_, err := r.db.Exec(ctx, `
			INSERT INTO chat_message_reactions (message_id, user_id, emoji)
			VALUES ($1::uuid, $2::uuid, $3)
			ON CONFLICT DO NOTHING
		`, messageID, userID, emoji)
		return err
	}
	_, err := r.db.Exec(ctx, `
		DELETE FROM chat_message_reactions
		WHERE message_id = $1::uuid AND user_id = $2::uuid AND emoji = $3
	`, messageID, userID, emoji)
	return err
}

func (r *Repository) SetPinned(ctx context.Context, channelID, messageID, actorID string, pin bool) (*Message, error) {
	var (
		tag pgconn.CommandTag
		err error
	)
	if pin {
		tag, err = r.db.Exec(ctx, `
			UPDATE chat_messages
			SET is_pinned = TRUE, pinned_at = CURRENT_TIMESTAMP, pinned_by = $3::uuid
			WHERE channel_id = $1::uuid AND id = $2::uuid AND deleted_at IS NULL
		`, channelID, messageID, actorID)
	} else {
		tag, err = r.db.Exec(ctx, `
			UPDATE chat_messages
			SET is_pinned = FALSE, pinned_at = NULL, pinned_by = NULL
			WHERE channel_id = $1::uuid AND id = $2::uuid AND deleted_at IS NULL
		`, channelID, messageID)
	}
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrMessageNotFound
	}
	return r.GetMessageByID(ctx, channelID, messageID, actorID)
}

func (r *Repository) ListPins(ctx context.Context, channelID, viewerID string) ([]Message, error) {
	rows, err := r.db.Query(ctx, `
		SELECT m.id, m.channel_id, m.author_id, COALESCE(u.email, ''), COALESCE(u.name, ''),
		       m.reply_to_id, m.body, m.mentioned_user_ids, m.mentioned_role_ids, m.mention_everyone,
		       m.is_pinned, m.pinned_at, m.pinned_by, m.edited_at, m.deleted_at, m.created_at
		FROM chat_messages m
		LEFT JOIN users u ON u.id = m.author_id
		WHERE m.channel_id = $1::uuid AND m.is_pinned = TRUE AND m.deleted_at IS NULL
		ORDER BY m.pinned_at DESC
		LIMIT 50
	`, channelID)
	if err != nil {
		return nil, fmt.Errorf("list pinned messages: %w", err)
	}
	defer rows.Close()

	msgs := make([]Message, 0)
	for rows.Next() {
		var m Message
		if err := rows.Scan(
			&m.ID, &m.ChannelID, &m.AuthorID, &m.AuthorEmail, &m.AuthorName,
			&m.ReplyToID, &m.Body, &m.MentionedUserIDs, &m.MentionedRoleIDs, &m.MentionEveryone,
			&m.IsPinned, &m.PinnedAt, &m.PinnedBy, &m.EditedAt, &m.DeletedAt, &m.CreatedAt,
		); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	if err := r.hydrateMessages(ctx, msgs, viewerID); err != nil {
		return nil, err
	}
	return msgs, rows.Err()
}

func (r *Repository) MarkRead(ctx context.Context, channelID, userID, lastReadMessageID string) error {
	var msgTime time.Time
	err := r.db.QueryRow(ctx, `
		SELECT created_at FROM chat_messages WHERE channel_id = $1::uuid AND id = $2::uuid
	`, channelID, lastReadMessageID).Scan(&msgTime)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMessageNotFound
		}
		return err
	}
	_, err = r.db.Exec(ctx, `
		INSERT INTO chat_read_cursors (channel_id, user_id, last_read_message_id, last_read_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4)
		ON CONFLICT (channel_id, user_id) DO UPDATE
		SET last_read_message_id = CASE
		        WHEN EXCLUDED.last_read_at >= chat_read_cursors.last_read_at THEN EXCLUDED.last_read_message_id
		        ELSE chat_read_cursors.last_read_message_id
		    END,
		    last_read_at = GREATEST(chat_read_cursors.last_read_at, EXCLUDED.last_read_at)
	`, channelID, userID, lastReadMessageID, msgTime)
	return err
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
