package streaming

// answerless_terminal_transparency_test.go — 2026-12-20（211 日志取证轮）。
//
// 流式「有终态无答案」在三个协议面都必须回 **400 + invalid_request_error +
// code=empty_response + retryable=false + 可执行的处理办法**，而不是
// 503 "No available provider for model" / "All providers unavailable"
// （修前 LastKind 被塌成 transient ⇒ 客户端把「自己的 max_tokens 太小」读成
// 「网关没有可用节点」并继续重试：211 实证 21 天 5,371 个请求、0 救回）。
//
// 只测判据函数抓不到「某个面忘了接线」——那正是 2026-11-11 形态门缺口的
// 形态 ⇒ 这里覆盖到协议面（stub 设施复用 request_shape_rejection_test.go）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func answerlessExecError() *executors.ExecuteError {
	return &executors.ExecuteError{
		LastKind:           errorsx.KindEmptyResponse,
		Exhausted:          true,
		Tried:              1,
		AnswerlessTerminal: true,
		LastErr: fmt.Errorf("%w: %w", dispatch.ErrAnswerlessTerminal,
			errors.New("stream_interrupted: openai_empty_response")),
		Answerless: &executors.AnswerlessTerminalDetail{
			Message:          "Upstream model 'MiniMax-M3.1-Flash' used up its output budget without producing an assistant answer.",
			Reason:           "finish_reason=length: the output-token budget was used up before any assistant answer (generated_tokens=8192, max_tokens=8192)",
			Hint:             "Raise max_tokens / max_completion_tokens (reasoning tokens count toward it) or lower the reasoning effort / disable thinking, then retry.",
			FinishReason:     "length",
			CompletionTokens: 8192,
			OutputBudget:     8192,
			ReasoningOnly:    true,
		},
	}
}

// decodeAny decodes the first JSON value found in body (an SSE error frame or
// a plain JSON error document).
func decodeAny(t *testing.T, body string) map[string]any {
	t.Helper()
	start := strings.Index(body, "{")
	if start < 0 {
		t.Fatalf("no JSON object in body: %q", body)
	}
	dec := json.NewDecoder(strings.NewReader(body[start:]))
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode JSON from body %q: %v", body, err)
	}
	return out
}

func sub(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("no object under %q in %v", key, m)
	}
	return v
}

func wantString(t *testing.T, m map[string]any, key, want string) {
	t.Helper()
	got, _ := m[key].(string)
	if got != want {
		t.Errorf("%s = %q, want %q", key, got, want)
	}
}

func wantFalse(t *testing.T, m map[string]any, key string) {
	t.Helper()
	if v, ok := m[key].(bool); !ok || v {
		t.Errorf("%s = %v, want the boolean false (the same request reproduces the result)", key, m[key])
	}
}

func post(t *testing.T, srv *httptest.Server, path, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 1024)
	for {
		n, err := resp.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return resp, string(buf)
}

var answerlessHeaders = map[string]string{"Authorization": "Bearer sk-test", "content-type": "application/json", "x-api-key": "sk-test", "anthropic-version": "2023-06-01"}

func assertAnswerlessEnvelope(t *testing.T, errObj map[string]any) {
	t.Helper()
	wantString(t, errObj, "type", "invalid_request_error")
	wantString(t, errObj, "code", "empty_response")
	wantFalse(t, errObj, "retryable")
	wantString(t, errObj, "finish_reason", "length")
	if !strings.Contains(fmt.Sprint(errObj["message"]), "used up its output budget without producing an assistant answer") {
		t.Errorf("message = %v, want the answerless explanation", errObj["message"])
	}
	for _, banned := range []string{"No available provider", "All providers unavailable", "model_not_found"} {
		if strings.Contains(fmt.Sprint(errObj), banned) {
			t.Errorf("envelope must not claim %q: %v", banned, errObj)
		}
	}
	if !strings.Contains(fmt.Sprint(errObj["hint"]), "max_tokens") {
		t.Errorf("hint = %v, want the output-budget advice", errObj["hint"])
	}
}

// ── chat face ─────────────────────────────────────────────────────────────

