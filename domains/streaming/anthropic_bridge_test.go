package streaming

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

type closeUnblocksReadCloser struct {
	closed     chan struct{}
	closeOnce  sync.Once
	mu         sync.Mutex
	closeCalls int
}

func newCloseUnblocksReadCloser() *closeUnblocksReadCloser {
	return &closeUnblocksReadCloser{closed: make(chan struct{})}
}

func (r *closeUnblocksReadCloser) Read([]byte) (int, error) {
	<-r.closed
	return 0, io.ErrClosedPipe
}

func (r *closeUnblocksReadCloser) Close() error {
	r.mu.Lock()
	r.closeCalls++
	r.mu.Unlock()
	r.closeOnce.Do(func() { close(r.closed) })
	return nil
}

func (r *closeUnblocksReadCloser) CloseCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeCalls
}

type blockTimeoutWriteResponseWriter struct {
	header  http.Header
	release chan struct{}
}

func newBlockTimeoutWriteResponseWriter() *blockTimeoutWriteResponseWriter {
	return &blockTimeoutWriteResponseWriter{header: http.Header{}, release: make(chan struct{})}
}

func (w *blockTimeoutWriteResponseWriter) Header() http.Header { return w.header }
func (w *blockTimeoutWriteResponseWriter) WriteHeader(int)     {}
func (w *blockTimeoutWriteResponseWriter) Flush()              {}
func (w *blockTimeoutWriteResponseWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("upstream first-byte timeout")) {
		<-w.release
	}
	return len(p), nil
}

// TestConvertChatRequestToAnthropic_OpenAIToAnthropic verifies the
// Q2 OpenAI→Anthropic request body conversion. The first system
// message must be promoted to the Anthropic top-level "system"
// field, and remaining messages keep their role.
func TestConvertChatRequestToAnthropic_OpenAIToAnthropic(t *testing.T) {
	in := []byte(`{
		"model": "claude-3-5-sonnet",
		"messages": [
			{"role": "system", "content": "You are a helpful assistant."},
			{"role": "user", "content": "Hello"}
		],
		"max_tokens": 1024,
		"temperature": 0.5
	}`)
	out, err := ConvertChatRequestToAnthropic(in)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(out, &got))

	assert.Equal(t, "claude-3-5-sonnet", got["model"])
	assert.Equal(t, "You are a helpful assistant.", got["system"])
	assert.Equal(t, float64(1024), got["max_tokens"])
	assert.Equal(t, float64(0.5), got["temperature"])
	msgs, ok := got["messages"].([]any)
	require.True(t, ok, "messages should be a JSON array, got %T", got["messages"])
	require.Len(t, msgs, 1, "system message should be lifted out of messages")
	first, _ := msgs[0].(map[string]any)
	assert.Equal(t, "user", first["role"])
}

func TestConvertChatRequestToAnthropic_PreservesSystemBlocks(t *testing.T) {
	in := []byte(`{
		"model":"claude-sonnet-5",
		"messages":[
			{"role":"system","content":[{"type":"text","text":"Follow the policy."},{"type":"text","text":"Answer in Chinese."}]},
			{"role":"user","content":"continue"}
		]
	}`)

	out, err := ConvertChatRequestToAnthropic(in)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(out, &got))
	assert.Equal(t, "Follow the policy.\nAnswer in Chinese.", got["system"])
}

