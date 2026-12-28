package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	sseparser "github.com/kaixuan/llm-gateway-go/internal/sse"
)

type preStreamKeepalive struct {
	session *StreamSession
}

type retryCommitWriter struct {
	http.ResponseWriter
	wrote atomic.Bool
}

func (w *retryCommitWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.wrote.Store(true)
	}
	return w.ResponseWriter.Write(p)
}

func (w *retryCommitWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// interceptingStreamWriter applies the response interceptor chain to complete
// SSE events before they reach the client. Upstream bridges may split an SSE
// event across multiple Write calls, so the writer buffers until an event
// delimiter is present. Per-event buffering is bounded to avoid unbounded
// memory use on malformed or hostile upstream streams.
type interceptingStreamWriter struct {
	w                http.ResponseWriter
	flusher          http.Flusher
	chain            ResponseInterceptor
	ctx              context.Context
	meta             response.StreamMeta
	pending          []byte
	writeErr         error
	blocked          bool
	terminalRendered bool
	finished         bool
	onApprovedFrame  func([]byte)
	// blockRule 是把这次流掐断的规则 ID。owner 口径（2026-10-20）：拦截必须
	// 让客户知道**因为什么规则**被拦，而不是只给一个空响应。
	blockRule string
	// blockReason 是同一次拦截的**人类可读**原因短语（r1039/D4）。客户端拿
	// 它去提示用户「这次调用被拦了，要不要继续执行」。
	blockReason string
	// blockField / blockDigest 是同一次拦截的位置与载荷摘要（2026-10-28
	// 拦截审核轮）——审核队列据此对这一次载荷精确放行。
	blockField  string
	blockDigest string
	// blockEvidence 是被拦内容的**有界摘录**（原始会话内容），2026-10-29
	// 输出合规误报轮补——审核员据此判断「这次拦得对不对」。
	blockEvidence string
	// degraded 记录「守卫降级放行」（待检缓冲越界但没有规则命中）。
	// ★ 降级**不是**拦截 ⇒ 不渲染失败终帧，但**要留痕**（登记审核单）。
	degraded         bool
	degradedRule     string
	degradedReason   string
	degradedEvidence string
}

func newInterceptingStreamWriter(w http.ResponseWriter, chain ResponseInterceptor, ctx context.Context, meta response.StreamMeta) *interceptingStreamWriter {
	if meta.State == nil {
		meta.State = response.NewStreamState()
	}
	writer := &interceptingStreamWriter{w: w, chain: chain, ctx: ctx, meta: meta}
	if f, ok := w.(http.Flusher); ok {
		writer.flusher = f
	}
	return writer
}

func (w *interceptingStreamWriter) Header() http.Header        { return w.w.Header() }
func (w *interceptingStreamWriter) WriteHeader(statusCode int) { w.w.WriteHeader(statusCode) }

// Unwrap exposes the underlying http.ResponseWriter so stream bridges can
// recover a coordinator-owned AttemptCommitGate through the writer chain.
//
// 2026-09-24 (this commit): StreamResponsesSSE on the /v1/responses path
// wraps its writer in interceptingStreamWriter BEFORE calling
// wrapAttemptWriter. Without Unwrap the bridge builds a SECOND gate
// instead of reusing the SurvivalCoordinator's, and the §11.6 /
// stream-timeout TerminalRendered latch then lands on that throwaway gate
// while SurvivalCoordinator.renderTerminal consults its own — the guard
// never fires and the wire gets BOTH response.completed(incomplete) AND
// response.failed for one eof_without_done interruption (observed live on
// the local 8782 instance with the minimax-m3 path: every committed stream
// break produced the duplicated terminal pair, surfacing as
// "provider_unavailable" to the Responses SDK client).
//
// Without Unwrap the unwrap loop in wrapAttemptWriter (attempt_gate_wiring.go
// line 67) breaks out of the hop chain on the interceptor and creates a new
// gate (attempt_gate_wiring.go line 115). With Unwrap the loop reaches the
// *GateWriter that wraps the coordinator gate and returns its
// UnderlyingAttemptGate(), restoring the single-gate invariant that
// TestWrapAttemptWriterReusesPreGatedWriter was created to enforce.
//
// Mirrors monitoredResponseWriter.Unwrap (connection_monitor.go:165).
func (w *interceptingStreamWriter) Unwrap() http.ResponseWriter { return w.w }

// OutputPolicyBlocked reports whether a response interceptor rejected any
// part of this stream. Native handlers inspect it after finish() so they can
// record a policy failure before handling a wrapped executor write error.
func (w *interceptingStreamWriter) OutputPolicyBlocked() bool { return w != nil && w.blocked }

func (w *interceptingStreamWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	consumed := 0
	for len(p) > 0 {
		// Check delimiters crossing the Write boundary before searching p by
		// itself. The pending suffix may already contain a prefix of the blank
		// line separator, including a CRLF that spans writes.
		if delimiterBytes, ok := sseparser.DelimiterPrefixAtBoundary(w.pending, p); ok {
			if len(w.pending)+len(delimiterBytes) > maxInterceptingSSEFrameBytes {
				return consumed, w.rejectOversizedFrame(len(w.pending) + len(delimiterBytes))
			}
			w.pending = append(w.pending, delimiterBytes...)
			p = p[len(delimiterBytes):]
			consumed += len(delimiterBytes)
			frame := w.pending
			w.pending = nil
			w.writeFrame(frame)
			if w.writeErr != nil {
				return consumed, w.writeErr
			}
			continue
		}

		if end, ok := sseparser.FrameEnd(p); ok {
			framePart := p[:end]
			if len(w.pending)+len(framePart) > maxInterceptingSSEFrameBytes {
				return consumed, w.rejectOversizedFrame(len(w.pending) + len(framePart))
			}
			w.pending = append(w.pending, framePart...)
			p = p[end:]
			consumed += end
			frame := w.pending
			w.pending = nil
			w.writeFrame(frame)
			if w.writeErr != nil {
				return consumed, w.writeErr
			}
			continue
		}

		if len(w.pending)+len(p) > maxInterceptingSSEFrameBytes {
			return consumed, w.rejectOversizedFrame(len(w.pending) + len(p))
		}
		w.pending = append(w.pending, p...)
		consumed += len(p)
		break
	}
	return consumed, nil
}

func (w *interceptingStreamWriter) Flush() {
	_ = w.FlushError()
}

func (w *interceptingStreamWriter) FlushError() error {
	if w.writeErr != nil {
		return w.writeErr
	}
	if w.flusher == nil {
		return nil
	}
	if errorFlusher, ok := w.flusher.(interface{ FlushError() error }); ok {
		return errorFlusher.FlushError()
	}
	w.flusher.Flush()
	return nil
}

func (w *interceptingStreamWriter) finish() {
	if w.finished {
		return
	}
	w.finished = true
	// A trailing CR is ambiguous until EOF or the next write. At EOF it is a
	// valid lone-CR line ending, so inspect any complete frame it closes.
	for len(w.pending) > 0 {
		end, ok := sseparser.FrameEndAtEOF(w.pending)
		if !ok {
			break
		}
		frame := append([]byte(nil), w.pending[:end]...)
		w.pending = append([]byte(nil), w.pending[end:]...)
		w.writeFrame(frame)
		if w.writeErr != nil {
			break
		}
	}
	// Flush any held compliance state through the chain's StreamPending
	// hook. If the joined-lane check fails, the interceptor returns
	// ShouldBlock=true and we emit a single protocol-shaped failure
	// envelope so the client sees a recognisable terminal instead of
	// a truncated connection (TestRealComplianceStreamCap
	// AndFlushFailureRenderOneProtocolTerminal contract).
	if w.chain != nil && w.writeErr == nil {
		if flusher, ok := w.chain.(response.StreamPendingFlusher); ok {
			pending, err := flusher.FlushStreamPending(w.ctx, &w.meta)
			if err != nil {
				if w.writeErr == nil {
					w.writeErr = err
				}
				w.blocked = true
				if rule := errorsx.PolicyBlockRuleID(err); rule != "" {
					w.blockRule = rule
				}
				w.blockReason = policyBlockReasonFromError(err)
				w.blockField = policyBlockPathFromError(err)
				w.blockDigest = policyBlockDigestFromError(err)
				// ★ 2026-10-31 拦截归因轮：flush 路径此前**丢证据** ⇒
				// ★★ lane 级拦截（PolicyBlockError 自带 Evidence）在审核面上
				// ★★ 看不到「当时拦的是哪段内容」★★ ⇒ 审核员判不了「拦得对不对」。
				w.blockEvidence = policyBlockEvidenceFromError(err)
			}
			if w.blocked {
				_ = pending
			} else if len(pending) > 0 {
				if n, werr := w.w.Write(pending); werr != nil && w.writeErr == nil {
					w.writeErr = werr
				} else if werr == nil && n == len(pending) && w.onApprovedFrame != nil {
					w.onApprovedFrame(pending)
				}
			}
		}
	}
	if w.writeErr != nil {
		w.pending = nil
	}
	if len(w.pending) > 0 {
		// Never write an unterminated event directly to the client: doing so
		// would bypass sanitization and every other response interceptor.
		slog.Warn("sse_interceptor_dropped_incomplete_frame",
			"request_id", w.meta.RequestID,
			"session_id", w.meta.SessionID,
			"buffered_bytes", len(w.pending))
		w.pending = nil
	}
	// When output governance already blocked the stream, emit exactly one
	// protocol-shaped failure envelope so the client sees a recognisable
	// terminal instead of a truncated connection.
	if w.blocked && !w.terminalRendered {
		// 2026-10-28 拦截审核轮：终帧落线前登记审核单。message 文本与旁键
		// 都带审核单号——客户端（含只显示 message 的那类）能看到
		// 「等待审核，含敏感内容」，管理员在后台批准后重试即放行。
		reviewID := registerPolicyBlockReview(PolicyBlockReviewInput{
			TenantID:     w.meta.TenantID,
			ClientType:   w.meta.ClientType,
			SessionID:    w.meta.SessionID,
			RequestID:    w.meta.RequestID,
			Rule:         w.blockRule,
			Reason:       w.blockReason,
			Field:        w.blockField,
			Digest:       w.blockDigest,
			Evidence:     w.blockEvidence,
			EvidenceKind: policyBlockEvidenceKind(w.blockRule),
		})
		w.writeTrustedTerminal(nativeStreamPolicyFailureFrame(w.meta.ClientProtocol,
			w.blockRule, w.meta.RequestID, reviewID, w.blockReason, w.blockField))
		return
	}
	// ★ 2026-10-29 输出合规误报轮：降级放行（缓冲越界、无规则命中）也要
	// **留痕** —— 登记一条审核单，让运维看得到「守卫在什么规模上让过步」。
	// 降级**不是**拦截 ⇒ 不渲染失败终帧（响应已经成功返回）。
	// ★ 2026-10-30 审计轮：登记时带 Degraded 标记（迁移 926）——降级单是
	// 遥测不是待决拦截：211 实测 24h 内 226/226 条全是降级单却全挂着
	// 「待审」状态与批准按钮（批准写出的放行行没有任何消费方）。
	if w.degraded && !w.terminalRendered {
		registerPolicyBlockReview(PolicyBlockReviewInput{
			TenantID:     w.meta.TenantID,
			ClientType:   w.meta.ClientType,
			SessionID:    w.meta.SessionID,
			RequestID:    w.meta.RequestID,
			Rule:         w.degradedRule,
			Reason:       w.degradedReason,
			Evidence:     w.degradedEvidence,
			EvidenceKind: policyBlockEvidenceKind(w.degradedRule),
			Degraded:     true,
		})
	}
}

// nativeStreamPolicyFailureFrame returns the SSE-shaped terminal that the
// client uses to recognise "the stream ended because output governance
// blocked it" rather than "the upstream connection dropped".
//
// r1037（2026-10-20，211）：帧里必须带**规则名**——owner 口径「就算是被拦截，
// 应该在中断时反馈给客户因为什么规则被拦截，不要搞空响应」。211 现场 zcode 拿到
// 的只有 empty_model_response，因为它既没读到规则名，也没读到可解析的失败信封。
//
// ruleID 为空时仍然渲染终帧（形状合法、码可机器分类），只是没有规则名可报。
//
// r1039（D4）：extra[0] 是人类可读的原因短语（可选）——客户端要拿它提示用户
// 「这次调用被拦了，要不要继续执行」。变参而不是新参数：既有调用点（与
// domains/streaming/r1037_policy_rule_terminal_test.go 的判据）保持原样。
func nativeStreamPolicyFailureFrame(protocol, ruleID, requestID, reviewID string, extra ...string) []byte {
	rule := ""
	if ruleID != "" {
		rule = `,"rule":"` + ruleID + `"`
	}
	reason := ""
	if len(extra) > 0 && extra[0] != "" {
		reason = `,"reason":"` + jsonEscapeSSEField(extra[0]) + `"`
	}
	// 2026-10-28 拦截审核轮：帧里补 request_id 与 review 单号；message 文本
	// 本身携带全部可行动信息（按最弱客户端设计——ZCode 的报错卡只显示
	// message，旁键一个都不会上屏）。「TraceID: hydrate-trace」那种客户端
	// 自造标签对不了账，网关必须给出自己的请求 ID。
	requestKey := ""
	if requestID != "" {
		requestKey = `,"request_id":"` + jsonEscapeSSEField(requestID) + `"`
	}
	reviewKey := ""
	if reviewID != "" {
		reviewKey = `,"review":"` + jsonEscapeSSEField(reviewID) + `"`
	}
	field := ""
	if len(extra) > 1 && extra[1] != "" {
		field = `,"field":"` + jsonEscapeSSEField(extra[1]) + `"`
	}
	message := policyBlockClientMessage(ruleID, firstNonEmpty(extra...), "", requestID, reviewID)
	msg := `"message":` + mustJSONString(message)
	switch protocol {
	case "anthropic-messages":
		return []byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"code\":\"output_policy_blocked\"," + msg + rule + reason + field + requestKey + reviewKey + "}}\n\n")
	case "openai-responses":
		// response 里的 id/status 是 Responses 协议形状的一部分：客户端的
		// 解析器按 response 对象校验，缺字段会让整帧被丢掉——那正是
		// 「客户端只看到空响应」的成因之一。
		return []byte("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_output_policy_blocked\",\"object\":\"response\",\"status\":\"failed\",\"error\":{\"code\":\"output_policy_blocked\"," + msg + rule + reason + field + requestKey + reviewKey + "}}}\n\n")
	default:
		// r1028: carry a machine-classifiable code — agent clients (ZCode)
		// map unknown api_error shapes to "reason=unknown retryable=false";
		// the code lets them distinguish policy blocks from provider faults.
		return []byte("data: {\"error\":{\"type\":\"api_error\",\"code\":\"output_policy_blocked\"," + msg + rule + reason + field + requestKey + reviewKey + "}}\n\ndata: [DONE]\n\n")
	}
}

