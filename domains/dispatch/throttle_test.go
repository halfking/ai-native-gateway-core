package dispatch

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// throttle_test.go —— 限速准入闸的**单元层**用例（L1）。
//
// ★ 覆盖的口径（★ 对应测试方案 §L1 ★）★：
//   - T-1.1 节流窗的开启与按「事件」升级；
//   - T-1.2 并发限流证据**不得**放大窗口（★ 惊群放大回归 ★）；
//   - T-1.3 自适应预算的收缩与加性恢复；
//   - T-1.4 等待在窗口结束后放行；
//   - T-1.5 等待必须**等到准入截止期**才超时（★ 不得提前放弃 ★）；
//   - T-1.6 客户端断开 ⇒ 立即返回且不留悬挂等待者；
//   - T-1.7 关闭闸门 ⇒ 全链路 no-op；
//   - T-1.8 不限并发（cap<=0）的凭据不被降帽。

// testClock 是虚拟时钟（实现 RetryClock）。
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// advancer 是「可推进的虚拟时钟」接口（testClock 与 barrierClock 都实现）。
type advancer interface{ advance(time.Duration) }

// fakeSleeper 把虚拟时钟推进 d（全程无真实 sleep）。
func fakeSleeper(clock advancer) RetrySleeper {
	return func(ctx context.Context, d time.Duration, wake <-chan struct{}) {
		if d <= 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
			return
		default:
		}
		clock.advance(d)
	}
}

func newTestThrottle(t *testing.T, clock *testClock, cfg ThrottleConfig) *ThrottleRegistry {
	t.Helper()
	return NewThrottleRegistry(cfg, clock, fakeSleeper(clock))
}

// T-1.1：节流窗按「事件」升级，同一事件内只按基准时长延长。
func TestThrottleWindowEscalatesPerIncident(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.HoldBase = time.Second
	cfg.HoldMax = time.Minute
	cfg.ShrinkFactor = 0.5
	reg := newTestThrottle(t, clock, cfg)

	// 事件 1：窗口开到 t0+1s。
	reg.Throttle(1, 4, 0)
	if !reg.IsThrottled(1) {
		t.Fatal("credential must be throttled right after the evidence")
	}
	if got, want := reg.HoldUntil(1), t0.Add(time.Second); !got.Equal(want) {
		t.Fatalf("hold until = %v, want %v", got, want)
	}

	// 同一事件内的第二份证据：只按基准延长，**不**升级。
	clock.advance(100 * time.Millisecond)
	reg.Throttle(1, 4, 0)
	if got, want := reg.HoldUntil(1), t0.Add(1100*time.Millisecond); !got.Equal(want) {
		t.Fatalf("hold until after same-incident evidence = %v, want %v", got, want)
	}
	if got := reg.ConsecutiveHits(1); got != 1 {
		t.Fatalf("consecutive incidents = %d, want 1 (same incident must not count twice)", got)
	}

	// 新事件（窗口已过期）：升级到 2×。
	clock.advance(2 * time.Second)
	reg.Throttle(1, 4, 0)
	if got, want := reg.HoldUntil(1), clock.Now().Add(2*time.Second); !got.Equal(want) {
		t.Fatalf("hold until after a new incident = %v, want %v", got, want)
	}
	if got := reg.ConsecutiveHits(1); got != 2 {
		t.Fatalf("consecutive incidents = %d, want 2", got)
	}
}

// barrierClock 的 Now() 是一个**屏障**：★ 前 n 次调用会一直等，直到 n 个
// 调用者全部到达 ★ —— ★ 用它把「并发证据」交错成**确定性**的 ★。
//
// ★ 为什么需要它（★ 2026-12-22 ★）：★ 没有屏障时，★ 16 个 goroutine 里
//
//	通常只有**一个**能在其它人读之前完成写入 ⇒ ★ 「窗口被放大」这条缺陷
//	在测试里**几乎撞不出来** ⇒ ★ 负控无法证伪 ⇒ ★ 用例就变成了摆设 ★。
type barrierClock struct {
	mu      sync.Mutex
	now     time.Time
	arrived chan struct{}
	release chan struct{}
	n       int
	count   int
}

