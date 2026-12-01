package executors

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/reqprobe"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// TestExecuteOpenAIProtocolFallbackRetriesOnBaseProtocol — A3 闸门 2 集成腿
// （2026-11-29 L157 轮补，配合守门 4 的收口）：
//
//   - 负腿：TestExecuteOpenAIReqProbeModeMismatchRecordsWithoutFallback 钉住
//     「非流式 openai-responses 客户端 404 → calls=1」（守门 4：线格式切换
//     对它不安全，2026-11-02 盲重试教训）。
//   - 正腿（本测试）：非 responses 客户端（openai-completions）+ 候选协议
//     anthropic-messages 上游 404 unsupported ⇒ A3 协议回退保留：负向记忆
//     落一条 + 基协议重试 ⇒ calls=2。守门 4 只收窄 responses 面，不砍 A3。
func TestExecuteOpenAIProtocolFallbackRetriesOnBaseProtocol(t *testing.T) {
	var calls atomic.Int32
	var secondPath atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			secondPath.Store(r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"endpoint does not exist"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer upstream.Close()

	store := reqprobe.NewMemoryStore()
	exec, coord := newReqProbeExecutor(store)
	defer coord.Close()

	cand := reqProbeTestCandidate(upstream.URL)
	cand.Protocol = "anthropic-messages"

	_, err := exec.executeOpenAI(&ExecParams{
		W:           httptest.NewRecorder(),
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"grok-4.6","messages":[]}`),
		ClientModel: "grok-4.6", ClientProtocol: "openai-completions",
	}, cand, 0, time.Now(), nil)
	if err != nil {
		t.Fatalf("protocol fallback retry should succeed on second call: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2 (A3 协议回退：非 responses 客户端 404 unsupported ⇒ 基协议重试)", got)
	}
	if p, _ := secondPath.Load().(string); p != "/v1/messages" {
		t.Fatalf("first call path = %q, want /v1/messages (候选协议 anthropic-messages)", p)
	}
}

// TestExecuteAnthropicProtocolFallbackHandsOffToBaseProtocol — A3 闸门 2 的
// anthropic 腿集成（2026-12-01 本地排查轮）：
//
// adaptive 候选被消解成 anthropic-messages、打在不暴露 /v1/messages 的聚合
// 中转上时，旧行为是终态失败且不记负向记忆（chat 腿的协议回退管不到这条腿，
// resolveAdaptiveProtocols 的前置降级也学不到该组合）。修法：Once 判定
// 「协议不支持」→ 记负向记忆 + typed 信号；外层换基协议转 executeOpenAI，
// 客户端原始请求体重发 → 第二腿 200。
//
// 断言三点：calls=2；第一腿打 /v1/messages（anthropic 路径）；第二腿打
// /v1/chat/completions（基协议路径）。
func TestExecuteAnthropicProtocolFallbackHandsOffToBaseProtocol(t *testing.T) {
	var calls atomic.Int32
	var paths atomic.Value
	paths.Store([]string{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		cur, _ := paths.Load().([]string)
		paths.Store(append(cur, r.URL.Path))
		if n == 1 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"type":"not_found_error","message":"endpoint does not exist"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer upstream.Close()

	store := reqprobe.NewMemoryStore()
	exec, coord := newReqProbeExecutor(store)
	defer coord.Close()

	cand := reqProbeTestCandidate(upstream.URL)
	cand.Protocol = "anthropic-messages"

	_, err := exec.executeAnthropic(&ExecParams{
		W:           httptest.NewRecorder(),
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"hi"}]}`),
		ClientModel: "claude-sonnet-5-5", ClientProtocol: "openai-completions",
	}, cand, 0, time.Now(), nil)
	if err != nil {
		t.Fatalf("anthropic protocol fallback handoff should succeed on second leg: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2 (anthropic 腿 404 unsupported ⇒ 记负向记忆 + 基协议转 chat 腿重试)", got)
	}
	got, _ := paths.Load().([]string)
	if len(got) != 2 || got[0] != "/v1/messages" || got[1] != "/v1/chat/completions" {
		t.Fatalf("paths = %v, want [/v1/messages /v1/chat/completions]", got)
	}

	// 负向记忆已落：同 (provider, model, protocol) 组合在 TTL 内被标记。
	if !provider.IsProtocolUnsupportedForTest(cand.ProviderID, cand.RawModel, "anthropic-messages") {
		t.Fatalf("negative memory not recorded for (%d, %s, anthropic-messages)", cand.ProviderID, cand.RawModel)
	}
}

// 负控（门有牙）：钉守门第三条「非流式 openai-responses 客户端不做协议回退」
// （与 chat 腿守门 4 同款的安全条件——responses→chat 线格式切换对它不安全，
// 2026-11-02 盲重试教训）。上游永远 404 unsupported、候选协议
// anthropic-messages、客户端非流式 openai-responses ⇒ 守门不命中 ⇒
// calls=1 + 终态失败 + 不记负向记忆。
func TestExecuteAnthropicProtocolFallbackNativeClientNoFallback(t *testing.T) {
	resetProtocolNegativeMemoryForAnthropicTest(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"type":"not_found_error","message":"endpoint does not exist"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer upstream.Close()

	store := reqprobe.NewMemoryStore()
	exec, coord := newReqProbeExecutor(store)
	defer coord.Close()

	cand := reqProbeTestCandidate(upstream.URL)
	cand.Protocol = "anthropic-messages"

	_, err := exec.executeAnthropic(&ExecParams{
		W:           httptest.NewRecorder(),
		R:           httptest.NewRequest(http.MethodPost, "/v1/responses", nil),
		BodyBytes:   []byte(`{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"hi"}]}`),
		ClientModel: "claude-sonnet-5-5", ClientProtocol: "openai-responses",
	}, cand, 0, time.Now(), nil)
	if err == nil {
		t.Fatalf("non-stream responses client must NOT trigger protocol fallback; expected terminal failure")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1 (非流式 responses 客户端 404 ⇒ 守门 4 不回退)", got)
	}
	if provider.IsProtocolUnsupportedForTest(cand.ProviderID, cand.RawModel, "anthropic-messages") {
		t.Fatalf("negative memory must NOT be recorded when the gate does not fire")
	}
}

func resetProtocolNegativeMemoryForAnthropicTest(t *testing.T) {
	t.Helper()
	prev := provider.IsProtocolUnsupportedForTest(7, "grok-4.6", "anthropic-messages")
	_ = prev
	provider.ResetProtocolNegativeMemoryForTest()
	t.Cleanup(provider.ResetProtocolNegativeMemoryForTest)
}
