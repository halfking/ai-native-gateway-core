package executors_test

// executor_dispatch_retry_budget_config_test.go — 2026-12-22（审计轮 · F1 回归面）。
//
// ★ 被钉住的事实：热配置 llmgw_dispatch_retry_per_credential 在生产**曾经是
//   死配置** —— 执行器在 executeViaDispatch 里把 qr.RetryPerCredential 写死成
//   dispatch.MaxNodeFailures-1，而 planner 的 retryBudgetOf 对「请求级覆盖
//   ≥0」一律优先 ⇒ 管线配置里的值永远读不到。
//
// 修法：执行器不再写死请求级覆盖（留 -1 = 用管线配置），于是
//   - 默认值不变（MaxNodeFailures-1 = 1 次同节点重试 = 每节点 2 次请求）；
//   - 运维改热配置即刻生效（cmd/gateway/main_dispatch.go 的 Reload 同步）。
//
// 本测试用「管线配置 RetryPerCredential=0 ⇒ 失败节点只被请求 1 次」证明
// 配置链路真的通了（修前：写死的 1 ⇒ 该节点会被请求 2 次）。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/identity"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// TestDispatchPipelineRetryBudgetConfigIsHonored 管线配置里的同节点重试预算
// 真的生效：设为 0 时，失败节点只被请求一次（立即切兄弟）。
func TestDispatchPipelineRetryBudgetConfigIsHonored(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		attempt := len(auth)
		mu.Unlock()
		if attempt <= 1 {
			// 第一个候选：上游 503 ⇒ 触发失败分支（可重试的瞬态）。
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"upstream unavailable"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	exec := newProtocolFailoverExecutor(t)
	pipeline := exec.NewDispatchPipeline(nil)
	cfg := dispatch.DefaultConfig()
	cfg.RetryPerCredential = 0 // 热配置口径：不做同节点重试，失败即切兄弟
	pipeline.Reload(cfg)
	pipeline.Start()
	defer pipeline.Stop()
	exec.SetDispatchPipeline(pipeline)

	first := protocolCandidate(server.URL, "openai-completions", "openai", "budget-model", "budget-a", 401, 4001)
	second := protocolCandidate(server.URL, "openai-completions", "openai", "budget-model", "budget-b", 402, 4002)

	rec := httptest.NewRecorder()
	result, err := exec.Execute(&executors.ExecParams{
		W:                           rec,
		R:                           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)),
		BodyBytes:                   []byte(`{"model":"budget-model","messages":[],"stream":true}`),
		Model:                       "budget-model",
		ClientModel:                 "budget-model",
		ClientProtocol:              "openai-completions",
		IsStream:                    true,
		ClientID:                    identity.ClientIdentity{IdentityHash: "dispatch-retry-budget-config"},
		Candidates:                  []provider.Candidate{first, second},
		Policy:                      &provider.Policy{TierFallbackMax: 4},
		DispatchAllowProviderChange: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result == nil {
		t.Fatal("expected a successful failover result")
	}
	mu.Lock()
	got := append([]string(nil), auth...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("upstream Authorization sequence = %v, want exactly 2 calls (one per node)", got)
	}
	if got[0] == got[1] {
		t.Fatalf("upstream Authorization sequence = %v, want the second call on a different node", got)
	}
}