// jsonEscapeSSEField 转义放进 SSE JSON 字符串里的文本。
//
// 原因短语里可能带引号/换行（参数位置、模型写的内容），不转义会让整帧
// 变成非法 JSON —— 客户端按 JSON 解析失败就把帧丢掉，表现与「空响应」一样。
func jsonEscapeSSEField(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(b[1 : len(b)-1])
}

// policyRuleFromChunkResult 取拦截结果里的规则 ID。
func policyRuleFromChunkResult(result *response.ChunkResult) string {
	if result == nil || result.Metadata == nil {
		return ""
	}
	rule, _ := result.Metadata["policy_rule"].(string)
	return rule
}

// policyReasonFromChunkResult 取拦截结果里的**人类可读**原因短语（r1039/D4）。
func policyReasonFromChunkResult(result *response.ChunkResult) string {
	if result == nil || result.Metadata == nil {
		return ""
	}
	reason, _ := result.Metadata["policy_reason"].(string)
	return reason
}

// policyFieldFromChunkResult 取拦截结果里被拦载荷的位置（2026-10-28 审核轮）。
func policyFieldFromChunkResult(result *response.ChunkResult) string {
	if result == nil || result.Metadata == nil {
		return ""
	}
	field, _ := result.Metadata["policy_field"].(string)
	return field
}

