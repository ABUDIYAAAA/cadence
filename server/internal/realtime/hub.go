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
	ErrMaxTopicsPerClient    = errors.New("maximum topic subscriptions per connection reached")
	ErrHubClosed             = errors.New("realtime hub is shutting down")
)

// HubConfig controls connection limits and presence coalescing.
type HubConfig struct {
	MaxConns           int
	MaxConnsPerUser    int
	MaxTopicsPerClient int
	PresenceDebounce   time.Duration
	SendBufferSize     int
	Logger             *slog.Logger
}

// Hub manages all active WebSocket clients, topic subscriptions, and presence counts.
type Hub struct {
	cfg      HubConfig
	broker   Broker
	presence PresenceStore
	nodeID   string
	logger   *slog.Logger

	mu              sync.RWMutex
	closed          bool
	clients         map[*Client]struct{}
	byUser          map[string][]*Client
	topics          map[string]map[*Client]struct{}
	topicFest       map[string]string
	userRevokeSeq   map[string]uint64
	presenceTimers  map[string]*time.Timer
}

func NewHub(cfg HubConfig, broker Broker) *Hub {
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 2000
	}
	if cfg.MaxConnsPerUser <= 0 {
		cfg.MaxConnsPerUser = 3
	}
	if cfg.MaxTopicsPerClient <= 0 {
		cfg.MaxTopicsPerClient = 50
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
		nodeID:         newNodeID(),
		logger:         logger.With(slog.String("component", "ws_hub")),
		clients:        make(map[*Client]struct{}),
		byUser:         make(map[string][]*Client),
		topics:         make(map[string]map[*Client]struct{}),
		topicFest:      make(map[string]string),
		userRevokeSeq:  make(map[string]uint64),
		presenceTimers: make(map[string]*time.Timer),
	}
}

const (
	controlTopic              = "__control__"
	controlActionRevoke       = "revoke_topic"
	controlActionRevokePrefix = "revoke_topic_prefix"
	controlActionRevokeFest   = "revoke_fest"
	controlActionRevokeAll    = "revoke_topic_all"
	controlActionDisconn      = "disconnect_user"
	controlActionDisconnDev   = "disconnect_user_device"
)

type controlMessage struct {
	Action   string `json:"action"`
	UserID   string `json:"user_id"`
	DeviceID string `json:"device_id,omitempty"`
	Topic    string `json:"topic,omitempty"`
	FestID   string `json:"fest_id,omitempty"`
}

// WithPresenceStore attaches a cross-node PresenceStore (e.g. RedisPresenceStore)
// so fest presence broadcasts reflect total online users across all API replicas.
func (h *Hub) WithPresenceStore(store PresenceStore) *Hub {
	h.mu.Lock()
	h.presence = store
	h.mu.Unlock()
	return h
}

// StartBroker starts listening for cross-node Pub/Sub messages and refreshes per-node
// presence heartbeats every 30s until ctx is cancelled (V2-HIGH-16).
func (h *Hub) StartBroker(ctx context.Context) {
	go h.broker.Run(ctx, func(topic string, payload []byte) {
		if topic == controlTopic {
			h.handleControlMessage(payload)
			return
		}
		h.publishLocal(topic, payload)
	})
	go h.runPresenceHeartbeat(ctx)
}

func (h *Hub) runPresenceHeartbeat(ctx context.Context) {
	ticker := time.NewTicker(presenceHeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.refreshPresenceOnce(ctx)
		}
	}
}

func (h *Hub) refreshPresenceOnce(ctx context.Context) {
	h.mu.RLock()
	if h.closed || h.presence == nil {
		h.mu.RUnlock()
		return
	}
	ps := h.presence
	nodeID := h.nodeID
	counts := make(map[string]int)
	for topic, members := range h.topics {
		if strings.HasPrefix(topic, "fest:") && len(members) > 0 {
			counts[topic] = h.uniqueUserCountLocked(topic)
		}
	}
	h.mu.RUnlock()

	for topic, count := range counts {
		if count <= 0 {
			continue
		}
		pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = ps.SetNodeCount(pCtx, topic, nodeID, count)
		cancel()
	}
}

