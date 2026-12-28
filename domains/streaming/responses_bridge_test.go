package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResponsesScaffoldFinishInterruptedEmitsOnlyIncompleteTerminal pins the
// terminal contract used by integrity-breach bridge exits.
func TestResponsesScaffoldFinishInterruptedEmitsOnlyIncompleteTerminal(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         GateMode
		wantTerminal bool
	}{
		{name: "committed", mode: GateModeImmediate, wantTerminal: true},
		{name: "deferred", mode: GateModeBuffered, wantTerminal: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIResponses,
				NewSerializedStreamWriter(rec), GateOptions{Mode: tc.mode})
			scaffold := newResponsesScaffold(context.Background(), rec, rec, "req-integrity-terminal", "test-model")

			scaffold.finishInterrupted(gate, "partial output", "integrity_repeated_content", 3, 2)

			body := rec.Body.String()
			if tc.wantTerminal {
				assert.Equal(t, 1, strings.Count(body, "event: response.completed"))
				assert.Contains(t, body, `"status":"incomplete"`)
				assert.NotContains(t, body, `"status":"completed"`)
			} else {
				assert.NotContains(t, body, "event: response.completed")
			}
		})
	}
}

func TestStreamAnthropicSSEToResponses_FullFlow(t *testing.T) {
	upstreamBody := strings.Join([]string{
		// 1) message_start (input tokens)
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_upstream","model":"claude-opus-4-8","role":"assistant","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":0}}}` + "\n",
		"\n",
		// 2) content_block_start + delta (text)
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}` + "\n",
		"\n",
		// 3) content_block_stop
		"event: content_block_stop\n",
		`data: {"type":"content_block_stop","index":0}` + "\n",
		"\n",
		// 4) message_delta (output tokens + stop reason)
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}` + "\n",
		"\n",
		// 5) message_stop
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-123456789012345678", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// Initial scaffolding events must be present, in order.
	assert.Contains(t, body, "event: response.created")
	assert.Contains(t, body, "event: response.output_item.added")
	assert.Contains(t, body, "event: response.content_part.added")

	// Delta events must appear with response.output_text.delta.
	assert.Contains(t, body, "event: response.output_text.delta")
	assert.Contains(t, body, `"delta":"Hello "`)
	assert.Contains(t, body, `"delta":"world"`)

	// Closing events must appear.
	assert.Contains(t, body, "event: response.output_text.done")
	assert.Contains(t, body, "event: response.output_item.done")
	assert.Contains(t, body, "event: response.completed")

	// Accumulated text surfaces in response.output_text.done and response.completed.
	assert.Contains(t, body, `"text":"Hello world"`)

	// Usage flows into response.completed (input_tokens + output_tokens).
	assert.Contains(t, body, `"input_tokens":10`)
	assert.Contains(t, body, `"output_tokens":5`)
	assert.Contains(t, body, `"total_tokens":15`)

	// Status is "completed" since end_turn → stop.
	assert.Contains(t, body, `"status":"completed"`)

	// No raw Anthropic events leak to the client.
	assert.NotContains(t, body, "event: message_start")
	assert.NotContains(t, body, "event: message_delta")
	assert.NotContains(t, body, "event: message_stop")
	assert.NotContains(t, body, "event: content_block_delta")
	assert.NotContains(t, body, "event: content_block_start")
	assert.NotContains(t, body, `"object":"chat.completion.chunk"`)
}

// TestStreamAnthropicSSEToResponses_MaxTokensMapsToIncomplete verifies
// the Anthropic "max_tokens" finish reason surfaces as Responses API
// "incomplete" status (not "completed").
func TestStreamAnthropicSSEToResponses_MaxTokensMapsToIncomplete(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_x","model":"claude-opus-4-8","usage":{"input_tokens":10,"output_tokens":0}}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial..."}}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":100}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-trunc", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()
	assert.Contains(t, body, `"status":"incomplete"`,
		"max_tokens should map to incomplete status")
	assert.Contains(t, body, `"text":"partial..."`)
	assert.Contains(t, body, `"output_tokens":100`)
}

// TestStreamAnthropicSSEToResponses_ReasoningAndTerminal pins the
// **thinking-only** contract on the Anthropic→Responses leg.
//
// ★ 2026-12-22（12h 审计轮 · F3）口径订正：本用例原先钉的是「思考-only 的
// 回合也要渲染终态信封」（require.False(out.Interrupted) +
// response.reasoning_text.done）。那是 r1029 漏改处的行为 —— r1029
// （2026-10-17）已把「思考不是答案」这条判据改到 anthropic_bridge.go 两处，
// **Responses 桥是漏改处**：闸门（answerReached，思考帧归 FrameClassReasoning）
// 与桥（emittedContent，思考仍算内容）持**两套答案定义** ⇒ 闸门 withhold
// 终态帧、桥却判「有内容而成功」⇒ 客户端拿到半截流 + 网关记成功。
//
// ⇒ 现口径（与 chat 方言 r1207 同形）：思考-only ⇒ 判空
//
//	（anthropic_empty_response / Resumable=true）⇒ 整次尝试可丢弃、可透明
//	换候选 ⇒ **不渲染终态信封**；思考内容本身照旧写给客户端。
func TestStreamAnthropicSSEToResponses_ReasoningAndTerminal(t *testing.T) {
	upstreamBody := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"plan\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, upstreamBody) }))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude", "claude", "req-reasoning", nil, nil)

	// 思考-only ⇒ 判空、可恢复（可透明换候选）。
	require.True(t, out.Interrupted, "thinking-only stream must be judged empty: out=%+v", out)
	assert.Equal(t, "anthropic_empty_response", out.Reason)
	assert.Equal(t, errorsx.KindEmptyResponse, out.Kind)
	assert.True(t, out.Resumable, "thinking-only attempt must stay resumable: out=%+v", out)

	body := rec.Body.String()
	// 思考内容照旧写给客户端（thinking 通道是产品可见行为）。
	assert.Contains(t, body, "event: response.reasoning_text.delta")
	// 但**不得**渲染终态信封：没有答案的回合不能以「成功」收尾。
	assert.NotContains(t, body, "event: response.reasoning_text.done",
		"thinking-only stream must not render the reasoning terminal envelope")
	assert.NotContains(t, body, "event: response.completed",
		"thinking-only stream must not render a completed envelope")
}

