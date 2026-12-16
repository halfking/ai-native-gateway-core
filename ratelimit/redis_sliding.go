// redis_sliding.go — Redis-backed sliding window rate credential.
//
// Uses a single Lua script executed atomically via EVALSHA so that
// "check + record" is a single Redis round-trip with no race conditions.
//
// ── 降级语义（2026-12-16 P0-1 改造）──────────────────────────────
//
// **两态降级**，不是一态：
//
//	① 【Redis 未配置】⇒ 进程内限流器就是**既定的部署形态**（单机开发／
//	   无 Redis 的轻量部署）⇒ 行为不变，仍用进程内计数。
//	② 【Redis 已配置但不可用】（连接失败／超时／脚本装载失败／熔断打开）
//	   ⇒ **fail-closed（拒绝）**，**不再**退回进程内计数。
//
// ★ 为什么 ② 必须 fail-closed（这是本轮改造的核心）：
//
//	进程内计数在 **N 副本**下把一把 Key 的全局配额放大 **N 倍**
//	（每个副本各自记一份计数）⇒ 成本保护被稀释成 1/N。
//	★ 这与 2026-11-23 修过的同一类事故同源：那次是「限流器静默退化成
//	in-process」，这次是「Redis 抖动时的降级路径」。
//	★ **fail-open 的代价是不可逆的**（放行的请求已经花掉上游成本），
//	而 **fail-closed 的代价是可逆的**（Redis 恢复即自动放行）⇒ 取后者。
//
// ★ 读面（RPMStatus）不是「拒绝面」：Redis 不可用时**不能**谎报还有配额
//
//	⇒ 报 used=limit / remaining=0（最保守），让响应头不宣称一个当前
//	并不存在的可用配额。
//
// ★ 拒绝的**成因**必须可区分（否则运维会去调一把根本没被限的 Key）：
//
//	降级态通过 DegradationState 能力接口暴露给上层 ⇒ 上层据此归因到
//	「限流基础设施不可用」而不是「命中 RPM 上限」。
package ratelimit

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ----------------------------------------------------------------------------
// Lua script
// ----------------------------------------------------------------------------

// rpmLua is an atomic sliding-window RPM check-and-record script.
//
// KEYS[1] = rate-limit bucket key, e.g. "rl:rpm:<keyID>"
// ARGV[1] = current Unix timestamp (ms), as string
// ARGV[2] = window size in ms (60000)
// ARGV[3] = RPM limit
//
// Returns: "1" if allowed, "0" if denied.
const rpmLua = `
local key      = KEYS[1]
local now      = tonumber(ARGV[1])
local window   = tonumber(ARGV[2])
local limit    = tonumber(ARGV[3])
local cutoff   = now - window

-- Remove entries older than the window
redis.call('ZREMRANGEBYSCORE', key, '-inf', cutoff)

-- Count current entries
local count = redis.call('ZCARD', key)
if count >= limit then
  return 0
end

-- Add current timestamp as both score and member (unique via suffix)
redis.call('ZADD', key, now, now .. ':' .. count)
-- Keep key alive for one full window
redis.call('PEXPIRE', key, window + 1000)
return 1
`

// tpmLua is the TPM variant — scores are token counts, values include
// a timestamp so we can expire them, but we use a sorted set keyed by
// insertion time and store token count in the member value.
const tpmLua = `
local key    = KEYS[1]
local now    = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local limit  = tonumber(ARGV[3])
local tokens = tonumber(ARGV[4])
local cutoff = now - window

redis.call('ZREMRANGEBYSCORE', key, '-inf', cutoff)

-- Sum current token usage. Members encode "<ms>:<microseconds>:<tokens>";
-- the token count is the trailing field so string.match(':(%d+)$') reads it.
local members = redis.call('ZRANGE', key, 0, -1)
local used = 0
for _, m in ipairs(members) do
  local t = tonumber(string.match(m, ':(%d+)$')) or 0
  used = used + t
end
if used + tokens > limit then
  return 0
end

-- Member must be unique: two requests in the same ms with the same token
-- estimate (defaultTokenEstimate is very common) would otherwise produce an
-- identical "ms:tokens" member, and ZADD would overwrite (not add) — silently
-- under-counting TPM. The microsecond suffix makes the member unique while
-- keeping tokens last for the sum parser above.
local usec = redis.call('TIME')[2]
redis.call('ZADD', key, now, now .. ':' .. usec .. ':' .. tokens)
redis.call('PEXPIRE', key, window + 1000)
return 1
`