func newBarrierClock(t0 time.Time, n int) *barrierClock {
	return &barrierClock{
		now:     t0,
		arrived: make(chan struct{}),
		release: make(chan struct{}),
		n:       n,
	}
}

// Now blocks until every caller has arrived AND the test released them.
func (c *barrierClock) Now() time.Time {
	c.mu.Lock()
	c.count++
	if c.count >= c.n {
		close(c.arrived)
	}
	c.mu.Unlock()
	<-c.arrived
	<-c.release
	return c.now
}

// waitArrived blocks until all n callers reached the barrier.
func (c *barrierClock) waitArrived() { <-c.arrived }

// releaseAll lets every parked caller proceed at the same time.
func (c *barrierClock) releaseAll() { close(c.release) }

func (c *barrierClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// T-1.2（惊群放大回归）：并发到达的限流证据属于**同一事件**，
// 窗口不得被指数放大。
func TestThrottleConcurrentEvidenceDoesNotInflateWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	const n = 64
	clock := newBarrierClock(t0, n)
	cfg := DefaultThrottleConfig()
	cfg.HoldBase = time.Second
	cfg.HoldMax = time.Minute
	reg := NewThrottleRegistry(cfg, clock, fakeSleeper(clock))
	// ★ 预先建好 state ★：★ 否则第一个 goroutine 会拿着写锁创建它 ★
	//   ⇒ ★ 其余 goroutine 被挡在读锁上 ★ ⇒ ★ 交错被抹平、负控失效 ★。
	reg.state(1, true)

	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			reg.Throttle(1, 4, 0)
		}()
	}
	clock.waitArrived()
	clock.releaseAll()
	wg.Wait()

	if got, want := reg.HoldUntil(1), t0.Add(time.Second); !got.Equal(want) {
		t.Fatalf("throttle window after %d concurrent evidences = %v, want %v (a burst is ONE incident)", n, got, want)
	}
	if got := reg.ConsecutiveHits(1); got != 1 {
		t.Fatalf("consecutive incidents = %d, want 1", got)
	}
}

// T-1.3：自适应预算收缩 + 加性恢复。
func TestThrottleBudgetShrinksAndRecovers(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.ShrinkFactor = 0.5
	reg := newTestThrottle(t, clock, cfg)

	if got := reg.EffectiveCap(1, 4); got != 4 {
		t.Fatalf("effective cap before any evidence = %d, want 4", got)
	}
	reg.Throttle(1, 4, 0)
	if got := reg.EffectiveCap(1, 4); got != 2 {
		t.Fatalf("effective cap after one evidence = %d, want 2", got)
	}
	reg.NoteSuccess(1, 4)
	if got := reg.EffectiveCap(1, 4); got != 3 {
		t.Fatalf("effective cap after one success = %d, want 3", got)
	}
	reg.NoteSuccess(1, 4)
	if got := reg.EffectiveCap(1, 4); got != 4 {
		t.Fatalf("effective cap after two successes = %d, want 4", got)
	}
	// 恢复不得超过配置值。
	reg.NoteSuccess(1, 4)
	if got := reg.EffectiveCap(1, 4); got != 4 {
		t.Fatalf("effective cap must never exceed the configured cap, got %d", got)
	}
}

// T-1.4：窗口结束后放行。
func TestThrottleWaitReleasesAfterWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.HoldBase = 2 * time.Second
	reg := newTestThrottle(t, clock, cfg)
	reg.Throttle(1, 4, 0)

	if err := reg.Wait(context.Background(), 1, time.Time{}); err != nil {
		t.Fatalf("wait returned %v, want nil", err)
	}
	if got := clock.Now().Sub(t0); got != 2*time.Second {
		t.Fatalf("waited %v, want 2s", got)
	}
	if reg.WaiterCount(1) != 0 {
		t.Fatalf("waiters left = %d, want 0", reg.WaiterCount(1))
	}
}