// TestStreamAnthropicSSEToResponses_ReasoningThenAnswer pins the
// **不回归**面：思考 + 答案的回合照旧成功、照旧渲染终态信封。
func TestStreamAnthropicSSEToResponses_ReasoningThenAnswer(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"answer"}}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude", "claude", "req-reasoning-answer", nil, nil)

	require.False(t, out.Interrupted, "thinking+answer stream must succeed: out=%+v", out)
	body := rec.Body.String()
	assert.Contains(t, body, "event: response.reasoning_text.delta")
	assert.Contains(t, body, "event: response.reasoning_text.done")
	assert.Contains(t, body, "event: response.completed")
	assert.Contains(t, body, `"text":"answer"`)
}

// TestStreamAnthropicSSEToResponses_ToolUse verifies tool_use blocks
// surface as response.output_item.added + function_call_arguments.delta.
func TestStreamAnthropicSSEToResponses_ToolUse(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_t","usage":{"input_tokens":5,"output_tokens":0}}}` + "\n",
		"\n",
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_abc","name":"get_weather","input":{}}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"SF\"}"}}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-tool", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()
	assert.Contains(t, body, "event: response.output_item.added")
	assert.Contains(t, body, `"name":"get_weather"`)
	assert.Contains(t, body, `"type":"function_call"`)
	assert.Contains(t, body, "event: response.function_call_arguments.delta")
	assert.Contains(t, body, `\"city\":\"SF\"`)
}

// TestStreamAnthropicSSEToResponses_ToolUse_MultipleArgChunks covers
// the realistic Anthropic tool-use case where the JSON arguments are
// streamed across multiple input_json_delta events. Each subsequent
// delta must carry the SAME item_id (the tool_use id from the
// preceding content_block_start) so the Responses API client can
// correlate the partial arguments to the correct function call.
func TestStreamAnthropicSSEToResponses_ToolUse_MultipleArgChunks(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_multi","usage":{"input_tokens":5,"output_tokens":0}}}` + "\n",
		"\n",
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_multi_xyz","name":"get_weather","input":{}}}` + "\n",
		"\n",
		// First chunk of arguments
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}` + "\n",
		"\n",
		// Second chunk — this is where the IR parser leaves tc.ID empty,
		// so the bridge's toolCallIDs state must supply it.
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"Tokyo\"}"}}` + "\n",
		"\n",
		// Third chunk
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-multi", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// Find all function_call_arguments.delta data lines and extract
	// each one to verify they all carry the same item_id.
	lines := strings.Split(body, "\n")
	var argDeltas []string
	for i, line := range lines {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var parsed map[string]any
		if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
			continue
		}
		if parsed["type"] == "response.function_call_arguments.delta" {
			argDeltas = append(argDeltas, payload)
			_ = i // silence unused
		}
	}
	// 2026-11-11 占位符修正前这里有 3 个 delta（含 content_block_start 的
	// `{}` 占位符伪 delta）；占位符不再进入参数流后是 2 个真实片段
	//（第 3 个 chunk 的 partial_json 为空串，本就不发 delta）。
	// 本用例的判据是「多片段 + item_id 关联」，不是具体条数。
	require.GreaterOrEqual(t, len(argDeltas), 2,
		"expected at least 2 args delta events, got %d", len(argDeltas))

	// Every delta must carry the same item_id — that's the regression
	// test for the toolCallIDs bridge state.
	for i, payload := range argDeltas {
		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &parsed))
		itemID, _ := parsed["item_id"].(string)
		assert.Equal(t, "toolu_multi_xyz", itemID,
			"arg delta #%d item_id = %q, want toolu_multi_xyz (regression: bridge state must track id across chunks)", i, itemID)
	}
}

