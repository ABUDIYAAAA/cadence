package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestHubRegister_NoSliceAliasingLeak(t *testing.T) {
	hub := NewHub(HubConfig{
		MaxConns:        100,
		MaxConnsPerUser: 3,
	}, nil)

	const userID = "user-slice-test"
	for i := 0; i < 10; i++ {
		c := &Client{
			hub:    hub,
			userID: userID,
			send:   make(chan []byte, 1),
			closed: make(chan struct{}),
			topics: make(map[string]struct{}),
		}
		if err := hub.Register(c); err != nil {
			t.Fatalf("Register(%d) failed: %v", i, err)
		}
	}

	hub.mu.RLock()
	defer hub.mu.RUnlock()
	if len(hub.clients) != 3 {
		t.Fatalf("AUD-014: len(hub.clients) = %d, want 3", len(hub.clients))
	}
	if len(hub.byUser[userID]) != 3 {
		t.Fatalf("AUD-014: len(hub.byUser[%s]) = %d, want 3", userID, len(hub.byUser[userID]))
	}
}

func TestHubRevokeUserTopic_AndDisconnectUser(t *testing.T) {
	hub := NewHub(HubConfig{MaxConns: 100, MaxConnsPerUser: 3}, nil)
	ctx := context.Background()

	cA := &Client{hub: hub, userID: "user-a", send: make(chan []byte, 4), closed: make(chan struct{}), topics: make(map[string]struct{})}
	cB := &Client{hub: hub, userID: "user-b", send: make(chan []byte, 4), closed: make(chan struct{}), topics: make(map[string]struct{})}
	if err := hub.Register(cA); err != nil {
		t.Fatal(err)
	}
	if err := hub.Register(cB); err != nil {
		t.Fatal(err)
	}

	const topic = "chat:ch-1"
	if _, err := hub.Subscribe(cA, topic); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Subscribe(cB, topic); err != nil {
		t.Fatal(err)
	}

	// Revoke user-a from chat:ch-1; subsequent publish reaches user-b ONLY.
	hub.RevokeUserTopic(ctx, "user-a", topic)
	hub.publishLocal(topic, []byte(`{"event":"secret"}`))

	if len(cA.send) != 0 {
		t.Fatalf("AUD-015: revoked user-a still received message on %s", topic)
	}
	if len(cB.send) != 1 {
		t.Fatalf("expected user-b to receive message on %s, got %d", topic, len(cB.send))
	}

	// Disconnect user-b; removes from hub and closes client channel.
	hub.DisconnectUser(ctx, "user-b")
	select {
	case <-cB.closed:
	default:
		t.Fatalf("AUD-015: expected user-b client closed channel to be closed")
	}
	hub.mu.RLock()
	remaining := len(hub.byUser["user-b"])
	hub.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("AUD-015: expected 0 active conns for disconnected user-b, got %d", remaining)
	}
}

func TestHubSubscribe_MaxTopicsPerClient(t *testing.T) {
	hub := NewHub(HubConfig{
		MaxConns:           100,
		MaxConnsPerUser:    3,
		MaxTopicsPerClient: 3,
	}, nil)

	c := &Client{hub: hub, userID: "user-cap", send: make(chan []byte, 16), closed: make(chan struct{}), topics: make(map[string]struct{})}
	if err := hub.Register(c); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		if _, err := hub.Subscribe(c, fmt.Sprintf("chat:ch-%d", i)); err != nil {
			t.Fatalf("Subscribe(%d) unexpected error: %v", i, err)
		}
	}

	// Re-subscribing to an existing topic is allowed.
	if already, allowed := hub.CanSubscribe(c, "chat:ch-0"); !already || !allowed {
		t.Fatalf("expected existing topic to be allowed, got already=%v allowed=%v", already, allowed)
	}
	if _, err := hub.Subscribe(c, "chat:ch-0"); err != nil {
		t.Fatalf("re-subscribe existing topic failed: %v", err)
	}

	// Adding a 4th distinct topic is rejected.
	if _, allowed := hub.CanSubscribe(c, "chat:ch-3"); allowed {
		t.Fatalf("expected CanSubscribe to reject 4th topic at cap")
	}
	if _, err := hub.Subscribe(c, "chat:ch-3"); !errors.Is(err, ErrMaxTopicsPerClient) {
		t.Fatalf("expected ErrMaxTopicsPerClient, got %v", err)
	}

	// Unsubscribing frees a slot.
	hub.Unsubscribe(c, "chat:ch-0")
	if _, err := hub.Subscribe(c, "chat:ch-3"); err != nil {
		t.Fatalf("expected Subscribe to succeed after unsubscribe, got %v", err)
	}
}

