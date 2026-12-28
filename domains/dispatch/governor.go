package dispatch

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// A Governor paces how fast a credential's forwarder releases requests to the
// upstream. One Governor instance per credential. The forwarder calls Acquire
// before forwarding and Release after completion.
//
// Implementations:
//   - concurrencyGovernor: scalar in-flight hard cap (a plain cap/used
//     counter with CAS increment — there is no per-credential weighting
//     concept here; weighted load balancing lives in the candidate
//     selection layer, see executors/router.go, R73 §2).
//   - rpmGovernor: requests-per-minute token bucket.
//   - tpmGovernor: tokens-per-minute token bucket (Acquire takes the
//     request's estimated prompt tokens).
//
// disabled / unlimited credentials use a no-op governor.
type Governor interface {
	Mode() string
	// Acquire blocks until the request may proceed, or ctx/giveUp fires.
	Acquire(ctx context.Context, qr *QueuedRequest, giveUp time.Time) error
	// Release frees an in-flight slot (no-op for rate-based governors).
	Release(qr *QueuedRequest)
}

// ExtraCallRecorder is the optional Governor capability for metering extra
// upstream calls issued inside one admission. The executor's retry loop can
// fire additional upstream HTTP calls without a fresh Acquire — reqprobe
// param-strip / mode-fallback retries and context-length recovery (R51-F15)
// — so rate-based admission counted one call while up to four hit the
// upstream. Rate governors charge the bucket into bounded debt: the
// in-flight deterministic fix is never paced, but the overshoot makes the
// next admission wait proportionally. Concurrency governors hold their
// in-flight slot for the whole admission and deliberately do not implement
// this capability.
type ExtraCallRecorder interface {
	RecordExtraCall(qr *QueuedRequest)
}

// LeaseRenewer is the optional Governor capability for backends whose
// admission slot is a TTL-bounded lease (redis_enforce). The forwarder
// starts a renewal loop for the duration of one forward attempt so a
// stream longer than the lease TTL does not silently lose its cluster
// slot (R73 §3 #6, wired 2026-10-02 round 31). Renewal failure fails
// closed: the forwarder aborts the attempt rather than keep running on
// a slot the cluster no longer accounts for. Governors with in-process
// accounting (local concurrency / rpm / tpm) deliberately do not
// implement this capability.
type LeaseRenewer interface {
	// RenewInterval is the cadence at which the forwarder should call
	// Renew. Implementations must return a value comfortably below the
	// lease TTL (redis_enforce: TTL/3) so a single failed renewal never
	// spills past expiry.
	RenewInterval() time.Duration
	// Renew extends the lease previously acquired for qr. Must return
	// an error wrapping ErrLeaseLost when the lease has definitively
	// expired or been evicted on the shared store, and an error wrapping
	// ErrGovernorUnavailable for transient faults (store unreachable).
	Renew(ctx context.Context, qr *QueuedRequest) error
}

// DynamicCapper is the optional Governor capability for a runtime-adjustable
// in-flight cap.
//
// ★ 为什么需要它（★ 2026-12-22 · 限速准入闸轮 · 部件 B ★）★：
//
//	★ 上游限流 ⇒ 降低该凭据并发上限 ★ 这条回路在生产主路径上一直是**断的**
//	  （★ 凭据级信号量被 AcquireAllNoCredLayer 刻意跳过 ★）★。
//	★ 本能力让节流闸把「自适应预算」直接喂给**真正执行并发控制的那个对象**
//	  —— ★ concurrencyGovernor ★ —— ★ 而不是再改一个没人消费的信号量 ★。
//
// ★ 语义：★ 只能**下调**（★ SetDynamicCap(n) 里 n >= 生效上限时无操作 ★），
//
//	n <= 0 ⇒ 清除覆盖、回到配置值 ★。
type DynamicCapper interface {
	// SetDynamicCap sets the runtime cap override (n <= 0 clears it).
	SetDynamicCap(n int)
	// EffectiveCap returns the cap currently in force.
	EffectiveCap() int
}

// extraCallMeterFor adapts the optional ExtraCallRecorder capability into the
// per-request meter callback carried on the QueuedRequest. Governors without
// the capability leave the meter nil and the executor skips charging.
func extraCallMeterFor(gov Governor, qr *QueuedRequest) func() {
	rec, ok := gov.(ExtraCallRecorder)
	if !ok {
		return nil
	}
	return func() { rec.RecordExtraCall(qr) }
}