// TestStreamAnthropicSSEToResponses_ToolUse_SecondToolCall verifies
// that a second tool_use block (different Index) gets its own id
// tracked independently, and that the bridge doesn't confuse the two.
func TestStreamAnthropicSSEToResponses_ToolUse_SecondToolCall(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_m2","usage":{"input_tokens":5,"output_tokens":0}}}` + "\n",
		"\n",
		// First tool use — input is the partial JSON itself so the args
		// delta will carry the real arguments (not just "{}").
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_first","name":"get_weather","input":{}}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"SF\"}"}}` + "\n",
		"\n",
		// Second tool use — its content_block_start emits an empty
		// arguments delta, then the real args come through the delta.
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_second","name":"get_time","input":{}}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":\"UTC\"}"}}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-m2", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// Collect every function_call_arguments.delta event keyed by item_id.
	// (The bridge emits TWO events per tool: an empty one from the
	// content_block_start with input:{}, and a real one from the
	// content_block_delta with partial_json. We're interested in the
	// one that carries the real arguments.)
	lines := strings.Split(body, "\n")
	allDeltas := map[string][]string{}
	for _, line := range lines {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &parsed); err != nil {
			continue
		}
		if parsed["type"] == "response.function_call_arguments.delta" {
			itemID, _ := parsed["item_id"].(string)
			delta, _ := parsed["delta"].(string)
			allDeltas[itemID] = append(allDeltas[itemID], delta)
		}
	}

	// The FIRST tool gets two delta events (empty + "{"city":"SF"}").
	// The SECOND tool also gets two delta events (empty + "{"tz":"UTC"}").
	// We assert the LAST (non-empty) delta for each item_id is correctly
	// attributed.
	require.NotEmpty(t, allDeltas["toolu_first"], "first tool should have deltas")
	require.NotEmpty(t, allDeltas["toolu_second"], "second tool should have deltas")

	// The empty {} delta from content_block_start precedes the real one,
	// so the LAST delta carries the actual arguments.
	lastFirst := allDeltas["toolu_first"][len(allDeltas["toolu_first"])-1]
	lastSecond := allDeltas["toolu_second"][len(allDeltas["toolu_second"])-1]
	assert.Equal(t, `{"city":"SF"}`, lastFirst,
		"first tool's last delta should be its real args")
	assert.Equal(t, `{"tz":"UTC"}`, lastSecond,
		"second tool's last delta should be its real args")

	// Every delta MUST be attributed to the correct item_id (no
	// cross-contamination between the two tools).
	assert.Equal(t, `{"city":"SF"}`, allDeltas["toolu_first"][len(allDeltas["toolu_first"])-1],
		"toolu_first's last delta should be its real args")
	assert.Equal(t, `{"tz":"UTC"}`, allDeltas["toolu_second"][len(allDeltas["toolu_second"])-1],
		"toolu_second's last delta should be its real args")
	assert.NotContains(t, allDeltas["toolu_second"][len(allDeltas["toolu_second"])-1], "SF",
		"toolu_second should not have toolu_first's city value")
	assert.NotContains(t, allDeltas["toolu_first"][len(allDeltas["toolu_first"])-1], "UTC",
		"toolu_first should not have toolu_second's tz value")
}

// TestStreamAnthropicSSEToResponses_DropsOpenAIFormatData ensures that
// mislabeled upstream chunks (e.g. a proxy accidentally emitting OpenAI
// chunks on an Anthropic SSE stream) are dropped, not forwarded.
func TestStreamAnthropicSSEToResponses_DropsOpenAIFormatData(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_y","usage":{"input_tokens":1,"output_tokens":0}}}` + "\n",
		"\n",
		// Real Anthropic content_block that the bridge will translate and
		// emit to the Responses client — keeps emittedContent=true so the
		// empty-response detector does not fire on a fixture whose whole
		// purpose is testing the OpenAI-shape drop, not empty handling.
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}` + "\n",
		"\n",
		"event: content_block_stop\n",
		`data: {"type":"content_block_stop","index":0}` + "\n",
		"\n",
		// Mislabeled OpenAI chunk on the Anthropic event stream — must be
		// dropped by the bridge's OpenAI-shape detector.
		"event: message_delta\n",
		`data: {"id":"chatcmpl-leaked","object":"chat.completion.chunk","choices":[{"delta":{"content":"leaked"}}]}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-x", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()
	assert.NotContains(t, body, `"object":"chat.completion.chunk"`,
		"raw OpenAI-format data must never reach the Responses API client")
	assert.NotContains(t, body, `"leaked"`,
		"leaked content must not appear in the output stream")
}

