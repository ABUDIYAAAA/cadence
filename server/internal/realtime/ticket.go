package realtime

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const ticketKeyPrefix = "ws:ticket:"

var (
	ErrTicketInvalid    = errors.New("invalid or expired websocket ticket")
	ErrStoreUnavailable = errors.New("realtime ticket store unavailable")
)

// TicketClaims holds the identity bound to a single-use WebSocket ticket.
type TicketClaims struct {
	UserID   string `json:"user_id"`
	DeviceID string `json:"device_id"`
}

// TicketStore issues and atomically consumes short-lived single-use WS tickets.
type TicketStore interface {
	Issue(ctx context.Context, userID, deviceID string, ttl time.Duration) (string, error)
	Consume(ctx context.Context, ticket string) (*TicketClaims, error)
}

// RedisTicketStore stores single-use tickets in Redis with SETEX and atomic GETDEL.
type RedisTicketStore struct {
	client *redis.Client
}

func NewRedisTicketStore(client *redis.Client) *RedisTicketStore {
	return &RedisTicketStore{client: client}
}

func generateTicketToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ticket token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func (s *RedisTicketStore) Issue(ctx context.Context, userID, deviceID string, ttl time.Duration) (string, error) {
	if s == nil || s.client == nil {
		return "", ErrStoreUnavailable
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	token, err := generateTicketToken()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(TicketClaims{UserID: userID, DeviceID: deviceID})
	if err != nil {
		return "", err
	}
	if err := s.client.Set(ctx, ticketKeyPrefix+token, raw, ttl).Err(); err != nil {
		return "", fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return token, nil
}

func (s *RedisTicketStore) Consume(ctx context.Context, ticket string) (*TicketClaims, error) {
	if s == nil || s.client == nil {
		return nil, ErrStoreUnavailable
	}
	if ticket == "" {
		return nil, ErrTicketInvalid
	}
	raw, err := s.client.GetDel(ctx, ticketKeyPrefix+ticket).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrTicketInvalid
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	var claims TicketClaims
	if err := json.Unmarshal(raw, &claims); err != nil || claims.UserID == "" {
		return nil, ErrTicketInvalid
	}
	return &claims, nil
}

// MemoryTicketStore is an in-memory TicketStore for unit tests.
type MemoryTicketStore struct {
	mu      sync.Mutex
	entries map[string]memTicketEntry
}

type memTicketEntry struct {
	claims    TicketClaims
	expiresAt time.Time
}

func NewMemoryTicketStore() *MemoryTicketStore {
	return &MemoryTicketStore{entries: make(map[string]memTicketEntry)}
}

func (s *MemoryTicketStore) Issue(_ context.Context, userID, deviceID string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	token, err := generateTicketToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.entries[token] = memTicketEntry{
		claims:    TicketClaims{UserID: userID, DeviceID: deviceID},
		expiresAt: time.Now().Add(ttl),
	}
	s.mu.Unlock()
	return token, nil
}

func (s *MemoryTicketStore) Consume(_ context.Context, ticket string) (*TicketClaims, error) {
	s.mu.Lock()
	entry, ok := s.entries[ticket]
	if ok {
		delete(s.entries, ticket)
	}
	s.mu.Unlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, ErrTicketInvalid
	}
	claims := entry.claims
	return &claims, nil
}
