package bootstrap_test

import (
	"context"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestSYSCRIT05_MemberRemovalPurgesGrantsAndBlocksChat(t *testing.T) {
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
	future := now.Add(48 * time.Hour)

	var ownerID, targetUserID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'owner-sc05@example.com', 'Owner') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'target-sc05@example.com', 'Target') RETURNING id::text`).Scan(&targetUserID); err != nil {
		t.Fatal(err)
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(pool, nil, nil)
	chatRepo := chat.NewRepository(pool, nil).WithAudience(festsRepo, eventsRepo)

	s := "fest-sc05"
	fest, err := festsSvc.CreateFest(ctx, ownerID, "owner-sc05@example.com", fests.CreateFestRequest{
		Name: "Fest SC05", Slug: &s, StartDate: &now, EndDate: &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	partGroupID, err := festsRepo.GetSystemGroupID(ctx, fest.ID, fests.SystemGroupParticipant)
	if err != nil {
		t.Fatal(err)
	}
	tName := "Target"
	mem, err := festsSvc.AddMember(ctx, fest.Slug, ownerID, fests.AddMemberRequest{
		Email: "target-sc05@example.com", Name: &tName, GroupIDs: []string{partGroupID},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed channel + override, event + judging panel + judge assignment, canvasflow conn/form + viewer grant.
	var channelID, eventID, roundID, panelID, connID, formID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO chat_channels (fest_id, slug, name, scope_type, allow_read_all_fest, created_by)
		VALUES ($1::uuid, 'general', 'General', 'fest', TRUE, $2::uuid)
		RETURNING id::text
	`, fest.ID, ownerID).Scan(&channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_channel_members (channel_id, user_id, can_read, can_send)
		VALUES ($1::uuid, $2::uuid, TRUE, TRUE)
	`, channelID, targetUserID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'evt-sc05', 'Evt SC05', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, fest.ID, now, future, ownerID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO event_judging_rounds (fest_id, event_id, name, status, created_by)
		VALUES ($1::uuid, $2::uuid, 'R1', 'active', $3::uuid)
		RETURNING id::text
	`, fest.ID, eventID, ownerID).Scan(&roundID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_panels (fest_id, event_id, round_id, name, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'P1', $4::uuid)
		RETURNING id::text
	`, fest.ID, eventID, roundID, ownerID).Scan(&panelID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO judging_panel_judges (panel_id, user_id, assigned_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid)
	`, panelID, targetUserID, ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO canvasflow_connections (scope, fest_id, owner_user_id, canvasflow_user_id, access_token_enc, refresh_token_enc, expires_at, status)
		VALUES ('fest', $1::uuid, $2::uuid, 'cf-sc05', '\x01'::bytea, '\x02'::bytea, $3, 'active')
		RETURNING id::text
	`, fest.ID, ownerID, future).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO canvasflow_forms (fest_id, connection_id, remote_form_id, title)
		VALUES ($1::uuid, $2::uuid, 'rm-sc05', 'Form SC05')
		RETURNING id::text
	`, fest.ID, connID).Scan(&formID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO canvasflow_form_viewers (fest_id, form_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, fest.ID, formID, targetUserID, ownerID); err != nil {
		t.Fatal(err)
	}

	// Remove the fest member.
	if err := festsSvc.RemoveMember(ctx, fest.Slug, mem.ID, ownerID); err != nil {
		t.Fatalf("RemoveMember failed: %v", err)
	}

	// All 3 downstream grant rows must be purged.
	var cmCount, jpCount, fvCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM chat_channel_members WHERE channel_id = $1::uuid AND user_id = $2::uuid`, channelID, targetUserID).Scan(&cmCount)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM judging_panel_judges WHERE panel_id = $1::uuid AND user_id = $2::uuid`, panelID, targetUserID).Scan(&jpCount)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM canvasflow_form_viewers WHERE form_id = $1::uuid AND user_id = $2::uuid`, formID, targetUserID).Scan(&fvCount)
	if cmCount != 0 || jpCount != 0 || fvCount != 0 {
		t.Fatalf("expected all downstream grants purged, got chat=%d judging=%d viewers=%d", cmCount, jpCount, fvCount)
	}

	// Even if a stale chat_channel_members row is re-inserted, CanReadChannel & ResolveMentionRecipients must deny targetUserID.
	if _, err := pool.Exec(ctx, `
		INSERT INTO chat_channel_members (channel_id, user_id, can_read, can_send)
		VALUES ($1::uuid, $2::uuid, TRUE, TRUE)
	`, channelID, targetUserID); err != nil {
		t.Fatal(err)
	}

	canRead, err := chatRepo.CanReadChannel(ctx, channelID, targetUserID)
	if err != nil {
		t.Fatalf("CanReadChannel failed: %v", err)
	}
	if canRead {
		t.Fatal("expected CanReadChannel to return false for removed fest member even with stale override")
	}

	recipients, err := chatRepo.ResolveMentionRecipients(ctx, chat.NotificationJob{
		FestID:          fest.ID,
		ChannelID:       channelID,
		AuthorID:        ownerID,
		MentionEveryone: true,
	})
	if err != nil {
		t.Fatalf("ResolveMentionRecipients failed: %v", err)
	}
	for _, rec := range recipients {
		if rec.UserID == targetUserID {
			t.Fatal("expected removed fest member to be excluded from mention recipients")
		}
	}
}
