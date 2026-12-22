package dispatch

import (
	"errors"
	"testing"
	"time"
)

// rate_limit_queue_sim_test.go —— 限流排队轮的**离散事件仿真**（设计 D-1，口径 Q-1..Q-3）。
//
// ★ 仿真先行（★ 先模拟、后接线 ★）：本文件在接线 tryRateLimitQueue /
// onRetryDue 之前就能跑通，因为它驱动的是**生产同一份**决策函数
// planRateLimitQueue 与**真实**的 ThrottleRegistry（注入虚拟时钟 simClock）。
//
// ★ 真实组件、零 sleep：
//   - 虚拟时钟 simClock（throttle_sim_test.go 共用）实现 RetryClock；
//   - ThrottleRegistry.Throttle / HoldUntil / IsThrottled 全部走虚拟时钟；
//   - 事件时间轴只在「尝试 / 429 / 排队到期 / 截止期」之间推进。

// rlqSimEgress is one upstream attempt recorded on the simulated timeline.
type rlqSimEgress struct {
	at     time.Time
	credID int
}

// rlqSimNode is a scripted upstream credential: it returns 429 for the first
// rateLimitFirst attempts, then succeeds.
type rlqSimNode struct {
	credID         int
	cap            int
	rateLimitFirst int
	attempts       int
}

func (n *rlqSimNode) attempt(now time.Time) (ok bool, egress rlqSimEgress) {
	n.attempts++
	egress = rlqSimEgress{at: now, credID: n.credID}
	ok = n.attempts > n.rateLimitFirst
	return ok, egress
}

// rlqSimOutcome builds the rate-limit ForwardOutcome the production mover sees.
func rlqSimOutcome(retryAfter time.Duration) ForwardOutcome {
	return ForwardOutcome{
		Err:        errors.New("upstream 429 too many requests"),
		ErrorKind:  "rate_limit",
		HTTPStatus: 429,
		RetryAfter: retryAfter,
	}
}

func rlqSimConfig() Config {
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0
	cfg.RateLimitThrottleHoldBaseMS = 1000
	cfg.RateLimitThrottleHoldMaxMS = 60000
	cfg.RateLimitQueuePollMS = 5000
	cfg.RateLimitQueueMaxRounds = 24
	return cfg
}

// runRlqSingleNodeSim drives the single-node timeline: each 429 opens the
// real throttle window and parks the request for the planned wait; when the
// wait ends the request re-attempts (same node, throttle window now closed).
func runRlqSingleNodeSim(t *testing.T, cfg Config, node *rlqSimNode, deadline time.Duration, start time.Time) (qr *QueuedRequest, clock *simClock, reg *ThrottleRegistry, egresses []rlqSimEgress, refuseReason string) {
	t.Helper()
	clock = &simClock{now: start}
	reg = NewThrottleRegistry(throttleConfigFrom(cfg), clock, nil)
	qr = NewQueuedRequest("sim-req", "t", "m", nil, nil)
	deadlineAt := time.Time{}
	if deadline > 0 {
		deadlineAt = start.Add(deadline)
	}
	for {
		now := clock.Now()
		if !deadlineAt.IsZero() && !now.Before(deadlineAt) {
			refuseReason = "deadline_exceeded_before_attempt"
			return
		}
		qr.AttemptCount++
		ok, eg := node.attempt(now)
		egresses = append(egresses, eg)
		if ok {
			qr.RateLimitQueuePending = false
			return
		}
		// Upstream 429: open/extend the real shared throttle window.
		reg.Throttle(node.credID, node.cap, 0)
		plan := planRateLimitQueue(qr, rlqSimOutcome(0), cfg, now, reg.HoldUntil(node.credID), deadlineAt)
		if !plan.Park {
			refuseReason = plan.Reason
			return
		}
		qr.RateLimitQueueCount = plan.NextRound
		qr.RateLimitQueuePending = true
		// Jump the virtual clock to the scheduled due time (no real sleep).
		clock.set(plan.RetryAt)
	}
}

