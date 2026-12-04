package executors

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/reqprobe"
)

// anthropicThinkingSignatureBody 复刻 211 生产拒绝体（Vapeur #36 形态：
// provider_error 包一层，内层是 Anthropic 原生
// "messages.17.content.0: Invalid `signature` in `thinking` block"）。
func anthropicThinkingSignatureBody() []byte {
	return []byte("{\"error\":{\"type\":\"provider_error\",\"message\":\"{\\\"message\\\":\\\"messages.17.content.0: Invalid `signature` in `thinking` block\\\"}\"}}")
}

// thinkingHistoryBody 构造带历史 thinking 块的 anthropic 请求体：
// assistant 轮 thinking+signature、tool_use、tool_result 全都在——
// 断言剥离后 tool 链仍完整、text 仍在、thinking 消失。
func thinkingHistoryBody() []byte {
	return []byte(`{
		"model":"claude-sonnet-5-5",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":[{"type":"text","text":"list files"}]},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"I should call the tool","signature":"sig-from-upstream-A"},
				{"type":"tool_use","id":"toolu_01","name":"ls","input":{"path":"."}}
			]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_01","content":[{"type":"text","text":"main.go"}]},
				{"type":"text","text":"now summarize"}
			]}
		]
	}`)
}

// TestExecuteAnthropicThinkingSignatureStripRecovery — 2026-12-04（211
// Invalid signature 事故轮）正腿：thinking.signature 是上游池私有 token，
// 跨上游弹跳后回传必被拒（生产实证 provider 36→587→36，messages.17 被
// vapeur 拒 400）。旧行为 = KindClientBug 终态失败（attempts:1 /
// tried_creds:0），用户请求死在网关自己的路由弹跳上。新行为 = 剥离全部
// thinking 块（Anthropic 官方允许不带历史 thinking 回传）免费重试一次。
//
// 断言：calls=2；第二腿出站体无 thinking/signature 但 tool_use/tool_result
// 配对完整、text 保留；请求成功。
func TestExecuteAnthropicThinkingSignatureStripRecovery(t *testing.T) {
	var calls atomic.Int32
	var secondBody atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(anthropicThinkingSignatureBody())
			return
		}
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		secondBody.Store(string(buf))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg-ok","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer upstream.Close()

	store := reqprobe.NewMemoryStore()
	exec, coord := newReqProbeExecutor(store)
	defer coord.Close()

	cand := reqProbeTestCandidate(upstream.URL)
	cand.Protocol = "anthropic-messages"
	cand.RawModel = "claude-sonnet-5-5"

	res, err := exec.executeAnthropic(&ExecParams{
		W:           httptest.NewRecorder(),
		R:           httptest.NewRequest(http.MethodPost, "/v1/messages", nil),
		BodyBytes:   thinkingHistoryBody(),
		ClientModel: "claude-sonnet-5-5", ClientProtocol: "anthropic-messages",
	}, cand, 0, time.Now(), nil)
	if err != nil {
		t.Fatalf("thinking-signature strip recovery should succeed on second call: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2 (Invalid signature in thinking 400 ⇒ 剥离 thinking 重试一次)", got)
	}

	// 第二腿出站体断言：thinking/signature 消失、tool 链完整、text 保留。
	raw, _ := secondBody.Load().(string)
	if raw == "" {
		t.Fatalf("second call body not captured")
	}
	var out struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("second call body not valid JSON: %v", err)
	}
	full := raw
	if strings.Contains(full, "\"thinking\"") || strings.Contains(full, "\"signature\"") {
		t.Fatalf("second call body still carries thinking/signature: %s", truncateForTest(full, 400))
	}
	if !strings.Contains(full, "toolu_01") {
		t.Fatalf("second call body lost tool_use/tool_result pairing: %s", truncateForTest(full, 400))
	}
	if !strings.Contains(full, "now summarize") {
		t.Fatalf("second call body lost user text: %s", truncateForTest(full, 400))
	}

	// 自愈事件要在账面上可见（compression 元数据传播）。
	if res == nil || res.CompressionReason == nil || *res.CompressionReason != "thinking_signature_strip_recovery" {
		reason := "nil"
		if res != nil && res.CompressionReason != nil {
			reason = *res.CompressionReason
		}
		t.Fatalf("compression reason = %q, want thinking_signature_strip_recovery (自愈必须可对账)", reason)
	}
}

// 负控一（门有牙）：同款 400 但体里【没有】thinking 块可剥（纯文本历史）
// ⇒ 自愈无从谈起 ⇒ calls=1 + 终态失败。防「无脑剥离重试」退化。
func TestExecuteAnthropicThinkingSignatureNoThinkingNoRecovery(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(anthropicThinkingSignatureBody())
			return
		}
		t.Errorf("second call must not happen: body has no thinking blocks to strip")
	}))
	defer upstream.Close()

	store := reqprobe.NewMemoryStore()
	exec, coord := newReqProbeExecutor(store)
	defer coord.Close()

	cand := reqProbeTestCandidate(upstream.URL)
	cand.Protocol = "anthropic-messages"
	cand.RawModel = "claude-sonnet-5-5"

	_, err := exec.executeAnthropic(&ExecParams{
		W:           httptest.NewRecorder(),
		R:           httptest.NewRequest(http.MethodPost, "/v1/messages", nil),
		BodyBytes:   []byte(`{"model":"claude-sonnet-5-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`),
		ClientModel: "claude-sonnet-5-5", ClientProtocol: "anthropic-messages",
	}, cand, 0, time.Now(), nil)
	if err == nil {
		t.Fatalf("no-thinking body must fail terminally (nothing to strip)")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1 (无 thinking 可剥 ⇒ 不自愈、终态失败)", got)
	}
}

// 负控二（门有牙）：相近但不同族的 400（generic invalid_request）不得触发
// 自愈臂——识别只认官方 "Invalid signature in thinking block" 形态。
func TestExecuteAnthropicGenericInvalidRequestNoRecovery(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"messages.17.content.0: Invalid request: thinking block missing signature"}}`))
			return
		}
		t.Errorf("second call must not happen: generic invalid_request is not a thinking-signature rejection")
	}))
	defer upstream.Close()

	store := reqprobe.NewMemoryStore()
	exec, coord := newReqProbeExecutor(store)
	defer coord.Close()

	cand := reqProbeTestCandidate(upstream.URL)
	cand.Protocol = "anthropic-messages"
	cand.RawModel = "claude-sonnet-5-5"

	_, err := exec.executeAnthropic(&ExecParams{
		W:           httptest.NewRecorder(),
		R:           httptest.NewRequest(http.MethodPost, "/v1/messages", nil),
		BodyBytes:   thinkingHistoryBody(),
		ClientModel: "claude-sonnet-5-5", ClientProtocol: "anthropic-messages",
	}, cand, 0, time.Now(), nil)
	if err == nil {
		t.Fatalf("generic invalid_request must fail terminally (not the signature family)")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1 (非 signature 族 400 ⇒ 不自愈)", got)
	}
}

func truncateForTest(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
