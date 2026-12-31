DROP TABLE IF EXISTS chat_read_cursors;
DROP TABLE IF EXISTS chat_message_reactions;
DROP TABLE IF EXISTS chat_message_attachments;
DROP TABLE IF EXISTS chat_messages;
DROP TABLE IF EXISTS chat_channel_members;
DROP TABLE IF EXISTS chat_channel_rules;
DROP TABLE IF EXISTS chat_channels;

DELETE FROM fest_group_permissions WHERE permission_key = 'fest.chat.manage';
DELETE FROM permissions WHERE key = 'fest.chat.manage';