func TestAnswerlessTerminal_ChatFace_JSONArmIs400WithAdvice(t *testing.T) {
	h, sink := newShapeRejectHandler(t, answerlessExecError())
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, body := post(t, srv, "/v1/chat/completions",
		`{"model":"MiniMax-M3.1-Flash","max_tokens":8192,"messages":[{"role":"user","content":"hi"}]}`, answerlessHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (not the 503 all-candidates-failed envelope); body=%s", resp.StatusCode, body)
	}
	if kind := resp.Header.Get("X-Gateway-Last-Kind"); kind != "empty_response" {
		t.Errorf("X-Gateway-Last-Kind = %q, want empty_response", kind)
	}
	errObj := sub(t, decodeAny(t, body), "error")
	assertAnswerlessEnvelope(t, errObj)
	wantString(t, errObj, "kind", "empty_response")
	if n, _ := errObj["completion_tokens"].(float64); n != 8192 {
		t.Errorf("completion_tokens = %v, want 8192", errObj["completion_tokens"])
	}
	kinds := sink.errorKinds()
	if len(kinds) == 0 || kinds[0] != "empty_response" {
		t.Errorf("persisted error_kind = %v, want [empty_response]", kinds)
	}
}

func TestAnswerlessTerminal_ChatFace_PrewarmedStreamCarriesInBandFrame(t *testing.T) {
	h, sink := newShapeRejectHandler(t, answerlessExecError())
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, body := post(t, srv, "/v1/chat/completions",
		`{"model":"MiniMax-M3.1-Flash","max_tokens":8192,"stream":true,"messages":[{"role":"user","content":"hi"}]}`, answerlessHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (a prewarmed stream is already committed)", resp.StatusCode)
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("in-band error must end with the protocol terminator; body=%q", body)
	}
	errObj := sub(t, decodeAny(t, body), "error")
	assertAnswerlessEnvelope(t, errObj)
	kinds := sink.errorKinds()
	if len(kinds) == 0 || kinds[0] != "empty_response" {
		t.Errorf("persisted error_kind = %v, want [empty_response]", kinds)
	}
}

// ── anthropic-messages face ───────────────────────────────────────────────

func TestAnswerlessTerminal_AnthropicFace_JSONArmIs400WithAdvice(t *testing.T) {
	h, sink := newShapeRejectHandler(t, answerlessExecError())
	srv := httptest.NewServer(NewMessagesHandler(h))
	defer srv.Close()

	resp, body := post(t, srv, "/v1/messages",
		`{"model":"MiniMax-M3.1-Flash","max_tokens":8192,"messages":[{"role":"user","content":"hi"}]}`, answerlessHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", resp.StatusCode, body)
	}
	if kind := resp.Header.Get("X-Gateway-Last-Kind"); kind != "empty_response" {
		t.Errorf("X-Gateway-Last-Kind = %q, want empty_response", kind)
	}
	assertAnswerlessEnvelope(t, sub(t, decodeAny(t, body), "error"))
	kinds := sink.errorKinds()
	for _, k := range kinds {
		if k == "model_not_found" {
			t.Fatalf("persisted error_kind must not be the misleading model_not_found; got %v", kinds)
		}
	}
	if len(kinds) == 0 || kinds[0] != "empty_response" {
		t.Errorf("persisted error_kind = %v, want [empty_response]", kinds)
	}
}

func TestAnswerlessTerminal_AnthropicFace_PrewarmedStreamCarriesInBandFrame(t *testing.T) {
	h, sink := newShapeRejectHandler(t, answerlessExecError())
	srv := httptest.NewServer(NewMessagesHandler(h))
	defer srv.Close()

	resp, body := post(t, srv, "/v1/messages",
		`{"model":"MiniMax-M3.1-Flash","max_tokens":8192,"stream":true,"messages":[{"role":"user","content":"hi"}]}`, answerlessHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (a prewarmed stream is already committed)", resp.StatusCode)
	}
	if !strings.Contains(body, "event: error") {
		t.Fatalf("in-band error must be an Anthropic error event; body=%q", body)
	}
	assertAnswerlessEnvelope(t, sub(t, decodeAny(t, body), "error"))
	if len(sink.errorKinds()) == 0 {
		t.Fatal("no request-log entry was emitted")
	}
}

// ── responses face ────────────────────────────────────────────────────────

func TestAnswerlessTerminal_ResponsesFace_JSONArmIs400WithAdvice(t *testing.T) {
	h, sink := newShapeRejectHandler(t, answerlessExecError())
	srv := httptest.NewServer(NewResponsesHandler(h))
	defer srv.Close()

	resp, body := post(t, srv, "/v1/responses", `{"model":"MiniMax-M3.1-Flash","input":"hi"}`, answerlessHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", resp.StatusCode, body)
	}
	if kind := resp.Header.Get("X-Gateway-Last-Kind"); kind != "empty_response" {
		t.Errorf("X-Gateway-Last-Kind = %q, want empty_response", kind)
	}
	assertAnswerlessEnvelope(t, sub(t, decodeAny(t, body), "error"))
	if kinds := sink.errorKinds(); len(kinds) == 0 || kinds[0] != "empty_response" {
		t.Errorf("persisted error_kind = %v, want [empty_response]", kinds)
	}
}

