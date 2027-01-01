package chat

import (
	"errors"
	"time"
)

const (
	ScopeFest   = "fest"
	ScopeEvent  = "event"
	ScopeCustom = "custom"

	RuleTargetRole              = "role"
	RuleTargetEventParticipants = "event_participants"
	RuleTargetEventOrganisers   = "event_organisers"

	MaxMessageRunes        = 2000
	MaxMentionedUsers      = 20
	MaxMentionedRoles      = 5
	MaxAttachmentsPerMsg   = 5
	MaxAttachmentBytes     = 15 << 20 // 15 MiB
	NotificationQueueName  = "chat_notifications"
	NotificationDLQName    = "chat_notifications.dlq"
	SendRateLimitCount     = 15
	SendRateLimitWindow    = 10 * time.Second
)

var (
	ErrChannelNotFound      = errors.New("chat channel not found")
	ErrMessageNotFound      = errors.New("chat message not found")
	ErrChannelSlugTaken     = errors.New("channel slug already exists in this fest")
	ErrForbidden            = errors.New("insufficient permissions for this chat channel")
	ErrChannelArchived      = errors.New("channel is archived and read-only")
	ErrMentionEveryoneBlock = errors.New("you do not have permission to mention @everyone or roles in this channel")
	ErrInvalidScope         = errors.New("scope_type must be fest, event, or custom")
	ErrEventIDRequired      = errors.New("event_id is required when scope_type is event")
	ErrInvalidChannelName   = errors.New("channel name must be between 2 and 80 characters")
	ErrInvalidRuleTarget    = errors.New("rule target_type must be role, event_participants, or event_organisers")
	ErrInvalidMessageBody   = errors.New("message body must be between 1 and 2000 characters (unless attaching files)")
	ErrTooManyMentions      = errors.New("too many mentions in a single message")
	ErrTooManyAttachments   = errors.New("maximum 5 attachments per message")
	ErrAttachmentTooLarge   = errors.New("attachment exceeds maximum size of 15 MB")
	ErrInvalidAttachment    = errors.New("unsupported attachment file type")
	ErrInvalidEmoji         = errors.New("invalid reaction emoji")
	ErrRateLimited          = errors.New("sending messages too fast; please slow down")
	ErrStorageUnavailable   = errors.New("attachment storage is not configured")
)

type ChannelAccess struct {
	CanRead            bool `json:"can_read"`
	CanSend            bool `json:"can_send"`
	CanMentionEveryone bool `json:"can_mention_everyone"`
	CanModerate        bool `json:"can_moderate"`
}

type Channel struct {
	ID                          string        `json:"id"`
	FestID                      string        `json:"fest_id"`
	EventID                     *string       `json:"event_id,omitempty"`
	Slug                        string        `json:"slug"`
	Name                        string        `json:"name"`
	Description                 string        `json:"description"`
	ScopeType                   string        `json:"scope_type"`
	IsArchived                  bool          `json:"is_archived"`
	AllowReadAllFest            bool          `json:"allow_read_all_fest"`
	AllowSendAllReaders         bool          `json:"allow_send_all_readers"`
	AllowMentionEveryoneReaders bool          `json:"allow_mention_everyone_readers"`
	CreatedBy                   *string       `json:"created_by,omitempty"`
	CreatedAt                   time.Time     `json:"created_at"`
	UpdatedAt                   time.Time     `json:"updated_at"`
	UnreadCount                 int           `json:"unread_count"`
	MyAccess                    ChannelAccess `json:"my_access"`
	Rules                       []ChannelRule `json:"rules,omitempty"`
	Members                     []ChannelMember `json:"members,omitempty"`
}

type ChannelRule struct {
	ID                 string `json:"id,omitempty"`
	ChannelID          string `json:"channel_id,omitempty"`
	TargetType         string `json:"target_type"`
	TargetID           string `json:"target_id"`
	CanRead            bool   `json:"can_read"`
	CanSend            bool   `json:"can_send"`
	CanMentionEveryone bool   `json:"can_mention_everyone"`
}

type ChannelMember struct {
	ChannelID          string    `json:"channel_id,omitempty"`
	UserID             string    `json:"user_id"`
	Email              string    `json:"email,omitempty"`
	Name               string    `json:"name,omitempty"`
	CanRead            bool      `json:"can_read"`
	CanSend            bool      `json:"can_send"`
	CanMentionEveryone bool      `json:"can_mention_everyone"`
	AddedBy            *string   `json:"added_by,omitempty"`
	CreatedAt          time.Time `json:"created_at,omitempty"`
}