// ----------------------------------------------------------------------------
// RedisLimiter
// ----------------------------------------------------------------------------

// RedisLimiter wraps a Redis client and a fallback in-memory credential.
// It also caches the loaded Lua SHA to avoid re-loading on every call.
//
// 2026-07-27 concurrency fix: the SHA cache used to be published by a
// sync.Once that waitForRecovery *reassigned* (`l.shaOnce = sync.Once{}`)
// while other goroutines were inside Do() — a data race on a live Once plus
// an unsynchronised publish of rpmSHA/tpmSHA. The Once is replaced by an
// explicit `scriptsLoaded` flag guarded by l.mu, and the SHAs are only read
// through shaPair()/loadScripts under the same mutex. l.mu is never held
// across a Redis round-trip.
type RedisLimiter struct {
	client   *redis.Client
	fallback *SlidingWindowLimiter
	mu       sync.Mutex
	// rpmSHA/tpmSHA/scriptsLoaded are guarded by mu.
	rpmSHA        string
	tpmSHA        string
	scriptsLoaded bool
	unhealthy     bool // Redis circuit-open flag
	// recovering guards against spawning more than one waitForRecovery
	// goroutine; recoveryStop signals the live one to exit.
	recovering   bool
	recoveryStop chan struct{}
	// degradedSince records when the limiter first entered the
	// fail-closed state (Redis configured but unusable). Zero value means
	// "not degraded". Guarded by mu.
	degradedSince time.Time
}

// NewRedisLimiter creates a limiter backed by the given Redis client.
//
// ★ 两态降级（2026-12-16 P0-1）：
//
//	① rdb == nil ⇒ **Redis 未配置** ⇒ 进程内限流器就是既定的部署形态
//	  （单机开发／无 Redis 的轻量部署）⇒ 行为不变，仍用进程内计数。
//	② rdb != nil 但不可用 ⇒ **fail-closed（拒绝）** ⇒ 理由见文件头注。
func NewRedisLimiter(rdb *redis.Client) *RedisLimiter {
	return &RedisLimiter{
		client:       rdb,
		fallback:     NewSlidingWindowLimiter(),
		recoveryStop: make(chan struct{}),
	}
}

