package streaming

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/internal/emptyoutcome"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
	"github.com/kaixuan/llm-gateway-go/internal/routedmodel"
	"github.com/kaixuan/llm-gateway-go/internal/sse"
	vendorstrip "github.com/kaixuan/llm-gateway-go/internal/vendorstrip"
	"github.com/kaixuan/llm-gateway-go/metrics"
)

const (
	streamBufSize       = 64 * 1024
	sseKeepaliveComment = ": keep-alive\n\n"

	// 2026-07-15: empty-stream content-gate parameters.
	// The gate buffers up to emptyGateMaxChunks chunks (64 KiB total) before
	// any byte is committed to the client. If a chunk with real content
	// arrives, the buffer is flushed and we switch to write-through (no
	// latency penalty for normal streams). If [DONE] arrives while still
	// buffering with zero content seen, we return Resumable=true so the
	// executor transparently fails over to the next candidate — killing the
	// NIM (Provider 18) ~13% empty-response rate.
	emptyGateMaxChunks = 8
	emptyGateMaxBytes  = 64 * 1024
)

// qualityFixModeCtxKey is the context value key used to thread the
// per-provider quality_fix_mode (017_quality_fix_mode.sql) from the
// routing executor into the relay-side stream reader. The executor
// sets it via SetQualityFixModeOnContext before the upstream call;
// the stream reader pulls it out via qualityFixModeFromContext on
// every line.
type qualityFixModeCtxKey struct{}

// SetQualityFixModeOnContext stamps the provider's quality_fix_mode
// onto the given context. Empty string ⇒ "no mode set" (off by
// default). The routing executor calls this before issuing the
// upstream request so the relay stream reader can look it up without
// needing direct access to the provider.Candidate struct.
func SetQualityFixModeOnContext(ctx context.Context, mode string) context.Context {
	return context.WithValue(ctx, qualityFixModeCtxKey{}, mode)
}

// qualityFixModeFromContext returns the mode stashed by
// SetQualityFixModeOnContext, or empty string if none was set. The
// stream reader calls this once per chunk; the cost is one map lookup
// which is fine on the hot path.
func qualityFixModeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(qualityFixModeCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// Wave4-D2 (2026-09-22): chunkHasContent and isEmptySemanticDelta moved to
// internal/emptyoutcome (ChatChunkHasOutput / ChatSemanticDelta) — the single
// empty-outcome semantic table shared with the executors copy and the
// responses bridge. Package-local aliases keep the gate call sites readable.
func chunkHasContent(payload string) bool {
	return emptyoutcome.ChatChunkHasOutput(payload)
}

func isEmptySemanticDelta(payload string) bool {
	return emptyoutcome.ChatSemanticDelta(payload)
}

// chatLineIsReasoningOnly reports whether a chat SSE payload carries model
// deliberation but **no** assistant answer (no content, no named tool call,
// no audio).
//
// 2026-12-07（211 生产取证轮）：这是「客户端只看到思考、没看到答案」这个
// 状态的**可证**判据 —— 它让 attempt 的可丢弃性（⇒ 可透明换候选）成为
// 读数而不是推断。与 internal/emptyoutcome 的口径一致：reasoning 不是
// assistant答案（属主裁决 2026-10-17）。
//
// 两种方言都认：OpenAI 标准的 `reasoning_content` 与 Ollama 风格的
// `reasoning`（internal/ir 的 alias 已统一读入 IR）。
func chatLineIsReasoningOnly(payload string) bool {
	if payload == "" || payload == "[DONE]" {
		return false
	}
	chunk, err := ir.ParseOpenAIStreamChunk("data: " + payload + "\n\n")
	if err != nil || chunk == nil || chunk.Delta == nil {
		return false
	}
	if chunk.Delta.ReasoningContent == "" {
		return false
	}
	// Reasoning AND an answer in the same frame ⇒ it is an answer frame
	// (the reasoning rides along) ⇒ not reasoning-only.
	return !emptyoutcome.ChatChunkHasOutput(payload)
}

// gateBufferedFinishWithoutOutput reports whether the empty-stream gate's
// buffer carries a finish_reason with zero agent-visible output — the
// MiniMax "close after finish_reason, no [DONE]" shape while still buffering.
func gateBufferedFinishWithoutOutput(buffered []string) bool {
	sawFinish := false
	for _, l := range buffered {
		payload := extractPayload(l)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		if chunkHasContent(payload) {
			return false
		}
		chunk, err := ir.ParseOpenAIStreamChunk(l)
		if err == nil && chunk != nil && chunk.FinishReason != "" {
			sawFinish = true
		}
	}
	return sawFinish
}

func earlyEmptyOutcome(capture *audit.StreamCapture) *StreamOutcome {
	if capture != nil {
		capture.MarkInterruptedWithReason("early_empty_detection")
	}
	return &StreamOutcome{
		Interrupted: true,
		Reason:      "early_empty_detection",
		Kind:        errorsx.KindEmptyResponse,
		Resumable:   true,
		ChunkCount:  0,
	}
}

// runEmptyStreamGate buffers upstream chunks BEFORE writing them to the
// client, so an empty stream (notably the NIM (Provider 18) ~13% failure
// mode: stream opens, sends 1-3 chunks with empty choices, then [DONE])
// can be detected and the executor transparently fails over to the next
// candidate. Architecture mirrors the existing json_error_in_stream /
// first_byte_timeout branches that already return Resumable=true with
// ChunkCount=0 < StreamRetryThreshold(50).
//
// The HTTP 200 + SSE headers are already committed by the caller before
// this gate runs (stream.go:142). On Resumable return the client will see
// 200 + SSE headers + (nothing from this candidate) + the next candidate's
// real chunks — SSE clients tolerate this because no data chunks were
// sent before failover.
//
// Cost: zero added latency for normal streams — the first chunk with real
// content triggers an immediate buffer flush and switch to write-through.
// For pathological all-empty streams, we cap buffering at emptyGateMaxChunks
// / emptyGateMaxBytes then flush+continue (don't block slow models
// indefinitely).
//
// The starting line is the already-transformed first line (quality fix /
// XML coerce / model rewrite / normalize already applied). The gate does
// not re-transform it — it only buffers subsequent lines and applies the
// same transforms to them.
//
// Returns:
//   - gatePassed=true, flushedLines=non-empty: gate flushed the buffer (either
//     because content appeared or because the buffer cap was hit). Caller
//     writes flushedLines via safeWriteSSE and continues with the main loop.
//     lastSend/chunkCount are updated inside this function.
//   - gatePassed=false, outcome!=nil: empty stream detected → caller returns
//     the outcome (Interrupted=true, Resumable=true, ChunkCount=0).
//   - gatePassed=true, flushedLines=nil: timed out / error during buffering,
//     fall through to normal main-loop read.
func runEmptyStreamGate(
	ctx context.Context,
	reader *bufio.Reader,
	bodyCloser io.ReadCloser,
	w http.ResponseWriter,
	flusher http.Flusher,
	norm *Normalizer,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
	clientModel string,
	discoveredUpstream *string,
	startingLine string,
	_ time.Duration,
	lastSend *time.Time,
	chunkCount *int,
	onRawLine func(string),
) (flushedLines []string, outcome *StreamOutcome) {
	return runEmptyStreamGateWithVendor(ctx, reader, bodyCloser, w, flusher, norm, capture, pc, clientModel, discoveredUpstream, startingLine, currentStreamRuntimeConfig().streamChunkTimeout, lastSend, chunkCount, onRawLine, "", nil, false)
}

func runEmptyStreamGateWithVendor(
	ctx context.Context,
	reader *bufio.Reader,
	bodyCloser io.ReadCloser,
	w http.ResponseWriter,
	flusher http.Flusher,
	norm *Normalizer,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
	clientModel string,
	discoveredUpstream *string,
	startingLine string,
	streamChunkTimeout time.Duration,
	lastSend *time.Time,
	chunkCount *int,
	onRawLine func(string),
	vendorCode string,
	stripFn func([]byte) []byte,
	toolsRequested bool,
) (flushedLines []string, outcome *StreamOutcome) {
	if stripFn == nil && vendorCode == "" {
		stripFn = newInferredStreamStripper()
	}
	buffered := make([]string, 0, emptyGateMaxChunks)
	bufferedBytes := 0
	xmlToolCoercer := newStreamXMLToolCallCoercer()
	earlyEmptyChunks := currentStreamRuntimeConfig().emptyStreamEarlyEmptyChunks
	consecutiveEmptyDeltas := 0
	observeEarlyEmptyDelta := func(payload string) *StreamOutcome {
		if earlyEmptyChunks == 0 {
			return nil
		}
		if chunkHasContent(payload) {
			consecutiveEmptyDeltas = 0
			return nil
		}
		if payload == "" || strings.HasPrefix(strings.TrimSpace(payload), ":") {
			return nil
		}
		if !isEmptySemanticDelta(payload) {
			consecutiveEmptyDeltas = 0
			return nil
		}
		consecutiveEmptyDeltas++
		// 2026-09-01: the early-empty counter was invisible, so an
		// empty_response verdict left no evidence of how many empty deltas
		// preceded it or what they looked like. Debug level plus a truncated
		// preview on protected routes let operators reconstruct empty
		// bursts. Local responses can contain unmasked prompts.
		slog.Debug("early_empty_delta_detected",
			"vendor_code", vendorCode,
			"client_model", clientModel,
			"consecutive", consecutiveEmptyDeltas,
			"threshold", earlyEmptyChunks,
			"payload_preview", streamLogValue(ctx, truncateForLog(payload, 120)),
		)
		if consecutiveEmptyDeltas >= earlyEmptyChunks {
			slog.Warn("early_empty_threshold_reached",
				"vendor_code", vendorCode,
				"client_model", clientModel,
				"consecutive", consecutiveEmptyDeltas,
				"threshold", earlyEmptyChunks,
			)
			return earlyEmptyOutcome(capture)
		}
		return nil
	}
	if startingLine != "" {
		var errCode int
		startingLine, errCode, _ = stripChunkFieldsForVendor(startingLine, vendorCode, stripFn)
		if errCode != 0 {
			if capture != nil {
				capture.MarkInterruptedWithReason("minimax_base_resp_error")
			}
			return nil, &StreamOutcome{
				Interrupted: true,
				Reason:      "upstream_error",
				Kind:        classifyMiniMaxStatusCodeInline(errCode),
				Resumable:   true,
				ChunkCount:  0,
			}
		}
		buffered = append(buffered, startingLine)
		bufferedBytes += len(startingLine)
		startingPayload := extractPayload(startingLine)
		if startingPayload == "[DONE]" {
			// 2026-09-01 P0 observability: log empty stream with available context.
			// Detailed provider/credential/model context is logged by the executor
			// when it classifies the outcome as empty_response.
			streamLogFromContext(ctx, nil).Warn("stream_empty_on_first_chunk",
				"first_chunk_content", startingPayload,
				"reason", "immediate_done",
			)
			if capture != nil {
				capture.MarkInterruptedWithReason("empty_stream_no_content")
			}
			return nil, &StreamOutcome{
				Interrupted: true,
				Reason:      "empty_stream_no_content",
				Resumable:   true,
			}
		}
		if chunkHasContent(startingPayload) {
			return buffered, nil
		}
		if outcome := observeEarlyEmptyDelta(startingPayload); outcome != nil {
			return nil, outcome
		}
	}

	for {
		// Read the next upstream line, with the same first-byte / inter-chunk
		// timeout semantics as the main loop.
		line, err := readLineWithTimeoutAndCloser(ctx, reader, bodyCloser, streamChunkTimeout)
		if err != nil {
			// Nothing buffered by the gate has reached the client yet. Preserve
			// the read classification so the executor can fail over instead of
			// treating the closed upstream as a clean EOF.
			state := classifyStreamReadError(ctx, err)
			failure := StreamOutcome{
				Interrupted: true,
				Reason:      "read_error",
				Kind:        errorsx.KindUpstreamDown,
				Resumable:   true,
			}
			switch state {
			case streamReadCanceled:
				failure.Reason = "client_cancel"
				failure.Kind = errorsx.KindCanceled
				failure.Resumable = false
			case streamReadTimeout:
				failure.Reason = "stream_timeout"
				failure.Kind = errorsx.KindStreamTimeout
			case streamReadEOF:
				// Magpie emptyReply (2026-10-17): MiniMax closes after
				// finish_reason without [DONE] while the empty gate is still
				// buffering. If the buffer has a finish_reason and zero
				// agent-visible output (phantoms/usage/role only), surface
				// KindEmptyResponse — not eof_without_done — so the executor
				// retries the way Magpie does on emptyReply.
				if gateBufferedFinishWithoutOutput(buffered) {
					failure.Reason = "openai_empty_response"
					failure.Kind = errorsx.KindEmptyResponse
					failure.Resumable = true
					failure.ChunkCount = 0
				} else {
					failure.Reason = "eof_without_done"
					failure.Kind = errorsx.KindUpstreamDown
				}
			}
			if capture != nil {
				capture.MarkInterruptedWithReason(failure.Reason)
			}
			return nil, &failure
		}

		if routedmodel.IsComment(line) {
			continue
		}
		normalizedLine, hasCombinedDone := splitCombinedDoneFrame(line)
		line = normalizedLine
		var errCode int
		line, errCode, _ = stripChunkFieldsForVendor(line, vendorCode, stripFn)
		if errCode != 0 {
			if capture != nil {
				capture.MarkInterruptedWithReason("minimax_base_resp_error")
			}
			return nil, &StreamOutcome{
				Interrupted: true,
				Reason:      "upstream_error",
				Kind:        classifyMiniMaxStatusCodeInline(errCode),
				Resumable:   !attemptHasClientSemanticOutput(nil, *chunkCount),
				ChunkCount:  *chunkCount,
			}
		}
		if onRawLine != nil {
			onRawLine(line)
		}

		// Observe chunks in capture for audit, but do NOT count them as
		// "sent to client" — nothing reached the wire during buffering.
		payload := extractPayload(line)
		if payload != "" && capture != nil {
			if chunk, perr := ir.ParseOpenAIStreamChunk(line); perr == nil {
				capture.ObserveChunk(chunk)
				// 2026-07-28: capture the upstream-returned model
				// (the first SSE chunk carries it under
				// `chat.completion.chunk.model`). Used by the
				// integrity detector at end-of-stream to detect
				// silent model substitution. The Anthropic side
				// already records model via message_start in
				// anthropic_passthrough_stream.go:195; this closes
				// the OpenAI SSE gap.
				if chunk.Model != "" {
					capture.SetRespModelIfEmpty(chunk.Model)
				}
				if capture.IntegrityBreached() {
					return nil, ptrStreamOutcome(integrityBreachOutcome(capture, *chunkCount))
				}
			}
		}

		// Apply the same line transforms the main loop would apply, so
		// flushed chunks are byte-identical to what write-through would
		// have produced (quality fix / XML coerce / model rewrite / norm).
		line = applyGateLineTransforms(ctx, line, clientModel, discoveredUpstream, norm, capture, toolsRequested, xmlToolCoercer)

		buffered = append(buffered, line)
		bufferedBytes += len(line)
		transformedPayload := extractPayload(line)
		if hasCombinedDone {
			buffered = append(buffered, "data: [DONE]\n")
			break
		}

		// [DONE] while buffering: classify and decide.
		if transformedPayload == "[DONE]" {
			// R-vapeur3 (2026-09-30): the break used to drop the [DONE] line
			// itself, so a stream whose terminal arrived while the gate was
			// still buffering flushed everything except the terminal. Mirror
			// the hasCombinedDone branch above and carry the line through.
			// R36-B4: the append of `line` that used to sit here is removed.
			// `line` is already appended unconditionally at the top of this
			// iteration, so the extra append emitted the SAME frame twice —
			// two `data: [DONE]` frames on the wire for any input that
			// reaches this branch. Compare the hasCombinedDone branch above,
			// which appends a *synthesized* "data: [DONE]\n" precisely because
			// that `line` had its [DONE] stripped; here `line` still carries it
			// and is already buffered. The break alone is correct.
			break
		}

		// Real content seen? Flush immediately. This is the common case
		// for normal streams — first content chunk arrives, gate exits,
		// caller writes flushed lines and continues write-through.
		if chunkHasContent(transformedPayload) {
			return buffered, nil
		}
		if outcome := observeEarlyEmptyDelta(transformedPayload); outcome != nil {
			return nil, outcome
		}

		// Buffer cap: too many chunks / bytes without content. Likely a
		// degenerate stream (usage-only blocks, role announcements, etc.).
		// Flush and fall through to write-through — don't block slow models.
		if len(buffered) >= emptyGateMaxChunks || bufferedBytes >= emptyGateMaxBytes {
			return buffered, nil
		}
	}

	// Loop exited because [DONE] was seen while still buffering.
	// Look back: did any buffered chunk have real content?
	sawContent := false
	for _, l := range buffered {
		if chunkHasContent(extractPayload(l)) {
			sawContent = true
			break
		}
	}
	if !sawContent {
		// 2026-09-01 P0 observability: log empty stream detected after buffering.
		// Detailed provider/credential context is logged by the executor.
		streamLogFromContext(ctx, nil).Warn("stream_empty_after_buffering",
			"buffered_chunks", len(buffered),
			"reason", "no_content_before_done",
		)
		// Empty stream — signal Resumable failover. The executor will
		// continue to the next candidate. We do NOT write [DONE] to the
		// client, so the next candidate's stream begins cleanly.
		// 2026-12-20（211 日志取证轮）：同一个上游行为在三条路径上必须给同一个
		// 原因。缓冲里带 finish_reason 而无输出 = 上游**已用自己的终态收尾**却
		// 没有答案（MiniMax 短思考撞 max_tokens）—— 与上面 EOF 分支
		// （gateBufferedFinishWithoutOutput ⇒ openai_empty_response）和主循环
		// （finish_reason 后 [DONE] 判空）同义 ⇒ 记 openai_empty_response，让策略层
		// 按无答案终态处理。没有 finish_reason 的才是「空流」（NIM：1~3 个空
		// choices 后 [DONE]）—— 保持 empty_stream_no_content 与既有重试梯子。
		reason := "empty_stream_no_content"
		var kind errorsx.ErrorKind
		if gateBufferedFinishWithoutOutput(buffered) {
			reason = "openai_empty_response"
			kind = errorsx.KindEmptyResponse
		}
		if capture != nil {
			capture.MarkInterruptedWithReason(reason)
		}
		*chunkCount = 0
		_ = lastSend
		return nil, &StreamOutcome{
			Interrupted: true,
			Reason:      reason,
			Kind:        kind,
			Resumable:   true,
			ChunkCount:  0,
		}
	}

	// Had content + [DONE] — flush all buffered chunks to the client and
	// continue write-through (the caller will resume the main loop).
	return buffered, nil
}

// applyGateLineTransforms runs quality-fix + XML-coerce + model-rewrite +
// normalize on a line that the content gate is buffering. Mirrors the
// transformations the main loop applies at stream.go:467-504 so flushed
// chunks are byte-identical to write-through output.
func applyGateLineTransforms(
	ctx context.Context,
	line string,
	clientModel string,
	discoveredUpstream *string,
	norm *Normalizer,
	capture *audit.StreamCapture,
	toolsRequested bool,
	xmlToolCoercer *streamXMLToolCallCoercer,
) string {
	qualityMode := qualityFixModeFromContext(ctx)
	if qualityMode != "" && qualityMode != QualityModeOff && capture != nil {
		flags, seen := capture.QualityStateSnapshot()
		newLine, newFlags, newSeen := ProcessStreamLine(line, qualityMode, flags, seen)
		if newLine != "" {
			line = newLine
		}
		if len(newFlags) > 0 {
			capture.SetQualityFlags(newFlags)
		}
		if newSeen != nil {
			capture.SetQualitySeenToolCallIDs(newSeen)
		}
	}
	if xmlToolCoercer != nil {
		line = xmlToolCoercer.apply(line, toolsRequested)
	} else {
		line = coerceXMLToolCallsInStreamLine(line, toolsRequested)
	}
	if clientModel != "" && *discoveredUpstream == "" {
		*discoveredUpstream = extractModelFromChunk(line)
	}
	if clientModel != "" {
		line = replaceModelInChunk(line, clientModel, *discoveredUpstream)
	}
	if norm != nil {
		line = string(norm.NormalizeChunk([]byte(line), true))
	}
	return line
}

type StreamOutcome struct {
	Interrupted bool
	Reason      string
	Resumable   bool // Whether the stream can be resumed with a different credential
	ChunkCount  int  // Number of chunks sent before interruption
	// TerminalRendered (2026-09-23 critique round) latches that THIS bridge
	// already wrote a protocol terminal envelope (§11.6 eof_without_done
	// frame, stream-timeout frame, anthropic interruption events) for a
	// committed-output interruption — or synthesized the [DONE] on the
	// benign success path (finish_reason-then-EOF, R59 audit S1-F6 note:
	// inert there since Interrupted=false produces no error chain, kept for
	// wire-truth symmetry). The executor wraps the returned error
	// with errorsx.ErrProtocolTerminalRendered so the handler's blackhole
	// guard prevents a second terminal after the first. Keep field-identical
	// with the executors.StreamOutcome alias.
	TerminalRendered bool

	// Kind (2026-07-28 §5.6) is the structured errorsx.ErrorKind
	// the executor assigns to the interruption. When non-empty,
	// streamErrorKindForDetailCode prefers it over the legacy
	// detail-code switch.
	Kind errorsx.ErrorKind
}

// integrityBreachOutcome converts a latched capture integrity breach into
// the common stream interruption shape. The observer itself only reports
// the breach; transformers call this helper at their public capture update
// points so the executor's existing recoverable-stream failover path can
// decide whether another candidate may retry.
func integrityBreachOutcome(capture *audit.StreamCapture, chunkCount int) StreamOutcome {
	reason := "integrity_breach"
	if capture != nil {
		if r := capture.IntegrityBreachReason(); r != "" {
			reason = r
		}
		capture.MarkInterruptedWithReason(reason)
	}
	// ★ 2026-10-24 magpie 19 类 rest 词表轮（§6-P0-3）：**回复陷入循环**必须与
	//   「空回复」分开 —— magpie 的 failLoop 理由是「是模型转圈，不是账号的锅」
	//   （magpie internal/gateway/routing.go:319-321）⇒ 休息粒度取 (凭据,模型)，
	//   **不罚账号**；而 KindEmptyResponse 走的是另一条归责路径。
	kind := errorsx.KindEmptyResponse
	if reason == audit.BreachReasonRepeatedContent {
		kind = errorsx.KindReplyLoop
	}
	return StreamOutcome{
		Interrupted: true,
		Reason:      reason,
		Resumable:   true,
		ChunkCount:  chunkCount,
		Kind:        kind,
	}
}

// writeChatInterruptedTail renders the OpenAI chat-completions protocol
// terminal frames after an integrity-breach cut (audit #3): one empty-delta
// chat.completion.chunk carrying finish_reason="length" followed by the
// data: [DONE] sentinel. Without it a committed client (one that already
// saw semantic deltas) is left hanging on a truncated SSE stream — OpenAI
// SDKs block forever waiting for [DONE].
//
// Gate layering mirrors the Responses bridge (responsesScaffold.finishInterrupted):
// the tail renders only for attempts the client already owns —
// MayWriteTerminal (committed / immediate / gate-disabled) or, for the nil
// legacy gate, client-visible chunk evidence. Uncommitted attempts stay
// byte-silent so the survival coordinator can discard the buffer and fail
// over transparently (outcome-only).
func writeChatInterruptedTail(ctx context.Context, w http.ResponseWriter, pc *pendingCapturer, gate *AttemptCommitGate, usage *ir.StreamUsage) {
	if !(gate.MayWriteTerminal() || attemptHasClientSemanticOutput(gate, 0)) {
		return
	}
	// An all-zero usage block is noise, not information — omit it.
	if usage != nil && usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.TotalTokens == 0 {
		usage = nil
	}
	tail := (&ir.StreamChunk{
		Type:           ir.ChunkTypeDelta,
		Delta:          &ir.StreamDelta{},
		FinishReason:   "length",
		Usage:          usage,
		SourceProtocol: ir.ProtocolOpenAIChat,
	}).SerializeOpenAI("", "", 0)
	tailWritten := true
	if tail != "" {
		tailWritten = safeWriteSSE(ctx, w, tail)
		if pc != nil {
			pc.append(tail)
		}
	}
	done := "data: [DONE]\n\n"
	doneWritten := safeWriteSSE(ctx, w, done)
	if pc != nil {
		pc.append(done)
	}
	flushed := true
	if flusher, ok := w.(http.Flusher); ok {
		flushed = safeFlush(ctx, flusher)
	}
	if tailWritten && doneWritten && flushed {
		gate.MarkTerminalRendered()
	}
}

func ptrStreamOutcome(o StreamOutcome) *StreamOutcome { return &o }

// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamChat(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outboundModel string, norm *Normalizer) StreamOutcome {
	return StreamChatWithCapture(ctx, w, resp, clientModel, outboundModel, norm, nil)
}

// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamChatWithCapture(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outboundModel string, norm *Normalizer, capture *audit.StreamCapture) StreamOutcome {
	return StreamChatWithCaptureAndToolFallback(ctx, w, resp, clientModel, outboundModel, norm, capture, false, nil)
}

// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamChatWithCaptureAndToolFallback(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outboundModel string, norm *Normalizer, capture *audit.StreamCapture, toolsRequested bool, stripFn func([]byte) []byte) (outcome StreamOutcome) {
	return StreamChatWithPendingCapture(ctx, w, resp, clientModel, outboundModel, norm, capture, toolsRequested, stripFn, nil)
}

// StreamChatWithPendingCapture (Track C C2, 2026-06-18) extends
// StreamChatWithCaptureAndToolFallback with an optional
// pendingCapturer. When supplied, every chunk the upstream
// sends is recorded into the capturer's buffer in addition
// to being forwarded to the client — regardless of whether
// the client is still connected. When the stream ends, the
// capturer's finalize is called with the terminal outcome
// so a caller-driven Save() can persist the buffer.
//
// Why this works even when the client is gone:
//   - C1 decoupled the upstream context from the client
//     context when the request carries a session id, so the
//     read loop keeps going past the client disconnect.
//   - safeWriteSSE already recovers from "write to closed
//     conn" panics, so existing w.WriteString calls are safe.
//
// The capturer is intentionally decoupled from the audit
// StreamCapture — it serves a different purpose (replay) with
// different size limits (1 MiB cap here, vs unbounded there).
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamChatWithPendingCapture(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel string,
	norm *Normalizer,
	capture *audit.StreamCapture,
	toolsRequested bool,
	stripFn func([]byte) []byte,
	pc *pendingCapturer,
) (outcome StreamOutcome) {
	return StreamChatWithPendingCaptureAndDiagnosticsWithVendor(ctx, w, resp, clientModel, outboundModel, norm, capture, toolsRequested, stripFn, "", pc, nil)
}

