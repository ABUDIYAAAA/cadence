package bootstrap_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/outbox"
)

func TestChatSoftDelete_ClearsLeaksAndEnqueuesMediaDelete(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	now := time.Now().UTC()

	var ownerID, festID, channelID, parentMsgID, targetMsgID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'chat-del@example.com', 'Owner')
		RETURNING id::text
	`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('chat-del-fest', 'Chat Del Fest', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO chat_channels (fest_id, slug, name, scope_type, created_by)
		VALUES ($1::uuid, 'general', 'General', 'fest', $2::uuid)
		RETURNING id::text
	`, festID, ownerID).Scan(&channelID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO chat_messages (channel_id, author_id, body)
		VALUES ($1::uuid, $2::uuid, 'secret parent message')
		RETURNING id::text
	`, channelID, ownerID).Scan(&parentMsgID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO chat_messages (channel_id, author_id, body, reply_to_id)
		VALUES ($1::uuid, $2::uuid, 'sensitive body', $3::uuid)
		RETURNING id::text
	`, channelID, ownerID, parentMsgID).Scan(&targetMsgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_message_attachments (message_id, file_name, file_url, storage_key, content_type, size_bytes)
		VALUES ($1::uuid, 'secret.png', 'https://cdn.example.com/chat/secret.png', 'chat/secret.png', 'image/png', 1024)
	`, targetMsgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_message_reactions (message_id, user_id, emoji)
		VALUES ($1::uuid, $2::uuid, '👍')
	`, targetMsgID, ownerID); err != nil {
		t.Fatal(err)
	}

	outboxWriter := outbox.NewWriter(pool)
	chatRepo := chat.NewRepository(pool, nil).WithOutbox(outboxWriter)

	if err := chatRepo.SoftDeleteMessage(ctx, channelID, targetMsgID, ownerID, false); err != nil {
		t.Fatalf("SoftDeleteMessage failed: %v", err)
	}

	// Verify attachment & reaction rows were deleted.
	var attCount, reactCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM chat_message_attachments WHERE message_id = $1::uuid`, targetMsgID).Scan(&attCount)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM chat_message_reactions WHERE message_id = $1::uuid`, targetMsgID).Scan(&reactCount)
	if attCount != 0 || reactCount != 0 {
		t.Fatalf("expected 0 attachments and 0 reactions after soft delete, got att=%d react=%d", attCount, reactCount)
	}

	// Verify media.delete_objects outbox job was enqueued with storage_key.
	var payload string
	if err := pool.QueryRow(ctx, `
		SELECT payload::text FROM outbox_events
		WHERE event_type = 'media.delete_objects'
		ORDER BY created_at DESC LIMIT 1
	`).Scan(&payload); err != nil {
		t.Fatalf("expected media.delete_objects outbox event, got error: %v", err)
	}
	if !strings.Contains(payload, "chat/secret.png") {
		t.Fatalf("expected outbox payload to contain 'chat/secret.png', got %s", payload)
	}

	// Even if stale attachment/reaction/reply_to rows exist on a deleted message, hydrateMessages must skip them.
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_message_attachments (message_id, file_name, file_url, storage_key, content_type, size_bytes)
		VALUES ($1::uuid, 'stale.png', 'https://cdn.example.com/chat/stale.png', 'chat/stale.png', 'image/png', 100)
	`, targetMsgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_message_reactions (message_id, user_id, emoji)
		VALUES ($1::uuid, $2::uuid, '🔥')
	`, targetMsgID, ownerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE chat_messages SET reply_to_id = $2::uuid WHERE id = $1::uuid`, targetMsgID, parentMsgID); err != nil {
		t.Fatal(err)
	}

	msg, err := chatRepo.GetMessageByID(ctx, channelID, targetMsgID, ownerID)
	if err != nil {
		t.Fatalf("GetMessageByID failed: %v", err)
	}
	if msg.DeletedAt == nil {
		t.Fatal("expected DeletedAt to be set")
	}
	if msg.Body != "" || len(msg.Attachments) != 0 || len(msg.Reactions) != 0 || msg.ReplyTo != nil || msg.ReplyToID != nil {
		t.Fatalf("expected deleted message to leak no body/attachments/reactions/reply_to, got %+v", msg)
	}
}
