package streaming

// anthropic_bridge.go ports the four relay/relay anthropic streaming/conversion
// helpers into the live streaming package so cmd/gateway can drop the
// _to-be-deprecated/relay import. Each wrapper here mirrors the
// deprecated implementation byte-for-byte and is exercised by the
// `cmd/gateway` flow tests once main.go is cut over.
//
// 2026-06-26 deep-integration: streaming package becomes the single
// source of truth for the OpenAI/Anthropic chat wire formats.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	anthropictransform "github.com/kaixuan/llm-gateway-go/domains/transformation/anthropic"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/emptyoutcome"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
	"github.com/kaixuan/llm-gateway-go/internal/modelname"
	"github.com/kaixuan/llm-gateway-go/internal/routedmodel"
	"github.com/kaixuan/llm-gateway-go/internal/textsplit"
	"github.com/kaixuan/llm-gateway-go/metrics"
)

const anthropicSSEBufSize = 64 * 1024

// clientStreamWriter wraps an http.ResponseWriter + http.Flusher pair and
// remembers whether the client has gone away. The protocol-bridge paths
// (Anthropic↔OpenAI, Anthropic↔Responses) use this wrapper so a failed
// client write latches a per-request "clientDisconnected" flag and
// subsequent writes short-circuit instead of repeatedly hitting a closed
// TCP connection. The capturer keeps appending either way so the upstream
// read loop can finish and persist a replayable body.
type clientStreamWriter struct {
	ctx                context.Context
	w                  http.ResponseWriter
	flusher            http.Flusher
	clientDisconnected bool
}

func newClientStreamWriter(ctx context.Context, w http.ResponseWriter, flusher http.Flusher) *clientStreamWriter {
	return &clientStreamWriter{ctx: ctx, w: w, flusher: flusher}
}

// write writes line to the client (best-effort) and updates the
// disconnected flag on failure.
func (c *clientStreamWriter) write(line string) bool {
	if c.clientDisconnected {
		return false
	}
	if !safeWriteSSE(c.ctx, c.w, line) || !safeFlush(c.ctx, c.flusher) {
		c.clientDisconnected = true
		return false
	}
	return true
}

// flush flushes the client connection and latches any error as a disconnect.
func (c *clientStreamWriter) flush() bool {
	if c.clientDisconnected || c.flusher == nil {
		return false
	}
	if !safeFlush(c.ctx, c.flusher) {
		c.clientDisconnected = true
		return false
	}
	return true
}

func applyClientDisconnectOutcome(outcome *StreamOutcome, clientWriter *clientStreamWriter, upstreamCompleted bool) {
	if outcome == nil || clientWriter == nil || !clientWriter.clientDisconnected {
		return
	}
	outcome.Interrupted = true
	outcome.Kind = errorsx.KindCanceled
	outcome.Resumable = false
	if upstreamCompleted {
		outcome.Reason = "client_disconnected"
	} else {
		outcome.Reason = "client_write_failed"
	}
}

// StreamAnthropicPassthrough is the live Q4 Anthropic SSE forwarder. It
// reads Anthropic-format SSE events from upstream and writes them to
// the client unchanged (byte-for-byte), while scanning for
// has_thinking / usage accounting in the side-channel audit capture.
//
// This is the "Q4" path: client speaks Anthropic, upstream speaks
// Anthropic (e.g. anthropic provider, or minimax's /anthropic
// compatible endpoint), no protocol conversion required.
//
// Track C C5 (2026-06-21): when pc is non-nil, every byte forwarded
// to the client is also appended to the capturer buffer so the
// gateway can replay the full SSE response from pending store after
// a client disconnect. The capturer is finalized before return so
// the caller can snapshot and persist it (see cmd/gateway/main.go's
// saveCapturedPending helper). nil pc is fine.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamAnthropicPassthrough(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
) (outcome StreamOutcome) {
	return StreamAnthropicPassthroughWithDiagnostics(
		ctx, w, resp, clientModel, outboundModel, requestID, capture, pc, nil,
	)
}

