package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const redisBroadcastChannel = "cadence:ws:broadcast"

// Broker fans out topic messages across multiple API / WS server instances.
type Broker interface {
	Publish(ctx context.Context, topic string, payload []byte) error
	Run(ctx context.Context, onMessage func(topic string, payload []byte))
}

type brokerMessage struct {
	OriginNode string          `json:"origin_node"`
	Topic      string          `json:"topic"`
	Payload    json.RawMessage `json:"payload"`
}

// RedisBroker uses a single Redis Pub/Sub channel to fan out messages across nodes
// without churning per-room SUBSCRIBE commands.
type RedisBroker struct {
	client *redis.Client
	nodeID string
	logger *slog.Logger
}

func NewRedisBroker(client *redis.Client, logger *slog.Logger) *RedisBroker {
	if logger == nil {
		logger = slog.Default()
	}
	return &RedisBroker{
		client: client,
		nodeID: uuid.NewString(),
		logger: logger.With(slog.String("component", "ws_broker")),
	}
}

func (b *RedisBroker) Publish(ctx context.Context, topic string, payload []byte) error {
	if b == nil || b.client == nil {
		return nil
	}
	msg, err := json.Marshal(brokerMessage{
		OriginNode: b.nodeID,
		Topic:      topic,
		Payload:    json.RawMessage(payload),
	})
	if err != nil {
		return err
	}
	return b.client.Publish(ctx, redisBroadcastChannel, msg).Err()
}

func (b *RedisBroker) Run(ctx context.Context, onMessage func(topic string, payload []byte)) {
	if b == nil || b.client == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		pubsub := b.client.Subscribe(ctx, redisBroadcastChannel)
		ch := pubsub.Channel()

		loop := true
		for loop {
			select {
			case <-ctx.Done():
				_ = pubsub.Close()
				return
			case msg, ok := <-ch:
				if !ok {
					loop = false
					break
				}
				var bm brokerMessage
				if err := json.Unmarshal([]byte(msg.Payload), &bm); err != nil {
					continue
				}
				// Skip messages originated by this node (already delivered locally).
				if bm.OriginNode == b.nodeID || bm.Topic == "" {
					continue
				}
				onMessage(bm.Topic, bm.Payload)
			}
		}
		_ = pubsub.Close()
		b.logger.Warn("redis pubsub channel closed; retrying in 2s")
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// MemoryBroker is a no-op single-node broker for tests.
type MemoryBroker struct{}

func NewMemoryBroker() *MemoryBroker { return &MemoryBroker{} }

func (b *MemoryBroker) Publish(_ context.Context, _ string, _ []byte) error { return nil }
func (b *MemoryBroker) Run(ctx context.Context, _ func(string, []byte))     { <-ctx.Done() }

// EnvelopePublisher adapts a publish-only Broker (e.g. RedisBroker in cmd/worker)
// to the Publish(ctx, topic, Envelope) seam used by modules like notifications.
type EnvelopePublisher struct {
	broker Broker
}

func NewEnvelopePublisher(broker Broker) *EnvelopePublisher {
	return &EnvelopePublisher{broker: broker}
}

func (p *EnvelopePublisher) Publish(ctx context.Context, topic string, env Envelope) error {
	if p == nil || p.broker == nil {
		return nil
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return p.broker.Publish(ctx, topic, payload)
}
