package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestP2005_ChatCreateChannelValidatesRulesAndMembers(t *testing.T) {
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

	var ownerID, memberAID, outsiderID string
	for _, u := range []struct {
		email string
		dst   *string
	}{
		{"owner-p2005@example.com", &ownerID},
		{"membera-p2005@example.com", &memberAID},
		{"outsider-p2005@example.com", &outsiderID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (id, email, name)
			VALUES (gen_random_uuid(), $1, 'Test User')
			RETURNING id::text
		`, u.email).Scan(u.dst); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	var festAID, festBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('fest-a-p2005', 'Fest A', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festAID); err != nil {
		t.Fatalf("seed fest A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('fest-b-p2005', 'Fest B', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festBID); err != nil {
		t.Fatalf("seed fest B: %v", err)
	}

	// memberAID belongs only to Fest A; outsiderID belongs to neither.
	if _, err := pool.Exec(ctx, `
		INSERT INTO fest_members (fest_id, user_id, email)
		VALUES ($1::uuid, $2::uuid, 'membera-p2005@example.com')
	`, festAID, memberAID); err != nil {
		t.Fatalf("seed member A: %v", err)
	}

	var eventAID, eventBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'evt-a', 'Event A', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festAID, now, now.Add(2*time.Hour), ownerID).Scan(&eventAID); err != nil {
		t.Fatalf("seed event A: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'evt-b', 'Event B', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festBID, now, now.Add(2*time.Hour), ownerID).Scan(&eventBID); err != nil {
		t.Fatalf("seed event B: %v", err)
	}

	var roleBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
		VALUES ($1::uuid, 'organiser', TRUE, TRUE)
		RETURNING id::text
	`, festBID).Scan(&roleBID); err != nil {
		t.Fatalf("seed role B: %v", err)
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	eventsRepo := events.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	chatRepo := chat.NewRepository(pool, nil).WithAudience(festsRepo, eventsRepo)
	chatSvc := chat.NewService(chatRepo, festsSvc, nil, nil, nil, nil)

	t.Run("rejects cross-fest event_participants rule", func(t *testing.T) {
		_, err := chatSvc.CreateChannel(ctx, "fest-a-p2005", ownerID, chat.CreateChannelRequest{
			Name:      "Cross Fest Event",
			ScopeType: chat.ScopeCustom,
			Rules: []chat.ChannelRule{
				{TargetType: chat.RuleTargetEventParticipants, TargetID: eventBID, CanRead: true},
			},
		})
		if !errors.Is(err, chat.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for cross-fest event rule, got %v", err)
		}
	})

	t.Run("rejects cross-fest role rule", func(t *testing.T) {
		_, err := chatSvc.CreateChannel(ctx, "fest-a-p2005", ownerID, chat.CreateChannelRequest{
			Name:      "Cross Fest Role",
			ScopeType: chat.ScopeCustom,
			Rules: []chat.ChannelRule{
				{TargetType: chat.RuleTargetRole, TargetID: roleBID, CanRead: true},
			},
		})
		if !errors.Is(err, chat.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for cross-fest role rule, got %v", err)
		}
	})

	t.Run("rejects non-member in req.Members", func(t *testing.T) {
		_, err := chatSvc.CreateChannel(ctx, "fest-a-p2005", ownerID, chat.CreateChannelRequest{
			Name:      "Outsider Member",
			ScopeType: chat.ScopeCustom,
			Members: []chat.ChannelMember{
				{UserID: outsiderID, CanRead: true, CanSend: true},
			},
		})
		if !errors.Is(err, chat.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for non-member, got %v", err)
		}
	})

	t.Run("rejects invalid UUID in req.Members", func(t *testing.T) {
		_, err := chatSvc.CreateChannel(ctx, "fest-a-p2005", ownerID, chat.CreateChannelRequest{
			Name:      "Bad UUID Member",
			ScopeType: chat.ScopeCustom,
			Members: []chat.ChannelMember{
				{UserID: "not-a-uuid", CanRead: true, CanSend: true},
			},
		})
		if !errors.Is(err, chat.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for invalid member UUID, got %v", err)
		}
	})

	t.Run("allows valid same-fest rule and member", func(t *testing.T) {
		ch, err := chatSvc.CreateChannel(ctx, "fest-a-p2005", ownerID, chat.CreateChannelRequest{
			Name:      "Valid Channel",
			ScopeType: chat.ScopeCustom,
			Rules: []chat.ChannelRule{
				{TargetType: chat.RuleTargetEventParticipants, TargetID: eventAID, CanRead: true},
			},
			Members: []chat.ChannelMember{
				{UserID: memberAID, CanRead: true, CanSend: true},
			},
		})
		if err != nil {
			t.Fatalf("expected valid CreateChannel to succeed, got %v", err)
		}
		if ch.ID == "" {
			t.Fatal("expected created channel to have non-empty ID")
		}
	})
}