// StreamAnthropicPassthroughWithDiagnostics forwards an Anthropic stream with
// optional best-effort diagnostics.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamAnthropicPassthroughWithDiagnostics(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
	diagnostics *DiagnosticContext,
) (outcome StreamOutcome) {
	// Timeout, cancellation and normal return share one close and stop the watcher.
	upstreamBody := newCtxCancellableBody(ctx, resp.Body)
	//nolint:errcheck // best-effort close
	defer upstreamBody.Close()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("anthropic passthrough panic", "panic", streamLogValue(ctx, r), "stack", string(debug.Stack()))
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_panic")
			}
			outcome.Interrupted = true
			outcome.Reason = "stream_panic"
			outcome.Kind = errorsx.KindUpstreamDown
			if pc != nil {
				pc.markInterrupted("stream_panic")
			}
		}
		if pc != nil {
			pc.finalize(outcome)
		}
	}()

	// SR-W1: route client frames through the attempt commit gate.
	// Disabled (default) this is the identity function — legacy wire bytes.
	// The gate drives the error-path terminal rendering below: while the
	// attempt is still uncommitted (buffered mode), intercepted upstream
	// error frames never reach the wire and the interruption stays
	// transparently retryable.
	var attemptGate *AttemptCommitGate
	// P1-2 fix (2026-08-28): Pass ctx to wrapAttemptWriter for context propagation.
	w, attemptGate = wrapAttemptWriter(ctx, w, ProtocolAnthropic)
	defer func() {
		if finisher, ok := w.(interface{ Finish() error }); ok {
			if err := finisher.Finish(); err != nil && !outcome.Interrupted {
				// A pending capturer holds the completed upstream body
				// regardless of wire success. Finish() only fails when the
				// buffered gate's end-of-attempt flush hits the dead
				// client connection — that does not invalidate the
				// captured body, so keep the turn replayable.
				if pc != nil {
					return
				}
				// Client connection is dead by the time Finish() fails. A
				// transparent retry would attempt to write headers to the
				// same dead connection, wasting an upstream call. We
				// deliberately do not consult the gate here: regardless of
				// whether semantic output was committed, the new attempt
				// cannot reach the dead client.
				outcome = StreamOutcome{
					Interrupted: true,
					Reason:      "client_write_failed",
					Kind:        errorsx.KindCanceled,
					Resumable:   false,
					ChunkCount:  outcome.ChunkCount,
				}
				if capture != nil {
					capture.MarkInterruptedWithReason("client_write_failed")
				}
			}
		}
	}()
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
		// Client connection is dead before any frame — including headers —
		// reaches the wire. A transparent retry would re-attempt the same
		// header flush on the same dead connection, wasting an upstream call.
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
	}

	// 审计闭环6：ctx 取消时强制 Close 底层 body，解除阻塞中的 Read
	//（上游不断流时读循环挂死的 transport 级兜底）。
	reader := bufio.NewReaderSize(upstreamBody, anthropicSSEBufSize)
	// P1-2 fix (2026-08-28): ctx is now a function parameter, no need to redeclare.
	// Use the passed ctx directly; fallback to resp.Request.Context() is no longer needed
	// since the caller provides the authoritative context.
	runtimeCfg := currentStreamRuntimeConfig()
	clientWriter := newClientStreamWriter(ctx, w, flusher)
	chunkCount := 0
	// Tracks whether any content_block_start/delta/stop reached the wire —
	// distinct from chunkCount which counts every data line including
	// message_start/message_stop envelopes. The empty-response detector at
	// the bottom of this function must use semantic-content presence, not
	// envelope-only count, otherwise an upstream that returns just
	// message_start + message_stop (no real content) is misclassified as a
	// successful non-empty stream.
	semanticBlockCount := 0

	// Upstream error-event interception (2026-08-17): Anthropic `event:
	// error` frames are terminal stream failures, but relay-style upstreams
	// pack multi-line diagnostic blobs ("Turn execution failed / provider=…
	// reason=… retryable=…") into the error message. Forwarding those frames
	// byte-for-byte surfaced the relay's internals to the client and — when
	// the relay closed the connection cleanly right after — recorded the
	// turn as a success (EOF path). Intercept the frame instead: classify
	// it, keep the raw payload on the audit side channels only, and either
	// leave the interruption transparently retryable (nothing client-visible
	// yet) or render the gateway's own structured error event.
	interceptUpstreamErrorEvent := func(payload string) StreamOutcome {
		var ev struct {
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal([]byte(payload), &ev)
		errType := ""
		if ev.Error != nil {
			errType = ev.Error.Type
		}
		kind := classifyAnthropicStreamError(errType, []byte(payload))
		msg := "upstream stream error"
		if errType != "" {
			msg = "upstream stream error: " + errType
		}
		oc := StreamOutcome{Interrupted: true, Reason: "upstream_error", Kind: kind, Resumable: true, ChunkCount: chunkCount}
		// finalize before MarkInterruptedWithReason: the mark pins the
		// capture's chunk counters, and finalize's RecordChunkSent must
		// still be able to advance them.
		finalizePassthroughInterruption(clientWriter, attemptGate, capture, &oc, chunkCount, msg)
		if capture != nil {
			observeAnthropicPayload(capture, payload, clientModel, outboundModel)
			capture.MarkInterruptedWithReason("upstream_error")
		}
		slog.Warn("anthropic passthrough: upstream terminal error event",
			"request_id", requestID,
			"client_model", clientModel,
			"outbound_model", outboundModel,
			"error_type", streamLogValue(ctx, errType),
			"kind", string(kind),
			"client_visible_chunks", chunkCount,
			"resumable", oc.Resumable,
		)
		return oc
	}

	// heldErrorEventLine buffers a seen `event: error` line until its data
	// payload arrives: the forward/drop decision needs the payload, and an
	// event line without data never dispatches client-side (SSE spec), so
	// holding it is invisible to the client.
	heldErrorEventLine := ""

	for {
		line, err := readLineWithTimeoutAndCloser(ctx, reader, upstreamBody, runtimeCfg.streamChunkTimeout)
		if err != nil {
			// EOF after a client disconnect is still a successful upstream
			// capture; pending replay must be allowed to finalize.
			if errors.Is(err, io.EOF) {
				if heldErrorEventLine != "" {
					// `event: error` then hard EOF: the frame never
					// completed, but the upstream's intent is unambiguous.
					outcome = interceptUpstreamErrorEvent("")
					return outcome
				}
				break
			}
			if clientWriter.clientDisconnected {
				// Client is already gone: also mark capture interrupted so
				// SummaryAsMap's stream_interrupted reflects reality (every
				// other interrupted branch in this function marks it).
				if capture != nil {
					capture.MarkInterruptedWithReason("client_write_failed")
				}
				outcome = StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, ChunkCount: chunkCount}
				return outcome
			}
			if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
				outcome = StreamOutcome{Interrupted: true, Reason: "client_cancel", Kind: errorsx.KindCanceled, Resumable: false, ChunkCount: chunkCount}
			} else if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "stream read timeout") {
				// Gate-aware resumability. Mirrors the eof_without_done,
				// stream_timeout, and upstream_error branches in this
				// function: a chunk timeout after the client already saw
				// semantic output must NOT be transparently retried — the
				// next supplier node would duplicate committed bytes.
				outcome = StreamOutcome{Interrupted: true, Reason: "stream_chunk_timeout", Kind: errorsx.KindStreamTimeout, Resumable: !attemptHasClientSemanticOutput(attemptGate, chunkCount), ChunkCount: chunkCount}
			} else {
				outcome = streamReadFailureOutcome(err, chunkCount)
			}
			// The stream already ended abnormally, so the relay's error
			// blob can no longer arrive — but if content frames of this
			// attempt are client-visible the client needs a structured
			// terminal error instead of a bare connection end, and the
			// capture must reflect that a retry would duplicate content.
			// finalize runs BEFORE the mark: MarkInterruptedWithReason
			// pins the chunk counters, and finalize's RecordChunkSent
			// must still be able to advance them.
			finalizePassthroughInterruption(clientWriter, attemptGate, capture, &outcome, chunkCount,
				fmt.Sprintf("upstream stream interrupted: %s", outcome.Reason))
			if outcome.Interrupted && capture != nil {
				capture.MarkInterruptedWithReason(outcome.Reason)
			}
			return outcome
		}
		if line == "" {
			// Blank line terminates an SSE event; a held `event: error`
			// line with no data payload never dispatches — drop the hold.
			heldErrorEventLine = ""
			continue
		}
		line = routedmodel.WithoutComments(line)
		if line == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		isDataLine := strings.HasPrefix(trimmed, "data:")
		var dataPayload string
		if isDataLine {
			dataPayload = strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		}
		if heldErrorEventLine != "" {
			held := heldErrorEventLine
			heldErrorEventLine = ""
			if dataPayload != "" {
				// The event line declared `error`: terminal regardless of
				// the payload's shape (relays sometimes ship malformed
				// payloads — classification handles those).
				if pc != nil {
					pc.append(line)
				}
				logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "anthropic-messages"), []byte(line))
				outcome = interceptUpstreamErrorEvent(dataPayload)
				return outcome
			}
			// No data payload on the error event — release the held line.
			if !clientWriter.clientDisconnected && !clientWriter.write(held) {
				slog.Info("anthropic passthrough: client disconnected; continuing capture")
			}
		} else if isSSEEventLineNamed(trimmed, "error") {
			// Hold the error event line; side channels see it immediately.
			heldErrorEventLine = line
			if pc != nil {
				pc.append(line)
			}
			logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "anthropic-messages"), []byte(line))
			continue
		}
		if dataPayload != "" && isAnthropicErrorPayload(dataPayload) {
			// Standalone error payload (relay omitted the event: line).
			if pc != nil {
				pc.append(line)
			}
			logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "anthropic-messages"), []byte(line))
			outcome = interceptUpstreamErrorEvent(dataPayload)
			return outcome
		}
		// Count content_block_* envelopes for the empty-response detector
		// (semanticBlockCount). message_start/message_delta/message_stop are
		// protocol envelopes — they are NOT semantic content even though
		// they are data lines and contribute to chunkCount above.
		if dataPayload != "" && isContentBlockPayload(dataPayload) {
			semanticBlockCount++
		}
		if !clientWriter.clientDisconnected {
			if !clientWriter.write(line) {
				slog.Info("anthropic passthrough: client disconnected; continuing capture")
			} else if isDataLine {
				chunkCount++
			}
		}
		if pc != nil {
			pc.append(line)
		}
		if capture != nil && isDataLine {
			observeAnthropicPayload(capture, dataPayload, clientModel, outboundModel)
		}

		logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "anthropic-messages"), []byte(line))
		if err == io.EOF {
			break
		}
	}
	if !clientWriter.clientDisconnected && !clientWriter.flush() {
		outcome = StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, ChunkCount: chunkCount}
		return outcome
	}
	// NOTE(2026-08-27): mid-loop client disconnect is deliberately NOT marked
	// Interrupted on the completed-upstream exit — the pending capturer needs
	// a completed replay body (see pending_disconnect_test.go /
	// TestStreamAnthropicPassthroughContinuesAfterClientDisconnect).

	// audit-24h-20260828-r4 CRITICAL: anthropic stream empty-response parity
	// with the non-stream detector at executor_anthropic.go:1273. The earlier
	// r3 patch (c6ab79105) only wired this check into
	// domains/transformation/anthropic/anthropic_passthrough_stream.go, which
	// is NOT on the live Q4 hot path — the production entry point is
	// StreamAnthropicPassthroughWithDiagnostics (cmd/gateway/main.go:1269
	// wires StreamAnthropicPassthrough → here). Without this guard, an
	// upstream that returns message_start + message_stop with zero
	// content_block_* events is recorded as a successful empty stream and
	// never fails over.
	//
	// Empty = no content_block_* events reached the client. Usage tokens alone
	// do NOT count as content — matching the non-stream semantics in
	// isEmptyAnthropicMessagesResponse (content array length). (The former
	// anthropic.IsAnthropicStreamEmpty helper was retired in the D2/D3
	// empty-outcome consolidation; internal/emptyoutcome owns the predicate
	// set now.)
	// Some Anthropic-compat relays (notably minimax via the Anthropic bridge)
	// emit `usage` in `message_start` with zero output content; counting those
	// as non-empty would suppress fail-over and silently 200 an empty
	// assistant turn.
	//
	// A pending capturer alone is not evidence of a client disconnect: it is
	// installed before the upstream starts and may be present on ordinary
	// requests. Only an observed write failure enables completed replay.
	// Therefore a clean upstream with zero semantic content remains an
	// empty-response interruption even when pc != nil.
	if !clientWriter.clientDisconnected && semanticBlockCount == 0 {
		if capture != nil {
			capture.MarkInterruptedWithReason("anthropic_empty_response")
		}
		if pc != nil {
			pc.markInterrupted("anthropic_empty_response")
		}
		return StreamOutcome{
			Interrupted: true,
			Reason:      "anthropic_empty_response",
			Kind:        errorsx.KindEmptyResponse,
			Resumable:   true,
			ChunkCount:  chunkCount,
		}
	}
	outcome.ChunkCount = chunkCount
	return outcome
}

// finalizePassthroughInterruption renders the gateway's own Anthropic error
// event when frames of this attempt are already client-visible, and pins the
// capture's sent-chunk counter so the executor's mayRetryInterruptedStream
// cannot approve a retry that would duplicate client-visible content
// (RecordChunkSent was previously only wired on the OpenAI→OpenAI bridge).
//
// Nothing is rendered while the attempt commit gate still holds the frames
// uncommitted (buffered mode): those bytes die with the gate and the
// interruption stays transparently retryable (outcome.Resumable untouched).
func finalizePassthroughInterruption(
	cw *clientStreamWriter,
	gate *AttemptCommitGate,
	capture *audit.StreamCapture,
	oc *StreamOutcome,
	chunkCount int,
	message string,
) {
	if oc == nil || !oc.Interrupted || oc.Kind == errorsx.KindCanceled {
		return
	}
	if chunkCount == 0 || cw == nil || cw.clientDisconnected {
		return
	}
	if !attemptHasClientSemanticOutput(gate, chunkCount) {
		return
	}
	// 2026-09-23 critique round (user report #14/#15 on the /v1/messages
	// path with anthropic-protocol upstreams): the passthrough envelope was
	// the one committed-output interruption frame still lacking code +
	// retryable, so agent clients defaulted to retryable=false and
	// hard-failed the turn. The interruption kinds reaching here are
	// transient by construction (network / stream timeout / upstream_down —
	// KindCanceled returned above), so retryable follows the kind taxonomy.
	writePassthroughErrorEventFull(cw, "upstream_error", message, "stream_interrupted",
		errorsx.EffectiveRetryable(oc.Kind))
	oc.TerminalRendered = true
	// A client-visible terminal error makes the attempt non-transparently
	// retryable even when no capture is attached (capture==nil otherwise
	// bypasses the snapshot check in mayRetryInterruptedStream).
	oc.Resumable = false
	if capture != nil {
		capture.RecordChunkSent()
	}
}