// S-1: single node, first attempt 429 → parked (not terminal) → window
// expires → resumed round succeeds.
func TestRateLimitQueueSimSingleNodeParksThenResumes(t *testing.T) {
	cfg := rlqSimConfig()
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	node := &rlqSimNode{credID: 1, cap: 4, rateLimitFirst: 1}
	qr, clock, reg, egresses, reason := runRlqSingleNodeSim(t, cfg, node, time.Duration(cfg.FailoverDeadlineMS)*time.Millisecond, start)

	if reason != "" {
		t.Fatalf("simulation refused to park: reason=%q (want parked and resumed)", reason)
	}
	if qr.RateLimitQueueCount != 1 {
		t.Fatalf("RateLimitQueueCount = %d, want 1", qr.RateLimitQueueCount)
	}
	if qr.RateLimitQueuePending {
		t.Fatal("RateLimitQueuePending must be cleared after the resumed round")
	}
	if len(egresses) != 2 {
		t.Fatalf("egress count = %d, want 2 (first 429 + resumed success)", len(egresses))
	}
	if got := egresses[1].at.Sub(egresses[0].at); got < 5*time.Second {
		t.Fatalf("wait between rounds = %v, want >= poll 5s", got)
	}
	if reg.IsThrottled(node.credID) {
		t.Fatal("throttle window must be closed at the resumed attempt")
	}
	if !clock.Now().Equal(egresses[1].at) {
		t.Fatalf("virtual clock = %v, want resumed attempt time %v", clock.Now(), egresses[1].at)
	}
}

// S-2: a healthy sibling exists → the real candidate prioritisation picks
// the sibling and the request never enters the rate-limit queue.
func TestRateLimitQueueSimHealthySiblingPreferred(t *testing.T) {
	cfg := rlqSimConfig()
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	clock := &simClock{now: start}
	reg := NewThrottleRegistry(throttleConfigFrom(cfg), clock, nil)

	// Attempt A → 429 opens A's window.
	reg.Throttle(1, 4, 0)
	if !reg.IsThrottled(1) {
		t.Fatal("credential 1 must be throttled after 429")
	}
	// Real routing prioritisation: A is throttled, B is healthy ⇒ B first.
	p := &Pipeline{throttle: reg}
	refs := []CredentialRef{cred(1, ModeConcurrency, 4), cred(2, ModeConcurrency, 4)}
	ordered := p.prioritizeThrottleCandidates(refs)
	if len(ordered) != 2 || ordered[0].CredentialID != 2 {
		t.Fatalf("ordered candidates = %+v, want healthy sibling 2 first", ordered)
	}
	nodeB := &rlqSimNode{credID: 2, cap: 4, rateLimitFirst: 0}
	qr := NewQueuedRequest("sim-sibling", "t", "m", nil, nil)
	qr.AttemptCount = 1
	if ok, _ := nodeB.attempt(clock.Now()); !ok {
		t.Fatal("healthy sibling must succeed on the first attempt")
	}
	if qr.RateLimitQueueCount != 0 {
		t.Fatalf("RateLimitQueueCount = %d, want 0 (sibling path skips the queue)", qr.RateLimitQueueCount)
	}
}

// S-3: continuous 429s with the deadline disabled → the ROUND CAP terminates
// the request (bounded loop, no infinite parking).
func TestRateLimitQueueSimRoundCapTerminates(t *testing.T) {
	cfg := rlqSimConfig()
	cfg.RateLimitQueueMaxRounds = 4
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	node := &rlqSimNode{credID: 1, cap: 4, rateLimitFirst: 1 << 20}
	qr, _, _, egresses, reason := runRlqSingleNodeSim(t, cfg, node, 0, start)

	if reason != rateLimitQueueReasonRounds {
		t.Fatalf("refuse reason = %q, want %q", reason, rateLimitQueueReasonRounds)
	}
	if qr.RateLimitQueueCount != 4 {
		t.Fatalf("RateLimitQueueCount = %d, want 4 (round cap)", qr.RateLimitQueueCount)
	}
	if len(egresses) != 5 {
		t.Fatalf("egress count = %d, want 5 (1 initial + 4 queued rounds)", len(egresses))
	}
}

