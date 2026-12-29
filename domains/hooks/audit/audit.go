package audit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Event struct {
	RequestID         string    `json:"request_id"`
	Timestamp         time.Time `json:"ts"`
	TenantID          string    `json:"tenant_id"`
	ApplicationID     int       `json:"application_id"`
	APIKeyID          int       `json:"api_key_id"`
	ClientModel       string    `json:"client_model"`
	OutboundModel     string    `json:"outbound_model"`
	ResolutionPath    string    `json:"resolution_path,omitempty"`
	CanonicalName     string    `json:"canonical_name,omitempty"`
	IdentityHash      string    `json:"identity_hash"`
	ClientProfile     string    `json:"client_profile,omitempty"`
	Stream            bool      `json:"stream"`
	ProviderID        int       `json:"provider_id"`
	CredentialID      int       `json:"credential_id"`
	LatencyMs         int       `json:"latency_ms"`
	Success           bool      `json:"success"`
	ErrorKind         string    `json:"error_kind,omitempty"`
	FailureStage      string    `json:"failure_stage,omitempty"`
	PromptTokens      int       `json:"prompt_tokens,omitempty"`
	CompletionToken   int       `json:"completion_tokens,omitempty"`
	CostUSD           float64   `json:"cost_usd,omitempty"`
	TransformRule     string    `json:"transform_rule,omitempty"`
	RequestChecksum   string    `json:"request_checksum,omitempty"`
	StreamChunkCount  int       `json:"stream_chunk_count,omitempty"`
	StreamTTFBMs      int       `json:"stream_ttfb_ms,omitempty"`
	DecisionTrace     any       `json:"decision_trace,omitempty"`
	StreamDone        bool      `json:"stream_done,omitempty"`
	StreamInterrupted bool      `json:"stream_interrupted,omitempty"`
	// Link layer event fields
	EventType      string `json:"event_type,omitempty"`      // Event type (e.g., "credential_switch", "pool_state_change")
	FromCredential int    `json:"from_credential,omitempty"` // Previous credential ID
	ToCredential   int    `json:"to_credential,omitempty"`   // New credential ID
	Reason         string `json:"reason,omitempty"`          // Reason for state change
	ChunkCount     int    `json:"chunk_count,omitempty"`     // Chunks sent before interruption
	FromState      string `json:"from_state,omitempty"`      // Previous state
	ToState        string `json:"to_state,omitempty"`        // New state
	// Hook-layer fields (AuditLogHook from domains/hooks/audit/hook.go)
	SessionID  string         `json:"session_id,omitempty"`  // Pipeline session identifier
	Stage      string         `json:"stage,omitempty"`       // "auth" / "routing" / "transform" / "response" / "post_response"
	Action     string         `json:"action,omitempty"`      // "allow" / "deny" / "modify"
	StatusCode int            `json:"status_code,omitempty"` // Upstream HTTP status
	Error      string         `json:"error,omitempty"`       // Error message (free-form)
	Metadata   map[string]any `json:"metadata,omitempty"`    // Cross-stage metadata
	CreatedAt  time.Time      `json:"created_at,omitempty"`  // Wall-clock timestamp the hook recorded the event
}

// maxTextContentBytes caps the reconstructed stream text per request. The
// reconstructed body is emitted into _request_logs.response_body so downstream
// auditors/queries can inspect the full assistant message. 2 MiB is large
// enough for very long completions (≈ 500K tokens ≈ 2 MB) and still keeps
// per-request memory bounded under high concurrency (100 concurrent captures ≈ 200 MiB).
// Increased from 128 KiB to 2 MiB on 2026-06-22 to support long-context models.
const maxTextContentBytes = 2 * 1024 * 1024

// isInterruptionCode reports whether a `finalFinish` value looks like a
// stream-interruption / failure code (rather than a normal upstream
// finish_reason). Used by StreamCapture.SummaryAsMap to decide whether
// to also publish the value as failure_detail_code.
//
// 2026-06-19 T-NEW-7: prior to the split, this code was implicitly
// encoded by the position of the write — finish reasons ("stop",
// "tool_calls", "length", "end_turn", "function_call", "max_tokens")
// happened to look different from interruption codes
// ("eof_without_done", "stream_timeout", "client_cancel", …) at
// display time, but they were both written to the same column, so
// the admin UI could not tell a successful "tool_calls" finish from
// an actual "tool_calls" failure. The whitelist below is the
// authoritative list of "this is a real failure / interruption".
func isInterruptionCode(s string) bool {
	switch s {
	// Stream-level interruption codes (relay/handler.go::classifyStreamInterruption
	// + relay/stream.go).
	case "eof_without_done",
		"network_error",
		"read_error",
		"first_byte_timeout",
		"stream_chunk_timeout",
		"chunk_timeout",
		"stream_timeout",
		"client_cancel",
		"client_disconnected",
		"no_deltas",
		"invalid_first_chunk",
		"invalid_json",
		"upstream_5xx",
		"upstream_4xx",
		"unexpected_status",
		"connection_reset",
		"write_failed",
		"hangup",
		"body_too_large",
		"eof_mid_tool_call",
		// 2026-08-02: mid-stream integrity abort (looping model cut
		// short by the incremental repeated-content rule).
		"integrity_repeated_content",
		// 2026-09-29 (24h 审计二十一轮): 空响应族。四座桥都以
		// MarkInterruptedWithReason 上报「上游 200 零内容」
		// （responses_bridge.go 的 anthropic_/openai_empty_response、
		// stream.go 的 empty_stream_no_content/early_empty_detection），
		// 但此前不在白名单——failure_detail_code 恒缺席，
		// streamErrorKindForDetailCode 落兜底 stream_error，
		// llm_gateway_empty_response_attempts_total（R45 落地、二十轮
		// 才接线）在生产恒零。入白名单后该族进 empty_response
		// ErrorKind + 空响应指标，且凭据详情按真实失败展示。
		"anthropic_empty_response",
		"openai_empty_response",
		"empty_stream_no_content",
		"early_empty_detection",
		// 2026-09-30 (三十七轮审计): 与 MarkInterruptedWithReason 字面量发射点
		// 的差集清零——以下码此前缺席 → failure_detail_code 恒丢、
		// streamErrorKindForDetailCode 落 stream_error 兜底、专用指标恒零
		// （与二十轮修掉的 empty_response 恒零同构）。差集由
		// Test_isInterruptionCode_covers_all_MarkInterruptedWithReason_literals
		// 源码扫描棘轮钉住（非字面量发射点不在此列，新增变量发射需手检）。
		"client_write_failed",
		"incomplete_tool_call",
		"incomplete_tool_call_interrupted",
		"invalid_chunk",
		"json_error_in_stream",
		"malformed_sse_frame",
		"malformed_sse_frame_mid_stream",
		"minimax_base_resp_error",
		"native_response_failed",
		"stream_panic",
		"upstream_error":
		return true
	}
	return false
}

func isSupplierTimeoutCode(s string) bool {
	switch s {
	case "first_byte_timeout", "stream_timeout", "stream_chunk_timeout", "chunk_timeout":
		return true
	}
	return false
}