// TestStreamOpenAIToResponsesSSE_FullFlow exercises the OpenAI upstream →
// Responses API path. Mirrors the Anthropic flow test for parity.
func TestStreamOpenAIToResponsesSSE_FullFlow(t *testing.T) {
	upstreamBody := strings.Join([]string{
		// OpenAI first chunk (role)
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n\n",
		// OpenAI text deltas
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Hi "},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"there"},"finish_reason":null}]}` + "\n\n",
		// Finish
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		// Usage chunk
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":null}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}` + "\n\n",
		// Sentinel
		`data: [DONE]` + "\n\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-openai-123456789012345678", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// Initial scaffolding.
	assert.Contains(t, body, "event: response.created")
	assert.Contains(t, body, "event: response.output_item.added")
	assert.Contains(t, body, "event: response.content_part.added")

	// Delta events.
	assert.Contains(t, body, "event: response.output_text.delta")
	assert.Contains(t, body, `"delta":"Hi "`)
	assert.Contains(t, body, `"delta":"there"`)

	// Closing events.
	assert.Contains(t, body, "event: response.output_text.done")
	assert.Contains(t, body, "event: response.output_item.done")
	assert.Contains(t, body, "event: response.completed")
	assert.Contains(t, body, `"text":"Hi there"`)
	assert.Contains(t, body, `"status":"completed"`)

	// Usage accumulated.
	assert.Contains(t, body, `"input_tokens":10`)
	assert.Contains(t, body, `"output_tokens":5`)
	assert.Contains(t, body, `"total_tokens":15`)

	// No raw OpenAI chunks leak (the converter must not forward data:).
	assert.NotContains(t, body, `"object":"chat.completion.chunk"`)
	assert.NotContains(t, body, `data: [DONE]`)
}

// TestStreamOpenAIToResponsesSSE_NoUsageStillFinishes ensures the bridge
// closes gracefully when upstream omits usage (some providers do this).
func TestStreamOpenAIToResponsesSSE_NoUsageStillFinishes(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","choices":[{"delta":{"content":"ok"}}]}` + "\n\n",
		`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		`data: [DONE]` + "\n\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-nou", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()
	assert.Contains(t, body, "event: response.completed")
	assert.Contains(t, body, `"text":"ok"`)
	assert.Contains(t, body, `"total_tokens":0`,
		"usage defaults to zero when upstream omits it")
}

func TestResponsesBridges_OtherSideClosedIsNetworkError(t *testing.T) {
	tests := []struct {
		name string
		data string
		run  func(http.ResponseWriter, *http.Response) StreamOutcome
	}{
		{
			name: "anthropic to responses",
			data: "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n",
			run: func(w http.ResponseWriter, resp *http.Response) StreamOutcome {
				return StreamAnthropicSSEToResponses(context.Background(), w, resp, "claude-test", "claude-test", "req-anthropic-close", nil, nil)
			},
		},
		{
			name: "openai to responses",
			data: "data: {\"id\":\"chunk-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n",
			run: func(w http.ResponseWriter, resp *http.Response) StreamOutcome {
				return StreamOpenAIToResponsesSSE(context.Background(), w, resp, "gpt-test", "gpt-test", "req-openai-close", nil, nil)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{
				Body:    &errorAfterDataReadCloser{data: []byte(tc.data), err: errors.New("other side closed")},
				Request: httptest.NewRequest(http.MethodPost, "/v1/stream", nil),
			}
			rec := httptest.NewRecorder()

			out := tc.run(rec, resp)

			assert.True(t, out.Interrupted)
			assert.Equal(t, "network_error", out.Reason)
			assert.Equal(t, errorsx.KindNetwork, out.Kind)
			assert.False(t, out.Resumable, "visible Responses output must not be replayed to another provider")
			assert.Greater(t, out.ChunkCount, 0)
			assert.Contains(t, rec.Body.String(), "hello")
			assert.Contains(t, rec.Body.String(), "response.completed")
			assert.Contains(t, rec.Body.String(), `"status":"incomplete"`)

		})
	}
}

func TestStreamOpenAIToResponsesSSE_SplitsDoneJoinedToJSON(t *testing.T) {
	resp := &http.Response{
		Body: io.NopCloser(strings.NewReader(
			`data: {"id":"chunk-1","object":"chat.completion.chunk","choices":[{"delta":{"content":"planning"},"finish_reason":null}]}[DONE].`,
		)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-5.6-sol", "gpt-5.6-sol", "req-combined-done", nil, nil)

	require.False(t, out.Interrupted)
	assert.Contains(t, rec.Body.String(), `"delta":"planning"`)
	assert.Contains(t, rec.Body.String(), "event: response.completed")
}

// TestStreamOpenAIToResponsesSSE_LengthMapsToIncomplete mirrors the
// Anthropic max_tokens → incomplete translation for the OpenAI path.
func TestStreamOpenAIToResponsesSSE_LengthMapsToIncomplete(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"partial"}}]}` + "\n\n",
		`data: {"choices":[{"delta":{},"finish_reason":"length"}]}` + "\n\n",
		`data: [DONE]` + "\n\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-trunc", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()
	assert.Contains(t, body, `"status":"incomplete"`)
	assert.Contains(t, body, `"text":"partial"`)
}

// TestResponsesScaffold_IDDerivation verifies the resp_/msg_ IDs follow
// the existing StreamResponsesSSE convention so client-side dedup tokens
// continue to work across the IR bridge rollout.
func TestResponsesScaffold_IDDerivation(t *testing.T) {
	rec := httptest.NewRecorder()
	s := newResponsesScaffold(context.Background(), rec, rec, "f3b1c4686b19651a6d5e6846ab54b2e7", "claude-opus-4-8")
	assert.Equal(t, "resp_f3b1c4686b19651a6d5e6846", s.respID,
		"respID = resp_ + requestID[:24]")
	// requestID[8:24] is 16 chars: "6b19651a6d5e6846"
	assert.Equal(t, "msg_6b19651a6d5e6846", s.msgID,
		"msgID = msg_ + requestID[8:24] (16 chars)")

	// Short requestID: full passthrough.
	s2 := newResponsesScaffold(context.Background(), rec, rec, "short-id", "gpt-4o")
	assert.Equal(t, "resp_short-id", s2.respID)
	assert.Equal(t, "msg_short-id", s2.msgID)

	// Empty requestID: deterministic placeholder.
	s3 := newResponsesScaffold(context.Background(), rec, rec, "", "gpt-4o")
	assert.Equal(t, "resp_no_request_id", s3.respID)
	assert.Equal(t, "msg_no_request_id", s3.msgID)
}

// TestMapAnthropicFinishReasonIRMapping pins the IR's
// Anthropic→OpenAI stop_reason translation by round-tripping
// Anthropic message_delta payloads through the IR parser and asserting
// the resulting StreamChunk.FinishReason is in OpenAI form. The bridge
// no longer maps explicitly (the IR layer does it during parse), so this
// test catches any drift between the IR's mapping and what the bridge
// expects to receive.
func TestMapAnthropicFinishReasonIRMapping(t *testing.T) {
	// Inline the IR's documented mapping for documentation purposes.
	// Keep in sync with internal/ir/stream.go:mapAnthropicFinishReasonToOpenAI.
	cases := []struct {
		anthropic string
		want      string
	}{
		{"end_turn", "stop"},
		{"tool_use", "tool_calls"},
		{"max_tokens", "length"},
		{"stop_sequence", "stop"},
		{"refusal", "content_filter"},
		{"unknown_future_reason", "stop"},
	}
	for _, c := range cases {
		// Build an Anthropic message_delta event matching the IR
		// parser's expected shape (type + delta + usage). The IR layer
		// rejects malformed message_delta events.
		payload := `{"type":"message_delta","delta":{"stop_reason":"` + c.anthropic + `"},"usage":{"output_tokens":0}}`
		chunk, err := ir.ParseAnthropicStreamEvent("message_delta", []byte(payload))
		if err != nil {
			t.Fatalf("parse failed for %q: %v", c.anthropic, err)
		}
		assert.Equal(t, c.want, chunk.FinishReason,
			"IR mapping %q (Anthropic message_delta → OpenAI finish_reason)", c.anthropic)
	}
}

// TestResponsesScaffold_RoundTrip ensures the initial and final events
// produced by the scaffold are valid JSON and contain the expected fields.
func TestResponsesScaffold_RoundTrip(t *testing.T) {
	rec := httptest.NewRecorder()
	s := newResponsesScaffold(context.Background(), rec, httptest.NewRecorder(), "f3b1c4686b19651a6d5e6846ab54b2e7", "claude-opus-4-8")
	s.writeInitialEvents()
	rec2 := httptest.NewRecorder()
	// Overwrite w to a fresh recorder so we capture only the final events.
	s2 := &responsesScaffold{
		w: rec2, flusher: rec2,
		requestID:   "f3b1c4686b19651a6d5e6846ab54b2e7",
		clientModel: "claude-opus-4-8",
		respID:      s.respID,
		msgID:       s.msgID,
		created:     s.created,
	}
	s2.writeFinalEvents("Hello world", "stop", "", 10, 5, 15)

	// Parse the closing response.completed event JSON.
	body := rec2.Body.String()
	require.Contains(t, body, "event: response.completed")

	// Find the data: line that follows response.completed.
	lines := strings.Split(body, "\n")
	var payload string
	for i, line := range lines {
		if strings.HasPrefix(line, "event: response.completed") {
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(lines[j], "data: ") {
					payload = strings.TrimPrefix(lines[j], "data: ")
					break
				}
			}
			break
		}
	}
	require.NotEmpty(t, payload, "response.completed data line not found")

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(payload), &parsed))
	assert.Equal(t, "response.completed", parsed["type"])
	respObj := parsed["response"].(map[string]any)
	assert.Equal(t, s.respID, respObj["id"])
	assert.Equal(t, "response", respObj["object"])
	assert.Equal(t, "completed", respObj["status"])

	usage := respObj["usage"].(map[string]any)
	assert.Equal(t, float64(10), usage["input_tokens"])
	assert.Equal(t, float64(5), usage["output_tokens"])
	assert.Equal(t, float64(15), usage["total_tokens"])

	output := respObj["output"].([]any)
	require.Len(t, output, 1)
	item := output[0].(map[string]any)
	assert.Equal(t, "message", item["type"])
	content := item["content"].([]any)
	require.Len(t, content, 1)
	part := content[0].(map[string]any)
	assert.Equal(t, "output_text", part["type"])
	assert.Equal(t, "Hello world", part["text"])
}

