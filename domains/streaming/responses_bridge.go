package streaming

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/internal/emptyoutcome"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
	"github.com/kaixuan/llm-gateway-go/internal/tooldialect"
)

// toolArgumentsJSON 返回 tool call **终态**的 arguments 字串。
//
// ★ 2026-11-11 审计 F-A1（★ 本轮**实测复现**的**回归**）：★ 根修 `9381d13a4` 把
// ★★ anthropic `content_block_start` 里的 `{}` **占位符**排除掉（★ internal/ir/stream.go:587）
// ★★ ⇒ ★★ **零参工具调用**（★ 上游只发 `input:{}`、★ 不发 `input_json_delta`）
// ★★ 的终态 arguments 就变成 **空串** ⇒ ★★ `json.Valid("")` = **false**
// ★★ ⇒ ★★ 客户端 `JSON.parse(arguments)` 抛错 ⇒ ★★ **工具不可用**
// ★★ ⇒ ★★ 而**修复前**同一输入得到的是 `"{}"`（★ 合法 JSON）★★ ⇒ ★★ 这是本轮引入的**回归**。
// ★★ ⇒ ★★ 且守卫生不了它：★ `domains/hooks/outputcompliance` 对空串直接 `continue`。
// ⇒ ★★ 修法：★ 终态累计为空时**回落 `"{}"`**（★ 合法 JSON、★ 与修复前**逐字一致**）。
//
// 2026-11-11 审计第二轮（Slice 1 尾巴收口）：占位符回声剥离 + 零参回落是
// anthropic wire 参数流语义的**终态投影**，语义单点化到 tooldialect
// （Dialect.TerminalArguments）—— 本函数曾是该语义的第 4 份内联拷贝
// （ir 解析器 / chat 桥 / 方言本身之外）。行为逐字保持。
func toolArgumentsJSON(arguments string) string {
	return tooldialect.ForProtocol(tooldialect.ProtocolAnthropicMessages).TerminalArguments(arguments)
}

// Phase E (2026-07-01): Responses API SSE bridges. Two orchestrators that
// read upstream SSE in their native wire format, lift chunks into the IR
// StreamChunk superset via the IR parsers, then emit Responses API SSE
// via the IR Responses serializer.
//
// This replaces the hand-written chunk-shape translation previously
// living in domains/streaming/responses_stream.go:StreamResponsesSSE,
// which only handled the OpenAI→Responses case and routed through
// params.StreamWrapper (silently bypassed when upstream was
// anthropic-messages). The new bridges cover all four upstream↔client
// direction pairs in the IR matrix:
//
//	Anthropic SSE ──→ IR ──→ Responses API SSE  (this file)
//	OpenAI SSE    ──→ IR ──→ Responses API SSE  (this file)
//
// Initial/final event scaffolding (response.created,
// response.output_item.added, response.content_part.added,
// response.output_text.done, response.output_item.done,
// response.completed) is owned by these orchestrators; the IR
// SerializeResponses method emits per-chunk events only.

// responsesScaffold holds the IDs and writer state shared by both
// orchestrators. Created once per stream, used until response.completed.
const (
	// These limits keep a malformed or unusually verbose upstream stream from
	// retaining unbounded data while the bridge waits for its terminal event.
	maxResponsesBridgeTextBytes          = 4 * 1024 * 1024
	maxResponsesBridgeToolArgumentsBytes = 1 * 1024 * 1024
)

// errResponsesTerminalWrite signals that at least one terminal SSE event
// failed to reach the wire (or capturer) — callers must not latch the
// attempt gate on a half-written terminal.
var errResponsesTerminalWrite = errors.New("responses terminal write failed")

type responsesToolTerminalState struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

// responsesToolHold implements arg-first lazy opening for the Responses
// bridges, mirroring the pendingArgs hold in anthropic_stream.go: an
// argument fragment whose function name has not arrived yet must never
// reach the client as response.function_call_arguments.delta. The item
// would dangle without a prior response.output_item.added (the serializer
// only opens an item once Name is known) and the terminal nameless guard
// would then omit the call entirely, leaving the client holding unusable
// deltas for an item that never existed. Fragments are buffered per tool
// index (bounded) and replayed as the first delta when the name arrives.
type responsesToolHold struct {
	opened  map[int]bool
	pending map[int]string
}

func newResponsesToolHold() *responsesToolHold {
	return &responsesToolHold{opened: make(map[int]bool), pending: make(map[int]string)}
}

// adjust rewrites one tool-call delta in place so serialization stays
// consistent with what the client has already seen. Returns false when the
// buffered prefix would exceed the tool-argument bound (caller aborts with
// conversionOverflow, matching the bounded-accumulator discipline).
func (h *responsesToolHold) adjust(tc *ir.StreamToolCallDelta) bool {
	if tc.Name != "" {
		if !h.opened[tc.Index] {
			h.opened[tc.Index] = true
			if pending := h.pending[tc.Index]; pending != "" {
				tc.Arguments = pending + tc.Arguments
			}
			delete(h.pending, tc.Index)
		}
		return true
	}
	if tc.Arguments == "" || h.opened[tc.Index] {
		return true
	}
	combined := h.pending[tc.Index] + tc.Arguments
	if len(combined) > maxResponsesBridgeToolArgumentsBytes {
		return false
	}
	h.pending[tc.Index] = combined
	tc.Arguments = ""
	return true
}

type responsesScaffold struct {
	ctx         context.Context
	w           http.ResponseWriter
	flusher     http.Flusher
	requestID   string
	clientModel string

	respID  string // "resp_" + requestID-derived suffix
	msgID   string // "msg_" + requestID-derived suffix
	created int64  // unix timestamp

	// Terminal state is kept separately from wire emission so reasoning and
	// tool-call streams are represented in the final Responses envelope too.
	reasoningText strings.Builder
	toolStates    map[int]*responsesToolTerminalState

	// 2026-11-13 方案A: 跟踪reasoning vs content字节数,用于判定reasoning-only场景
	// 以支持延迟commit,允许网关层failover。
	// reasoningBytes记录reasoning内容字节数
	// contentBytes记录非reasoning的实际输出字节数(text content + tool calls)
	reasoningBytes int
	contentBytes   int

	// wireToolIndex memoizes upstream tool-call index (OpenAI tool_calls[].index
	// or Anthropic content_block index) → Responses output_index. The
	// pre-declared message item owns output_index 0, so tool items are assigned
	// 1,2,… on first sight: the Responses contract keys every item by its
	// position in the output array, and emitting a function_call at the
	// message's index 0 collides two distinct items on the wire.
	wireToolIndex   map[int]int
	nextWireToolIdx int

	// pc is the optional pending capturer so initial/final envelope events
	// are still recorded when the client has already gone away (Track C C5).
	pc *pendingCapturer
	// clientWriter latches the disconnected state so the scaffold stops
	// hitting a closed client connection while still appending to pc.
	clientWriter *clientStreamWriter
}

// newResponsesScaffold derives the deterministic response/msg IDs from the
// request ID, mirroring the convention previously in StreamResponsesSSE.
// Keeping IDs stable means client-side dedup / replay tokens continue to
// work across the IR bridge rollout.
func newResponsesScaffold(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, requestID, clientModel string) *responsesScaffold {
	respID := "resp_"
	msgID := "msg_"
	if len(requestID) > 24 {
		respID += requestID[:24]
		msgID += requestID[8:24]
	} else if requestID != "" {
		respID += requestID
		msgID += requestID
	} else {
		respID += "no_request_id"
		msgID += "no_request_id"
	}
	return &responsesScaffold{
		ctx:             ctx,
		w:               w,
		flusher:         flusher,
		requestID:       requestID,
		clientModel:     clientModel,
		respID:          respID,
		msgID:           msgID,
		created:         time.Now().Unix(),
		toolStates:      make(map[int]*responsesToolTerminalState),
		wireToolIndex:   make(map[int]int),
		nextWireToolIdx: 1, // 0 belongs to the pre-declared message item
	}

}