type StreamCapture struct {
	mu          sync.Mutex
	startTime   time.Time
	chunkCount  int
	chunksSent  int // Chunks successfully sent to client (vs chunkCount = chunks received from upstream)
	chunkErrors int // 2026-07-28 §5.5: chunks the bridge or executor failed to emit
	// semanticChunksSent counts only **assistant-answer** chunks sent to the
	// client (content / tool_call / audio). reasoning 帧**不计入** ——
	// 2026-12-07（211 生产取证轮）：chunksSent 把 reasoning 也算进去，而
	// 它是「字节已到客户端」的权威判据 ⇒ 第一个 reasoning 帧就焊死
	// failover ⇒ 上游没给答案时换不了候选。详见 RecordSemanticChunkSent。
	semanticChunksSent int
	// reasoningChunksSent counts **reasoning-only** frames sent to the
	// client. 与 semanticChunksSent 合起来把「客户端已收到什么」拆成
	// 三个互斥口径（答案 / 思考 / 都没到），使「只有思考没有答案」成为
	// 一个**可证**的状态而不是推断。详见 RecordReasoningChunkSent。
	reasoningChunksSent int
	firstChunkMs        int
	doneReceived        bool
	interrupted         bool
	finalized           bool // 2026-07-28 §5.5: pinned at MarkDone / MarkInterrupted
	checksum            [32]byte
	finalFinish         string // Finish reason for the current attempt.
	// upstreamFinish is the last genuine upstream finish_reason observed on the
	// current attempt ("length" / "stop" / "max_tokens" …). finalFinish doubles
	// as the interruption-code slot (MarkInterruptedWithReason overwrites it),
	// so an interrupted answerless stream cannot read its own finish_reason
	// back from there (2026-12-20: the answerless-terminal client error needs
	// it). Cleared by Reset, never written with an interruption code.
	upstreamFinish string
	// supplierTimeoutReason is request-scoped evidence that survives credential
	// retries. It remains separate because a later successful attempt may set
	// finalFinish to a normal reason such as "stop".
	supplierTimeoutReason string
	// Late usage or DONE frames can replace finalFinish with stop/length.
	attemptInterruption string
	preview             []byte
	textContent         []byte
	// answerContent 只收**最终答案正文**（content + tool 文本），**不含
	// reasoning**。textContent 仍按原样保留 reasoning（审计面需要区分两个
	// 段落），但它不能直接喂给「回复是否逐字相同」的判据。
	//
	// 2026-12-06（211「用户报限速」事故轮）：会话无进展守卫的快道用回复指纹
	// 判「模型是否复读」。此前喂进去的是 textContent —— 含
	// "<reasoning>…</reasoning>" 段 ⇒ **带 reasoning 的模型每轮 reasoning
	// 都不同 ⇒ 指纹永不相同 ⇒ 快道永久失效**，真复读（211 实测确有会话
	// 连续多轮 completion 恒为 67/84/142）反而抓不住。
	// ⇒ 守卫改用本字段：只比正文，reasoning 不参与判定。
	answerContent    []byte
	promptTokens     *int
	completionTokens *int
	cacheReadTokens  *int
	cacheWriteTokens *int
	// 缓存写入的 TTL 分档（2026-10-27 缓存监测轮）。只进监测面
	// （SummaryAsMap / 结构化日志）；台账列是既有的读写总量两列。
	// Anthropic ephemeral_5m→Short / ephemeral_1h→Long；
	// OpenAI ttl_30m→Short / ttl_12h→Long。
	cacheWriteTTLShort *int
	cacheWriteTTLLong  *int
	// P2-B (2026-11-23): 多模态 token 计数，接通 IR → StreamCapture → telemetry 链。
	// 修复 ir/response.go:454-513 注释记录的断链（全树零赋值点 → usage 列恒 NULL）。
	reasoningTokens *int
	imageTokens     *int
	audioTokens     *int
	videoTokens     *int
	// Banked usage for continuation legs (P0-3 audit fix, 2026-10-16).
	// ObserveUsage/ObserveChunk use REPLACE semantics — correct for one
	// upstream leg, but a continuation splice bills TWO upstream calls inside
	// one capture. At splice time the stream reader banks the finished leg's
	// last-known values here and clears the live fields; SummaryAsMap then
	// reports bank+live so the finished leg's tokens are not under-counted.
	bankedPromptTokens     int
	bankedCompletionTokens int
	// HasThinking is set when the stream contained at least one
	// Anthropic-style thinking content block. Detected in the
	// side-channel audit of the Q4 passthrough path.
	HasThinking bool
	// ThinkingBlocksN counts the number of content_block_start events
	// with type=thinking. Used for audit (how deeply did the model
	// reason) and cost estimation.
	ThinkingBlocksN int
	// RespModel (2026-07-28) is the upstream-returned model name
	// captured from the first SSE chunk that carries a `model` field
	// (OpenAI chat.completion.chunk) or from message_start
	// (Anthropic). Used by the integrity detector to compare against
	// the client/outbound model and surface silent substitution.
	// Concurrency-safe via SetRespModel/RespModel helpers below.
	respModel string

	// ModelMismatch is set when the upstream response model name
	// does not match the request model name (case-insensitive).
	// Detected in the side-channel audit; surfaces in
	// SummaryAsMap as a soft-mismatch flag for the admin UI.
	ModelMismatch bool
	// QualityFlags accumulates tool_call quality issues detected during
	// the stream (empty names, duplicate ids). Populated by the
	// stream-side quality processor in relay/stream.go; merged into
	// _request_logs.quality_flags by relay/handler.go emitTelemetry.
	// Empty when quality_fix_mode='off' for the chosen provider.
	QualityFlags []string
	// QualityFixActions is the JSON-encoded per-flag action summary
	// for the stream path. Mostly empty — the streaming variant
	// reports detected vs renamed counts per chunk but does not
	// produce the deep fix-actions JSONB that the non-stream path
	// does. Keep the field so the schema stays symmetric.
	QualityFixActions []byte
	// QualityScore mirrors the non-stream QualityScore from
	// ProcessNonStreamBody. nil when no issues were found OR when
	// the provider is in 'off' mode.
	QualityScore *float64
	// QualitySeenToolCallIDs is the per-stream id dedup map used by
	// ProcessStreamLine. Not part of the audit summary; only the
	// stream processor reads/writes it.
	QualitySeenToolCallIDs map[string]int
	// InputTokens / OutputTokens mirror promptTokens /
	// completionTokens under Anthropic naming (input_tokens /
	// output_tokens in the SSE event payloads). The Q4 passthrough
	// populates these directly from message_start / message_delta
	// events so the executor can read them without a separate
	// extraction pass.
	InputTokens  *int
	OutputTokens *int
	// ToolCalls accumulates structured tool calls from the stream.
	// 2026-06-23: Fix tool_calls data loss after IR refactor (migration 042).
	// Each entry has shape: {id, type, function: {name, arguments}}.
	// This is OpenAI Chat Completions format, compatible with both
	// OpenAI and Anthropic upstream protocols (IR layer normalizes them).
	ToolCalls []map[string]any

	// DiscardEvents (2026-08-19) records every discard event the
	// survival / stream-recovery / empty-gate pipelines observe. Each
	// entry describes the buffered bytes the attempt dropped before a
	// transparent retry. The field is JSON-encoded into
	// _request_logs_hot.discard_events by the audit upsert path so
	// post-mortem can correlate "why was a partial response dropped"
	// with the surrounding request_log row.
	DiscardEvents []DiscardEvent

	// textObserver is the optional incremental integrity observer. It is
	// notified from appendText — the single funnel every transformer
	// reaches, via ObserveChunk or ObservePayload — so the four stream
	// paths (OpenAI chat, Anthropic, Responses, IR bridge) are covered by
	// one hook. See stream_integrity.go.
	textObserver StreamTextObserver
	// integrityBreached latches the first breach the observer reported.
	// Transformers poll IntegrityBreached() after each capture update.
	integrityBreached bool
	// integrityBreachReason names the rule that tripped, used as the
	// capture's interruption reason.
	integrityBreachReason string
}

func NewStreamCapture() *StreamCapture {
	return &StreamCapture{
		startTime: time.Now(),
	}
}

func (sc *StreamCapture) RecordChunk(payload []byte) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.chunkCount++
	elapsed := int(time.Since(sc.startTime).Milliseconds())
	if sc.firstChunkMs == 0 {
		sc.firstChunkMs = elapsed
	}
	sc.checksum = sha256.Sum256(append(sc.checksum[:], payload...))
}

func (sc *StreamCapture) RecordDone() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.doneReceived = true
}