// TestStreamOpenAIToResponsesSSE_ToolCalls_MultipleArgChunks covers
// the OpenAI tool_calls streaming protocol where the tool id is sent
// only in the FIRST chunk and subsequent chunks carry only the
// incremental arguments. The bridge must track the id across chunks
// so every function_call_arguments.delta event references the same
// item_id (matching the Responses API contract).
func TestStreamOpenAIToResponsesSSE_ToolCalls_MultipleArgChunks(t *testing.T) {
	upstreamBody := strings.Join([]string{
		// First chunk: has id + name + empty args
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_xyz","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}` + "\n\n",
		// Subsequent chunks: incremental args only, no id
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"SF\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":""}}]},"finish_reason":"tool_calls"}]}` + "\n\n",
		`data: [DONE]` + "\n\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-oai-tool", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// Find all function_call_arguments.delta events. The bridge emits
	// exactly 2 deltas for our test data: one with `{"city":` and one
	// with `"SF"}`. Together they form the full arguments `{"city":"SF"}`.
	lines := strings.Split(body, "\n")
	var argDeltas []string
	for _, line := range lines {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &parsed); err != nil {
			continue
		}
		if parsed["type"] == "response.function_call_arguments.delta" {
			argDeltas = append(argDeltas, strings.TrimPrefix(line, "data: "))
		}
	}
	require.GreaterOrEqual(t, len(argDeltas), 2,
		"expected at least 2 args delta events, got %d", len(argDeltas))

	// Every delta must carry the same item_id.
	for i, payload := range argDeltas {
		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &parsed))
		itemID, _ := parsed["item_id"].(string)
		assert.Equal(t, "call_xyz", itemID,
			"arg delta #%d item_id = %q, want call_xyz (regression: bridge state must track id across chunks)",
			i, itemID)
	}

	// The first output_item.added event should also carry call_xyz as id.
	assert.Contains(t, body, `"id":"call_xyz"`,
		"first output_item.added should have tool call id call_xyz")

	// The concatenated delta text reconstructs the JSON args.
	var fullDelta strings.Builder
	for _, payload := range argDeltas {
		var parsed map[string]any
		_ = json.Unmarshal([]byte(payload), &parsed)
		if d, ok := parsed["delta"].(string); ok {
			fullDelta.WriteString(d)
		}
	}
	assert.Equal(t, `{"city":"SF"}`, fullDelta.String(),
		"concatenated deltas should form the full JSON arguments")
}