func (h *Hub) handleControlMessage(payload []byte) {
	var msg controlMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	switch msg.Action {
	case controlActionRevoke:
		h.revokeUserTopicLocal(msg.UserID, msg.Topic)
	case controlActionRevokePrefix:
		h.revokeUserTopicsByPrefixLocal(msg.UserID, msg.Topic)
	case controlActionRevokeFest:
		h.revokeUserFestLocal(msg.UserID, msg.FestID)
	case controlActionRevokeAll:
		h.revokeTopicAllLocal(msg.Topic)
	case controlActionDisconn:
		h.disconnectUserLocal(msg.UserID)
	case controlActionDisconnDev:
		h.disconnectUserDeviceLocal(msg.UserID, msg.DeviceID)
	}
}

func (h *Hub) publishControl(ctx context.Context, action string, raw []byte) {
	if h.broker == nil {
		return
	}
	if err := h.broker.Publish(ctx, controlTopic, raw); err != nil {
		h.logger.Warn("failed to publish realtime control message",
			slog.String("action", action),
			slog.Any("error", err),
		)
	}
}

// RevokeUserTopic immediately unsubscribes all of userID's active connections from topic
// locally and broadcasts the revocation to peer nodes via the broker.
func (h *Hub) RevokeUserTopic(ctx context.Context, userID, topic string) {
	if userID == "" || topic == "" {
		return
	}
	h.revokeUserTopicLocal(userID, topic)
	if h.broker != nil {
		if raw, err := json.Marshal(controlMessage{Action: controlActionRevoke, UserID: userID, Topic: topic}); err == nil {
			h.publishControl(ctx, controlActionRevoke, raw)
		}
	}
}

func (h *Hub) revokeUserTopicLocal(userID, topic string) {
	var removed bool
	var notified []*Client
	h.mu.Lock()
	h.userRevokeSeq[userID]++
	if userConns := h.byUser[userID]; len(userConns) > 0 {
		members := h.topics[topic]
		for _, c := range userConns {
			if _, ok := c.topics[topic]; ok {
				delete(c.topics, topic)
				removed = true
				notified = append(notified, c)
			}
			if members != nil {
				delete(members, c)
			}
		}
		if members != nil && len(members) == 0 {
			delete(h.topics, topic)
			delete(h.topicFest, topic)
		}
	}
	h.mu.Unlock()

	if len(notified) > 0 {
		sendUnsubscribedFrames(notified, []string{topic})
	}
	if removed && strings.HasPrefix(topic, "fest:") {
		h.schedulePresenceBroadcast(topic)
	}
}

func sendUnsubscribedFrames(clients []*Client, topics []string) {
	for _, topic := range topics {
		env, err := NewEnvelope(MsgUnsubscribed, topic, nil)
		if err != nil {
			continue
		}
		data, err := json.Marshal(env)
		if err != nil {
			continue
		}
		for _, c := range clients {
			c.TrySend(data)
		}
	}
}

// PublishRevokeUserFest broadcasts a cross-node fest revocation control message over broker.
// Used by out-of-process workers (such as cmd/worker's AutoArchiveWorker) that do not hold an in-process Hub.
func PublishRevokeUserFest(ctx context.Context, broker Broker, userID, festID string) error {
	if broker == nil || userID == "" || festID == "" {
		return nil
	}
	raw, err := json.Marshal(controlMessage{Action: controlActionRevokeFest, UserID: userID, FestID: festID})
	if err != nil {
		return err
	}
	return broker.Publish(ctx, controlTopic, raw)
}

// RevokeUserFest immediately unsubscribes all of userID's active connections from every
// topic tagged with festID, leaving subscriptions for other fests untouched.
func (h *Hub) RevokeUserFest(ctx context.Context, userID, festID string) {
	if userID == "" || festID == "" {
		return
	}
	h.revokeUserFestLocal(userID, festID)
	if err := PublishRevokeUserFest(ctx, h.broker, userID, festID); err != nil {
		h.logger.Warn("failed to publish realtime fest revocation",
			slog.String("user_id", userID),
			slog.String("fest_id", festID),
			slog.Any("error", err),
		)
	}
}