func (s *responsesScaffold) attachCapturer(pc *pendingCapturer, cw *clientStreamWriter) {
	s.pc = pc
	s.clientWriter = cw
}

// appendResponsesBounded appends only while the bridge's terminal-state
// accumulator remains within its local bound. The caller turns false into a
// conversion outcome; it must never silently emit a truncated terminal value.
func appendResponsesBounded(builder *strings.Builder, value string, limit int) bool {
	if builder == nil || len(value) > limit-builder.Len() {
		return false
	}
	builder.WriteString(value)
	return true
}

// responsesDeltaFits checks accumulator capacity before the corresponding
// Responses SSE delta is written. This prevents a client-visible delta from
// being omitted from the terminal response after an overflow is detected.
func responsesDeltaFits(scaffold *responsesScaffold, fullText *strings.Builder, chunk *ir.StreamChunk) bool {
	if scaffold == nil || fullText == nil || chunk == nil || chunk.Delta == nil {
		return true
	}
	delta := chunk.Delta
	if len(delta.Content) > maxResponsesBridgeTextBytes-fullText.Len() ||
		len(delta.ReasoningContent) > maxResponsesBridgeTextBytes-scaffold.reasoningText.Len() {
		return false
	}
	for _, tc := range delta.ToolCalls {
		state := scaffold.toolStates[tc.Index]
		used := 0
		if state != nil {
			used = state.Arguments.Len()
		}
		if len(tc.Arguments) > maxResponsesBridgeToolArgumentsBytes-used {
			return false
		}
	}
	return true
}

// renumberToolOutputIndexes rewrites chunk.Delta.ToolCalls[i].Index from the
// upstream tool-call index to the scaffold-assigned Responses output_index.
// Call it before ANY scaffold state keyed by the index (fit check, hold,
// toolCallIDs, toolStates) so every emission site — output_item.added,
// function_call_arguments.delta/.done, output_item.done, the final envelope —
// agrees on one numbering where tool items never collide with the message
// item at output_index 0.
func (s *responsesScaffold) renumberToolOutputIndexes(chunk *ir.StreamChunk) {
	if s == nil || chunk == nil || chunk.Type != ir.ChunkTypeDelta || chunk.Delta == nil {
		return
	}
	for i := range chunk.Delta.ToolCalls {
		upstream := chunk.Delta.ToolCalls[i].Index
		wire, ok := s.wireToolIndex[upstream]
		if !ok {
			wire = s.nextWireToolIdx
			s.nextWireToolIdx++
			s.wireToolIndex[upstream] = wire
		}
		chunk.Delta.ToolCalls[i].Index = wire
	}
}

// writeSSEEvent writes a single Responses API SSE event. When pc is
// attached, the same bytes are appended to the capturer so the envelope
// survives a client disconnect.
func (s *responsesScaffold) writeSSEEvent(event string, payload any) bool {
	data, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	line := fmt.Sprintf("event: %s\ndata: %s\n\n", event, data)
	ok := true
	if s.clientWriter != nil {
		ok = s.clientWriter.write(line)
	} else {
		ok = safeWriteSSE(s.ctx, s.w, line)
	}
	if s.pc != nil {
		s.pc.append(line)
	}
	return ok
}

// writeInitialEvents emits the Responses API opening sequence so SDK
// clients see a well-formed response envelope from the first event.
func (s *responsesScaffold) writeInitialEvents() {
	s.writeSSEEvent("response.created", map[string]any{
		"type": "response.created", "response": map[string]any{
			"id": s.respID, "object": "response", "created_at": s.created,
			"model": s.clientModel, "status": "in_progress", "output": []any{},
		},
	})
	s.writeSSEEvent("response.output_item.added", map[string]any{
		"type": "response.output_item.added", "output_index": 0,
		"item": map[string]any{"type": "message", "id": s.msgID, "status": "in_progress", "role": "assistant", "content": []any{}},
	})
	s.writeSSEEvent("response.content_part.added", map[string]any{
		"type": "response.content_part.added", "item_id": s.msgID, "output_index": 0,
		"content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
	})
}

// finishAttempt writes the terminal Responses events unless the attempt
// commit gate still holds an uncommitted attempt (survival deferred mode) —
// in that case the coordinator owns the final protocol rendering and the
// bridge must return a structured outcome only (doc 18 §9.3).
func (s *responsesScaffold) finishAttempt(gate *AttemptCommitGate, fullText, finishReason string, inputTokens, outputTokens, totalTokens int) {
	if !gate.MayWriteTerminal() {
		// A detached client may leave a buffered gate uncommitted even though the
		// upstream completed normally. The pending capturer still needs a complete
		// replay body; clientStreamWriter suppresses the dead network write.
		if s.pc == nil || s.clientWriter == nil || !s.clientWriter.clientDisconnected {
			return
		}
		// Detached-client replay path: the envelope goes only into the
		// pending capturer, never onto the wire. The coordinator keeps
		// terminal ownership — do NOT latch the gate here.
		s.writeFinalEvents(fullText, finishReason, "", inputTokens, outputTokens, totalTokens)
		return
	}
	// audit #2: the protocol terminal reached the wire through a committed
	// gate — latch it so the survival coordinator's renderTerminal cannot
	// append a second terminal (completed + response.failed).
	// R34 (2026-09-17 audit): latch only on a successful write, matching the
	// interrupted-tail contract (18933bc6c) — a failed wire write must keep
	// the coordinator's fallback authority instead of swallowing both
	// terminals.
	if s.writeFinalEvents(fullText, finishReason, "", inputTokens, outputTokens, totalTokens) == nil {
		gate.MarkTerminalRendered()
	}
}

func (s *responsesScaffold) finishInterrupted(gate *AttemptCommitGate, fullText, reason string, inputTokens, outputTokens int) {
	if !gate.MayWriteTerminal() {
		return
	}
	// audit #11: the interruption reason is already in hand here — pass it
	// through so response.completed carries incomplete_details.reason instead
	// of a bare "length" finish. "length" stays the default finish form.
	// R34: same success-gated latch as finishAttempt above.
	if s.writeFinalEvents(fullText, "length", reason, inputTokens, outputTokens, inputTokens+outputTokens) == nil {
		// audit #2: latch the committed terminal (see finishAttempt).
		gate.MarkTerminalRendered()
	}
}

// writeFinalEvents emits response.output_text.done, response.output_item.done,
// and response.completed with aggregated usage. fullText is the
// accumulated visible text from all delta chunks. finishReason is the
// raw OpenAI-form value ("stop" | "length" | "tool_calls" | ""); status
// is the Responses API form ("completed" | "incomplete").
// openaiFinishReasonIsError reports finish_reason values that signal abnormal
// termination on OpenAI-compatible providers (content_filter/refusal and
// GLM-style network_error/sensitive). These must not surface as a successful
// "completed" terminal envelope.
//
// Wave4-D3 (2026-09-22): backed by the single errorsx vendor-channel table.
// Compared with the previous local set this ADDS the GLM
// model_context_window_exceeded and context_length_exceeded values (the
// non-stream path and the OpenAI→Anthropic bridge already interrupted on
// them — a context-window-aborted stream must not render a bogus
// "completed") plus the failure-channel misspelling tolerance.
func openaiFinishReasonIsError(fr string) bool {
	_, ok := errorsx.FinishReasonAbnormalKind(fr)
	return ok
}

