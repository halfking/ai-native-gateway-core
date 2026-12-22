package executors

// sticky_failback_e2e_test.go —— L461／第 330 轮「路由记忆与回切」轮：
// **节点级回切的端到端证明**（顾问复审指出的缺口：并发腿里那句
// 「恢复后回到原节点」是候选顺序的副产物，不是记忆的副产物）。
//
// 链路（一次失败 ⇒ 一次降级记忆 ⇒ 一次恢复 ⇒ 一次回切）：
//
//	① 会话记忆里钉着节点 A（sticky L1 = session+model → A）
//	② 请求 ①：路由**钉扎** A ⇒ A 先被尝试 ⇒ A 的上游失败
//	③ 兄弟节点 B 接住请求（自动路由到**可用的**节点）
//	④ **绑定仍指向 A**（不迁移）＋ 标记「降级中」（等 A 回来）
//	⑤ A 恢复
//	⑥ 请求 ②：**回到 A** —— 由**记忆**驱动，不是候选顺序
//
// ★ 这条测试为什么有牙 ★：
//
//	· 候选顺序刻意让 B（tier 1）排在 A（tier 2）前面；
//	· 用例里有一条**对照断言**：不带记忆时路由必须先选 B；
//	⇒ 「请求 ② 命中 A」只可能由**会话记忆**解释。
//
// 负控锚点：把 stickyPreserveBinding 改回旧口径（失败就迁移绑定）
//　        ⇒ 请求 ① 之后绑定指向 B ⇒ 请求 ② 命中 B ⇒ 本用例变红。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/nodehealth"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// TestStickySessionFailsBackToOriginalNodeAfterRecovery —— 节点级回切的
// 端到端断言（见文件头注释的链路与「为什么有牙」）。
func TestStickySessionFailsBackToOriginalNodeAfterRecovery(t *testing.T) {
	const (
		tenant  = "tenant-sticky-failback"
		session = "sess-sticky-failback"
		model   = "model-a"
		credA   = 101 // 记忆里的原节点
		credB   = 202 // 兄弟节点（tier 1 ⇒ 没有记忆时它排前面）
	)

	var aCalls, bCalls atomic.Int32
	var aHealthy atomic.Bool

	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aCalls.Add(1)
		if !aHealthy.Load() {
			// 上游不稳定（余额/临时错误同族）：本轮用 503 代表。
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream temporarily unavailable","type":"server_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-a","object":"chat.completion","model":"model-a","choices":[{"index":0,"message":{"role":"assistant","content":"from-a"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upA.Close()

	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-b","object":"chat.completion","model":"model-a","choices":[{"index":0,"message":{"role":"assistant","content":"from-b"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upB.Close()

	sticky := NewStickyCache()
	defer sticky.Close()
	limiter := newLimiterForTest()
	defer limiter.Stop()
	exec := &Executor{
		Router:             NewRouter(sticky, newLimiterForTest()),
		Circuit:            newCircuitManagerForTest(),
		Limiter:            limiter,
		UpstreamTimeout:    5 * time.Second,
		StreamTimeout:      10 * time.Second,
		NodeOutcomeReducer: nodehealth.NewOutcomeReducer(),
	}

	pipeline := dispatch.NewPipeline(dispatch.Deps{
		RouteFunc: exec.dispatchRoute,
		ModelResolveFunc: func(_ context.Context, requested string, _ []string) (string, []string, error) {
			return requested, nil, nil
		},
		ForwardFunc: exec.dispatchForward,
	})
	pipeline.Start()
	defer pipeline.Stop()

	candA := provider.Candidate{
		ProviderID: 11, CredentialID: credA, Tier: 2, BaseURL: upA.URL,
		Protocol: "openai-completions", CatalogCode: "openai",
		RawModel: model, OfferRawModel: model, StandardizedName: model,
		Weight: 100, BillingMode: "token_plan", APIKey: "sk-a",
		Routable: true, LifecycleStatus: "active", AvailabilityState: "ready",
		QuotaState: "ok", CircuitState: "closed",
	}
	candB := provider.Candidate{
		ProviderID: 22, CredentialID: credB, Tier: 1, BaseURL: upB.URL,
		Protocol: "openai-completions", CatalogCode: "openai",
		RawModel: model, OfferRawModel: model, StandardizedName: model,
		Weight: 100, BillingMode: "token_plan", APIKey: "sk-b",
		Routable: true, LifecycleStatus: "active", AvailabilityState: "ready",
		QuotaState: "ok", CircuitState: "closed",
	}

	// ── 对照：没有会话记忆时，路由**必须**先选 tier 1 的兄弟节点 B ──
	planned := exec.Router.PlanCandidatesPinned(
		context.Background(), []provider.Candidate{candA, candB}, nil, nil,
		provider.DefaultPolicy(), nil, tenant, model, "sticky-failback-control",
	)
	if len(planned) == 0 || planned[0].CredentialID != credB {
		t.Fatalf("control: without the session memory the router must prefer the tier-1 sibling, got %+v", planned)
	}

	// ── ① 会话记忆里钉着节点 A ──
	sticky.RecordSuccessMultiLevel(tenant, nil, nil, "", session, model, credA)

	newParams := func(requestID string) *ExecParams {
		return &ExecParams{
			W:           httptest.NewRecorder(),
			R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
			BodyBytes:   []byte(`{"model":"model-a","messages":[{"role":"user","content":"hello"}]}`),
			ClientModel: model,
			Model:       model,
			RequestID:   requestID,
			TenantID:    tenant,
			SessionID:   session,
			Policy:      provider.DefaultPolicy(),
		}
	}

	l1Key, _, _ := buildStickyKeys(tenant, nil, nil, "", session, model)

	// ── ②③ 请求 ①：A 被钉扎优先尝试并失败 ⇒ 兄弟节点 B 接住 ──
	params1 := newParams("sticky-failback-1")
	stickyID := exec.pickStickyCredentialID(params1)
	if stickyID == nil || *stickyID != credA {
		t.Fatalf("the session memory must pin the original node A, got %v", stickyID)
	}
	dctx1 := &dispatchCtx{
		params: params1, candidates: []provider.Candidate{candA, candB},
		byModel:      mapCandidatesByModel([]provider.Candidate{candA, candB}),
		initialModel: model,
		retryPerCred: 0,
		tTotal:       time.Now(),
		stickyCredID: stickyID,
	}
	qr1 := dispatch.NewQueuedRequest("sticky-failback-1", tenant, model, params1.R.Context(), dctx1)
	// 固定同节点重试预算（生产默认 = MaxNodeFailures-1 = 1）⇒ 断言里的调用
	// 次数才是确定值；本用例要证明的是「**哪个节点**服务」，不是重试次数。
	qr1.RetryPerCredential = 0
	// 兄弟节点在**另一个 provider**（11 → 22）⇒ 跨 provider 切换必须显式放行
	//（生产由 auto/allowlist 流量带上 DispatchAllowProviderChange）。
	qr1.AllowProviderChange = true
	if _, err := pipeline.Submit(params1.R.Context(), qr1); err != nil {
		t.Fatalf("request 1 must be served by the sibling node, got error: %v", err)
	}
	if aCalls.Load() != 1 {
		t.Fatalf("the remembered node A must be tried exactly once, calls = %d", aCalls.Load())
	}
	if bCalls.Load() != 1 {
		t.Fatalf("the sibling node B must serve request 1 exactly once, calls = %d", bCalls.Load())
	}

	// ── ④ 绑定仍指向 A（不迁移）＋ 标记降级 ──
	got := sticky.GetMultiLevel(tenant, nil, nil, "", session, model)
	if !got.Found || got.CredentialID != credA {
		t.Fatalf("the session must keep remembering the original node A, got %+v", got)
	}
	degraded, since, kind := sticky.DegradedState(l1Key)
	if !degraded {
		t.Fatal("the remembered node must be marked degraded while it is failing")
	}
	if since.IsZero() {
		t.Fatal("the degraded marker must carry a timestamp")
	}
	if kind == "" {
		t.Fatal("the degraded marker must carry the failure kind")
	}

	// ── ⑤ A 恢复 ──
	aHealthy.Store(true)

	// ── ⑥ 请求 ②：回到 A ──
	params2 := newParams("sticky-failback-2")
	stickyID2 := exec.pickStickyCredentialID(params2)
	if stickyID2 == nil || *stickyID2 != credA {
		t.Fatalf("after the recovery the memory must still pin the original node A, got %v", stickyID2)
	}
	dctx2 := &dispatchCtx{
		params: params2, candidates: []provider.Candidate{candA, candB},
		byModel:      mapCandidatesByModel([]provider.Candidate{candA, candB}),
		initialModel: model,
		retryPerCred: 0,
		tTotal:       time.Now(),
		stickyCredID: stickyID2,
	}
	qr2 := dispatch.NewQueuedRequest("sticky-failback-2", tenant, model, params2.R.Context(), dctx2)
	qr2.RetryPerCredential = 0
	qr2.AllowProviderChange = true
	if _, err := pipeline.Submit(params2.R.Context(), qr2); err != nil {
		t.Fatalf("request 2 must succeed on the recovered original node, got error: %v", err)
	}
	if aCalls.Load() != 2 {
		t.Fatalf("request 2 must be served by the recovered original node A (A calls = %d, B calls = %d)",
			aCalls.Load(), bCalls.Load())
	}
	if bCalls.Load() != 1 {
		t.Fatalf("the sibling must not serve request 2 after the original node recovered (B calls = %d)", bCalls.Load())
	}
	if degraded, _, _ := sticky.DegradedState(l1Key); degraded {
		t.Fatal("the degraded marker must be cleared once the original node serves again")
	}
}
