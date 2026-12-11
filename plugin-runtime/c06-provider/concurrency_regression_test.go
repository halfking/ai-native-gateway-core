package c06provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ★ 2026-12-12 12h 审计轮修复回归测试。
// ★ 覆盖：D-9 Stop 幂等 / D-12 RoundRobin 并发 / D-13 指针逃逸 /
// ★ D-16 计数失真 / D-17 健康检查生命周期 / D-18 计数器竞态 / D-19 nil 解引用。

// D-9：HealthChecker.Stop() 二次调用不得 panic。
func TestHealthChecker_StopIsIdempotent(t *testing.T) {
	checker := NewHealthChecker([]Upstream{{Name: "a", URL: "http://a"}}, HealthCheckConfig{})

	done := make(chan struct{})
	go func() {
		defer close(done)
		// 三次 Stop：原实现第二次就 panic（close of closed channel）。
		checker.Stop()
		checker.Stop()
		checker.Stop()
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() blocked or panicked")
	}
}

// D-9 + D-10：Stop 之后 Start 立即返回，不得残留 goroutine。
func TestHealthChecker_StartAfterStopReturns(t *testing.T) {
	checker := NewHealthChecker([]Upstream{{Name: "a", URL: "http://a"}}, HealthCheckConfig{IntervalSec: 1})
	checker.Stop()

	done := make(chan struct{})
	go func() {
		defer close(done)
		checker.Start(context.Background())
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Start() did not return after Stop()")
	}
}

// D-12：RoundRobinBalancer 的 Select 与 UpdateUpstreams 并发不得 data race，
// 且不得因切片被换短而越界 panic。
func TestRoundRobinBalancer_ConcurrentSelectAndUpdate(t *testing.T) {
	balancer := NewRoundRobinBalancer([]Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
		{Name: "c", URL: "http://c"},
	})

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// 写者：不断把上游列表换成长度不同的集合。
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			n := 1 + i%4
			set := make([]Upstream, 0, n)
			for j := 0; j < n; j++ {
				set = append(set, Upstream{Name: string(rune('a' + j)), URL: "http://x"})
			}
			if err := balancer.UpdateUpstreams(set); err != nil {
				t.Errorf("UpdateUpstreams: %v", err)
				return
			}
		}
		close(stop)
	}()

	// 读者：并发 Select。
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				sel := balancer.Select()
				if sel != nil && sel.Name == "" {
					t.Errorf("Select returned upstream with empty name")
					return
				}
			}
		}()
	}
	wg.Wait()
}

// D-13：Select 返回的值必须是快照，调用方在锁外改它不能影响 balancer 内部状态。
func TestBalancer_SelectReturnsSnapshot(t *testing.T) {
	balancer := NewRoundRobinBalancer([]Upstream{{Name: "a", URL: "http://a"}})
	sel := balancer.Select()
	if sel == nil {
		t.Fatal("Select returned nil")
	}
	sel.Name = "mutated"
	sel.URL = "http://mutated"

	again := balancer.Select()
	if again.Name == "mutated" || again.URL == "http://mutated" {
		t.Fatal("Select exposed internal slice element; caller mutation leaked into balancer")
	}
}

// D-16：LeastConnBalancer 更新上游列表时必须保留在途计数，
// 否则 ReleaseConnection 会把从未加过的计数器减成负数 ⇒ 流量永久偏到单一上游。
func TestLeastConnBalancer_UpdatePreservesInFlightCounters(t *testing.T) {
	balancer := NewLeastConnBalancer([]Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
	})

	// a 被选中一次（计数 +1）
	if sel := balancer.Select(); sel == nil {
		t.Fatal("Select returned nil")
	}
	first := balancer.Select()
	// 释放一次（计数 -1），此时 a 的净计数取决于选中顺序，这里只关心不出现负数
	balancer.ReleaseConnection(first.Name)

	// 更新上游列表（保留 a、b）⇒ 计数器必须被保留而不是清零
	if err := balancer.UpdateUpstreams([]Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
	}); err != nil {
		t.Fatalf("UpdateUpstreams: %v", err)
	}

	// 在途请求此刻释放 ⇒ 计数器不得变成负数
	balancer.ReleaseConnection("a")
	if got := balancer.loadConnCountLocked("a"); got < 0 {
		t.Fatalf("connection counter went negative (%d) ⇒ traffic would be pinned to one upstream", got)
	}
}