// NewRedisLimiterPreferEnvOrClient creates a limiter with a **three-step** source
// choice (2026-11-23):
//
//	① RATE_LIMIT_REDIS_URL / REDIS_URL set ⇒ use that (★ an operator's explicit
//	   intent wins, incl. pointing the limiter at a **dedicated** Redis db).
//	② else a shared client is handed in ⇒ use it (★ see below).
//	③ else ⇒ NewRedisLimiterFromEnv() ⇒ in-memory + the usual WARN.
//
// ★ Why step ② exists（★ 211 production finding, §七 WARN #2 of the
// 2026-11-23 config-optimisation report）:
// the gateway's Redis is assembled from **Config**（LLM_GATEWAY_REDIS_ADDR 等）★
// but NewRedisLimiterFromEnv only looks at RATE_LIMIT_REDIS_URL / REDIS_URL
// ⇒ ★ the two never meet ⇒ ★ **the limiter silently degraded to in-process**。
// ★ Consequence on a **blue/green double-slot** deployment：★ every instance
// keeps its own counters ⇒ ★ **the RPM/TPM quota is multiplied by the instance
// count** ⇒ ★ **the cost guard is diluted**。
// ★ Reusing the gateway's already-assembled client is safe because the limiter's
// key space is namespaced: **rl:rpm:<keyID> / rl:tpm:<keyID>** ⇒ ★ it never
// collides with the session/URSM key spaces.
//
// ★ Degradation is unchanged:★ a nil shared client ⇒ step ③ ⇒ in-memory.
func NewRedisLimiterPreferEnvOrClient(shared *redis.Client) *RedisLimiter {
	if strings.TrimSpace(os.Getenv("RATE_LIMIT_REDIS_URL")) != "" ||
		strings.TrimSpace(os.Getenv("REDIS_URL")) != "" {
		// ★ 运维显式指定 ⇒ 优先（★ 可能是「限流单独用某个 db」的意图）。
		return NewRedisLimiterFromEnv()
	}
	if shared != nil {
		slog.Info("rate limiter: using shared gateway redis client",
			"note", "RATE_LIMIT_REDIS_URL not set; quotas are now shared across gateway instances")
		return NewRedisLimiter(shared)
	}
	return NewRedisLimiterFromEnv()
}

// NewRedisLimiterFromEnv creates a limiter using the RATE_LIMIT_REDIS_URL
// environment variable (e.g. "redis://localhost:6379/0").  Falls back to
// in-memory if the variable is empty.
func NewRedisLimiterFromEnv() *RedisLimiter {
	url := strings.TrimSpace(os.Getenv("RATE_LIMIT_REDIS_URL"))
	if url == "" {
		url = strings.TrimSpace(os.Getenv("REDIS_URL"))
	}
	if url == "" {
		slog.Warn("RATE_LIMIT_REDIS_URL not set, using in-process rate limiter")
		return NewRedisLimiter(nil)
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		slog.Error("invalid RATE_LIMIT_REDIS_URL, falling back to in-process", "error", err)
		return NewRedisLimiter(nil)
	}
	rdb := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		slog.Warn("Redis ping failed, rate limiter will use in-memory fallback until Redis recovers", "error", err)
	}
	return NewRedisLimiter(rdb)
}

// loadScripts loads both Lua scripts (once, or again after a SHA reset) and
// caches their SHA under l.mu. The ScriptLoad round-trips run *outside* the
// mutex; the mutex is only taken to check the loaded flag and to publish the
// resulting SHAs, so a slow/blocked Redis never pins the limiter.
func (l *RedisLimiter) loadScripts(ctx context.Context) error {
	l.mu.Lock()
	loaded := l.scriptsLoaded
	l.mu.Unlock()
	if loaded {
		return nil
	}

	rpmSHA, err := l.client.ScriptLoad(ctx, rpmLua).Result()
	if err != nil {
		return fmt.Errorf("load rpm script: %w", err)
	}
	tpmSHA, err := l.client.ScriptLoad(ctx, tpmLua).Result()
	if err != nil {
		return fmt.Errorf("load tpm script: %w", err)
	}

	l.mu.Lock()
	l.rpmSHA = rpmSHA
	l.tpmSHA = tpmSHA
	l.scriptsLoaded = true
	l.mu.Unlock()
	return nil
}

// shaPair returns the cached (rpmSHA, tpmSHA) under l.mu. Callers must not
// touch l.rpmSHA/l.tpmSHA directly.
func (l *RedisLimiter) shaPair() (string, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rpmSHA, l.tpmSHA
}

// resetScripts marks the cached SHAs stale so the next loadScripts reloads
// them. Used after a Redis reconnect (the script cache is per-server and is
// lost on restart/failover).
func (l *RedisLimiter) resetScripts() {
	l.mu.Lock()
	l.scriptsLoaded = false
	l.rpmSHA = ""
	l.tpmSHA = ""
	l.mu.Unlock()
}

