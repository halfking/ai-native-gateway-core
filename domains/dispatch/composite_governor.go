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
// 2. After getting slot, check RPM (close to actual send time)
// 3. If RPM saturated, release concurrent slot and return error
//
// Rationale for this order:
// - Long waits happen in concurrent queue (does NOT consume RPM tokens)
// - Only check RPM when we have a slot (closer to L742 forwardFunc)
// - If RPM saturated, we release the slot immediately (no resource waste)
// - Prevents burst: queued requests pass RPM check one by one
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
	rpm        Governor // Check second (non-blocking or short wait)
	mode       string
}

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

	// Step 2: Check RPM immediately after getting slot
	// Use remaining deadline from giveUp
	rpmGiveUp := giveUp
	if rpmGiveUp.IsZero() {
		// No deadline: use short timeout for RPM check
		rpmGiveUp = time.Now().Add(5 * time.Second)
	}

	if err := g.rpm.Acquire(ctx, qr, rpmGiveUp); err != nil {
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