// writePassthroughErrorEvent renders one Anthropic-shaped error event with
// the gateway's own envelope, replacing the raw upstream error frame so
// relay-internal diagnostic blobs never reach the client verbatim.
func writePassthroughErrorEvent(cw *clientStreamWriter, errType, message string) {
	writePassthroughErrorEventFull(cw, errType, message, "", false)
}

// writePassthroughErrorEventFull is the passthrough envelope with optional
// code + retryable fields (2026-09-23). Empty code keeps the historical
// two-field error object byte-identical for the non-interruption callers.
func writePassthroughErrorEventFull(cw *clientStreamWriter, errType, message, code string, retryable bool) {
	if cw == nil {
		return
	}
	errObj := map[string]any{"type": errType, "message": message}
	if code != "" {
		errObj["code"] = code
		errObj["retryable"] = retryable
	}
	payload, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": errObj,
	})
	cw.write(fmt.Sprintf("event: error\ndata: %s\n\n", payload))
}

// isAnthropicErrorPayload reports whether an SSE data payload is an
// Anthropic terminal error event — the canonical
// {"type":"error","error":{...}} shape plus the bare {"error":{...}}
// variant some relays emit.
func isAnthropicErrorPayload(payload string) bool {
	if payload == "" || payload == "[DONE]" {
		return false
	}
	var probe struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(payload), &probe); err != nil {
		return false
	}
	return probe.Type == "error" || (len(probe.Error) > 0 && string(probe.Error) != "null")
}

// isContentBlockPayload reports whether an Anthropic SSE data payload carries
// a content_block_* envelope (start, delta, or stop). Used by the live Q4
// passthrough empty-response detector to distinguish a stream that emitted
// only protocol envelopes (message_start/message_stop with zero content)
// from a stream that actually delivered an assistant turn.
func isContentBlockPayload(payload string) bool {
	if payload == "" {
		return false
	}
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(payload), &probe); err != nil {
		return false
	}
	switch probe.Type {
	case "content_block_start", "content_block_delta", "content_block_stop":
		return true
	}
	return false
}

// isSSEEventLineNamed reports whether trimmedLine is an `event: <name>`
// declaration for the named SSE event.
func isSSEEventLineNamed(trimmedLine, name string) bool {
	if !strings.HasPrefix(trimmedLine, "event:") {
		return false
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmedLine, "event:")) == name
}

// classifyAnthropicStreamError maps an upstream Anthropic error event to an
// errorsx kind for the executor's circuit / failover bookkeeping. Known
// error.type tokens map directly; anything else falls back to body-pattern
// classification (overload phrasing etc.), defaulting to KindUpstreamDown
// so in-stream terminal errors are always retryable-classified rather than
// the generic transient.
func classifyAnthropicStreamError(errType string, payload []byte) errorsx.ErrorKind {
	// Explicit Anthropic error-type → ErrorKind table (Anthropic Messages
	// API reference). Anything not listed here is a relay-specific label
	// and falls through to the body classifier, which can still rescue
	// transient / overloaded signals from the message text.
	switch errType {
	case "overloaded_error":
		return errorsx.KindUpstreamOverloaded
	case "rate_limit_error":
		return errorsx.KindRateLimit
	case "authentication_error", "permission_error":
		return errorsx.KindAuth
	case "timeout", "timeout_error":
		return errorsx.KindTimeout
	case "api_error":
		// Anthropic's catch-all for upstream-internal failures. Treat as
		// upstream-down so failover engages, instead of letting the body
		// classifier accidentally map it to e.g. content_filter or model
		// not_found based on relay-injected hint text.
		return errorsx.KindUpstreamDown
	case "invalid_request_error", "bad_request_error":
		// Client-shaped problem (bad params, schema mismatch); do not
		// failover — surface it as a non-retryable invalid-input.
		// R42 (2026-09-18 audit): bad_request_error is the relay variant of
		// the same shape (MiniMax sends thinking.type 400s as SSE
		// bad_request_error events). Without this branch it fell to the body
		// classifier with status=0, where every status-gated 4xx pattern is
		// skipped → KindTransient → upgraded KindUpstreamDown → the
		// credential cooling↔probe flapping that c66dbd6c9 fixed for the
		// admission path.
		return errorsx.KindClientBug
	case "not_found_error":
		return errorsx.KindModelNotFound
	case "context_length_exceeded":
		return errorsx.KindContextLength
	case "content_policy_violation":
		return errorsx.KindContentFilter
	}
	kind := errorsx.ClassifyErrorWithBody(0, payload)
	if kind == errorsx.KindTransient {
		return errorsx.KindUpstreamDown
	}
	return kind
}

// observeAnthropicPayload inspects a single Anthropic SSE data payload
// and updates the side-channel audit capture accordingly.
func observeAnthropicPayload(c *audit.StreamCapture, payload, clientModel, outboundModel string) {
	if payload == "" || payload == "[DONE]" {
		return
	}
	var v struct {
		Type    string `json:"type"`
		Message *struct {
			Model string `json:"model"`
			Usage struct {
				InputTokens              *int `json:"input_tokens"`
				OutputTokens             *int `json:"output_tokens"`
				CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
				CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
				CacheCreation            struct {
					Ephemeral5mInputTokens *int `json:"ephemeral_5m_input_tokens"`
					Ephemeral1hInputTokens *int `json:"ephemeral_1h_input_tokens"`
				} `json:"cache_creation"`
			} `json:"usage"`
		} `json:"message"`
		Usage *struct {
			OutputTokens *int `json:"output_tokens"`
		} `json:"usage"`
		Index        *int `json:"index"`
		ContentBlock *struct {
			Type string `json:"type"`
		} `json:"content_block"`
	}
	if err := json.Unmarshal([]byte(payload), &v); err != nil {
		return
	}
	switch v.Type {
	case "message_start":
		if v.Message != nil {
			if v.Message.Usage.InputTokens != nil {
				pt := *v.Message.Usage.InputTokens
				c.InputTokens = &pt
			}
			if v.Message.Model != "" {
				checkAnthropicModelMismatch(c, clientModel, outboundModel, v.Message.Model)
			}
			// 2026-10-27 缓存监测轮：透传路径此前只喂 InputTokens/OutputTokens
			//（预览注入用），标准捕获槽 prompt/cache 全空 ⇒ 透传流的
			// prompt_tokens 落估算值、缓存命中整段不进台账。与桥路径同一把尺子：
			// message_start 的输入侧 usage（含缓存命中/写入与其 TTL 分档）全部
			// 进 ObserveUsage / ObserveCacheWriteSplit；nil 值被 setter 忽略，
			// 不覆盖既有读数。
			u := v.Message.Usage
			if u.InputTokens != nil || u.OutputTokens != nil ||
				u.CacheReadInputTokens != nil || u.CacheCreationInputTokens != nil {
				c.ObserveUsage(u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens)
			}
			if u.CacheCreation.Ephemeral5mInputTokens != nil || u.CacheCreation.Ephemeral1hInputTokens != nil {
				c.ObserveCacheWriteSplit(u.CacheCreation.Ephemeral5mInputTokens, u.CacheCreation.Ephemeral1hInputTokens)
			}
		}
	case "message_delta":
		if v.Usage != nil && v.Usage.OutputTokens != nil {
			ot := *v.Usage.OutputTokens
			c.OutputTokens = &ot
			// 同上：message_delta 的累计 output_tokens 也进标准槽。
			c.ObserveUsage(nil, &ot, nil, nil)
		}
	case "message_stop":
		c.MarkDone()
	case "content_block_start":
		if v.ContentBlock != nil && v.ContentBlock.Type == "thinking" {
			// 2026-07-27 并发修复：走带锁 setter（见 audit.StreamCapture.MarkThinkingBlock），
			// 避免与 SummaryAsMap 的 sc.mu 读竞争。
			c.MarkThinkingBlock()
		}
	case "error":
		c.MarkStreamError()
	}
}

func checkAnthropicModelMismatch(c *audit.StreamCapture, clientModel, outboundModel, respModel string) {
	if respModel == "" || (clientModel == "" && outboundModel == "") {
		return
	}
	// 2026-11-20: last-segment identity (internal/modelname) — same ruling
	// as the integrity detector: vendor prefixes are display routing and a
	// match against either the client or outbound name is consistent.
	if !modelname.Consistent(respModel, clientModel, outboundModel) {
		c.ModelMismatch = true
	}
}

// StreamAnthropicSSEToOpenAI converts Anthropic-format SSE upstream
// responses into OpenAI-format SSE chunks for Q3 mode
// (openai-completions client -> anthropic-messages upstream).
//
// This must never forward raw Anthropic events such as message_start
// or content_block_delta to the client. OpenAI SDKs validate each SSE
// payload as either a chat.completion.chunk (`choices`) or an error
// object; leaking native Anthropic payloads causes client-side schema
// failures.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamAnthropicSSEToOpenAI(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
) (outcome StreamOutcome) {
	return StreamAnthropicSSEToOpenAIWithDiagnostics(
		ctx, w, resp, clientModel, outboundModel, requestID, capture, pc, nil,
	)
}