// redisKey returns the Redis key for a given metric (rpm/tpm) and API key ID.
func redisKey(metric string, keyID int) string {
	return fmt.Sprintf("rl:%s:%d", metric, keyID)
}

// rpmSHAFallback computes the expected SHA without loading (for re-use after NOSCRIPT).
func rpmSHAFallback() string { //nolint:unused
	h := sha1.Sum([]byte(rpmLua))
	return hex.EncodeToString(h[:])
}

// evalBool runs EVALSHA and retries once with EVAL on NOSCRIPT.
func (l *RedisLimiter) evalBool(ctx context.Context, sha, script string, keys []string, args ...any) (bool, error) {
	val, err := l.client.EvalSha(ctx, sha, keys, args...).Int()
	if err != nil {
		if isNoScript(err) {
			// Script evicted from Redis cache — reload
			val, err = l.client.Eval(ctx, script, keys, args...).Int()
			if err != nil {
				return false, err
			}
			// Reload for future calls. resetScripts is required: with the
			// old sync.Once the reload silently did nothing once the Once
			// had fired, so every subsequent call kept paying the
			// NOSCRIPT + EVAL penalty.
			go func() {
				reloadCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				l.resetScripts()
				_ = l.loadScripts(reloadCtx)
			}()
		} else {
			return false, err
		}
	}
	return val == 1, nil
}

func isNoScript(err error) bool {
	return err != nil && strings.Contains(err.Error(), "NOSCRIPT")
}

// isRedisAvailable checks the circuit flag.
//
// ★ 2026-12-16 P0-1：**Redis 未配置**（client == nil）与 **Redis 已配置
// 但不可用**（熔断打开）是**两种不同的状态** ⇒ 调用方据此选降级路径：
//
//	client == nil            ⇒ 无 Redis 的既定部署形态 ⇒ 进程内计数
//	client != nil && unhealthy ⇒ Redis 抖动/故障 ⇒ **fail-closed（拒绝）**
func (l *RedisLimiter) isRedisAvailable() bool {
	if l.client == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.unhealthy
}

// redisConfigured reports whether a Redis client is wired at all.
//
// ★ 它是「两态降级」的判据：**没配置** ≠ **配了但挂了**。
func (l *RedisLimiter) redisConfigured() bool {
	return l.client != nil
}

// degraded reports whether the limiter is currently in the fail-closed
// state (Redis configured but unusable). Guarded by mu.
func (l *RedisLimiter) degraded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client != nil && l.unhealthy
}

// markUnhealthy trips the circuit; background goroutine will try to recover.
//
// 2026-07-27 concurrency fix: `wasHealthy` alone did not guarantee a single
// recovery goroutine — every markUnhealthy→recovered→markUnhealthy cycle
// spawned another one, and they never exited while Redis stayed down. The
// `recovering` flag (under l.mu) now admits at most one live prober.
func (l *RedisLimiter) markUnhealthy(err error) {
	slog.Warn("rate-limit Redis error, switching to fail-closed (requests denied until Redis recovers)", "error", err)
	l.mu.Lock()
	l.unhealthy = true
	if l.degradedSince.IsZero() {
		l.degradedSince = time.Now()
	}
	start := !l.recovering
	if start {
		l.recovering = true
	}
	stop := l.recoveryStop
	l.mu.Unlock()

	if start {
		go l.waitForRecovery(stop)
	}
}

// Stop terminates the background Redis recovery prober, if any. Safe to call
// multiple times and from any goroutine. Optional — the limiter is usable for
// the whole process lifetime without it.
func (l *RedisLimiter) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.recoveryStop == nil {
		return
	}
	select {
	case <-l.recoveryStop:
		// already closed
	default:
		close(l.recoveryStop)
	}
}