// StreamChatWithPendingCaptureAndDiagnostics forwards an OpenAI stream with
// optional best-effort diagnostics. Diagnostic failures never affect the
// client-visible stream.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamChatWithPendingCaptureAndDiagnostics(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel string,
	norm *Normalizer,
	capture *audit.StreamCapture,
	toolsRequested bool,
	stripFn func([]byte) []byte,
	pc *pendingCapturer,
	diagnostics *DiagnosticContext,
) (outcome StreamOutcome) {
	return StreamChatWithPendingCaptureAndDiagnosticsWithVendor(ctx, w, resp, clientModel, outboundModel, norm, capture, toolsRequested, stripFn, "", pc, diagnostics)
}

// StreamChatWithPendingCaptureAndDiagnosticsWithVendor is the vendor-aware
// implementation. vendorCode is normalized once and is used to ensure vendor
// error envelopes are checked only by the matching sanitizer.
func StreamChatWithPendingCaptureAndDiagnosticsWithVendor(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel string,
	norm *Normalizer,
	capture *audit.StreamCapture,
	toolsRequested bool,
	stripFn func([]byte) []byte,
	vendorCode string,
	pc *pendingCapturer,
	diagnostics *DiagnosticContext,
) (outcome StreamOutcome) {
	if stripFn == nil && vendorCode == "" {
		stripFn = newInferredStreamStripper()
	}
	// Terminal repair state belongs to this request, including its empty-stream gate.
	norm = norm.forStream()
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()

	requestID := ""
	if resp.Request != nil {
		requestID = resp.Request.Header.Get("X-Request-Id")
	}
	diagnosticCollector := &streamDiagnosticCollector{}
	defer func() {
		diagnosticCollector.report(diagnostics, requestID, "openai-completions", "openai-completions", outcome.Interrupted)
	}()

	// Monitor the client transport without emitting probe bytes. The derived
	// context lets blocked upstream reads and provider calls observe a client
	// disconnect while normal writes keep the idle timer fresh.
	ctx, monitor := NewConnectionMonitor(ctx, w)
	defer monitor.Stop()
	w = &monitoredResponseWriter{delegate: w, monitor: monitor}

	// Top-level panic recovery so a panic during streaming (e.g. JSON parse
	// failure, write to a closed connection) does not skip the deferred
	// audit emit in the caller and lose the _request_logs row entirely.
	// Hoist gate above this defer so the recover closure can see it: a
	// panic after the client already saw semantic output must not be
	// classified as transparently resumable (would duplicate committed
	// bytes). Mirrors responses_bridge.go (commit 485f3ca2e) and
	// responses_stream.go. gate stays nil until wrapAttemptWriter assigns
	// it; attemptHasClientSemanticOutput(nil, 0) returns false so the
	// not-yet-wired case degrades to Resumable=true, the same as the
	// sibling paths.
	var gate *AttemptCommitGate
	defer func() {
		if r := recover(); r != nil {
			slog.Error("stream panic recovered", "panic", streamLogValue(ctx, r), "stack", string(debug.Stack()), "client_model", clientModel)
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
		if outcome.Interrupted && outcome.Resumable && gate != nil && !attemptHasClientSemanticOutput(gate, 0) {
			// Retry thresholds count client-visible frames, not frames accepted
			// into holdback. Keep the original count available for diagnostics.
			if outcome.ChunkCount > 0 {
				streamLogFromContext(ctx, nil).Debug("held stream frames excluded from retry threshold",
					"accepted_chunks", outcome.ChunkCount, "client_visible_chunks", 0, "reason", outcome.Reason)
			}
			outcome.ChunkCount = 0
		}
		// Best-effort capture finalise. If the stream completed
		// normally, the capturer holds the full body ready for
		// replay via GET /v1/sessions/{id}/pending-response.
		// If terminated abnormally, the capturer still holds
		// whatever was captured so the admin API can inspect.
		if pc != nil {
			pc.finalize(outcome)
		}
	}()

	runtimeCfg := currentStreamRuntimeConfig()

	// SR-W1: route client frames through the attempt commit gate.
	// Disabled (default) this is the identity function — legacy wire bytes.
	// P1-2 fix (2026-08-28): Pass context to gate for checkpoint propagation.
	w, gate = wrapAttemptWriter(ctx, w, ProtocolOpenAIChat)
	// R-vapeur3 (2026-09-30): an upstream that closes without the SSE
	// blank-line terminator (vapeur relay ends streams with `data: [DONE]\n`
	// + close, raw-log proven) strands the terminal frame in the GateWriter
	// assembly buffer — attempt end is the last chance to put it on the wire.
	// No-op whenever the stream ended with complete frames (pending empty);
	// a discarded attempt's gate refuses the frame, which is ignored here.
	defer drainGateWriterPending(w)
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return StreamOutcome{}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	if !safeFlush(ctx, flusher) {
		if capture != nil {
			capture.MarkInterruptedWithReason("client_write_failed")
		}
		// Client connection is dead before any frame — including headers —
		// reaches the wire. A transparent retry would re-attempt the same
		// header flush on the same dead connection, wasting an upstream call.
		return StreamOutcome{
			Interrupted: true,
			Reason:      "client_write_failed",
			Kind:        errorsx.KindUpstreamDown,
			Resumable:   false,
			ChunkCount:  0,
		}
	}

	// P1-2 fix (2026-08-28): ctx is now a function parameter, removed redundant declaration.

	// BUG-1 fix (2026-06-19): hold a reference to the raw body as an
	// io.ReadCloser so readLineWithTimeoutAndCloser can close it on timeout,
	// unblocking the ReadString goroutine immediately instead of leaking it
	// until StreamTimeout (up to 900 s on the session path).
	bodyCloser := resp.Body
	reader := bufio.NewReaderSize(bodyCloser, streamBufSize)
	discoveredUpstream := ""
	lastSend := time.Now()
	chunkCount := 0 // Track number of chunks sent
	xmlToolCoercer := newStreamXMLToolCallCoercer()

	if clientModel != "" && outboundModel != "" && clientModel != outboundModel {
		slog.Debug("upstream model diff",
			"client_model", clientModel,
			"outbound_model", outboundModel,
		)
	}

	// C1/C2: session-backed streams have an upstream timeout context
	// independent of the client connection. Once a pending capturer is
	// active, a failed client write only disables response writes; the
	// upstream body must still be consumed for replay.
	clientDisconnected := false
	continuationHasToolCall := false
	writeClientLine := func(line string) bool {
		// Belt-and-suspenders: strip again in case a line bypassed
		// stripChunkFieldsForVendor (gate flush / model rewrite paths).
		line = stripPhantomToolCallsFromSSELine(line)
		// Observe the final wire shape, including XML-coerced and nonzero-choice calls.
		continuationHasToolCall = continuationHasToolCall || chatLineStartsToolCall(line)
		if clientDisconnected {
			return false
		}
		if !safeWriteSSE(ctx, w, line) || !safeFlush(ctx, flusher) {
			clientDisconnected = true
			slog.Info("stream client disconnected; continuing upstream capture")
			return false
		}
		return true
	}

	clientWriteFailure := func() bool {
		if !clientDisconnected || pc != nil {
			return false
		}
		// Client connection is gone mid-stream. A transparent retry would
		// re-attempt header writes against the same dead connection,
		// wasting an upstream call regardless of whether semantic output
		// had reached the wire. Mark non-resumable so the executor fails
		// the task instead of transparently retrying. Mirrors the
		// initial-flush site above and the deferred-Finish site in
		// anthropic_bridge.go.
		outcome.Interrupted = true
		outcome.Reason = "client_write_failed"
		outcome.Kind = errorsx.KindCanceled
		outcome.Resumable = false
		outcome.ChunkCount = 0
		if capture != nil {
			capture.MarkInterruptedWithReason("client_write_failed")
		}
		return true
	}

	// ── First-byte timeout ──────────────────────────────────────────

	firstLine, err := readLineWithTimeoutAndCloser(ctx, reader, bodyCloser, runtimeCfg.firstByteTimeout)
	if err != nil {
		state := classifyStreamReadError(ctx, err)
		var firstFailure StreamOutcome
		switch state {
		case streamReadCanceled:
			firstFailure = StreamOutcome{
				Interrupted: true,
				Reason:      "client_cancel",
				Kind:        errorsx.KindCanceled,
				Resumable:   false,
			}
		case streamReadEOF:
			firstFailure = StreamOutcome{
				Interrupted: true,
				Reason:      "eof_without_done",
				Kind:        errorsx.KindUpstreamDown,
				Resumable:   true,
			}
		case streamReadTimeout:
			firstFailure = StreamOutcome{
				Interrupted: true,
				Reason:      "first_byte_timeout",
				// ★ 2026-10-24 magpie 19 类 rest 词表轮（§6-P0-4）：首字节超时
				//   与流中超时分开 —— 前者「第一次放过、反复才罚、罚在模型粒度」。
				Kind:      errorsx.KindFirstByteTimeout,
				Resumable: true,
			}
		default:
			firstFailure = streamReadFailureOutcome(err, 0)
		}
		if capture != nil {
			capture.MarkInterruptedWithReason(firstFailure.Reason)
		}
		if firstFailure.Reason == "first_byte_timeout" {
			slog.Warn("stream first-byte timeout",
				"error", streamLogValue(ctx, err),
				"first_byte_timeout_seconds", int(runtimeCfg.firstByteTimeout.Seconds()),
				"hint", "if frequent, increase LLM_GATEWAY_FIRST_BYTE_TIMEOUT or admin config (default 120s)",
			)
		} else {
			slog.Warn("stream first read failed", "error", streamLogValue(ctx, err), "state", state, "reason", firstFailure.Reason)
		}
		return firstFailure
	}
	if routedmodel.IsComment(firstLine) {
		firstLine = ""
	}
	normalizedFirstLine, hasCombinedDone := splitCombinedDoneFrame(firstLine)
	firstLine = normalizedFirstLine
	if hasCombinedDone {
		reader = prependDoneFrame(reader)
	}

	// upstreamDoneReceived tracks whether the upstream sent the literal
	// "data: [DONE]\n\n" terminator. If the stream ended by EOF without
	// [DONE] (e.g. upstream crashed mid-response), we do NOT want to
	// mark the capture as doneReceived=true — that would misreport an
	// interruption as a clean completion.
	//
	// 2026-07-15: hoisted before the empty-stream gate so the gate can
	// flip it true if its buffered output included [DONE].
	upstreamDoneReceived := false

	// finalFinishReason tracks the last finish_reason seen on an upstream
	// chunk. 2026-09-23 (benign-EOF parity with the responses/anthropic
	// bridges): minimax-style relays close the stream right after the
	// finish_reason chunk instead of emitting [DONE]. A received
	// finish_reason means the stream COMPLETED semantically — the EOF
	// branch below must treat the missing [DONE] as benign upstream
	// non-compliance, not as an eof_without_done failure.
	finalFinishReason := ""

	// sawSemanticOutput tracks whether any chunk WRITTEN TO THE CLIENT
	// carried real assistant semantics (content / named tool_calls / audio),
	// judged by the shared emptyoutcome table (chunkHasContent).
	// r0924b (2026-09-24): finish_reason alone is NOT semantic output — a
	// stream of pure usage/keepalive/role frames diluted past the
	// empty-stream gate cap plus a trailing finish_reason must NOT be
	// promoted to a benign completion (usage-only = EMPTY per the
	// emptyoutcome semantic table, with or without finish_reason). It only
	// feeds the benign-EOF branch below; the eof_without_done structured
	// error paths are unchanged.
	//
	// r1029 (2026-10-17): reasoning_content no longer sets this flag. A
	// reasoning model that spends the whole token budget on deliberation
	// (max_tokens exhausted, content never emitted) must NOT be promoted to a
	// benign success — that is the 154 glm-5.3 empty_model_response path. The
	// thinking channel is still relayed to the client verbatim; only this
	// gate's notion of "the assistant actually answered" narrows.
	sawSemanticOutput := false

	// P0-3 (2026-10-14)：断流原地续问状态。continuationPrefix 累计已发给
	// 客户端的 choices[0].delta.content 纯文本（reasoning/tool_call 片段
	// 不进 prefill，见 accumulateChatContentDelta）；continuationSpent 是
	// 读循环侧的预算防重入（hook 内另有一道 atomic CAS，双保险）；
	// suppressContinuationRole 抑制续问首个 delta 的 role 字段重复——
	// 客户端不应看到第二个 role:assistant 首 帧。
	// continuationAmbiguous（P0-3 审计修复，2026-10-16）：上游一旦出现
	// 多 choice 或非零 index 的语义输出，choice-0-only 的 prefill 无法
	// 表达流状态——永久禁用续问，回落既有 eof_without_done 终态。
	var continuationPrefix strings.Builder
	continuationSpent := false
	continuationAmbiguous := false
	suppressContinuationRole := false

	if firstLine != "" {
		logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "openai-completions"), []byte(firstLine))
		firstRawPayload := extractPayload(firstLine)
		if firstRawPayload != "" && firstRawPayload != "[DONE]" {
			diagnosticCollector.observeRaw([]byte(firstRawPayload))
			if chunk, parseErr := ir.ParseOpenAIStreamChunk(firstLine); parseErr == nil {
				diagnosticCollector.observeChunk(chunk)
				if chunk.Type == ir.ChunkTypeError {
					// P0-3 审计修复：上游首帧即宣告失败——byte-silent
					// 可恢复中断，执行器换候选；不外显供应商错误体，
					// 不续问。首帧阶段必然未提交正文。
					outcome, _ := chatChunkErrorTerminal(ctx, w, flusher, capture, false, 0, chunk)
					return outcome
				}
				if chatStreamChoicesAmbiguous([]byte(firstRawPayload)) {
					continuationAmbiguous = true
				}
				if chunk.FinishReason != "" {
					finalFinishReason = chunk.FinishReason
				}
				accumulateChatContentDelta(chunk, &continuationPrefix)
			} else {
				reportConversionAnomaly(diagnostics, requestID, "openai-completions", "openai-completions", "parse_stream_chunk", []byte(firstRawPayload), parseErr, nil)
			}
			// r0924b: gate-disabled write-through path writes this line
			// verbatim below — record its semantic-ness here (the gate
			// flush-loop site covers the gate-enabled path).
			if !sawSemanticOutput && chunkHasContent(firstRawPayload) {
				sawSemanticOutput = true
			}
		}
		// 2026-06-20 audit fix: when the upstream returns a
		// non-SSE JSON error body (e.g. {"error":{"type":
		// "service_unavailable","message":"积分不足"}}) for a
		// stream request, do NOT pass the body through to the
		// client as if it were a valid first chunk. Treat it
		// as a resumable stream interruption so the executor
		// falls back to the next credential. This branch fires
		// before the firstLine is written to the client, so the
		// client never sees a 200 + the raw JSON error.
		//
		// Resumable=true + ChunkCount=0 < StreamRetryThreshold
		// (default 5) → executor_chat.go:521 will surface this
		// as a streamInterruptedError → executor.go:737 will
		// continue to the next candidate.
		if isErr, errKind, errMsg := isJSONErrorBody([]byte(firstLine)); isErr {
			slog.Warn("stream: upstream returned JSON error instead of SSE",
				"kind", inferencepath.DiagnosticText(ctx, errKind),
				"message", inferencepath.DiagnosticText(ctx, errMsg),
				"client_model", clientModel,
			)
			if capture != nil {
				capture.MarkInterruptedWithReason("json_error_in_stream")
			}
			// Surface a clean SSE error to the client instead of
			// the raw vendor error envelope, so SDK clients can
			// parse it as a normal chat.completion.chunk stream
			// error rather than choking on an unexpected shape.
			terminalVisible := attemptHasClientSemanticOutput(gate, 0)
			if terminalVisible {
				safeWriteSSE(ctx, w, fmt.Sprintf("data: {\"error\":{\"message\":%q,\"type\":%q,\"code\":%q}}\n\n", errMsg, "upstream_error", errKind))
				safeFlush(ctx, flusher)
			}
			outcome.Interrupted = true
			outcome.Reason = "json_error_in_stream"
			outcome.Kind = errorsx.KindUpstreamDown
			outcome.Resumable = !terminalVisible

			outcome.ChunkCount = 0
			return outcome
		}
		var firstErrCode int
		firstLine, firstErrCode, _ = stripChunkFieldsForVendor(firstLine, vendorCode, stripFn)
		if firstErrCode != 0 {
			if capture != nil {
				capture.MarkInterruptedWithReason("minimax_base_resp_error")
			}
			return StreamOutcome{
				Interrupted: true,
				Reason:      "upstream_error",
				Kind:        classifyMiniMaxStatusCodeInline(firstErrCode),
				Resumable:   true,
				ChunkCount:  0,
			}
		}
		// 2026-08-29: Validate SSE frame JSON integrity before attempting to parse.
		// Unstable upstreams (minimax-m3, glm-5.2) occasionally send incomplete JSON
		// (e.g., bare "{" or truncated objects), which causes client-side parsing
		// errors and premature gateway_survival_resume_blocked failures when the
		// garbage reaches the client before the executor can retry. This check
		// catches malformed frames early and marks them as resumable so the survival
		// coordinator can discard within the holdback window and retry transparently.
		if !validateSSEDataFrame(firstLine) {
			payload := extractPayload(firstLine)
			slog.Warn("stream: malformed first SSE frame detected",
				"payload_prefix", streamLogValue(ctx, truncateForLog(payload, 100)),
				"client_model", clientModel,
				"vendor", vendorCode,
				"reason", "incomplete_or_invalid_json",
			)
			if capture != nil {
				capture.MarkInterruptedWithReason("malformed_sse_frame")
			}
			metrics.Global().RecordMalformedSSEFrame(vendorCode, "first_frame")
			// Resumable=true allows survival coordinator to retry within holdback
			// window before any bytes reach the client.
			return StreamOutcome{
				Interrupted: true,
				Reason:      "malformed_sse_frame",
				Kind:        errorsx.KindUpstreamDown,
				Resumable:   true,
				ChunkCount:  0,
			}
		}
		if payload := extractPayload(firstLine); payload != "" && payload != "[DONE]" {
			if _, parseErr := ir.ParseOpenAIStreamChunk(firstLine); parseErr != nil {
				slog.Warn("stream: invalid first SSE chunk", "error", streamLogValue(ctx, parseErr), "client_model", clientModel)
				if capture != nil {
					capture.MarkInterruptedWithReason("invalid_chunk")
				}
				return StreamOutcome{
					Interrupted: true,
					Reason:      "invalid_chunk",
					Kind:        errorsx.KindUpstreamDown,
					Resumable:   true,
				}
			}
		}

		// 2026-06-19 quality fix mode (017_quality_fix_mode.sql). Run

		// before XML coercion so the scanner sees the raw upstream
		// delta.tool_calls shape and can rewrite empty names to
		// __unknown_tool_stream_<i>__. detect_only mode leaves the
		// line byte-identical but still tags the issue in the
		// capture's QualityFlags slice.
		qualityMode := qualityFixModeFromContext(ctx)
		if qualityMode != "" && qualityMode != QualityModeOff && capture != nil {
			flags, seen := capture.QualityStateSnapshot()
			newLine, newFlags, newSeen := ProcessStreamLine(firstLine, qualityMode, flags, seen)
			if newLine != "" {
				firstLine = newLine
			}
			if len(newFlags) > 0 {
				capture.SetQualityFlags(newFlags)
			}
			if newSeen != nil {
				capture.SetQualitySeenToolCallIDs(newSeen)
			}
		}
		firstLine = xmlToolCoercer.apply(firstLine, toolsRequested)
		if clientModel != "" && discoveredUpstream == "" {
			discoveredUpstream = extractModelFromChunk(firstLine)
		}
		if clientModel != "" {
			firstLine = replaceModelInChunk(firstLine, clientModel, discoveredUpstream)
		}

		payload := extractPayload(firstLine)
		if payload != "" && capture != nil {
			// IR-based audit: parse to chunk and observe
			if chunk, err := ir.ParseOpenAIStreamChunk(firstLine); err == nil {
				capture.ObserveChunk(chunk)
				// 2026-07-28: capture upstream model for integrity
				// detector (silent substitution detection).
				if chunk.Model != "" {
					capture.SetRespModelIfEmpty(chunk.Model)
				}
				if capture.IntegrityBreached() {
					outcome = integrityBreachOutcome(capture, chunkCount)
					// audit #3: committed clients get the protocol terminal
					// (finish_reason=length + [DONE]); uncommitted stay silent.
					writeChatInterruptedTail(ctx, w, pc, gate, chunk.Usage)
					return outcome
				}
			}
		}

		if norm != nil {
			firstLine = string(norm.NormalizeChunk([]byte(firstLine), true))
		}

		// 2026-07-15: Empty-stream content-gate. Instead of writing the
		// first chunk immediately, buffer firstLine + subsequent chunks
		// until either real content appears (normal stream → flush
		// immediately, ~0 latency) or [DONE] arrives with zero content
		// (NIM empty-stream failure → Resumable failover to next
		// candidate BEFORE any byte reaches the client).
		//
		// When disabled via LLM_GATEWAY_ENABLE_EMPTY_STREAM_GATE=false
		// or config, fall through to the original write-immediately
		// path so behavior is unchanged from prior releases.
		if currentStreamRuntimeConfig().enableEmptyStreamGate {
			flushedLines, gateOutcome := runEmptyStreamGateWithVendor(

				ctx, reader, bodyCloser, w, flusher, norm, capture, pc,
				clientModel, &discoveredUpstream, firstLine,
				runtimeCfg.streamChunkTimeout, &lastSend, &chunkCount,
				func(line string) {
					logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "openai-completions"), []byte(line))
					payload := extractPayload(line)
					if payload == "" || payload == "[DONE]" {
						return
					}
					diagnosticCollector.observeRaw([]byte(payload))
					if chunk, parseErr := ir.ParseOpenAIStreamChunk(line); parseErr == nil {
						diagnosticCollector.observeChunk(chunk)
					} else {
						reportConversionAnomaly(diagnostics, requestID, "openai-completions", "openai-completions", "parse_stream_chunk", []byte(payload), parseErr, nil)
					}
				},
				vendorCode, stripFn, toolsRequested,
			)

			if gateOutcome != nil {
				return *gateOutcome
			}
			// Write flushed lines and update counters; the last flushed
			// line may be [DONE] or a content chunk — the main loop
			// handles terminator detection and write-through either way.
			for _, l := range flushedLines {
				if pc != nil {
					pc.append(l)
				}
				p := extractPayload(l)
				if p == "[DONE]" {
					upstreamDoneReceived = true
				}
				diagnosticCollector.observeEmittedLine(l)
				// r0924 repair (2026-09-24): the gate's onRawLine callback
				// (1032-1044) parses chunks but does NOT propagate
				// finish_reason upward. Without this re-parse here, a
				// MiniMax-style stream whose finish_reason chunk
				// arrives during gating enters the main loop with
				// finalFinishReason = "" and falls through to the
				// §11.6-pseudo-success "eof_without_done" branch even
				// when the upstream DID complete semantically.
				// Mirrors the same finish_reason promotion in the
				// main-loop path at line ~1407.
				if p != "" && p != "[DONE]" {
					if chunk, parseErr := ir.ParseOpenAIStreamChunk(l); parseErr == nil {
						if chunk.Type == ir.ChunkTypeError {
							// P0-3 审计修复：闸门冲刷线上出现上游错误帧——
							// 同主循环契约：未提交 byte-silent 可恢复；已提交
							// 单一网关安全终态。冲刷循环此帧尚未写客户端。
							committed := attemptHasClientSemanticOutput(gate, chunkCount)
							outcome, rendered := chatChunkErrorTerminal(ctx, w, flusher, capture, committed, chunkCount, chunk)
							outcome.TerminalRendered = rendered
							return outcome
						}
						if chatStreamChoicesAmbiguous([]byte(p)) {
							continuationAmbiguous = true
						}
						if chunk.FinishReason != "" {
							finalFinishReason = chunk.FinishReason
						}
						accumulateChatContentDelta(chunk, &continuationPrefix)
					}
					// r0924b: the flushed line IS the wire line (post
					// coercion/normalize), so judge semantic-ness on it —
					// a MiniMax finish_reason chunk that carries the
					// tool_calls payload counts; usage/role frames do not.
					if !sawSemanticOutput && chunkHasContent(p) {
						sawSemanticOutput = true
					}
				}
				if writeClientLine(l) {
					lastSend = time.Now()
					chunkCount++
					if capture != nil {
						capture.RecordChunkSent()
						// 2026-12-07（211 生产取证轮）：把「客户端已收到什么」
						// 拆成答案 / 思考两个口径 ⇒ reasoning-only 的回合在
						// 上游没给答案时仍可透明换候选。
						if chunkHasContent(p) {
							capture.RecordSemanticChunkSent()
						} else if chatLineIsReasoningOnly(p) {
							capture.RecordReasoningChunkSent()
						}
					}
				}
				if clientWriteFailure() {
					return outcome
				}

			}
		} else {
			// Gate disabled: original write-immediately path (unchanged
			// from pre-2026-07-15 behaviour).
			if pc != nil {
				pc.append(firstLine)
			}
			diagnosticCollector.observeEmittedLine(firstLine)
			if writeClientLine(firstLine) {
				lastSend = time.Now()
				chunkCount++ // Count first chunk
				if capture != nil {
					capture.RecordChunkSent()
					// 2026-12-07（211 生产取证轮）：答案 / 思考两个口径
					// （详见 RecordSemanticChunkSent）。
					firstPayload := extractPayload(firstLine)
					if chunkHasContent(firstPayload) {
						capture.RecordSemanticChunkSent()
					} else if chatLineIsReasoningOnly(firstPayload) {
						capture.RecordReasoningChunkSent()
					}
				}
			}
			if clientWriteFailure() {
				return outcome
			}
		}
	}

	// ── Main streaming loop with keep-alive ─────────────────────────

	// upstreamDoneReceived tracks whether the upstream sent the literal
	// "data: [DONE]\n\n" terminator. If the stream ended by EOF without
	// [DONE] (e.g. upstream crashed mid-response), we do NOT want to
	// mark the capture as doneReceived=true — that would misreport an
	// interruption as a clean completion.
	//
	// 2026-07-15: declared earlier (before the empty-stream gate call
	// at first-line write) so the gate can flip it true if the gate
	// flushed [DONE] as part of its buffered output.
	for {
		select {
		case <-ctx.Done():
			if capture != nil {
				capture.MarkInterruptedWithReason("client_cancel")
			}
			outcome.Interrupted = true
			outcome.Reason = "client_cancel"
			outcome.Kind = errorsx.KindCanceled
			outcome.ChunkCount = chunkCount
			outcome.Resumable = false
			return outcome
		default:
		}

		readResult := readNextStreamLine(ctx, reader, bodyCloser, w, &lastSend, runtimeCfg)
		if readResult.err != nil {
			switch readResult.state {
			case streamReadEOF:
				if !upstreamDoneReceived {
					// 2026-09-23 (benign-EOF parity with the responses and
					// anthropic bridges, both since 2026-09-13): a finish_reason
					// chunk already received means the stream COMPLETED
					// semantically — minimax-style relays close the connection
					// right after it instead of emitting [DONE]. Synthesize the
					// terminator, record a clean completion, and do NOT fail
					// the turn (a tool_calls turn that already carried its full
					// arguments must reach the client's tool executor, not die
					// here as eof_without_done/retryable=false).
					//
					// r0924b (2026-09-24): the benign promotion additionally
					// requires sawSemanticOutput — real assistant output
					// (content/reasoning/named-or-arg tool_calls, emptyoutcome
					// table) must have reached the client. A zero-semantic
					// stream (pure usage/keepalive/role frames + finish_reason,
					// diluted past the empty-stream gate cap) has no tool
					// executor waiting on it; promoting it to success would be
					// exactly the §11.6 pseudo-success (usage-only = EMPTY
					// regardless of finish_reason).
					//
					// Magpie emptyReply parity (2026-10-17): finish_reason with
					// zero agent-visible output (incl. MiniMax phantom
					// tool_calls) must surface KindEmptyResponse so the
					// executor retries / switches candidates — not eof_without_done
					// and not a benign success. Mirrors responses_bridge.
					if finalFinishReason != "" && !sawSemanticOutput && !attemptHasClientSemanticOutput(gate, chunkCount) {
						slog.Warn("upstream finish_reason with zero agent-visible output — Magpie emptyReply failover",
							"client_model", clientModel,
							"chunk_count", chunkCount,
							"finish_reason", streamLogValue(ctx, finalFinishReason),
						)
						return chatEmptyResponseTerminal(ctx, w, flusher, capture, pc, gate, chunkCount)
					}
					if finalFinishReason != "" && chunkCount > 0 && sawSemanticOutput {
						slog.Info("upstream EOF without [DONE] after finish_reason — benign non-compliant close (§11.6 parity)",
							"client_model", clientModel,
							"chunk_count", chunkCount,
							"finish_reason", streamLogValue(ctx, finalFinishReason),
						)
						safeWriteSSE(ctx, w, "data: [DONE]\n\n")
						safeFlush(ctx, flusher)
						metrics.Global().RecordStreamSynthesizedDone()
						if capture != nil {
							capture.ObserveChunk(&ir.StreamChunk{
								Type:           ir.ChunkTypeDone,
								SourceProtocol: ir.ProtocolOpenAIChat,
							})
						}
						outcome.Interrupted = false
						outcome.Reason = ""
						outcome.Kind = ""
						outcome.Resumable = true
						outcome.TerminalRendered = true
						outcome.ChunkCount = chunkCount
					} else if terminalVisible := attemptHasClientSemanticOutput(gate, chunkCount); terminalVisible {
						// P0-3 (2026-10-14)：断流原地续问。SSE 循环自然结束、
						// 无任何终态标记、客户端已见到正文——在写 §11.6 错误终态
						// 之前，先尝试同候选 assistant-prefill 续问一次（每请求
						// 预算恰好 1 次：continuationSpent + hook 内 atomic 双重
						// 防重入）。成功则把读循环原地续到新 body 上，客户端无感；
						// 失败/预算耗尽/无正文可 prefill 则原样落入下方既有
						// eof_without_done 终态化（不双 terminal）。
						if contFn := executors.StreamContinuationFromContext(ctx); contFn != nil &&
							!continuationSpent && !continuationAmbiguous && !continuationHasToolCall &&
							continuationPrefix.Len() > 0 && continuationPrefix.Len() <= continuationMaxPrefixBytes {
							// P0-3 审计修复（2026-10-16）：先关旧腿 body 再发续问
							// 请求——要求显式 Close 才释放连接的自定义 transport
							// 不再在第二腿建连期间占用第一腿资源。
							//nolint:errcheck // old upstream body just EOF'd; close is hygiene
							_ = bodyCloser.Close()
							newBody, contErr := contFn(continuationPrefix.String())
							if contErr == nil && newBody != nil {
								continuationSpent = true
								suppressContinuationRole = true
								slog.Info("stream continuation spliced; resuming read loop",
									"client_model", clientModel,
									"prefix_len", continuationPrefix.Len(),
									"chunk_count", chunkCount,
								)
								if capture != nil {
									// 两腿分别计费：把已完结腿的最后 usage 入账，
									// 让 SummaryAsMap 求和而不是被续问腿覆盖。
									capture.BankCurrentUsage()
								}
								bodyCloser = newBody
								reader = bufio.NewReaderSize(newBody, streamBufSize)
								// 续问 body 在本函数返回时关闭（每请求至多
								// splice 一次，defer 数量有界）。
								//nolint:errcheck // best-effort close at function exit
								defer newBody.Close()
								continue
							}
							slog.Warn("stream continuation failed; falling back to eof_without_done terminal",
								"client_model", clientModel,
								"error", streamLogValue(ctx, contErr),
								"chunk_count", chunkCount,
							)
						}
						// 2026-09-22 (§11.6 production fix):
						//
						// Pre-fix (commit 05c79fbe9, 2026-09-01) treated
						// "HTTP 200 + committed SSE chunks + EOF without
						// [DONE]" as benign upstream non-compliance: the
						// gateway synthesized `data: [DONE]\n\n` for the
						// client and recorded success=true. §11.6 of
						// comprehensive-test-plan.md requires the opposite
						// — "HTTP 200 空响应或 SSE 无 [DONE] | 不向客户端
						// 返回伪成功，切换或返回结构化错误". A truncated
						// stream that the gateway papers over with a fake
						// [DONE] is exactly the pseudo-success §11.6
						// forbids.
						//
						// The committed-but-truncated stream cannot be
						// transparently failed over (the client owns the
						// partial response — a second candidate would
						// duplicate committed bytes, which is why
						// Resumable=false). Instead we:
						//   1. Emit a structured SSE error envelope so the
						//      SDK observes the failure, not a silent 200.
						//   2. Synthesize the trailing `data: [DONE]\n\n`
						//      so OpenAI-compatible parsers finalize.
						//   3. Mark outcome.Interrupted=true so the audit
						//      pipeline records success=false,
						//      failure_detail_code="eof_without_done",
						//      streamErrorKindForDetailCode="eof_without_done".
						//      The circuit breaker and credential-health
						//      state then receive the failure attribution
						//      they need.
						//   4. Keep the RecordStreamSynthesizedDone
						//      metric firing for downstream observability —
						//      the synthesized terminator IS still injected
						//      on the wire.
						//
						// Operators can distinguish committed-but-truncated
						// from uncommitted EOF failures via SQL filter on
						// `chunk_count > 0 AND failure_detail_code =
						// 'eof_without_done'`.
						slog.Warn("upstream EOF without [DONE] after committed semantic output (§11.6 pseudo-success guard)",
							"client_model", clientModel,
							"chunk_count", chunkCount,
							"resumable", false,
							"reason", "eof_without_done",
						)
						if capture != nil {
							capture.MarkInterruptedWithReason("eof_without_done")
						}
						// Structured error SSE chunk — same wire shape used
						// by the stream_timeout branch below and the
						// json_error_in_stream branch above. The client SDK
						// can pattern-match it as an OpenAI error envelope.
						//
						// 2026-09-23 (strategy fix): retryable=true. This
						// branch only runs for KindUpstreamDown (upstream
						// dropped the connection) after committed output — a
						// transient class by construction. The pre-fix
						// envelope had no retryable field, so agent clients
						// defaulted to retryable=false and hard-failed the
						// turn (user report #17); their own discard-and-
						// regenerate machinery recovers it. The gateway-side
						// constraint (cannot transparently resume committed
						// bytes) is unchanged.
						//
						// 2026-09-23 (shape parity): code/reason/retryable are
						// duplicated at the TOP LEVEL as well. Live evidence
						// (request df60575b, build 2235): the client read
						// error.code but reported reason=unknown/retryable=false
						// — it reads those two from the frame root, not from
						// inside the error object. Extra root fields are
						// ignored by strict OpenAI parsers, so both reader
						// shapes now get the full signal.
						errChunk := "data: {\"error\":{\"type\":\"upstream_incomplete\",\"message\":\"upstream closed the stream without sending [DONE]\",\"code\":\"eof_without_done\",\"reason\":\"eof_without_done\",\"retryable\":true},\"code\":\"eof_without_done\",\"reason\":\"eof_without_done\",\"retryable\":true}\n\n"
						safeWriteSSE(ctx, w, errChunk)
						outcome.TerminalRendered = true
						// Synthesized [DONE] so the SDK still finalizes its
						// stream parser (otherwise some clients block
						// forever waiting for it). The metric keeps firing
						// because the wire actually contains the synthesized
						// terminator.
						safeWriteSSE(ctx, w, "data: [DONE]\n\n")
						safeFlush(ctx, flusher)
						// This errChunk+[DONE] pair IS the protocol terminal
						// for the attempt — latch it so the survival
						// coordinator's renderTerminal does not emit a second
						// terminal (completed(incomplete) + response.failed)
						// on buffered-gate breach paths (R56 audit).
						gate.MarkTerminalRendered()
						metrics.Global().RecordStreamSynthesizedDone()
						outcome.Interrupted = true
						outcome.Reason = "eof_without_done"
						outcome.Kind = errorsx.KindUpstreamDown
						// Committed semantic output → cannot transparently
						// retry (would duplicate bytes). §11.6 path is
						// "return structured error" — that's what we did
						// above via errChunk.
						outcome.Resumable = false
						outcome.ChunkCount = chunkCount
					} else {
						// No semantic output committed: this IS a real
						// upstream failure. The execution can transparently
						// fail over to the next credential (Resumable=true
						// + ChunkCount=0 < StreamRetryThreshold) so the
						// candidate-loop continue branch (executor.go:1814)
						// tries the next node.
						slog.Warn("upstream EOF without [DONE]", "client_model", clientModel)
						if capture != nil {
							capture.MarkInterruptedWithReason("eof_without_done")
						}
						outcome.Interrupted = true
						outcome.Reason = "eof_without_done"
						outcome.Kind = errorsx.KindUpstreamDown
						outcome.Resumable = true
						outcome.ChunkCount = chunkCount
					}
				}
				// When the client has gone away but the capturer is
				// still alive and the upstream DID send [DONE], do NOT
				// report eof_without_done as the failure reason — the
				// capture is complete and replayable.
				if pc != nil && upstreamDoneReceived {
					outcome.Interrupted = false
					outcome.Reason = ""
				}
				if capture != nil && upstreamDoneReceived {
					capture.ObserveChunk(&ir.StreamChunk{
						Type:           ir.ChunkTypeDone,
						SourceProtocol: ir.ProtocolOpenAIChat,
					})
				}
				outcome.ChunkCount = chunkCount
			case streamReadCanceled:
				slog.Debug("stream cancelled by client")
				if capture != nil {
					capture.MarkInterruptedWithReason("client_cancel")
				}
				outcome.Interrupted = true
				outcome.Reason = "client_cancel"
				outcome.Kind = errorsx.KindCanceled
				outcome.ChunkCount = chunkCount
			case streamReadTimeout:
				slog.Warn("stream read timeout",
					"chunks_received", chunkCount,
					"client_model", clientModel,
					"hint", "if timeout occurs frequently with chunks received, consider increasing llmgw_node_timeout_seconds (current default 120s, hotconfigurable via admin/settings)",
				)
				if attemptHasClientSemanticOutput(gate, chunkCount) {
					// 2026-09-23: retryable=true — transient class after
					// committed output; see the §11.6 eof_without_done note.
					// R59 audit (S1-F3): shape parity with the eof_without_done
					// envelope — code/reason/retryable duplicated at the root
					// (clients read them from the frame root), and a
					// synthesized [DONE] so the SDK finalizes its parser.
					// TerminalRendered latches the blackhole, so without the
					// synthesized [DONE] no later write can ever emit it and
					// strict clients would hang waiting for the terminator.
					safeWriteSSE(ctx, w, "data: {\"error\":{\"message\":\"upstream read timeout\",\"type\":\"timeout\",\"code\":\"stream_timeout\",\"reason\":\"stream_timeout\",\"retryable\":true},\"code\":\"stream_timeout\",\"reason\":\"stream_timeout\",\"retryable\":true}\n\n")
					safeWriteSSE(ctx, w, "data: [DONE]\n\n")
					safeFlush(ctx, flusher)
					metrics.Global().RecordStreamSynthesizedDone()
					outcome.TerminalRendered = true
					// Same latch rationale as the §11.6 eof_without_done
					// branch above: the timeout envelope is a protocol
					// terminal render (R56 audit).
					gate.MarkTerminalRendered()
				}
				if capture != nil {
					capture.MarkInterruptedWithReason("stream_timeout")
				}
				outcome.Interrupted = true
				outcome.Reason = "stream_timeout"
				outcome.Kind = errorsx.KindStreamTimeout
				// Gate-aware resumability. Mirrors the eof_without_done and
				// default branches in this switch (and the stream_timeout
				// branches in responses_stream.go:282 and
				// anthropic_stream.go:503): a timeout after the client
				// already saw semantic output must NOT be transparently
				// retried — the next supplier node would duplicate committed
				// bytes. The pre-fix "Timeout is resumable" comment was a
				// simplification that this fix corrects.
				outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
				outcome.ChunkCount = chunkCount
			default:
				failure := streamReadFailureOutcome(readResult.err, chunkCount)
				slog.Warn("stream read error", "error", streamLogValue(ctx, readResult.err), "kind", failure.Kind, "reason", failure.Reason)
				if capture != nil {
					capture.MarkInterruptedWithReason(failure.Reason)
				}
				outcome = failure
				// Gate-aware resumability. streamReadFailureOutcome hardcodes
				// Resumable=true, but a recoverable read failure after the client
				// already saw semantic output must NOT be transparently retried —
				// the next supplier node would duplicate committed bytes. The
				// downstream executor (executor_chat.go:1124) keeps an independent
				// ceiling on chunk count (StreamRetryThreshold, default 50), and
				// mayRetryInterruptedStream (executor.go:2963-2978) refuses retry
				// when any chunk has been captured. Mirrors the gate-aware
				// treatment in the eof_without_done and stream_timeout branches.
				outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
			}
			return outcome
		}

		line := readResult.line
		if routedmodel.IsComment(line) {
			continue
		}
		normalizedLine, hasCombinedDone := splitCombinedDoneFrame(line)
		line = normalizedLine
		if hasCombinedDone {
			reader = prependDoneFrame(reader)
		}
		logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "openai-completions"), []byte(line))

		// 2026-08-29: Validate SSE frame before processing. If the frame is malformed
		// (incomplete JSON) and we haven't committed semantic output yet, fail the
		// attempt as resumable so the survival coordinator can retry. If already
		// committed, log the issue but continue (dropping the bad frame is safer
		// than breaking the stream mid-flight).
		if !validateSSEDataFrame(line) {
			payload := extractPayload(line)
			terminalVisible := attemptHasClientSemanticOutput(gate, chunkCount)
			slog.Warn("stream: malformed SSE frame detected mid-stream",
				"payload_prefix", streamLogValue(ctx, truncateForLog(payload, 100)),
				"chunk_count", chunkCount,
				"committed", terminalVisible,
				"client_model", clientModel,
				"vendor", vendorCode,
			)
			if capture != nil {
				capture.MarkInterruptedWithReason("malformed_sse_frame_mid_stream")
			}
			metrics.Global().RecordMalformedSSEFrame(vendorCode, "mid_stream")
			if !terminalVisible {
				// Not yet committed — fail as resumable and retry
				return StreamOutcome{
					Interrupted: true,
					Reason:      "malformed_sse_frame_mid_stream",
					Kind:        errorsx.KindUpstreamDown,
					Resumable:   true,
					ChunkCount:  chunkCount,
				}
			}
			// Already committed — skip this bad frame and continue
			// (better to have a partial response than to break the stream)
			continue
		}

		rawPayload := extractPayload(line)
		if rawPayload != "" && rawPayload != "[DONE]" {
			// P0-3：续问腿的 role 字段抑制——上一腿已经发过 role:assistant，
			// 客户端再收到一次就是重复前缀信号。抑制只被「从带载荷帧上剥掉
			// role」解除；整帧丢弃（role-only priming）与空 delta / usage 等
			// metadata 帧都不消耗抑制机会（P0-3 审计修复，2026-10-16），
			// 否则前置 metadata 之后的 role 重复帧会漏到客户端。
			if suppressContinuationRole {
				stripped, drop, hadRole := stripContinuationRoleFromLine(line)
				if drop {
					continue
				}
				if hadRole {
					line = stripped
					suppressContinuationRole = false
				}
			}
			diagnosticCollector.observeRaw([]byte(rawPayload))
			if chunk, parseErr := ir.ParseOpenAIStreamChunk(line); parseErr == nil {
				diagnosticCollector.observeChunk(chunk)
				if chunk.Type == ir.ChunkTypeError {
					// P0-3 审计修复（2026-10-16）：上游在流中段显式宣告失败
					// ——绝不可作为续问 prefill、绝不可原样转发供应商错误体。
					committed := attemptHasClientSemanticOutput(gate, chunkCount)
					outcome, rendered := chatChunkErrorTerminal(ctx, w, flusher, capture, committed, chunkCount, chunk)
					outcome.TerminalRendered = rendered
					return outcome
				}
				if chatStreamChoicesAmbiguous([]byte(rawPayload)) {
					continuationAmbiguous = true
				}
				if chunk.FinishReason != "" {
					finalFinishReason = chunk.FinishReason
				}
				accumulateChatContentDelta(chunk, &continuationPrefix)
			} else {
				reportConversionAnomaly(diagnostics, requestID, "openai-completions", "openai-completions", "parse_stream_chunk", []byte(rawPayload), parseErr, nil)
			}
			// r0924b: semantic-ness of the pre-transform payload equals the
			// written one — the transforms below (quality fix / XML coerce /
			// model rewrite / normalize) never create semantics from a
			// content-less chunk nor strip content from a semantic one
			// (the XML coercer only rewrites content that already carried
			// the <tool_call> text).
			if !sawSemanticOutput && chunkHasContent(rawPayload) {
				sawSemanticOutput = true
			}
		}

		// 2026-06-19 quality fix mode (017_quality_fix_mode.sql). See
		// the first-line equivalent above for the rationale. We run
		// the quality check before XML coercion and normalisation so
		// the scanner sees the raw upstream delta.tool_calls shape.
		qualityMode := qualityFixModeFromContext(ctx)
		if qualityMode != "" && qualityMode != QualityModeOff && capture != nil {
			flags, seen := capture.QualityStateSnapshot()
			newLine, newFlags, newSeen := ProcessStreamLine(line, qualityMode, flags, seen)
			if newLine != "" {
				line = newLine
			}
			if len(newFlags) > 0 {
				capture.SetQualityFlags(newFlags)
			}
			if newSeen != nil {
				capture.SetQualitySeenToolCallIDs(newSeen)
			}
		}

		line = xmlToolCoercer.apply(line, toolsRequested)

		if clientModel != "" && discoveredUpstream == "" {
			discoveredUpstream = extractModelFromChunk(line)
		}
		if clientModel != "" {
			line = replaceModelInChunk(line, clientModel, discoveredUpstream)
		}

		{
			var errCode int
			var errMsg string
			line, errCode, errMsg = stripChunkFieldsForVendor(line, vendorCode, stripFn)
			if errCode != 0 {
				kind := classifyMiniMaxStatusCodeInline(errCode)
				outcome = StreamOutcome{
					Interrupted: true,
					Reason:      "upstream_error",
					Kind:        kind,
					Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
					ChunkCount:  chunkCount,
				}
				if capture != nil {
					capture.MarkInterruptedWithReason("minimax_base_resp_error")
				}
				slog.Warn("vendor stream: error envelope detected",
					"request_id", requestID,
					"status_code", errCode,
					"status_msg", inferencepath.DiagnosticText(ctx, errMsg),
					"kind", string(kind),
					"client_visible_chunks", chunkCount,
				)
				if attemptHasClientSemanticOutput(gate, chunkCount) {
					writeSSE(w, "error", map[string]any{
						"type":  "error",
						"error": map[string]any{"type": string(kind), "message": fmt.Sprintf("MiniMax error %d: %s", errCode, errMsg)},
					})
					flusher.Flush()
				}
				return outcome
			}
		}

		payload := extractPayload(line)
		if payload != "" {
			if payload == "[DONE]" {
				if !sawSemanticOutput {
					return chatEmptyResponseTerminal(ctx, w, flusher, capture, pc, gate, chunkCount)
				}
				upstreamDoneReceived = true
			}
			if capture != nil {
				if chunk, err := ir.ParseOpenAIStreamChunk(line); err == nil {
					capture.ObserveChunk(chunk)
					// 2026-07-28: integrity detector needs the
					// upstream-returned model for silent
					// substitution detection.
					if chunk.Model != "" {
						capture.SetRespModelIfEmpty(chunk.Model)
					}
					if capture.IntegrityBreached() {
						outcome = integrityBreachOutcome(capture, chunkCount)
						// audit #3: committed clients get the protocol terminal
						// (finish_reason=length + [DONE]); uncommitted stay silent.
						writeChatInterruptedTail(ctx, w, pc, gate, chunk.Usage)
						return outcome
					}
				}
			}
		}

		if norm != nil {
			line = string(norm.NormalizeChunk([]byte(line), true))
		}

		// Track C C2: capture the chunk into the pending buffer
		// BEFORE attempting the client write. The capturer is
		// bounded by maxBytes (1 MiB default) so a runaway
		// upstream cannot OOM the gateway.
		if pc != nil {
			pc.append(line)
		}

		// 2026-06-22 fix (refined 2026-07-27): Filter empty-choices blocks
		// from OpenAI streams ONLY when they carry no other useful payload.
		//
		// Some upstreams (e.g. glm-5.2 at https://api.supxh.xin) send
		// {"choices":[]} blocks which crash OpenAI clients that assume
		// choices[0] exists. Those should be dropped.
		//
		// BUT OpenAI's own spec, when stream_options.include_usage is set,
		// emits a terminal frame {"choices":[],"usage":{...}} — the canonical
		// usage-reporting frame. The original filter dropped these too,
		// silently losing token accounting for any client using include_usage.
		// The refined check parses the JSON and only drops the frame when
		// choices is empty AND there is no usage / other meaningful payload.
		if shouldDropEmptyChoicesFrame(line) {
			checkPayload := extractPayload(line)
			slog.Warn("relay: dropping empty choices block (no payload)",
				"payload_preview", streamLogValue(ctx, truncateForLog(checkPayload, 100)))
			continue // Skip this chunk
		}

		diagnosticCollector.observeEmittedLine(line)
		if writeClientLine(line) {
			lastSend = time.Now()
			chunkCount++ // Track chunks accepted by the client-facing gate
			if capture != nil {
				capture.RecordChunkSent()
				// 2026-12-07（211 生产取证轮）：答案 / 思考两个口径 ⇒
				// reasoning-only 的回合在上游没给出答案时仍可透明换候选。
				linePayload := extractPayload(line)
				if chunkHasContent(linePayload) {
					capture.RecordSemanticChunkSent()
				} else if chatLineIsReasoningOnly(linePayload) {
					capture.RecordReasoningChunkSent()
				}
			}
		}
		if clientWriteFailure() {
			return outcome
		}

	}

}

