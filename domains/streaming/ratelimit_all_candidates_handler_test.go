package streaming

// ratelimit_all_candidates_handler_test.go —— auto 模式「全部候选 429」后，
// handler 层**模型级回退**（rate_limit 分支）的边界钉测。
//
// ★为什么需要这一层（既有两条钉测都够不着）：
//
//	· domains/streaming/executors/auto_model_failover_test.go（502 / 上游不可用形态）
//	· domains/streaming/executors/auto_model_failover_rate_limit_test.go（429 形态）
//
//	它们驱动的是 `dispatch.Executor.Execute` —— 换模梯子的**下游**。而
//	handler.go 里 `execErrTyped.LastKind == errorsx.KindRateLimit` 那条分支是
//	**另一条独立实现**：它自己读 logCtx.AutoFallbackModels[0]、自己
//	resolveCandidatesForRequest、自己再调一次 executor。两者不共享代码
//	⇒ 下游绿**不能**推出 handler 层绿。
//
//	这条分支在 2026-12-17（rate_limit 也触发 auto 换模）与 2026-12-18
//	（P0：移除 !dispatchModelAlternativesConsumed 互斥条件）两次修过，
//	见 docs/audit/2026-12-18-rate-limit-fix-bug-analysis.md ⇒ 典型易回归点。
//
// ★本文件钉的正例与反例：
//
//	正例 1（非流式 + 未预热 + auto + 有备选）：
//	      handler 层必须真的去试备选模型 —— 观测点是**第二次 Execute 调用**
//	      且 ClientModel 是备选而不是原模型。
//	现状钉（fallback 成功）：fallback 确实换模成功，但客户端**仍然**收到
//	      503 通用兜底而不是备选模型的响应 —— main 的**已知缺陷**，
//	      详见 TestRateLimitAllCandidates_FallbackSuccessStillReportsExhaustion。
//	反例 A（流式 + 预热 keepalive 关）：isStream=true ⇒ `!isStream` 挡死
//	      ⇒ 不得发生 handler 层换模（这是当前契约，不是缺陷断言）。
//	反例 B（流式 + 预热 keepalive 开）：preStreamPrepared=true ⇒ 不得换模，
//	      且客户端可见状态码是 **200**（响应已提交，不能改状态行）。
//	反例 C（无备选）：AutoFallbackModels 为空 ⇒ 不进换模分支 ⇒ 终态 429。
//	反例 D（非 auto）：IsAutoRequest=false ⇒ 不进换模分支。
//
// ★进入换模分支的**全部**前置条件（读 main 得出；草稿只列了前两条）：
//
//	a) logCtx.IsAutoRequest
//	b) len(logCtx.AutoFallbackModels) > 0
//	c) !isStream
//	d) !preStreamPrepared
//	e) dispatchAllowModelChangeEnabled()（= dispatch.IsModelChangeEnabled()）
//	f) h.autoFallbackModelAllowed(...)（modelPolicy==nil 时恒 true）
//	g) execErr 必须是 *executors.ExecuteError 且 Exhausted=true
//	   （整条 kind 分派链都挂在 handler.go:5755 的这个 if 上）
//	h) 换模分支内部还要 resolveCandidatesForRequest(...) 拿到**非空候选**，
//	   否则只打一条 warn 就落到终态 429（**不会**执行第二次 Execute）
//
// ★为什么 D5 那条旧换模路径不会抢在前面（handler.go:5492）：
//	它的进入条件含 `!dispatchModelAlternativesConsumed`，而该变量的初值
//	（handler.go:4830）= dispatchAllowModelChange = IsAutoRequest && modelChangeEnabled
//	⇒ 对 auto 请求恒为 true ⇒ **D5 永不执行**。2026-12-18 正是为此把
//	rate_limit 分支上的同一个互斥条件摘掉（否则本块永远不执行）。
//
// ★本文件对生产代码的**唯一**改动（handler.go:6133 附近）：
//	rate_limit 换模的那次 Execute 从 h.executor.Execute 改成 h.executeForRequest。
//	生产等价 —— executorOverrideForTest 只由 setExecutorOverrideForTest 写入，
//	而它没有任何非测试调用方 ⇒ 生产恒 nil ⇒ 同一路径；目的是把这次
//	fallback 纳入可注入入口，使这条独立实现可被钉测。line 5528 那个 D5
//	fallback 同样直连 h.executor，但**不在**本次目标路径上 ⇒ 未改动。
//
// ★已知**未覆盖**（本文件不断言，只登记）：
//
//	· dispatch 层的 tryRateLimitQueue 排队分支：Pipeline.tryRateLimitQueue
//	  在 p.retryScheduler == nil 时直接返回 false，而本文件的注入点在其
//	  **上游**（executor 已被 override 短路）⇒ 排队分支根本不会执行。
//	  要钉它必须在 dispatch 层带真实 scheduler 的组合里做。
//	· IQ 表（standard_iq.json）缺 glm-* 导致 RecommendModelAlternatives
//	  恒 ErrNoCandidates：那是 **autoroute 层**的口径，与 handler 层这条
//	  不查 IQ 表的路径互不相干。本文件刻意用「不查 IQ 表」的
//	  AutoFallbackModels 直投，以隔离变量。
//	· 真正的 auto-route 决策（decider 需要 DB/Redis）：本文件直接用
//	  SetAutoDecision 给 logCtx 打 auto 标记（与生产同一入口），并把请求体
//	  的 model 写成**已选中的模型**（= 生产上 auto-route 改写之后的状态），
//	  从而把变量隔离在 handler 的 rate_limit 分支上。

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