// waitForRecovery polls Redis until it answers a PING, then clears the
// circuit flag and invalidates the cached script SHAs (the target server may
// have restarted and lost its script cache). It exits on `stop` so a
// permanently dead Redis does not leave the goroutine spinning forever.
func (l *RedisLimiter) waitForRecovery(stop <-chan struct{}) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	defer func() {
		l.mu.Lock()
		l.recovering = false
		l.mu.Unlock()
	}()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := l.client.Ping(ctx).Err()
			cancel()
			if err == nil {
				l.mu.Lock()
				l.unhealthy = false
				// ★ 2026-12-16 P0-1：恢复时必须**清掉** degradedSince ——
				//   否则它在恢复后仍是「进入降级态的时刻」⇒ 上层读到的
				//   降级时长会**持续增长**（误导：实际早已恢复）。
				l.degradedSince = time.Time{}
				l.mu.Unlock()
				// Force a script reload on the next check.
				l.resetScripts()
				slog.Info("rate-limit Redis recovered")
				return
			}
		}
	}
}

// ----------------------------------------------------------------------------
// Public API — mirrors SlidingWindowLimiter
// ----------------------------------------------------------------------------

// degradeRPM is the degradation decision for the RPM gate.
//
// ★ 2026-12-16 P0-1（两态降级）：
//
//	① **Redis 未配置**（client == nil）⇒ 进程内限流器就是既定的部署形态
//	  （单机开发／无 Redis 的轻量部署）⇒ **行为不变**，仍用进程内计数。
//	② **Redis 已配置但不可用** ⇒ **fail-closed**：拒绝本次请求。
//
// ★ 为什么 ② 不退回进程内：进程内计数在 N 副本下把一把 Key 的全局配额
//
//	放大 N 倍 ⇒ 成本保护被稀释成 1/N ⇒ 这正是本轮要修的正确性问题。
//	且 fail-open 的代价**不可逆**（放行的请求已花掉上游成本），
//	fail-closed 的代价**可逆**（Redis 恢复即自动放行）⇒ 取后者。
//
// ★ 拒绝动作本身不携带成因 ⇒ 上层用 DegradationState 接口问「这次拒绝
//
//	是不是降级导致的」⇒ 降级 ⇒ reason=limiter_unavailable；
//	否则 ⇒ 沿用 rpm_limit / tpm_limit。
func (l *RedisLimiter) degradeRPM(keyID int, limit int) bool {
	if !l.redisConfigured() {
		// ① 无 Redis 的既定形态 ⇒ 进程内计数。
		return l.fallback.CheckRPM(keyID, limit)
	}
	// ② Redis 已配置但不可用 ⇒ fail-closed。
	return false
}

// degradeTPM is the degradation decision for the TPM gate. Same two-state
// contract as degradeRPM (see its comment).
func (l *RedisLimiter) degradeTPM(keyID int, estimatedTokens int, limit int) bool {
	if !l.redisConfigured() {
		return l.fallback.CheckTPM(keyID, estimatedTokens, limit)
	}
	return false
}

// DegradationState 是限流器可报告「**后端存储不可用**」的可选能力。
//
// ★ 为什么需要它（2026-12-16 P0-1）：
//
//	fail-closed 把「Redis 挂了」与「Key 超额」变成**同一个拒绝动作**
//	⇒ 若两者共用同一个成因码，运维会去调一把**根本没被限**的 Key 的限额
//	⇒ 这正是 2026-12-16 那笔「限流成因误归因修正」（68ac8e5897）要消除的
//	同一类错误 ⇒ ⇒ 降级拒绝必须能被上层**单独归因**。
type DegradationState interface {
	// Degraded reports whether the limiter is currently failing closed
	// because its backing store became unusable.
	Degraded() bool
}

var _ DegradationState = (*RedisLimiter)(nil)

// Degraded reports whether the limiter is currently in the fail-closed
// state (Redis configured but unusable).
//
// ★ 语义边界：**Redis 未配置**（client == nil）**不是** degraded ——
// 那是既定的部署形态，进程内限流正常工作，不该被报成故障。
func (l *RedisLimiter) Degraded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client != nil && l.unhealthy
}