func TestAnswerlessTerminal_ResponsesFace_PrewarmedStreamCarriesInBandFrame(t *testing.T) {
	h, _ := newShapeRejectHandler(t, answerlessExecError())
	srv := httptest.NewServer(NewResponsesHandler(h))
	defer srv.Close()

	resp, body := post(t, srv, "/v1/responses", `{"model":"MiniMax-M3.1-Flash","input":"hi","stream":true}`, answerlessHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (a prewarmed stream is already committed)", resp.StatusCode)
	}
	// The Responses in-band failure frame is {"type":"response.failed",
	// "response":{"error":{...}}} — the envelope sits under response.error.
	root := decodeAny(t, body)
	wantString(t, root, "type", "response.failed")
	assertAnswerlessEnvelope(t, sub(t, sub(t, root, "response"), "error"))
}

// ── guards ────────────────────────────────────────────────────────────────

// TestAnswerlessTerminal_NegativeControl_FlaglessEmptyKeepsLegacyMapping：
// 没有标记的空响应耗尽（非终态空流走完重试梯子）维持既有映射 ⇒ 回归面保护。
func TestAnswerlessTerminal_NegativeControl_FlaglessEmptyKeepsLegacyMapping(t *testing.T) {
	h, _ := newShapeRejectHandler(t, &executors.ExecuteError{
		LastKind:  errorsx.KindTransient,
		Exhausted: true,
		LastErr:   errors.New("stream_interrupted: empty_stream_no_content"),
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, _ := post(t, srv, "/v1/chat/completions",
		`{"model":"MiniMax-M3.1-Flash","max_tokens":8192,"messages":[{"role":"user","content":"hi"}]}`, answerlessHeaders)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (the transient mapping is unchanged)", resp.StatusCode)
	}
}

// TestAnswerlessTerminal_NotRetriableByTheOuterLoop：handler 的外层重试循环
// 读 LastKind —— empty_response 不可重试，transient 可重试（修前形态）。
func TestAnswerlessTerminal_NotRetriableByTheOuterLoop(t *testing.T) {
	if isRetriableError(answerlessExecError()) {
		t.Fatal("an answerless terminal must not re-enter the outer retry loop")
	}
	if !isRetriableError(&executors.ExecuteError{LastKind: errorsx.KindTransient, Exhausted: true}) {
		t.Fatal("precondition: transient exhaustion is retriable (the pre-fix mapping of answerless streams)")
	}
}

func TestAnswerlessStreamInBand(t *testing.T) {
	if !answerlessStreamInBand(true, nil) {
		t.Error("prewarmed ⇒ in-band")
	}
	if answerlessStreamInBand(false, nil) {
		t.Error("nil capture, not prewarmed ⇒ JSON arm")
	}
	fresh := audit.NewStreamCapture()
	if answerlessStreamInBand(false, fresh) {
		t.Error("no frame sent, not prewarmed ⇒ JSON arm")
	}
	streamed := audit.NewStreamCapture()
	streamed.RecordReasoningChunkSent()
	if !answerlessStreamInBand(false, streamed) {
		t.Error("reasoning frames already reached the client, not prewarmed ⇒ in-band (the status line is already 200)")
	}
}

func TestAnswerlessTerminalExtras(t *testing.T) {
	extras := answerlessTerminalExtras(answerlessExecError())
	wantFalse(t, extras, "retryable")
	wantString(t, extras, "finish_reason", "length")
	if n, _ := extras["completion_tokens"].(int); n != 8192 {
		t.Errorf("completion_tokens = %v, want 8192", extras["completion_tokens"])
	}
	if n, _ := extras["max_tokens"].(int); n != 8192 {
		t.Errorf("max_tokens = %v, want 8192", extras["max_tokens"])
	}
	// No numbers ⇒ no number keys (byte-identical shape rule of the envelope).
	bare := answerlessTerminalExtras(&executors.ExecuteError{AnswerlessTerminal: true})
	for _, k := range []string{"finish_reason", "completion_tokens", "max_tokens"} {
		if _, ok := bare[k]; ok {
			t.Errorf("extras without observations must omit %q: %v", k, bare)
		}
	}
	if _, ok := bare["hint"]; !ok {
		t.Errorf("extras must always carry the hint: %v", bare)
	}
}