// S-4: continuous 429s with a failover wall-clock budget → parking stops
// before the deadline and the terminal keeps the real rate_limit kind.
func TestRateLimitQueueSimDeadlineBoundsParking(t *testing.T) {
	cfg := rlqSimConfig()
	cfg.FailoverDeadlineMS = 12000
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	node := &rlqSimNode{credID: 1, cap: 4, rateLimitFirst: 1 << 20}
	qr, _, _, egresses, reason := runRlqSingleNodeSim(t, cfg, node, 12*time.Second, start)

	if reason != rateLimitQueueReasonDeadline {
		t.Fatalf("refuse reason = %q, want %q", reason, rateLimitQueueReasonDeadline)
	}
	deadline := start.Add(12 * time.Second)
	for _, eg := range egresses {
		if !eg.at.Before(deadline) {
			t.Fatalf("egress at %v crossed the deadline %v", eg.at, deadline)
		}
	}
	if qr.RateLimitQueueCount != 2 {
		t.Fatalf("RateLimitQueueCount = %d, want 2 (t=0→5s→10s, next wake 15s crosses 12s)", qr.RateLimitQueueCount)
	}
}

// S-5: no upstream egress inside a throttle window (anti thundering herd).
// S-6: multiple requests sharing one node all park (none lost) and are
// drained after the window closes.
func TestRateLimitQueueSimNoEgressInsideWindowAndDrain(t *testing.T) {
	cfg := rlqSimConfig()
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	clock := &simClock{now: start}
	reg := NewThrottleRegistry(throttleConfigFrom(cfg), clock, nil)

	const requests = 6
	qrList := make([]*QueuedRequest, 0, requests)
	dueList := make([]time.Time, 0, requests)
	windowEnd := time.Time{}
	// All requests hit 429 at t0. The shared window opens once (same event).
	for i := 0; i < requests; i++ {
		qr := NewQueuedRequest("sim-burst", "t", "m", nil, nil)
		qr.AttemptCount = 1
		reg.Throttle(1, 8, 0)
		hold := reg.HoldUntil(1)
		if windowEnd.IsZero() {
			windowEnd = hold
		} else if !hold.Equal(windowEnd) {
			// Concurrent evidence inside the same open window must not
			// escalate (event-based window semantics from L462).
			t.Fatalf("concurrent evidence inflated the window: %v vs %v", hold, windowEnd)
		}
		plan := planRateLimitQueue(qr, rlqSimOutcome(0), cfg, clock.Now(), hold, start.Add(120*time.Second))
		if !plan.Park {
			t.Fatalf("request %d refused to park: %q", i, plan.Reason)
		}
		qr.RateLimitQueueCount = plan.NextRound
		qrList = append(qrList, qr)
		dueList = append(dueList, plan.RetryAt)
	}
	// Poll interval (5s) > hold (1s): all requests park to t0+5s.
	for i := range qrList {
		if dueList[i].Before(windowEnd) {
			t.Fatalf("request %d planned to resume at %v, before the window end %v", i, dueList[i], windowEnd)
		}
	}
	// Advance to the due time: the window is closed and all requests drain.
	clock.set(dueList[0])
	if reg.IsThrottled(1) {
		t.Fatal("throttle window must be closed at the resumed time")
	}
	if len(qrList) != requests {
		t.Fatalf("parked requests = %d, want %d (none lost)", len(qrList), requests)
	}
	for _, qr := range qrList {
		if qr.RateLimitQueueCount != 1 {
			t.Fatalf("RateLimitQueueCount = %d, want 1", qr.RateLimitQueueCount)
		}
	}
}