// newGovernor builds the governor for a credential based on its mode/limits.
func newGovernor(ref CredentialRef) Governor {
	switch ref.ConcurrencyMode {
	case ModeRPM:
		if ref.RPMLimit <= 0 {
			return newNoopGovernor()
		}
		return newRPMGovernor(ref.RPMLimit)
	case ModeTPM:
		if ref.TPMLimit <= 0 {
			return newNoopGovernor()
		}
		return newTPMGovernor(ref.TPMLimit)
	case ModeDisabled:
		return newNoopGovernor()
	default: // ModeConcurrency or unset
		if ref.ConcurrencyLimit <= 0 {
			return newNoopGovernor()
		}
		return newConcurrencyGovernor(ref.ConcurrencyLimit)
	}
}

// ── concurrency: scalar cap/used counter ───────────────────────────────────

type concurrencyGovernor struct {
	cap  int64
	used atomic.Int64
	// dyn is the runtime cap override (0 = none). It is lowered by the
	// rate-limit throttle gate's adaptive budget. Only ever LOWERS the
	// effective cap — never raises it.
	dyn  atomic.Int64
	mode string
}

func newConcurrencyGovernor(capacity int) *concurrencyGovernor {
	g := &concurrencyGovernor{cap: int64(capacity), mode: ModeConcurrency}
	return g
}
func (g *concurrencyGovernor) Mode() string { return g.mode }

// EffectiveCap returns the cap currently in force: the configured cap, or
// the runtime override when that is lower.
func (g *concurrencyGovernor) EffectiveCap() int {
	return int(g.effectiveCap())
}

func (g *concurrencyGovernor) effectiveCap() int64 {
	c := g.cap
	if d := g.dyn.Load(); d > 0 && d < c {
		c = d
	}
	return c
}

// SetDynamicCap lowers the runtime cap override. Values >= the configured
// cap are ignored (the override can only lower), and n <= 0 clears it.
func (g *concurrencyGovernor) SetDynamicCap(n int) {
	if n <= 0 {
		g.dyn.Store(0)
		return
	}
	if int64(n) >= g.cap {
		g.dyn.Store(0)
		return
	}
	g.dyn.Store(int64(n))
}

