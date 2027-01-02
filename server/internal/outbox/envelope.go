package outbox

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// EventEnvelope wraps outbox payloads with explicit schema versioning and idempotency metadata
// so consumers can evolve payload schemas without downtime and deduplicate redeliveries.
type EventEnvelope struct {
	Version    int             `json:"schema_version"`
	EventID    string          `json:"event_id"`
	ProducedAt time.Time       `json:"produced_at"`
	Payload    json.RawMessage `json:"payload"`
}

// WrapEnvelope encodes payload inside a versioned EventEnvelope.
func WrapEnvelope(version int, payload any) ([]byte, error) {
	if version <= 0 {
		version = 1
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(EventEnvelope{
		Version:    version,
		EventID:    uuid.NewString(),
		ProducedAt: time.Now().UTC(),
		Payload:    raw,
	})
}

// UnwrapEnvelope decodes an EventEnvelope when present, or falls back cleanly to treating
// legacy un-enveloped JSON as version 1 so rolling upgrades stay backward-compatible.
func UnwrapEnvelope(raw []byte) (EventEnvelope, error) {
	var env EventEnvelope
	if err := json.Unmarshal(raw, &env); err == nil && env.Version > 0 && len(env.Payload) > 0 {
		return env, nil
	}
	return EventEnvelope{
		Version: 1,
		Payload: raw,
	}, nil
}