// D-15：不在表里的上游不得触发 nil 解引用。
func TestLeastConnBalancer_SelectWithUnknownName(t *testing.T) {
	balancer := NewLeastConnBalancer([]Upstream{{Name: "a", URL: "http://a"}})
	// 直接把表清空成"没有 a"，模拟外部不一致
	balancer.mu.Lock()
	balancer.conns = map[string]*int64{}
	balancer.mu.Unlock()

	if got := balancer.loadConnCountLocked("a"); got != 0 {
		t.Fatalf("expected 0 for unknown upstream, got %d", got)
	}
}

// D-19：GetMetrics 在 Init 之前不得 panic（config 为 nil）。
func TestPlugin_GetMetricsBeforeInitDoesNotPanic(t *testing.T) {
	p := New()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("GetMetrics panicked before Init: %v", r)
		}
	}()
	m := p.GetMetrics()
	if _, ok := m["total_requests"]; !ok {
		t.Fatal("GetMetrics missing total_requests")
	}
	if _, ok := m["configured_upstreams"]; !ok {
		t.Fatal("GetMetrics missing configured_upstreams")
	}
}

// D-17：热重载后健康检查必须继续跑（不能随 ReloadConfig 的 ctx 取消而停摆）。
func TestPlugin_ReloadConfigKeepsHealthCheckerAlive(t *testing.T) {
	var probes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			probes.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	cfg := func(strategy string) json.RawMessage {
		return json.RawMessage(`{
			"strategy": "` + strategy + `",
			"upstreams": [{"name": "u1", "url": "` + server.URL + `"}],
			"health_check": {"enabled": true, "interval_sec": 1, "timeout_ms": 500, "fail_threshold": 2}
		}`)
	}

	p := New()
	if err := p.Init(context.Background(), cfg("round-robin")); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer p.Shutdown(context.Background())

	// 用一个**会被立刻取消**的 ctx 调 ReloadConfig（模拟"重载请求结束"）。
	reloadCtx, cancelReload := context.WithCancel(context.Background())
	if err := p.ReloadConfig(reloadCtx, cfg("weighted")); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	cancelReload() // 模拟重载请求返回、ctx 取消

	before := probes.Load()
	time.Sleep(2500 * time.Millisecond)
	after := probes.Load()

	if after <= before {
		t.Fatalf("health checker stopped after ReloadConfig ctx was cancelled (probes %d -> %d)", before, after)
	}
}

// D-18：并发 Execute 下计数器必须准确（原子计数，不丢不重）。
func TestPlugin_ConcurrentExecuteCountsExactly(t *testing.T) {
	cfg := json.RawMessage(`{
		"strategy": "round-robin",
		"upstreams": [
			{"name": "a", "url": "http://a"},
			{"name": "b", "url": "http://b"}
		],
		"health_check": {"enabled": false}
	}`)
	p := New()
	if err := p.Init(context.Background(), cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}

	const n = 500
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := &Request{RequestID: "t", ModelID: "m"}
			if _, err := p.Execute(context.Background(), req); err != nil {
				t.Errorf("Execute: %v", err)
			}
		}()
	}
	wg.Wait()

	m := p.GetMetrics()
	if got := m["total_requests"].(uint64); got != n {
		t.Fatalf("total_requests = %d, want %d", got, n)
	}
	if got := m["total_errors"].(uint64); got != 0 {
		t.Fatalf("total_errors = %d, want 0", got)
	}
}