// policyDigestFromChunkResult 取拦截结果里被拦载荷的摘要（2026-10-28 审核轮）。
func policyDigestFromChunkResult(result *response.ChunkResult) string {
	if result == nil || result.Metadata == nil {
		return ""
	}
	digest, _ := result.Metadata["policy_digest"].(string)
	return digest
}

// policyEvidenceFromChunkResult 取拦截/降级结果里的**有界摘录**（原始会话
// 内容，2026-10-29 输出合规误报轮）。
//
// ★ 只走审核面：它进审核单的证据表，**不进**客户端信封与失败审计行。
func policyEvidenceFromChunkResult(result *response.ChunkResult) string {
	if result == nil || result.Metadata == nil {
		return ""
	}
	evidence, _ := result.Metadata["policy_evidence"].(string)
	return evidence
}

// policyDegradedFromChunkResult 报告这次结果是不是「守卫降级放行」。
//
// 降级 ≠ 拦截：待检缓冲越界但没有规则命中时，守卫放行并留痕。
func policyDegradedFromChunkResult(result *response.ChunkResult) bool {
	if result == nil || result.Metadata == nil {
		return false
	}
	degraded, _ := result.Metadata["policy_degraded"].(bool)
	return degraded
}

// policyBlockReasonFromError 从策略拦截错误里取人类可读原因短语。
func policyBlockReasonFromError(err error) string {
	var pbe *errorsx.PolicyBlockError
	if errors.As(err, &pbe) && pbe != nil {
		return pbe.Reason
	}
	return ""
}

