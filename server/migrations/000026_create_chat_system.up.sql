-- Chat management permission (default: owner & organiser).
INSERT INTO permissions (key, category, description, default_roles)
VALUES
    ('fest.chat.manage', 'chat', 'Create/archive chat channels, configure read/send rules, pin and moderate messages', ARRAY['owner', 'organiser'])
ON CONFLICT (key) DO UPDATE
SET category = EXCLUDED.category,
    description = EXCLUDED.description,
    default_roles = EXCLUDED.default_roles;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.chat.manage'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name IN ('owner', 'organiser')
ON CONFLICT (group_id, permission_key) DO NOTHING;

-- Channels (linked to fest, event, or custom audience).
CREATE TABLE IF NOT EXISTS chat_channels (
    id                             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id                        UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    event_id                       UUID REFERENCES events(id) ON DELETE CASCADE,
    slug                           TEXT NOT NULL,
    name                           TEXT NOT NULL,
    description                    TEXT NOT NULL DEFAULT '',
    scope_type                     TEXT NOT NULL CHECK (scope_type IN ('fest', 'event', 'custom')),
    is_archived                    BOOLEAN NOT NULL DEFAULT FALSE,
    allow_read_all_fest            BOOLEAN NOT NULL DEFAULT FALSE,
    allow_send_all_readers         BOOLEAN NOT NULL DEFAULT TRUE,
    allow_mention_everyone_readers BOOLEAN NOT NULL DEFAULT FALSE,
    created_by                     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at                     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at                     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (fest_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_chat_channels_fest ON chat_channels (fest_id);
CREATE INDEX IF NOT EXISTS idx_chat_channels_event ON chat_channels (event_id) WHERE event_id IS NOT NULL;

-- Dynamic audience rules (role, event_participants, event_organisers).
CREATE TABLE IF NOT EXISTS chat_channel_rules (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    channel_id             UUID NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
    target_type            TEXT NOT NULL CHECK (target_type IN ('role', 'event_participants', 'event_organisers')),
    target_id              UUID NOT NULL,
    can_read               BOOLEAN NOT NULL DEFAULT TRUE,
    can_send               BOOLEAN NOT NULL DEFAULT TRUE,
    can_mention_everyone   BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (channel_id, target_type, target_id)
);

CREATE INDEX IF NOT EXISTS idx_chat_channel_rules_channel ON chat_channel_rules (channel_id);

-- Explicit per-user access overrides.
CREATE TABLE IF NOT EXISTS chat_channel_members (
    channel_id           UUID NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
    user_id              UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    can_read             BOOLEAN NOT NULL DEFAULT TRUE,
    can_send             BOOLEAN NOT NULL DEFAULT TRUE,
    can_mention_everyone BOOLEAN NOT NULL DEFAULT FALSE,
    added_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (channel_id, user_id)
);

-- Messages (soft-delete preserves reply integrity).
CREATE TABLE IF NOT EXISTS chat_messages (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    channel_id         UUID NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
    author_id          UUID REFERENCES users(id) ON DELETE SET NULL,
    reply_to_id        UUID REFERENCES chat_messages(id) ON DELETE SET NULL,
    body               TEXT NOT NULL,
    mentioned_user_ids UUID[] NOT NULL DEFAULT '{}',
    mentioned_role_ids UUID[] NOT NULL DEFAULT '{}',
    mention_everyone   BOOLEAN NOT NULL DEFAULT FALSE,
    is_pinned          BOOLEAN NOT NULL DEFAULT FALSE,
    pinned_at          TIMESTAMPTZ,
    pinned_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    edited_at          TIMESTAMPTZ,
    deleted_at         TIMESTAMPTZ,
    deleted_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_chat_messages_channel_cursor
    ON chat_messages (channel_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_chat_messages_pins
    ON chat_messages (channel_id, pinned_at DESC)
    WHERE is_pinned = TRUE AND deleted_at IS NULL;

-- Attachments (stored in R2).
CREATE TABLE IF NOT EXISTS chat_message_attachments (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    message_id   UUID NOT NULL REFERENCES chat_messages(id) ON DELETE CASCADE,
    file_name    TEXT NOT NULL,
    file_url     TEXT NOT NULL,
    storage_key  TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL CHECK (size_bytes >= 0),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_chat_attachments_message ON chat_message_attachments (message_id);

-- Reactions.
CREATE TABLE IF NOT EXISTS chat_message_reactions (
    message_id UUID NOT NULL REFERENCES chat_messages(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (message_id, user_id, emoji)
);

-- Unread / last-read cursor per user per channel.
CREATE TABLE IF NOT EXISTS chat_read_cursors (
    channel_id           UUID NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
    user_id              UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    last_read_message_id UUID REFERENCES chat_messages(id) ON DELETE SET NULL,
    last_read_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (channel_id, user_id)
);
