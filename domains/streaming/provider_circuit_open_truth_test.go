package streaming

// provider_circuit_open_truth_test.go —— 2026-12-02（211 claude-sonnet-5-5
// 事故轮）：熔断耗尽时给客户端的契约必须是**真话**。
//
// ── 缺口本体（211 实测）──────────────────────────────────────────────────
//
// ZCode 收到的是：
//
//	All 0 candidate(s) for model 'claude-sonnet-5-5' are temporarily circuit-open;
//	retry after backoff.
//	provider=… provider_code=provider_circuit_open reason=unknown retryable=false
//
// 两处不实：
//
//	① 「All 0 candidate(s)」——**假陈述**。真实被熔断拒掉的候选是 **3 条**
//	   （211 日志：31 → 99036 → 59 三跳全被熔断预检拒）。根因：文案用的
//	   ee.Tried 是**上游出站次数**，而熔断预检拒**不出站** ⇒ 恒 0。
//	② retryable=false / reason=unknown——客户端**读不到**机器可读的重试信号：
//	   chat 面把 retryable 埋在 gateway_debug 里，Anthropic 面**根本没有**
//	   这个键，responses 面同样没有 ⇒ 客户端按「不可重试」处理 ⇒ 直接放弃
//	   （这正是「错误要如实返回，不要让人迷惑」的反面）。
//
// ⇒ 本文件钉住：
//	① 文案里的候选数＝**真实被拒候选数**，算不出时**不带数字**（不说 0）；
//	② 三个协议面的错误对象**顶层**都有 kind / retryable / retry_after，
//	   cause 在可归因时也在顶层；
//	③ 非熔断的耗尽**形状不变**（负控：零回归面）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// circuitOpenTruthExecError 复刻 211 现场那一笔的**真实**形态：
//
//	上游出站次数 = 0（熔断预检拒不出站）
//	被熔断拒掉的候选 = 3 条
//	触发熔断的上游错误 = 余额耗尽
func circuitOpenTruthExecError() *executors.ExecuteError {
	return &executors.ExecuteError{
		LastKind:              errorsx.KindCircuitOpen,
		Exhausted:             true,
		Tried:                 0, // ← 出站次数：熔断预检拒不出站 ⇒ 0
		CircuitOpenCandidates: 3,
		CircuitOpenCause:      string(errorsx.KindQuotaPermanent),
		RetryAfterSeconds:     42,
	}
}

// ---------------------------------------------------------------------------
// 1. 判据层（纯函数）
// ---------------------------------------------------------------------------

// TestProviderCircuitOpen_Truth_RealCandidateCount pins ①：文案里的候选数
// 必须是**真实被拒候选数**，不是上游出站次数。
//
// ★ 修前文案取 ee.Tried ⇒ 这一笔会写成 "All 0 candidate(s)"。
func TestProviderCircuitOpen_Truth_RealCandidateCount(t *testing.T) {
	surf, ok := providerCircuitOpenRejection(circuitOpenTruthExecError(), "claude-sonnet-5-5")
	if !ok {
		t.Fatal("providerCircuitOpenRejection must recognize KindCircuitOpen")
	}
	if !strings.Contains(surf.Message, "All 3 candidate(s)") {
		t.Fatalf("message = %q, want it to name the 3 really-rejected candidates", surf.Message)
	}
	if strings.Contains(surf.Message, "All 0 candidate(s)") {
		t.Fatalf("message = %q —— 「All 0 candidate(s)」是假陈述（出站次数≠候选数）", surf.Message)
	}
	if surf.Candidates != 3 {
		t.Fatalf("Candidates = %d, want 3", surf.Candidates)
	}
}

