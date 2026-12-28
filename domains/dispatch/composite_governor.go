package dispatch

import (
	"context"
	"fmt"
	"time"
)

// compositeGovernor enforces BOTH RPM and concurrency limits by chaining
// two independent governors in a specific order:
//
// Order: Concurrent FIRST, then RPM
// 1. Acquire concurrent slot (may wait long time in queue)
// 2. After getting slot, check RPM once, non-blocking (close to actual send time)
// 3. If RPM saturated, release concurrent slot and return error
//
// Rationale for this order:
// - Long waits happen in concurrent queue (does NOT consume RPM tokens)
// - Only check RPM when we have a slot (closer to L742 forwardFunc)
// - If RPM saturated, we release the slot immediately (no resource waste)
// - Prevents burst: queued requests pass RPM check one by one
//
// 2026-12-28 第二轮审计修复：RPM 检查必须是一次非阻塞尝试（rpmTryAcquirer）。
// 旧实现会在持有并发槽期间阻塞等待 RPM（默认 5s，配置 max_queue_wait_ms
// 后最长可达 60s）：既违背「RPM 饱和立即释放槽位」，也会让 Redis 并发
// 租约（默认 TTL 30s）在等待期间过期 ⇒ 后续续租报 ErrLeaseLost 并中止流。
//
// Use case: NVIDIA credentials with "40 RPM + 10 concurrent"
// - Slow requests don't exhaust concurrency slots
// - Stay within RPM quota even after long queue waits
//
// Limitations:
// - Admission is at L742 (before forwardFunc), not at socket write
// - Physical send may lag 50-200ms due to scheduling/HTTP building
// - Guarantee: "admission window ≤ limit", not strict physical send window
type compositeGovernor struct {
	concurrent Governor // Acquire first (may wait)
	rpm        Governor // Check second (non-blocking)
	mode       string
}

// rpmTryAcquirer is the one-shot capability the composite governor uses for
// its RPM leg: a single non-blocking admission attempt returning nil when a
// token was granted, errPaceTimeout when the window is saturated, or a
// wrapped ErrGovernorUnavailable on store faults.
type rpmTryAcquirer interface {
	TryAcquire(ctx context.Context, qr *QueuedRequest) error
}

// compositeRPMFallbackWait bounds the fallback RPM Acquire for custom
// governors without the rpmTryAcquirer fast path so they still cannot hold
// the concurrency slot for long.
const compositeRPMFallbackWait = 100 * time.Millisecond

func newCompositeGovernor(concurrent, rpm Governor) *compositeGovernor {
	return &compositeGovernor{
		concurrent: concurrent,
		rpm:        rpm,
		mode:       ModeRPMAndConcurrent,
	}
}

func (g *compositeGovernor) Mode() string {
	return g.mode
}

func (g *compositeGovernor) Acquire(ctx context.Context, qr *QueuedRequest, giveUp time.Time) error {
	// Step 1: Acquire concurrent slot (may block for long time)
	if err := g.concurrent.Acquire(ctx, qr, giveUp); err != nil {
		return err
	}

	// Step 2: Check RPM once, immediately after getting the slot.
	// Non-blocking on purpose: a saturated RPM window must release the
	// concurrency slot right away (a blocking wait used to hold the slot
	// for up to 5s/giveUp and could outlive the Redis lease TTL).
	var err error
	if try, ok := g.rpm.(rpmTryAcquirer); ok {
		err = try.TryAcquire(ctx, qr)
	} else {
		err = g.rpm.Acquire(ctx, qr, time.Now().Add(compositeRPMFallbackWait))
	}

	if err != nil {
		// RPM saturated: release the concurrent slot we just acquired
		g.concurrent.Release(qr)
		return fmt.Errorf("rpm check failed after acquiring concurrent slot: %w", err)
	}

	// Both satisfied: can proceed to send
	return nil
}

func (g *compositeGovernor) Release(qr *QueuedRequest) {
	// Release in reverse order
	g.concurrent.Release(qr)
	g.rpm.Release(qr) // No-op for rate-based governors
}

// Implement ExtraCallRecorder if rpm governor supports it
func (g *compositeGovernor) RecordExtraCall(qr *QueuedRequest) {
	if rec, ok := g.rpm.(ExtraCallRecorder); ok {
		rec.RecordExtraCall(qr)
	}
}

// Implement DynamicCapper forwarding to concurrent governor
func (g *compositeGovernor) SetDynamicCap(n int) {
	if capper, ok := g.concurrent.(DynamicCapper); ok {
		capper.SetDynamicCap(n)
	}
}

func (g *compositeGovernor) EffectiveCap() int {
	if capper, ok := g.concurrent.(DynamicCapper); ok {
		return capper.EffectiveCap()
	}
	return 0
}

// Implement LeaseRenewer if concurrent governor supports it
func (g *compositeGovernor) RenewInterval() time.Duration {
	if renewer, ok := g.concurrent.(LeaseRenewer); ok {
		return renewer.RenewInterval()
	}
	return 0
}

func (g *compositeGovernor) Renew(ctx context.Context, qr *QueuedRequest) error {
	if renewer, ok := g.concurrent.(LeaseRenewer); ok {
		return renewer.Renew(ctx, qr)
	}
	return nil
}
