package dispatch

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// throttle_integration_test.go —— 限速准入闸的**集成层**用例（L2/L3）。
//
// ★ 覆盖的口径（★ 对应测试方案 §L2 / §L3 ★）★：
//   - T-2.1 上游 429 ⇒ 节流窗开启；
//   - T-2.2 有健康兄弟 ⇒ 后续请求**优先走兄弟**（P-5 的前半句）；
//   - T-2.3 没有可用节点 ⇒ **排队等待**（P-5 的后半句）；
//   - T-2.4 自适应并发帽落到**真正执行并发控制**的 governor 上（部件 B）；
//   - T-2.5 节流窗内**不得**再出站（惊群防护）；
//   - T-3.1 大并发腿：并发上限不被突破、请求不丢、goroutine 不泄漏。
//
// ★ 全部零生产写：★ 只用 fakeDeps（★ 无网络／无 DB／无 Redis ★）★。

func rateLimitOutcome() ForwardOutcome {
	return ForwardOutcome{
		Err:        errors.New("upstream 429 too many requests"),
		ErrorKind:  string(errorsx.KindRateLimit),
		HTTPStatus: 429,
	}
}

// T-2.1 + T-2.2：上游 429 后开启节流窗；后续请求优先走健康兄弟。
func TestThrottleIntegrationPrefersHealthySibling(t *testing.T) {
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
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0 // 429 ⇒ 立刻切兄弟，不在同节点上退避重试
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	// 第一个请求：命中 A（429）⇒ 切到 B 成功。
	qr1 := NewQueuedRequest("rl-1", "t", "m", context.Background(), nil)
	qr1.AllowProviderChange = true
	if _, err := p.Submit(context.Background(), qr1); err != nil {
		t.Fatalf("first request failed: %v", err)
	}
	if !p.ThrottleRegistry().IsThrottled(1) {
		t.Fatal("credential 1 must be inside a throttle window after the 429")
	}
	if p.ThrottleRegistry().IsThrottled(2) {
		t.Fatal("credential 2 must not be throttled")
	}

	// 第二个请求：★ A 处于限速窗 ⇒ 直接走 B（A 不应再收到出站）★。
	qr2 := NewQueuedRequest("rl-2", "t", "m", context.Background(), nil)
	qr2.AllowProviderChange = true
	if _, err := p.Submit(context.Background(), qr2); err != nil {
		t.Fatalf("second request failed: %v", err)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("calls to the throttled credential = %d, want 1 (the sibling must be preferred)", got)
	}
	if got := f.forwardCalls[2]; got != 2 {
		t.Fatalf("calls to the healthy sibling = %d, want 2", got)
	}
}

// T-2.3：没有可用节点 ⇒ 排队等待槽位，而不是立刻失败。
func TestThrottleIntegrationQueuesWhenNoSiblingAvailable(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 4)},
		},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		f.mu.Lock()
		calls := f.forwardCalls[c.CredentialID]
		f.mu.Unlock()
		if calls == 1 {
			return rateLimitOutcome()
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0
	cfg.RateLimitThrottleHoldBaseMS = 300 // 节流窗 300ms（等待可测）
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	// 第一个请求：429 ⇒ 窗口开启 ⇒ 无兄弟 ⇒ 终态失败（这是既有 failover 语义）。
	qr1 := NewQueuedRequest("q-1", "t", "m", context.Background(), nil)
	if _, err := p.Submit(context.Background(), qr1); err == nil {
		t.Fatal("the first request should fail: no sibling to switch to")
	}
	if !p.ThrottleRegistry().IsThrottled(1) {
		t.Fatal("credential 1 must be inside a throttle window after the 429")
	}

	// 第二个请求：★ 只有 A 可用 ⇒ 在 A 上排队等窗口结束 ⇒ 成功 ★。
	qr2 := NewQueuedRequest("q-2", "t", "m", context.Background(), nil)
	start := time.Now()
	if _, err := p.Submit(context.Background(), qr2); err != nil {
		t.Fatalf("the queued request failed instead of waiting: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 200*time.Millisecond {
		t.Fatalf("the queued request returned after %v, want it parked for the throttle window (~300ms)", elapsed)
	}
	if got := f.forwardCalls[1]; got != 2 {
		t.Fatalf("calls to credential 1 = %d, want 2", got)
	}
}

// T-2.4：自适应并发帽落到真正执行并发控制的 governor 上。
func TestThrottleIntegrationAdaptiveCapReachesGovernor(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 4)},
		},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		f.mu.Lock()
		calls := f.forwardCalls[c.CredentialID]
		f.mu.Unlock()
		if calls == 1 {
			return rateLimitOutcome()
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr1 := NewQueuedRequest("c-1", "t", "m", context.Background(), nil)
	_, _ = p.Submit(context.Background(), qr1)

	// 一次 429 ⇒ 预算收缩（ceil(4×0.7)=3）。
	if got := p.ThrottleRegistry().EffectiveCap(1, 4); got != 3 {
		t.Fatalf("registry effective cap = %d, want 3", got)
	}

	// ★ 再来一次准入 ⇒ 动态帽必须落到 governor 上 ★。
	qr2 := NewQueuedRequest("c-2", "t", "m", context.Background(), nil)
	_, _ = p.Submit(context.Background(), qr2)

	cf := p.getForwarderIfExists(1)
	if cf == nil {
		t.Fatal("forwarder for credential 1 not found")
	}
	dc, ok := cf.govLocked().(DynamicCapper)
	if !ok {
		t.Fatal("the concurrency governor must implement DynamicCapper")
	}
	if got := dc.EffectiveCap(); got != 3 {
		t.Fatalf("governor effective cap = %d, want 3 (the adaptive budget must reach the governor)", got)
	}
}