func TestClientSubscribe_RateLimitAndTopicCapSkipAuthorizer(t *testing.T) {
	hub := NewHub(HubConfig{
		MaxConns:           100,
		MaxConnsPerUser:    3,
		MaxTopicsPerClient: 2,
		SendBufferSize:     64,
	}, nil)

	var authCalls int
	auth := func(ctx context.Context, userID, topic string) error {
		authCalls++
		return nil
	}

	c := newClient(hub, nil, "user-rl", "dev-1", auth, nil)
	if err := hub.Register(c); err != nil {
		t.Fatal(err)
	}

	// Fill up to cap (2 topics) -> 2 auth calls.
	c.handleInbound(Envelope{Type: MsgSubscribe, ID: "1", Topic: "chat:ch-1"})
	c.handleInbound(Envelope{Type: MsgSubscribe, ID: "2", Topic: "chat:ch-2"})
	if authCalls != 2 {
		t.Fatalf("expected 2 auth calls, got %d", authCalls)
	}

	// 3rd distinct topic hits MaxTopicsPerClient BEFORE calling authorizer.
	c.handleInbound(Envelope{Type: MsgSubscribe, ID: "3", Topic: "chat:ch-3"})
	if authCalls != 2 {
		t.Fatalf("expected authorizer NOT to be called when over topic cap, got %d", authCalls)
	}

	// Re-subscribing to an already subscribed topic skips authorizer too.
	c.handleInbound(Envelope{Type: MsgSubscribe, ID: "4", Topic: "chat:ch-1"})
	if authCalls != 2 {
		t.Fatalf("expected authorizer NOT to be called on duplicate subscribe, got %d", authCalls)
	}

	// Drain subscribe limiter and confirm rate_limited error is returned without calling authorizer.
	c.subscribeLimiter = newTokenBucket(0.01, 1, time.Now())
	c.handleInbound(Envelope{Type: MsgSubscribe, ID: "5", Topic: "chat:ch-1"})
	// Drain previous frames.
	for len(c.send) > 0 {
		<-c.send
	}
	c.handleInbound(Envelope{Type: MsgSubscribe, ID: "6", Topic: "chat:ch-1"})
	if len(c.send) != 1 {
		t.Fatalf("expected 1 rate_limited frame, got %d", len(c.send))
	}
	var resp Envelope
	if err := json.Unmarshal(<-c.send, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Type != MsgError {
		t.Fatalf("expected error frame, got %s", resp.Type)
	}
	if authCalls != 2 {
		t.Fatalf("expected authorizer NOT to be called when rate-limited, got %d", authCalls)
	}
}

func TestHubRevokeUserTopicsByPrefix_AndRevokeTopicAll(t *testing.T) {
	hub := NewHub(HubConfig{MaxConns: 100, MaxConnsPerUser: 3}, nil)
	ctx := context.Background()

	cA := &Client{hub: hub, userID: "user-a", send: make(chan []byte, 8), closed: make(chan struct{}), topics: make(map[string]struct{})}
	cB := &Client{hub: hub, userID: "user-b", send: make(chan []byte, 8), closed: make(chan struct{}), topics: make(map[string]struct{})}
	if err := hub.Register(cA); err != nil {
		t.Fatal(err)
	}
	if err := hub.Register(cB); err != nil {
		t.Fatal(err)
	}

	_, _ = hub.Subscribe(cA, "user:user-a")
	_, _ = hub.Subscribe(cA, "chat:ch-1")
	_, _ = hub.Subscribe(cA, "chat:ch-2")
	_, _ = hub.Subscribe(cA, "event:ev-1")
	_, _ = hub.Subscribe(cB, "chat:ch-1")

	// Revoke all chat:* topics for user-a (personal user: and event: remain).
	hub.RevokeUserTopicsByPrefix(ctx, "user-a", "chat:")
	hub.publishLocal("chat:ch-1", []byte(`{"m":1}`))
	hub.publishLocal("chat:ch-2", []byte(`{"m":2}`))
	hub.publishLocal("event:ev-1", []byte(`{"m":3}`))
	hub.publishLocal("user:user-a", []byte(`{"m":4}`))

	if len(cA.send) != 2 {
		t.Fatalf("expected user-a to receive only event:ev-1 and user:user-a (2 msgs), got %d", len(cA.send))
	}
	if len(cB.send) != 1 {
		t.Fatalf("expected user-b to still receive chat:ch-1 (1 msg), got %d", len(cB.send))
	}

	// Revoke chat:ch-1 for ALL subscribers (e.g. ReplaceRules / UpdateChannel tightening).
	hub.RevokeTopicAll(ctx, "chat:ch-1")
	hub.publishLocal("chat:ch-1", []byte(`{"m":5}`))
	if len(cB.send) != 1 {
		t.Fatalf("expected user-b NOT to receive message after RevokeTopicAll, got %d", len(cB.send))
	}
}