// policyBlockPathFromError 从策略拦截错误里取被拦载荷的位置（2026-10-28 审核轮）。
func policyBlockPathFromError(err error) string {
	_, _, path, _ := errorsx.PolicyBlockDetail(err)
	return path
}

// policyBlockDigestFromError 从策略拦截错误里取被拦载荷的摘要（2026-10-28 审核轮）。
func policyBlockDigestFromError(err error) string {
	_, _, _, digest := errorsx.PolicyBlockDetail(err)
	return digest
}

// writeTrustedTerminal bypasses output interception only for a gateway-owned
// failure frame. Sets terminalRendered so finish() does not emit twice.
func (w *interceptingStreamWriter) writeTrustedTerminal(frame []byte) {
	if w.terminalRendered || len(frame) == 0 {
		return
	}
	w.w.Header().Set("Content-Type", "text/event-stream")
	if _, err := w.w.Write(frame); err != nil {
		if w.writeErr == nil {
			w.writeErr = err
		}
		return
	}
	w.terminalRendered = true
	if w.flusher != nil {
		_ = safeFlush(w.ctx, w.flusher)
	}
}

func (w *interceptingStreamWriter) rejectOversizedFrame(size int) error {
	w.pending = nil
	w.writeErr = fmt.Errorf("intercepting SSE frame exceeds %d byte limit", maxInterceptingSSEFrameBytes)
	slog.Warn("sse_interceptor_frame_too_large",
		"request_id", w.meta.RequestID,
		"session_id", w.meta.SessionID,
		"observed_bytes", size,
		"limit_bytes", maxInterceptingSSEFrameBytes)
	return w.writeErr
}

