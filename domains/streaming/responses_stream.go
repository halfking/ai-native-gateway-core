package streaming

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
)

// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
// StreamResponsesSSE is the deprecated text-only Responses implementation.
// Production /v1/responses traffic uses the IR bridges in responses_bridge.go;
// this path remains only as a compatibility and rollback reference until a
// traffic observation window proves it is unused.
func StreamResponsesSSE(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outboundModel, requestID string, capture *audit.StreamCapture) (outcome StreamOutcome) {
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	// Hoist gate above the panic-recovery defer so the recover closure can see
	// it: a panic after the client already saw semantic output must not be
	// classified as transparently resumable (would duplicate client-visible
	// content). Mirrors responses_bridge.go (commit 485f3ca2e). gate stays nil
	// until wrapAttemptWriter assigns it; attemptHasClientSemanticOutput(nil,
	// 0) returns false so the not-yet-wired case degrades to resumable, the
	// legacy behaviour.
	var gate *AttemptCommitGate
	defer func() {
		if r := recover(); r != nil {
			slog.Error("responses stream panic recovered", "panic", streamLogValue(ctx, r), "stack", string(debug.Stack()), "request_id", requestID)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_panic")
			}
			outcome.Interrupted = true
			outcome.Reason = "stream_panic"
			outcome.Kind = errorsx.KindUpstreamDown
			outcome.Resumable = !attemptHasClientSemanticOutput(gate, 0)
		}
	}()
	// P1-4 fix (2026-08-28): Initialize gate BEFORE any potentially-panicking code
	// (such as currentStreamRuntimeConfig) to ensure panic recovery sees a non-nil
	// gate when semantic output determination is needed.
	w, gate = wrapAttemptWriter(ctx, w, ProtocolOpenAIResponses)
	runtimeCfg := currentStreamRuntimeConfig()

	// SR-W1: route client frames through the attempt commit gate.
	// Disabled (default) this is the identity function — legacy wire bytes.
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return StreamOutcome{}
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
		// Client connection is dead before any frame — including headers —
		// reaches the wire. A transparent retry would re-attempt the same
		// header flush on the same dead connection, wasting an upstream call.
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
	}

	respID := "resp_"
	msgID := "msg_"
	if len(requestID) > 24 {
		respID += requestID[:24]
		msgID += requestID[8:24]
	} else {
		respID += requestID
		msgID += requestID
	}
	createdAt := int(time.Now().Unix())
	chunkCount := 0

	initialResp := map[string]any{
		"type": "response.created",
		"response": map[string]any{
			"id":         respID,
			"object":     "response",
			"created_at": createdAt,
			"model":      clientModel,
			"status":     "in_progress",
			"output":     []any{},
		},
	}
	writeSSE(w, "response.created", initialResp)
	flusher.Flush()

	outputItem := map[string]any{
		"type":         "response.output_item.added",
		"output_index": 0,
		"item": map[string]any{
			"type":    "message",
			"id":      msgID,
			"status":  "in_progress",
			"role":    "assistant",
			"content": []any{},
		},
	}
	writeSSE(w, "response.output_item.added", outputItem)
	flusher.Flush()

	contentPart := map[string]any{
		"type":          "response.content_part.added",
		"item_id":       msgID,
		"output_index":  0,
		"content_index": 0,
		"part": map[string]any{
			"type":        "output_text",
			"text":        "",
			"annotations": []any{},
		},
	}
	writeSSE(w, "response.content_part.added", contentPart)
	flusher.Flush()

	// P1-2 fix (2026-08-28): ctx is now a function parameter, removed redundant declaration.

	// BUG-1 fix: hold the body closer so readNextStreamLine can close it on
	// chunk timeout, unblocking the ReadString goroutine immediately.
	bodyCloser := resp.Body
	reader := bufio.NewReaderSize(bodyCloser, streamBufSize)
	lastSend := time.Now()

	fullText := ""
	finalFinishReason := ""
	// 2026-09-09 audit round 3: surface usage.prompt_tokens_details.cached_tokens
	// so the capture's cache columns stop being NULL on streaming responses.
	upstreamDoneReceived := false

	firstLine, err := readLineWithTimeoutAndCloser(ctx, reader, bodyCloser, runtimeCfg.firstByteTimeout)
	if err != nil {
		if capture != nil {
			capture.MarkInterruptedWithReason("first_byte_timeout")
		}
		slog.Warn("responses stream first-byte timeout",
			"error", streamLogValue(ctx, err),
			"first_byte_timeout_seconds", int(runtimeCfg.firstByteTimeout.Seconds()),
			"hint", "if frequent, increase LLM_GATEWAY_FIRST_BYTE_TIMEOUT or admin config (default 120s)",
		)
		if attemptHasClientSemanticOutput(gate, 0) {
			writeResponsesIncomplete(w, flusher, respID, msgID, createdAt, clientModel, fullText, "first_byte_timeout")
		}
		outcome.Interrupted = true
		outcome.Reason = "first_byte_timeout"
		// ★ 2026-10-24 magpie 19 类 rest 词表轮（§6-P0-4）：首字节超时**不是**
		//   流中超时。magpie 的契约是「第一次放过、反复才罚、罚在模型粒度」
		//   ⇒ 必须与 KindStreamTimeout（流中超时，固定 5 分钟绑定冷却）分开，
		//   否则"第一次就罚"这条判据无法表达。
		outcome.Kind = errorsx.KindFirstByteTimeout
		outcome.Resumable = !attemptHasClientSemanticOutput(gate, 0)
		return outcome
	}

	processLine := func(line string) {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "data: ") {
			return
		}
		data := line[6:]
		if data == "[DONE]" {
			upstreamDoneReceived = true
			return
		}

		var chunk map[string]json.RawMessage
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return
		}

		if _, ok := chunk["usage"]; ok {
			// 2026-10-27 缓存监测轮：捕获走共享 usage 变量表（usage.go），与
			// 其余流式/非流式路径同一把尺子。此前这里的窄解析只认 chat 的
			// prompt_tokens_details.cached_tokens ⇒ cache_write 恒为 nil，
			// Responses 原生 input_tokens_details 形状也读不到。
			ud := ExtractUsageFromChunk(data)
			if capture != nil {
				capture.ObserveUsage(ud.PromptTokens, ud.CompletionTokens, ud.CacheReadTokens, ud.CacheWriteTokens)
				if ud.CacheWriteTTLShort != nil || ud.CacheWriteTTLLong != nil {
					capture.ObserveCacheWriteSplit(ud.CacheWriteTTLShort, ud.CacheWriteTTLLong)
				}
				// P2-B (2026-11-23): 接通多模态 token 到 capture
				if ud.ReasoningTokens != nil || ud.ImageTokens != nil || ud.AudioTokens != nil || ud.VideoTokens != nil {
					capture.ObserveMultimodalTokens(ud.ReasoningTokens, ud.ImageTokens, ud.AudioTokens, ud.VideoTokens)
				}
			}
		}

		var choices []map[string]any
		if raw, ok := chunk["choices"]; ok {
			//nolint:errcheck // test parse, non-critical
			json.Unmarshal(raw, &choices)
		}
		if len(choices) == 0 {
			return
		}

		choice := choices[0]
		if fr, ok := choice["finish_reason"].(string); ok && fr != "" {
			finalFinishReason = fr
		}

		delta, _ := choice["delta"].(map[string]any)
		if delta == nil {
			return
		}

		textDelta, _ := delta["content"].(string)
		if textDelta != "" {
			chunkCount++
			fullText += textDelta
			deltaEvent := map[string]any{
				"type":          "response.output_text.delta",
				"item_id":       msgID,
				"output_index":  0,
				"content_index": 0,
				"delta":         textDelta,
			}
			writeSSE(w, "response.output_text.delta", deltaEvent)
			lastSend = time.Now()
			if capture != nil {
				capture.ObservePayload(fmt.Sprintf(`{"type":"response.output_text.delta","delta":%q,"item_id":%q}`, textDelta, msgID), "", false)
			}
		}
	}

	if firstLine != "" {
		normalizedLine, hasCombinedDone := splitCombinedDoneFrame(firstLine)
		firstLine = normalizedLine
		if hasCombinedDone {
			reader = prependDoneFrame(reader)
		}
		processLine(firstLine)
	}

	for {
		stop := false
		readResult := readNextStreamLine(ctx, reader, bodyCloser, w, &lastSend, runtimeCfg)
		if readResult.err != nil {
			switch readResult.state {
			case streamReadCanceled:
				slog.Debug("responses stream client disconnected")
				if capture != nil {
					capture.MarkInterruptedWithReason("client_disconnected")
				}
				if attemptHasClientSemanticOutput(gate, chunkCount) {
					writeResponsesIncomplete(w, flusher, respID, msgID, createdAt, clientModel, fullText, "client_disconnected")
				}
				outcome.Interrupted = true
				outcome.Reason = "client_cancel"
				outcome.Kind = errorsx.KindCanceled
				return outcome
			case streamReadEOF:
				if !upstreamDoneReceived {
					if capture != nil {
						capture.MarkInterruptedWithReason("eof_without_done")
					}
					outcome = StreamOutcome{
						Interrupted: true,
						Reason:      "eof_without_done",
						Kind:        errorsx.KindUpstreamDown,
						Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
						ChunkCount:  chunkCount,
					}
					return outcome
				}
				stop = true
			case streamReadTimeout:
				slog.Warn("responses stream read timeout", "error", streamLogValue(ctx, readResult.err))
				if capture != nil {
					capture.MarkInterruptedWithReason("stream_timeout")
				}
				if attemptHasClientSemanticOutput(gate, chunkCount) {
					writeResponsesIncomplete(w, flusher, respID, msgID, createdAt, clientModel, fullText, "stream_timeout")
				}
				outcome.Interrupted = true
				outcome.Reason = "stream_timeout"
				outcome.Kind = errorsx.KindStreamTimeout
				outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
				outcome.ChunkCount = chunkCount
				return outcome
			default:
				failure := streamReadFailureOutcome(readResult.err, chunkCount)
				slog.Warn("responses stream read error", "error", streamLogValue(ctx, readResult.err), "kind", failure.Kind, "reason", failure.Reason)
				if capture != nil {
					capture.MarkInterruptedWithReason(failure.Reason)
				}
				if attemptHasClientSemanticOutput(gate, chunkCount) {
					writeResponsesIncomplete(w, flusher, respID, msgID, createdAt, clientModel, fullText, failure.Reason)
				}
				outcome = failure
				// Gate-aware resumability. streamReadFailureOutcome hardcodes
				// Resumable=true; a read failure after the client already saw
				// semantic output must NOT be transparently retried — the next
				// supplier node would duplicate committed bytes. Mirrors the
				// eof_without_done and stream_timeout branches above.
				outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
				return outcome
			}
		}

		if stop {
			break
		}

		line := readResult.line
		normalizedLine, hasCombinedDone := splitCombinedDoneFrame(line)
		line = normalizedLine
		if hasCombinedDone {
			reader = prependDoneFrame(reader)
		}

		if line == "" {
			continue
		}
		processLine(line)
		// Incremental integrity breach: the text observer flagged a
		// repeated-content loop mid-stream. Cut the stream so the executor's
		// recoverable-interruption path can failover to another candidate.
		// Mirrors stream.go's three ObserveChunk sites.
		if capture != nil && capture.IntegrityBreached() {
			if gate.MayWriteTerminal() {
				writeResponsesIncomplete(w, flusher, respID, msgID, createdAt, clientModel, fullText, capture.IntegrityBreachReason())
			}
			return integrityBreachOutcome(capture, 0)
		}
	}

	// SR-W1: the completed-response tail is terminal rendering. While the
	// gate holds an uncommitted attempt (deferred survival mode) it must not
	// fabricate a completed response — e.g. an empty stream stays discardable.
	if !gate.MayWriteTerminal() {
		return outcome
	}
	textDone := map[string]any{
		"type":          "response.output_text.done",
		"item_id":       msgID,
		"output_index":  0,
		"content_index": 0,
		"text":          fullText,
	}
	writeSSE(w, "response.output_text.done", textDone)

	itemStatus := "completed"
	if finalFinishReason == "length" {
		itemStatus = "incomplete"
	}

	doneItem := map[string]any{
		"type":         "response.output_item.done",
		"output_index": 0,
		"item": map[string]any{
			"type":   "message",
			"id":     msgID,
			"status": itemStatus,
			"role":   "assistant",
			"content": []map[string]any{
				{"type": "output_text", "text": fullText, "annotations": []any{}},
			},
		},
	}
	writeSSE(w, "response.output_item.done", doneItem)

	completedResp := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":         respID,
			"object":     "response",
			"created_at": createdAt,
			"model":      clientModel,
			"status":     itemStatus,
			"output": []map[string]any{
				{
					"type":   "message",
					"id":     msgID,
					"status": itemStatus,
					"role":   "assistant",
					"content": []map[string]any{
						{"type": "output_text", "text": fullText, "annotations": []any{}},
					},
				},
			},
		},
	}
	writeSSE(w, "response.completed", completedResp)
	flusher.Flush()

	if capture != nil {
		capture.ObservePayload(`{"type":"response.completed"}`, finalFinishReason, true)
	}
	return outcome
}

func writeResponsesIncomplete(w http.ResponseWriter, flusher http.Flusher, respID, msgID string, createdAt int, clientModel, fullText, reason string) {
	var output []map[string]any
	if fullText != "" {
		output = []map[string]any{
			{
				"type":   "message",
				"id":     msgID,
				"status": "incomplete",
				"role":   "assistant",
				"content": []map[string]any{
					{"type": "output_text", "text": fullText, "annotations": []any{}},
				},
			},
		}
	}

	incompleteResp := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":                 respID,
			"object":             "response",
			"created_at":         createdAt,
			"model":              clientModel,
			"status":             "incomplete",
			"incomplete_details": map[string]any{"reason": reason},
			"output":             output,
		},
	}
	writeSSE(w, "response.completed", incompleteResp)
	flusher.Flush()
}