// RecordChunkSent increments the count of chunks successfully sent to the client.
// This is called after a chunk is written and flushed to the client, distinguishing
// it from chunkCount (which tracks chunks received from upstream).
//
// 2026-07-28 §5.5: once the stream is finalized, the counter is pinned and
// subsequent calls are no-ops. The lock-free guarantee from before the
// 2026-07-28 fix relied on chunkCount (received) rather than chunksSent
// (sent); after the fix we treat chunksSent as authoritative, so the
// pinning is correct.
func (sc *StreamCapture) RecordChunkSent() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.finalized {
		return
	}
	sc.chunksSent++
}

// RecordReasoningChunkSent increments the count of **reasoning-only** frames
// (model deliberation) sent to the client.
//
// 2026-12-07（211 生产取证轮）：配合 RecordSemanticChunkSent，把
// 「客户端已收到什么」拆成**三个互斥口径**：
//
//   - semanticChunksSent > 0 ⇒ **助手答案**已出 ⇒ 不可透明重试；
//   - reasoningChunksSent > 0 且 semanticChunksSent == 0 ⇒ 客户端只看到
//     **思考**、没看到答案 ⇒ 该尝试仍可丢弃、可透明换候选
//     （这正是 211 在役缺陷的形态：2821 个 reasoning 帧、0 个答案）；
//   - 两者的语义判定都未接入该腿 ⇒ 退回旧判据（保守，拒重试）。
func (sc *StreamCapture) RecordReasoningChunkSent() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.finalized {
		return
	}
	sc.reasoningChunksSent++
}

// SemanticChunkCountersSnapshot returns the count of assistant-answer chunks
// sent to the client (see RecordSemanticChunkSent). A zero value means no
// assistant answer has reached the client — the attempt is still discardable
// and a transparent failover to another candidate is safe.
func (sc *StreamCapture) SemanticChunkCountersSnapshot() int {
	if sc == nil {
		return 0
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.semanticChunksSent
}

// ReasoningChunkCountersSnapshot returns the count of reasoning-only frames
// sent to the client (see RecordReasoningChunkSent).
func (sc *StreamCapture) ReasoningChunkCountersSnapshot() int {
	if sc == nil {
		return 0
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.reasoningChunksSent
}

// ClientAnswerVisibility reports what the client has actually received for
// this attempt, as a **three-way** classification rather than a byte count:
//
//   - AnswerVisible  — an assistant answer (content / tool_call / audio) has
//     reached the client ⇒ the attempt can NOT be transparently replayed to
//     another candidate (that would duplicate client-visible content);
//   - ReasoningOnly  — the client received model deliberation but NO answer
//     ⇒ the attempt is still discardable and a transparent failover is safe
//     (2026-12-07, 211 production evidence: 2821 reasoning frames, 0 answers);
//   - NothingVisible — nothing of substance reached the client ⇒ failover is
//     safe.
//
// The distinction matters because reasoning is not an assistant answer
// (owner decision 2026-10-17, internal/emptyoutcome): a reasoning-only turn
// carries no answer, so a later failover cannot duplicate anything the client
// would mistake for the reply.
type ClientAnswerVisibility int

const (
	// ClientAnswerNothingVisible — no assistant answer reached the client.
	ClientAnswerNothingVisible ClientAnswerVisibility = iota
	// ClientAnswerReasoningOnly — only model deliberation reached the client.
	ClientAnswerReasoningOnly
	// ClientAnswerVisible — an assistant answer reached the client.
	ClientAnswerVisible
)

// AnswerVisibility classifies what the client received for this attempt.
//
// The legs that do not feed the semantic/reasoning counters (the Anthropic
// passthrough leg and friends) report ClientAnswerVisible whenever any frame
// was counted — staying conservative there, because those legs never
// distinguish "only reasoning" from "an answer".
func (sc *StreamCapture) AnswerVisibility() ClientAnswerVisibility {
	if sc == nil {
		return ClientAnswerNothingVisible
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	switch {
	case sc.semanticChunksSent > 0:
		return ClientAnswerVisible
	case sc.reasoningChunksSent > 0:
		return ClientAnswerReasoningOnly
	case sc.chunksSent > 0:
		// Frames were counted but neither counter was fed — a leg without
		// semantic accounting. Treat as visible (conservative).
		return ClientAnswerVisible
	default:
		return ClientAnswerNothingVisible
	}
}

// RecordSemanticChunkSent increments the count of **assistant-answer** chunks
// (content / tool_call / audio) successfully sent to the client.
//
// 2026-12-07（211 生产取证轮）：chunksSent 把 **reasoning 帧也算进去**，而
// 该计数器是「字节是否已到客户端」的**权威判据**（executors.mayRetryInterruptedStream
// 与 executor_dispatch 的 bytesSent 都读它）⇒ 第一个 reasoning 帧就把
// 「已出语义字节」焊死 ⇒ 后续上游没给答案时**换不了候选**（生产实测
// 「all 1 candidates failed」）。
//
// ⇒ 本计数器**只数助手答案**（content / tool_call / audio），reasoning
// 帧不计入 ⇒ 上游没给出答案时该尝试仍可丢弃、可透明换候选。
//
// ★ 与 chunksSent 的关系：chunksSent 保持原义（客户端可见帧总数，喂遥测
// 「stream_chunks_sent」）**逐字不变**；本计数器是新增的第二个口径。
func (sc *StreamCapture) RecordSemanticChunkSent() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.finalized {
		return
	}
	sc.semanticChunksSent++
}

// MarkThinkingBlock records one thinking content block: sets HasThinking and
// bumps ThinkingBlocksN under sc.mu.
//
// 2026-07-27 concurrency fix: the stream goroutines in domains/streaming and
// domains/transformation/anthropic write sc.HasThinking / sc.ThinkingBlocksN
// directly with no lock, while SummaryAsMap reads both under sc.mu → data
// race. The fields stay exported so existing callers still compile; new /
// migrated callers should use this setter (and SetHasThinking) instead.
func (sc *StreamCapture) MarkThinkingBlock() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.HasThinking = true
	sc.ThinkingBlocksN++
}

// SetHasThinking sets HasThinking under sc.mu without touching the block
// counter. Use it where the stream only learns "there was thinking" (e.g. a
// signature_delta) and has no new block to count.
func (sc *StreamCapture) SetHasThinking() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.HasThinking = true
}

// SetRespModelIfEmpty (2026-07-28) stores the first non-empty upstream
// model name seen on the stream. Used by the integrity detector to
// detect silent model substitution. Concurrency-safe; subsequent
// calls are no-ops if a value is already recorded.
func (sc *StreamCapture) SetRespModelIfEmpty(model string) {
	if sc == nil || model == "" {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.respModel == "" {
		sc.respModel = model
	}
}

// RespModel returns the upstream-returned model name captured during
// the stream, or "" if none was observed. Used by the integrity
// detector in streaming/handler.go emitTelemetry.
func (sc *StreamCapture) RespModel() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.respModel
}

// ThinkingSummary returns HasThinking / ThinkingBlocksN under sc.mu.
func (sc *StreamCapture) ThinkingSummary() (bool, int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.HasThinking, sc.ThinkingBlocksN
}

func (sc *StreamCapture) MarkInterrupted() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.interrupted = true
	sc.finalized = true
}