func (h *Hub) revokeUserFestLocal(userID, festID string) {
	var affectedFestTopics []string
	type revokedItem struct {
		c     *Client
		topic string
	}
	var revoked []revokedItem
	h.mu.Lock()
	h.userRevokeSeq[userID]++
	if userConns := h.byUser[userID]; len(userConns) > 0 {
		for _, c := range userConns {
			for topic := range c.topics {
				if h.topicFest[topic] != festID {
					continue
				}
				delete(c.topics, topic)
				revoked = append(revoked, revokedItem{c: c, topic: topic})
				if members := h.topics[topic]; members != nil {
					delete(members, c)
					if len(members) == 0 {
						delete(h.topics, topic)
						delete(h.topicFest, topic)
					}
				}
				if strings.HasPrefix(topic, "fest:") {
					affectedFestTopics = append(affectedFestTopics, topic)
				}
			}
		}
	}
	h.mu.Unlock()

	for _, item := range revoked {
		sendUnsubscribedFrames([]*Client{item.c}, []string{item.topic})
	}
	for _, t := range affectedFestTopics {
		h.schedulePresenceBroadcast(t)
	}
}

// UserRevokeSeq returns the user's current monotonic revocation sequence number.
// Callers capture it before running an async authorizer and pass it to SubscribeWithFestAndSeq
// to close the subscribe/revoke TOCTOU race.
func (h *Hub) UserRevokeSeq(userID string) uint64 {
	h.mu.RLock()
	seq := h.userRevokeSeq[userID]
	h.mu.RUnlock()
	return seq
}

var ErrSubscriptionStale = errors.New("subscription superseded by concurrent revocation")

// RevokeUserTopicsByPrefix immediately unsubscribes all of userID's active connections
// from every topic matching prefix, locally and across peer nodes via the broker.
func (h *Hub) RevokeUserTopicsByPrefix(ctx context.Context, userID, prefix string) {
	if userID == "" || prefix == "" {
		return
	}
	h.revokeUserTopicsByPrefixLocal(userID, prefix)
	if h.broker != nil {
		if raw, err := json.Marshal(controlMessage{Action: controlActionRevokePrefix, UserID: userID, Topic: prefix}); err == nil {
			h.publishControl(ctx, controlActionRevokePrefix, raw)
		}
	}
}

func (h *Hub) revokeUserTopicsByPrefixLocal(userID, prefix string) {
	var affectedFestTopics []string
	type revokedItem struct {
		c     *Client
		topic string
	}
	var revoked []revokedItem
	h.mu.Lock()
	h.userRevokeSeq[userID]++
	if userConns := h.byUser[userID]; len(userConns) > 0 {
		for _, c := range userConns {
			for topic := range c.topics {
				if !strings.HasPrefix(topic, prefix) {
					continue
				}
				delete(c.topics, topic)
				revoked = append(revoked, revokedItem{c: c, topic: topic})
				if members := h.topics[topic]; members != nil {
					delete(members, c)
					if len(members) == 0 {
						delete(h.topics, topic)
						delete(h.topicFest, topic)
					}
				}
				if strings.HasPrefix(topic, "fest:") {
					affectedFestTopics = append(affectedFestTopics, topic)
				}
			}
		}
	}
	h.mu.Unlock()

	for _, item := range revoked {
		sendUnsubscribedFrames([]*Client{item.c}, []string{item.topic})
	}
	for _, topic := range affectedFestTopics {
		h.schedulePresenceBroadcast(topic)
	}
}

// RevokeTopicAll immediately unsubscribes every active connection from topic,
// locally and across peer nodes via the broker (e.g. when channel rules tighten).
func (h *Hub) RevokeTopicAll(ctx context.Context, topic string) {
	if topic == "" {
		return
	}
	h.revokeTopicAllLocal(topic)
	if h.broker != nil {
		if raw, err := json.Marshal(controlMessage{Action: controlActionRevokeAll, Topic: topic}); err == nil {
			h.publishControl(ctx, controlActionRevokeAll, raw)
		}
	}
}

func (h *Hub) revokeTopicAllLocal(topic string) {
	var removed bool
	var notified []*Client
	h.mu.Lock()
	if members := h.topics[topic]; len(members) > 0 {
		for c := range members {
			delete(c.topics, topic)
			notified = append(notified, c)
		}
		delete(h.topics, topic)
		delete(h.topicFest, topic)
		removed = true
	}
	h.mu.Unlock()

	if len(notified) > 0 {
		sendUnsubscribedFrames(notified, []string{topic})
	}
	if removed && strings.HasPrefix(topic, "fest:") {
		h.schedulePresenceBroadcast(topic)
	}
}

// DisconnectUser immediately closes all active WebSocket connections belonging to userID
// locally and broadcasts the disconnect to peer nodes via the broker (e.g. on logout or session revoke).
func (h *Hub) DisconnectUser(ctx context.Context, userID string) {
	if userID == "" {
		return
	}
	h.disconnectUserLocal(userID)
	if h.broker != nil {
		if raw, err := json.Marshal(controlMessage{Action: controlActionDisconn, UserID: userID}); err == nil {
			h.publishControl(ctx, controlActionDisconn, raw)
		}
	}
}