type Attachment struct {
	ID          string    `json:"id"`
	MessageID   string    `json:"message_id,omitempty"`
	FileName    string    `json:"file_name"`
	FileURL     string    `json:"file_url"`
	StorageKey  string    `json:"-"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

type ReactionSummary struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
	Reacted bool `json:"reacted"`
}

type ReplyPreview struct {
	ID         string  `json:"id"`
	AuthorID   *string `json:"author_id,omitempty"`
	AuthorName string  `json:"author_name"`
	Body       string  `json:"body"`
	Deleted    bool    `json:"deleted"`
}

type Message struct {
	ID               string            `json:"id"`
	ChannelID        string            `json:"channel_id"`
	AuthorID         *string           `json:"author_id,omitempty"`
	AuthorEmail      string            `json:"author_email,omitempty"`
	AuthorName       string            `json:"author_name,omitempty"`
	ReplyToID        *string           `json:"reply_to_id,omitempty"`
	ReplyTo          *ReplyPreview     `json:"reply_to,omitempty"`
	Body             string            `json:"body"`
	MentionedUserIDs []string          `json:"mentioned_user_ids"`
	MentionedRoleIDs []string          `json:"mentioned_role_ids"`
	MentionEveryone  bool              `json:"mention_everyone"`
	IsPinned         bool              `json:"is_pinned"`
	PinnedAt         *time.Time        `json:"pinned_at,omitempty"`
	PinnedBy         *string           `json:"pinned_by,omitempty"`
	EditedAt         *time.Time        `json:"edited_at,omitempty"`
	DeletedAt        *time.Time        `json:"deleted_at,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	Attachments      []Attachment      `json:"attachments"`
	Reactions        []ReactionSummary `json:"reactions"`
}

type CreateChannelRequest struct {
	Name                        string          `json:"name"`
	Slug                        string          `json:"slug,omitempty"`
	Description                 string          `json:"description,omitempty"`
	ScopeType                   string          `json:"scope_type"`
	EventID                     *string         `json:"event_id,omitempty"`
	AllowReadAllFest            *bool           `json:"allow_read_all_fest,omitempty"`
	AllowSendAllReaders         *bool           `json:"allow_send_all_readers,omitempty"`
	AllowMentionEveryoneReaders *bool           `json:"allow_mention_everyone_readers,omitempty"`
	Rules                       []ChannelRule   `json:"rules,omitempty"`
	Members                     []ChannelMember `json:"members,omitempty"`
}

type UpdateChannelRequest struct {
	Name                        *string `json:"name,omitempty"`
	Description                 *string `json:"description,omitempty"`
	IsArchived                  *bool   `json:"is_archived,omitempty"`
	AllowReadAllFest            *bool   `json:"allow_read_all_fest,omitempty"`
	AllowSendAllReaders         *bool   `json:"allow_send_all_readers,omitempty"`
	AllowMentionEveryoneReaders *bool   `json:"allow_mention_everyone_readers,omitempty"`
}

type ReplaceRulesRequest struct {
	Rules []ChannelRule `json:"rules"`
}

type UpsertMemberRequest struct {
	UserID             string `json:"user_id"`
	CanRead            *bool  `json:"can_read,omitempty"`
	CanSend            *bool  `json:"can_send,omitempty"`
	CanMentionEveryone *bool  `json:"can_mention_everyone,omitempty"`
}

type SendMessageRequest struct {
	Body             string   `json:"body"`
	ReplyToID        *string  `json:"reply_to_id,omitempty"`
	MentionedUserIDs []string `json:"mentioned_user_ids,omitempty"`
	MentionedRoleIDs []string `json:"mentioned_role_ids,omitempty"`
	MentionEveryone  bool     `json:"mention_everyone,omitempty"`
}

type EditMessageRequest struct {
	Body string `json:"body"`
}

type MarkReadRequest struct {
	LastReadMessageID string `json:"last_read_message_id"`
}

type MessagesPageResponse struct {
	Messages   []Message `json:"messages"`
	NextCursor *string   `json:"next_cursor,omitempty"`
	HasMore    bool      `json:"has_more"`
}

type UploadedAttachment struct {
	FileName    string
	ContentType string
	Data        []byte
}

// NotificationJob is published to RabbitMQ for asynchronous mention fan-out.
type NotificationJob struct {
	FestID           string   `json:"fest_id"`
	FestSlug         string   `json:"fest_slug"`
	FestName         string   `json:"fest_name"`
	ChannelID        string   `json:"channel_id"`
	ChannelName      string   `json:"channel_name"`
	MessageID        string   `json:"message_id"`
	AuthorID         string   `json:"author_id"`
	AuthorName       string   `json:"author_name"`
	Snippet          string   `json:"snippet"`
	MentionedUserIDs []string `json:"mentioned_user_ids,omitempty"`
	MentionedRoleIDs []string `json:"mentioned_role_ids,omitempty"`
	MentionEveryone  bool     `json:"mention_everyone,omitempty"`
}

// RealtimeChatEvent is delivered inside realtime.Envelope{Type: "event"} on chat:<channelID>.
type RealtimeChatEvent struct {
	Event     string `json:"event"`
	ChannelID string `json:"channel_id"`
	Data      any    `json:"data"`
}
