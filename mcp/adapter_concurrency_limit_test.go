package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrencyLimiterTryAcquire(t *testing.T) {
	l := NewConcurrencyLimiter()

	// limit<=0 不限：永远放行，release 为 no-op。
	rel, ok := l.TryAcquire("any", 0)
	if !ok {
		t.Fatal("limit<=0 must always admit")
	}
	rel()
	rel() // 幂等
	if got := l.InFlight("any"); got != 0 {
		t.Fatalf("InFlight=%d want 0", got)
	}

	// limit=2：占用两个名额后第三个拒绝；release 幂等且释放后可再取。
	r1, ok := l.TryAcquire("a", 2)
	if !ok {
		t.Fatal("first acquire must succeed")
	}
	r2, ok := l.TryAcquire("a", 2)
	if !ok {
		t.Fatal("second acquire must succeed")
	}
	if _, ok := l.TryAcquire("a", 2); ok {
		t.Fatal("third acquire must be rejected at limit 2")
	}
	if got := l.InFlight("a"); got != 2 {
		t.Fatalf("InFlight=%d want 2", got)
	}
	// 其它 key 不受影响。
	rOther, ok := l.TryAcquire("b", 2)
	if !ok {
		t.Fatal("other key must not be blocked")
	}
	rOther()

	r1()
	r1() // 幂等：重复 release 不得多减
	if got := l.InFlight("a"); got != 1 {
		t.Fatalf("InFlight after double release=%d want 1", got)
	}
	r3, ok := l.TryAcquire("a", 2)
	if !ok {
		t.Fatal("acquire after release must succeed")
	}
	r2()
	r3()
	if got := l.InFlight("a"); got != 0 {
		t.Fatalf("InFlight after all release=%d want 0", got)
	}
}

func TestConcurrencyLimiterConcurrentAdmission(t *testing.T) {
	l := NewConcurrencyLimiter()
	const limit = 3
	var held, maxHeld int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, ok := l.TryAcquire("adapter", limit)
			if !ok {
				return
			}
			cur := atomic.AddInt64(&held, 1)
			for {
				old := atomic.LoadInt64(&maxHeld)
				if cur <= old || atomic.CompareAndSwapInt64(&maxHeld, old, cur) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			atomic.AddInt64(&held, -1)
			release()
		}()
	}
	wg.Wait()
	if maxHeld > limit {
		t.Fatalf("max concurrent holders=%d exceeds limit %d", maxHeld, limit)
	}
	if got := l.InFlight("adapter"); got != 0 {
		t.Fatalf("InFlight after run=%d want 0", got)
	}
}

// 适配器 MaxConcurrent=1：在途调用占满时，第二个 tools/call 直接 429
// （-32002 + data.max_concurrent/adapter + Retry-After），且不打到上游；
// 第一个调用完成后名额释放，后续调用恢复可放行。
func TestAdapterMaxConcurrentReturns429(t *testing.T) {
	toolsListOnly := []map[string]any{{"name": "search_memory"}}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var toolCalls int64
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": toolsListOnly}
		case "tools/call":
			atomic.AddInt64(&toolCalls, 1)
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			resp["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(upSrv.Close)

	g, srv := newTestGateway(t, nil, func(cfg *Config) {
		cfg.ClassRateLimits = map[ToolClass]int{ClassRead: 100}
	})
	if err := g.Store().PutAdapter(context.Background(), Adapter{
		Name:          "memora",
		Endpoint:      upSrv.URL,
		Enabled:       true,
		Capability:    "memory",
		Sensitivity:   SensitivityRead,
		MaxConcurrent: 1,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	// 第一个调用占住唯一名额（阻塞在上游直到 release）。
	type callResult struct {
		status int
		body   map[string]any
	}
	firstDone := make(chan callResult, 1)
	go func() {
		status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
			"jsonrpc": "2.0", "id": 101, "method": "tools/call",
			"params": map[string]any{"name": "memora__search_memory", "arguments": map[string]any{}},
		})
		firstDone <- callResult{status: status, body: body}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first call never reached upstream")
	}

	// 第二个调用：并发闸拒绝。
	status, headers, body := rpcCallFull(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 102, "method": "tools/call",
		"params": map[string]any{"name": "memora__search_memory", "arguments": map[string]any{}},
	})
	if status != http.StatusTooManyRequests {
		t.Fatalf("second call status=%d, want 429 (body=%v)", status, body)
	}
	if code := rpcErrorCode(body); code != CodeRateLimited {
		t.Fatalf("error code=%d, want %d", code, CodeRateLimited)
	}
	errObj, _ := body["error"].(map[string]any)
	data, _ := errObj["data"].(map[string]any)
	if data["max_concurrent"] != float64(1) || data["adapter"] != "memora" {
		t.Fatalf("error data=%v, want max_concurrent=1 adapter=memora", data)
	}
	if ms, ok := data["retry_after_ms"].(float64); !ok || ms <= 0 {
		t.Fatalf("retry_after_ms=%v, want positive", data["retry_after_ms"])
	}
	if headers.Get("Retry-After") == "" {
		t.Fatalf("Retry-After header missing (headers=%v)", headers)
	}
	if got := atomic.LoadInt64(&toolCalls); got != 1 {
		t.Fatalf("upstream tools/call count=%d, want 1 (rejected call must not reach upstream)", got)
	}

	// 审计记录并发闸拒绝。
	found := false
	for _, ev := range g.Audit().Query(AuditFilter{Kind: AuditKindRate, Outcome: OutcomeDenied}) {
		if ev.Reason == "adapter_concurrency_limited" && ev.Adapter == "memora" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("audit missing adapter_concurrency_limited denial")
	}

	// 放行第一个调用，确认成功且名额释放后可再次调用。
	close(release)
	select {
	case res := <-firstDone:
		if res.status != http.StatusOK {
			t.Fatalf("first call status=%d, want 200 (body=%v)", res.status, res.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first call did not finish after release")
	}
	status, body = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 103, "method": "tools/call",
		"params": map[string]any{"name": "memora__search_memory", "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Fatalf("call after release status=%d, want 200 (body=%v)", status, body)
	}
}