// writeFinalEvents emits response.output_text.done, response.output_item.done,
// and response.completed with aggregated usage. fullText is the
// accumulated visible text from all delta chunks. finishReason is the
// raw OpenAI-form value ("stop" | "length" | "tool_calls" | ""); status
// is the Responses API form ("completed" | "incomplete").
// R34: returns nil only when every terminal event was written successfully —
// callers latch the attempt gate on that (see finishAttempt/finishInterrupted).
func (s *responsesScaffold) writeFinalEvents(fullText, finishReason, incompleteReason string, inputTokens, outputTokens, totalTokens int) error {
	writeErr := error(nil)
	emit := func(event string, payload any) {
		if !s.writeSSEEvent(event, payload) {
			writeErr = errResponsesTerminalWrite
		}
	}
	status := "completed"
	if finishReason == "length" || openaiFinishReasonIsError(finishReason) {
		status = "incomplete"
	}

	// Close every semantic stream explicitly. A tool-only (or mixed) response
	// must not be represented as a message-only response in the terminal
	// envelope. Keep the legacy message item for text/reasoning streams.
	if s.reasoningText.Len() > 0 {
		emit("response.reasoning_text.done", map[string]any{
			"type": "response.reasoning_text.done", "item_id": s.msgID,
			"output_index": 0, "content_index": 0, "text": s.reasoningText.String(),
		})
	}
	indices := make([]int, 0, len(s.toolStates))
	for index := range s.toolStates {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	emittedToolItems := 0
	for _, index := range indices {
		state := s.toolStates[index]
		if state == nil {
			continue
		}
		// Unified empty-name rejection: a terminal function_call item
		// without a name is not a legal Responses API output item. The
		// deltas were still streamed (fragments), but the terminal
		// envelope omits the unfulfilled call.
		if state.Name == "" {
			continue
		}
		emittedToolItems++
		// 2026-10-13 (r1023): the output_item.done EVENT's function_call item
		// must carry the literal status "completed" — the AI-SDK / ZCode client
		// validates this field with a Zod literal and hard-fails the stream on
		// any other value (a length-truncated tool call therefore killed the
		// whole response client-side). Truncation stays observable through the
		// top-level status + incomplete_details on the final envelope.
		item := map[string]any{
			"type": "function_call", "id": state.ID, "call_id": state.ID,
			"name": state.Name, "arguments": toolArgumentsJSON(state.Arguments.String()), "status": "completed",
		}
		emit("response.function_call_arguments.done", map[string]any{
			"type": "response.function_call_arguments.done", "item_id": state.ID,
			"output_index": index, "call_id": state.ID, "name": state.Name,
			"arguments": toolArgumentsJSON(state.Arguments.String()),
		})
		emit("response.output_item.done", map[string]any{
			"type": "response.output_item.done", "output_index": index, "item": item,
		})
	}

	// Preserve the historical message terminal events for ordinary and mixed
	// streams, but omit the synthetic message for a tool-only response.
	hasMessage := len(indices) == 0 || fullText != "" || s.reasoningText.Len() > 0
	// Degenerate-stream guard: if every tool item was dropped by the
	// nameless guard and the stream carries no text or reasoning, a
	// status=completed envelope with an empty output array would be a
	// false success — the upstream did emit (suppressed) content. Downgrade
	// to incomplete so clients can retry or fail over instead of treating
	// the empty response as a trustworthy result.
	if len(indices) > 0 && emittedToolItems == 0 && fullText == "" && s.reasoningText.Len() == 0 {
		status = "incomplete"
	}
	if hasMessage {
		emit("response.output_text.done", map[string]any{
			"type": "response.output_text.done", "item_id": s.msgID,
			"output_index": 0, "content_index": 0, "text": fullText,
		})
		emit("response.output_item.done", map[string]any{
			"type": "response.output_item.done", "output_index": 0,
			"item": map[string]any{
				"type": "message", "id": s.msgID, "status": status,
				"role": "assistant", "content": []map[string]any{
					{"type": "output_text", "text": fullText, "annotations": []any{}},
				},
			},
		})
	}

	// ⚠️ 2026-10-13 12h 审计轮（P1）修正：终态信封的 output 必须与上面事件
	// 宣告的 output_index **同序**。
	//
	// 此前是「工具在前、message 在后」：事件宣告 message=0、工具=1..N，
	// 而信封里工具占了 0..N-1、message 落在末尾 ⇒ 按位置取项的客户端
	// 在混合流上整体错位 N 格。
	//
	// 实测（r1023 复现，文本 + 2 个工具）：事件 message=0/call_a=1/call_b=2，
	// 信封 output=[call_a, call_b, message] ⇒ 位置 0,1,2，message 落在 2。
	output := make([]map[string]any, 0, len(indices)+1)
	if hasMessage {
		output = append(output, map[string]any{
			"type": "message", "id": s.msgID, "status": status, "role": "assistant",
			"content": []map[string]any{{"type": "output_text", "text": fullText, "annotations": []any{}}},
		})
	}
	for _, index := range indices {
		state := s.toolStates[index]
		if state == nil {
			continue
		}
		// Unified empty-name rejection: keep response.completed.output in
		// lockstep with the output_item.done events above.
		if state.Name == "" {
			continue
		}
		output = append(output, map[string]any{
			"type": "function_call", "id": state.ID, "call_id": state.ID,
			"name": state.Name, "arguments": toolArgumentsJSON(state.Arguments.String()), "status": status,
		})
	}
	completed := map[string]any{
		"type": "response.completed", "response": map[string]any{
			"id": s.respID, "object": "response", "created_at": s.created,
			"model": s.clientModel, "status": status, "output": output,
			"usage": map[string]any{"input_tokens": inputTokens, "output_tokens": outputTokens, "total_tokens": totalTokens},
		},
	}
	// audit #11: a status=incomplete envelope without incomplete_details is a
	// protocol gap — Responses SDK clients contract on the reason. Prefer the
	// caller-supplied interruption reason; otherwise map the finish reason
	// ("length" → "max_output_tokens" etc.). Omit the field when no explicit
	// cause is known.
	if status == "incomplete" {
		if incompleteReason == "" {
			incompleteReason = ir.MapFinishReasonToResponsesIncompleteReason(finishReason)
		}
		if incompleteReason != "" {
			completed["incomplete_details"] = map[string]any{"reason": incompleteReason}
		}
	}
	emit("response.completed", completed)
	return writeErr
}

// StreamAnthropicSSEToResponses reads Anthropic SSE upstream and writes
// OpenAI Responses API SSE to the client. Mirrors the architecture of
// StreamAnthropicSSEToOpenAI (anthropic_bridge.go:201) but emits
// `event: response.output_text.delta` instead of `data: {...choices...}`.
//
// Wire invariants:
//   - Never forward raw `event: message_start` or
//     `event: content_block_delta` payloads — Responses API clients
//     validate each event against the Responses schema.
//   - The opening `response.created` / `response.output_item.added` /
//     `response.content_part.added` sequence must precede the first
//     delta; the closing `response.output_text.done` /
//     `response.output_item.done` / `response.completed` sequence must
//     follow the last delta.
//   - Accumulated usage flows into `response.completed.usage` — never
//     emitted as a standalone event.
//
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamAnthropicSSEToResponses(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
) (outcome StreamOutcome) {
	return StreamAnthropicSSEToResponsesWithDiagnostics(
		ctx, w, resp, clientModel, outboundModel, requestID, capture, pc, nil,
	)
}

// StreamAnthropicSSEToResponsesWithDiagnostics converts an Anthropic stream
// to Responses SSE with optional best-effort diagnostics.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamAnthropicSSEToResponsesWithDiagnostics(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
	diagnostics *DiagnosticContext,
) (outcome StreamOutcome) {
	// Declare the gate before panic recovery so a panic after client-visible
	// semantic output can never be classified as transparently resumable.
	var gate *AttemptCommitGate
	// Timeout, cancellation and normal return share one close and stop the watcher.
	upstreamBody := newCtxCancellableBody(ctx, resp.Body)
	//nolint:errcheck // best-effort close
	defer upstreamBody.Close()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("anthropic-to-responses stream panic recovered",
				"panic", streamLogValue(ctx, r), "stack", string(debug.Stack()), "request_id", requestID)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_panic")
			}
			outcome.Interrupted = true
			outcome.Reason = "stream_panic"
			outcome.Kind = errorsx.KindUpstreamDown
			outcome.Resumable = !attemptHasClientSemanticOutput(gate, 0)
			if pc != nil {
				pc.markInterrupted("stream_panic")
			}
		}
		if pc != nil {
			pc.finalize(outcome)
		}
	}()

	diagnosticCollector := &streamDiagnosticCollector{}
	defer func() {
		diagnosticCollector.report(diagnostics, requestID, "anthropic-messages", "openai-responses", outcome.Interrupted)
	}()

	// SR-W1: route client frames through the attempt commit gate.
	// Disabled (default) this is the identity function — legacy wire bytes.
	// P1-2 fix (2026-08-28): Pass context to gate for checkpoint propagation.
	w, gate = wrapAttemptWriter(ctx, w, ProtocolOpenAIResponses)
	// R-vapeur3 (2026-09-30): drain the frame-assembly residue at attempt end
	// — an upstream that closes without the SSE blank-line terminator (vapeur
	// relay, raw-log proven) otherwise strands the final frame while the
	// request is recorded as a clean outcome. See GateWriter.DrainPending.
	defer drainGateWriterPending(w)
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return StreamOutcome{Interrupted: true, Reason: "no_flusher"}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	if requestID != "" {
		w.Header().Set("X-Request-Id", requestID)
	}
	w.WriteHeader(http.StatusOK)
	if !safeFlush(ctx, flusher) {
		if capture != nil {
			capture.MarkInterruptedWithReason("client_write_failed")
		}
		if pc != nil {
			pc.markInterrupted("client_write_failed")
		}
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
		// Initial flush write failed — client disconnected before any frame left;
		// retry is pointless and would violate the no-replay contract.
	}

	if clientModel == "" {
		clientModel = outboundModel
	}

	clientWriter := newClientStreamWriter(ctx, w, flusher)
	defer func() {
		applyClientDisconnectOutcome(&outcome, clientWriter, !outcome.Interrupted)
	}()
	scaffold := newResponsesScaffold(ctx, w, flusher, requestID, clientModel)
	scaffold.attachCapturer(pc, clientWriter)
	scaffold.writeInitialEvents()
	if clientWriter.clientDisconnected {
		if capture != nil {
			capture.MarkInterruptedWithReason("client_write_failed")
		}
		if pc != nil {
			pc.markInterrupted("client_write_failed")
		}
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
	}

	// P1-2 fix (2026-08-28): ctx is now a function parameter, removed redundant declaration.

	runtimeCfg := currentStreamRuntimeConfig()
	// 审计闭环6：ctx 取消时强制 Close 底层 body，解除阻塞中的 Read。
	reader := bufio.NewReaderSize(upstreamBody, anthropicSSEBufSize)

	var (
		inputTokens  int
		outputTokens int
		fullText     strings.Builder
		finishReason string
		chunkCount   int
		// toolCallIDs maps Anthropic content_block index → tool_use id so
		// subsequent input_json_delta events (which carry only the
		// index + partial JSON, not the id) can be emitted with the
		// correct item_id. The IR StreamChunk from
		// ParseAnthropicStreamEvent sets tc.Index but leaves tc.ID empty
		// for input_json_delta, so the bridge maintains this lookup.
		toolCallIDs         = make(map[int]string)
		messageStopReceived bool
		conversionOverflow  bool
		// toolHold defers arg-first tool_call fragments until the function
		// name arrives (see responsesToolHold) — keeps the Responses wire
		// free of deltas referencing an item that was never opened.
		toolHold = newResponsesToolHold()
		// emittedContent (audit-24h-20260828-r3 P1-B parity, Phase E):
		// tracks whether any client-visible semantic bytes — text,
		// thinking, tool-call deltas — reached the wire. Set true inside
		// writeChunkIR for content-bearing deltas; read at the two
		// clean-EOF return paths (lines ~460 and ~479) to decide
		// whether to surface KindEmptyResponse for fail-over, matching
		// the non-stream detector at executor_anthropic.go:1273 and the
		// passthrough detector at anthropic_passthrough_stream.go:147-178.
		emittedContent bool
	)

	// writeChunkIR serializes one IR StreamChunk via the Responses API
	// serializer, writes the SSE event(s) to the client, and updates
	// the audit capturer + chunk counter. Also fills in tc.ID for tool
	// call argument deltas using the bridge's toolCallIDs state
	// (Anthropic's input_json_delta events don't carry the tool_use
	// id — only the index — so the IR chunk has an empty ID).
	writeChunkIR := func(chunk *ir.StreamChunk) {
		if chunk == nil {
			return
		}
		if chunk.Type == ir.ChunkTypeDelta && chunk.Delta != nil {
			// Capture before Responses wire-index renumber (r1028b) — same
			// reason as the OpenAI→Responses leg below.
			if capture != nil {
				capture.ObserveChunk(chunk)
			}
			// Anthropic content_block index → Responses output_index BEFORE any
			// index-keyed scaffold state (see renumberToolOutputIndexes).
			scaffold.renumberToolOutputIndexes(chunk)
			if !responsesDeltaFits(scaffold, &fullText, chunk) {
				conversionOverflow = true
				return
			}
			for i := range chunk.Delta.ToolCalls {
				tc := &chunk.Delta.ToolCalls[i]
				if tc.Name != "" && tc.ID != "" {
					toolCallIDs[tc.Index] = tc.ID
				}
				if tc.ID == "" {
					if id, ok := toolCallIDs[tc.Index]; ok {
						tc.ID = id
					}
				}
				if !toolHold.adjust(tc) {
					conversionOverflow = true
					return
				}
			}
		}
		sseLine := chunk.SerializeResponses(scaffold.msgID)
		if sseLine == "" {
			return
		}
		written := clientWriter.write(sseLine)
		if !written {
			// Keep consuming upstream and building the pending replay body, but
			// do not count this failed frame as client-visible output.
		}
		if pc != nil {
			pc.append(sseLine)
		}
		if capture != nil {
			if chunk.Type != ir.ChunkTypeDelta || chunk.Delta == nil {
				capture.ObserveChunk(chunk)
			}
			if written {
				capture.RecordChunkSent()
			}
		}
		if written {
			diagnosticCollector.observeEmittedChunk(chunk)
			chunkCount++
		}

		// Mark semantic emission: any non-empty text / tool-call delta
		// reaches the client as part of sseLine above.
		// Envelope / scaffold events (e.g. response.created) are NOT
		// semantic emission.
		//
		// ★ 2026-12-22（12h 审计轮 · F3）：**思考不是答案** ⇒
		// reasoning_content 不再置位 emittedContent。r1029（2026-10-17）
		// 已把同一判据改到 `domains/streaming/anthropic_bridge.go` 两处
		// （docs/audit/2026-10-17-r1029-reasoning-only-empty-response.md
		// §改动表第 4 行），**本文件（Responses 桥）是当年的漏改处** ——
		// 同一判据散落多处时逐处 grep 而非凭记忆（r1029 自己的教训）。
		// ⇒ 修前：思考-only 的回合 emittedContent=true ⇒ 不判空 ⇒ 渲染
		//   终态信封（response.completed / reasoning_text.done）⇒ 客户端拿到
		//   「成功但没答案」的完成信封；而 attempt_commit_gate 的
		//   answerReached（思考帧归 FrameClassReasoning）**不置位** ⇒
		//   闸门 withhold 终态帧 ⇒ **两套「答案」定义分叉**（闸门说没答案、
		//   桥说有内容）⇒ 客户端拿到半截流 + 网关记成功。
		// ⇒ 修后两处口径一致：思考-only ⇒ 判空（anthropic_empty_response,
		//   Resumable=true）⇒ 整次尝试可丢弃、可透明换候选，与 chat 方言
		//   （r1207 钉测：Interrupted/openai_empty_response/Resumable）同形。
		//   思考内容本身**照旧写给客户端**（thinking 通道是产品可见行为），
		//   收窄的只是「这次尝试算不算出了答案」这一条判据。
		if written && chunk.Type == ir.ChunkTypeDelta && chunk.Delta != nil {
			if chunk.Delta.Content != "" {
				emittedContent = true
			}
			for _, tc := range chunk.Delta.ToolCalls {
				if tc.Name != "" {
					emittedContent = true
					break
				}
			}
		}

		// Track terminal state with bounded accumulators; overflow is handled
		// by the orchestrator instead of emitting a silently truncated result.
		if chunk.Type == ir.ChunkTypeDelta && chunk.Delta != nil {
			if !appendResponsesBounded(&fullText, chunk.Delta.Content, maxResponsesBridgeTextBytes) ||
				!appendResponsesBounded(&scaffold.reasoningText, chunk.Delta.ReasoningContent, maxResponsesBridgeTextBytes) {
				conversionOverflow = true
				return
			}
			// 2026-11-13 方案A: 追踪reasoning vs content字节数
			// ★ 2026-11-13 48h 审计轮订正（68bd6c29d 审计裁定，主档 §三）：
			// 本函数（StreamAnthropicSSEToResponsesWithDiagnostics）只写不读
			// 这两个计数器——它们没有任何本函数内的读点，也没有跨函数共享
			// scaffold 的通道（两个桥各自 newResponsesScaffold）⇒ 死写。
			// 本函数的空输出判定走 fullText（只累计 Delta.Content）⇒
			// reasoning-only 判空 failover 的语义本来就在；计数器保留为
			// 观测面，不得作为「精确判定已生效」的依据引用。
			scaffold.contentBytes += len(chunk.Delta.Content)
			scaffold.reasoningBytes += len(chunk.Delta.ReasoningContent)
			for _, tc := range chunk.Delta.ToolCalls {
				state := scaffold.toolStates[tc.Index]
				// After toolHold.adjust: phantoms / pre-name fragments must
				// not open toolStates. Args-only deltas AFTER a named state
				// exists still append (arg-first hold releases name, then
				// more argument chunks arrive without repeating Name).
				if tc.Name == "" && (state == nil || state.Name == "") {
					continue
				}
				if state == nil {
					state = &responsesToolTerminalState{}
					scaffold.toolStates[tc.Index] = state
				}
				if tc.ID != "" {
					state.ID = tc.ID
				}
				if tc.Name != "" {
					state.Name = tc.Name
				}
				if !appendResponsesBounded(&state.Arguments, tc.Arguments, maxResponsesBridgeToolArgumentsBytes) {
					conversionOverflow = true
					return
				}
			}
		}
	}

	for {
		eventType, data, rawFrame, err := readAnthropicSSEEventWithTimeoutRaw(
			ctx, reader, upstreamBody, runtimeCfg.streamChunkTimeout,
		)
		if errors.Is(err, context.DeadlineExceeded) {
			slog.Warn("anthropic_to_responses: chunk timeout",
				"timeout_seconds", runtimeCfg.streamChunkTimeout.Seconds(),
				"chunks_received", chunkCount,
				"request_id", requestID)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_chunk_timeout")
			}
			outcome = StreamOutcome{
				Interrupted: true,
				Reason:      "chunk_timeout",
				Kind:        errorsx.KindStreamTimeout,
				Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
				ChunkCount:  chunkCount,
			}
			if !outcome.Resumable {
				scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
			}

			if pc != nil {
				pc.markInterrupted(outcome.Reason)
			}
			return outcome
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				if !messageStopReceived {
					// 2026-08-23: same recovery as stream.go / anthropic_stream.go —
					// if a finish_reason has already been accumulated, treat
					// the missing message_stop as benign (some upstreams —
					// notably minimax via the Anthropic bridge — close the
					// stream right after the finish_reason chunk instead of
					// emitting a terminal event).
					if finishReason != "" {
						if emptyoutcome.IsEmptyOutcome(emittedContent, clientWriter.clientDisconnected) {
							if capture != nil {
								capture.MarkInterruptedWithReason("anthropic_empty_response")
							}
							if pc != nil {
								pc.markInterrupted("anthropic_empty_response")
							}
							return StreamOutcome{Interrupted: true, Reason: "anthropic_empty_response", Kind: errorsx.KindEmptyResponse, Resumable: true, ChunkCount: chunkCount}
						}
						// 2026-09-13 fix: a benign EOF (upstream closed after
						// finish_reason without message_stop) is a SUCCESSFUL
						// stream — the client must still receive the terminal
						// envelope. Without this finishAttempt the bridge
						// returned a success outcome with no response.completed,
						// leaving Responses SDK clients (codex ≥0.80) waiting on
						// an unterminated stream. MayWriteTerminal inside
						// finishAttempt keeps pre-commit attempts silent for
						// transparent failover.
						//
						// FlushHoldback first: the survival L1 holdback window
						// (5s/20 chunks) holds semantic frames WITHOUT advancing
						// the gate commit state, so short streams end entirely
						// inside the window and MayWriteTerminal would stay
						// false forever (commit_state=metadata at finish). The
						// coordinator's Finish flushes held deltas but nobody
						// re-renders the terminal afterwards — force-close the
						// window here so the commit lands BEFORE the terminal
						// rendering decision.
						if err := gate.FlushHoldback(); err != nil {
							slog.Warn("responses bridge: flush holdback before completed failed", "request_id", requestID, "error", streamLogValue(ctx, err))
						}
						scaffold.finishAttempt(gate, fullText.String(), finishReason, inputTokens, outputTokens, inputTokens+outputTokens)
						return StreamOutcome{ChunkCount: chunkCount}
					}
					outcome = StreamOutcome{
						Interrupted: true,
						Reason:      "eof_without_done",
						Kind:        errorsx.KindUpstreamDown,
						Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
						ChunkCount:  chunkCount,
					}
					if !outcome.Resumable {
						scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
					}

					if capture != nil {
						capture.MarkInterruptedWithReason(outcome.Reason)
					}
					return outcome
				}
				if emptyoutcome.IsEmptyOutcome(emittedContent, clientWriter.clientDisconnected) {
					if capture != nil {
						capture.MarkInterruptedWithReason("anthropic_empty_response")
					}
					if pc != nil {
						pc.markInterrupted("anthropic_empty_response")
					}
					return StreamOutcome{Interrupted: true, Reason: "anthropic_empty_response", Kind: errorsx.KindEmptyResponse, Resumable: true, ChunkCount: chunkCount}
				}
				// audit-24h-20260828-r3 P1-B parity (Phase E): classify a
				// clean upstream with no semantic output before rendering
				// response.completed. A pending capturer alone is not evidence
				// of client disconnect; only an observed write failure enables
				// completed replay.
				// Audit R20 (2026-09-13): the duplicate empty-outcome check
				// check that used to sit here was unreachable copy-left from
				// the 5b249f31d indent refactor — removed.
				// FlushHoldback: force-close the survival L1 holdback window so
				// held deltas commit BEFORE the terminal rendering decision —
				// otherwise a stream that ends inside the window (commit_state
				// stuck at metadata) skips response.completed entirely.
				if err := gate.FlushHoldback(); err != nil {
					slog.Warn("responses bridge: flush holdback before completed failed",
						"request_id", requestID, "error", streamLogValue(ctx, err))
				}
				scaffold.finishAttempt(gate, fullText.String(), finishReason, inputTokens, outputTokens, inputTokens+outputTokens)
				return StreamOutcome{ChunkCount: chunkCount}
			}
			failure := streamReadFailureOutcome(err, chunkCount)
			failure.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
			if !failure.Resumable {
				scaffold.finishInterrupted(gate, fullText.String(), failure.Reason, inputTokens, outputTokens)
			}
			outcome = failure
			if capture != nil {
				capture.MarkInterruptedWithReason(failure.Reason)
			}
			return outcome
		}

		if eventType == "" || len(data) == 0 {
			continue
		}

		logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "anthropic-messages"), rawFrame)
		diagnosticCollector.observeRaw(data)

		// Defensive: detect OpenAI-format data and skip (some proxies
		// mislabel). Same guard as StreamAnthropicSSEToOpenAI.
		if isOpenAIFormatData(data) {
			slog.Warn("anthropic_to_responses: detected OpenAI-format data, dropping",
				"event_type", streamLogValue(ctx, eventType),
				"data_preview", streamLogValue(ctx, truncateForLog(string(data), 100)),
				"request_id", requestID)
			continue
		}

		chunk, perr := ir.ParseAnthropicStreamEvent(eventType, data)
		if perr != nil {
			slog.Warn("anthropic_to_responses: parse failed",
				"event_type", streamLogValue(ctx, eventType),
				"error", streamLogValue(ctx, perr),
				"request_id", requestID)

			reportConversionAnomaly(
				diagnostics, requestID, "anthropic-messages", "openai-responses", "parse_stream_event", data, perr,
				map[string]interface{}{"event_type": eventType},
			)
			continue
		}

		if chunk != nil {
			diagnosticCollector.observeChunk(chunk)
			if chunk.Type == ir.ChunkTypeError {
				outcome = StreamOutcome{
					Interrupted: true,
					Reason:      "upstream_error",
					Kind:        errorsx.KindUpstreamDown,
					Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
					ChunkCount:  chunkCount,
				}
				if !outcome.Resumable {
					scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
				}
				if capture != nil {
					capture.MarkInterruptedWithReason(outcome.Reason)
				}
				if pc != nil {
					pc.markInterrupted(outcome.Reason)
				}
				return outcome
			}
		}

		if eventType == "message_stop" {
			messageStopReceived = true
		}

		// Track usage + finish_reason as they arrive so the final

		// response.completed carries accurate metadata.
		//
		// FinishReason arrives in OpenAI form (the IR parser already
		// maps Anthropic stop_reason → OpenAI finish_reason via
		// internal/ir/stream.go:mapAnthropicFinishReasonToOpenAI).
		// We pass it straight through to writeFinalEvents which checks
		// for "length" / "content_filter" → "incomplete".
		switch chunk.Type {
		case ir.ChunkTypeUsage:
			if chunk.Usage != nil {
				if chunk.Usage.PromptTokens > 0 {
					inputTokens = chunk.Usage.PromptTokens
				}
				if chunk.Usage.CompletionTokens > 0 {
					outputTokens = chunk.Usage.CompletionTokens
				}
			}
		}
		if chunk.FinishReason != "" {
			finishReason = chunk.FinishReason
		}

		writeChunkIR(chunk)
		if conversionOverflow {
			outcome = StreamOutcome{Interrupted: true, Reason: "responses_conversion_accumulator_limit", Kind: errorsx.KindConversion, Resumable: false, ChunkCount: chunkCount}
			if capture != nil {
				capture.MarkInterruptedWithReason(outcome.Reason)
			}
			scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
			return outcome
		}

		// Incremental integrity breach (repeated-content loop): cut the
		// stream so the executor can failover. Mirrors stream.go.
		if capture != nil && capture.IntegrityBreached() {
			// Integrity failures are resumable interruptions, never successful
			// completions. Emit an incomplete terminal only for committed attempts;
			// deferred gates leave terminal rendering to the coordinator.
			scaffold.finishInterrupted(gate, fullText.String(), capture.IntegrityBreachReason(), inputTokens, outputTokens)
			return integrityBreachOutcome(capture, chunkCount)
		}
	}
}