// TestProviderCircuitOpen_Truth_UnknownCountHasNoNumber pins ①的下半段：
// 候选数**算不出来**时（裸哨兵、无尝试摘要）文案**不带数字**。
//
// ★ 宁可少说，不可说错：「All 0 candidate(s)」会被客户端读成「这个模型
//
//	一个候选都没有」，而真实语义是「不知道有几个」。
func TestProviderCircuitOpen_Truth_UnknownCountHasNoNumber(t *testing.T) {
	surf, ok := providerCircuitOpenRejection(&executors.ExecuteError{
		LastKind:  errorsx.KindCircuitOpen,
		Exhausted: true,
		Tried:     0,
	}, "claude-sonnet-5-5")
	if !ok {
		t.Fatal("providerCircuitOpenRejection must recognize KindCircuitOpen")
	}
	if strings.Contains(surf.Message, "All 0 candidate(s)") {
		t.Fatalf("message = %q —— 算不出候选数时不得说 0", surf.Message)
	}
	if !strings.Contains(surf.Message, "All candidates for model 'claude-sonnet-5-5'") {
		t.Fatalf("message = %q, want the no-number wording", surf.Message)
	}
}

// TestProviderCircuitOpen_Truth_CauseToken pins ②的归因部分：触发熔断的
// 上游错误是配额族时，cause 用**与 no_candidate 面同一套**的词表。
func TestProviderCircuitOpen_Truth_CauseToken(t *testing.T) {
	surf, ok := providerCircuitOpenRejection(circuitOpenTruthExecError(), "claude-sonnet-5-5")
	if !ok {
		t.Fatal("providerCircuitOpenRejection must recognize KindCircuitOpen")
	}
	if surf.Cause != provider.ClientCauseQuota {
		t.Fatalf("Cause = %q, want %q（与 no_candidate 面同词表）", surf.Cause, provider.ClientCauseQuota)
	}
	if !strings.Contains(surf.Message, provider.ClientCauseQuota) {
		t.Fatalf("message = %q, want the cause to be spelled out in the sentence", surf.Message)
	}
}

// TestProviderCircuitOpen_Truth_CauseNotInvented pins ②的负控：映射不出的
// 上游错误**不编词**（cause 留空），客户端仍拿到 kind + retryable。
func TestProviderCircuitOpen_Truth_CauseNotInvented(t *testing.T) {
	surf, ok := providerCircuitOpenRejection(&executors.ExecuteError{
		LastKind:          errorsx.KindCircuitOpen,
		Exhausted:         true,
		CircuitOpenCause:  string(errorsx.KindNetwork),
		RetryAfterSeconds: 42,
	}, "claude-sonnet-5-5")
	if !ok {
		t.Fatal("providerCircuitOpenRejection must recognize KindCircuitOpen")
	}
	if surf.Cause != "" {
		t.Fatalf("Cause = %q, want empty —— 映射不出的 kind 不得编词", surf.Cause)
	}
	if _, ok := surf.extras()["cause"]; ok {
		t.Fatal("extras must not carry a cause when there is no attributable cause")
	}
	if surf.extras()["retryable"] != true {
		t.Fatalf("extras.retryable = %v, want true", surf.extras()["retryable"])
	}
}

// ---------------------------------------------------------------------------
// 2. 协议面（端到端）—— 顶层机器可读信号
// ---------------------------------------------------------------------------

// providerCircuitOpenEnvelope 是三个协议面**共有**的那组顶层键。
type providerCircuitOpenEnvelope struct {
	Error struct {
		Code       string `json:"code"`
		Kind       string `json:"kind"`
		Retryable  bool   `json:"retryable"`
		RetryAfter int    `json:"retry_after"`
		Cause      string `json:"cause"`
		Message    string `json:"message"`
	} `json:"error"`
}