// rlFallbackResolver 是 providerResolver 替身：对**任意**模型返回 1 个候选。
//
// ★为什么不能直接复用 causeResolver（no_candidate_cause_test.go）：
//
//	它的 resolverBase.GetCandidatesByModality 返回 nil ⇒ 换模分支里的
//	resolveCandidatesForRequest 会拿到空候选 ⇒ 走 `fbErr != nil || len==0`
//	的 warn 分支 ⇒ **不会**执行第二次 Execute（handler.go:6118-6124）。
//	草稿正是踩了这个坑：正例的「第二次 Execute」从来不可能发生。
type rlFallbackResolver struct {
	mu    sync.Mutex
	asked []string
}

func (r *rlFallbackResolver) Enabled() bool { return true }

func (r *rlFallbackResolver) GetCandidates(_ context.Context, model, _, _ string) ([]provider.Candidate, *provider.Policy, error) {
	return r.candidates(model), nil, nil
}

func (r *rlFallbackResolver) GetCandidatesByModality(_ context.Context, model, _, _, _ string) ([]provider.Candidate, *provider.Policy, error) {
	return r.candidates(model), nil, nil
}

// candidates 返回 1 个候选，并把被问过的模型记下来（供断言用）。
func (r *rlFallbackResolver) candidates(model string) []provider.Candidate {
	r.mu.Lock()
	r.asked = append(r.asked, model)
	r.mu.Unlock()
	return []provider.Candidate{{
		CredentialID:     31,
		ProviderID:       587,
		Protocol:         "openai-completions",
		RawModel:         model,
		StandardizedName: model,
	}}
}

func (r *rlFallbackResolver) ModelKnown(context.Context, string) bool { return true }

func (r *rlFallbackResolver) ModelModalityMismatch(context.Context, string, string, string, string) (*provider.ModalityMismatch, error) {
	return nil, nil
}

// askedModels 返回被问过的模型序列（按问询顺序）。
func (r *rlFallbackResolver) askedModels() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.asked...)
}

// rlExhaustedRateLimit 构造「全候选 429」的 executor 错误。
//
// ★ Exhausted=true 是**必需**的：整条 kind 分派链（content_filter /
//
//	client_bug / request_rejected / rate_limit ...）都挂在
//	`if execErrTyped, ok := execErr.(*executors.ExecuteError); ok &&
//	execErrTyped.Exhausted` 上（handler.go:5755）⇒ Exhausted=false 时
//	根本走不到 rate_limit 分支。
//
// ★ LastKind=KindRateLimit 命中 handler.go:6070 的 rate_limit 分支。
// ★ LastErr 用普通 error 即可：errorsx 包里**没有** New 构造器（只有
//
//	ErrorKind 常量与各类策略函数），ExecuteError.LastErr 的类型就是 error。
func rlExhaustedRateLimit(tried int) *executors.ExecuteError {
	return &executors.ExecuteError{
		LastErr:   errors.New("upstream returned 429 (fixture)"),
		Tried:     tried,
		Exhausted: true,
		LastKind:  errorsx.KindRateLimit,
	}
}