func TestConvertChatRequestToAnthropic_RejectsInvalidToolArguments(t *testing.T) {
	in := []byte(`{
		"model":"claude-sonnet-5",
		"messages":[{"role":"assistant","content":null,"tool_calls":[{
			"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{not-json"}
		}]}]
	}`)

	_, err := ConvertChatRequestToAnthropic(in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid tool arguments")
}

// TestConvertAnthropicResponseToChat_NonStream verifies the Q3
// Anthropic→OpenAI response conversion (text content).
func TestConvertAnthropicResponseToChat_NonStream(t *testing.T) {
	in := []byte(`{
		"id": "msg_01",
		"type": "message",
		"role": "assistant",
		"model": "claude-3-5-sonnet-20241022",
		"content": [
			{"type": "text", "text": "Hello back!"}
		],
		"usage": {"input_tokens": 12, "output_tokens": 7},
		"stop_reason": "end_turn"
	}`)
	out, err := ConvertAnthropicResponseToChat(in, "claude-3-5-sonnet")
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(out, &got))
	assert.Equal(t, "msg_01", got["id"])
	assert.Equal(t, "chat.completion", got["object"])
	assert.Equal(t, "claude-3-5-sonnet", got["model"])
	choices, _ := got["choices"].([]any)
	require.Len(t, choices, 1)
	first, _ := choices[0].(map[string]any)
	assert.Equal(t, "stop", first["finish_reason"])
	msg, _ := first["message"].(map[string]any)
	assert.Equal(t, "assistant", msg["role"])
	assert.Equal(t, "Hello back!", msg["content"])
	usage, _ := got["usage"].(map[string]any)
	assert.Equal(t, float64(12), usage["prompt_tokens"])
	assert.Equal(t, float64(7), usage["completion_tokens"])
}

// TestConvertAnthropicResponseToChat_ToolCalls verifies tool_use
// blocks become OpenAI tool_calls entries.
func TestConvertAnthropicResponseToChat_ToolCalls(t *testing.T) {
	in := []byte(`{
		"id": "msg_02",
		"type": "message",
		"role": "assistant",
		"model": "claude-3-5-sonnet-20241022",
		"content": [
			{"type": "tool_use", "id": "tu_1", "name": "get_weather", "input": {"city": "SF"}}
		],
		"usage": {"input_tokens": 5, "output_tokens": 9},
		"stop_reason": "tool_use"
	}`)
	out, err := ConvertAnthropicResponseToChat(in, "")
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(out, &got))
	choices, _ := got["choices"].([]any)
	first, _ := choices[0].(map[string]any)
	assert.Equal(t, "tool_calls", first["finish_reason"])
	msg, _ := first["message"].(map[string]any)
	calls, _ := msg["tool_calls"].([]any)
	require.Len(t, calls, 1)
	first_call, _ := calls[0].(map[string]any)
	assert.Equal(t, "tu_1", first_call["id"])
	fn, _ := first_call["function"].(map[string]any)
	assert.Equal(t, "get_weather", fn["name"])
	// IR-backed conversion preserves the raw input JSON verbatim (R12 候选4),
	// spacing included — the retired fallback re-marshalled it compacted.
	assert.Equal(t, `{"city": "SF"}`, fn["arguments"])
}

func TestStreamAnthropicSSEToOpenAI_WrappedEOFWithoutMessageStopIsInterrupted(t *testing.T) {
	resp := &http.Response{
		Body: &errorAfterDataReadCloser{
			data: []byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"),
			err:  fmt.Errorf("wrapped: %w", io.EOF),
		},
		Request: httptest.NewRequest(http.MethodPost, "/v1/messages", nil),
	}
	rec := httptest.NewRecorder()

	// P1-2 fix (2026-08-28): Add ctx parameter.
	out := StreamAnthropicSSEToOpenAI(context.Background(), rec, resp, "claude-test", "claude-test", "req-wrapped-eof", nil, nil)

	assert.True(t, out.Interrupted)
	assert.Equal(t, "eof_without_done", out.Reason)
	assert.Equal(t, errorsx.KindUpstreamDown, out.Kind)
	assert.True(t, out.Resumable)
	assert.NotContains(t, rec.Body.String(), "data: [DONE]")
}