// assertProviderCircuitOpenEnvelope 断言「三面同一套顶层契约」——
// 这是三面对称纪律的钉测：任何一面漏一个键，这条就红。
func assertProviderCircuitOpenEnvelope(t *testing.T, env providerCircuitOpenEnvelope, face string) {
	t.Helper()
	if env.Error.Code != ProviderCircuitOpenCode {
		t.Errorf("[%s] error.code = %q, want %q", face, env.Error.Code, ProviderCircuitOpenCode)
	}
	if env.Error.Kind != string(errorsx.KindCircuitOpen) {
		t.Errorf("[%s] error.kind = %q, want %q", face, env.Error.Kind, errorsx.KindCircuitOpen)
	}
	if !env.Error.Retryable {
		t.Errorf("[%s] error.retryable = false, want true —— 客户端据此退避重试", face)
	}
	if env.Error.RetryAfter != 42 {
		t.Errorf("[%s] error.retry_after = %d, want 42", face, env.Error.RetryAfter)
	}
	if env.Error.Cause != provider.ClientCauseQuota {
		t.Errorf("[%s] error.cause = %q, want %q", face, env.Error.Cause, provider.ClientCauseQuota)
	}
}

// TestProviderCircuitOpen_Truth_ChatFace_TopLevelContract pins ②在 chat 面。
func TestProviderCircuitOpen_Truth_ChatFace_TopLevelContract(t *testing.T) {
	h, _ := newShapeRejectHandler(t, circuitOpenTruthExecError())
	srv := httptest.NewServer(h)
	defer srv.Close()

	body := `{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"hi"}]}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("content-type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}

	var env providerCircuitOpenEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	assertProviderCircuitOpenEnvelope(t, env, "chat")
	if !strings.Contains(env.Error.Message, "All 3 candidate(s)") {
		t.Errorf("chat: message = %q, want the real candidate count", env.Error.Message)
	}
}

// TestProviderCircuitOpen_Truth_AnthropicFace_TopLevelContract pins ②在
// Anthropic 面——修前这一面**只有** code + retry_after，连 kind 都没有。
func TestProviderCircuitOpen_Truth_AnthropicFace_TopLevelContract(t *testing.T) {
	h, _ := newShapeRejectHandler(t, circuitOpenTruthExecError())
	srv := httptest.NewServer(NewMessagesHandler(h))
	defer srv.Close()

	body := `{"model":"claude-sonnet-5-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("x-api-key", "sk-test")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}

	var env providerCircuitOpenEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	assertProviderCircuitOpenEnvelope(t, env, "anthropic")
}

// TestProviderCircuitOpen_Truth_ResponsesFace_TopLevelContract pins ②在
// responses 面——修前这一面**只有** code。
func TestProviderCircuitOpen_Truth_ResponsesFace_TopLevelContract(t *testing.T) {
	h, _ := newShapeRejectHandler(t, circuitOpenTruthExecError())
	srv := httptest.NewServer(NewResponsesHandler(h))
	defer srv.Close()

	body := `{"model":"claude-sonnet-5-5","input":"hi"}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/responses", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("content-type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}

	var env providerCircuitOpenEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	assertProviderCircuitOpenEnvelope(t, env, "responses")
}

// TestProviderCircuitOpen_Truth_NegativeControl_NonCircuitShapeUnchanged pins
// ③：非熔断的耗尽**形状不变**——本次修复不得给别的失败面加键。
func TestProviderCircuitOpen_Truth_NegativeControl_NonCircuitShapeUnchanged(t *testing.T) {
	h, _ := newShapeRejectHandler(t, &executors.ExecuteError{
		LastKind:  errorsx.KindTransient,
		Exhausted: true,
		Tried:     2,
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("content-type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()

	var env providerCircuitOpenEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if env.Error.Kind == string(errorsx.KindCircuitOpen) {
		t.Error("a transient exhaustion must NOT be labeled circuit_open")
	}
	if env.Error.Retryable {
		t.Error("a transient exhaustion must not gain a top-level retryable (形状不变)")
	}
	if env.Error.Cause != "" {
		t.Errorf("cause = %q, want empty for a non-circuit exhaustion", env.Error.Cause)
	}
}
