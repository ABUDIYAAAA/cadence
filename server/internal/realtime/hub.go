package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"devclubxnst.com/cadence/pkg/metrics"
	"github.com/gorilla/websocket"
)

var (
	ErrMaxConnectionsReached = errors.New("server websocket connection limit reached")
	ErrHubClosed             = errors.New("realtime hub is shutting down")
)

// HubConfig controls connection limits and presence coalescing.
type HubConfig struct {
	MaxConns            int
	MaxConnsPerUser     int
	PresenceDebounce    time.Duration
	SendBufferSize      int
	Logger              *slog.Logger
}

// Hub manages all active WebSocket clients, topic subscriptions, and presence counts.
type Hub struct {
	cfg    HubConfig
	broker Broker
	logger *slog.Logger

	mu              sync.RWMutex
	closed          bool
	clients         map[*Client]struct{}
	byUser          map[string][]*Client
	topics          map[string]map[*Client]struct{}
	presenceTimers  map[string]*time.Timer
}

func NewHub(cfg HubConfig, broker Broker) *Hub {
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 2000
	}
	if cfg.MaxConnsPerUser <= 0 {
		cfg.MaxConnsPerUser = 3
	}
	if cfg.PresenceDebounce <= 0 {
		cfg.PresenceDebounce = 150 * time.Millisecond
	}
	if cfg.SendBufferSize <= 0 {
		cfg.SendBufferSize = 64
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if broker == nil {
		broker = NewMemoryBroker()
	}

	return &Hub{
		cfg:            cfg,
		broker:         broker,
		logger:         logger.With(slog.String("component", "ws_hub")),
		clients:        make(map[*Client]struct{}),
		byUser:         make(map[string][]*Client),
		topics:         make(map[string]map[*Client]struct{}),
		presenceTimers: make(map[string]*time.Timer),
	}
}

// StartBroker starts listening for cross-node Pub/Sub messages until ctx is cancelled.
func (h *Hub) StartBroker(ctx context.Context) {
	go h.broker.Run(ctx, func(topic string, payload []byte) {
		h.publishLocal(topic, payload)
	})
}

// Register adds a client to the hub, enforcing global and per-user caps (evicting oldest user conn).
func (h *Hub) Register(c *Client) error {
	var evicted []*Client

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return ErrHubClosed
	}

	userList := h.byUser[c.userID]
	// Evict oldest connections for this user if at or above per-user cap.
	for len(userList) >= h.cfg.MaxConnsPerUser {
		oldest := userList[0]
		userList = userList[1:]
		h.removeClientLocked(oldest)
		evicted = append(evicted, oldest)
	}

	if len(h.clients) >= h.cfg.MaxConns {
		h.byUser[c.userID] = userList
		h.mu.Unlock()
		for _, old := range evicted {
			old.closeSlowOrEvicted(websocket.CloseNormalClosure, "connection replaced")
		}
		return ErrMaxConnectionsReached
	}

	h.clients[c] = struct{}{}
	h.byUser[c.userID] = append(userList, c)
	active := len(h.clients)
	h.mu.Unlock()

	metrics.WSActiveConnections.Set(float64(active))
	metrics.WSConnectionsTotal.WithLabelValues("connected").Inc()

	for _, old := range evicted {
		old.closeSlowOrEvicted(websocket.CloseNormalClosure, "connection limit per user")
	}
	return nil
}

// Unregister removes a client from the hub and all its subscribed topics.
func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	if _, exists := h.clients[c]; !exists {
		h.mu.Unlock()
		return
	}
	affectedFestTopics := h.removeClientLocked(c)
	active := len(h.clients)
	h.mu.Unlock()

	metrics.WSActiveConnections.Set(float64(active))
	metrics.WSConnectionsTotal.WithLabelValues("closed").Inc()

	for _, topic := range affectedFestTopics {
		h.schedulePresenceBroadcast(topic)
	}
}

func (h *Hub) removeClientLocked(c *Client) []string {
	delete(h.clients, c)

	if list := h.byUser[c.userID]; len(list) > 0 {
		next := list[:0]
		for _, item := range list {
			if item != c {
				next = append(next, item)
			}
		}
		if len(next) == 0 {
			delete(h.byUser, c.userID)
		} else {
			h.byUser[c.userID] = next
		}
	}

	var affectedFestTopics []string
	for topic := range c.topics {
		if members, ok := h.topics[topic]; ok {
			delete(members, c)
			if len(members) == 0 {
				delete(h.topics, topic)
			}
			if strings.HasPrefix(topic, "fest:") {
				affectedFestTopics = append(affectedFestTopics, topic)
			}
		}
		delete(c.topics, topic)
	}
	return affectedFestTopics
}