func (w *interceptingStreamWriter) writeFrame(frame []byte) {
	final := frame
	if w.chain != nil {
		result, err := w.chain.InterceptStreamChunk(w.ctx, frame, &w.meta)
		if err == nil && result != nil {
			if result.ShouldBlock {
				w.blocked = true
				w.blockRule = policyRuleFromChunkResult(result)
				w.blockReason = policyReasonFromChunkResult(result)
				w.blockField = policyFieldFromChunkResult(result)
				w.blockDigest = policyDigestFromChunkResult(result)
				w.blockEvidence = policyEvidenceFromChunkResult(result)
				// R25-F: wrap the protocol-terminal sentinel so the handler's
				// execErr fallback recognizes the policy terminal frame we
				// already rendered and does not emit a second terminal.
				w.writeErr = fmt.Errorf("output stream blocked by response interceptor: %w", errorsx.ErrProtocolTerminalRendered)
				return
			}
			// ★ 2026-10-29 输出合规误报轮：「守卫降级放行」（待检缓冲越界、
			// 但**没有规则命中**）⇒ 不阻断、但要留痕。这里把降级事实记到
			// 写者上，finish() 据此登记一条审核单 ⇒ 运维看得到
			// 「守卫在什么规模上让过步」，而不是「什么都不知道」。
			if !result.ShouldBlock && policyDegradedFromChunkResult(result) {
				w.degraded = true
				w.degradedRule = policyRuleFromChunkResult(result)
				w.degradedReason = policyReasonFromChunkResult(result)
				w.degradedEvidence = policyEvidenceFromChunkResult(result)
			}
			// Suppression withholds the current frame from the wire. A
			// same-result ModifiedChunk may carry an earlier frame
			// explicitly released by the last interceptor; the chain
			// discards stale replacements from interceptors that ran
			// before a suppressing hook. Final stays at the original
			// frame, which we will not emit.
			if result.SuppressChunk {
				final = nil
			}
			if len(result.ModifiedChunk) > 0 {
				final = result.ModifiedChunk
			}
			if len(result.InjectAfter) > 0 {
				final = append(append([]byte(nil), final...), result.InjectAfter...)
			}
		}
	}
	if len(final) == 0 {
		return
	}
	if n, err := w.w.Write(final); err != nil {
		w.writeErr = err
	} else if n == len(final) && w.onApprovedFrame != nil {
		w.onApprovedFrame(final)
	}
}

