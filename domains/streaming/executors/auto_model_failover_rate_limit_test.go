package executors

// auto_model_failover_rate_limit_test.go — auto 模式下**上游 429 限流**的
// 模型级回退钉测（2026-12-28）。
//
// ★ 为什么单独加这条 ★
//
// 已有的 auto_model_failover_test.go 只钉了 **502** 形态（`auto-model-a`
// 全部凭据 502 → 换到 `auto-model-b` 成功）。而生产报障的形态是 **429**：
//
//	「Rate limited by all providers for model 'glm-5.3-flash'. All 3
//	 candidates failed.」provider_code=rate_limit
//
// 两者在 dispatch 流水线里走的是**不同的分支**：
//
//   · 502 → `errorsx.KindUpstreamDown` → PlanAfterFailure 落空 → 换兄弟凭据
//     → 兄弟穷尽 → tryModelChangeOutcome → PlanModelChange → 换模。
//   · 429 → `errorsx.KindRateLimit` → PlanAfterFailure 命中
//     `waitRecoveryRetryableKind`（planner.go:194-201）→ **同凭据重试预算**
//     → 重试预算耗尽后才落空 → 换兄弟 → 兄弟穷尽 → 换模；
//     但同时 `tryRateLimitQueue`（rate_limit_queue.go:148）会**把请求挂起
//     排队**而不是立刻换模。
//
// ⇒ 本测试要回答的是一个**具体的事实问题**：
//
//	「auto 请求在所选模型的所有候选都返回 429 时，最终会不会换到别的模型
//	 并把请求做完？」
//
// 断言按**用户可见契约**写：请求必须成功（不是 429 终态），且备选模型必须
// 真的被调用过。若这条红了，说明「429 全灭 ⇒ 会话中断」在当前实现里**仍然
// 成立**，需要修的是 dispatch 层而不是 handler 层。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// autoRateLimitProvider serves the requested model verbatim so the dispatch
// pipeline can re-resolve candidates for the switched-to model. The fallback
// model gets its own credentials (same reason as autoFailoverProvider: under
// the global-one-round rule, an already-tried credential stays tried across a
// model switch).
type autoRateLimitProvider struct {
	baseURL string
}

func (p *autoRateLimitProvider) Enabled() bool { return true }

func (p *autoRateLimitProvider) ModelKnown(context.Context, string) bool { return true }

func (p *autoRateLimitProvider) GetCandidates(_ context.Context, model, _, _ string) ([]provider.Candidate, *provider.Policy, error) {
	candidates := make([]provider.Candidate, 0, 2)
	base := 1
	if model == "auto-model-b" {
		base = 3
	}
	for i := 0; i < 2; i++ {
		id := base + i
		candidate := overloadTestCandidate(p.baseURL)
		candidate.ProviderID = id
		candidate.CredentialID = id
		candidate.RawModel = model
		candidate.OfferRawModel = model
		candidate.StandardizedName = model
		candidate.APIKey = "key-" + strconv.Itoa(id)
		candidates = append(candidates, candidate)
	}
	return candidates, &provider.Policy{
		TierFallbackMax:    DefaultUpstreamAttemptLimit,
		RetryPerCredential: dispatch.MaxNodeFailures - 1,
	}, nil
}

// autoRateLimitRecommender mirrors the autoroute decider for an auto request.
type autoRateLimitRecommender struct{}

func (autoRateLimitRecommender) RecommendModelAlternatives(_ context.Context, req autoroute.ModelAlternativeRequest) ([]string, error) {
	return append([]string(nil), req.PreferredModels...), nil
}

// TestExecuteDispatchAutoRequestSwitchesModelOnUpstream429 is the regression
// test for the reported symptom in its 429 form: an auto request whose
// selected model is rate-limited on every credential must be carried over to
// the next model instead of terminating the turn with
// "Rate limited by all providers for model 'X'. All N candidates failed."
func TestExecuteDispatchAutoRequestSwitchesModelOnUpstream429(t *testing.T) {
	var (
		mu    sync.Mutex
		calls = map[string]int{}
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		mu.Lock()
		calls[body.Model]++
		mu.Unlock()
		if body.Model == "auto-model-b" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"auto-model-b",` +
				`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
			return
		}
		// The originally selected model is rate-limited on every credential.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`))
	}))
	defer upstream.Close()

	limiter := newLimiterForTest()
	defer limiter.Stop()
	exec := NewExecutor(
		NewRouter(NewStickyCache(), limiter), newCircuitManagerForTest(), limiter,
		pool.NewPoolManager(nil), nil, nil, nil, nil,
	)
	wireDispatchPipelineForTest(t, exec)

	exec.Provider = &autoRateLimitProvider{baseURL: upstream.URL}
	exec.SetDispatchModelRecommender(autoRateLimitRecommender{})

	if !dispatch.IsModelChangeEnabled() {
		t.Fatal("model-level failover must be enabled by default (auto mode resilience)")
	}

	const initialModel = "auto-model-a"
	result, err := exec.Execute(&ExecParams{
		W:                           httptest.NewRecorder(),
		R:                           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:                   []byte(`{"model":"auto-model-a","messages":[{"role":"user","content":"hi"}]}`),
		ClientProtocol:              "openai-completions",
		ClientModel:                 initialModel,
		Model:                       initialModel,
		RequestID:                   "auto-model-failover-429",
		Candidates:                  autoFailoverCandidates(upstream.URL, initialModel),
		Policy:                      &provider.Policy{TierFallbackMax: DefaultUpstreamAttemptLimit, RetryPerCredential: dispatch.MaxNodeFailures - 1},
		DispatchAllowProviderChange: true,
		DispatchAllowModelChange:    true,
		DispatchModelAlternatives:    []string{"auto-model-b"},
		DispatchModelAllowed: func(_ context.Context, model string) bool {
			return model == "auto-model-b"
		},
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
	})
	if err != nil {
		t.Fatalf("auto request must survive an all-429 model by switching models, got error: %v", err)
	}
	if result == nil {
		t.Fatal("expected a result after the model switch")
	}

	mu.Lock()
	defer mu.Unlock()
	if calls["auto-model-b"] == 0 {
		t.Fatalf("the fallback model was never called; calls=%v", calls)
	}
}