func (g *concurrencyGovernor) Acquire(ctx context.Context, _ *QueuedRequest, giveUp time.Time) error {
	// giveUp.IsZero() means "no pace deadline": wait until a slot frees or
	// ctx cancels. Forwarder uses this when MaxQueueWaitMS=0 so a request
	// already admitted to the Tier-2 queue parks for a concurrency slot
	// instead of instantly pace_timeout → failover (v4 wait-room semantics).
	for {
		limit := g.effectiveCap()
		used := g.used.Load()
		if used < limit && g.used.CompareAndSwap(used, used+1) {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !giveUp.IsZero() && !time.Now().Before(giveUp) {
			return errPaceTimeout
		}
		// Brief sleep; the ctx/giveUp checks bound the wait.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}
func (g *concurrencyGovernor) Release(_ *QueuedRequest) {
	for {
		v := g.used.Load()
		if v <= 0 {
			return
		}
		if g.used.CompareAndSwap(v, v-1) {
			return
		}
	}
}

func waitWithinBudget(now time.Time, wait time.Duration, giveUp time.Time) (time.Duration, bool) {
	// giveUp.IsZero() means "no pace deadline": allow the full sleep.
	// Callers that want zero-wait must pass giveUp=now, not time.Time{}.
	if giveUp.IsZero() {
		if wait <= 0 {
			return 0, false
		}
		return wait, true
	}
	if !now.Before(giveUp) {
		return 0, false
	}
	deadline := time.Until(giveUp)
	if wait > deadline {
		wait = deadline
	}
	if wait <= 0 {
		return 0, false
	}
	return wait, true
}

// ── rpm: requests-per-minute token bucket ──────────────────────────────────

// rpmGovernor replenishes 1 token every (60s / rpm). Burst = rpm (i.e. the
// full per-minute allowance is available instantly, then paced). This matches
// the vendor semantics ("N requests per minute") and smooths bursts across
// the minute rather than firing them all at once after a refill.
type rpmGovernor struct {
	mu       sync.Mutex
	tokens   float64 // available tokens (fractional for smooth refill)
	rpm      int
	last     time.Time
	interval time.Duration // 60s / rpm
}

func newRPMGovernor(rpm int) *rpmGovernor {
	return &rpmGovernor{
		tokens:   float64(rpm),
		rpm:      rpm,
		last:     time.Now(),
		interval: time.Duration(float64(time.Second) * 60.0 / float64(rpm)),
	}
}
func (g *rpmGovernor) Mode() string { return ModeRPM }

// refillLocked replenishes the bucket for elapsed time since the last refill.
// Caller must hold g.mu.
func (g *rpmGovernor) refillLocked(now time.Time) {
	elapsed := now.Sub(g.last)
	refill := float64(elapsed) / float64(g.interval)
	if refill > 0 {
		g.tokens += refill
		if g.tokens > float64(g.rpm) {
			g.tokens = float64(g.rpm) // cap at burst = rpm
		}
		g.last = now
	}
}

func (g *rpmGovernor) Acquire(ctx context.Context, _ *QueuedRequest, giveUp time.Time) error {
	for {
		g.mu.Lock()
		now := time.Now()
		g.refillLocked(now)
		if g.tokens >= 1 {
			g.tokens -= 1
			g.mu.Unlock()
			return nil
		}
		// Need to wait for the next whole token.
		need := 1 - g.tokens
		wait := time.Duration(need * float64(g.interval))
		g.mu.Unlock()

		wait, ok := waitWithinBudget(now, wait, giveUp)
		if !ok {
			return errPaceTimeout
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
			// loop and re-check (token may now be available)
		}

	}
}

// TryAcquire makes a single non-blocking admission attempt (rpmTryAcquirer):
// nil when a token was granted, errPaceTimeout when the bucket is empty.
func (g *rpmGovernor) TryAcquire(ctx context.Context, _ *QueuedRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refillLocked(time.Now())
	if g.tokens < 1 {
		return errPaceTimeout
	}
	g.tokens -= 1
	return nil
}
func (g *rpmGovernor) Release(_ *QueuedRequest) {} // rate-based: nothing to release

// RecordExtraCall charges one extra upstream call into the bucket. Debt is
// allowed down to -rpm: the in-flight deterministic retry (reqprobe /
// context-length recovery) must not be paced, but the overshoot delays the
// following admissions by the refill time it consumed (R51-F15).
func (g *rpmGovernor) RecordExtraCall(_ *QueuedRequest) {
	g.mu.Lock()
	g.tokens = max(g.tokens-1, -float64(g.rpm))
	g.mu.Unlock()
	metricExtraUpstreamCalls.WithLabelValues(ModeRPM).Inc()
}

// ── tpm: tokens-per-minute token bucket ────────────────────────────────────

// tpmGovernor refills tpm/60 tokens per second (cap = tpm). Acquire charges
// the request's EstimatedTokens; when unknown (0), a conservative fixed cost
// (defaultTokenEstimate) is charged so unknown-size requests are still paced.
type tpmGovernor struct {
	mu     sync.Mutex
	tokens float64
	tpm    int
	last   time.Time
	perSec float64
}

const defaultTokenEstimate = 800 // conservative cost when EstimatedTokens unknown

func newTPMGovernor(tpm int) *tpmGovernor {
	return &tpmGovernor{
		tokens: float64(tpm),
		tpm:    tpm,
		last:   time.Now(),
		perSec: float64(tpm) / 60.0,
	}
}
func (g *tpmGovernor) Mode() string { return ModeTPM }
func (g *tpmGovernor) Acquire(ctx context.Context, qr *QueuedRequest, giveUp time.Time) error {
	cost := qr.EstimatedTokens
	if cost <= 0 {
		cost = defaultTokenEstimate
	}
	for {
		g.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(g.last).Seconds()
		if elapsed > 0 {
			g.tokens += elapsed * g.perSec
			if g.tokens > float64(g.tpm) {
				g.tokens = float64(g.tpm)
			}
			g.last = now
		}
		if g.tokens >= float64(cost) {
			g.tokens -= float64(cost)
			g.mu.Unlock()
			return nil
		}
		need := float64(cost) - g.tokens
		wait := time.Duration((need / g.perSec) * float64(time.Second))
		g.mu.Unlock()

		wait, ok := waitWithinBudget(now, wait, giveUp)
		if !ok {
			return errPaceTimeout
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
func (g *tpmGovernor) Release(_ *QueuedRequest) {}

// RecordExtraCall charges the request's token estimate again for an extra
// upstream call (same cost model as Acquire). Debt floor -tpm mirrors the
// rpm semantics: never pace the in-flight fix, always account the overshoot
// (R51-F15).
func (g *tpmGovernor) RecordExtraCall(qr *QueuedRequest) {
	cost := qr.EstimatedTokens
	if cost <= 0 {
		cost = defaultTokenEstimate
	}
	g.mu.Lock()
	g.tokens = max(g.tokens-float64(cost), -float64(g.tpm))
	g.mu.Unlock()
	metricExtraUpstreamCalls.WithLabelValues(ModeTPM).Inc()
}

// ── disabled / unlimited ───────────────────────────────────────────────────

type noopGovernor struct{}

func newNoopGovernor() *noopGovernor                                             { return &noopGovernor{} }
func (g *noopGovernor) Mode() string                                             { return ModeDisabled }
func (g *noopGovernor) Acquire(context.Context, *QueuedRequest, time.Time) error { return nil }
func (g *noopGovernor) Release(*QueuedRequest)                                   {}