func extractPayload(line string) string {
	if !strings.HasPrefix(line, "data:") {
		return ""
	}
	payload := strings.TrimPrefix(line, "data:")
	return strings.TrimSpace(payload)
}

// chatLineStartsToolCall checks every choice, including legacy function_call.
// Once tool arguments have started, plain text cannot reconstruct the reply.
func chatLineStartsToolCall(line string) bool {
	if !strings.HasPrefix(line, "data:") {
		return false
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if !strings.Contains(payload, "tool_calls") && !strings.Contains(payload, "function_call") {
		return false
	}
	var frame struct {
		Choices []struct {
			Delta struct {
				ToolCalls    []json.RawMessage `json:"tool_calls"`
				FunctionCall json.RawMessage   `json:"function_call"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(payload), &frame) != nil {
		return false
	}
	for _, choice := range frame.Choices {
		legacy := strings.TrimSpace(string(choice.Delta.FunctionCall))
		if len(choice.Delta.ToolCalls) > 0 || legacy != "" && legacy != "null" {
			return true
		}
	}
	return false
}

// accumulateChatContentDelta appends the chunk's plain text delta to the
// continuation prefill accumulator (P0-3, 2026-10-14).
func accumulateChatContentDelta(chunk *ir.StreamChunk, b *strings.Builder) {
	if chunk == nil || chunk.Delta == nil {
		return
	}
	// 边界（有意）：只取 delta.content。reasoning_content / tool_call
	// arguments 片段不进 prefill——半截 tool_call JSON 无法重构成合法的
	// assistant 消息，把推理文本当正文重发也会引导上游续出畸形内容。
	// 多 choice（n>1）同理只累计 choice 0（ParseOpenAIStreamChunk 只读
	// choices[0]）。
	if chunk.Delta.Content != "" {
		b.WriteString(chunk.Delta.Content)
	}
}

// stripContinuationRoleFromLine removes the "role" field from a chat SSE
// chunk line (P0-3 continuation splice). A continuation frame that carries
// ONLY the role (the typical `{"delta":{"role":"assistant","content":""}}`
// priming frame) is dropped entirely (drop=true); a frame that also carries
// content/tool_calls/finish_reason/usage keeps everything but the role.
// hadRole reports whether the frame actually carried a role field — callers
// keep the suppression armed when it is false so metadata/usage frames do
// not consume the one-shot suppression (P0-3 audit fix, 2026-10-16).
// Line shape in / out: "data: {json}\n".
func stripContinuationRoleFromLine(line string) (out string, drop bool, hadRole bool) {
	if !strings.HasPrefix(line, "data:") {
		return line, false, false
	}
	trailing := "\n"
	if !strings.HasSuffix(line, "\n") {
		trailing = ""
	}
	payload := strings.TrimSuffix(strings.TrimPrefix(line, "data:"), "\n")
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return line, false, false
	}
	choicesRaw, ok := obj["choices"]
	if !ok {
		return line, false, false
	}
	var choices []json.RawMessage
	if err := json.Unmarshal(choicesRaw, &choices); err != nil || len(choices) == 0 {
		return line, false, false
	}
	var choice map[string]json.RawMessage
	if err := json.Unmarshal(choices[0], &choice); err != nil {
		return line, false, false
	}
	deltaRaw, ok := choice["delta"]
	if !ok {
		return line, false, false
	}
	var delta map[string]json.RawMessage
	if err := json.Unmarshal(deltaRaw, &delta); err != nil {
		return line, false, false
	}
	if _, hasRole := delta["role"]; !hasRole {
		return line, false, false
	}
	delete(delta, "role")
	newDelta, err := json.Marshal(delta)
	if err != nil {
		return line, false, true
	}
	// role-only priming frame（delta 里除 role 外无任何载荷）：整帧丢弃——
	// 除非帧在别处还带着 finish_reason/usage，那些必须继续到达客户端。
	if string(newDelta) == "{}" {
		_, hasFinish := choice["finish_reason"]
		_, hasUsage := obj["usage"]
		if !hasFinish && !hasUsage {
			return "", true, true
		}
	}
	choice["delta"] = newDelta
	newChoice, err := json.Marshal(choice)
	if err != nil {
		return line, false, true
	}
	choices[0] = newChoice
	newChoices, err := json.Marshal(choices)
	if err != nil {
		return line, false, true
	}
	obj["choices"] = newChoices
	newObj, err := json.Marshal(obj)
	if err != nil {
		return line, false, true
	}
	return "data: " + string(newObj) + trailing, false, true
}

// continuationMaxPrefixBytes caps the continuation prefill accumulator
// (P0-3 audit fix, 2026-10-16). A longer committed prefix means the answer
// is already far past any reasonable continuation point: splicing would
// re-marshal a ≥64KiB body (triple memory amplification with the builder
// and the wire buffer) for marginal recovery value. Over-cap streams fall
// through to the existing eof_without_done terminal instead of issuing a
// second upstream request.
const continuationMaxPrefixBytes = 64 * 1024

// chatStreamChoicesAmbiguous reports whether a raw chat SSE payload carries
// shapes the choice-0-only continuation prefill cannot represent: more than
// one choice, or a non-zero choice index carrying content (P0-3 audit fix,
// 2026-10-16). Ambiguous streams permanently disable continuation — a single
// trailing assistant message cannot stand in for multi-branch state.
func chatStreamChoicesAmbiguous(payload []byte) bool {
	var obj struct {
		Choices []struct {
			Index int `json:"index"`
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(payload, &obj); err != nil {
		return false
	}
	if len(obj.Choices) > 1 {
		return true
	}
	for _, c := range obj.Choices {
		if c.Index != 0 && c.Delta.Content != "" {
			return true
		}
	}
	return false
}

// streamLogValue omits untrusted free text before slog can format it.
// A local upstream can echo input in metadata and parser errors as well
// as in message text. Keep the original values for protocol decisions.
func streamLogValue(ctx context.Context, value any) any {
	if inferencepath.Local(ctx) {
		return ""
	}
	return value
}

// chatChunkErrorTerminal enforces the in-band upstream error contract
// (P0-3 audit fix, 2026-10-16): a `data: {"error":...}` frame from upstream
// is a provider-declared failure — never continuation prefill material,
// never forwarded raw (supplier detail must not leak to the client).
//
//   - uncommitted streams stay byte-silent with a resumable interruption so
//     the executor's candidate loop can fail over;
//   - committed streams get exactly ONE gateway-safe terminal (fixed
//     message, no vendor fields) + synthesized [DONE].
//
// Returns the outcome and whether a terminal was rendered.
func chatChunkErrorTerminal(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, capture *audit.StreamCapture, committed bool, chunkCount int, chunk *ir.StreamChunk) (StreamOutcome, bool) {
	if capture != nil {
		capture.MarkInterruptedWithReason("upstream_error")
	}
	errType := ""
	errCode := ""
	if chunk != nil && chunk.Error != nil {
		errType = chunk.Error.Type
		errCode = chunk.Error.Code
	}
	slog.Warn("stream: upstream in-band error chunk",
		"upstream_error_type", streamLogValue(ctx, errType),
		"upstream_error_code", streamLogValue(ctx, errCode),
		"chunk_count", chunkCount,
		"committed", committed,
	)
	outcome := StreamOutcome{
		Interrupted: true,
		Reason:      "upstream_error",
		Kind:        errorsx.KindUpstreamDown,
		ChunkCount:  chunkCount,
	}
	if !committed {
		// Nothing client-visible yet: stay silent so the candidate loop
		// transparently fails over (same contract as malformed SSE frames).
		outcome.Resumable = true
		return outcome, false
	}
	errChunk := "data: {\"error\":{\"type\":\"upstream_error\",\"message\":\"upstream stream returned an error\",\"code\":\"upstream_error\",\"reason\":\"upstream_error\",\"retryable\":true},\"code\":\"upstream_error\",\"reason\":\"upstream_error\",\"retryable\":true}\n\ndata: [DONE]\n\n"
	safeWriteSSE(ctx, w, errChunk)
	safeFlush(ctx, flusher)
	outcome.Resumable = false
	outcome.TerminalRendered = true
	return outcome, true
}

// answerlessCommittedTerminalHint is the action attached to the committed
// answerless terminal (chatEmptyResponseTerminal). No model- or vendor-specific
// text: the terminal is gateway-safe by contract.
const answerlessCommittedTerminalHint = "Re-sending the same request reproduces this result. Raise max_tokens / max_completion_tokens (reasoning tokens count toward it), lower the reasoning effort or disable thinking, then retry."

// A DONE marker ends transport, but does not turn reasoning into an answer.
// Keep held attempts silent; once reasoning reached the client, close with one
// error terminal and forbid transparent replay of those committed bytes.
func chatEmptyResponseTerminal(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, capture *audit.StreamCapture, pc *pendingCapturer, gate *AttemptCommitGate, chunkCount int) StreamOutcome {
	if capture != nil {
		capture.MarkInterruptedWithReason("openai_empty_response")
	}
	committed := attemptHasClientSemanticOutput(gate, chunkCount)
	outcome := StreamOutcome{
		Interrupted: true, Reason: "openai_empty_response", Kind: errorsx.KindEmptyResponse,
		Resumable: !committed, ChunkCount: chunkCount,
	}
	if !committed {
		return outcome
	}
	// 2026-12-20（211 日志取证轮）：retryable 由 true 改 false，并补 hint。
	// 211 实证（21 天）：这个已提交终态共 3,504 个请求、0 个被重试救回 ——
	// 上游已用自己的终态收尾却没有答案，重发同一个请求只会复现；帧根写
	// retryable=true 只会让客户端 SDK 反复重发（上游每次全额计费）。能改变
	// 结果的是请求形态（输出预算 / 推理力度），不是重试。字段形状不变。
	terminal := "data: {\"error\":{\"type\":\"empty_response\",\"message\":\"upstream completed without an assistant answer\",\"code\":\"openai_empty_response\",\"reason\":\"empty_response\",\"retryable\":false,\"hint\":\"" + answerlessCommittedTerminalHint + "\"},\"code\":\"openai_empty_response\",\"reason\":\"empty_response\",\"retryable\":false,\"hint\":\"" + answerlessCommittedTerminalHint + "\"}\n\ndata: [DONE]\n\n"
	if pc != nil {
		pc.append(terminal)
	}
	written := safeWriteSSE(ctx, w, terminal)
	flushed := safeFlush(ctx, flusher)
	if written && flushed {
		outcome.TerminalRendered = true
		gate.MarkTerminalRendered()
	}
	return outcome
}

// splitCombinedDoneFrame extracts the first complete JSON value from a malformed
// OpenAI SSE data line. Upstreams occasionally add transport bytes before or
// after valid JSON; passing the whole payload to a JSON parser loses a valid
// chunk. Only structural metadata is logged so prompts and model output are not
// disclosed through logs.
//
// The second return value is true when the discarded suffix is an OpenAI DONE
// marker, which callers requeue as a separate SSE frame.
func splitCombinedDoneFrame(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return line, false
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return line, false
	}

	jsonPayload, leading, trailing, ok := extractCompleteJSONValue(payload)
	if !ok || (leading == "" && trailing == "") {
		return line, false
	}

	trailing = strings.TrimSpace(trailing)
	hasCombinedDone := trailing == "[DONE]" || trailing == "[DONE]."
	slog.Warn("stream JSON frame normalized",
		"strategy", "extract_first_complete_json_value",
		"leading_bytes_discarded", len(leading),
		"trailing_bytes_discarded", len(trailing),
		"trailing_kind", streamJSONTrailingKind(trailing),
		"done_requeued", hasCombinedDone,
	)
	return "data: " + jsonPayload + "\n", hasCombinedDone
}

func extractCompleteJSONValue(payload string) (jsonPayload, leading, trailing string, ok bool) {
	for i := 0; i < len(payload); i++ {
		if payload[i] != '{' && payload[i] != '[' {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader([]byte(payload[i:])))
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil || !json.Valid(raw) {
			continue
		}
		end := i + int(decoder.InputOffset())
		return string(raw), payload[:i], payload[end:], true
	}
	return "", "", "", false
}

func streamJSONTrailingKind(trailing string) string {
	switch trailing {
	case "":
		return "none"
	case "[DONE]", "[DONE].":
		return "done_marker"
	default:
		return "non_json_suffix"
	}
}

func prependDoneFrame(reader *bufio.Reader) *bufio.Reader {
	return bufio.NewReaderSize(io.MultiReader(strings.NewReader("data: [DONE]\n\n"), reader), streamBufSize)
}

// shouldDropEmptyChoicesFrame reports whether an SSE data line is a
// {"choices":[]} frame that carries no other useful payload and should be
// dropped before forwarding to the client.
//
// Drop criteria (all must hold):
//   - line is a "data: {...}" SSE frame (not [DONE], not a comment/event line)
//   - payload parses as a JSON object
//   - top-level "choices" exists and is an empty array []
//
// Keep criteria (return false → forward the frame) — the frame carries
// legitimate non-choices data the client may need:
//   - "usage" present  (OpenAI stream_options.include_usage terminal frame:
//     {"choices":[],"usage":{...}} — dropping this loses token accounting)
//   - "prompt_annotations" / "prompt_filter_results" present (Azure content
//     moderation frames sometimes arrive with empty choices)
//   - any other top-level key besides id/object/created/model/system_fingerprint
//     (i.e. something we don't recognize but the client might want)
//
// On any parse failure the function returns false (best-effort: forward
// unchanged rather than risk dropping a legitimate frame).
func shouldDropEmptyChoicesFrame(line string) bool {
	payload := extractPayload(line)
	if payload == "" || payload == "[DONE]" {
		return false
	}
	if !isOpenAIFormatData([]byte(payload)) {
		return false
	}
	// Fast path: no "choices":[] substring → definitely not a drop candidate.
	if !strings.Contains(payload, `"choices":[]`) {
		return false
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		// Malformed JSON — forward unchanged (do not risk dropping data).
		return false
	}

	// Confirm choices is actually an empty array (the substring could be
	// nested elsewhere, e.g. inside usage metadata of a quirky provider).
	choicesRaw, ok := obj["choices"]
	if !ok {
		return false
	}
	var choicesArr []json.RawMessage
	if err := json.Unmarshal(choicesRaw, &choicesArr); err != nil || len(choicesArr) > 0 {
		return false // choices missing, not an array, or non-empty → keep
	}

	// choices is []. Now decide whether the rest of the frame is "useful".
	// These keys are pure usage/accounting/context that clients consume even
	// with empty choices — keep the frame if any is present.
	for _, keepKey := range []string{"usage", "prompt_annotations", "prompt_filter_results"} {
		if v, present := obj[keepKey]; present && string(v) != "null" {
			return false
		}
	}
	// Any other non-boilerplate top-level key is treated as potential signal.
	for k := range obj {
		switch k {
		case "id", "object", "created", "model", "system_fingerprint", "choices":
			continue // boilerplate; ignore
		default:
			return false // unrecognized key → forward to be safe
		}
	}
	return true
}

// stripChunkFields applies stripFn to the JSON payload of a "data: {...}" line.
// Non-data lines (event:, comment:, blank) are returned unchanged.
//
// 2026-08-28 P0-MiniMax-1: Returns (strippedLine, errorCode, errorMsg). If
// errorCode != 0, the caller must interrupt the stream as a MiniMax base_resp
// error was detected (HTTP 200-wrapped error signal).
func stripChunkFields(line string, stripFn func([]byte) []byte) (string, int, string) {
	return stripChunkFieldsForVendor(line, "", stripFn)
}

// stripChunkFieldsForVendor applies the matching vendor sanitizer and checks
// MiniMax's HTTP-200 error envelope only when the vendor identity is known (or
// can be safely inferred from top-level response fields). Passing the vendor
// explicitly avoids fragile function-value identity checks and cross-vendor
// error classification.
func stripChunkFieldsForVendor(line, vendorCode string, stripFn func([]byte) []byte) (string, int, string) {
	if !strings.HasPrefix(line, "data:") {
		return line, 0, ""
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if payload == "" {
		return line, 0, ""
	}
	if payload == "[DONE]" {
		if stripFn != nil {
			stripFn([]byte(payload))
		}
		return line, 0, ""
	}

	vendorCode, stripFn = resolveStreamVendor(payload, vendorCode, stripFn)
	if vendorCode == "minimax" {
		if code, msg, isErr := parseMiniMaxBaseRespInline([]byte(payload)); isErr {
			return line, code, msg
		}
	}
	// Always strip nameless MiniMax-style phantom tool_calls before the
	// client sees the frame (r1028b). Applied even when stripFn is nil so
	// non-catalog vendors still drop empty slots.
	outPayload := payload
	if stripFn != nil {
		stripped := stripFn([]byte(payload))
		if len(stripped) == 0 {
			return line, 0, ""
		}
		outPayload = string(stripped)
	}
	outPayload = stripPhantomToolCallsInPayload(outPayload)
	return "data: " + outPayload + "\n", 0, ""
}

// resolveStreamVendor normalizes an explicit catalog code and, for empty
// catalog codes, infers a vendor only from top-level JSON fields. This avoids
// substring matches inside user content while keeping third-party candidates
// compatible with the registered vendor sanitizers.
func resolveStreamVendor(payload, vendorCode string, stripFn func([]byte) []byte) (string, func([]byte) []byte) {
	vendorCode = strings.ToLower(strings.TrimSpace(vendorCode))
	if vendorCode != "" {
		return vendorCode, stripFn
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(payload), &fields) != nil {
		return "", stripFn
	}
	switch {
	case fields["base_resp"] != nil || fields["nvext"] != nil || fields["input_sensitive"] != nil:
		if stripFn != nil {
			return "minimax", stripFn
		}
		return "minimax", StripMinimaxFieldsBody
	case fields["zhipu_request_id"] != nil || fields["web_search_results"] != nil:
		return "zhipu", StripZhipuFieldsBody
	case fields["deepseek_request_id"] != nil || fields["cache_hit_tokens"] != nil:
		return "deepseek", StripDeepSeekFieldsBody
	case fields["doubao_request_id"] != nil || fields["seeddance_request_id"] != nil:
		return "doubao", StripDoubaoFieldsBody
	case fields["request_id"] != nil:
		// Bare `request_id` is the Zhipu-family *streaming* completion tag
		// (Zhipu itself uses `zhipu_request_id`; resellers such as SenseNova
		// relay the Zhipu payload verbatim and so use the bare form). This is
		// the only marker such a frame carries, so without this case the frame
		// reaches the client untouched. Checked last so a Doubao payload keeps
		// its own policy. Uses the chunk policy, not the response policy — a
		// Zhipu response body's request_id is public (strip_realworld_test.go).
		return "zhipu", StripZhipuStreamChunkFieldsBody
	default:
		return "", stripFn
	}
}

func readLineWithTimeout(ctx context.Context, reader *bufio.Reader, timeout time.Duration) (string, error) {
	return sse.NewLineReader(reader, currentStreamRuntimeConfig().sseMaxLineBytes).ReadLineWithContext(ctx, timeout, nil)
}

// readLineWithTimeoutAndCloser is like readLineWithTimeout but also takes the
// underlying io.ReadCloser. The shared SSE reader bounds physical-line
// accumulation before any sanitizer or IR parser sees the bytes.
func readLineWithTimeoutAndCloser(ctx context.Context, reader *bufio.Reader, closer io.ReadCloser, timeout time.Duration) (string, error) {
	return sse.NewLineReader(reader, currentStreamRuntimeConfig().sseMaxLineBytes).ReadLineWithContext(ctx, timeout, closer)
}

// onceReadCloser prevents timeout cleanup and deferred stream cleanup from
// closing the same upstream body more than once.
type onceReadCloser struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (c *onceReadCloser) Close() error {
	c.once.Do(func() { c.err = c.ReadCloser.Close() })
	return c.err
}

func extractModelFromChunk(line string) string {
	if !strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "data: [DONE") {
		return ""
	}
	jsonStr := strings.TrimPrefix(line, "data:")
	jsonStr = strings.TrimSpace(jsonStr)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &obj); err != nil {
		return ""
	}
	if modelRaw, ok := obj["model"]; ok {
		var modelStr string
		if err := json.Unmarshal(modelRaw, &modelStr); err == nil {
			return modelStr
		}
	}
	return ""
}

func safeFlush(ctx context.Context, flusher http.Flusher) (ok bool) {
	if flusher == nil {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Warn("flush after close (client likely disconnected)", "recover", streamLogValue(ctx, r))
			ok = false
		}
	}()
	if errorFlusher, supportsError := flusher.(interface{ FlushError() error }); supportsError {
		if err := errorFlusher.FlushError(); err != nil {
			slog.Warn("failed to flush stream to client", "error", streamLogValue(ctx, err))
			return false
		}
		return true
	}
	flusher.Flush()
	return true
}

func safeWriteSSE(ctx context.Context, w io.Writer, line string) (ok bool) {
	if w == nil {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Warn("write after close (client likely disconnected)", "recover", streamLogValue(ctx, r))
			ok = false
		}
	}()
	n, err := io.WriteString(w, line)
	if err != nil {
		slog.Warn("failed to write SSE chunk to client", "error", streamLogValue(ctx, err))
		return false
	}
	if n != len(line) {
		slog.Warn("incomplete write to client", "expected", len(line), "written", n)
		return false
	}
	return true
}

func replaceModelInChunk(line, clientModel, discoveredUpstream string) string {
	if !strings.HasPrefix(line, "data:") || clientModel == "" {
		return line
	}
	if strings.HasPrefix(line, "data: [DONE") {
		return line
	}
	jsonStr := strings.TrimPrefix(line, "data:")
	jsonStr = strings.TrimSpace(jsonStr)

	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &obj); err != nil {
		return line
	}
	modelRaw, ok := obj["model"]
	if !ok {
		return line
	}
	var modelStr string
	if err := json.Unmarshal(modelRaw, &modelStr); err != nil {
		return line
	}
	if modelStr == clientModel {
		return line
	}
	if discoveredUpstream != "" && modelStr != discoveredUpstream {
		return line
	}
	obj["model"], _ = json.Marshal(clientModel)
	newJSON, err := json.Marshal(obj)
	if err != nil {
		return line
	}
	return "data: " + string(newJSON) + "\n"
}

func BuildSSEChunk(data string) string {
	var b strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		fmt.Fprintf(&b, "data: %s\n", scanner.Text())
	}
	b.WriteString("\n")
	return b.String()
}

// pendingCapturer (Track C C2, 2026-06-18) records every chunk
// the upstream sends so a client that disconnected mid-stream
// can still recover the response via GET /v1/sessions/{id}/
// pending-response. The capturer is intentionally minimal:
// the streaming hot path stays in StreamChatWithPendingCapture;
// this type only collects bytes and finalises them at the end.
//
// Concurrency: written from one goroutine (the stream loop)
// and finalised from the deferred cleanup of that same
// goroutine. The mutex is belt-and-braces — in practice it's
// never contended.
// PendingFinalState is the state recorded by finalize() and
// read by Snapshot(). cmd/gateway/main.go reads these fields
// after the stream returns to write the captured body to the
// pending store. The fields are exported so the wiring caller
// can read them across the package boundary.
type PendingFinalState struct {
	Status      string
	ErrMessage  string
	CompletedAt int64
	Overflowed  bool
}

// pendingCapturer is the unexported canonical name. We also
// export it (below) so cmd/gateway/main.go can hold a
// reference without an awkward constructor signature.
type pendingCapturer struct {
	mu       sync.Mutex
	buffer   []byte
	bytes    int
	maxBytes int

	finalized  bool
	overflowed bool
	finalState PendingFinalState
}

// PendingCapturer is the exported alias used by the wiring.
// Internally everything uses the unexported name so godoc
// links to the right type.
type PendingCapturer = pendingCapturer

// NewPendingCapturer is the exported constructor; the
// unexported name is the canonical one for godoc + tests.
func NewPendingCapturer(maxBytes int) *pendingCapturer {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	return &pendingCapturer{maxBytes: maxBytes}
}

// append copies line into the internal buffer up to the cap.
// Once the cap is reached, subsequent chunks are dropped.
// Audit fix 3.3: if a chunk doesn't fully fit, we drop the
// entire chunk rather than truncating mid-JSON. A truncated
// SSE line produces a parse error on replay; dropping it
// leaves the preceding chunks intact (which is better).
func (p *pendingCapturer) append(line string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bytes >= p.maxBytes {
		p.overflowed = true
		return
	}
	remaining := p.maxBytes - p.bytes
	if len(line) > remaining {
		// Drop the entire chunk — truncating mid-JSON would
		// produce an invalid SSE line on replay.
		p.overflowed = true
		return
	}
	p.buffer = append(p.buffer, line...)
	p.bytes = len(p.buffer)
}

// markInterrupted is called from the panic-recovery path to
// mark the buffer as failed (rather than completed).
func (p *pendingCapturer) markInterrupted(reason string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finalized {
		return
	}
	p.finalState = PendingFinalState{
		Status:      "failed",
		ErrMessage:  "stream_" + reason,
		CompletedAt: time.Now().Unix(),
	}
	p.finalized = true
}

// finalize records the terminal state. A client_cancel with a non-empty
// buffer counts as "completed" because we have the body for replay.
// Other interrupted reasons count as "failed" so the replay surfaces
// the error to the client.
//
// BUG-4 fix (2026-06-19): if the client cancels before any chunk arrives
// (p.bytes == 0), mark the entry "failed" rather than "completed". An
// empty-body "completed" entry is misleading — the GET endpoint already
// guards against it (returning 404 for empty body) but the Status field
// itself is wrong, and any future code path inspecting Status == "completed"
// would misread it as a successful, replayable response.
//
// Track C C5 (2026-06-21): "client_disconnected" (used by the Anthropic
// passthrough path) is treated identically to "client_cancel" for
// replayability — both indicate the upstream kept streaming but the
// client went away mid-stream, so we have the body for replay.
func (p *pendingCapturer) finalize(outcome StreamOutcome) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finalized {
		return
	}
	clientWentAway := outcome.Reason == "client_cancel" || outcome.Reason == "client_disconnected"
	if p.overflowed {
		p.finalState = PendingFinalState{
			Status:      "failed",
			ErrMessage:  "pending_capture_overflow",
			CompletedAt: time.Now().Unix(),
			Overflowed:  true,
		}
	} else if outcome.Interrupted {
		if clientWentAway && p.bytes > 0 {
			// Client disconnected but we captured at least one chunk —
			// the body is replayable.
			p.finalState = PendingFinalState{
				Status:      "completed",
				CompletedAt: time.Now().Unix(),
			}
		} else if clientWentAway {
			// Client cancelled before the first byte arrived. Nothing to
			// replay; mark failed so the GET endpoint returns a clear error.
			p.finalState = PendingFinalState{
				Status:      "failed",
				ErrMessage:  "client_cancel_before_first_chunk",
				CompletedAt: time.Now().Unix(),
			}
		} else {
			p.finalState = PendingFinalState{
				Status:      "failed",
				ErrMessage:  outcome.Reason,
				CompletedAt: time.Now().Unix(),
			}
		}
	} else {
		p.finalState = PendingFinalState{
			Status:      "completed",
			CompletedAt: time.Now().Unix(),
		}
	}
	p.finalized = true
}

// Snapshot returns a copy of the buffer and final state.
// Exposed for the wiring in cmd/gateway/main.go to read the
// captured body after the stream returns and write it to
// the pending store.
func (p *pendingCapturer) Snapshot() (body []byte, state PendingFinalState, ok bool) {
	if p == nil {
		return nil, PendingFinalState{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.finalized {
		return nil, PendingFinalState{}, false
	}
	out := make([]byte, len(p.buffer))
	copy(out, p.buffer)
	return out, p.finalState, true
}

// BytesCaptured returns the number of bytes in the buffer.
// Exposed for the wiring in cmd/gateway/main.go to compute
// the approximate createdAt timestamp.
func (p *pendingCapturer) BytesCaptured() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bytes
}

// ClientHasSessionID (Track C C2, 2026-06-18) is a small helper
// used by the wiring in cmd/gateway/main.go to decide whether
// to attach a capturer to a stream. The decision mirrors the
// one in streaming.hasSessionID: if the upstream request
// carries X-Gw-Session-Id or X-Session-Id, the client is
// eligible for replay and we capture the stream body.
//
// Reads from w.Header() (the request the executor forwarded to
// the upstream) and from resp.Request (the actual http.Request
// the upstream call was built with). Both should agree in
// production; we check both for defence in depth.
func ClientHasSessionID(w http.ResponseWriter, resp *http.Response) bool {
	// w in production is the gateway response writer; we
	// cannot read the original request headers from it.
	// The canonical source is resp.Request.
	if resp == nil || resp.Request == nil || inferencepath.Local(resp.Request.Context()) {
		return false
	}
	if v := resp.Request.Header.Get("X-Gw-Session-Id"); v != "" {
		return true
	}
	if v := resp.Request.Header.Get("X-Session-Id"); v != "" {
		return true
	}
	return false
}

// SessionIDFromResp (Track C C2) reads the canonical session
// id from the upstream request headers. Returns "" if no
// session is in play — the caller decides whether that is a
// writeable key (it is not: no session means no GET endpoint).
func SessionIDFromResp(resp *http.Response) string {
	if resp == nil || resp.Request == nil {
		return ""
	}
	if v := resp.Request.Header.Get("X-Gw-Session-Id"); v != "" {
		return v
	}
	return resp.Request.Header.Get("X-Session-Id")
}

// RequestIDFromResp (Track C C2) reads the per-request id.
// Falls back to the time-suffixed synthetic id used in
// async-retry when no X-Request-Id is supplied. We use the
// same fallback here so the GET endpoint can always locate
// the entry by request_id.
func RequestIDFromResp(resp *http.Response) string {
	if resp == nil || resp.Request == nil {
		return ""
	}
	if v := resp.Request.Header.Get("X-Request-Id"); v != "" {
		return v
	}
	return ""
}

// parseMiniMaxBaseRespInline is an inline copy of minimax_error.go functions
// to avoid import cycle. Detects MiniMax's HTTP 200-wrapped error signal.
func parseMiniMaxBaseRespInline(body []byte) (statusCode int, statusMsg string, isError bool) {
	return vendorstrip.ParseMiniMaxBaseResp(body)
}

func classifyMiniMaxStatusCodeInline(code int) errorsx.ErrorKind {
	return vendorstrip.ClassifyMiniMaxStatusCode(code)
}