func startPreStreamKeepalive(ctx context.Context, w http.ResponseWriter, interval time.Duration, requestID string) (*preStreamKeepalive, bool) {
	if _, ok := w.(http.Flusher); !ok {
		return nil, false
	}
	session := NewStreamSession(w, interval, sseKeepaliveComment)
	psk := &preStreamKeepalive{session: session}
	streamWriter := session.Writer()
	streamWriter.Header().Set("Content-Type", "text/event-stream")
	streamWriter.Header().Set("Cache-Control", "no-cache")
	streamWriter.Header().Set("Connection", "keep-alive")
	streamWriter.Header().Set("X-Accel-Buffering", "no")
	if requestID != "" {
		streamWriter.Header().Set("X-Request-Id", requestID)
	}
	streamWriter.WriteHeader(http.StatusOK)
	_ = session.Heartbeat()
	session.Start(ctx)
	return psk, true
}

func (p *preStreamKeepalive) writeComment(line string) {
	if p != nil {
		_ = p.session.WriteTransportFrame(line)
	}
}

// writeThinking sends a thinking event to the client (SSE event: thinking).
// Used to display node failover status without entering the conversation.
//
// Format compatibility (2026-07-23 research):
//   - SSE comment format: `: text\n\n` — all SSE parsers treat comments as
//     no-ops; no event/data dispatched to any event handler or onmessage.
//   - The opencode client parses ALL data: lines through a Zod union
//     (choices[] | error{} | ...). ANY data: line that doesn't match
//     triggers "Type validation failed" / "invalid_union" — regardless of
//     event: type. The previous approach (event: thinking + data: {...})
//     relied on incorrect assumption that Zod skips unknown event types.
//   - SSE comment format avoids data: entirely, keeping the connection
//     alive without any client-side parsing risk.
func (p *preStreamKeepalive) writeThinking(message string) {
	if p == nil {
		return
	}
	escaped, _ := json.Marshal(message)
	_ = p.session.WriteTransportFrame(fmt.Sprintf(": thinking: %s\n\n", escaped))
}

// pause suspends future keepalive comments. Idempotent.
func (p *preStreamKeepalive) pause() {
	if p != nil {
		p.session.Pause()
	}
}

// resume re-enables keepalive comment writes. Idempotent.
func (p *preStreamKeepalive) resume() {
	if p != nil {
		p.session.Resume()
	}
}

// Writer returns the serialized connection view shared by all producers.
func (p *preStreamKeepalive) Writer() http.ResponseWriter { return p.session.Writer() }

func (p *preStreamKeepalive) stop() {
	if p != nil {
		p.session.Stop()
	}
}

func writePrewarmedStreamError(ctx context.Context, w http.ResponseWriter, message, errType, code string) {
	writePrewarmedStreamErrorWithKind(ctx, w, message, errType, code, "")
}

// writePrewarmedStreamErrorWithProtocol writes a prewarmed error with protocol-aware termination.
// P3-13 修复（2026-11-15）：协议规范化入口，供调用方传入 protocolOfRequest(r) 结果。
func writePrewarmedStreamErrorWithProtocol(ctx context.Context, w http.ResponseWriter, message, errType, code, protocol string) {
	writePrewarmedStreamErrorFullWithProtocol(ctx, w, message, errType, code, "", nil, protocol)
}

// writePrewarmedStreamErrorWithKind is the variant that carries the real
// upstream error kind so the SDK can distinguish "the model does not
// exist" from "the relay is overloaded". When kind is empty the envelope
// is byte-identical to the historical 3-field shape, keeping the seven
// existing call sites backwards-compatible.
//
// The reasoning behind exposing kind only here (and not on the non-prewarmed
// JSON path, which already includes it via writeErrorJSONWithKind) is that
// the prewarmed path is the only one where the existing code field is a
// lie: the underlying failure is not "model not found" but an exhausted
// upstream, and the SDK benefits from knowing that. The other six models
// that did not have a code-vs-kind mismatch before the fix continue to
// write kind="", so nobody sees a new field they did not expect.
func writePrewarmedStreamErrorWithKind(ctx context.Context, w http.ResponseWriter, message, errType, code, kind string) {
	writePrewarmedStreamErrorFull(ctx, w, message, errType, code, kind, nil)
}