// StreamAnthropicSSEToOpenAIWithDiagnostics converts an Anthropic stream with
// optional best-effort diagnostics.
// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func StreamAnthropicSSEToOpenAIWithDiagnostics(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	clientModel, outboundModel, requestID string,
	capture *audit.StreamCapture,
	pc *pendingCapturer,
	diagnostics *DiagnosticContext,
) (outcome StreamOutcome) {
	// The caller-supplied ctx is authoritative: it carries the dispatch/survival
	// cancellation boundary. Only fall back to the response request context when
	// the caller did not provide one.
	if ctx == nil {
		if resp.Request != nil {
			ctx = resp.Request.Context()
		} else {
			ctx = context.Background()
		}
	}

	// Timeout, cancellation and normal return share one close and stop the watcher.
	upstreamBody := newCtxCancellableBody(ctx, resp.Body)
	//nolint:errcheck // best-effort close
	defer upstreamBody.Close()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("anthropic-to-openai stream panic recovered",
				"panic", streamLogValue(ctx, r), "stack", string(debug.Stack()),
				"request_id", requestID)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_panic")
			}
			outcome.Interrupted = true
			outcome.Reason = "stream_panic"
			outcome.Kind = errorsx.KindUpstreamDown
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
		diagnosticCollector.report(diagnostics, requestID, "anthropic-messages", "openai-completions", outcome.Interrupted)
	}()

	// SR-W1: route client frames through the attempt commit gate.
	// Disabled (default) this is the identity function — legacy wire bytes.
	// P1-2 fix (2026-08-28): Pass context to gate for checkpoint propagation.
	w, gate := wrapAttemptWriter(ctx, w, ProtocolOpenAIChat)
	// R-vapeur3 (2026-09-30): drain the frame-assembly residue at attempt end
	// — an upstream that closes without the SSE blank-line terminator strands
	// the final frame while the request is recorded as a clean outcome.
	// See GateWriter.DrainPending.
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
		// Client connection is dead before any frame — including headers —
		// reaches the wire. A transparent retry would re-attempt the same
		// header flush on the same dead connection, wasting an upstream call.
		return StreamOutcome{Interrupted: true, Reason: "client_write_failed", Kind: errorsx.KindCanceled, Resumable: false}
	}

	chatID := "chatcmpl-" + requestID
	if requestID == "" {
		chatID = "chatcmpl-anthropic-openai"
	}
	createdAt := time.Now().Unix()
	chunkModel := clientModel
	if chunkModel == "" {
		chunkModel = outboundModel
	}

	// P1-2 fix (2026-08-28): ctx is now a function parameter, removed from var block.
	var (
		inputTokens  int
		outputTokens int
		// 2026-09-09 audit round 3: carry Anthropic cache tokens through the
		// bridge so the terminal synthesized usage chunk (and the capture it
		// feeds) no longer loses them — _request_logs cache columns were NULL
		// for every Anthropic-upstream stream.
		cacheReadTokens  int
		cacheWriteTokens int
		// 2026-10-27 缓存监测轮：TTL 写入分档（message_start 嵌套
		// cache_creation 对象），随合成 usage chunk 进 capture。
		cacheWriteTTLShort  *int
		cacheWriteTTLLong   *int
		finishReason        *string
		toolCallIndex       int
		emittedRole         bool
		chunkCount          int
		bufferedText        strings.Builder
		hasEmittedToolCalls bool
		hasNamedToolCalls   bool
		bufferedToolArgs    strings.Builder
		currentToolCallID   string
		initialArgsSent     bool
		// R21 (2026-09-13): mirror of 90e3bf18a onto the LIVE Q3 bridge (that
		// fix landed in the unreferenced transformation copy). Records
		// content_block_start types this bridge cannot represent
		// (server_tool_use, container_upload, ...) — bounded, deduped,
		// observability only; empty classification is unchanged so an
		// unknown-only stream still fails over.
		unknownBlockTypes []string
		// audit R8 P2: when content_block_start carried partial input, the
		// start fragment is emitted immediately; stash it so stop can validate
		// start+continuation as one JSON document and append the tail.
		sentInitialToolArgs string
		messageStopReceived bool
		emittedContent      bool
		// Anthropic signature_delta has no OpenAI Chat Completions wire
		// representation. Keep the opaque token in bridge-local state and
		// expose only a stable digest to audit; never invent an OpenAI field.
		thinkingSignatures = make(map[int]string)
		// 2026-08-29: Tool call completeness validator to detect missing
		// tool_result blocks (see tool_call_validator.go for rationale).
		toolCallValidator = NewToolCallValidator()
	)

	clientWriter := newClientStreamWriter(ctx, w, flusher)
	defer func() {
		applyClientDisconnectOutcome(&outcome, clientWriter, !outcome.Interrupted)
	}()

	writeChunk := func(chunk *ir.StreamChunk) {
		if chunk == nil {
			return
		}

		sseLine := chunk.SerializeOpenAI(chatID, chunkModel, createdAt)
		// Count converted tool calls as emitted evidence before the write:
		// a client disconnect must not look like the gateway dropped them.
		diagnosticCollector.observeEmittedChunk(chunk)
		written := clientWriter.write(sseLine)

		// The translated chunk is part of client-visible accounting only when
		// the write/flush succeeded. The pending capture still receives the
		// translated frame after a disconnect so it can be replayed.
		if pc != nil {
			pc.append(sseLine)
		}

		if capture != nil {
			capture.ObserveChunk(chunk)
			if written {
				capture.RecordChunkSent()
			}
		}

		if written {
			chunkCount++
			// r1029 (2026-10-17): reasoning_content / thinking_signature are
			// deliberation, not the assistant answer, so they no longer set
			// emittedContent. This flag feeds IsEmptyOutcome at line ~1473: with
			// reasoning counting, a model that spends the whole budget thinking
			// (max_tokens exhausted, no content block ever emitted) cleared the
			// gate and reached the client as an empty 200. The thinking channel
			// is still written to the client above — only this emptiness verdict
			// narrows. Named/argument-bearing tool_calls still count.
			if chunk.Type == ir.ChunkTypeDelta && chunk.Delta != nil &&
				(chunk.Delta.Content != "" || len(chunk.Delta.ToolCalls) > 0) {
				emittedContent = true
			}
		}
	}

	flushBufferedText := func() {
		if bufferedText.Len() == 0 {
			return
		}
		think, rest, ok := textsplit.SplitLeadingThink(bufferedText.String())
		if ok {
			if think != "" {
				writeChunk(&ir.StreamChunk{
					Type:           ir.ChunkTypeDelta,
					Delta:          &ir.StreamDelta{ReasoningContent: think},
					SourceProtocol: ir.ProtocolAnthropicMessages,
				})
			}
			if rest != "" {
				writeChunk(&ir.StreamChunk{
					Type:           ir.ChunkTypeDelta,
					Delta:          &ir.StreamDelta{Content: rest},
					SourceProtocol: ir.ProtocolAnthropicMessages,
				})
			}
		} else {
			writeChunk(&ir.StreamChunk{
				Type:           ir.ChunkTypeDelta,
				Delta:          &ir.StreamDelta{Content: bufferedText.String()},
				SourceProtocol: ir.ProtocolAnthropicMessages,
			})
		}
		bufferedText.Reset()
	}

	runtimeCfg := currentStreamRuntimeConfig()
	// 审计闭环6：同 passthrough —— ctx 取消强制 Close body 解除 Read 阻塞。
	reader := bufio.NewReaderSize(upstreamBody, anthropicSSEBufSize)

	// Added panic recovery (2026-07-19): Prevent SSE parser crashes from killing the stream
	defer func() {
		if r := recover(); r != nil {
			slog.Error("anthropic_to_openai: stream reader panic",
				"panic", streamLogValue(ctx, r),
				"request_id", requestID,
				"chunk_count", chunkCount)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_panic")
			}
			if attemptHasClientSemanticOutput(gate, chunkCount) {
				message := "internal stream error"
				if !inferencepath.Local(ctx) {
					message = fmt.Sprintf("internal error: %v", r)
				}
				emitAnthropicBridgeErrorChunk(w, "stream_panic", message, flusher, false)
				// R59 audit (S1-F4): the emitted chunk already carries
				// [DONE] — latch the terminal so survival renderTerminal and
				// the post-loop handlers never stack a second one.
				outcome.TerminalRendered = true
			}
			outcome.Interrupted = true
			outcome.Reason = "stream_panic"
			outcome.Kind = errorsx.KindUpstreamDown
			outcome.ChunkCount = chunkCount
		}
	}()

	for {
		eventType, data, rawFrame, err := readAnthropicSSEEventWithTimeoutRaw(
			ctx, reader, upstreamBody, runtimeCfg.streamChunkTimeout,
		)
		if errors.Is(err, context.DeadlineExceeded) {
			slog.Warn("anthropic_to_openai: chunk timeout",
				"timeout_seconds", runtimeCfg.streamChunkTimeout.Seconds(),
				"chunks_received", chunkCount,
				"request_id", requestID)
			if capture != nil {
				capture.MarkInterruptedWithReason("stream_chunk_timeout")
			}
			if attemptHasClientSemanticOutput(gate, chunkCount) {
				emitAnthropicBridgeErrorChunk(w, "stream_chunk_timeout",
					fmt.Sprintf("no data received for %v", runtimeCfg.streamChunkTimeout), flusher, true)
				outcome.TerminalRendered = true
			}
			outcome.Interrupted = true
			outcome.Reason = "chunk_timeout"
			outcome.Kind = errorsx.KindStreamTimeout
			outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
			outcome.ChunkCount = chunkCount

			if pc != nil {
				pc.markInterrupted("chunk_timeout")
			}
			return outcome
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				// R21 (2026-09-13): a finish_reason accumulated before EOF
				// marks a BENIGN early close — minimax-style relays send
				// finish_reason via message_delta and then close the stream
				// without message_stop (the same shape 5b249f31d taught the
				// Responses←Anthropic bridge to accept). Every
				// message_stop-less EOF used to be classified
				// eof_without_done, so healthy responses were transparently
				// failed over, burning candidates. Empty-stream semantics are
				// preserved: EOF without finishReason or semantic content
				// still interrupts and fails over.
				benignEOF := finishReason != nil &&
					!toolCallValidator.HasPendingToolUses() &&
					(bufferedText.Len() > 0 || hasEmittedToolCalls || chunkCount > 0)
				// EOF without an Anthropic message_stop is an upstream
				// interruption, not a successful completion. Only a stream
				// that supplied its protocol terminal event may finalize.
				if !messageStopReceived && !benignEOF {
					// 2026-08-29: Check if EOF happened during tool execution
					if toolCallValidator.HasPendingToolUses() {
						slog.Warn("anthropic_to_openai: EOF during tool execution",
							"request_id", requestID,
							"pending_tool_uses", toolCallValidator.PendingCount(),
							"client_model", clientModel,
						)
						if capture != nil {
							capture.MarkInterruptedWithReason("incomplete_tool_call_interrupted")
						}
						kind, resumable, reason := classifyIncompleteToolCall(false)
						metrics.Global().RecordIncompleteToolCall(clientModel, reason)
						outcome = StreamOutcome{
							Interrupted: true,
							Reason:      reason,
							Kind:        kind,
							Resumable:   resumable,
							ChunkCount:  chunkCount,
						}
						return outcome
					}
					outcome = StreamOutcome{
						Interrupted: true,
						Reason:      "eof_without_done",
						Kind:        errorsx.KindUpstreamDown,
						Resumable:   !attemptHasClientSemanticOutput(gate, chunkCount),
						ChunkCount:  chunkCount,
					}
					if capture != nil {
						capture.MarkInterruptedWithReason(outcome.Reason)
					}
					return outcome
				}
				// SR-W1: pending REAL text must still be delivered even while
				// the gate holds an uncommitted attempt — delivering it
				// commits the attempt and the closing usage/done chunks
				// follow. An EOF with nothing delivered (empty stream) stays
				// droppable: no completed stream is fabricated.
				//
				// 2026-09-13 fix (holdback parity with the responses bridges):
				// the survival L1 holdback window (5s/20 chunks) holds semantic
				// frames WITHOUT advancing the gate commit state, so a stream
				// that ends entirely inside the window leaves
				// MayWriteTerminal()==false here and the success path below
				// skipped the closing usage/finish_reason/[DONE] chunks. The
				// coordinator's Finish() flushes held deltas but nobody
				// re-renders the terminal afterwards — force-close the window
				// so the commit lands BEFORE the terminal rendering decision.
				// An empty stream flushes nothing and stays below
				// MayWriteTerminal, so no completed stream is fabricated.
				if err := gate.FlushHoldback(); err != nil {
					slog.Warn("anthropic_to_openai: flush holdback before terminal failed",
						"request_id", requestID,
						"error", streamLogValue(ctx, err))
				}
				if gate.MayWriteTerminal() || bufferedText.Len() > 0 {
					flushBufferedText()
					// Incremental integrity breach on the flushed text: cut
					// before emitting the closing usage/done chunks so the
					// executor can failover. Mirrors stream.go.
					if capture != nil && capture.IntegrityBreached() {
						// audit #3: the flushed text may have committed the
						// attempt — a committed client gets the chat protocol
						// terminal instead of a truncated stream; uncommitted
						// attempts stay outcome-only (guard inside).
						writeChatInterruptedTail(ctx, w, pc, gate, &ir.StreamUsage{
							PromptTokens:     inputTokens,
							CompletionTokens: outputTokens,
							TotalTokens:      inputTokens + outputTokens,
						})
						return integrityBreachOutcome(capture, chunkCount)
					}
					// 2026-08-29: Validate tool call completeness on clean EOF
					if err := toolCallValidator.ValidateComplete(); err != nil {
						slog.Warn("anthropic_to_openai: incomplete tool call on EOF",
							"request_id", requestID,
							"error", streamLogValue(ctx, err),
							"client_model", clientModel,
						)
						if capture != nil {
							capture.MarkInterruptedWithReason("incomplete_tool_call")
						}
						kind, resumable, reason := classifyIncompleteToolCall(true)
						metrics.Global().RecordIncompleteToolCall(clientModel, reason)
						return StreamOutcome{
							Interrupted: true,
							Reason:      reason,
							Kind:        kind,
							Resumable:   resumable,
							ChunkCount:  chunkCount,
						}
					}
					if gate.MayWriteTerminal() {
						if inputTokens > 0 || outputTokens > 0 {
							writeChunk(&ir.StreamChunk{
								Type: ir.ChunkTypeUsage,
								Usage: &ir.StreamUsage{
									PromptTokens:       inputTokens,
									CompletionTokens:   outputTokens,
									TotalTokens:        inputTokens + outputTokens,
									CacheReadTokens:    intPtrIfPositive(cacheReadTokens),
									CacheWriteTokens:   intPtrIfPositive(cacheWriteTokens),
									CacheWriteTTLShort: cacheWriteTTLShort,
									CacheWriteTTLLong:  cacheWriteTTLLong,
								},
								FinishReason:   "stop",
								SourceProtocol: ir.ProtocolAnthropicMessages,
							})
						}
						writeChunk(&ir.StreamChunk{Type: ir.ChunkTypeDone, SourceProtocol: ir.ProtocolAnthropicMessages})
					}
				}
				return StreamOutcome{ChunkCount: chunkCount}
			}
			failure := streamReadFailureOutcome(err, chunkCount)
			outcome = failure
			// Gate-aware resumability. streamReadFailureOutcome hardcodes
			// Resumable=true; a read failure after the client already saw
			// semantic output must NOT be transparently retried — the next
			// supplier node would duplicate committed bytes. Mirrors the
			// eof_without_done, stream_timeout, and stream_chunk_timeout
			// branches in this function.
			outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
			if capture != nil {
				capture.MarkInterruptedWithReason(failure.Reason)
			}
			if attemptHasClientSemanticOutput(gate, chunkCount) {
				emitAnthropicBridgeErrorChunk(w, "stream_read_error", err.Error(), flusher, true)
				outcome.TerminalRendered = true
			}
			return outcome
		}

		if eventType == "" || len(data) == 0 {
			continue
		}

		logRawUpstreamFrame(diagnostics, auditFromDiagnostics(diagnostics, requestID, "anthropic-messages"), rawFrame)
		diagnosticCollector.observeRaw(data)

		if isOpenAIFormatData(data) {
			slog.Warn("anthropic_to_openai: detected OpenAI-format data, dropping",
				"event_type", streamLogValue(ctx, eventType),
				"data_preview", streamLogValue(ctx, truncateForLog(string(data), 100)),
				"request_id", requestID)
			continue
		}

		chunk, err := ir.ParseAnthropicStreamEvent(eventType, data)
		if err != nil {
			slog.Warn("anthropic_to_openai: parse failed",
				"event_type", streamLogValue(ctx, eventType),
				"error", streamLogValue(ctx, err),
				"request_id", requestID)

			reportConversionAnomaly(
				diagnostics, requestID, "anthropic-messages", "openai-completions", "parse_stream_event", data, err,
				map[string]interface{}{"event_type": eventType},
			)
			continue
		}

		if chunk != nil {
			diagnosticCollector.observeChunk(chunk)
		}

		switch chunk.Type {
		case ir.ChunkTypeUsage:
			if chunk.Usage != nil {
				if chunk.Usage.PromptTokens > 0 {
					inputTokens = chunk.Usage.PromptTokens
				}
				if chunk.Usage.CompletionTokens > 0 {
					outputTokens = chunk.Usage.CompletionTokens
				}
				if chunk.Usage.CacheReadTokens != nil {
					cacheReadTokens = *chunk.Usage.CacheReadTokens
				}
				if chunk.Usage.CacheWriteTokens != nil {
					cacheWriteTokens = *chunk.Usage.CacheWriteTokens
				}
				// 2026-10-27 缓存监测轮：TTL 写入分档随 message_start 进来，
				// 汇进合成 usage chunk 喂给 capture（监测面）。
				if chunk.Usage.CacheWriteTTLShort != nil {
					cacheWriteTTLShort = chunk.Usage.CacheWriteTTLShort
				}
				if chunk.Usage.CacheWriteTTLLong != nil {
					cacheWriteTTLLong = chunk.Usage.CacheWriteTTLLong
				}
			}

			if chunk.ID != "" && !emittedRole {
				writeChunk(&ir.StreamChunk{
					Type:           ir.ChunkTypeDelta,
					Delta:          &ir.StreamDelta{Role: "assistant"},
					SourceProtocol: ir.ProtocolAnthropicMessages,
				})
				emittedRole = true
			}

			if chunk.FinishReason != "" {
				fr := chunk.FinishReason
				finishReason = &fr
			}

		case ir.ChunkTypeDelta:
			if chunk.FinishReason != "" {
				fr := chunk.FinishReason
				finishReason = &fr
			}

			var baseCheck struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(data, &baseCheck); err == nil {
				switch baseCheck.Type {
				case "content_block_start":
					var evt anthropicBridgeContentBlockStart
					if err := json.Unmarshal(data, &evt); err == nil && evt.ContentBlock.Type == "tool_use" {
						currentToolCallID = evt.ContentBlock.ID
						// 2026-08-29: Register tool_use with validator
						toolCallValidator.OnToolUse(evt.ContentBlock.ID, evt.ContentBlock.Name, evt.Index)
						// `{}` 占位符语义由 tooldialect 单点拥有（此前内联
						// `!= "{}"` 守卫与 IR 解析器各一份、responses 桥缺失
						// 一份——2026-11-11 211 事故的根源形状）。
						if args := bridgeToolArgsDialect().StartArguments(evt.ContentBlock.InputRaw); args != "" {
							writeChunk(buildAnthropicBridgeToolCallChunk(toolCallIndex, evt.ContentBlock.ID, evt.ContentBlock.Name, &args, true))
							toolCallIndex++
							initialArgsSent = true
							sentInitialToolArgs = args
						} else {
							writeChunk(buildAnthropicBridgeToolCallChunk(toolCallIndex, evt.ContentBlock.ID, evt.ContentBlock.Name, nil, false))
							toolCallIndex++
							initialArgsSent = false
						}
						hasEmittedToolCalls = true
						hasNamedToolCalls = hasNamedToolCalls || evt.ContentBlock.Name != ""
					} else if err == nil && evt.ContentBlock.Type == "tool_result" {
						// 2026-08-29: Register tool_result with validator
						var toolResultEvt struct {
							Type         string `json:"type"`
							Index        int    `json:"index"`
							ContentBlock struct {
								Type      string `json:"type"`
								ToolUseID string `json:"tool_use_id"`
							} `json:"content_block"`
						}
						if err := json.Unmarshal(data, &toolResultEvt); err == nil {
							toolCallValidator.OnToolResult(toolResultEvt.ContentBlock.ToolUseID)
						}
					} else if err == nil && evt.ContentBlock.Type == "thinking" && capture != nil {
						// 2026-07-27 并发修复：走带锁 setter（audit.StreamCapture.SetHasThinking）。
						capture.SetHasThinking()
					} else if err == nil && evt.ContentBlock.Type != "" && evt.ContentBlock.Type != "text" && evt.ContentBlock.Type != "redacted_thinking" {
						// R21 (2026-09-13): unrecognized block start
						// (server_tool_use, container_upload, ...). Its
						// input_json_delta is dropped above; record its presence
						// for observability (bounded, deduped). Empty
						// classification is deliberately unchanged: an
						// unknown-only stream should still fail over.
						known := false
						for _, t := range unknownBlockTypes {
							if t == evt.ContentBlock.Type {
								known = true
								break
							}
						}
						if !known {
							if len(unknownBlockTypes) < 8 {
								unknownBlockTypes = append(unknownBlockTypes, evt.ContentBlock.Type)
							}
							slog.Warn("unknown_content_block_start_in_stream",
								"block_type", streamLogValue(ctx, evt.ContentBlock.Type),
								"request_id", requestID)
							if capture != nil {
								capture.AddQualityFlag("unknown_content_block")
							}
						}
					}

				case "content_block_delta":
					var evt struct {
						Index int `json:"index"`
						Delta struct {
							Type        string `json:"type"`
							Text        string `json:"text"`
							Thinking    string `json:"thinking"`
							PartialJSON string `json:"partial_json"`
							Signature   string `json:"signature"`
						} `json:"delta"`
					}
					if err := json.Unmarshal(data, &evt); err == nil {
						switch evt.Delta.Type {
						case "text", "text_delta":
							bufferedText.WriteString(evt.Delta.Text)
						case "thinking", "thinking_delta":
							writeChunk(&ir.StreamChunk{
								Type:           ir.ChunkTypeDelta,
								Delta:          &ir.StreamDelta{ReasoningContent: evt.Delta.Thinking},
								SourceProtocol: ir.ProtocolAnthropicMessages,
							})
						case "input_json_delta":
							// audit R8 P2: buffer deltas that continue an open
							// tool_use block — content_block_start may carry
							// partial input AND deltas may continue it (legal
							// Anthropic shape); dropping them truncated tool
							// arguments. R21 (2026-09-13, mirror of 90e3bf18a
							// onto this live bridge): fragments arriving with
							// NO open tool_use block (server_tool_use /
							// container_upload stream input_json_delta too, but
							// their start never sets currentToolCallID) used to
							// pool into a synthesized tool call with an EMPTY
							// function.name at content_block_stop — a hard
							// OpenAI SDK error on the client. Drop them here.
							if evt.Delta.PartialJSON == "" {
								break
							}
							if currentToolCallID == "" {
								slog.Warn("orphan_input_json_delta_dropped",
									"request_id", requestID)
								if capture != nil {
									capture.AddQualityFlag("orphan_input_json_delta_dropped")
								}
								break
							}
							bufferedToolArgs.WriteString(evt.Delta.PartialJSON)
						case "signature_delta":
							if evt.Delta.Signature != "" {
								thinkingSignatures[evt.Index] = evt.Delta.Signature
								if capture != nil {
									// The token is opaque and must not be logged. A digest
									// makes presence/identity observable without exposing it.
									digest := sha256.Sum256([]byte(evt.Delta.Signature))
									capture.AddQualityFlag("anthropic_signature_delta:" + hex.EncodeToString(digest[:8]))
								}
								// r1029 (2026-10-17): this used to set
								// emittedContent so the empty-response detector
								// would not fire on a thinking-only turn. That is
								// exactly the 154 glm-5.3 failure mode — a
								// signature_delta terminates the thinking block,
								// it is not the assistant answering. Counting it
								// hands the client an empty 200. The signature is
								// still captured above; only the emptiness verdict
								// changes.
							}
						default:
							slog.Warn("unknown_delta_type_in_stream",
								"delta_type", streamLogValue(ctx, evt.Delta.Type),
								"has_text", evt.Delta.Text != "",
								"has_thinking", evt.Delta.Thinking != "",
								"request_id", requestID)
							if evt.Delta.Text != "" {
								bufferedText.WriteString(evt.Delta.Text)
							} else if evt.Delta.Thinking != "" {
								writeChunk(&ir.StreamChunk{
									Type:           ir.ChunkTypeDelta,
									Delta:          &ir.StreamDelta{ReasoningContent: evt.Delta.Thinking},
									SourceProtocol: ir.ProtocolAnthropicMessages,
								})
							}
						}
					}

				case "content_block_stop":
					flushBufferedText()
					if initialArgsSent && bufferedToolArgs.Len() > 0 {
						// audit R8 P2（语义已单点化到 tooldialect）：
						// content_block_start.input 是完整 JSON 值，start+continuation
						// 只有在增量确实扩展文档时才成立；完整 start 之后的垃圾增量
						//（中继形状）不得使已下发片段失效。整文档校验：合法 → 追加
						// 续拼；非法 → 丢弃尾部、保留初始片段（pre-fix wire 形状）
						// 并留痕。校验/修复策略由方言注入
						//（anthropictransform.ValidateStreamingToolArgs）。
						merged, ok := bridgeToolArgsDialect().MergeContinuation(sentInitialToolArgs, bufferedToolArgs.String())
						if !ok {
							if capture != nil {
								capture.AddQualityFlag("tool_args_continuation_discarded")
							}
						} else if len(merged) > len(sentInitialToolArgs) {
							continuation := merged[len(sentInitialToolArgs):]
							writeChunk(buildAnthropicBridgeToolCallChunk(toolCallIndex-1, currentToolCallID, "", &continuation, true))
						}
						bufferedToolArgs.Reset()
					} else if !initialArgsSent && bufferedToolArgs.Len() > 0 {
						args := bufferedToolArgs.String()
						chunk.AnnotateArgumentsJSON(args)
						if chunk.Quality != "verified" {
							slog.Warn("anthropic_to_openai: streaming tool arguments quality",
								"request_id", requestID,
								"quality", chunk.Quality,
								"reason", chunk.ArgumentsJSONReason)
						}
						// 2026-11-11（48h 审计 P2）：终态校验走方言（单一语义源，
						// 不再绕过 toolArgsDialect 直调校验器）——方言在 start==""
						// 时会剥掉 delta 位置的 "{}" 占位符回声（非标准中继形态，
						// 否则终态拼出 "{}{...}" 非法 JSON、整流中断）。
						validated, vOk := bridgeToolArgsDialect().MergeContinuation("", args)
						if !vOk {
							if capture != nil {
								capture.AddQualityFlag("malformed_tool_args_blocked")
							}
							if attemptHasClientSemanticOutput(gate, chunkCount) {
								emitAnthropicBridgeErrorChunk(w, "malformed_tool_args", "upstream tool arguments are invalid JSON", flusher, false)
								// R59 audit (S1-F4): latch — see stream_panic note.
								outcome.TerminalRendered = true
							}
							outcome.Interrupted = true
							outcome.Reason = "malformed_tool_args"
							outcome.Kind = errorsx.KindUpstreamDown
							outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
							outcome.ChunkCount = chunkCount
							return outcome
						}
						writeChunk(buildAnthropicBridgeToolCallChunk(toolCallIndex-1, currentToolCallID, "", &validated, true))
						bufferedToolArgs.Reset()
					}
					currentToolCallID = ""
					initialArgsSent = false
					sentInitialToolArgs = ""

				case "message_start", "message_delta":
				}

			}

		case ir.ChunkTypeDone:
			messageStopReceived = true
			flushBufferedText()

			// 2026-08-29: Validate tool call completeness before marking stream done
			if err := toolCallValidator.ValidateComplete(); err != nil {
				slog.Warn("anthropic_to_openai: incomplete tool call detected",
					"request_id", requestID,
					"error", streamLogValue(ctx, err),
					"pending_count", toolCallValidator.PendingCount(),
					"client_model", clientModel,
				)
				if capture != nil {
					capture.MarkInterruptedWithReason("incomplete_tool_call")
				}
				kind, resumable, reason := classifyIncompleteToolCall(true)
				metrics.Global().RecordIncompleteToolCall(clientModel, reason)
				return StreamOutcome{
					Interrupted: true,
					Reason:      reason,
					Kind:        kind,
					Resumable:   resumable,
					ChunkCount:  chunkCount,
				}
			}

			// Empty-response detection (audit-24h-20260828-r4 parity):
			// surface Anthropic-compat streams that close cleanly but emit
			// zero semantic bytes. The non-stream detector
			// (executor_anthropic.go) already returns KindEmptyResponse for
			// the parallel case; the live Q3 translator now mirrors it.
			//
			// Per the documented contract on emptyoutcome.IsEmptyOutcome,
			// an upstream that reports usage in message_start but no content
			// IS empty (not just absence of usage). The r3 transformation
			// path's stricter `inputTokens==0 && outputTokens==0` requirement
			// was a regression — restored here so Q3 / Q-E / non-stream all
			// agree on the same shape.
			//
			// hasPendingReplay (pc != nil) short-circuits the interrupt: the
			// caller wired a pending replay buffer for client-disconnect
			// recovery and MUST see a completed body even on empty streams.
			// The downstream executor (executor_anthropic.go) decides whether
			// to re-attempt or surface the empty body. Without this guard
			// every pc-equipped empty fixture (e.g.
			// TestStreamAnthropicSSEToOpenAI_DisconnectsKeepsCapturer) was
			// wrongly marked as empty_response and the [DONE] chunk was
			// never written to the capturer.
			if emptyoutcome.IsEmptyOutcome(emittedContent, clientWriter.clientDisconnected) {
				if capture != nil {
					capture.MarkInterruptedWithReason("anthropic_empty_response")
				}
				return StreamOutcome{Interrupted: true, Reason: "anthropic_empty_response", Kind: errorsx.KindEmptyResponse, Resumable: true, ChunkCount: chunkCount}
			}
			if finishReason != nil && *finishReason == "tool_calls" && !hasEmittedToolCalls {
				slog.Warn("inconsistent_tool_calls_finish_reason",
					"request_id", requestID,
					"model", clientModel,
					"prompt_tokens", inputTokens,
					"completion_tokens", outputTokens,
					"action", "correcting_to_stop",
					"original_finish_reason", "tool_calls")
				stop := "stop"
				finishReason = &stop
			}

			fr := "stop"
			if finishReason != nil {
				fr = *finishReason
			}
			fr = ir.ToolCallFinishReason(fr, hasNamedToolCalls)
			// 2026-09-13 fix (holdback parity with the responses bridges):
			// the survival L1 holdback window (5s/20 chunks) holds semantic
			// frames WITHOUT advancing the gate commit state, so a stream
			// that ends entirely inside the window used to leave the closing
			// finish_reason/usage/[DONE] chunks stranded in the holdback
			// buffer, delivered only if the survival coordinator happened to
			// Finish() this gate. Force-close the window BEFORE rendering the
			// terminal block so the bridge is self-contained: the commit lands
			// first and the terminal writes go straight to the wire. The
			// interrupt paths above (empty stream, incomplete tool call, error
			// events) return before this point and stay discardable.
			if err := gate.FlushHoldback(); err != nil {
				slog.Warn("anthropic_to_openai: flush holdback before terminal failed",
					"request_id", requestID,
					"error", streamLogValue(ctx, err))
			}
			writeChunk(&ir.StreamChunk{
				Type:           ir.ChunkTypeDelta,
				Delta:          &ir.StreamDelta{},
				FinishReason:   fr,
				SourceProtocol: ir.ProtocolAnthropicMessages,
			})
			if inputTokens > 0 || outputTokens > 0 {
				writeChunk(&ir.StreamChunk{
					Type: ir.ChunkTypeUsage,
					Usage: &ir.StreamUsage{
						PromptTokens:       inputTokens,
						CompletionTokens:   outputTokens,
						TotalTokens:        inputTokens + outputTokens,
						CacheReadTokens:    intPtrIfPositive(cacheReadTokens),
						CacheWriteTokens:   intPtrIfPositive(cacheWriteTokens),
						CacheWriteTTLShort: cacheWriteTTLShort,
						CacheWriteTTLLong:  cacheWriteTTLLong,
					},
					FinishReason:   fr,
					SourceProtocol: ir.ProtocolAnthropicMessages,
				})
			}
			writeChunk(&ir.StreamChunk{Type: ir.ChunkTypeDone, SourceProtocol: ir.ProtocolAnthropicMessages})
			return StreamOutcome{ChunkCount: chunkCount}

		case ir.ChunkTypeError:
			if capture != nil {
				capture.MarkInterruptedWithReason("upstream_error")
			}
			errType := ""
			errMsg := ""
			if chunk.Error != nil {
				errType = chunk.Error.Type
				errMsg = chunk.Error.Message
			}
			kind := classifyAnthropicStreamError(errType, data)
			// Buffered-but-unflushed text was never written via writeChunk, so
			// it is not client-visible: chunkCount stays 0 and the gate is
			// uncommitted. Do NOT flush it here — flushing would commit an
			// otherwise-transient interruption, flipping Resumable to false and
			// duplicating the text on retry. The EOF path flushes because the
			// upstream terminated without a hard error; a hard error means the
			// buffered prefix belongs to a failed attempt and is discarded.
			if attemptHasClientSemanticOutput(gate, chunkCount) {
				// Relay upstreams pack internal diagnostics (provider UUIDs,
				// request IDs, multi-line "Turn execution failed / reason=…"
				// blobs) into the error message. Never forward that text: emit
				// the gateway's own sanitized envelope carrying only the error
				// type. The raw payload stays in the audit capture above.
				code := errType
				if code == "" {
					code = string(kind)
					if code == "" {
						code = "api_error"
					}
				}
				emitAnthropicBridgeErrorChunk(w, code, "upstream stream error: "+code, flusher, false)
				// R59 audit (S1-F4): latch — see stream_panic note. Mirrors
				// the stream_chunk_timeout / stream_read_error branches.
				outcome.TerminalRendered = true
			}
			slog.Warn("anthropic_to_openai: upstream terminal error event",
				"request_id", requestID,
				"client_model", clientModel,
				"outbound_model", outboundModel,
				"error_type", streamLogValue(ctx, errType),
				"kind", string(kind),
				"client_visible_chunks", chunkCount,
				// Raw payload stays in the audit capture; slog must treat the
				// relay blob as opaque (it embeds provider UUIDs/request IDs).
				// Protected routes keep the first line. Local routes omit it
				// because even a short headline can contain user text.
				"error_headline", streamLogValue(ctx, truncateForLog(firstLineOfLogSafe(errMsg), 120)),
			)
			outcome.Interrupted = true
			outcome.Reason = "upstream_error"
			outcome.Kind = kind
			outcome.Resumable = !attemptHasClientSemanticOutput(gate, chunkCount)
			outcome.ChunkCount = chunkCount
			return outcome
		}

		// Incremental integrity breach (repeated-content loop): cut the
		// stream so the executor can failover. Mirrors stream.go.
		if capture != nil && capture.IntegrityBreached() {
			// audit #3: a committed client (deltas already on the wire) gets
			// the chat protocol terminal (finish_reason=length + [DONE]);
			// uncommitted attempts stay outcome-only for transparent failover.
			writeChatInterruptedTail(ctx, w, pc, gate, &ir.StreamUsage{
				PromptTokens:     inputTokens,
				CompletionTokens: outputTokens,
				TotalTokens:      inputTokens + outputTokens,
			})
			return integrityBreachOutcome(capture, chunkCount)
		}
	}
}