func (h *Hub) disconnectUserLocal(userID string) {
	var targets []*Client
	var affectedFestTopics []string

	h.mu.Lock()
	if userConns := h.byUser[userID]; len(userConns) > 0 {
		targets = append(targets, userConns...)
		for _, c := range targets {
			affectedFestTopics = append(affectedFestTopics, h.removeClientLocked(c)...)
		}
	}
	active := len(h.clients)
	h.mu.Unlock()

	if len(targets) == 0 {
		return
	}
	metrics.WSActiveConnections.Set(float64(active))
	for _, c := range targets {
		c.closeSlowOrEvicted(websocket.ClosePolicyViolation, "session revoked")
	}
	for _, topic := range affectedFestTopics {
		h.schedulePresenceBroadcast(topic)
	}
}

// Register adds a client to the hub, enforcing global and per-user caps (evicting oldest user conn).
func (h *Hub) Register(c *Client) error {
	var evicted []*Client

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return ErrHubClosed
	}

	// Evict oldest connections for this user if at or above per-user cap.
	// Always re-read h.byUser[c.userID] because removeClientLocked compacts it in-place.
	for len(h.byUser[c.userID]) >= h.cfg.MaxConnsPerUser {
		oldest := h.byUser[c.userID][0]
		h.removeClientLocked(oldest)
		evicted = append(evicted, oldest)
	}

	if len(h.clients) >= h.cfg.MaxConns {
		h.mu.Unlock()
		for _, old := range evicted {
			old.closeSlowOrEvicted(websocket.CloseNormalClosure, "connection replaced")
		}
		return ErrMaxConnectionsReached
	}

	h.clients[c] = struct{}{}
	h.byUser[c.userID] = append(h.byUser[c.userID], c)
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

// DisconnectUserDevice immediately closes active WebSocket connections belonging to (userID, deviceID)
// locally and broadcasts the disconnect to peer nodes via the broker (single-device logout/session revoke).
func (h *Hub) DisconnectUserDevice(ctx context.Context, userID, deviceID string) {
	if userID == "" || deviceID == "" {
		return
	}
	h.disconnectUserDeviceLocal(userID, deviceID)
	if h.broker != nil {
		if raw, err := json.Marshal(controlMessage{
			Action:   controlActionDisconnDev,
			UserID:   userID,
			DeviceID: deviceID,
		}); err == nil {
			h.publishControl(ctx, controlActionDisconnDev, raw)
		}
	}
}

func (h *Hub) disconnectUserDeviceLocal(userID, deviceID string) {
	var targets []*Client
	var affectedFestTopics []string

	h.mu.Lock()
	if userConns := h.byUser[userID]; len(userConns) > 0 {
		for _, c := range userConns {
			if c.deviceID == deviceID {
				targets = append(targets, c)
			}
		}
		for _, c := range targets {
			affectedFestTopics = append(affectedFestTopics, h.removeClientLocked(c)...)
		}
	}
	active := len(h.clients)
	h.mu.Unlock()

	if len(targets) == 0 {
		return
	}
	metrics.WSActiveConnections.Set(float64(active))
	for _, c := range targets {
		c.closeSlowOrEvicted(websocket.ClosePolicyViolation, "session revoked")
	}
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
				delete(h.topicFest, topic)
			}
			if strings.HasPrefix(topic, "fest:") {
				affectedFestTopics = append(affectedFestTopics, topic)
			}
		}
		delete(c.topics, topic)
	}
	return affectedFestTopics
}

// CanSubscribe reports whether c is already subscribed to topic and whether adding it
// would stay within MaxTopicsPerClient. Callers use this to reject over-cap requests
// before executing expensive database authorization queries.
func (h *Hub) CanSubscribe(c *Client, topic string) (alreadySubscribed bool, allowed bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, exists := h.clients[c]; !exists {
		return false, false
	}
	if _, already := c.topics[topic]; already {
		return true, true
	}
	return false, len(c.topics) < h.cfg.MaxTopicsPerClient
}

// Subscribe adds a client to a topic and triggers a debounced presence update for fest topics.
func (h *Hub) Subscribe(c *Client, topic string) (onlineCount int, err error) {
	return h.SubscribeWithFest(c, topic, "")
}

