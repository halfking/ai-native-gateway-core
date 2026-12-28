package executors

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// TestForwardForDispatchIsolatesAuditCapturePerAttempt 钉 2026-12-28（12h 审计 P2-1）。
//
// 2026-08-17 的 AUDIT_24H B2b 重构退役了老执行路径（executor.go 内联候选循环），
// 改由 dispatch 管线独占候选周期；老循环里「凭据故障转移之间重置流捕获器」的
// 那一行 params.Capture.Reset() 随循环一起被删，且 dispatch 管线内无接管者
// （domains/dispatch 全域零 audit.Capture 引用）。
//
// 后果：请求级的 *audit.StreamCapture 被所有候选尝试共享 ⇒ 失败尝试的 chunk
// 计数、响应正文、interrupted 标志会并入成功尝试的审计行 —— 失败凭据吐出的
// 半截正文会出现在成功行的 stream_text_content 里。
//
// 本钉测打在实际接线点（forwardForDispatch —— 「本次上游尝试真正开始」的
// 唯一收敛点），而不是直接调 helper：负控（摘掉那一行调用）必须让本测试变红。
func TestForwardForDispatchIsolatesAuditCapturePerAttempt(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()

	limiter := newLimiterForTest()
	defer limiter.Stop()
	exec := &Executor{
		Circuit:         newCircuitManagerForTest(),
		Limiter:         limiter,
		RawDataLogger:   &dispatchAuditLogger{},
		UpstreamTimeout: 5 * time.Second,
		StreamTimeout:   10 * time.Second,
	}
	sc := audit.NewStreamCapture()
	params := &ExecParams{
		W: httptest.NewRecorder(), R: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"hello"}]}`),
		ClientModel: "glm-5.2", Model: "glm-5.2", RequestID: "req-1", TenantID: "default",
		Audit:            &AuditContext{RequestID: "req-1"},
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
		Capture:          sc,
	}
	params.UpstreamAttempts.TryConsume()
	params.UpstreamAttempts.TryConsume()
	candidate := provider.Candidate{
		ProviderID: 32, CredentialID: 22, BaseURL: upstream.URL,
		Protocol: "openai-completions", RawModel: "glm-5.2", APIKey: "test-key", BillingMode: "token_plan",
	}
	dctx := &dispatchCtx{params: params, candidates: []provider.Candidate{candidate}, tTotal: time.Now()}

	// 第 1 次尝试：捕获器是请求新建的，不得被重置。
	if out := exec.forwardForDispatch(dctx, candidate, "capture-attempt-1", func() {}, nil, t.Context()); out.Err != nil {
		t.Fatalf("第 1 次 forward 失败: %v", out.Err)
	}
	// 模拟第 1 次尝试的流：吐了半截正文后中途失败。
	sc.ObservePayload(`{"choices":[{"index":0,"delta":{"content":"AAAA"}}]}`, "", false)
	sc.MarkInterruptedWithReason("eof_without_done")
	if got := sc.SummaryAsMap()["stream_chunk_count"]; got != 1 {
		t.Fatalf("第 1 次尝试后 stream_chunk_count=%v，期望 1（第 1 次尝试不得被重置）", got)
	}

	// 第 2 次尝试：必须把捕获器对齐到本次尝试的起点。
	if out := exec.forwardForDispatch(dctx, candidate, "capture-attempt-2", func() {}, nil, t.Context()); out.Err != nil {
		t.Fatalf("第 2 次 forward 失败: %v", out.Err)
	}
	m := sc.SummaryAsMap()
	if got := m["stream_chunk_count"]; got != 0 {
		t.Errorf("第 2 次尝试前 stream_chunk_count=%v，期望 0（第 1 次尝试的计数必须被隔离）", got)
	}
	if got, _ := m["stream_text_content"].(string); got != "" {
		t.Errorf("第 2 次尝试前 stream_text_content=%q，期望空（失败尝试的正文不得并入成功尝试）", got)
	}
	if got := m["stream_interrupted"]; got != false {
		t.Errorf("第 2 次尝试前 stream_interrupted=%v，期望 false（第 1 次的中断标志不得污染第 2 次）", got)
	}
	// 请求级诊断证据必须保留（finalFinish 是 Reset 的 KEEP 语义，见
	// domains/hooks/audit/audit.go 的 Reset 注释）。
	if got := m["upstream_finish_reason"]; got != "eof_without_done" {
		t.Errorf("upstream_finish_reason=%v，期望保留 eof_without_done（请求级证据不得被清）", got)
	}
}

// TestResetCaptureForAttemptNoopWithoutCapture 负控：缺 params / 缺捕获器时
// 必须静默通过（不得 panic），且不得凭空改动任何状态。
func TestResetCaptureForAttemptNoopWithoutCapture(t *testing.T) {
	(&dispatchCtx{}).resetCaptureForAttempt()
	(&dispatchCtx{params: &ExecParams{}}).resetCaptureForAttempt()
	(&dispatchCtx{params: &ExecParams{}}).resetCaptureForAttempt()
}