// Reset clears all accumulated state so the capture can be reused for a
// fresh stream attempt. Used by the executor when failing over to a new
// credential mid-request — without Reset, the new attempt's textContent
// would be appended to the previous attempt's textContent and the
// interrupted/done flags would carry over (logical inconsistency).
//
// 2026-08-10: PRESERVE finalFinish across resets. The terminal reason
// ("first_byte_timeout" / "stream_timeout" / "chunk_timeout") is the
// single most important diagnostic signal when the deferred
// client-disconnect probe classifies a request — without it, a
// first-byte timeout on attempt 1 followed by a successful retry on
// attempt 2 looks like a plain client_cancel (because r.Context()
// was canceled during the wait for first byte). Other counters
// (chunkCount, checksums, textContent) are still cleared so the new
// attempt's metrics are not merged with the failed attempt.
func (sc *StreamCapture) Reset() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.startTime = time.Now()
	sc.chunkCount = 0
	sc.chunksSent = 0
	sc.chunkErrors = 0
	sc.semanticChunksSent = 0
	sc.reasoningChunksSent = 0
	sc.firstChunkMs = 0
	sc.doneReceived = false
	sc.interrupted = false
	sc.attemptInterruption = ""
	sc.finalized = false
	sc.checksum = [32]byte{}
	sc.upstreamFinish = ""
	// KEEP: supplierTimeoutReason must survive executor retries so
	// buildClientDisconnectProbeEntry can classify a final cancel correctly;
	// finalFinish is intentionally reset only by a new request, not by retry.
	sc.preview = sc.preview[:0]
	sc.textContent = sc.textContent[:0]
	sc.answerContent = sc.answerContent[:0]
	sc.promptTokens = nil
	sc.completionTokens = nil
	sc.cacheReadTokens = nil
	sc.cacheWriteTokens = nil
	sc.cacheWriteTTLShort = nil
	sc.cacheWriteTTLLong = nil
	sc.HasThinking = false
	sc.ThinkingBlocksN = 0
	sc.ModelMismatch = false
	sc.respModel = ""
	sc.InputTokens = nil
	sc.OutputTokens = nil
	sc.ToolCalls = nil
	sc.QualityFlags = nil
	sc.QualityFixActions = nil
	sc.QualityScore = nil
	sc.QualitySeenToolCallIDs = nil
	// ★ 2026-12-29（12h 修订审计轮）★：**补齐「逐尝试」字段的清零**。
	//
	//	背景：51c716c6d7 把「失败尝试的数据并进成功行」定性为缺陷并引入
	//	`Reset()` 做尝试间隔离，但 Reset 的清零清单**不完整** ⇒ 以下三类
	//	**逐尝试**累加器仍会跨尝试残留：
	//
	//	① DiscardEvents（audit.go:292；写点 discard_event.go:66；出账 audit.go:1281）
	//	   ⇒ 失败尝试丢弃的字节事件会挂到成功行的 discard_events 上；
	//	② 多模态 token 计数（reasoningTokens/imageTokens/audioTokens/videoTokens，
	//	   audit.go:217-220）⇒ 失败尝试的多模态用量计入成功行；
	//	③ bankedPromptTokens/bankedCompletionTokens（audit.go:227-228）
	//	   ⇒ 续接腿的「已结算」token 跨尝试累加。
	//
	//	★ 口径 ★：这三个字段都是**逐尝试**语义（与已被清的 chunk 计数/正文/
	//	标志位同类）⇒ 尝试切换时必须清零；★ 它们**不是** finalFinish /
	//	supplierTimeoutReason 那类「请求级诊断证据」⇒ 不适用 KEEP 例外 ★。
	sc.DiscardEvents = sc.DiscardEvents[:0]
	sc.reasoningTokens = nil
	sc.imageTokens = nil
	sc.audioTokens = nil
	sc.videoTokens = nil
	sc.bankedPromptTokens = 0
	sc.bankedCompletionTokens = 0
	// Clear the incremental integrity state too: without this, a
	// failover attempt would inherit the previous attempt's block
	// hashes and could abort a healthy stream.
	sc.integrityBreached = false
	sc.integrityBreachReason = ""
	if sc.textObserver != nil {
		// Safe under sc.mu: the observer contract forbids re-entering
		// the capture, so Reset only touches the observer's own state.
		sc.textObserver.Reset()
	}
}

// AddQualityFlag appends a tool-call quality flag (deduped) under the capture
// mutex. Safe to call from the streaming goroutine concurrent with the
// completion-path reader that summarizes QualityFlags.
func (sc *StreamCapture) AddQualityFlag(flag string) {
	if sc == nil || flag == "" {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, f := range sc.QualityFlags {
		if f == flag {
			return
		}
	}
	sc.QualityFlags = append(sc.QualityFlags, flag)
}

// QualityStateSnapshot returns independent copies of the quality processor
// state so a stream transformer can safely derive its next state.
func (sc *StreamCapture) QualityStateSnapshot() ([]string, map[string]int) {
	if sc == nil {
		return nil, nil
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	flags := append([]string(nil), sc.QualityFlags...)
	seen := make(map[string]int, len(sc.QualitySeenToolCallIDs))
	for id, count := range sc.QualitySeenToolCallIDs {
		seen[id] = count
	}
	return flags, seen
}

// SetQualityFlags replaces the quality flags with a caller-owned snapshot.
func (sc *StreamCapture) SetQualityFlags(flags []string) {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.QualityFlags = append(sc.QualityFlags[:0], flags...)
}

// SetQualitySeenToolCallIDs replaces the tool-call id state with a copy.
func (sc *StreamCapture) SetQualitySeenToolCallIDs(seen map[string]int) {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.QualitySeenToolCallIDs = make(map[string]int, len(seen))
	for id, count := range seen {
		sc.QualitySeenToolCallIDs[id] = count
	}
}

func (sc *StreamCapture) Snapshot() (chunkCount, ttfbMs int, done, interrupted bool, checksum string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.chunkCount, sc.firstChunkMs, sc.doneReceived, sc.interrupted, hex.EncodeToString(sc.checksum[:])
}

// ChunkCountersSnapshot returns the chunksSent and chunkErrors
// counters as a 2-tuple for the _request_logs row. Distinct from
// Snapshot() (which carries chunkCount/ttfbMs/done/checksum) so the
// request_log_pipeline call site stays compact.
//
// 2026-07-28 §5.5: this snapshot is the single source of truth for
// stream_chunks_sent / stream_chunk_errors. After MarkDone or
// MarkInterrupted, the counters are pinned so concurrent emit calls
// (success + failure) read the same values.
func (sc *StreamCapture) ChunkCountersSnapshot() (sent, errs int) {
	if sc == nil {
		return 0, 0
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.chunksSent, sc.chunkErrors
}

// Finalized reports whether the stream has reached MarkDone /
// MarkInterrupted. Once true, subsequent RecordChunkSent /
// RecordChunkError calls do not advance the snapshot — the
// counters are pinned at the finalization time so concurrent
// success + failure emit calls observe the same row.
func (sc *StreamCapture) Finalized() bool {
	if sc == nil {
		return false
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.finalized
}

// FinalFinishReason returns the most recent non-empty finish_reason
// observed for the current attempt ("stop", "length", "tool_calls",
// "end_turn", "max_tokens", …). Returns "" if no finish_reason has
// been observed yet or if no capture exists.
//
// 2026-08-23: introduced for the eof_without_done recovery path in
// domains/streaming/stream.go. Some upstreams (e.g. minimax) emit a
// terminal `choices[0].finish_reason` chunk and then close the TCP
// stream without sending the SSE-spec `data: [DONE]` sentinel. The
// bridge must NOT classify such an EOF as a stream interruption
// when finish_reason is already set, because the model has already
// declared the response complete. Without this signal, every minimax
// long-context chat request triggers survival retries that burn the
// 11-minute upstream-timeout budget.
func (sc *StreamCapture) FinalFinishReason() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.finalFinish
}

// UpstreamFinishReason returns the last genuine finish_reason the upstream
// sent on the current attempt, or "" when none was observed. Unlike
// FinalFinishReason it is not overwritten by interruption codes, so it stays
// readable after an answerless terminal was marked.
func (sc *StreamCapture) UpstreamFinishReason() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.upstreamFinish
}

// TextContentSnapshot returns the assistant text reconstructed from the
// deltas observed so far. Safe to call concurrently with the streaming
// goroutine — the read is guarded by sc.mu. Returns "" if the capture is
// nil or no delta text has been received yet.
//
// 2026-08-23: exposed so that the failure-row writer in
// domains/streaming/request_log_pipeline.go can persist the partial
// upstream output when a streaming request is interrupted mid-flight
// (eof_without_done, stream_timeout, client_disconnected, …). Without
// this getter, the failure row's response_body column is always NULL
// for streaming failures, which makes post-mortem analysis impossible.
func (sc *StreamCapture) TextContentSnapshot() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return string(sc.textContent)
}

// AnswerContentSnapshot returns the accumulated **final answer text only**
// (content + tool text, **no reasoning**). TextContentSnapshot keeps the
// reasoning block because auditors need to distinguish the two sections;
// callers that compare "did the model reply identically this time" must use
// this getter instead — reasoning differs on every turn even when the answer
// is byte-identical, which would defeat such a comparison.
//
// See the answerContent field comment for the incident that motivated it
// (2026-12-06, 211 session-loop-guard misfire).
func (sc *StreamCapture) AnswerContentSnapshot() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return string(sc.answerContent)
}