type anthropicBridgeContentBlockStart struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock struct {
		Type     string          `json:"type"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		InputRaw json.RawMessage `json:"input"`
	} `json:"content_block"`
}

func buildAnthropicBridgeToolCallChunk(index int, id, name string, args *string, hasArgs bool) *ir.StreamChunk {
	tc := ir.StreamToolCallDelta{
		Index: index,
		ID:    id,
		Type:  "function",
		Name:  name,
	}
	if hasArgs && args != nil {
		tc.Arguments = *args
	}
	return &ir.StreamChunk{
		Type:           ir.ChunkTypeDelta,
		Delta:          &ir.StreamDelta{ToolCalls: []ir.StreamToolCallDelta{tc}},
		SourceProtocol: ir.ProtocolAnthropicMessages,
	}
}

// firstLineOfLogSafe extracts the first line of a possibly multi-line
// upstream diagnostic for log fields. Relay blobs put structured internals
// (provider=, request=, reason=…) on subsequent lines; the term "safe" here
// means "structurally incapable of carrying the relay kv pairs", not
// sanitization of arbitrary PII.
func firstLineOfLogSafe(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func emitAnthropicBridgeErrorChunk(w http.ResponseWriter, code, message string, flusher http.Flusher, retryable bool) {
	errBody := map[string]any{
		"error": map[string]any{
			"code":      code,
			"message":   message,
			"retryable": retryable,
		},
	}
	body, _ := json.Marshal(errBody)
	_, _ = w.Write([]byte("data: "))
	_, _ = w.Write(body)
	_, _ = w.Write([]byte("\n\n"))
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	flusher.Flush()
}

// ConvertChatRequestToAnthropic is the live re-export of the Q2
// OpenAI→Anthropic request body converter used by the executor when
// an OpenAI-completions client must be routed to an
// anthropic-messages upstream.
//
// Fix (2026-07-02): Replaced simplified version with full message
// structure conversion to correctly handle multi-turn conversations,
// tool_calls, and multimodal content. The previous implementation
// dropped tool_calls and other complex message structures, causing
// Claude Sonnet 4-6 to lose conversation context.
func ConvertChatRequestToAnthropic(in []byte) ([]byte, error) {
	return anthropictransform.ConvertChatRequestToAnthropic(in)
}

// ConvertAnthropicResponseToChat converts an Anthropic Messages
// response (non-stream) into an OpenAI Chat Completions response (Q3:
// openai client <- anthropic upstream).
//
// R12 候选4: thin re-export of the IR-backed conversion in
// domains/transformation/anthropic — one semantic set with the default IR
// path instead of a drifting duplicate (the scalar tool_use.input
// map[string]any hard-error and the private _kxg_meta client-visible
// injection lived here).
func ConvertAnthropicResponseToChat(in []byte, clientModel string) ([]byte, error) {
	return anthropictransform.ConvertAnthropicResponseToChat(in, clientModel)
}

// convertBridgeChatMessageToAnthropic converts a single OpenAI message to Anthropic format.
// Handles text content, multimodal content, tool_calls, and tool results.
func convertBridgeChatMessageToAnthropic(msg map[string]any) map[string]any {
	role, _ := msg["role"].(string)
	out := map[string]any{"role": role}
	content := msg["content"]
	switch typed := content.(type) {
	case string:
		out["content"] = typed
	case []any:
		blocks := make([]any, 0, len(typed))
		for _, block := range typed {
			blockMap, _ := block.(map[string]any)
			switch blockMap["type"] {
			case "text":
				blocks = append(blocks, map[string]any{"type": "text", "text": blockMap["text"]})
			case "image_url":
				if imageURL, ok := blockMap["image_url"].(map[string]any); ok {
					if url, ok := imageURL["url"].(string); ok {
						source := map[string]any{"type": "url", "url": url}
						if mediaType, data, ok := parseBridgeImageDataURI(url); ok {
							source = map[string]any{
								"type":       "base64",
								"media_type": mediaType,
								"data":       data,
							}
						}
						blocks = append(blocks, map[string]any{
							"type":   "image",
							"source": source,
						})
					}
				}
			default:
				// 2026-07-23 auto-fix (Responses/Anthropic content audit):
				// OpenAI Responses API uses type prefix "input_*" (input_text,
				// input_image, ...). These land here when a Chat Completions
				// client slips a Responses-shaped block through /v1/messages.
				// Auto-normalize instead of dropping.
				if normalized, fromType, ok := normalizeOpenAIResponsesBlock(blockMap); ok {
					recordAutoNormalize("anthropic_bridge", fromType, role)
					blocks = append(blocks, normalized)
					continue
				}
				// Truly unknown or attachment-specific block type: preserve it
				// rather than silently dropping user-provided data.
				blocks = append(blocks, blockMap)
			}
		}
		out["content"] = blocks
	}
	if role == "tool" {
		if toolCallID, ok := msg["tool_call_id"].(string); ok {
			toolContent, _ := msg["content"].(string)
			out = map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": toolCallID,
						"content":     toolContent,
					},
				},
			}
		}
		return out
	}
	if toolCalls, ok := msg["tool_calls"].([]any); ok {
		var existing []any
		switch current := out["content"].(type) {
		case []any:
			existing = current
		default:
			existing = []any{}
		}
		for _, toolCall := range toolCalls {
			toolCallMap, _ := toolCall.(map[string]any)
			function, _ := toolCallMap["function"].(map[string]any)
			argsStr, _ := function["arguments"].(string)
			var args any
			if json.Unmarshal([]byte(argsStr), &args) != nil {
				args = map[string]any{}
			}
			existing = append(existing, map[string]any{
				"type":  "tool_use",
				"id":    toolCallMap["id"],
				"name":  function["name"],
				"input": args,
			})
		}
		out["content"] = existing
	}
	return out
}

func parseBridgeImageDataURI(value string) (mediaType, data string, ok bool) {
	if !strings.HasPrefix(value, "data:") {
		return "", "", false
	}
	comma := strings.IndexByte(value, ',')
	if comma <= len("data:") {
		return "", "", false
	}
	meta := strings.TrimPrefix(value[:comma], "data:")
	parts := strings.Split(meta, ";")
	if len(parts) < 2 || parts[len(parts)-1] != "base64" || parts[0] == "" {
		return "", "", false
	}
	return parts[0], value[comma+1:], true
}

// convertBridgeChatToolChoiceToAnthropic converts OpenAI tool_choice to Anthropic format.
func convertBridgeChatToolChoiceToAnthropic(toolChoice any) any {
	switch typed := toolChoice.(type) {
	case string:
		switch typed {
		case "auto":
			return map[string]any{"type": "auto"}
		case "none":
			return map[string]any{"type": "none"}
		case "required":
			return map[string]any{"type": "any"}
		}
	case map[string]any:
		if typed["type"] == "function" {
			if function, ok := typed["function"].(map[string]any); ok {
				if name, ok := function["name"].(string); ok {
					return map[string]any{"type": "tool", "name": name}
				}
			}
		}
	}
	return nil
}

// convertBridgeOpenAIToolToAnthropic converts OpenAI tool definition to Anthropic format.
func convertBridgeOpenAIToolToAnthropic(tool map[string]any) (map[string]any, bool) {
	normalized := normalizeBridgeOpenAIToolDefinitions([]any{tool})
	if len(normalized) != 1 {
		return nil, false
	}
	toolMap, ok := normalized[0].(map[string]any)
	if !ok {
		return nil, false
	}
	function, _ := toolMap["function"].(map[string]any)
	if function == nil {
		return nil, false
	}
	name, _ := function["name"].(string)
	if name == "" {
		return nil, false
	}
	anthropicTool := map[string]any{"name": name}
	if description, ok := function["description"].(string); ok && description != "" {
		anthropicTool["description"] = description
	}
	if parameters, ok := function["parameters"]; ok {
		anthropicTool["input_schema"] = parameters
	} else {
		anthropicTool["input_schema"] = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return anthropicTool, true
}

// normalizeBridgeOpenAIToolDefinitions normalizes tool definitions to standard format.
func normalizeBridgeOpenAIToolDefinitions(tools []any) []any {
	if len(tools) == 0 {
		return tools
	}
	out := make([]any, 0, len(tools))
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		if function, ok := tool["function"].(map[string]any); ok {
			if name, _ := function["name"].(string); name != "" {
				out = append(out, map[string]any{
					"type":     "function",
					"function": function,
				})
				continue
			}
		}
		if name, _ := tool["name"].(string); name != "" {
			if schema, hasSchema := tool["input_schema"]; hasSchema {
				function := map[string]any{"name": name}
				if description, ok := tool["description"].(string); ok && description != "" {
					function["description"] = description
				}
				if schema != nil {
					function["parameters"] = schema
				}
				out = append(out, map[string]any{"type": "function", "function": function})
				continue
			}
			if _, hasParams := tool["parameters"]; hasParams || tool["type"] == "function" {
				function := map[string]any{"name": name}
				if description, ok := tool["description"].(string); ok && description != "" {
					function["description"] = description
				}
				if parameters, ok := tool["parameters"]; ok {
					function["parameters"] = parameters
				} else {
					function["parameters"] = map[string]any{}
				}
				out = append(out, map[string]any{"type": "function", "function": function})
				continue
			}
		}
		out = append(out, tool)
	}
	return out
}

// intPtrIfPositive returns a pointer to v when v > 0, else nil — used for
// optional cache-token fields so zero counters stay absent from the wire and
// from the audit capture (2026-09-09 audit round 3).
func intPtrIfPositive(v int) *int {
	if v > 0 {
		return &v
	}
	return nil
}
