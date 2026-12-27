package dispatch

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// redisSlidingWindowLua implements strict sliding window rate limiting.
// Unlike token bucket, this ensures "any consecutive 60 seconds <= N".
//
// Algorithm:
// - Use Redis ZSET to store timestamps
// - Score = timestamp in milliseconds
// - Member = timestamp:sequence (for uniqueness)
// - On each request:
//  1. Remove entries older than 60 seconds
//  2. Count remaining entries
//  3. If count >= limit, reject
//  4. Otherwise, add current timestamp and succeed
//
// Guarantees:
// - Atomic via Lua script
// - Cross-instance coordination via shared Redis key
// - Strict "any 60-second window <= limit"
//
// Limitations:
// - Admission time, not physical send time (see forwarder.go L742)
// - Clock skew across instances affects accuracy (requires NTP sync)
const redisSlidingWindowLua = `
-- Strict sliding window rate limiter
local key = KEYS[1]
local limit = tonumber(ARGV[1])
local ttl_ms = tonumber(ARGV[2])

-- Get current time from Redis (shared clock)
local now_parts = redis.call('TIME')
local now_ms = tonumber(now_parts[1]) * 1000 + math.floor(tonumber(now_parts[2]) / 1000)
local window_start = now_ms - 60000  -- 60 seconds ago

-- Remove old entries
redis.call('ZREMRANGEBYSCORE', key, '-inf', window_start)

-- Count current window
local count = redis.call('ZCARD', key)

if count >= limit then
    -- Saturated: calculate wait time
    local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
    if #oldest >= 2 then
        local wait_ms = math.floor(tonumber(oldest[2]) + 60000 - now_ms)
        if wait_ms < 0 then wait_ms = 0 end
        return {0, wait_ms, count}
    end
    return {0, 1000, count}  -- Fallback: retry in 1 second
end

-- Add current timestamp
local seq = redis.call('INCR', key .. ':seq')
local member = now_ms .. ':' .. seq
redis.call('ZADD', key, now_ms, member)
redis.call('PEXPIRE', key, ttl_ms)
redis.call('PEXPIRE', key .. ':seq', ttl_ms)

return {1, 0, count + 1}  -- Success
`

type redisSlidingWindowGovernor struct {
	client redis.UniversalClient
	key    string
	limit  int
	script *redis.Script
	mode   string
}

func newRedisSlidingWindowGovernor(client redis.UniversalClient, key string, limit int) *redisSlidingWindowGovernor {
	return &redisSlidingWindowGovernor{
		client: client,
		key:    key,
		limit:  limit,
		script: redis.NewScript(redisSlidingWindowLua),
		mode:   ModeRPM,
	}
}

func (g *redisSlidingWindowGovernor) Mode() string {
	return g.mode
}

func (g *redisSlidingWindowGovernor) Acquire(ctx context.Context, qr *QueuedRequest, giveUp time.Time) error {
	for {
		// Check context cancellation
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %w", ErrGovernorUnavailable, err)
		}

		// Check deadline
		if !giveUp.IsZero() && !time.Now().Before(giveUp) {
			return errPaceTimeout
		}

		// Execute Lua script
		raw, err := g.script.Run(ctx, g.client, []string{g.key}, g.limit, 61000).Slice()
		if err != nil {
			// Redis error: fail-closed
			return fmt.Errorf("%w: redis sliding window: %w", ErrGovernorUnavailable, err)
		}

		if len(raw) < 3 {
			return fmt.Errorf("%w: invalid lua result length=%d", ErrGovernorUnavailable, len(raw))
		}

		code, _ := raw[0].(int64)
		if code == 1 {
			// Success
			return nil
		}

		// Saturated: wait and retry
		waitMs, _ := raw[1].(int64)
		if waitMs > 0 {
			wait := time.Duration(waitMs) * time.Millisecond

			// Cap at 60 seconds
			if wait > 60*time.Second {
				wait = 60 * time.Second
			}

			// Align with giveUp deadline
			if !giveUp.IsZero() {
				remaining := time.Until(giveUp)
				if wait > remaining {
					wait = remaining
				}
			}

			if wait <= 0 {
				return errPaceTimeout
			}

			// Wait with cancellation support
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		return errPaceTimeout
	}
}

func (g *redisSlidingWindowGovernor) Release(qr *QueuedRequest) {
	// Rate-based governor: no release needed
}
