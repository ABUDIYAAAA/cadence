package ratelimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// Result represents the evaluation of a rate limit check.
type Result struct {
	Allowed    bool
	Remaining  int64
	ResetAfter time.Duration
}

// slidingWindowScript atomically evicts expired entries, checks the current window count,
// inserts the new request hit when under quota, and returns {allowed, remaining, oldest_micro}.
// It uses redis.call("TIME") as the authoritative clock source to prevent multi-VPS NTP skew.
var slidingWindowScript = redis.NewScript(`
local key = KEYS[1]
local member_prefix = ARGV[1]
local limit = tonumber(ARGV[2])
local window_ms = tonumber(ARGV[3])

-- 1. Obtain authoritative server time from Redis (sec, microsec)
local rtime = redis.call("TIME")
local now_sec = tonumber(rtime[1])
local now_usec = tonumber(rtime[2])
local now_micro = (now_sec * 1000000) + now_usec

local clear_before = now_micro - (window_ms * 1000)
local member = now_micro .. ":" .. member_prefix

-- 2. Evict expired entries older than the sliding window
redis.call("ZREMRANGEBYSCORE", key, "-inf", clear_before)

-- 3. Check current member count
local count = redis.call("ZCARD", key)

if count < limit then
	redis.call("ZADD", key, now_micro, member)
	redis.call("PEXPIRE", key, window_ms)
	return {1, limit - count - 1, "0", tostring(now_micro)}
end

-- 4. Over quota: retrieve oldest member score to calculate precise Retry-After
local oldest = redis.call("ZRANGE", key, 0, 0, "WITHSCORES")
local oldest_score = "0"
if oldest ~= nil and #oldest >= 2 then
	oldest_score = tostring(oldest[2])
end
return {0, 0, oldest_score, tostring(now_micro)}
`)

var (
	memberCounter  uint64
	instancePrefix = func() string {
		var buf [4]byte
		_, _ = rand.Read(buf[:])
		return hex.EncodeToString(buf[:])
	}()
)

const maxLocalLimiterKeys = 10000

type localWindowEntry struct {
	hits []time.Time
}

type localLimiter struct {
	mu      sync.Mutex
	entries map[string]*localWindowEntry
}

func newLocalLimiter() *localLimiter {
	return &localLimiter{entries: make(map[string]*localWindowEntry)}
}

func (ll *localLimiter) allow(key string, limit int64, window time.Duration) *Result {
	now := time.Now()
	cutoff := now.Add(-window)

	ll.mu.Lock()
	defer ll.mu.Unlock()

	if len(ll.entries) > maxLocalLimiterKeys {
		for k, e := range ll.entries {
			if len(e.hits) == 0 || e.hits[len(e.hits)-1].Before(cutoff) {
				delete(ll.entries, k)
			}
		}
	}

	e := ll.entries[key]
	if e == nil {
		e = &localWindowEntry{}
		ll.entries[key] = e
	}

	// Evict expired timestamps in place.
	idx := 0
	for idx < len(e.hits) && !e.hits[idx].After(cutoff) {
		idx++
	}
	if idx > 0 {
		e.hits = append(e.hits[:0], e.hits[idx:]...)
	}

	if int64(len(e.hits)) < limit {
		e.hits = append(e.hits, now)
		return &Result{
			Allowed:   true,
			Remaining: limit - int64(len(e.hits)),
		}
	}

	resetAfter := window
	if len(e.hits) > 0 {
		diff := e.hits[0].Add(window).Sub(now)
		if diff > 0 {
			resetAfter = diff.Truncate(time.Second) + time.Second
		} else {
			resetAfter = time.Second
		}
	}
	return &Result{
		Allowed:    false,
		Remaining:  0,
		ResetAfter: resetAfter,
	}
}

// Limiter provides atomic sliding-window rate limiting backed by Redis,
// with a per-process in-memory sliding-window fallback for Redis outages.
type Limiter struct {
	redis *redis.Client
	local *localLimiter
}

// NewLimiter creates a new Redis-backed Limiter.
func NewLimiter(client *redis.Client) *Limiter {
	return &Limiter{
		redis: client,
		local: newLocalLimiter(),
	}
}

// AllowOrLocal evaluates the rate limit against Redis and falls back to the
// per-process in-memory sliding-window limiter if Redis is unavailable.
func (l *Limiter) AllowOrLocal(ctx context.Context, key string, limit int64, window time.Duration) *Result {
	if l == nil {
		return &Result{Allowed: true, Remaining: limit}
	}
	if l.local == nil {
		l.local = newLocalLimiter()
	}
	res, err := l.Allow(ctx, key, limit, window)
	if err == nil && res != nil {
		return res
	}
	if err != nil {
		slog.Warn("rate limiter redis error; falling back to in-memory limiter",
			slog.String("key", key),
			slog.Any("error", err),
		)
	}
	return l.local.allow(key, limit, window)
}

// Allow atomically evaluates if a request with key is allowed within the limit and window.
func (l *Limiter) Allow(ctx context.Context, key string, limit int64, window time.Duration) (*Result, error) {
	if l == nil || l.redis == nil {
		return &Result{Allowed: true, Remaining: limit}, nil
	}

	seq := fmt.Sprintf("%s:%d", instancePrefix, atomic.AddUint64(&memberCounter, 1))
	windowMs := window.Milliseconds()
	if windowMs < 1 {
		windowMs = 1
	}

	raw, err := slidingWindowScript.Run(
		ctx,
		l.redis,
		[]string{key},
		seq,
		limit,
		windowMs,
	).Slice()
	if err != nil {
		return nil, fmt.Errorf("execute atomic sliding window script: %w", err)
	}
	if len(raw) < 4 {
		return nil, fmt.Errorf("unexpected sliding window script result length: %d", len(raw))
	}

	allowedInt, _ := raw[0].(int64)
	remainingInt, _ := raw[1].(int64)
	if allowedInt == 1 {
		return &Result{
			Allowed:    true,
			Remaining:  remainingInt,
			ResetAfter: 0,
		}, nil
	}

	resetAfter := window
	nowMicroStr, _ := raw[3].(string)
	nowMicro, _ := strconv.ParseFloat(nowMicroStr, 64)

	if oldestStr, ok := raw[2].(string); ok && oldestStr != "" && oldestStr != "0" {
		if oldestMicro, parseErr := strconv.ParseFloat(oldestStr, 64); parseErr == nil && oldestMicro > 0 && nowMicro > 0 {
			diffMicro := (oldestMicro + float64(window.Microseconds())) - nowMicro
			diffSec := math.Ceil(diffMicro / 1_000_000)
			if diffSec < 1 {
				diffSec = 1
			}
			resetAfter = time.Duration(diffSec) * time.Second
		}
	}

	return &Result{
		Allowed:    false,
		Remaining:  0,
		ResetAfter: resetAfter,
	}, nil
}