// SubscribeWithFest adds a client to a topic tagged with its owning festID so
// RevokeUserFest can precisely revoke only that fest's subscriptions.
func (h *Hub) SubscribeWithFest(c *Client, topic, festID string) (onlineCount int, err error) {
	return h.SubscribeWithFestAndSeq(c, topic, festID, h.UserRevokeSeq(c.userID))
}

// SubscribeWithFestAndSeq inserts the subscription only if no revocation occurred for
// c.userID after expectedSeq was captured (closing the subscribe/revoke TOCTOU race).
func (h *Hub) SubscribeWithFestAndSeq(c *Client, topic, festID string, expectedSeq uint64) (onlineCount int, err error) {
	h.mu.Lock()
	if _, exists := h.clients[c]; !exists {
		h.mu.Unlock()
		return 0, nil
	}
	if h.userRevokeSeq[c.userID] != expectedSeq {
		h.mu.Unlock()
		return 0, ErrSubscriptionStale
	}
	_, already := c.topics[topic]
	if !already && len(c.topics) >= h.cfg.MaxTopicsPerClient {
		h.mu.Unlock()
		return 0, ErrMaxTopicsPerClient
	}
	members, ok := h.topics[topic]
	if !ok {
		members = make(map[*Client]struct{})
		h.topics[topic] = members
	}
	members[c] = struct{}{}
	c.topics[topic] = struct{}{}
	if festID != "" {
		h.topicFest[topic] = festID
	}
	if strings.HasPrefix(topic, "fest:") {
		onlineCount = h.uniqueUserCountLocked(topic)
	}
	h.mu.Unlock()

	if !already && strings.HasPrefix(topic, "fest:") {
		h.schedulePresenceBroadcast(topic)
	}
	return onlineCount, nil
}

// Unsubscribe removes a client from a topic and triggers a debounced presence update for fest topics.
func (h *Hub) Unsubscribe(c *Client, topic string) {
	h.mu.Lock()
	if members, ok := h.topics[topic]; ok {
		delete(members, c)
		if len(members) == 0 {
			delete(h.topics, topic)
			delete(h.topicFest, topic)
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
		ps := h.presence
		nodeID := h.nodeID
		h.mu.Unlock()

		if ps != nil {
			pCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := ps.SetNodeCount(pCtx, topic, nodeID, count); err == nil {
				if total, tErr := ps.TotalCount(pCtx, topic); tErr == nil && total >= 0 {
					count = total
				}
			}
			cancel()
		}

		env, err := NewEnvelope(MsgPresenceUpdate, topic, PresencePayload{OnlineCount: count})
		if err != nil {
			return
		}
		data, err := json.Marshal(env)
		if err != nil {
			return
		}
		h.publishLocal(topic, data)
		if h.broker != nil {
			pCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := h.broker.Publish(pCtx, topic, data); err != nil {
				h.logger.Warn("failed to broadcast presence update", slog.String("topic", topic), slog.Any("error", err))
			}
			cancel()
		}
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

// Shutdown cleanly closes all active WebSocket connections with CloseGoingAway
// and removes this node's presence entries from the PresenceStore (V2-HIGH-16).
func (h *Hub) Shutdown(ctx context.Context) {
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
	ps := h.presence
	nodeID := h.nodeID
	festTopics := make([]string, 0)
	for topic := range h.topics {
		if strings.HasPrefix(topic, "fest:") {
			festTopics = append(festTopics, topic)
		}
	}
	clients := make([]*Client, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.clients = make(map[*Client]struct{})
	h.byUser = make(map[string][]*Client)
	h.topics = make(map[string]map[*Client]struct{})
	h.topicFest = make(map[string]string)
	h.userRevokeSeq = make(map[string]uint64)
	h.mu.Unlock()

	if ps != nil && len(festTopics) > 0 {
		rmCtx := ctx
		if rmCtx == nil {
			rmCtx = context.Background()
		}
		rmCtx, cancel := context.WithTimeout(rmCtx, 3*time.Second)
		defer cancel()
		for _, topic := range festTopics {
			_ = ps.RemoveNode(rmCtx, topic, nodeID)
		}
	}

	metrics.WSActiveConnections.Set(0)
	for _, c := range clients {
		c.closeSlowOrEvicted(websocket.CloseGoingAway, "server shutting down")
	}
}
