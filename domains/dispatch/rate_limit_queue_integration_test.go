package dispatch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rate_limit_queue_integration_test.go —— 限流排队轮 L2 集成（设计 D-1/D-2，方案 §④）。
//
// ★ 全部零网络/零 DB/零 Redis：fakeDeps + 真实 Pipeline + 真实 HeapRetryScheduler。
// ★ fakeDeps.pipeline() 默认不接 RetryScheduler ⇒ 旧单测的既有语义不变；本文件
// 的用例显式 SetRetryScheduler（生产在 cmd/gateway/main_dispatch_pipeline.go 接线）。

type rlqNoticeCollector struct {
	mu      sync.Mutex
	notices []DispatchNotice
}

func (c *rlqNoticeCollector) add(n DispatchNotice) {
	c.mu.Lock()
	c.notices = append(c.notices, n)
	c.mu.Unlock()
}

func (c *rlqNoticeCollector) snapshot() []DispatchNotice {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]DispatchNotice(nil), c.notices...)
}

// newRLQScheduledPipeline builds a started pipeline with a real retry
// scheduler and short (test-speed) rate-limit queue knobs.
func newRLQScheduledPipeline(t *testing.T, f *fakeDeps, mutate func(*Config)) (*Pipeline, func()) {
	t.Helper()
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0
	cfg.RateLimitThrottleHoldBaseMS = 100
	cfg.RateLimitThrottleHoldMaxMS = 60000
	cfg.RateLimitQueuePollMS = 100
	cfg.RateLimitQueueMaxRounds = 24
	if mutate != nil {
		mutate(&cfg)
	}
	p.Reload(cfg)
	sched := p.NewDefaultRetryScheduler()
	p.SetRetryScheduler(sched)
	p.Start()
	cleanup := func() {
		p.Stop()
		sched.Close()
	}
	return p, cleanup
}

// T-2.1: single node first 429 is no longer terminal — the request parks for
// one rate-limit queue round, resumes on the same node and succeeds.
func TestRateLimitQueueIntegrationSingleNodeResumes(t *testing.T) {
	var calls atomic.Int64
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 4)}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
		if calls.Add(1) == 1 {
			return rateLimitOutcome()
		}
		return ForwardOutcome{}
	}
	p, cleanup := newRLQScheduledPipeline(t, f, nil)
	defer cleanup()

	qr := NewQueuedRequest("rlq-1", "t", "m", context.Background(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.Submit(ctx, qr); err != nil {
		t.Fatalf("request failed instead of parking and resuming: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2 (429 + resumed success)", got)
	}
	if qr.RateLimitQueueCount != 1 {
		t.Fatalf("RateLimitQueueCount = %d, want 1", qr.RateLimitQueueCount)
	}
	if qr.RateLimitQueuePending {
		t.Fatal("RateLimitQueuePending must be cleared after resume")
	}
}

// T-2.2: queued + resumed thinking notices are emitted in order and counted.
func TestRateLimitQueueIntegrationEmitsThinkingNotices(t *testing.T) {
	var calls atomic.Int64
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 4)}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
		if calls.Add(1) == 1 {
			return rateLimitOutcome()
		}
		return ForwardOutcome{}
	}
	p, cleanup := newRLQScheduledPipeline(t, f, nil)
	defer cleanup()

	beforeMetric := counterValue(t, "rate_limit_queue")
	col := &rlqNoticeCollector{}
	qr := NewQueuedRequest("rlq-notice", "t", "m", context.Background(), nil)
	qr.OnDispatchNotice = col.add
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.Submit(ctx, qr); err != nil {
		t.Fatalf("submit: %v", err)
	}
	notices := col.snapshot()
	if len(notices) < 2 {
		t.Fatalf("notices = %+v, want at least [queued, retry]", notices)
	}
	first := notices[0]
	if first.Kind != NoticeKindQueued {
		t.Fatalf("first notice kind = %q, want queued", first.Kind)
	}
	if !strings.Contains(first.Message, "限流") || first.RetryAt.IsZero() || first.WaitHint == "" {
		t.Fatalf("queued notice = %+v, want rate-limit copy with RetryAt/WaitHint", first)
	}
	if first.ErrorKind != "rate_limit" {
		t.Fatalf("queued notice ErrorKind = %q, want rate_limit", first.ErrorKind)
	}
	second := notices[1]
	if second.Kind != NoticeKindRetry || !strings.Contains(second.Message, "限流等待结束") {
		t.Fatalf("second notice = %+v, want retry with resume copy", second)
	}
	if got := counterValue(t, "rate_limit_queue") - beforeMetric; got != 1 {
		t.Fatalf("dispatch_failover_total{kind=rate_limit_queue} delta = %v, want 1", got)
	}
}

// T-2.3: a healthy sibling is preferred; the request never enters the queue.
func TestRateLimitQueueIntegrationHealthySiblingSkipsQueue(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 4), cred(2, ModeConcurrency, 4)},
		},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return rateLimitOutcome()
			}
			return ForwardOutcome{}
		},
	}
	p, cleanup := newRLQScheduledPipeline(t, f, nil)
	defer cleanup()

	qr := NewQueuedRequest("rlq-sibling", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.Submit(ctx, qr); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if qr.RateLimitQueueCount != 0 {
		t.Fatalf("RateLimitQueueCount = %d, want 0 (sibling path)", qr.RateLimitQueueCount)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 calls = %d, want 1", got)
	}
	if got := f.forwardCalls[2]; got != 1 {
		t.Fatalf("cred2 calls = %d, want 1", got)
	}
}

