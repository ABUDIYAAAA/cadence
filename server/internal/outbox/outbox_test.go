package outbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPrepareEvent_AndWriterGuards(t *testing.T) {
	if _, _, err := prepareEvent("", "", "chat.mention", map[string]string{"a": "b"}); !errors.Is(err, ErrMissingQueueName) {
		t.Fatalf("expected ErrMissingQueueName, got %v", err)
	}
	if _, _, err := prepareEvent("", "chat_notifications", "", map[string]string{"a": "b"}); !errors.Is(err, ErrMissingEventType) {
		t.Fatalf("expected ErrMissingEventType, got %v", err)
	}

	id, raw, err := prepareEvent("", "chat_notifications", "chat.mention", map[string]string{"msg": "hi"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id == "" || string(raw) != `{"msg":"hi"}` {
		t.Fatalf("unexpected prepared event: id=%q raw=%q", id, string(raw))
	}

	w := NewWriter(nil)
	if err := w.EnqueueTx(context.Background(), nil, "", "q", "t", map[string]any{}); !errors.Is(err, ErrNilTx) {
		t.Fatalf("expected ErrNilTx, got %v", err)
	}
	if err := w.Enqueue(context.Background(), "", "q", "t", map[string]any{}); err == nil {
		t.Fatal("expected error when db pool is nil")
	}
}

func TestRelay_BackoffAndConfigDefaults(t *testing.T) {
	r := NewRelay(nil, nil, RelayConfig{
		BaseBackoff: 10 * time.Second,
		MaxBackoff:  5 * time.Second, // deliberately smaller than BaseBackoff
	})
	if r.Name() != "outbox" {
		t.Fatalf("Name() = %q, want outbox", r.Name())
	}
	if r.cfg.MaxBackoff != 10*time.Second {
		t.Fatalf("expected MaxBackoff clamped to BaseBackoff (10s), got %v", r.cfg.MaxBackoff)
	}

	r2 := NewRelay(nil, nil, RelayConfig{
		BaseBackoff: 1 * time.Second,
		MaxBackoff:  6 * time.Second,
	})
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{0, 1 * time.Second},
		{1, 1 * time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{4, 6 * time.Second}, // capped
		{10, 6 * time.Second},
	}
	for _, tc := range cases {
		if got := r2.backoffFor(tc.attempt); got != tc.want {
			t.Fatalf("backoffFor(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
}