// PreviewSnapshot returns the first ~2 KiB of the raw SSE wire observed
// so far. Safe to call concurrently with the streaming goroutine.
// Returns "" if the capture is nil or no payload has been recorded.
func (sc *StreamCapture) PreviewSnapshot() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return string(sc.preview)
}

// RecordChunkError increments the chunks-failed counter. Called by
// streaming bridges when a chunk cannot be serialised or written
// to the client (e.g. broken pipe, conversion_error, EOF mid-frame).
func (sc *StreamCapture) RecordChunkError() {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.finalized {
		return
	}
	sc.chunkErrors++
}

// appendText appends s to textContent, truncating s if it would push the
// total beyond maxTextContentBytes. This guarantees strict adherence to the
// cap regardless of chunk size.
//
// The truncation is rune-aware: cutting in the middle of a multi-byte UTF-8
// sequence (e.g. Chinese / emoji) would produce invalid bytes that PostgreSQL
// rejects with SQLSTATE 22021, dropping the entire _request_logs row.  See
// incident 2026-06-11.
func (sc *StreamCapture) appendText(s string) {
	if s == "" {
		return
	}
	remaining := maxTextContentBytes - len(sc.textContent)
	if remaining <= 0 {
		return
	}
	if len(s) > remaining {
		s = safeTruncateUTF8(s, remaining)
	}
	sc.textContent = append(sc.textContent, s...)
	// Feed the incremental integrity observer the exact bytes that
	// landed in textContent, so the mid-stream rule and the final
	// completion-time rule see identical input.
	sc.notifyTextObserver(s)
}

// appendAnswer appends s to answerContent（**只收最终答案正文**，不含
// reasoning）。截断策略与 appendText 一致（rune-aware、总字节上限），
// 但**不喂完整性观察器** —— 完整性判据看的是含 reasoning 的完整文本。
//
// 用途：会话无进展守卫的「回复指纹」快道（见 answerContent 字段注释）。
func (sc *StreamCapture) appendAnswer(s string) {
	if s == "" {
		return
	}
	remaining := maxTextContentBytes - len(sc.answerContent)
	if remaining <= 0 {
		return
	}
	if len(s) > remaining {
		s = safeTruncateUTF8(s, remaining)
	}
	sc.answerContent = append(sc.answerContent, s...)
}

// safeTruncateUTF8 returns the longest valid-UTF-8 prefix of s whose byte
// length is <= limit.  Never returns an invalid byte sequence; may return ""
// when limit is smaller than the first rune.
func safeTruncateUTF8(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	cut := 0
	for i, r := range s {
		next := i + utf8.RuneLen(r)
		if next > limit {
			cut = i
			break
		}
		cut = next
	}
	return s[:cut]
}

func (sc *StreamCapture) ObservePayload(payload string, finishReason string, done bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if done && payload == "[DONE]" {
		if finishReason != "" {
			sc.finalFinish = finishReason
			if !isInterruptionCode(finishReason) {
				sc.upstreamFinish = finishReason
			}
		}
		sc.doneReceived = true
		return
	}
	if payload == "" {
		if finishReason != "" {
			sc.finalFinish = finishReason
			if !isInterruptionCode(finishReason) {
				sc.upstreamFinish = finishReason
			}
		}
		if done {
			sc.doneReceived = true
		}
		return
	}
	sc.chunkCount++
	elapsed := int(time.Since(sc.startTime).Milliseconds())
	if sc.firstChunkMs == 0 {
		sc.firstChunkMs = elapsed
	}
	sc.checksum = sha256.Sum256(append(sc.checksum[:], []byte(payload)...))
	if len(sc.preview) < 2048 {
		remaining := 2048 - len(sc.preview)
		if len(payload) > remaining {
			payload = safeTruncateUTF8(payload, remaining)
		}
		sc.preview = append(sc.preview, payload...)
	}
	// Capture reasoning chain and final answer with markers so downstream
	// auditors can distinguish the two sections. The reasoning block comes
	// first because reasoning models emit it before the final answer.
	reasoning := extractDeltaReasoningText(payload)
	if reasoning != "" {
		sc.appendText("<reasoning>\n")
		sc.appendText(reasoning)
		sc.appendText("\n</reasoning>\n")
	}
	text := extractDeltaText(payload)
	if text == "" {
		// Try Anthropic native format
		text = extractAnthropicDeltaText(payload)
	}
	if text != "" {
		sc.appendText(text)
	}
	toolText := extractDeltaToolText(payload)
	if toolText != "" {
		sc.appendText(toolText)
	}
	if finishReason != "" {
		sc.finalFinish = finishReason
		if !isInterruptionCode(finishReason) {
			sc.upstreamFinish = finishReason
		}
	}
	if done {
		sc.doneReceived = true
	}
}

func (sc *StreamCapture) ObserveUsage(promptTokens, completionTokens, cacheRead, cacheWrite *int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if promptTokens != nil {
		sc.promptTokens = promptTokens
	}
	if completionTokens != nil {
		sc.completionTokens = completionTokens
	}
	if cacheRead != nil {
		sc.cacheReadTokens = cacheRead
	}
	if cacheWrite != nil {
		sc.cacheWriteTokens = cacheWrite
	}
}

// CurrentAttemptUsage returns only usage observed on the active upstream leg.
// It intentionally excludes banked continuation legs so each transport
// attempt can be persisted without multiplying the same usage across rows.
type CurrentAttemptUsage struct {
	PromptTokens, CompletionTokens, CacheReadTokens, CacheWriteTokens *int
}

func (sc *StreamCapture) CurrentAttemptUsage() CurrentAttemptUsage {
	if sc == nil {
		return CurrentAttemptUsage{}
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	copyInt := func(v *int) *int {
		if v == nil {
			return nil
		}
		n := *v
		return &n
	}
	return CurrentAttemptUsage{copyInt(sc.promptTokens), copyInt(sc.completionTokens), copyInt(sc.cacheReadTokens), copyInt(sc.cacheWriteTokens)}
}

// ObserveCacheWriteSplit records the vendor's TTL-tier breakdown of the cache
// WRITE tokens (Anthropic ephemeral_5m/1h; OpenAI ttl_30m/12h). Monitoring
// only: the ledger keeps the read/write totals, the split is for observability
// (SummaryAsMap keys cache_write_ttl_short_tokens / cache_write_ttl_long_tokens).
func (sc *StreamCapture) ObserveCacheWriteSplit(short, long *int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if short != nil {
		sc.cacheWriteTTLShort = short
	}
	if long != nil {
		sc.cacheWriteTTLLong = long
	}
}

// ObserveMultimodalTokens records multimodal token usage (reasoning, image,
// audio, video) from vendor usage details. P2-B (2026-11-23): wires up the
// IR → usage → capture → telemetry chain documented in ir/response.go:454-513.
func (sc *StreamCapture) ObserveMultimodalTokens(reasoning, image, audio, video *int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if reasoning != nil {
		sc.reasoningTokens = reasoning
	}
	if image != nil {
		sc.imageTokens = image
	}
	if audio != nil {
		sc.audioTokens = audio
	}
	if video != nil {
		sc.videoTokens = video
	}
}

func (sc *StreamCapture) MarkInterruptedWithReason(finishReason string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.interrupted = true
	sc.finalized = true
	if finishReason != "" {
		sc.finalFinish = finishReason
		if isInterruptionCode(finishReason) {
			sc.attemptInterruption = finishReason
		}
		if sc.supplierTimeoutReason == "" && isSupplierTimeoutCode(finishReason) {
			sc.supplierTimeoutReason = finishReason
		}
	}
}

func (sc *StreamCapture) MarkDone() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.doneReceived = true
	sc.finalized = true
}

