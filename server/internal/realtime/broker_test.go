package realtime

import (
	"context"
	"encoding/json"
	"testing"
)

type captureBroker struct {
	topic   string
	payload []byte
}

func (c *captureBroker) Publish(_ context.Context, topic string, payload []byte) error {
	c.topic = topic
	c.payload = append([]byte(nil), payload...)
	return nil
}

func (c *captureBroker) Run(ctx context.Context, _ func(string, []byte)) { <-ctx.Done() }

func TestEnvelopePublisher_MarshalsAndPublishesEnvelope(t *testing.T) {
	capBroker := &captureBroker{}
	pub := NewEnvelopePublisher(capBroker)

	env, err := NewEnvelope(MsgEvent, UserTopic("user-123"), map[string]string{
		"event": "notification.created",
	})
	if err != nil {
		t.Fatalf("NewEnvelope: %v", err)
	}
	if err := pub.Publish(context.Background(), UserTopic("user-123"), env); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	if capBroker.topic != "user:user-123" {
		t.Fatalf("topic = %q, want %q", capBroker.topic, "user:user-123")
	}
	var decoded Envelope
	if err := json.Unmarshal(capBroker.payload, &decoded); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if decoded.Type != MsgEvent || decoded.Topic != "user:user-123" {
		t.Fatalf("unexpected decoded envelope: %+v", decoded)
	}
}