// T-2.5（惊群防护）：节流窗内不得再出站。
func TestThrottleIntegrationNoCallsInsideThrottleWindow(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 4)},
		},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		return rateLimitOutcome()
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0
	cfg.RateLimitThrottleHoldBaseMS = 3000 // 长窗 ⇒ 观察窗内零出站
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	// 第一个请求：429 ⇒ 窗口开启。
	qr1 := NewQueuedRequest("h-1", "t", "m", context.Background(), nil)
	_, _ = p.Submit(context.Background(), qr1)
	if !p.ThrottleRegistry().IsThrottled(1) {
		t.Fatal("the throttle window must be open")
	}
	before := f.forwardCalls[1]

	// 再投 20 个请求 ⇒ 它们必须**排队**，而不是各自去打上游。
	for i := 0; i < 20; i++ {
		qr := NewQueuedRequest(fmt.Sprintf("h-burst-%d", i), "t", "m", context.Background(), nil)
		go func(q *QueuedRequest) { _, _ = p.Submit(context.Background(), q) }(qr)
	}
	time.Sleep(300 * time.Millisecond)
	if got := f.forwardCalls[1]; got != before {
		t.Fatalf("calls inside the throttle window = %d, want %d (no thundering herd)", got, before)
	}
}

// T-3.1（大并发腿）：并发上限不被突破、请求不丢、goroutine 不泄漏。
func TestThrottleIntegrationConcurrentBurstRespectsConcurrencyCap(t *testing.T) {
	const (
		cap     = 8
		workers = 200
	)
	var inFlight atomic.Int64
	var maxSeen atomic.Int64
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, cap)},
		},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			cur := inFlight.Add(1)
			for {
				old := maxSeen.Load()
				if cur <= old || maxSeen.CompareAndSwap(old, cur) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			inFlight.Add(-1)
			return ForwardOutcome{}
		},
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	before := runtime.NumGoroutine()

	var wg sync.WaitGroup
	var failures atomic.Int64
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			qr := NewQueuedRequest(fmt.Sprintf("burst-%d", idx), "t", "m", context.Background(), nil)
			if _, err := p.Submit(context.Background(), qr); err != nil {
				failures.Add(1)
			}
		}(i)
	}
	wg.Wait()

	if got := failures.Load(); got != 0 {
		t.Fatalf("failed requests = %d, want 0 (no request may be lost)", got)
	}
	if got := maxSeen.Load(); got > cap {
		t.Fatalf("max concurrent upstream calls = %d, want <= cap %d", got, cap)
	}
	if got := maxSeen.Load(); got == 0 {
		t.Fatal("no upstream call happened")
	}
	// goroutine 不泄漏：等 forwarder 的收尾 goroutine 退出。
	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > before+5 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before+5 {
		t.Fatalf("goroutines = %d, want <= %d (leak)", got, before+5)
	}
}