// T-1.5（★ 顾问复审发现的缺陷的回归 ★）：给了准入截止期后，
// 必须**等到那一刻**才超时，而不是一到截止期就放弃。
func TestThrottleWaitHonoursAdmissionDeadline(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.HoldBase = time.Minute
	cfg.HoldMax = time.Hour
	reg := newTestThrottle(t, clock, cfg)
	reg.Throttle(1, 4, 0)

	deadline := t0.Add(10 * time.Second)
	err := reg.Wait(context.Background(), 1, deadline)
	if !errors.Is(err, ErrThrottleTimeout) {
		t.Fatalf("wait error = %v, want ErrThrottleTimeout", err)
	}
	if got := clock.Now().Sub(t0); got != 10*time.Second {
		t.Fatalf("waited %v, want 10s (the wait must last until the admission deadline)", got)
	}
	if reg.WaiterCount(1) != 0 {
		t.Fatalf("waiters left = %d, want 0", reg.WaiterCount(1))
	}
}

// T-1.6：客户端断开 ⇒ 立即返回且不留悬挂等待者。
func TestThrottleWaitCancelsOnContextDone(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.HoldBase = time.Minute
	reg := newTestThrottle(t, clock, cfg)
	reg.Throttle(1, 4, 0)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := reg.Wait(ctx, 1, time.Time{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("wait error = %v, want context.Canceled", err)
	}
	if reg.WaiterCount(1) != 0 {
		t.Fatalf("waiters left = %d, want 0 (no dangling waiter)", reg.WaiterCount(1))
	}
}

// T-1.7：关闭闸门 ⇒ 全链路 no-op。
func TestThrottleDisabledIsNoop(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.Enabled = false
	reg := newTestThrottle(t, clock, cfg)

	reg.Throttle(1, 4, 0)
	if reg.IsThrottled(1) {
		t.Fatal("disabled gate must not throttle")
	}
	if got := reg.EffectiveCap(1, 4); got != 4 {
		t.Fatalf("effective cap with the gate disabled = %d, want 4", got)
	}
	if err := reg.Wait(context.Background(), 1, time.Time{}); err != nil {
		t.Fatalf("wait with the gate disabled = %v, want nil", err)
	}
}

// T-1.8：不限并发（cap<=0）的凭据不被降帽，但仍受节流窗约束。
func TestThrottleUnlimitedCredentialKeepsCap(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	reg := newTestThrottle(t, clock, DefaultThrottleConfig())

	reg.Throttle(1, 0, 0)
	if got := reg.EffectiveCap(1, 0); got != 0 {
		t.Fatalf("effective cap for an unlimited credential = %d, want 0", got)
	}
	if !reg.IsThrottled(1) {
		t.Fatal("the throttle window must still apply to an unlimited credential")
	}
}

// T-1.9：多个并发等待者在窗口结束后**全部**被唤醒，且不留悬挂项。
func TestThrottleConcurrentWaitersAllReleased(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	clock := &testClock{now: t0}
	cfg := DefaultThrottleConfig()
	cfg.HoldBase = time.Second
	// ★ 这里的 sleeper 必须**真的阻塞** ★：★ fakeSleeper 会立刻推进虚拟时钟
	//   ⇒ 等待者根本不会「挂住」⇒ 观察不到排队状态 ★。
	release := make(chan struct{})
	reg := NewThrottleRegistry(cfg, clock, func(ctx context.Context, _ time.Duration, wake <-chan struct{}) {
		select {
		case <-ctx.Done():
		case <-release:
		case <-wake:
		}
	})
	reg.Throttle(1, 4, 0)

	const n = 32
	errs := make(chan error, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			errs <- reg.Wait(context.Background(), 1, time.Time{})
		}()
	}
	// 等所有等待者都挂上（WaiterCount 到达 n）。
	deadline := time.Now().Add(2 * time.Second)
	for reg.WaiterCount(1) < n && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := reg.WaiterCount(1); got != n {
		close(release)
		wg.Wait()
		t.Fatalf("parked waiters = %d, want %d", got, n)
	}
	// 推进虚拟时钟越过窗口 ⇒ 全部放行。
	clock.advance(2 * time.Second)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("waiter returned %v, want nil", err)
		}
	}
	if got := reg.WaiterCount(1); got != 0 {
		t.Fatalf("waiters left = %d, want 0", got)
	}
}
