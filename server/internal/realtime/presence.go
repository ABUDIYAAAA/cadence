package realtime

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	presenceKeyPrefix         = "ws:presence:"
	presenceNodesKeyPrefix    = "ws:presence:nodes:"
	presenceTTL               = 90 * time.Second
	presenceHeartbeatInterval = 30 * time.Second
)

// PresenceStore tracks cross-node online user counts for fest topics.
type PresenceStore interface {
	SetNodeCount(ctx context.Context, topic, nodeID string, count int) error
	TotalCount(ctx context.Context, topic string) (int, error)
	RemoveNode(ctx context.Context, topic, nodeID string) error
}

// RedisPresenceStore stores per-node unique online user counts in individual Redis keys
// (`ws:presence:<topic>:<nodeID>` with a 90s TTL refreshed by a 30s heartbeat) indexed by
// a per-topic ZSET (`ws:presence:nodes:<topic>` scored by unix ms) so crashed nodes expire
// independently even while peer replicas stay online (V2-HIGH-16).
type RedisPresenceStore struct {
	client *redis.Client
	ttl    time.Duration
}

func NewRedisPresenceStore(client *redis.Client) *RedisPresenceStore {
	if client == nil {
		return nil
	}
	return &RedisPresenceStore{client: client, ttl: presenceTTL}
}

func presenceNodeKey(topic, nodeID string) string {
	return presenceKeyPrefix + topic + ":" + nodeID
}

func presenceNodesKey(topic string) string {
	return presenceNodesKeyPrefix + topic
}

func (s *RedisPresenceStore) effectiveTTL() time.Duration {
	if s.ttl > 0 {
		return s.ttl
	}
	return presenceTTL
}

func (s *RedisPresenceStore) SetNodeCount(ctx context.Context, topic, nodeID string, count int) error {
	if s == nil || s.client == nil || topic == "" || nodeID == "" {
		return nil
	}
	nodeKey := presenceNodeKey(topic, nodeID)
	nodesKey := presenceNodesKey(topic)
	if count <= 0 {
		return s.RemoveNode(ctx, topic, nodeID)
	}
	ttl := s.effectiveTTL()
	nowMs := float64(time.Now().UnixMilli())
	pipe := s.client.Pipeline()
	pipe.Set(ctx, nodeKey, strconv.Itoa(count), ttl)
	pipe.ZAdd(ctx, nodesKey, redis.Z{Score: nowMs, Member: nodeID})
	pipe.Expire(ctx, nodesKey, ttl)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisPresenceStore) TotalCount(ctx context.Context, topic string) (int, error) {
	if s == nil || s.client == nil || topic == "" {
		return 0, nil
	}
	nodesKey := presenceNodesKey(topic)
	cutoff := fmt.Sprintf("%d", time.Now().Add(-s.effectiveTTL()).UnixMilli())
	// Prune stale node IDs whose heartbeats have aged past presenceTTL.
	if err := s.client.ZRemRangeByScore(ctx, nodesKey, "-inf", cutoff).Err(); err != nil {
		return 0, err
	}
	nodeIDs, err := s.client.ZRange(ctx, nodesKey, 0, -1).Result()
	if err != nil {
		return 0, err
	}
	if len(nodeIDs) == 0 {
		return 0, nil
	}
	keys := make([]string, len(nodeIDs))
	for i, id := range nodeIDs {
		keys[i] = presenceNodeKey(topic, id)
	}
	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return 0, err
	}
	total := 0
	for _, raw := range vals {
		if raw == nil {
			continue
		}
		str, ok := raw.(string)
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(str); err == nil && n > 0 {
			total += n
		}
	}
	return total, nil
}

func (s *RedisPresenceStore) RemoveNode(ctx context.Context, topic, nodeID string) error {
	if s == nil || s.client == nil || topic == "" || nodeID == "" {
		return nil
	}
	pipe := s.client.Pipeline()
	pipe.Del(ctx, presenceNodeKey(topic, nodeID))
	pipe.ZRem(ctx, presenceNodesKey(topic), nodeID)
	_, err := pipe.Exec(ctx)
	return err
}

func newNodeID() string {
	return uuid.NewString()
}