// T-2.4: continuous 429s terminate when the round cap is reached; the final
// contract still carries the rate_limit kind and the exhausted metric.
func TestRateLimitQueueIntegrationRoundCapTerminal(t *testing.T) {
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 4)}},
		forwardCalls: map[int]int{},
		forwardFn: func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
			return rateLimitOutcome()
		},
	}
	p, cleanup := newRLQScheduledPipeline(t, f, func(cfg *Config) {
		cfg.RateLimitQueueMaxRounds = 2
		cfg.FailoverDeadlineMS = 0 // test the round bound in isolation
	})
	defer cleanup()

	beforeExhausted := counterValue(t, "rate_limit_queue_exhausted")
	qr := NewQueuedRequest("rlq-cap", "t", "m", context.Background(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := p.Submit(ctx, qr)
	if err == nil {
		t.Fatal("continuous 429 must terminate with an error after the round cap")
	}
	if got := f.forwardCalls[1]; got != 3 {
		t.Fatalf("upstream calls = %d, want 3 (1 initial + 2 queued rounds)", got)
	}
	if qr.RateLimitQueueCount != 2 {
		t.Fatalf("RateLimitQueueCount = %d, want 2", qr.RateLimitQueueCount)
	}
	if qr.RateLimitQueuePending {
		t.Fatal("RateLimitQueuePending must be false at terminal")
	}
	if got := counterValue(t, "rate_limit_queue_exhausted") - beforeExhausted; got != 1 {
		t.Fatalf("dispatch_failover_total{kind=rate_limit_queue_exhausted} delta = %v, want 1", got)
	}
}

// T-2.5: cancelling while parked releases Submit promptly and stops all
// further upstream attempts.
func TestRateLimitQueueIntegrationCancelWhileParked(t *testing.T) {
	var calls atomic.Int64
	parked := make(chan struct{})
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 4)}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
		calls.Add(1)
		return rateLimitOutcome()
	}
	p, cleanup := newRLQScheduledPipeline(t, f, nil)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	qr := NewQueuedRequest("rlq-cancel", "t", "m", ctx, nil)
	qr.OnDispatchNotice = func(n DispatchNotice) {
		if n.Kind == NoticeKindQueued {
			select {
			case <-parked:
			default:
				close(parked)
			}
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := p.Submit(ctx, qr)
		done <- err
	}()
	select {
	case <-parked:
	case <-time.After(3 * time.Second):
		t.Fatal("request never parked")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("submit err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Submit did not return after cancel")
	}
	// Wait past the scheduled due time: the parked entry must not fire again.
	time.Sleep(250 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls after cancel = %d, want 1", got)
	}
}

// T-2.6: waiting at the throttle gate emits a thinking queued notice.
func TestRateLimitQueueIntegrationThrottleWaitThinkingNotice(t *testing.T) {
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 4)}},
		forwardCalls: map[int]int{},
		forwardFn: func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
			return ForwardOutcome{}
		},
	}
	p, cleanup := newRLQScheduledPipeline(t, f, func(cfg *Config) {
		cfg.RateLimitThrottleHoldBaseMS = 250
	})
	defer cleanup()

	// Open the shared throttle window before the request arrives.
	p.ThrottleRegistry().Throttle(1, 4, 0)
	col := &rlqNoticeCollector{}
	qr := NewQueuedRequest("rlq-throttle", "t", "m", context.Background(), nil)
	qr.OnDispatchNotice = col.add
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := p.Submit(ctx, qr); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("returned after %v, want parked for the ~250ms throttle window", elapsed)
	}
	notices := col.snapshot()
	found := false
	for _, n := range notices {
		if n.Kind == NoticeKindQueued && strings.Contains(n.Message, "限流") && strings.Contains(n.Message, "排队等待") {
			found = true
			if n.ErrorKind != "rate_limit" || n.WaitHint == "" || n.RetryAt.IsZero() {
				t.Fatalf("throttle-wait queued notice = %+v, want rate_limit + WaitHint + RetryAt", n)
			}
		}
	}
	if !found {
		t.Fatalf("no throttle-wait queued notice emitted; notices = %+v", notices)
	}
}

// T-2.8 (rollback switch): with RateLimitQueueEnabled=false the legacy
// immediate-terminal behavior is restored.
func TestRateLimitQueueIntegrationDisabledKeepsLegacyTerminal(t *testing.T) {
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 4)}},
		forwardCalls: map[int]int{},
		forwardFn: func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
			return rateLimitOutcome()
		},
	}
	p, cleanup := newRLQScheduledPipeline(t, f, func(cfg *Config) {
		cfg.RateLimitQueueEnabled = false
	})
	defer cleanup()

	qr := NewQueuedRequest("rlq-off", "t", "m", context.Background(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.Submit(ctx, qr); err == nil {
		t.Fatal("queue disabled: first 429 must fail immediately (legacy behavior)")
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
	if qr.RateLimitQueueCount != 0 {
		t.Fatalf("RateLimitQueueCount = %d, want 0", qr.RateLimitQueueCount)
	}
}