// rlOKResult 构造一次成功执行结果（备选模型回退成功时用）。
//
// ★ResponseBody 必须填：非流式 + IsAutoRequest 时 handler 走
//
//	deferredNonStreamWriter（handler.go:4851），客户端拿到的字节来自
//	deferredWriter.commit(w, result.ResponseBody) ⇒ 不填就是空 200。
func rlOKResult(model string) *executors.ExecuteResult {
	body := []byte(`{"id":"chatcmpl-rl-fixture","object":"chat.completion","model":"` + model +
		`","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	return &executors.ExecuteResult{
		Candidate: provider.Candidate{
			CredentialID:     31,
			ProviderID:       587,
			Protocol:         "openai-completions",
			RawModel:         model,
			StandardizedName: model,
		},
		LatencyMs:    5,
		Response:     &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))},
		ResponseBody: body,
		InboundBody:  body,
	}
}

// rlChosenModel / rlAltModel 是本文件用的模型名。
//
// ★两者都**已经是规范形**：modelname.CanonicalizeClientModel 只做
//
//	「小写 + 去掉最后一个 / 之前的厂商前缀」（modelname/normalize.go:289），
//	而这两个名字既无 "/" 也无大写 ⇒ 规范化是恒等映射 ⇒ 断言可以按字面比。
const (
	rlChosenModel = "glm-5.3-flash"
	rlAltModel    = "deepseek-v4-flash"
)

// rlChatBody 造一个 chat 请求体（stream=true 时带流式字段）。
func rlChatBody(model string, stream bool) string {
	streamField := ""
	if stream {
		streamField = `"stream":true,`
	}
	return `{"model":"` + model + `",` + streamField + `"messages":[{"role":"user","content":"hi"}]}`
}

// ---------------------------------------------------------------------------
// harness
// ---------------------------------------------------------------------------

// rlHarness 把「驱动一次真实 handler 请求」所需的最小面收在一处：
// stub 鉴权 + 审计 sink + 可观测的 executor 替身 + 落库行捕获 + 共享 logCtx。
type rlHarness struct {
	handler *ChatHandler
	// execCalls 按调用顺序记录每次 executeForRequest 收到的 params。
	execCalls []*executors.ExecParams
	// resultFor 按「第几次调用」返回结果；越界后返回最后一次。
	resultFor func(callIndex int, params *executors.ExecParams) (*executors.ExecuteResult, error)
	// logEntries 捕获 requestLogHook 落库行。
	logEntries []*telemetry.RequestLogEntry
	// resolver 记录候选解析问过的模型。
	resolver *rlFallbackResolver

	mu sync.Mutex
	// ★ logCtx / req 由 markAuto 建立、由 run 复用 —— 必须是**同一个** logCtx。
	//
	//	草稿版在这里踩了致命的 harness bug：markAuto 建了一个 logCtx 调
	//	SetAutoDecision 之后**丢弃**，run 又另建了一个传给 serveWithExecutor
	//	⇒ IsAutoRequest 永远 false、AutoFallbackModels 永远空 ⇒ 正例必然失败，
	//	四个反例则因为「压根没进换模分支」而**假绿**。
	logCtx *RequestLogContext
	req    *http.Request
}

// newRLHarness 装配 handler 并注入可控的 executor 替身。
//
// ★环境变量：AUTO_ROUTE_FALLBACK_ENABLED=true —— 这是
//
//	domains/dispatch/gate.go:59-61 里 IsModelChangeEnabled() 的**强制打开**
//	旁路（`modelChangeEnabled.Load() || os.Getenv(...) == "true"`）。
//	设它的原因：换模分支的前置条件 e) 就是这个闸门，而它的另一个来源
//	（平台设置热加载的 atomic 缓存）会被同包的其它测试临时改写
//	（dispatch_gate_test.go / responses_dispatch_policy_test.go）。
//	用 env 旁路把这一项**钉死**，不让本文件依赖测试执行顺序。
func newRLHarness(t *testing.T, resultFor func(callIndex int, params *executors.ExecParams) (*executors.ExecuteResult, error)) *rlHarness {
	t.Helper()
	t.Setenv("AUTO_ROUTE_FALLBACK_ENABLED", "true")

	resolver := &rlFallbackResolver{}
	h := &ChatHandler{
		// h.executor 必填：serveWithExecutor 里 h.executor.IR 被无条件解引用
		//（handler.go:4673）⇒ nil 会 panic。真正的执行由下面的 override 短路。
		executor: &executors.Executor{},
		provider: resolver,
		// h.auditor 必填：零候选分支之前的 defer 里 h.auditor.Emit 是唯一
		// 没有 nil 保护的硬依赖（见 modality_mismatch_behavioural_wiring_test.go
		// 的同款说明）。
		auditor: &audit.LogSink{},
	}
	// 鉴权：stub verifier 返回一个最小 active key（stubKeyVerifier 定义在
	// handoff_confirmation_test.go，同包可直接用）。
	h.setRequestKeyVerifierForTest(&stubKeyVerifier{info: &authentication.KeyInfo{
		ID: 4242, TenantID: "tenant-rl", ApplicationID: 1,
	}})

	hh := &rlHarness{handler: h, resultFor: resultFor, resolver: resolver}
	h.setExecutorOverrideForTest(func(params *executors.ExecParams) (*executors.ExecuteResult, error) {
		hh.mu.Lock()
		idx := len(hh.execCalls)
		hh.execCalls = append(hh.execCalls, params)
		hh.mu.Unlock()
		return hh.resultFor(idx, params)
	})
	h.SetRequestLogHook(func(e *telemetry.RequestLogEntry) {
		hh.mu.Lock()
		hh.logEntries = append(hh.logEntries, e)
		hh.mu.Unlock()
	})
	return hh
}

// markAuto 建请求 + logCtx，并给 logCtx 打上 auto 标记与备选梯子。
//
// ★必须走 SetAutoDecision（生产决策路径的同一入口）：AutoFallbackModels 由
//
//	orderedAutoFallbackModels 规范化去重后才可用，直接写字段会绕过规范化。
//
// ★请求体的 model 写成**已选中的模型**（rlChosenModel）而不是 "auto"：
//
//	生产上 model=auto 在 auto-route 阶段被改写成选中模型后才进到本分支，
//	而 auto-route 的 decider 需要 DB/Redis ⇒ 把请求体写成改写后的状态，
//	既保真又把变量隔离在 handler 的 rate_limit 分支上。
func (hh *rlHarness) markAuto(t *testing.T, requestID string, alts []string) {
	t.Helper()
	hh.newRequest(t, requestID, rlChatBody(rlChosenModel, false))
	hh.logCtx.SetAutoDecision(&autoRouteDecision{
		TaskType:       "chat",
		Confidence:     0.9,
		Profile:        "balanced",
		Classifier:     "heuristic_fixture",
		ChosenModel:    rlChosenModel,
		failoverModels: alts,
	})
	if !hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: SetAutoDecision 必须把请求标记为 auto")
	}
}

// markAutoStream 是 markAuto 的流式变体（请求体带 stream:true）。
func (hh *rlHarness) markAutoStream(t *testing.T, requestID string, alts []string) {
	t.Helper()
	hh.newRequest(t, requestID, rlChatBody(rlChosenModel, true))
	hh.logCtx.SetAutoDecision(&autoRouteDecision{
		TaskType:       "chat",
		Confidence:     0.9,
		Profile:        "balanced",
		Classifier:     "heuristic_fixture",
		ChosenModel:    rlChosenModel,
		failoverModels: alts,
	})
	if !hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: SetAutoDecision 必须把请求标记为 auto")
	}
}

// markNonAuto 建请求 + logCtx，但**不打** auto 标记（反例 D 用）。
func (hh *rlHarness) markNonAuto(t *testing.T, requestID string) {
	t.Helper()
	hh.newRequest(t, requestID, rlChatBody(rlChosenModel, false))
	if hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: 非 auto 请求不得被标记")
	}
}

// newRequest 建请求与 logCtx（二者共用同一个 *http.Request）。
//
// ★必须带 Authorization 头：serveWithExecutor 里的鉴权闸
//
//	（handler.go:2193-2199）在 keyVerifier 开启且取不到 bearer token 时
//	直接回 401 missing_key ⇒ 请求根本走不到 executor。
func (hh *rlHarness) newRequest(t *testing.T, requestID, body string) {
	t.Helper()
	hh.req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	hh.req.Header.Set("Content-Type", "application/json")
	hh.req.Header.Set("Authorization", "Bearer sk-test")
	hh.logCtx = hh.handler.NewRequestLogContext(hh.req, requestID, time.Now())
}

// run 驱动一次真实入口请求，**复用** markAuto/markNonAuto 建好的 logCtx。
func (hh *rlHarness) run(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	if hh.logCtx == nil {
		t.Fatal("precondition: 必须先 markAuto/markNonAuto 再 run（否则 logCtx 不是同一个）")
	}
	rec := httptest.NewRecorder()
	hh.handler.serveWithExecutor(rec, hh.req, hh.logCtx)
	return rec
}

// calls 返回按调用顺序的 ExecParams 快照。
func (hh *rlHarness) calls() []*executors.ExecParams {
	hh.mu.Lock()
	defer hh.mu.Unlock()
	return append([]*executors.ExecParams(nil), hh.execCalls...)
}

// entries 返回落库行快照。
func (hh *rlHarness) entries() []*telemetry.RequestLogEntry {
	hh.mu.Lock()
	defer hh.mu.Unlock()
	return append([]*telemetry.RequestLogEntry(nil), hh.logEntries...)
}

// rlSetPreStreamKeepalive 决定「预热 keepalive」这条流式支路开不开。
//
// ★为什么要控制它：反例 A 要隔离的变量是 `!isStream`，反例 B 要隔离的是
//
//	`!preStreamPrepared`。而 preStreamPrepared 只在 isStream 为真时才可能被
//	置起（handler.go:4286 与 4694 两处置起点都在 `if isStream` 之内）
//	⇒ 要单独观察 preStreamPrepared，就必须把 keepalive 关掉/打开来切换。
//
// ★开关来源：LLM_GATEWAY_ENABLE_PRE_STREAM_KEEPALIVE（stream_runtime.go:39）。
//
//	同时把 streamConfigStore 置 nil：store 分支下
//	`enablePreStreamKeepalive = cfg.EnablePreStreamKeepalive || envKeepaliveEnabled`
//	⇒ 若别的测试留下了 store，关 env 不一定关得掉 ⇒ 显式清掉更稳。
func rlSetPreStreamKeepalive(t *testing.T, enabled bool) {
	t.Helper()
	previous := streamConfigStore.Load()
	streamConfigStore.Store(nil)
	t.Cleanup(func() { streamConfigStore.Store(previous) })
	if enabled {
		t.Setenv("LLM_GATEWAY_ENABLE_PRE_STREAM_KEEPALIVE", "true")
		return
	}
	t.Setenv("LLM_GATEWAY_ENABLE_PRE_STREAM_KEEPALIVE", "false")
}

// ---------------------------------------------------------------------------
// 正例
// ---------------------------------------------------------------------------

// TestRateLimitAllCandidates_HandlerSwitchesModel 是**正例 1**：
// 非流式 + 未预热 + auto + 有备选 ⇒ handler 层必须真的去试备选模型。
//
// ★观测点不是响应码（fallback 成功后 handler 会把 execErr 置 nil 继续走），
//
//	而是**第二次 Execute 调用的模型**：它必须是备选，而不是原模型。
//	这正是 handler 层这条**独立实现**（自己读 AutoFallbackModels[0]、
//	自己 resolveCandidatesForRequest、自己再调一次 executor）与 dispatch
//	层那条换模梯子的分界线。
func TestRateLimitAllCandidates_HandlerSwitchesModel(t *testing.T) {
	hh := newRLHarness(t, func(callIndex int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		if callIndex == 0 {
			return nil, rlExhaustedRateLimit(3)
		}
		return rlOKResult(rlAltModel), nil
	})
	hh.markAuto(t, "req-rl-positive", []string{rlAltModel})

	// ★前提自检：备选梯子必须真的进了 logCtx，否则「第二次调用」无从谈起。
	wantAlt := hh.logCtx.AutoFallbackModels[0]
	if wantAlt != rlAltModel {
		t.Fatalf("precondition: AutoFallbackModels[0] = %q, want %q（规范化后应保持原样）", wantAlt, rlAltModel)
	}

	rec := hh.run(t)

	calls := hh.calls()
	if len(calls) < 2 {
		t.Fatalf("handler 层未发生换模重试：execCalls=%d（want >=2）\nbody: %s",
			len(calls), rec.Body.String())
	}
	if got := calls[1].ClientModel; got != rlAltModel {
		t.Errorf("第二次调用的 ClientModel = %q, want %q（必须换到备选）", got, rlAltModel)
	}
	if got := calls[1].OutboundModel; got != rlAltModel {
		t.Errorf("第二次调用的 OutboundModel = %q, want %q", got, rlAltModel)
	}
	// 第一次调用仍应是原模型（换的是**模型**，不是把原模型重试一遍）。
	if got := calls[0].ClientModel; got != rlChosenModel {
		t.Errorf("第一次调用的 ClientModel = %q, want %q", got, rlChosenModel)
	}
	// 换模分支内部必须为**备选模型**重新解析过候选（否则不会执行第二次）。
	if !rlContainsModel(hh.resolver.askedModels(), rlAltModel) {
		t.Errorf("备选模型必须被重新解析候选：asked=%v", hh.resolver.askedModels())
	}
}

// TestRateLimitAllCandidates_FallbackSuccessStillReportsExhaustion 钉**当前实现**
// 的一个**已知缺陷**（characterization —— 断言的是**现状**，不是契约）。
//
// ★缺陷本体（2026-12-29 本轮实测发现，main 未修）：
//
//	fallback 成功 ⇒ handler 在 handler.go:6194 把 execErr 置 nil，按注释意图
//	（"切换成功：替换 result 和 execErr，跳过错误处理"）应当让客户端拿到
//	**备选模型的正常响应**。但**通用兜底**（"No available provider for
//	model ..."）挂在 handler.go:5755 那个
//	`if execErrTyped, ok := execErr.(*executors.ExecuteError); ok &&
//	 execErrTyped.Exhausted` **块内**（从 6309 起）—— 该块是在 execErr 还
//	**没被置 nil** 的时候进入的，块内的条件**不会重新求值**
//	⇒ fallback 成功后仍然会走到通用兜底 ⇒ 客户端收到 503
//	"No available provider for model '<备选>'"，备选模型的成功结果被丢弃。
//
//	实测线上的字节（本用例观测到的）：
//	  HTTP 503 / code=model_not_found / kind=rate_limit /
//	  message="No available provider for model 'deepseek-v4-flash'. All 3 candidates failed."
//	  ⇒ 注意它**不是** 429 那句 "Rate limited by all providers ..."，
//	    也不是备选模型的正常响应 ⇒ 两条都不是 2026-12-17 想要的。
//
// ★修它的人需要做什么（不在本文件的改动范围内 —— 本轮只落测试）：
//
//	给通用兜底加 `execErr == nil` 守卫，或把兜底移出 5755 那个块。
//	⇒ 届时本用例会红（期望 200 + 备选模型响应，实际 503）—— 那正是修好的
//	   信号，请把断言翻成期望值并删掉本段说明。
//
// ★本用例仍然钉住**换模本身**：第二次 Execute 必须发生且用的是备选模型
//
//	（这一条是契约，见 TestRateLimitAllCandidates_HandlerSwitchesModel）。
func TestRateLimitAllCandidates_FallbackSuccessStillReportsExhaustion(t *testing.T) {
	hh := newRLHarness(t, func(callIndex int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		if callIndex == 0 {
			return nil, rlExhaustedRateLimit(3)
		}
		return rlOKResult(rlAltModel), nil
	})
	hh.markAuto(t, "req-rl-fallback-ok", []string{rlAltModel})

	rec := hh.run(t)

	// 契约部分：换模确实发生了（第二次 Execute 用的是备选模型）。
	calls := hh.calls()
	if len(calls) < 2 {
		t.Fatalf("precondition: 必须发生第二次 Execute（fallback），execCalls=%d", len(calls))
	}
	if got := calls[1].ClientModel; got != rlAltModel {
		t.Errorf("第二次调用的 ClientModel = %q, want %q", got, rlAltModel)
	}

	// 现状部分（★已知缺陷，见本用例的注释）：通用兜底仍然生效 ⇒ 503。
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("现状：status = %d, want 503（通用兜底仍然生效 —— 若这里变成 200/其它，"+
			"说明缺陷已修，请把断言翻成期望值并删掉本用例的缺陷说明）\nbody: %s",
			rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "No available provider for model") {
		t.Errorf("现状：响应体应是通用兜底文案：%s", rec.Body.String())
	}
}

// ---------------------------------------------------------------------------
// 反例
// ---------------------------------------------------------------------------

// rlAssertNoModelSwitch 断言「一次换模都没有发生」。
//
// ★为什么**不断言** len(calls) == 1：流式请求走的是内建保守档的**目标重试
//
//	循环**（handler.go:4791-4806 —— 非流式零重试、流式用
//	TransientChatRetryPolicy），一个 429 会先被重试若干次（实测 1+2 次、
//	每次退避 ≥5s，handler.go:5237 的 5s 下限）⇒ **调用次数不是换模的观测点**。
//	真正的观测点是「**有没有哪一次调用用了备选模型**」。
//	（非流式用例仍然断言恰好 1 次 —— 那条路径按设计是零重试。）
func rlAssertNoModelSwitch(t *testing.T, calls []*executors.ExecParams) {
	t.Helper()
	if len(calls) == 0 {
		t.Fatal("没有任何 Execute 调用：请求根本没走到 executor（断言前提不成立）")
	}
	for i, c := range calls {
		if c.ClientModel != rlChosenModel {
			t.Errorf("第 %d 次调用换了模型：ClientModel = %q, want %q（不得发生 handler 层换模）",
				i+1, c.ClientModel, rlChosenModel)
		}
	}
}

// TestRateLimitAllCandidates_StreamDoesNotSwitch 是**反例 A**：
// isStream=true 时 `!isStream` 挡死 handler 层换模。
//
// ★本反例**只**隔离 `!isStream` 这一条：预热 keepalive 被显式关掉
//
//	（rlSetPreStreamKeepalive(false)）⇒ preStreamPrepared 保持 false
//	⇒ 唯一挡住换模的就是 `!isStream`。
//
// ★这是对**当前契约**的钉住，不是「流式不支持回退」的价值判断：
//
//	handler.go:6101 显式写了 `!isStream && !preStreamPrepared`。若将来有人
//	放开流式，这条会红 ⇒ 逼着改动者同步更新本注释与边界声明。
func TestRateLimitAllCandidates_StreamDoesNotSwitch(t *testing.T) {
	rlSetPreStreamKeepalive(t, false)

	hh := newRLHarness(t, func(_ int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		return nil, rlExhaustedRateLimit(3)
	})
	hh.markAutoStream(t, "req-rl-stream", []string{rlAltModel})

	// ★前提自检：auto 前提成立（否则「没换模」是假绿）。
	if !hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: 反例 A 必须是 auto 请求（否则断言前提不成立）")
	}
	if len(hh.logCtx.AutoFallbackModels) == 0 {
		t.Fatal("precondition: 反例 A 必须带备选梯子")
	}

	rec := hh.run(t)

	calls := hh.calls()
	rlAssertNoModelSwitch(t, calls)
	// 未预热 ⇒ 客户端可见 429 + Retry-After（handler 层契约里明确的两项）。
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429\nbody: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 必须带 Retry-After 头")
	}
}