// DegradedSince reports when the limiter entered the fail-closed state.
// The zero value means "not degraded".
func (l *RedisLimiter) DegradedSince() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.degradedSince
}

// CheckRPM returns true if the request is within the RPM limit.
// Internal callers (IsInternal=true) are always allowed through.
func (l *RedisLimiter) CheckRPM(keyID int, limit int) bool {
	return l.CheckRPMCtx(context.Background(), keyID, limit)
}

func (l *RedisLimiter) CheckRPMCtx(ctx context.Context, keyID int, limit int) bool {
	if limit <= 0 {
		return true
	}
	if !l.isRedisAvailable() {
		return l.degradeRPM(keyID, limit)
	}

	tctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	if err := l.loadScripts(tctx); err != nil {
		l.markUnhealthy(err)
		return l.degradeRPM(keyID, limit)
	}

	rpmSHA, _ := l.shaPair()
	nowMS := strconv.FormatInt(time.Now().UnixMilli(), 10)
	allowed, err := l.evalBool(tctx, rpmSHA, rpmLua,
		[]string{redisKey("rpm", keyID)},
		nowMS, "60000", strconv.Itoa(limit),
	)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || isRedisNetErr(err) {
			l.markUnhealthy(err)
		}
		return l.degradeRPM(keyID, limit)
	}
	return allowed
}

// CheckTPM returns true if the request is within the TPM limit.
func (l *RedisLimiter) CheckTPM(keyID int, estimatedTokens int, limit int) bool {
	if limit <= 0 {
		return true
	}
	if !l.isRedisAvailable() {
		return l.degradeTPM(keyID, estimatedTokens, limit)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if err := l.loadScripts(ctx); err != nil {
		l.markUnhealthy(err)
		return l.degradeTPM(keyID, estimatedTokens, limit)
	}

	_, tpmSHA := l.shaPair()
	nowMS := strconv.FormatInt(time.Now().UnixMilli(), 10)
	allowed, err := l.evalBool(ctx, tpmSHA, tpmLua,
		[]string{redisKey("tpm", keyID)},
		nowMS, "60000", strconv.Itoa(limit), strconv.Itoa(estimatedTokens),
	)
	if err != nil {
		if isRedisNetErr(err) {
			l.markUnhealthy(err)
		}
		return l.degradeTPM(keyID, estimatedTokens, limit)
	}
	return allowed
}

// RPMStatus returns (used, remaining) for a key without modifying state.
// Note: this is a read-only path; it does not record a request.
func (l *RedisLimiter) RPMStatus(keyID int, limit int) (used int, remaining int) {
	if limit <= 0 {
		return 0, -1
	}
	if !l.isRedisAvailable() {
		if !l.redisConfigured() {
			// ① 无 Redis 的既定形态 ⇒ 进程内读数。
			return l.fallback.RPMStatus(keyID, limit)
		}
		// ② Redis 已配置但不可用 ⇒ 最保守读数（不谎报「还有配额」）。
		return limit, 0
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	nowMS := time.Now().UnixMilli()
	cutoff := float64(nowMS - 60000)
	count, err := l.client.ZCount(ctx, redisKey("rpm", keyID),
		strconv.FormatFloat(cutoff, 'f', 0, 64), "+inf").Result()
	if err != nil {
		if !l.redisConfigured() {
			return l.fallback.RPMStatus(keyID, limit)
		}
		return limit, 0
	}
	used = int(count)
	remaining = limit - used
	if remaining < 0 {
		remaining = 0
	}
	return
}

func isRedisNetErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "connection refused") ||
		strings.Contains(s, "EOF") ||
		strings.Contains(s, "i/o timeout") ||
		errors.Is(err, context.DeadlineExceeded)
}
