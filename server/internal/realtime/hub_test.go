package realtime

import (
	"context"
	"testing"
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
	hub.Subscribe(cA, topic)
	hub.Subscribe(cB, topic)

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