// mapAnthropicToResponsesFinishReason was originally invoked here but
// the IR layer already performs the Anthropic→OpenAI stop_reason
// translation, so the bridge just propagates chunk.FinishReason. Kept
// exported only for unit tests below.

// StreamOpenAIToResponsesSSE reads OpenAI chat.completion.chunk SSE
// upstream and writes OpenAI Responses API SSE to the client. The mirror
// of StreamAnthropicSSEToResponses for the OpenAI upstream path.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamOpenAIToResponsesSSE(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
) (outcome StreamOutcome) {
	return StreamOpenAIToResponsesSSEWithDiagnostics(
		ctx, w, resp, clientModel, outboundModel, requestID, capture, pc, nil,
	)
}

// StreamOpenAIToResponsesSSEWithDiagnostics converts an OpenAI stream to
// Responses SSE with optional best-effort diagnostics.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamOpenAIToResponsesSSEWithDiagnostics(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
	diagnostics *DiagnosticContext,
) (outcome StreamOutcome) {
	// Declare the gate before panic recovery so a panic after client-visible
	// semantic output can never be classified as transparently resumable.
	var gate *AttemptCommitGate
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("openai-to-responses stream panic recovered",
				"panic", streamLogValue(ctx, r), "stack", string(debug.Stack()), "request_id", requestID)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_panic")
			}
			outcome.Interrupted = true
			outcome.Reason = "stream_panic"
			outcome.Kind = errorsx.KindUpstreamDown
			outcome.Resumable = !attemptHasClientSemanticOutput(gate, 0)
			if pc != nil {
				pc.markInterrupted("stream_panic")
			}
		}
		if pc != nil {
			pc.finalize(outcome)
		}
	}()

	diagnosticCollector := &streamDiagnosticCollector{}
	defer func() {
		diagnosticCollector.report(diagnostics, requestID, "openai-completions", "openai-responses", outcome.Interrupted)
	}()

	// SR-W1: route client frames through the attempt commit gate.
	// Disabled (default) this is the identity function — legacy wire bytes.
	// P1-2 fix (2026-08-28): Pass context to gate for checkpoint propagation.
	w, gate = wrapAttemptWriter(ctx, w, ProtocolOpenAIResponses)
	// R-vapeur3 (2026-09-30): drain the frame-assembly residue at attempt end
	// — an upstream that closes without the SSE blank-line terminator (vapeur
	// relay, raw-log proven) otherwise strands the final frame while the
	// request is recorded as a clean outcome. See GateWriter.DrainPending.
	defer drainGateWriterPending(w)
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return StreamOutcome{Interrupted: true, Reason: "no_flusher"}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	if requestID != "" {
		w.Header().Set("X-Request-Id", requestID)
	}
	w.WriteHeader(http.StatusOK)
	if !safeFlush(ctx, flusher) {
		if capture != nil {
			capture.MarkInterruptedWithReason("client_write_failed")
		}
		if pc != nil {
			pc.markInterrupted("client_write_failed")
		}
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
		// Initial flush write failed — client disconnected before any frame left;
		// retry is pointless and would violate the no-replay contract.
	}

	if clientModel == "" {
		clientModel = outboundModel
	}

	clientWriter := newClientStreamWriter(ctx, w, flusher)
	defer func() {
		applyClientDisconnectOutcome(&outcome, clientWriter, !outcome.Interrupted)
	}()
	scaffold := newResponsesScaffold(ctx, w, flusher, requestID, clientModel)
	scaffold.attachCapturer(pc, clientWriter)
	scaffold.writeInitialEvents()
	if clientWriter.clientDisconnected {
		if capture != nil {
			capture.MarkInterruptedWithReason("client_write_failed")
		}
		if pc != nil {
			pc.markInterrupted("client_write_failed")
		}
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
	}

	// P1-2 fix (2026-08-28): ctx is now a function parameter, removed redundant declaration.

	runtimeCfg := currentStreamRuntimeConfig()
	bodyCloser := resp.Body
	reader := bufio.NewReaderSize(bodyCloser, streamBufSize)

	var (
		inputTokens  int
		outputTokens int
		fullText     strings.Builder
		finishReason string
		chunkCount   int
		// OpenAI's tool_calls streaming protocol only carries the id
		// in the FIRST chunk for a given index; subsequent chunks only
		// carry the new arguments. The bridge maintains this lookup
		// so each function_call_arguments.delta can reference the
		// correct item_id (matching the Responses API contract).
		toolCallIDs          = make(map[int]string)
		upstreamDoneReceived bool
		conversionOverflow   bool
		// toolHold defers arg-first tool_call fragments until the function
		// name arrives (see responsesToolHold). Some upstreams stream
		// argument fragments before the name; emitting their deltas would
		// reference an output_item that was never opened.
		toolHold = newResponsesToolHold()
	)

	writeChunkIR := func(chunk *ir.StreamChunk) {
		if chunk == nil {
			return
		}
		if chunk.Type == ir.ChunkTypeDelta && chunk.Delta != nil {
			// Capture chat-shaped tool_calls BEFORE Responses wire-index
			// renumbering. Renumber maps tools to output_index 1..N (message
			// occupies 0); observing after renumber pads a nil slot that
			// session_bodies persisted as an empty MiniMax-looking phantom.
			if capture != nil {
				capture.ObserveChunk(chunk)
			}
			// OpenAI tool_calls[].index → Responses output_index BEFORE any
			// index-keyed scaffold state (see renumberToolOutputIndexes).
			scaffold.renumberToolOutputIndexes(chunk)
			if !responsesDeltaFits(scaffold, &fullText, chunk) {
				conversionOverflow = true
				return
			}
			for i := range chunk.Delta.ToolCalls {
				tc := &chunk.Delta.ToolCalls[i]
				if tc.Name != "" && tc.ID != "" {
					toolCallIDs[tc.Index] = tc.ID
				}
				if tc.ID == "" {
					if id, ok := toolCallIDs[tc.Index]; ok {
						tc.ID = id
					}
				}
				if !toolHold.adjust(tc) {
					conversionOverflow = true
					return
				}
			}
		}
		sseLine := chunk.SerializeResponses(scaffold.msgID)
		if sseLine == "" {
			return
		}
		written := clientWriter.write(sseLine)
		if !written {
			// Keep consuming upstream and building the pending replay body, but
			// do not count this failed frame as client-visible output.
		}
		if pc != nil {
			pc.append(sseLine)
		}
		if capture != nil {
			if chunk.Type != ir.ChunkTypeDelta || chunk.Delta == nil {
				capture.ObserveChunk(chunk)
			}
			if written {
				capture.RecordChunkSent()
			}
		}
		if written {
			diagnosticCollector.observeEmittedChunk(chunk)
			chunkCount++
		}
		if chunk.Type == ir.ChunkTypeDelta && chunk.Delta != nil {
			if !appendResponsesBounded(&fullText, chunk.Delta.Content, maxResponsesBridgeTextBytes) ||
				!appendResponsesBounded(&scaffold.reasoningText, chunk.Delta.ReasoningContent, maxResponsesBridgeTextBytes) {
				conversionOverflow = true
				return
			}
			for _, tc := range chunk.Delta.ToolCalls {
				state := scaffold.toolStates[tc.Index]
				// After toolHold.adjust: phantoms / pre-name fragments must
				// not open toolStates. Args-only deltas AFTER a named state
				// exists still append (r1028b).
				if tc.Name == "" && (state == nil || state.Name == "") {
					continue
				}
				if state == nil {
					state = &responsesToolTerminalState{}
					scaffold.toolStates[tc.Index] = state
				}
				if tc.ID != "" {
					state.ID = tc.ID
				}
				if tc.Name != "" {
					state.Name = tc.Name
				}
				if !appendResponsesBounded(&state.Arguments, tc.Arguments, maxResponsesBridgeToolArgumentsBytes) {
					conversionOverflow = true
					return
				}
			}
		}
	}

	// audit R21 (2026-09-13) + Magpie emptyReply parity (2026-10-16):
	// agent-visible semantic output matches Magpie saidAnything / ZCode
	// empty_model_response — non-empty assistant text OR a named tool call.
	// Reasoning-only and nameless/phantom toolStates must NOT mask empty:
	// otherwise the bridge writes response.completed (or incomplete) and the
	// executor never retries / switches candidates the way Magpie does on
	// "an empty reply (the model answered nothing; try again)".
	//
	// 2026-11-13 方案A: reasoning-only延迟commit
	// 修改判定逻辑:只有实际content(非reasoning)或tool_calls才算semantic output
	// 这允许在reasoning耗尽预算但无实际输出时,网关层failover到其他候选节点
	//
	// 实现策略: 优先使用精确的contentBytes追踪(当可用时),
	// 回退到fullText.Len()(向后兼容,用于未经过追踪代码路径的场景)
	responsesHasSemanticOutput := func() bool {
		// 方案A: 当contentBytes和reasoningBytes都被追踪时,使用精确判定
		// 这能区分reasoning-only场景
		// ★ 2026-11-13 48h 审计轮订正（68bd6c29d 审计裁定，主档 §三）：
		// 本函数（StreamOpenAIToResponsesSSEWithDiagnostics）的 scaffold 自建，
		// reasoningBytes/contentBytes **恒 0**（写入点在 Anthropic 桥，不共享）
		// ⇒ 本分支恒不进入，实际恒走下方 fullText 分支；fullText 只累计
		// Delta.Content ⇒ reasoning-only 早判空、早 failover（r1029 chat 面同语义）
		// ——行为与父提交逐字节等价（no-op），「精确判定」从未生效。
		if scaffold.reasoningBytes > 0 || scaffold.contentBytes > 0 {
			// 已追踪:只有非reasoning的content才算semantic output
			if scaffold.contentBytes > 0 {
				return true
			}
		} else if fullText.Len() > 0 {
			// 未追踪(向后兼容):任何文本都算semantic output
			return true
		}
		// tool_calls仍然算semantic output
		for _, state := range scaffold.toolStates {
			if state != nil && state.Name != "" {
				return true
			}
		}
		return false
	}
	returnEmptyOutcome := func() StreamOutcome {
		if capture != nil {
			capture.MarkInterruptedWithReason("openai_empty_response")
		}
		if pc != nil {
			pc.markInterrupted("openai_empty_response")
		}
		return StreamOutcome{
			Interrupted: true,
			Reason:      "openai_empty_response",
			Kind:        errorsx.KindEmptyResponse,
			Resumable:   true,
			ChunkCount:  chunkCount,
		}
	}

	for {
		lastSend := time.Time{}
		readResult := readNextStreamLine(ctx, reader, bodyCloser, w, &lastSend, runtimeCfg)
		if readResult.err != nil {
			switch readResult.state {
			case streamReadCanceled:
				slog.Debug("openai_to_responses: client disconnected")
				if capture != nil {
					capture.MarkInterruptedWithReason("client_disconnected")
				}
				scaffold.finishAttempt(gate, fullText.String(), finishReason, inputTokens, outputTokens, inputTokens+outputTokens)
				outcome.Interrupted = true
				outcome.Reason = "client_cancel"
				outcome.Kind = errorsx.KindCanceled
				return outcome
			case streamReadEOF:
				if !upstreamDoneReceived {
					// R59 audit (S1-F2): benign-EOF parity with the chat bridge
					// (stream.go, d8a7849fd). A finish_reason chunk already
					// received means the stream COMPLETED semantically —
					// minimax-style relays close the connection right after it
					// instead of emitting [DONE]. Render the proper
					// response.completed and record a clean completion; do NOT
					// fail the turn as eof_without_done (a tool_calls round
					// that already carried its full arguments must reach the
					// client's tool executor).
					//
					// Magpie emptyReply: finish_reason with zero agent-visible
					// output is empty (retry / next candidate), not a cut
					// stream — mirrors [DONE] empty gate below.
					if finishReason != "" && !responsesHasSemanticOutput() {
						return returnEmptyOutcome()
					}
					if finishReason != "" && responsesHasSemanticOutput() {
						slog.Info("openai_to_responses: upstream EOF without [DONE] after finish_reason — benign non-compliant close (§11.6 parity)",
							"request_id", requestID,
							"finish_reason", streamLogValue(ctx, finishReason),
						)
						if err := gate.FlushHoldback(); err != nil {
							slog.Warn("responses bridge: flush holdback before benign-EOF completed failed", "request_id", requestID, "error", streamLogValue(ctx, err))
						}
						scaffold.finishAttempt(gate, fullText.String(), finishReason, inputTokens, outputTokens, inputTokens+outputTokens)
						return StreamOutcome{ChunkCount: chunkCount}
					}
					outcome = StreamOutcome{
						Interrupted: true,
						Reason:      "eof_without_done",
						Kind:        errorsx.KindUpstreamDown,
						Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
						ChunkCount:  chunkCount,
					}
					if !outcome.Resumable {
						scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
					}

					if capture != nil {
						capture.MarkInterruptedWithReason(outcome.Reason)
					}
					return outcome
				}
				// audit R21: empty gate BEFORE FlushHoldback — a held-free empty
				// stream must fail over, not render a legal-but-empty
				// response.completed (mirrors Q2 anthropic_stream.go ordering).
				if !responsesHasSemanticOutput() {
					return returnEmptyOutcome()
				}
				// FlushHoldback: force-close the survival L1 holdback window so
				// held deltas commit BEFORE the terminal rendering decision —
				// otherwise a stream that ends inside the window (commit_state
				// stuck at metadata) skips response.completed entirely.
				if err := gate.FlushHoldback(); err != nil {
					slog.Warn("responses bridge: flush holdback before completed failed", "request_id", requestID, "error", streamLogValue(ctx, err))
				}
				scaffold.finishAttempt(gate, fullText.String(), finishReason, inputTokens, outputTokens, inputTokens+outputTokens)
				return StreamOutcome{ChunkCount: chunkCount}
			case streamReadTimeout:
				slog.Warn("openai_to_responses: stream read timeout", "error", streamLogValue(ctx, readResult.err))
				if capture != nil {
					capture.MarkInterruptedWithReason("stream_timeout")
				}
				outcome.Interrupted = true
				outcome.Reason = "stream_timeout"
				outcome.Kind = errorsx.KindStreamTimeout
				outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
				outcome.ChunkCount = chunkCount
				if !outcome.Resumable {
					scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
				}

				return outcome

			default:
				failure := streamReadFailureOutcome(readResult.err, chunkCount)
				failure.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
				slog.Warn("openai_to_responses: stream read error", "error", streamLogValue(ctx, readResult.err), "kind", failure.Kind, "reason", failure.Reason)
				if capture != nil {
					capture.MarkInterruptedWithReason(failure.Reason)
				}
				if !failure.Resumable {
					scaffold.finishInterrupted(gate, fullText.String(), failure.Reason, inputTokens, outputTokens)
				}
				outcome = failure
				return outcome
			}
		}

		line := readResult.line
		if line == "" {
			continue
		}
		normalizedLine, hasCombinedDone := splitCombinedDoneFrame(line)
		line = normalizedLine
		if hasCombinedDone {
			reader = prependDoneFrame(reader)
		}

		// Standard OpenAI SSE framing: data: {...}\n\n and sentinel data: [DONE].
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(trimmed, "data: ")
		if payload == "[DONE]" {
			upstreamDoneReceived = true
			// audit R21: empty gate BEFORE FlushHoldback — same parity as the
			// clean-EOF return above.
			if !responsesHasSemanticOutput() {
				return returnEmptyOutcome()
			}
			// FlushHoldback: force-close the survival L1 holdback window so
			// held deltas commit BEFORE the terminal rendering decision —
			// otherwise a stream that ends inside the window (commit_state
			// stuck at metadata) skips response.completed entirely.
			if err := gate.FlushHoldback(); err != nil {
				slog.Warn("responses bridge: flush holdback before completed failed", "request_id", requestID, "error", streamLogValue(ctx, err))
			}
			scaffold.finishAttempt(gate, fullText.String(), finishReason, inputTokens, outputTokens, inputTokens+outputTokens)
			return StreamOutcome{ChunkCount: chunkCount}
		}

		// r1028b: MiniMax prepends empty tool_calls slots before real
		// tools. Magpie/ZCode hit this bridge (/v1/responses), not chat
		// SSE — strip before parse so IR / capture / SerializeResponses
		// never see nameless phantoms.
		trimmed = stripPhantomToolCallsFromSSELine(trimmed)
		payload = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(trimmed), "data:"))

		rawFrame := []byte(trimmed)
		logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "openai-completions"), rawFrame)
		diagnosticCollector.observeRaw([]byte(payload))

		chunk, perr := ir.ParseOpenAIStreamChunk(trimmed)
		if perr != nil {
			slog.Warn("openai_to_responses: parse failed",
				"data_preview", streamLogValue(ctx, truncateForLog(payload, 100)),
				"error", streamLogValue(ctx, perr),
				"request_id", requestID)

			reportConversionAnomaly(
				diagnostics, requestID, "openai-completions", "openai-responses", "parse_stream_chunk", []byte(payload), perr, nil,
			)
			continue
		}

		if chunk != nil {
			diagnosticCollector.observeChunk(chunk)
			if chunk.Type == ir.ChunkTypeError {
				outcome = StreamOutcome{
					Interrupted: true,
					Reason:      "upstream_error",
					Kind:        errorsx.KindUpstreamDown,
					Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
					ChunkCount:  chunkCount,
				}
				if !outcome.Resumable {
					scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
				}
				if capture != nil {
					capture.MarkInterruptedWithReason(outcome.Reason)
				}
				if pc != nil {
					pc.markInterrupted(outcome.Reason)
				}
				return outcome
			}
		}

		// Track usage + finish_reason for response.completed.
		switch chunk.Type {
		case ir.ChunkTypeUsage:
			if chunk.Usage != nil {
				if chunk.Usage.PromptTokens > 0 {
					inputTokens = chunk.Usage.PromptTokens
				}
				if chunk.Usage.CompletionTokens > 0 {
					outputTokens = chunk.Usage.CompletionTokens
				}
			}
		}
		if chunk.FinishReason != "" {
			finishReason = chunk.FinishReason
		}

		writeChunkIR(chunk)
		if conversionOverflow {
			outcome = StreamOutcome{Interrupted: true, Reason: "responses_conversion_accumulator_limit", Kind: errorsx.KindConversion, Resumable: false, ChunkCount: chunkCount}
			if capture != nil {
				capture.MarkInterruptedWithReason(outcome.Reason)
			}
			scaffold.finishInterrupted(gate, fullText.String(), outcome.Reason, inputTokens, outputTokens)
			return outcome
		}

		// Incremental integrity breach (repeated-content loop): cut the
		// stream so the executor can failover. Mirrors stream.go.
		if capture != nil && capture.IntegrityBreached() {
			// Integrity failures are resumable interruptions, never successful
			// completions. Emit an incomplete terminal only for committed attempts;
			// deferred gates leave terminal rendering to the coordinator.
			scaffold.finishInterrupted(gate, fullText.String(), capture.IntegrityBreachReason(), inputTokens, outputTokens)
			return integrityBreachOutcome(capture, chunkCount)
		}
	}
}
