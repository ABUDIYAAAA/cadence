package realtime

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const presenceKeyPrefix = "ws:presence:"
const presenceTTL = 10 * time.Minute

// PresenceStore tracks cross-node online user counts for fest topics.
type PresenceStore interface {
	SetNodeCount(ctx context.Context, topic, nodeID string, count int) error
	TotalCount(ctx context.Context, topic string) (int, error)
	RemoveNode(ctx context.Context, topic, nodeID string) error
}

// RedisPresenceStore stores per-node unique online user counts in a Redis hash per topic
// so multiple API replicas report combined live presence (SYS-MED-13).
type RedisPresenceStore struct {
	client *redis.Client
}

func NewRedisPresenceStore(client *redis.Client) *RedisPresenceStore {
	if client == nil {
		return nil
	}
	return &RedisPresenceStore{client: client}
}

func (s *RedisPresenceStore) SetNodeCount(ctx context.Context, topic, nodeID string, count int) error {
	if s == nil || s.client == nil {
		return nil
	}
	key := presenceKeyPrefix + topic
	if count <= 0 {
		return s.client.HDel(ctx, key, nodeID).Err()
	}
	pipe := s.client.Pipeline()
	pipe.HSet(ctx, key, nodeID, count)
	pipe.Expire(ctx, key, presenceTTL)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisPresenceStore) TotalCount(ctx context.Context, topic string) (int, error) {
	if s == nil || s.client == nil {
		return 0, nil
	}
	vals, err := s.client.HVals(ctx, presenceKeyPrefix+topic).Result()
	if err != nil {
		return 0, err
	}
	total := 0
	for _, raw := range vals {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			total += n
		}
	}
	return total, nil
}

func (s *RedisPresenceStore) RemoveNode(ctx context.Context, topic, nodeID string) error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.HDel(ctx, presenceKeyPrefix+topic, nodeID).Err()
}

func newNodeID() string {
	return uuid.NewString()
}