func (sc *StreamCapture) MarkStreamError() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.interrupted = true
	sc.finalized = true
}

// Link layer event types
const (
	EventTypeCredentialSwitch = "credential_switch" // Credential switched during stream
	EventTypePoolStateChange  = "pool_state_change" // Pool state changed
	EventTypeFailover         = "failover"          // Failover to next candidate
	EventTypeGracePeriod      = "grace_period"      // Grace period event
	EventTypeTunnelStatus     = "tunnel_status"     // NPS tunnel status
)

// EmitCredentialSwitch emits a credential switch event.
func EmitCredentialSwitch(sink Sink, requestID string, fromCred, toCred int, reason string, chunkCount int) {
	if sink == nil {
		return
	}
	event := Event{
		RequestID:      requestID,
		Timestamp:      time.Now(),
		EventType:      EventTypeCredentialSwitch,
		FromCredential: fromCred,
		ToCredential:   toCred,
		Reason:         reason,
		ChunkCount:     chunkCount,
	}
	sink.Emit(context.Background(), event)
	slog.Info("audit: credential switch",
		"event", EventTypeCredentialSwitch,
		"request_id", requestID,
		"from_credential", fromCred,
		"to_credential", toCred,
		"reason", reason,
		"chunk_count", chunkCount,
	)
}

// EmitPoolStateChange emits a pool state change event.
func EmitPoolStateChange(sink Sink, poolKey string, fromState, toState string, failCount int) {
	if sink == nil {
		return
	}
	event := Event{
		RequestID: fmt.Sprintf("pool-%d", time.Now().UnixMilli()),
		Timestamp: time.Now(),
		EventType: EventTypePoolStateChange,
		FromState: fromState,
		ToState:   toState,
		Reason:    fmt.Sprintf("failures=%d", failCount),
	}
	sink.Emit(context.Background(), event)
	slog.Info("audit: pool state change",
		"event", EventTypePoolStateChange,
		"pool_key", poolKey,
		"from_state", fromState,
		"to_state", toState,
		"fail_count", failCount,
	)
}

// EmitFailover emits a failover event.
func EmitFailover(sink Sink, requestID string, fromCred, toCred int, reason string) {
	if sink == nil {
		return
	}
	event := Event{
		RequestID:      requestID,
		Timestamp:      time.Now(),
		EventType:      EventTypeFailover,
		FromCredential: fromCred,
		ToCredential:   toCred,
		Reason:         reason,
	}
	sink.Emit(context.Background(), event)
	slog.Info("audit: failover",
		"event", EventTypeFailover,
		"request_id", requestID,
		"from_credential", fromCred,
		"to_credential", toCred,
		"reason", reason,
	)
}

// BankCurrentUsage folds the finished upstream leg's last-known usage into
// the continuation bank and clears the live fields so the next leg starts
// from zero. Replace-semantics inside one leg are preserved; across legs the
// values SUM (each leg is a separately billed upstream call). No-op when the
// finished leg never reported usage.
func (sc *StreamCapture) BankCurrentUsage() {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.promptTokens != nil {
		sc.bankedPromptTokens += *sc.promptTokens
		sc.promptTokens = nil
	}
	if sc.completionTokens != nil {
		sc.bankedCompletionTokens += *sc.completionTokens
		sc.completionTokens = nil
	}
}

func (sc *StreamCapture) SummaryAsMap() map[string]any {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	m := map[string]any{
		"stream_chunk_count":   sc.chunkCount,
		"stream_chunks_sent":   sc.chunksSent,
		"stream_done_received": sc.doneReceived,
		"stream_interrupted":   sc.interrupted,
	}
	if sc.chunkCount > 0 {
		m["stream_first_chunk_ms"] = sc.firstChunkMs
		m["response_checksum"] = hex.EncodeToString(sc.checksum[:])
	}
	if len(sc.preview) > 0 {
		m["response_preview"] = string(sc.preview)
	}
	if len(sc.textContent) > 0 {
		m["stream_text_content"] = string(sc.textContent)
	}
	if sc.finalFinish != "" {
		// 2026-06-19 T-NEW-7: stop overloading failure_detail_code with the
		// upstream finish_reason. The capture used to publish the
		// finish_reason under "failure_detail_code" for BOTH success and
		// failure rows, which made the admin UI show "失败详情: tool_calls"
		// for a perfectly normal 200 OK tool-call response. We now:
		//   - always emit upstream_finish_reason (the SOLE home for the
		//     upstream finish_reason, populated for success AND failure).
		//   - emit failure_detail_code only when the value is a known
		//     interruption/failure code (i.e. when MarkInterruptedWithReason
		//     or classifyStreamInterruption put it there). For the common
		//     "successful stream ended with stop/tool_calls/length" case,
		//     failure_detail_code is intentionally left absent.
		//
		// ★ 2026-12-29（12h 修订审计轮）★：**复核结论＝不改口径**。
		//	★ 本轮曾把本块改成「优先用本次尝试的结束原因」（★ 担心
		//	failure_detail_code 落在成功行上、读起来自相矛盾 ★）⇒ 被既有契约
		//	测试 TestStreamCapture_Reset_PreservesFinalFinish 判红 ⇒ 复核后
		//	**回退**：该口径是**刻意**的 ⇒ ★ failure_detail_code 是**请求级**
		//	「第一次终态失败证据」（★ supplierTimeoutReason 优先于
		//	attemptInterruption ★ ⇒ 后来的 client_cancel 不会顶掉先前那次
		//	first_byte_timeout ★）⇒ 断连探针据此把「供应商侧超时」与
		//	「客户端主动取消」区分开。★ scope 差异是设计而非缺陷 ★：
		//	- upstream_finish_reason：★ 最近一次写入的结束原因 ★（成功重试会
		//	  覆盖成 "stop"）；
		//	- failure_detail_code：★ 请求级第一次终态失败证据 ★（跨尝试保留）；
		//	- stream_interrupted：★ 最后一次尝试是否中断 ★（Reset 会清）。
		m["upstream_finish_reason"] = sc.finalFinish
		if sc.supplierTimeoutReason != "" {
			m["failure_detail_code"] = sc.supplierTimeoutReason
		} else if sc.attemptInterruption != "" {
			m["failure_detail_code"] = sc.attemptInterruption
		} else if isInterruptionCode(sc.finalFinish) {
			m["failure_detail_code"] = sc.finalFinish
		}
	}
	if sc.promptTokens != nil {
		m["prompt_tokens"] = *sc.promptTokens
	}
	if sc.completionTokens != nil {
		m["completion_tokens"] = *sc.completionTokens
	}
	// Continuation legs (P0-3): banked usage from finished legs sums with the
	// final leg's live values. A bank entry always wins the emit because it
	// means at least two upstream calls were billed inside this capture.
	if sc.bankedPromptTokens > 0 || sc.bankedCompletionTokens > 0 {
		pt, ct := sc.bankedPromptTokens, sc.bankedCompletionTokens
		if sc.promptTokens != nil {
			pt += *sc.promptTokens
		}
		if sc.completionTokens != nil {
			ct += *sc.completionTokens
		}
		if pt > 0 {
			m["prompt_tokens"] = pt
		}
		if ct > 0 {
			m["completion_tokens"] = ct
		}
	}
	if sc.cacheReadTokens != nil {
		m["cache_read_tokens"] = *sc.cacheReadTokens
	}
	if sc.cacheWriteTokens != nil {
		m["cache_write_tokens"] = *sc.cacheWriteTokens
	}
	if sc.cacheWriteTTLShort != nil {
		m["cache_write_ttl_short_tokens"] = *sc.cacheWriteTTLShort
	}
	if sc.cacheWriteTTLLong != nil {
		m["cache_write_ttl_long_tokens"] = *sc.cacheWriteTTLLong
	}
	// P2-B (2026-11-23): 输出多模态 token 到 summary map，接通到 telemetry。
	if sc.reasoningTokens != nil {
		m["reasoning_tokens"] = *sc.reasoningTokens
	}
	if sc.imageTokens != nil {
		m["image_tokens"] = *sc.imageTokens
	}
	if sc.audioTokens != nil {
		m["audio_tokens"] = *sc.audioTokens
	}
	if sc.videoTokens != nil {
		m["video_tokens"] = *sc.videoTokens
	}
	if sc.InputTokens != nil {
		m["input_tokens"] = *sc.InputTokens
	}
	if sc.OutputTokens != nil {
		m["output_tokens"] = *sc.OutputTokens
	}
	if sc.HasThinking {
		m["has_thinking"] = true
		m["thinking_blocks_n"] = sc.ThinkingBlocksN
	}
	if sc.ModelMismatch {
		m["model_mismatch"] = true
	}
	if sc.respModel != "" {
		m["resp_model"] = sc.respModel
	}
	// 2026-06-19 quality fix mode (017_quality_fix_mode.sql): surface
	// the stream-collected quality signals so emitTelemetry can persist
	// them on the request_log row. quality_flags and quality_score
	// are scalar; quality_fix_actions is JSONB-as-string (decoded
	// back into the structured column on the consumer side).
	if len(sc.QualityFlags) > 0 {
		m["quality_flags"] = sc.QualityFlags
	}
	if len(sc.QualityFixActions) > 0 {
		m["quality_fix_actions"] = string(sc.QualityFixActions)
	}
	if sc.QualityScore != nil {
		m["quality_score"] = *sc.QualityScore
	}
	// 2026-06-23: structured tool_calls from streaming (migration 042).
	// Emit as JSONB-compatible array for persistence in _request_logs.tool_calls.
	// r1028b: Responses-bridge renumbering leaves nil pads at index 0
	// (message slot). Drop them so session_bodies does not look like
	// MiniMax phantom tool_calls after the wire already stripped them.
	if len(sc.ToolCalls) > 0 {
		compact := make([]map[string]any, 0, len(sc.ToolCalls))
		for _, tc := range sc.ToolCalls {
			if tc == nil {
				continue
			}
			compact = append(compact, tc)
		}
		if len(compact) > 0 {
			m["tool_calls"] = compact
		}
	}
	// 2026-08-19: surface every discard event the survival / recovery /
	// empty-gate paths recorded. The audit upsert pipeline forwards this
	// into _request_logs_hot.discard_events JSONB so post-mortem SQL can
	// answer "which attempts were dropped, and why" without joining the
	// application log.
	if len(sc.DiscardEvents) > 0 {
		m["discard_events"] = sc.DiscardEvents
	}
	return m
}