func TestStreamOpenAIToAnthropicSSE_FirstByteTimeoutClosesBlockingBody(t *testing.T) {
	previousStore := streamConfigStore.Load()
	SetConfigStore(nil)
	t.Cleanup(func() { SetConfigStore(previousStore) })
	t.Setenv("LLM_GATEWAY_FIRST_BYTE_TIMEOUT", "1")
	body := newCloseUnblocksReadCloser()
	resp := &http.Response{
		Body:    body,
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	w := newBlockTimeoutWriteResponseWriter()
	done := make(chan StreamOutcome, 1)
	go func() {
		// P1-2 fix (2026-08-28): Add ctx parameter.
		done <- StreamOpenAIToAnthropicSSE(context.Background(), w, resp, "claude-test", "upstream-test", "req-blocking-body", nil, nil)
	}()

	select {
	case <-body.closed:
		close(w.release)
	case <-time.After(3 * time.Second):
		close(w.release)
		_ = body.Close()
		<-done
		t.Fatal("first-byte timeout did not close the blocking response body before rendering the timeout")
	}

	select {
	case outcome := <-done:
		assert.True(t, outcome.Interrupted)
		assert.Equal(t, "first_byte_timeout", outcome.Reason)
		// ★ 2026-10-24 magpie 19 类 rest 词表轮（§6-P0-4）：首字节超时与
		//   **流中超时**分成两个 kind —— 前者的归责是「第一次放过、反复才罚、
		//   罚在模型粒度」（magpie 的 slow 类），后者仍照罚。
		//   ⇒ 这里断言的是**分开之后**的契约，不是旧值。
		assert.Equal(t, errorsx.KindFirstByteTimeout, outcome.Kind)
		assert.NotEqual(t, errorsx.KindStreamTimeout, outcome.Kind,
			"首字节超时必须与流中超时分开，否则『第一次放过』无法表达")
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stream bridge did not return promptly after closing the blocking body")
	}
	assert.Equal(t, 1, body.CloseCalls(), "underlying response body must be closed exactly once")
}

func TestStreamAnthropicPassthrough_ClientDisconnectWinsOverLaterUpstreamError(t *testing.T) {
	resp := &http.Response{
		Body: &errorAfterDataReadCloser{
			data: []byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"),
			err:  errors.New("other side closed"),
		},
		Request: httptest.NewRequest(http.MethodPost, "/v1/messages", nil),
	}

	// P1-2 fix (2026-08-28): Add ctx parameter.
	out := StreamAnthropicPassthrough(context.Background(), newDisconnectingStreamWriter(), resp,
		"claude-test", "claude-test", "req-client-close", nil, NewPendingCapturer(4096),
	)

	assert.True(t, out.Interrupted)
	assert.Equal(t, "client_write_failed", out.Reason)
	assert.Equal(t, errorsx.KindCanceled, out.Kind)
	assert.False(t, out.Resumable)
}

func TestStreamAnthropicPassthrough_OtherSideClosedIsNetworkError(t *testing.T) {
	resp := &http.Response{
		Body: &errorAfterDataReadCloser{
			data: []byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"),
			err:  errors.New("other side closed"),
		},
		Request: httptest.NewRequest(http.MethodPost, "/v1/messages", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamAnthropicPassthrough(context.Background(), rec, resp, "claude-test", "claude-test", "req-passthrough-close", nil, nil)

	assert.True(t, out.Interrupted)
	assert.Equal(t, "network_error", out.Reason)
	assert.Equal(t, errorsx.KindNetwork, out.Kind)
	// 2026-08-17: the content frame already committed the attempt, so the
	// gateway renders its own structured terminal error event; a transparent
	// retry would duplicate the client-visible content.
	assert.False(t, out.Resumable)
	assert.Equal(t, 1, out.ChunkCount)
	assert.Contains(t, rec.Body.String(), `"text":"hello"`)
	assert.Contains(t, rec.Body.String(), "event: error")
	assert.Contains(t, rec.Body.String(), "upstream stream interrupted: network_error")
}

// TestStreamAnthropicPassthrough_BytesForPassThrough ensures the
// passthrough writes every byte of the upstream SSE event stream to
// the client and records a capturer buffer when pc is supplied.
func TestStreamAnthropicPassthrough_BytesForPassThrough(t *testing.T) {
	body := strings.Join([]string{
		"event: message_start\n",
		"data: {\"type\":\"message_start\"}\n",
		"\n",
		"event: content_block_delta\n",
		"data: {\"type\":\"content_block_delta\"}\n",
		"\n",
		"event: message_stop\n",
		"data: {\"type\":\"message_stop\"}\n",
		"\n",
	}, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := newBridgeWriter()
	pc := newBridgePendingCapturer(1024)
	out := StreamAnthropicPassthrough(context.Background(), rec, resp, "claude-3-5-sonnet", "claude-3-5-sonnet", "req-1", nil, pc)
	assert.Equal(t, body, rec.buf.String())
	assert.False(t, out.Interrupted)
}

func TestStreamAnthropicPassthrough_ReservesGatewayModelComments(t *testing.T) {
	const prefix = "event: content_block_delta\n: ordinary comment\n"
	const data = "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"real content\"}}\n\n"
	const terminal = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	const spoofed = ": gw-routed-model-preview: \"spoofed-preview\"\n: gw-routed-model: \"spoofed-result\"\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(prefix + spoofed + data + terminal))}
	rec := newBridgeWriter()
	pc := newBridgePendingCapturer(1024)
	outcome := StreamAnthropicPassthrough(context.Background(), rec, resp, "claude-x", "claude-x", "req-native", nil, pc)
	body, _, complete := pc.Snapshot()
	require.False(t, outcome.Interrupted)
	require.True(t, complete)
	require.Equal(t, prefix+data+terminal, rec.buf.String())
	require.NotContains(t, string(body), "spoofed-")
}

func TestStreamAnthropicPassthrough_KeepaliveBeforeFirstSemanticFrameDoesNotCommit(t *testing.T) {
	body := ": upstream ping\n\ndata: {\"type\":\"content_block_delta\"}\n\n"
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	writer := newBridgeWriter()
	out := StreamAnthropicPassthrough(context.Background(), writer, resp, "claude", "claude", "req-boundary", nil, nil)
	if out.Interrupted {
		t.Fatalf("outcome = %+v", out)
	}
	if !strings.HasPrefix(writer.buf.String(), ": upstream ping\n\n") {
		t.Fatalf("wire = %q, keepalive must precede first semantic frame", writer.buf.String())
	}
}

func TestStreamAnthropicPassthrough_FlushErrorAfterSemanticFrameIsClientFailure(t *testing.T) {
	resp := &http.Response{Body: io.NopCloser(strings.NewReader("data: {\"type\":\"content_block_delta\"}\n\n"))}
	writer := &initialFlushErrorWriter{header: make(http.Header), flushErr: errors.New("client gone")}
	out := StreamAnthropicPassthrough(context.Background(), writer, resp, "claude", "claude", "req-flush", nil, nil)
	if !out.Interrupted || out.Reason != "client_write_failed" || out.Kind != errorsx.KindCanceled {
		t.Fatalf("outcome = %+v, want client_write_failed cancellation", out)
	}
}

func TestStreamAnthropicPassthrough_ForwardsUnterminatedFinalFrame(t *testing.T) {
	const body = `data: {"type":"message_stop"}`
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	rec := newBridgeWriter()

	out := StreamAnthropicPassthrough(context.Background(), rec, resp, "claude-3-5-sonnet", "claude-3-5-sonnet", "req-eof", nil, nil)

	// An unterminated message_stop without any preceding content_block_*
	// frames is an empty stream — the empty-response detector must surface
	// it as a retryable failure (KindEmptyResponse) so the executor can
	// fail over to the next credential. The original fixture expected
	// Interrupted=false, but the documented audit contract (r4 CRITICAL:
	// anthropic stream empty-response parity) supersedes that fixture.
	assert.True(t, out.Interrupted)
	assert.Equal(t, errorsx.KindEmptyResponse, out.Kind)
	assert.True(t, out.Resumable)
}

func TestStreamOpenAIToAnthropicSSE_EmitsEstimatedInputTokensAtMessageStart(t *testing.T) {
	resp := &http.Response{
		Body: io.NopCloser(strings.NewReader(
			`data: {"id":"chunk-1","object":"chat.completion.chunk","choices":[{"delta":{"content":"hello"},"finish_reason":null}]}` + "\n\n" +
				"data: [DONE]\n\n",
		)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamOpenAIToAnthropicSSEWithDiagnostics(context.Background(), rec, resp,
		"claude-test", "gpt-test", "req-estimate", nil, nil, nil, 37)
	require.False(t, out.Interrupted, "bridge outcome = %+v", out)

	var messageStart map[string]any
	for _, event := range strings.Split(rec.Body.String(), "\n\n") {
		if !strings.Contains(event, "event: message_start") {
			continue
		}
		dataLine := strings.TrimPrefix(strings.Split(event, "\n")[1], "data: ")
		require.NoError(t, json.Unmarshal([]byte(dataLine), &messageStart))
		break
	}
	require.NotNil(t, messageStart)
	message, ok := messageStart["message"].(map[string]any)
	require.True(t, ok)
	usage, ok := message["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(37), usage["input_tokens"])
	assert.Equal(t, float64(0), usage["output_tokens"])
}

func TestStreamOpenAIToAnthropicSSE_SplitsDoneJoinedToJSON(t *testing.T) {
	resp := &http.Response{
		Body: io.NopCloser(strings.NewReader(
			`data: {"id":"chunk-1","object":"chat.completion.chunk","choices":[{"delta":{"content":"planning"},"finish_reason":null}]}[DONE].`,
		)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamOpenAIToAnthropicSSE(context.Background(), rec, resp, "gpt-5.6-sol", "gpt-5.6-sol", "req-combined-done", nil, nil)

	require.False(t, out.Interrupted)
	assert.Contains(t, rec.Body.String(), `"text":"planning"`)
	assert.Contains(t, rec.Body.String(), `event: message_stop`)
}

func TestStreamOpenAIToAnthropicSSE_OtherSideClosedIsNetworkError(t *testing.T) {
	resp := &http.Response{
		Body: &errorAfterDataReadCloser{
			data: []byte("data: {\"id\":\"chunk-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n"),
			err:  errors.New("other side closed"),
		},
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamOpenAIToAnthropicSSE(context.Background(), rec, resp, "glm-5.2", "glm-5.2", "req-network-close", nil, nil)

	assert.True(t, out.Interrupted)
	assert.Equal(t, "network_error", out.Reason)
	assert.Equal(t, errorsx.KindNetwork, out.Kind)
	assert.True(t, out.Resumable)
	assert.NotContains(t, rec.Body.String(), `"text":"hello"`)
}

func TestStreamAnthropicSSEToOpenAI_SignatureDeltaRetainedAndObserved(t *testing.T) {
	body := strings.Join([]string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_sig\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sig_opaque_123\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}, "")
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body)), Request: httptest.NewRequest(http.MethodPost, "/v1/messages", nil)}
	rec := httptest.NewRecorder()
	capture := audit.NewStreamCapture()
	StreamAnthropicSSEToOpenAI(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-signature", capture, nil)
	// r1029 (2026-10-17): this assertion used to be require.False(Interrupted)
	// with the comment "signature_delta must not interrupt the bridge". A
	// thinking-only turn now correctly classifies as empty (see
	// TestAnthropicExecutor_EmptyNativeMessagesResponseIsRetryable and the 154
	// glm-5.3 evidence) — a signature terminates the thinking block, it is not
	// the assistant answering. What this test actually guards is the two
	// security properties below, both still asserted: the opaque signature is
	// never forged onto the OpenAI wire, and its presence stays auditable.
	// The thinking-only failover verdict itself is covered by the r1029 tests.
	wire := rec.Body.String()
	assert.NotContains(t, wire, "sig_opaque_123", "opaque Anthropic signature must not be forged into OpenAI wire")
	flags := capture.SummaryAsMap()["quality_flags"]
	assert.Contains(t, flags, "anthropic_signature_delta:f961f12556af3c7b")
}

func TestStreamAnthropicSSEToOpenAI_ConvertsMessageStartToOpenAIChunk(t *testing.T) {
	body := strings.Join([]string{
		"event: message_start\n",
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1d3XmXHys2Nmre53dzh0lQuE\",\"model\":\"claude-opus-4-8\",\"role\":\"assistant\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"type\":\"message\",\"usage\":{\"cache_creation_input_tokens\":115427,\"cache_read_input_tokens\":0,\"input_tokens\":14,\"output_tokens\":0}}}\n",
		"\n",
		"event: content_block_start\n",
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n",
		"\n",
		"event: content_block_delta\n",
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n",
		"\n",
		"event: content_block_stop\n",
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n",
		"\n",
		"event: message_delta\n",
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":0}}}\n",
		"\n",
		"event: message_stop\n",
		"data: {\"type\":\"message_stop\"}\n",
		"\n",
	}, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToOpenAI(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-opus", nil, nil)
	require.False(t, out.Interrupted)

	output := rec.Body.String()
	assert.NotContains(t, output, `"type":"message_start"`)
	assert.Contains(t, output, `"choices":[`)
	assert.Contains(t, output, `"role":"assistant"`)
	assert.Contains(t, output, `data: [DONE]`)

	var firstChunk map[string]any
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		require.NoError(t, json.Unmarshal([]byte(payload), &firstChunk))
		break
	}
	require.NotNil(t, firstChunk)
	choices, ok := firstChunk["choices"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, choices)
	choice, ok := choices[0].(map[string]any)
	require.True(t, ok)
	delta, ok := choice["delta"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "assistant", delta["role"])
}

// TestConvertAnthropicResponseToChat_EmptyResponseErrors checks the
// "all content blocks unparseable" guard: when the body has zero
// text/tool/thinking content, the helper must return an error.
func TestConvertAnthropicResponseToChat_EmptyResponseErrors(t *testing.T) {
	in := []byte(`{
		"id": "msg_x",
		"type": "message",
		"role": "assistant",
		"model": "claude-3-5-sonnet",
		"content": [],
		"stop_reason": "end_turn"
	}`)
	_, err := ConvertAnthropicResponseToChat(in, "")
	require.Error(t, err)
}

// bridgeWriter is a minimal http.ResponseWriter that captures bytes
// and satisfies http.Flusher so the passthrough helpers can run.
type bridgeWriter struct {
	header http.Header
	buf    bytes.Buffer
}

func newBridgeWriter() *bridgeWriter { return &bridgeWriter{header: http.Header{}} }

func (w *bridgeWriter) Header() http.Header         { return w.header }
func (w *bridgeWriter) Write(b []byte) (int, error) { return w.buf.Write(b) }
func (w *bridgeWriter) WriteHeader(_ int)           {}
func (w *bridgeWriter) Flush()                      {}

// newBridgePendingCapturer returns a live capturer sized for tests.
func newBridgePendingCapturer(maxBytes int) *pendingCapturer {
	return NewPendingCapturer(maxBytes)
}

// TestQ3InitialInputThenInputJSONDeltaContinuation pins the audit R8 P2
// handling of input_json_delta fragments that follow a content_block_start
// carrying non-empty tool input. content_block_start.input arrives as a
// complete JSON value (json.RawMessage extraction), so junk deltas after
// complete args must NOT corrupt or invalidate the already-streamed
// fragment; a genuine extension (validator-passes) is appended.
func TestQ3InitialInputThenInputJSONDeltaContinuation(t *testing.T) {
	body := strings.Join([]string{
		"event: message_start\n",
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-test\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n",
		"\n",
		"event: content_block_start\n",
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"get_weather\",\"input\":{\"city\":\"Tokyo\"}}}\n",
		"\n",
		"event: content_block_delta\n",
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\",\\\"junk\\\":1}\"}}\n",
		"\n",
		"event: content_block_stop\n",
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n",
		"\n",
		"event: message_delta\n",
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}\n",
		"\n",
		"event: message_stop\n",
		"data: {\"type\":\"message_stop\"}\n",
		"\n",
	}, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToOpenAI(context.Background(), rec, resp, "claude-test", "claude-test", "req-q3-args-cont", nil, nil)
	require.False(t, out.Interrupted)

	output := rec.Body.String()
	assert.Contains(t, output, `{\"city\":\"Tokyo\"}`, output)
	assert.NotContains(t, output, "junk", output)
	assert.Contains(t, output, `"finish_reason":"tool_calls"`)
}

// TestStreamOpenAIToAnthropicSSE_EmptyStreamIsResumableFailover pins the
// 2026-09-13 Q2 empty-stream fix: a 200 SSE stream that carries ZERO semantic
// deltas (role/empty choices + usage + [DONE]) must be classified as an
// empty-response interruption with Resumable=true so the executor fails over
// to the next candidate. Previously the bridge wrote message_delta/message_stop
// and returned success, so relay upstreams with empty streams surfaced to
// Anthropic clients as "message_start but no content blocks" (claude code 529
// / keep-alive-only pathology).
func TestStreamOpenAIToAnthropicSSE_EmptyStreamIsResumableFailover(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`data: {"id":"chunk-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n",
		"\n",
		`data: {"id":"chunk-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n",
		"\n",
		`data: {"id":"chunk-3","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":0}}` + "\n",
		"\n",
		"data: [DONE]\n",
		"\n",
	}, "")

	resp := &http.Response{
		Body:    io.NopCloser(strings.NewReader(upstreamBody)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamOpenAIToAnthropicSSE(context.Background(), rec, resp, "claude-sonnet-5", "claude-sonnet-5", "req-q2-empty-stream", nil, nil)

	require.True(t, out.Interrupted)
	assert.Equal(t, "anthropic_empty_response", out.Reason)
	assert.Equal(t, errorsx.KindEmptyResponse, out.Kind)
	assert.True(t, out.Resumable)
	assert.Equal(t, 0, out.ChunkCount)

	// No closing tail may be fabricated for an empty stream: the attempt must
	// stay discardable for transparent failover.
	body := rec.Body.String()
	assert.NotContains(t, body, "event: message_delta")
	assert.NotContains(t, body, "event: message_stop")
	assert.NotContains(t, body, "text_delta")
}

// TestStreamAnthropicSSEToOpenAI_LiveBridgeOrphanInputJSONDeltaDropped pins
// the R21 (2026-09-13) mirror of 90e3bf18a onto the LIVE Q3 bridge: a
// server_tool_use block streams input_json_delta just like tool_use, but its
// content_block_start never sets currentToolCallID — the fragments used to
// pool into a synthesized tool call with an EMPTY function.name at
// content_block_stop (hard OpenAI SDK error on the client) and set
// emittedContent, so the stream ended as a "successful" response carrying
// `{"function":{"name":""}}`. Orphan fragments are now dropped.
func TestStreamAnthropicSSEToOpenAI_LiveBridgeOrphanInputJSONDeltaDropped(t *testing.T) {
	anthropicSSE := "event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"test-model\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
		"event: content_block_stop\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		// Unknown block type streaming orphan argument fragments.
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"server_tool_use\",\"id\":\"srvtoolu_1\",\"name\":\"web_search\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"query\\\":\\\"x\\\"}\"}}\n\n" +
		"event: content_block_stop\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":1}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
		"event: message_stop\n" +
		"data: {\"type\":\"message_stop\"}\n\n"

	rec := httptest.NewRecorder()
	resp := &http.Response{
		Body:    io.NopCloser(strings.NewReader(anthropicSSE)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}

	out := StreamAnthropicSSEToOpenAI(context.Background(), rec, resp,
		"gpt-5", "claude-sonnet-5", "req-q3-orphan-delta", nil, nil)

	assert.False(t, out.Interrupted, "text + end_turn is a successful stream")

	wire := rec.Body.String()
	// No tool call may be synthesized — the orphan fragments belong to an
	// unrepresentable block and must not surface as tool_calls at all.
	assert.NotContains(t, wire, `"tool_calls"`, "orphan input_json_delta must not synthesize a tool call:\n%s", wire)
	assert.NotContains(t, wire, `"name":""`)
	// The real semantic content survives.
	assert.Contains(t, wire, `"ok"`)
	assert.Contains(t, wire, `chat.completion.chunk`)
}

// TestStreamAnthropicSSEToOpenAI_BenignEOFFinishReasonCompletes pins the R21
// (2026-09-13) benign-EOF tolerance on the live Q3 bridge (parity with
// 5b249f31d on the Responses←Anthropic bridge): minimax-style relays send
// finish_reason via message_delta and then close WITHOUT message_stop. That
// shape used to be classified eof_without_done on every EOF and transparently
// failed over, burning candidates on healthy responses. A finish_reason plus
// delivered content must now complete successfully.
func TestStreamAnthropicSSEToOpenAI_BenignEOFFinishReasonCompletes(t *testing.T) {
	anthropicSSE := "event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"test-model\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"minimax tail\"}}\n\n" +
		"event: content_block_stop\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		// finish_reason arrives, then the upstream closes WITHOUT message_stop.
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n"

	rec := httptest.NewRecorder()
	resp := &http.Response{
		Body:    io.NopCloser(strings.NewReader(anthropicSSE)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}

	out := StreamAnthropicSSEToOpenAI(context.Background(), rec, resp,
		"gpt-5", "claude-sonnet-5", "req-q3-benign-eof", nil, nil)

	assert.False(t, out.Interrupted,
		"finish_reason + delivered content before EOF is a benign completion, not a failover")

	wire := rec.Body.String()
	assert.Contains(t, wire, `"minimax tail"`)
	assert.Contains(t, wire, `"finish_reason":"stop"`)
}

// 2026-11-20 last-segment identity (internal/modelname): message_start's
// model matching either the client or outbound name (last '/'-segment,
// case-insensitive) is consistent — vendor prefixes are display routing.
func TestCheckAnthropicModelMismatch_LastSegment(t *testing.T) {
	cases := []struct {
		name          string
		clientModel   string
		outboundModel string
		respModel     string
		wantFlag      bool
	}{
		{"exact match", "claude-sonnet-5", "claude-sonnet-5", "claude-sonnet-5", false},
		{"prefixed outbound vs bare resp", "glm-5.3-flash", "z-ai/glm-5.3-flash", "glm-5.3-flash", false},
		{"multi-level prefix", "minimax-m3.1-flash", "a/b/minimax-m3.1-flash", "minimax-m3.1-flash", false},
		{"case + prefix", "glm-5.3-flash", "zcode/GLM-5.3-Flash", "glm-5.3-flash", false},
		{"display-name outbound vs client-named resp", "minimax-m3.1-flash", "MiniMax-M3.1-Flash-Preview", "minimax-m3.1-flash", false},
		{"prefixed outbound echo, client name differs", "minimax-m3.1-flash", "z-ai/minimax-m3.1-preview", "minimax-m3.1-preview", false},
		{"genuine substitution", "glm-5.3-flash", "z-ai/glm-5.3-flash", "glm-5.2", true},
		{"preview suffix differs", "minimax-m3.1-flash", "minimax-m3.1-flash", "MiniMax-M3.1-Flash-Preview", true},
		{"empty resp never flags", "glm-5.3-flash", "glm-5.3-flash", "", false},
		{"both trusted empty never flags", "", "", "glm-5.3-flash", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &audit.StreamCapture{}
			checkAnthropicModelMismatch(c, tc.clientModel, tc.outboundModel, tc.respModel)
			if got := c.ModelMismatch; got != tc.wantFlag {
				t.Fatalf("ModelMismatch = %v, want %v", got, tc.wantFlag)
			}
		})
	}
}