// TestStreamOpenAIToResponsesSSE_ArgFirstToolCallHeldUntilName pins the
// arg-first lazy opening: an upstream that streams argument fragments
// before the function name must not produce function_call_arguments.delta
// events before the item's response.output_item.added — the client would
// hold deltas for an item that was never opened, and the terminal nameless
// guard omits the call entirely (R-audit 2026-09-14 B-P1).
func TestStreamOpenAIToResponsesSSE_ArgFirstToolCallHeldUntilName(t *testing.T) {
	upstreamBody := strings.Join([]string{
		// Arg-first pathology: argument fragment arrives BEFORE the name.
		`data: {"id":"chatcmpl-argfirst","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"type":"function","function":{"arguments":"{\"city\":"}}]},"finish_reason":null}]}` + "\n\n",
		// Name (and id) arrive later.
		`data: {"id":"chatcmpl-argfirst","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_af","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-argfirst","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"SF\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-argfirst","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
		`data: [DONE]` + "\n\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-arg-first", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// The held fragment must never leak as a delta before the item is open.
	// Two output_item.added events exist (the synthetic message item at
	// stream start, the function_call item when the name arrives) — the
	// tool item's added is the LAST one on the wire.
	addedIdx := strings.LastIndex(body, "event: response.output_item.added")
	deltaIdx := strings.Index(body, "response.function_call_arguments.delta")
	require.NotEqual(t, -1, addedIdx, "terminal/wire must open the function_call item")
	require.NotEqual(t, -1, deltaIdx, "buffered prefix must be replayed once the name arrives")
	assert.Less(t, addedIdx, deltaIdx,
		"output_item.added (function_call) must precede the first arguments delta")

	// Concatenated deltas must reconstruct the full arguments, including
	// the held arg-first prefix.
	var fullDelta strings.Builder
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &parsed); err != nil {
			continue
		}
		if parsed["type"] == "response.function_call_arguments.delta" {
			if d, ok := parsed["delta"].(string); ok {
				fullDelta.WriteString(d)
			}
		}
	}
	assert.Equal(t, `{"city":"SF"}`, fullDelta.String(),
		"replayed prefix + post-name deltas must form the full JSON arguments")

	// Terminal envelope carries the completed named item with full args.
	assert.Contains(t, body, `"name":"get_weather"`)
	assert.Contains(t, body, `"arguments":"{\"city\":\"SF\"}"`)
	assert.Contains(t, body, `"status":"completed"`)
}

// TestStreamOpenAIToResponsesSSE_NamelessToolOnlyFailsOver pins the
// degenerate tool-only stream: a stream whose only tool call was held
// nameless emits nothing client-visible, so the bridge must surface the
// empty-response outcome (executor fails over) instead of writing a
// lying status=completed envelope with an empty output array
// (R-audit 2026-09-14 B-P2-3).
func TestStreamOpenAIToResponsesSSE_NamelessToolOnlyFailsOver(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl-nn","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_nn_r","type":"function","function":{"arguments":"{\"x\":1}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-nn","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
		`data: [DONE]` + "\n\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-nameless-only", nil, nil)
	assert.True(t, out.Interrupted, "fully-held stream must fail over, not fake success")
	assert.Equal(t, errorsx.KindEmptyResponse, out.Kind)

	body := rec.Body.String()
	assert.NotContains(t, body, `"status":"completed"`,
		"no false-success terminal may reach the wire")
	assert.NotContains(t, body, `"name":""`, "nameless item must not reach the wire")
}

// TestResponsesScaffoldWriteFinalEvents_AllNamelessDegradesToIncomplete pins
// the writeFinalEvents degenerate guard directly: an all-nameless toolStates
// map with no text/reasoning must produce an incomplete (not completed)
// terminal envelope (R-audit 2026-09-14 B-P2-3 defense-in-depth).
func TestResponsesScaffoldWriteFinalEvents_AllNamelessDegradesToIncomplete(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIResponses,
		NewSerializedStreamWriter(rec), GateOptions{Mode: GateModeImmediate})
	scaffold := newResponsesScaffold(context.Background(), rec, rec, "req-all-nameless", "test-model")
	args := strings.Builder{}
	args.WriteString(`{"x":1}`)
	scaffold.toolStates[0] = &responsesToolTerminalState{ID: "call_x", Arguments: args}

	scaffold.finishAttempt(gate, "", "tool_calls", 1, 2, 3)

	body := rec.Body.String()
	assert.Contains(t, body, `"status":"incomplete"`,
		"all-nameless tool stream must not be reported as a completed success")
	assert.NotContains(t, body, `"status":"completed"`)
	assert.NotContains(t, body, `"type":"function_call"`,
		"nameless call must be omitted from the terminal output")
}

// TestStreamAnthropicSSEToResponses_EmptyResponseFailOver verifies the
// audit-24h-20260828-r3 P1-B parity fix in the Phase E (Anthropic→
// Responses) translator: when upstream sends message_start + message_stop
// with ZERO content_block_* events and zero output tokens, the stream
// surfaces KindEmptyResponse so the executor fails over to the next
// candidate via streamInterruptedError{kind: KindEmptyResponse,
// resumable: true}, matching the raw passthrough detector at
// anthropic_passthrough_stream.go:147-178 and the Q3 detector at
// anthropic_to_openai_stream.go (audit-24h-20260828-r4 P1-C).
func TestStreamAnthropicSSEToResponses_EmptyResponseFailOver(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_resp_empty","model":"claude-opus-4-8","role":"assistant","content":[],"stop_reason":null,"usage":{"input_tokens":0,"output_tokens":0}}}` + "\n",
		"\n",
		// message_delta with output_tokens=0 — IR parser drops the 0 (see
		// anthropic_to_openai_stream.go:280), so the local outputTokens
		// stays at zero, triggering IsAnthropicStreamEmpty.
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":0}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		//nolint:errcheck // HTTP write error non-recoverable
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-resp-empty", nil, nil)

	if !out.Interrupted {
		t.Fatal("out.Interrupted should be true for an empty response stream")
	}
	if out.Reason != "anthropic_empty_response" {
		t.Errorf("out.Reason = %q, want anthropic_empty_response", out.Reason)
	}
	if out.Kind != errorsx.KindEmptyResponse {
		t.Errorf("out.Kind = %q, want %q", out.Kind, errorsx.KindEmptyResponse)
	}
	if !out.Resumable {
		t.Error("out.Resumable should be true so the executor tries the next candidate")
	}
}

// TestStreamAnthropicSSEToResponses_NonEmptyContent verifies that a
// stream with actual content_block_delta events is NOT flagged as empty.
func TestStreamAnthropicSSEToResponses_NonEmptyContent(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_resp_ok","model":"claude-opus-4-8","role":"assistant","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":0}}}` + "\n",
		"\n",
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}` + "\n",
		"\n",
		"event: content_block_stop\n",
		`data: {"type":"content_block_stop","index":0}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		//nolint:errcheck // HTTP write error non-recoverable
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-resp-ok", nil, nil)

	if out.Interrupted {
		t.Errorf("out.Interrupted = true for a non-empty stream, reason=%s", out.Reason)
	}
	if out.Kind != "" {
		t.Errorf("out.Kind should be empty for a successful non-empty stream, got %q", out.Kind)
	}
}

// TestStreamAnthropicSSEToResponses_BenignEOFEmitCompleted pins the
// 2026-09-13 fix: an upstream that closes the stream after finish_reason
// WITHOUT message_stop (minimax-style relays) is a successful stream — the
// client must still receive the terminal envelope (output_text.done /
// output_item.done / response.completed). Previously the benign-EOF branch
// returned a success outcome without finishAttempt, leaving Responses SDK
// clients (codex ≥0.80) on an unterminated stream.
func TestStreamAnthropicSSEToResponses_BenignEOFEmitCompleted(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_upstream","model":"claude-opus-4-8","role":"assistant","content":[],"stop_reason":null,"usage":{"input_tokens":7,"output_tokens":0}}}` + "\n",
		"\n",
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello benign eof"}}` + "\n",
		"\n",
		"event: content_block_stop\n",
		`data: {"type":"content_block_stop","index":0}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}` + "\n",
		"\n",
		// EOF here — NO message_stop.
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-opus-4-8", "claude-opus-4-8", "req-benign-eof-12345678901", nil, nil)

	// The stream is a SUCCESS — not interrupted — and must be terminated.
	require.False(t, out.Interrupted)

	body := rec.Body.String()
	assert.Contains(t, body, `"delta":"hello benign eof"`)
	assert.Contains(t, body, "event: response.output_text.done")
	assert.Contains(t, body, "event: response.output_item.done")
	assert.Contains(t, body, "event: response.completed")
	assert.Contains(t, body, `"text":"hello benign eof"`)
	assert.Contains(t, body, `"status":"completed"`)
	assert.Contains(t, body, `"input_tokens":7`)
	assert.Contains(t, body, `"output_tokens":3`)
}

// TestStreamOpenAIToResponsesSSE_EmptyStreamIsResumableFailover pins the R21
// (2026-09-13) Q2 empty-stream parity: the OpenAI→Responses bridge was the
// last of the six bridges without an empty gate. A clean upstream stream with
// ZERO semantic output (role/empty choices + usage + [DONE]) previously
// rendered a legal-but-empty response.completed and returned success, so the
// executor never failed over and Responses SDK clients saw an empty turn.
func TestStreamOpenAIToResponsesSSE_EmptyStreamIsResumableFailover(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl-e","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chatcmpl-e","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		`data: {"id":"chatcmpl-e","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":0}}` + "\n\n",
		"data: [DONE]\n\n",
	}, "")

	resp := &http.Response{
		Body:    io.NopCloser(strings.NewReader(upstreamBody)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/responses", nil),
	}
	rec := httptest.NewRecorder()

	out := StreamOpenAIToResponsesSSE(context.Background(), rec, resp, "gpt-4o", "gpt-4o", "req-resp-empty-stream", nil, nil)

	require.True(t, out.Interrupted)
	assert.Equal(t, "openai_empty_response", out.Reason)
	assert.Equal(t, errorsx.KindEmptyResponse, out.Kind)
	assert.True(t, out.Resumable, "empty upstream must stay transparently retryable")

	body := rec.Body.String()
	// No terminal envelope may be fabricated for an empty stream.
	assert.NotContains(t, body, "event: response.completed")
	assert.NotContains(t, body, "event: response.output_text.delta")
}