type EventBuilder struct {
	event Event
}

func NewEvent() *EventBuilder {
	now := time.Now()
	return &EventBuilder{
		event: Event{
			RequestID: fmt.Sprintf("go-%d-%s", now.UnixMilli(), randomHex(8)),
			Timestamp: now,
		},
	}
}

func (b *EventBuilder) RequestID(id string) *EventBuilder     { b.event.RequestID = id; return b }
func (b *EventBuilder) ClientModel(m string) *EventBuilder    { b.event.ClientModel = m; return b }
func (b *EventBuilder) OutboundModel(m string) *EventBuilder  { b.event.OutboundModel = m; return b }
func (b *EventBuilder) ResolutionPath(p string) *EventBuilder { b.event.ResolutionPath = p; return b }
func (b *EventBuilder) CanonicalName(n string) *EventBuilder  { b.event.CanonicalName = n; return b }
func (b *EventBuilder) DecisionTrace(t any) *EventBuilder     { b.event.DecisionTrace = t; return b }
func (b *EventBuilder) IdentityHash(h string) *EventBuilder   { b.event.IdentityHash = h; return b }
func (b *EventBuilder) ClientProfile(p string) *EventBuilder  { b.event.ClientProfile = p; return b }
func (b *EventBuilder) Stream(s bool) *EventBuilder           { b.event.Stream = s; return b }
func (b *EventBuilder) Provider(id int) *EventBuilder         { b.event.ProviderID = id; return b }
func (b *EventBuilder) Credential(id int) *EventBuilder       { b.event.CredentialID = id; return b }
func (b *EventBuilder) Success(s bool) *EventBuilder          { b.event.Success = s; return b }
func (b *EventBuilder) ErrorKind(k string) *EventBuilder      { b.event.ErrorKind = k; return b }
func (b *EventBuilder) FailureStage(s string) *EventBuilder   { b.event.FailureStage = s; return b }
func (b *EventBuilder) Tokens(p, c int) *EventBuilder {
	b.event.PromptTokens = p
	b.event.CompletionToken = c
	return b
}
func (b *EventBuilder) Cost(usd float64) *EventBuilder       { b.event.CostUSD = usd; return b }
func (b *EventBuilder) TransformRule(r string) *EventBuilder { b.event.TransformRule = r; return b }
func (b *EventBuilder) TenantID(id string) *EventBuilder     { b.event.TenantID = id; return b }
func (b *EventBuilder) ApplicationID(id int) *EventBuilder   { b.event.ApplicationID = id; return b }
func (b *EventBuilder) APIKeyID(id int) *EventBuilder        { b.event.APIKeyID = id; return b }

func (b *EventBuilder) Latency(d time.Duration) *EventBuilder {
	b.event.LatencyMs = int(d.Milliseconds())
	return b
}

func (b *EventBuilder) RequestChecksum(body []byte) *EventBuilder {
	h := sha256.Sum256(body)
	b.event.RequestChecksum = hex.EncodeToString(h[:])
	return b
}

func (b *EventBuilder) StreamMetrics(sc *StreamCapture) *EventBuilder {
	if sc == nil {
		return b
	}
	count, ttfb, done, interrupted, _ := sc.Snapshot()
	b.event.StreamChunkCount = count
	b.event.StreamTTFBMs = ttfb
	b.event.StreamDone = done
	b.event.StreamInterrupted = interrupted
	return b
}

func (b *EventBuilder) Build() Event {
	if b.event.LatencyMs == 0 {
		b.event.LatencyMs = int(time.Since(b.event.Timestamp).Milliseconds())
	}
	return b.event
}

type Sink interface {
	Emit(ctx context.Context, event Event)
	// Write/Close 用于 BatchWriter（domains/hooks/audit/batch_writer.go）
	// 单次事件 emit 默认走 Write([]*Event{event}) / Close 走 no-op。
	Write(events []*Event) error
	Close() error
}

type LogSink struct{}

// Write 适配 BatchWriter 批量调用：逐条调用 Emit。
func (s *LogSink) Write(events []*Event) error {
	for _, e := range events {
		if e == nil {
			continue
		}
		s.Emit(context.Background(), *e)
	}
	return nil
}

// Close LogSink 不需要释放资源。
func (s *LogSink) Close() error { return nil }

