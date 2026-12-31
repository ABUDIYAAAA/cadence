package realtime

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	MsgSubscribe      = "subscribe"
	MsgUnsubscribe    = "unsubscribe"
	MsgSubscribed     = "subscribed"
	MsgUnsubscribed   = "unsubscribed"
	MsgEvent          = "event"
	MsgPresenceUpdate = "presence.update"
	MsgError          = "error"
	MsgPing           = "ping"
	MsgPong           = "pong"
)

// Envelope is the wire format for all WebSocket frames exchanged with clients.
type Envelope struct {
	Type    string          `json:"type"`
	Topic   string          `json:"topic,omitempty"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	TS      int64           `json:"ts,omitempty"`
}

// PresencePayload is broadcast when unique online user count changes for a fest topic.
type PresencePayload struct {
	OnlineCount int `json:"online_count"`
}

// ErrorPayload is sent to a client when a subscribe or frame fails validation.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func NewEnvelope(msgType, topic string, payload any) (Envelope, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Envelope{}, err
		}
		raw = b
	}
	return Envelope{
		Type:    msgType,
		Topic:   topic,
		Payload: raw,
		TS:      time.Now().UnixMilli(),
	}, nil
}

func UserTopic(userID string) string  { return "user:" + strings.TrimSpace(userID) }
func FestTopic(festID string) string  { return "fest:" + strings.TrimSpace(festID) }
func EventTopic(eventID string) string { return "event:" + strings.TrimSpace(eventID) }
func ChatTopic(roomID string) string  { return "chat:" + strings.TrimSpace(roomID) }

// ParseTopic splits "<prefix>:<id>" into its two parts.
func ParseTopic(topic string) (prefix, id string, ok bool) {
	idx := strings.IndexByte(topic, ':')
	if idx <= 0 || idx >= len(topic)-1 {
		return "", "", false
	}
	return topic[:idx], topic[idx+1:], true
}
