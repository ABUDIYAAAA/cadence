package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"devclubxnst.com/cadence/pkg/metrics"
	"github.com/gorilla/websocket"
)

const (
	defaultReadLimit    = 4096
	defaultWriteWait    = 10 * time.Second
	defaultPongWait     = 45 * time.Second
	defaultPingInterval = 30 * time.Second

	defaultInboundRatePerSec   = 20.0
	defaultInboundBurst        = 40.0
	defaultSubscribeRatePerSec = 10.0
	defaultSubscribeBurst      = 20.0
)

type tokenBucket struct {
	tokens     float64
	burst      float64
	ratePerSec float64
	last       time.Time
}

func newTokenBucket(ratePerSec, burst float64, now time.Time) *tokenBucket {
	return &tokenBucket{
		tokens:     burst,
		burst:      burst,
		ratePerSec: ratePerSec,
		last:       now,
	}
}

func (b *tokenBucket) allow(now time.Time) bool {
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * b.ratePerSec
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Client represents a single authenticated WebSocket connection.
type Client struct {
	hub        *Hub
	conn       *websocket.Conn
	userID     string
	deviceID   string
	authorizer TopicAuthorizer
	logger     *slog.Logger

	send             chan []byte
	topics           map[string]struct{} // guarded by hub.mu
	inboundLimiter   *tokenBucket        // accessed only from readPump goroutine
	subscribeLimiter *tokenBucket        // accessed only from readPump goroutine
	closeOnce        sync.Once
	closed           chan struct{}
}

func newClient(
	hub *Hub,
	conn *websocket.Conn,
	userID, deviceID string,
	authorizer TopicAuthorizer,
	logger *slog.Logger,
) *Client {
	now := time.Now()
	return &Client{
		hub:              hub,
		conn:             conn,
		userID:           userID,
		deviceID:         deviceID,
		authorizer:       authorizer,
		logger:           logger,
		send:             make(chan []byte, hub.cfg.SendBufferSize),
		topics:           make(map[string]struct{}),
		inboundLimiter:   newTokenBucket(defaultInboundRatePerSec, defaultInboundBurst, now),
		subscribeLimiter: newTokenBucket(defaultSubscribeRatePerSec, defaultSubscribeBurst, now),
		closed:           make(chan struct{}),
	}
}

// TrySend enqueues a serialized JSON frame without blocking. Returns false if the buffer is full or closed.
func (c *Client) TrySend(data []byte) bool {
	select {
	case <-c.closed:
		return true
	default:
	}

	select {
	case c.send <- data:
		return true
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *Client) sendEnvelope(env Envelope) {
	data, err := json.Marshal(env)
	if err != nil {
		return
	}
	metrics.WSMessagesTotal.WithLabelValues("out", env.Type).Inc()
	if !c.TrySend(data) {
		metrics.WSSlowClientDropsTotal.Inc()
		c.hub.Unregister(c)
		c.closeSlowOrEvicted(websocket.ClosePolicyViolation, "slow consumer")
	}
}

func (c *Client) closeSlowOrEvicted(code int, reason string) {
	c.closeOnce.Do(func() {
		close(c.closed)
		if c.conn != nil {
			_ = c.conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(code, reason),
				time.Now().Add(2*time.Second),
			)
			_ = c.conn.Close()
		}
	})
}

func (c *Client) readPump() {
	defer func() {
		c.hub.Unregister(c)
		c.closeOnce.Do(func() {
			close(c.closed)
			_ = c.conn.Close()
		})
	}()

	c.conn.SetReadLimit(defaultReadLimit)
	_ = c.conn.SetReadDeadline(time.Now().Add(defaultPongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(defaultPongWait))
	})

	for {
		_, msgBytes, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		if c.inboundLimiter == nil {
			c.inboundLimiter = newTokenBucket(defaultInboundRatePerSec, defaultInboundBurst, time.Now())
		}
		if !c.inboundLimiter.allow(time.Now()) {
			c.sendError("", "rate_limited", "too many inbound frames")
			continue
		}
		var env Envelope
		if err := json.Unmarshal(msgBytes, &env); err != nil {
			c.sendError("", "invalid_frame", "malformed JSON frame")
			continue
		}
		metrics.WSMessagesTotal.WithLabelValues("in", env.Type).Inc()
		c.handleInbound(env)
	}
}

func (c *Client) handleInbound(env Envelope) {
	switch env.Type {
	case MsgPing:
		pong, _ := NewEnvelope(MsgPong, "", nil)
		pong.ID = env.ID
		c.sendEnvelope(pong)

	case MsgSubscribe:
		if env.Topic == "" {
			c.sendError(env.ID, "invalid_topic", "topic is required")
			return
		}
		prefix, _, ok := ParseTopic(env.Topic)
		if !ok {
			c.sendError(env.ID, "invalid_topic", "invalid topic format")
			return
		}
		if c.subscribeLimiter == nil {
			c.subscribeLimiter = newTokenBucket(defaultSubscribeRatePerSec, defaultSubscribeBurst, time.Now())
		}
		if !c.subscribeLimiter.allow(time.Now()) {
			c.sendError(env.ID, "rate_limited", "too many subscribe requests")
			return
		}
		already, allowed := c.hub.CanSubscribe(c, env.Topic)
		if !allowed {
			c.sendError(env.ID, "topic_limit", "maximum topic subscriptions per connection reached")
			return
		}
		var festID string
		expectedSeq := c.hub.UserRevokeSeq(c.userID)
		if !already && c.authorizer != nil {
			authCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			var err error
			festID, err = c.authorizer(authCtx, c.userID, env.Topic)
			cancel()
			if err != nil {
				c.sendError(env.ID, "forbidden", "not authorized for topic")
				return
			}
		}
		onlineCount, err := c.hub.SubscribeWithFestAndSeq(c, env.Topic, festID, expectedSeq)
		if err != nil {
			if errors.Is(err, ErrSubscriptionStale) {
				c.sendError(env.ID, "forbidden", "subscription revoked; please retry")
				return
			}
			c.sendError(env.ID, "topic_limit", "maximum topic subscriptions per connection reached")
			return
		}
		var ackPayload any
		if prefix == "fest" {
			ackPayload = PresencePayload{OnlineCount: onlineCount}
		}
		ack, _ := NewEnvelope(MsgSubscribed, env.Topic, ackPayload)
		ack.ID = env.ID
		c.sendEnvelope(ack)

	case MsgUnsubscribe:
		if env.Topic == "" || env.Topic == UserTopic(c.userID) {
			return
		}
		c.hub.Unsubscribe(c, env.Topic)
		ack, _ := NewEnvelope(MsgUnsubscribed, env.Topic, nil)
		ack.ID = env.ID
		c.sendEnvelope(ack)

	default:
		c.sendError(env.ID, "unsupported_type", "unsupported message type")
	}
}

func (c *Client) sendError(id, code, message string) {
	env, _ := NewEnvelope(MsgError, "", ErrorPayload{Code: code, Message: message})
	env.ID = id
	c.sendEnvelope(env)
}

func (c *Client) writePump() {
	ticker := time.NewTicker(defaultPingInterval)
	defer func() {
		ticker.Stop()
		c.closeOnce.Do(func() {
			close(c.closed)
			_ = c.conn.Close()
		})
	}()

	for {
		select {
		case <-c.closed:
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(defaultWriteWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(defaultWriteWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