// TestRateLimitAllCandidates_PreStreamPreparedDoesNotSwitch 是**反例 B**：
// preStreamPrepared=true（预热 keepalive 已提交 200）⇒ 不得换模，
// 且客户端可见状态码是 **200** 而不是 429（状态行已经提交，改不了）。
//
// ★本反例钉的是「**已预热**这一形态的客户端可见口径」：
//
//	200 + 错误走流内 SSE 信封（code=rate_limit）+ 不换模。
//
// ★★它**没有**（也不可能）单独钉住条件里的 `!preStreamPrepared` 这一项：
//
//	preStreamPrepared 只在流式路径被置起（handler.go:4289 与 4698 两处置起点
//	都在 `if isStream` 之内）⇒ preStreamPrepared=true ⇒ isStream=true
//	⇒ 条件 `!isStream && !preStreamPrepared` 里，`!isStream` 总是先拦住
//	⇒ 把 `!preStreamPrepared` 删掉，本反例**仍然绿**（实测：删掉后仍 PASS）。
//	⇒ 那一项由 TestRateLimitAllCandidates_FallbackConditionKeepsPreStreamGuard
//	   这个**形状门**钉住。此处只登记这个**口径边界**，不断言它。
func TestRateLimitAllCandidates_PreStreamPreparedDoesNotSwitch(t *testing.T) {
	rlSetPreStreamKeepalive(t, true)

	hh := newRLHarness(t, func(_ int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		return nil, rlExhaustedRateLimit(3)
	})
	hh.markAutoStream(t, "req-rl-prestream", []string{rlAltModel})

	// ★前提自检：auto 前提成立（否则「没换模」是假绿）。
	if !hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: 反例 B 必须是 auto 请求（否则断言前提不成立）")
	}
	if len(hh.logCtx.AutoFallbackModels) == 0 {
		t.Fatal("precondition: 反例 B 必须带备选梯子")
	}

	rec := hh.run(t)

	calls := hh.calls()
	rlAssertNoModelSwitch(t, calls)
	// ★已预热 ⇒ 客户端看到的是**已经提交过的 200**，错误只能走流内信封。
	if rec.Code != http.StatusOK {
		t.Errorf("已预热时 status = %d, want 200（响应已提交，状态行不可改）\nbody: %s",
			rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"code":"rate_limit"`) {
		t.Errorf("已预热时错误应走流内信封且带 rate_limit 码：%s", rec.Body.String())
	}
}

// TestRateLimitAllCandidates_NoAlternativesStaysTerminal 是**反例 C**：
// 无备选 ⇒ 不进入换模分支，直接终态 429。
//
// ★注意本反例**仍是 auto 请求**（IsAutoRequest=true）⇒ 与反例 D 的
//
//	「非 auto」形成对照 ⇒ 两条反例各自只关掉**一个**变量。
func TestRateLimitAllCandidates_NoAlternativesStaysTerminal(t *testing.T) {
	hh := newRLHarness(t, func(_ int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		return nil, rlExhaustedRateLimit(3)
	})
	// 备选梯子为空 ⇒ AutoFallbackModels 空 ⇒ 换模条件 len()>0 不成立。
	hh.markAuto(t, "req-rl-noalt", nil)

	if !hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: 反例 C 必须是 auto 请求（否则断言前提不成立）")
	}
	if len(hh.logCtx.AutoFallbackModels) != 0 {
		t.Fatalf("precondition: 反例 C 的备选梯子必须为空，实际 %v", hh.logCtx.AutoFallbackModels)
	}

	rec := hh.run(t)

	calls := hh.calls()
	if len(calls) != 1 {
		t.Fatalf("无备选时不应换模：execCalls=%d（want 1）", len(calls))
	}
	if got := calls[0].ClientModel; got != rlChosenModel {
		t.Errorf("唯一一次调用的 ClientModel = %q, want %q（不得换模）", got, rlChosenModel)
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429\nbody: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 必须带 Retry-After 头")
	}
}

// TestRateLimitAllCandidates_NonAutoStaysTerminal 是**反例 D**：
// 非 auto 请求即使带备选梯子也不得换模（换模是 auto 专属语义）。
//
// ★与反例 C 的分工（这一条是本用例存在的理由）：
//
//	反例 C 关掉的是「备选梯子」（IsAutoRequest 仍为 true）；
//	本反例关掉的是「IsAutoRequest」（**备选梯子非空**）。
//	⇒ 两者合起来把换模分支的前两条前提**分别**钉住。
//	★因此本用例**直接写** logCtx.AutoFallbackModels（不走 SetAutoDecision）：
//	否则非 auto 请求会同时缺 IsAutoRequest **和**备选梯子 ⇒ 与反例 C 混同
//	⇒ 钉不住 IsAutoRequest 这一条。
//	（直接写字段绕开了 orderedAutoFallbackModels 的规范化，但本用例只关心
//	「非 auto + 有备选」这个形态能不能触发换模，不关心规范化的细节。）
func TestRateLimitAllCandidates_NonAutoStaysTerminal(t *testing.T) {
	hh := newRLHarness(t, func(_ int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		return nil, rlExhaustedRateLimit(3)
	})
	hh.markNonAuto(t, "req-rl-nonauto")
	// ★与反例 C 相反的一端：备选梯子**非空**，只有 IsAutoRequest=false。
	hh.logCtx.AutoFallbackModels = []string{rlAltModel}

	// ★前提自检：非 auto 前提成立（否则断言是假绿）。
	if hh.logCtx.IsAutoRequest {
		t.Fatal("precondition: 非 auto 请求不得被标记")
	}
	if len(hh.logCtx.AutoFallbackModels) != 1 {
		t.Fatalf("precondition: 反例 D 必须带非空备选梯子（否则与反例 C 混同），实际 %v",
			hh.logCtx.AutoFallbackModels)
	}

	rec := hh.run(t)

	calls := hh.calls()
	if len(calls) != 1 {
		t.Fatalf("非 auto 不应换模：execCalls=%d（want 1）\ncalls=%v", len(calls), rlCallModels(calls))
	}
	if got := calls[0].ClientModel; got != rlChosenModel {
		t.Errorf("唯一一次调用的 ClientModel = %q, want %q（不得换模）", got, rlChosenModel)
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429\nbody: %s", rec.Code, rec.Body.String())
	}
}

// TestRateLimitAllCandidates_FallbackConditionKeepsPreStreamGuard 是**形状门**：
// 钉住 rate_limit 换模分支的进入条件里**必须**保留 `!preStreamPrepared`。
//
// ★为什么需要这个形状门（行为层钉不到，2026-12-29 实测）：
//
//	preStreamPrepared 只在流式路径被置起（handler.go:4289 与 4698 两处置起点
//	都在 `if isStream` 之内）⇒ preStreamPrepared=true ⇒ isStream=true
//	⇒ 条件 `!isStream && !preStreamPrepared` 中，`!isStream` **总是**先拦住
//	⇒ 把 `!preStreamPrepared` 从条件里删掉，行为层**全部用例仍然绿**
//	  （实测变异：删掉后反例 B 仍 PASS —— 变异未被行为层抓住）。
//	⇒ 这一项只能用形状门钉住：条件里少了它 ⇒ 本用例红。
//
// ★这不是「文本守卫万能」的辩护：行为层能钉的部分由
//
//	TestRateLimitAllCandidates_HandlerSwitchesModel 与反例 A/C/D 承担
//	（它们的变异测试全部 RED，见本文件的交付说明）；本用例只负责那条
//	**行为上不可达**的子条件。
func TestRateLimitAllCandidates_FallbackConditionKeepsPreStreamGuard(t *testing.T) {
	src, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatalf("read handler.go: %v", err)
	}
	text := string(src)
	idx := strings.Index(text, "if execErrTyped.LastKind == errorsx.KindRateLimit {")
	if idx < 0 {
		t.Fatal("handler.go 必须保留 rate_limit 的 kind 分派分支")
	}
	const want = "!isStream && !preStreamPrepared"
	if !strings.Contains(text[idx:], want) {
		t.Fatalf("rate_limit 换模条件里必须保留 %q —— 该子条件在行为层不可单独观察"+
			"（preStreamPrepared 只在流式被置起 ⇒ !isStream 总是先拦住）⇒ 只能靠形状门钉住",
			want)
	}
}

// rlCallModels 把调用序列投影成模型名列表（给失败信息用）。
func rlCallModels(calls []*executors.ExecParams) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.ClientModel)
	}
	return out
}

// TestRateLimitAllCandidates_PreStreamPreparedGuard 单独钉
// `clientStatusForPrewarmed` 的口径：已预热 ⇒ 客户端状态码 200（流已开始，
// 不能改状态行），失败只体现在流内。
//
// ★这是**纯函数口径**钉测，不走 handler 全链：preStreamPrepared 由 handler
// 内部在首字节写出时置起，从外部无法单独注入；用全链伪造会同时改动
// isStream ⇒ 变量不隔离 ⇒ 断言失真。故此处只钉映射函数本身
// （真实链路的对应形态见反例 B）。
func TestRateLimitAllCandidates_PreStreamPreparedGuard(t *testing.T) {
	if got := clientStatusForPrewarmed(false, http.StatusTooManyRequests); got != http.StatusTooManyRequests {
		t.Errorf("未预热：clientStatus = %d, want 429", got)
	}
	if got := clientStatusForPrewarmed(true, http.StatusTooManyRequests); got != http.StatusOK {
		t.Errorf("已预热：clientStatus = %d, want 200（流已开启，状态行不可改）", got)
	}
}

// TestRateLimitAllCandidates_FallbackFailureStays429 钉**回退也失败**的
// 形态：换模后备选同样全候选 429 ⇒ 仍终态 429（不得吞错、不得 500）。
//
// ★客户端文案的真实来源：handler.go:6217
//
//	`fmt.Sprintf("Rate limited by all providers for model '%s'. All %d candidates failed.", ...)`
//	⇒ 断言按**子串**匹配（完整句含模型名与候选数）。
func TestRateLimitAllCandidates_FallbackFailureStays429(t *testing.T) {
	hh := newRLHarness(t, func(_ int, _ *executors.ExecParams) (*executors.ExecuteResult, error) {
		return nil, rlExhaustedRateLimit(3)
	})
	hh.markAuto(t, "req-rl-bothfail", []string{rlAltModel})

	rec := hh.run(t)

	calls := hh.calls()
	if len(calls) < 2 {
		t.Fatalf("回退也失败时仍应发生第二次 Execute：execCalls=%d（want >=2）", len(calls))
	}
	if got := calls[1].ClientModel; got != rlAltModel {
		t.Errorf("第二次调用的 ClientModel = %q, want %q", got, rlAltModel)
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("回退也失败时 status = %d, want 429\nbody: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Rate limited by all providers") {
		t.Errorf("客户端文案应保留 rate-limit 语义：%s", rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 必须带 Retry-After 头")
	}
}

// rlContainsModel 判断模型序列里是否出现过某个模型。
func rlContainsModel(models []string, want string) bool {
	for _, m := range models {
		if m == want {
			return true
		}
	}
	return false
}