// TestStreamAnthropicSSEToResponses_ToolUse_EmptyInputPlaceholderNotArgs
// 复现 2026-11-11 211 生产事件（builtin.guard.tool_json_invalid）：
// 标准 Anthropic 流里 content_block_start.tool_use.input 恒为 `{}` 占位符，
// 真实参数经 input_json_delta 增量到达。此前 IR 解析器把 `{}` 原样放进
// ToolCalls[0].Arguments，responses 桥把它当首个参数片段发出并累计，
// 终态 function_call_arguments.done / output_item.done 的 arguments 变成
// `{}{"city":"Tokyo"}` —— 不是合法 JSON ⇒ 输出合规守卫 fail-closed 整流拦断
// （211 实测 label=__tool_json@<tool>，field_bytes=2+真实参数长度）。
// anthropic→chat 桥（anthropic_bridge.go，`!= "{}"` 守卫）从不犯这个错；
// 本用例把同一守卫钉进 responses 桥。
func TestStreamAnthropicSSEToResponses_ToolUse_EmptyInputPlaceholderNotArgs(t *testing.T) {
	upstreamBody := strings.Join([]string{
		"event: message_start\n",
		`data: {"type":"message_start","message":{"id":"msg_ph","usage":{"input_tokens":5,"output_tokens":0}}}` + "\n",
		"\n",
		// 标准 Anthropic 形状：input 为 `{}` 占位符，参数走 input_json_delta。
		"event: content_block_start\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_ph","name":"read","input":{}}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":"}}` + "\n",
		"\n",
		"event: content_block_delta\n",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"/tmp/a.go\"}"}}` + "\n",
		"\n",
		"event: message_delta\n",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}` + "\n",
		"\n",
		"event: message_stop\n",
		`data: {"type":"message_stop"}` + "\n",
		"\n",
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rec := httptest.NewRecorder()
	out := StreamAnthropicSSEToResponses(context.Background(), rec, resp, "claude-sonnet-5", "claude-sonnet-5", "req-placeholder", nil, nil)
	require.False(t, out.Interrupted)

	body := rec.Body.String()

	// 提取 function_call_arguments.done 的 arguments。
	var doneArgs, itemArgs string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var parsed map[string]any
		if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
			continue
		}
		switch parsed["type"] {
		case "response.function_call_arguments.done":
			doneArgs, _ = parsed["arguments"].(string)
		case "response.output_item.done":
			item, _ := parsed["item"].(map[string]any)
			if item != nil && item["type"] == "function_call" {
				itemArgs, _ = item["arguments"].(string)
			}
		}
	}
	wantArgs := `{"file_path":"/tmp/a.go"}`

	// ★ 门 1：done 帧的 arguments 必须恰好是 input_json_delta 片段的拼接
	//（不得带 `{}` 前缀）。此前实际值是 `{}{"file_path":"/tmp/a.go"}`。
	assert.Equal(t, wantArgs, doneArgs,
		"function_call_arguments.done.arguments 必须只含 input_json_delta 拼接值（占位符 {} 不得进入参数流）")
	// ★ 门 2：必须是合法 JSON —— 这是输出合规守卫（builtin.guard.tool_json_invalid）
	// 的判定输入；非法即整流被拦断。
	assert.True(t, json.Valid([]byte(doneArgs)),
		"done.arguments 不是合法 JSON ⇒ 会被 builtin.guard.tool_json_invalid 拦断: %q", doneArgs)
	// ★ 门 3：终态 output_item.done 的 function_call.arguments 同一累计器，同判。
	assert.Equal(t, wantArgs, itemArgs)
	assert.True(t, json.Valid([]byte(itemArgs)))

	// ★ 门 4：占位符不得作为参数增量发出去（客户端会把 delta 拼进同一文档）。
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var parsed map[string]any
		if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
			continue
		}
		if parsed["type"] == "response.function_call_arguments.delta" {
			delta, _ := parsed["delta"].(string)
			assert.NotEqual(t, "{}", delta,
				"占位符 {} 不得作为参数 delta 发出（会被客户端拼进参数文档造成同样的非法 JSON）")
		}
	}
}