// Subscribe adds a client to a topic and triggers a debounced presence update for fest topics.
func (h *Hub) Subscribe(c *Client, topic string) (onlineCount int) {
	h.mu.Lock()
	if _, exists := h.clients[c]; !exists {
		h.mu.Unlock()
		return 0
	}
	members, ok := h.topics[topic]
	if !ok {
		members = make(map[*Client]struct{})
		h.topics[topic] = members
	}
	members[c] = struct{}{}
	c.topics[topic] = struct{}{}
	if strings.HasPrefix(topic, "fest:") {
		onlineCount = h.uniqueUserCountLocked(topic)
	}
	h.mu.Unlock()

	if strings.HasPrefix(topic, "fest:") {
		h.schedulePresenceBroadcast(topic)
	}
	return onlineCount
}

// Unsubscribe removes a client from a topic and triggers a debounced presence update for fest topics.
func (h *Hub) Unsubscribe(c *Client, topic string) {
	h.mu.Lock()
	if members, ok := h.topics[topic]; ok {
		delete(members, c)
		if len(members) == 0 {
			delete(h.topics, topic)
		}
	}
	delete(c.topics, topic)
	h.mu.Unlock()

	if strings.HasPrefix(topic, "fest:") {
		h.schedulePresenceBroadcast(topic)
	}
}

func (h *Hub) uniqueUserCountLocked(topic string) int {
	members := h.topics[topic]
	if len(members) == 0 {
		return 0
	}
	users := make(map[string]struct{}, len(members))
	for c := range members {
		users[c.userID] = struct{}{}
	}
	return len(users)
}

func (h *Hub) schedulePresenceBroadcast(topic string) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if _, pending := h.presenceTimers[topic]; pending {
		h.mu.Unlock()
		return
	}
	h.presenceTimers[topic] = time.AfterFunc(h.cfg.PresenceDebounce, func() {
		h.mu.Lock()
		delete(h.presenceTimers, topic)
		if h.closed {
			h.mu.Unlock()
			return
		}
		count := h.uniqueUserCountLocked(topic)
		h.mu.Unlock()

		env, err := NewEnvelope(MsgPresenceUpdate, topic, PresencePayload{OnlineCount: count})
		if err != nil {
			return
		}
		data, err := json.Marshal(env)
		if err != nil {
			return
		}
		h.publishLocal(topic, data)
	})
	h.mu.Unlock()
}

// Publish sends an envelope to all subscribers locally and publishes to the Redis broker for other nodes.
func (h *Hub) Publish(ctx context.Context, topic string, env Envelope) error {
	if env.Topic == "" {
		env.Topic = topic
	}
	if env.TS == 0 {
		env.TS = time.Now().UnixMilli()
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	h.publishLocal(topic, data)
	if err := h.broker.Publish(ctx, topic, data); err != nil {
		h.logger.Warn("failed to publish realtime message to broker", slog.String("topic", topic), slog.Any("error", err))
		return err
	}
	return nil
}

func (h *Hub) publishLocal(topic string, data []byte) {
	h.mu.RLock()
	members := h.topics[topic]
	if len(members) == 0 {
		h.mu.RUnlock()
		return
	}
	targets := make([]*Client, 0, len(members))
	for c := range members {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		if !c.TrySend(data) {
			metrics.WSSlowClientDropsTotal.Inc()
			h.Unregister(c)
			c.closeSlowOrEvicted(websocket.ClosePolicyViolation, "slow consumer")
		}
	}
}

// ActiveConnections returns the number of currently registered clients.
func (h *Hub) ActiveConnections() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// Shutdown cleanly closes all active WebSocket connections with CloseGoingAway.
func (h *Hub) Shutdown(_ context.Context) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for k, t := range h.presenceTimers {
		t.Stop()
		delete(h.presenceTimers, k)
	}
	clients := make([]*Client, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.clients = make(map[*Client]struct{})
	h.byUser = make(map[string][]*Client)
	h.topics = make(map[string]map[*Client]struct{})
	h.mu.Unlock()

	metrics.WSActiveConnections.Set(0)
	for _, c := range clients {
		c.closeSlowOrEvicted(websocket.CloseGoingAway, "server shutting down")
	}
}