func (s *LogSink) Emit(_ context.Context, event Event) {
	// Handle link layer events separately
	if event.EventType != "" {
		attrs := []any{
			"audit", "link",
			"event_type", event.EventType,
			"timestamp", event.Timestamp,
		}
		if event.RequestID != "" {
			attrs = append(attrs, "request_id", event.RequestID)
		}
		if event.FromCredential > 0 {
			attrs = append(attrs, "from_credential", event.FromCredential)
		}
		if event.ToCredential > 0 {
			attrs = append(attrs, "to_credential", event.ToCredential)
		}
		if event.Reason != "" {
			attrs = append(attrs, "reason", event.Reason)
		}
		if event.ChunkCount > 0 {
			attrs = append(attrs, "chunk_count", event.ChunkCount)
		}
		if event.FromState != "" {
			attrs = append(attrs, "from_state", event.FromState)
		}
		if event.ToState != "" {
			attrs = append(attrs, "to_state", event.ToState)
		}
		slog.Info("audit: link event", attrs...)
		return
	}

	// Handle request events
	attrs := []any{
		"audit", "request",
		"request_id", event.RequestID,
		"model", event.ClientModel,
		"outbound", event.OutboundModel,
		"provider", event.ProviderID,
		"credential", event.CredentialID,
		"latency_ms", event.LatencyMs,
		"success", event.Success,
	}
	if event.ErrorKind != "" {
		attrs = append(attrs, "error_kind", event.ErrorKind)
	}
	if event.Stream {
		attrs = append(attrs, "stream_chunks", event.StreamChunkCount, "stream_ttfb_ms", event.StreamTTFBMs)
	}
	if event.PromptTokens > 0 || event.CompletionToken > 0 {
		attrs = append(attrs, "prompt_tokens", event.PromptTokens, "completion_tokens", event.CompletionToken)
	}
	slog.Info("audit: request completed", attrs...)
}

type MultiSink struct {
	sinks []Sink
}

func NewMultiSink(sinks ...Sink) *MultiSink {
	return &MultiSink{sinks: sinks}
}

// Write 适配 BatchWriter 批量调用：逐条调用 Emit。
func (m *MultiSink) Write(events []*Event) error {
	for _, e := range events {
		if e == nil {
			continue
		}
		m.Emit(context.Background(), *e)
	}
	return nil
}

// Close 关闭所有底层 sink。
func (m *MultiSink) Close() error {
	for _, s := range m.sinks {
		_ = s.Close()
	}
	return nil
}

func (m *MultiSink) Emit(ctx context.Context, event Event) {
	for _, s := range m.sinks {
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("audit sink panic", "error", r)
				}
			}()
			s.Emit(ctx, event)
		}()
	}
}

type JSONSink struct {
	mu     sync.Mutex
	lastN  []Event
	maxLen int
}

func NewJSONSink(maxLen int) *JSONSink {
	if maxLen <= 0 {
		maxLen = 1000
	}
	return &JSONSink{maxLen: maxLen}
}

func (j *JSONSink) Emit(_ context.Context, event Event) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lastN = append(j.lastN, event)
	if len(j.lastN) > j.maxLen {
		trimmed := make([]Event, j.maxLen)
		copy(trimmed, j.lastN[len(j.lastN)-j.maxLen:])
		j.lastN = trimmed
	}
}

// Write 适配 BatchWriter 批量调用：逐条 Emit。
func (j *JSONSink) Write(events []*Event) error {
	for _, e := range events {
		if e == nil {
			continue
		}
		j.Emit(context.Background(), *e)
	}
	return nil
}

// Close JSONSink 不需要释放资源。
func (j *JSONSink) Close() error { return nil }

func (j *JSONSink) Recent(n int) []Event {
	j.mu.Lock()
	defer j.mu.Unlock()
	if n > len(j.lastN) {
		n = len(j.lastN)
	}
	out := make([]Event, n)
	copy(out, j.lastN[len(j.lastN)-n:])
	return out
}

func (j *JSONSink) RecentJSON(n int) []byte {
	events := j.Recent(n)
	data, err := json.Marshal(events)
	if err != nil {
		return []byte(`[]`)
	}
	return data
}

func (j *JSONSink) Count() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.lastN)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func ComputeRequestChecksum(model string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(model))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func MessageDigest(messages []byte) (checksum string, preview string) {
	h := sha256.New()
	h.Write(messages)
	checksum = hex.EncodeToString(h.Sum(nil))

	var msgs []map[string]json.RawMessage
	if json.Unmarshal(messages, &msgs) != nil {
		if len(messages) > 200 {
			preview = safeTruncateUTF8(string(messages), 200)
		} else {
			preview = string(messages)
		}
		return
	}

	start := len(msgs) - 4
	if start < 0 {
		start = 0
	}
	var parts []string
	for i := start; i < len(msgs); i++ {
		raw, _ := json.Marshal(msgs[i])
		s := string(raw)
		if len(s) > 200 {
			s = safeTruncateUTF8(s, 200)
		}
		parts = append(parts, s)
	}
	preview = strings.Join(parts, "\n")
	if len(preview) > 4096 {
		preview = safeTruncateUTF8(preview, 4096)
	}
	return
}

// extractDeltaReasoningText returns the reasoning chain text from a streaming
// delta. Reasoning models (DeepSeek-R1, Qwen3-Thinking, etc.) emit their
// chain-of-thought in `delta.reasoning_content` (separate from the final
// answer in `delta.content`). Without this helper, the audit row would
// capture only the final answer, losing the reasoning trace entirely.
func extractDeltaReasoningText(payload string) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return ""
	}
	choicesRaw, ok := obj["choices"]
	if !ok {
		return ""
	}
	var choices []map[string]any
	if err := json.Unmarshal(choicesRaw, &choices); err != nil || len(choices) == 0 {
		return ""
	}
	delta, ok := choices[0]["delta"].(map[string]any)
	if !ok {
		return ""
	}
	reasoning, _ := delta["reasoning_content"].(string)
	return reasoning
}

func extractDeltaText(payload string) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return ""
	}
	choicesRaw, ok := obj["choices"]
	if !ok {
		return ""
	}
	var choices []map[string]any
	if err := json.Unmarshal(choicesRaw, &choices); err != nil || len(choices) == 0 {
		return ""
	}
	delta, ok := choices[0]["delta"].(map[string]any)
	if !ok {
		return ""
	}
	content, _ := delta["content"].(string)
	return content
}

// extractAnthropicDeltaText extracts text from Anthropic native SSE format.
// Anthropic streams use {"type":"content_block_delta","text":"..."} format
// instead of OpenAI's choices[].delta.content structure.
func extractAnthropicDeltaText(payload string) string {
	var obj map[string]any
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return ""
	}
	// Check if this is an Anthropic content_block_delta event
	eventType, _ := obj["type"].(string)
	if eventType == "content_block_delta" {
		text, _ := obj["text"].(string)
		return text
	}
	return ""
}

// extractDeltaToolText returns the concatenated arguments of tool_calls in a
// streaming delta. Function-calling responses (e.g. minimax-m3) emit
// `delta.tool_calls[].function.arguments` across multiple chunks; without this
// the reconstructed response_body would be empty for those requests.
func extractDeltaToolText(payload string) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return ""
	}
	choicesRaw, ok := obj["choices"]
	if !ok {
		return ""
	}
	var choices []map[string]any
	if err := json.Unmarshal(choicesRaw, &choices); err != nil || len(choices) == 0 {
		return ""
	}
	delta, ok := choices[0]["delta"].(map[string]any)
	if !ok {
		return ""
	}
	raw, ok := delta["tool_calls"]
	if !ok {
		return ""
	}
	arr, ok := raw.([]any)
	if !ok {
		return ""
	}
	var b strings.Builder
	for i, item := range arr {
		call, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn, ok := call["function"].(map[string]any)
		if !ok {
			continue
		}
		if i == 0 {
			if name, _ := fn["name"].(string); name != "" {
				b.WriteString("[tool:")
				b.WriteString(name)
				b.WriteString("] ")
			}
		}
		if args, _ := fn["arguments"].(string); args != "" {
			b.WriteString(args)
		}
	}
	return b.String()
}