// writePrewarmedStreamErrorFull is the 2026-09-23 strategy extension of the
// prewarmed stream-error envelope: it can carry `retryable` (and extras) so
// agent clients that parse the in-stream error decide to re-send the request
// instead of hard-failing the turn. Used by the Exhausted branches whose
// underlying kind is transient (network / upstream_down / overloaded /
// concurrent / no candidates): the gateway has already retried every
// candidate in-connection, and a client-side retry after a backoff is the
// designed recovery. Non-transient kinds keep the historical field set —
// pass retryable=nil to omit the field entirely (byte-identical envelope).
func writePrewarmedStreamErrorFull(ctx context.Context, w http.ResponseWriter, message, errType, code, kind string, extras map[string]any) {
	writePrewarmedStreamErrorFullWithProtocol(ctx, w, message, errType, code, kind, extras, "openai")
}

// writePrewarmedStreamErrorFullWithProtocol is the P3-13 protocol-aware variant.
func writePrewarmedStreamErrorFullWithProtocol(ctx context.Context, w http.ResponseWriter, message, errType, code, kind string, extras map[string]any, protocol string) {
	if errType == "" {
		errType = "server_error"
	}
	if code == "" {
		code = "provider_error"
	}
	errObj := map[string]any{
		"message": message,
		"type":    errType,
		"code":    code,
	}
	if kind != "" {
		errObj["kind"] = kind
	}
	for k, v := range extras {
		errObj[k] = v
	}
	payload, err := marshalSSEPayloadNoEscape(map[string]any{"error": errObj})
	if err != nil {
		// Marshal of plain string/bool values cannot fail in practice; fall
		// back to the historical three-field shape rather than dropping the
		// error frame entirely.
		body := fmt.Sprintf("data: {\"error\":{\"message\":%q,\"type\":%q,\"code\":%q}}\n\n", message, errType, code)
		safeWriteSSE(ctx, w, body)
		terminatePrewarmedStream(ctx, w, protocol)
		return
	}
	safeWriteSSE(ctx, w, "data: "+string(payload)+"\n\n")
	terminatePrewarmedStream(ctx, w, protocol)
}

// terminatePrewarmedStream 在 prewarmed 错误帧之后补协议终止符并 flush
// （2026-11-15 S09 下钻轮 + P3-13 协议规范化）。所有 writePrewarmedStreamError*
// 调用点都落在已提交的 SSE 流上且调用后立即 return —— 本帧就是该次响应的
// 协议终态；只发错误帧不发终止符时，客户端的流解析器会一直等终止标记（S09
// 活体：mock 栈 40 笔 broken_stream 下钻 6 笔 silent，tail=错误帧戛然而止，
// 客户端/量具按「静默截断」计）。与 stream.go §11.6 信封路径的 errChunk+终止符
// 成对纪律同形。重复终态防护由既有机制承担：survival coordinator 渲染过终态
// 时 w 已是 blackholeResponseWriter，此处写为 no-op。
//
// P3-13 修复（2026-11-15 审计轮）：协议规范化 —— Anthropic messages 族补
// OpenAI [DONE] 属跨协议混入；修正为按协议发送对应终止符：
//   - Anthropic: `event: message_stop\ndata: {"type":"message_stop"}\n\n`
//   - OpenAI:    `data: [DONE]\n\n`
func terminatePrewarmedStream(ctx context.Context, w http.ResponseWriter, protocol string) {
	if protocol == "anthropic" {
		// Anthropic SSE 协议：event-typed，客户端按 event: 类型解析
		safeWriteSSE(ctx, w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	} else {
		// OpenAI SSE 协议：纯 data 行，[DONE] 是约定终止标记
		safeWriteSSE(ctx, w, "data: [DONE]\n\n")
	}
	if flusher, ok := w.(http.Flusher); ok {
		safeFlush(ctx, flusher)
	}
}

// blackholeResponseWriter accepts writes without touching the wire. The
// shared post-execute error path keeps its bookkeeping (_request_logs,
// decision logs, metrics) while its wire writes become no-ops — used when
// the survival coordinator already rendered a protocol terminal
// (errSurvivalTerminalRendered) and any further frame would stack a second
// terminal after [DONE] (R58 fault injection, 245).
type blackholeResponseWriter struct{}

func (blackholeResponseWriter) Header() http.Header         { return http.Header{} }
func (blackholeResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (blackholeResponseWriter) WriteHeader(int)             {}
