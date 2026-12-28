package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/attachments"    //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/authentication" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"    //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/compression"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/session"                       //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"           //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/modelattr"
	gwtrace "github.com/kaixuan/llm-gateway-go/internal/trace"
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/modelname"
	agenttelemetry "github.com/kaixuan/llm-gateway-go/telemetry" //nolint:depguard // aliased: system-prompt extractor for agent fallback (avoids clash with /domains/hooks/observability/telemetry)
)

// jsonMarshal is a local alias used by auto_route.go to avoid pulling
// encoding/json into the test hot path. (encoding/json is already imported
// transitively through other helpers.)
func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

// RequestLogContext caches request facts across handler lifecycle stages
// (auth, body read, routing, upstream, response) so every exit path emits
// a complete _request_logs row with user/application correlation.
type RequestLogContext struct {
	releaseAdmission atomic.Pointer[func()]
	handler          *ChatHandler
	RequestID        string

	// terminalKind guards the captured kind for the lifetime of the
	// request once a winner has claimed the terminal transition.
	// Read via TerminalKind() while holding terminalMu (RLock).
	// 2026-07-28 §10 Step 2: support richer terminal classification
	// (success/failure/disconnect) for downstream logs/audit.
	terminalMu    sync.RWMutex
	terminalKind  string
	terminalEntry *telemetry.RequestLogEntry
	// ClientRequestID is the X-Request-Id the client supplied, if any.
	// Persisted into _request_logs.client_request_id for debug /
	// cross-system tracing. Distinct from RequestID (the server-generated
	// UUID that is the primary audit key) so client retries that reuse
	// the same id do not collapse into one row.
	ClientRequestID string
	// RequestClass / DueAt carry the V6-W1.6 R8 request class
	// (immediate|scheduled, from X-Gw-Due-At) so BOTH the initial
	// _request_logs_hot row and the completion UPDATE persist it
	// (migration 608). Set next to parseDispatchDueAt in each protocol
	// handler; empty RequestClass or zero DueAt means immediate.
	RequestClass string
	DueAt        time.Time
	StartTime    time.Time
	Request      *http.Request
	Session      *session.Session

	// ProvisionalSessionID is the auto-generated session id that the
	// handler attaches to early-failure branches via
	// applyProvisionalGatewaySessionHeader. It is recorded so that
	// sub-functions (notably serveWithExecutor) can recover the same
	// id without re-running ensureSessionID, which would otherwise
	// leak a different id on every helper invocation.
	ProvisionalSessionID string

	KeyInfo *authentication.KeyInfo
	Body    []byte
	// PromptTokensEstimate is the receipt-time estimate of the original client
	// body. It is telemetry-only: compression uses the assembled outbound body
	// after session delta-append and prior summaries have been applied.
	PromptTokensEstimate *int
	// These fields are retained for telemetry compatibility. The receipt-time
	// preflight no longer compresses because the provider context window is not
	// known until candidates are resolved; candidate-aware compression is recorded
	// by the executor/session compression metadata.
	PreflightCompressedTokens    *int
	PreflightCompressedPostBytes *int
	ClientModel                  string
	OutboundModel                string
	EndUser                      string
	ProviderID                   *int
	CredentialID                 *int
	ResponseBody                 []byte

	// v2.0 auto-route fields (populated when model="auto" was used)
	IsAutoRequest  bool
	TaskType       string
	WorkType       string // X-Gw-Work-Type header (ACC work type key)
	AutoProfile    string
	AutoDecision   []byte // serialised autoRouteDecision JSON
	AutoConfidence float64
	AutoSignals    autoroute.ClassificationSignals

	// 2026-09-29 X-Gw-Test-Mode (see auto_route.go). Empty value is the
	// production default ("live"); non-empty values are the test-mode
	// tokens (mock / auto-only / other-only).
	//
	// NOT persisted: _request_logs has no test_mode column, so this stays
	// in-process only. Operators filter internal test traffic with
	// `WHERE error_kind NOT LIKE '%_mock'` — that column IS written, by
	// recordMockRequestLog on the mock short-circuit path. Do not write
	// comments here claiming a test_mode column until the migration lands.
	TestMode string

	// D5: model-level fallback list. The canonical model names from the
	// auto-route CandidatesTop3, EXCLUDING the already-chosen winner. Used by
	// the handler's Exhausted path to retry a non-streaming request against the
	// next-best model when every credential for the chosen model is exhausted.
	// Kept as a plain []string (not the full decision) so the hot path doesn't
	// need to unmarshal the JSONB decision to read it.
	AutoFallbackModels []string

	// AutoReselectModels is the **wide** zero-candidate reselect ladder:
	// canonical model names (hottest first) that are plausibly routable
	// right now, excluding the already-chosen winner.
	//
	// It is deliberately separate from AutoFallbackModels:
	//   - AutoFallbackModels = the dispatch-level model-change ladder
	//     (tier chain, else the 3-candidate audit view) — it drives a
	//     *retry on failure*;
	//   - AutoReselectModels = the wide routable ladder (index snapshot ∩
	//     live availability, NOT the 48h hot list) — it drives a
	//     *re-selection when the chosen model has NO candidate at all*,
	//     which happens before dispatch ever runs.
	//
	// See autoroute/reselect.go and domains/streaming/auto_route_reselect.go.
	AutoReselectModels []string

	// v3 (2026-06-19) session-level outbound body fields.
	// Populated by SessionCompressor.Prepare when it rewrites bodyBytes.
	// All nil when the session compressor was not active.
	OutboundBody              []byte
	OutboundMsgCount          *int
	OutboundTokenEst          *int
	OutboundMsgHashes         []byte // JSON [{index, sha256}]
	OutboundStrategy          string // compression_strategy value (e.g. "delta_append")
	OutboundSummaryMarker     string
	OutboundWindowTriggered   string
	OutboundTokenBand         string
	OutboundPriorLayerTokens  int
	OutboundCompressionReason string
	// OutboundProvenance (R35, 2026-09-17 audit P0-1) carries the original→
	// compressed/sanitized provenance write-through: a pre-merged JSON object
	// with alignment_map / sanitize_message_refs / window_source keys, folded
	// into _request_logs.compression_meta (and thence sessions_v2 metadata via
	// the mirror whitelist, which already knows these keys). Without this the
	// V2 read path (applyCompressionMeta) read keys no writer ever produced.
	// Size-capped at the producer (see buildOutboundProvenance).
	OutboundProvenance []byte

	ErrCode string
	ErrMsg  string

	// FailureDetailOverride 让**同一类失败的不同成因**在明细码上可区分。
	//
	// ★ 为什么需要它（2026-11-17 节点状态漂移审计 D-new）：网关的限流闸有
	//   **两道**（请求数闸 RPM / token 预算闸 TPM），两者的 error_kind 都是
	//   "rate_limit_exceeded" ⇒ 明细码都被 mapGatewayErrorToDetail 压成
	//   "gw_rpm_exceeded" ⇒ 运维从库里**无法区分**「这把 key 请求太多」与
	//   「这把 key 单个请求太大」，而两者的处置完全不同（提 RPM 配额 vs 提
	//   TPM 配额 / 让客户端分片）。
	//
	// ★ 为什么**不改** error_kind：error_kind 是会话腿 request_status 投影的
	//   输入（error_kind IN ('rate_limit_exceeded','key_throttled') ⇒
	//   'rate_limited'，见 db/request_logs_view_schema.go sessionRequestStatusExpr
	//   与迁移 824）⇒ 改它的取值要连带改视图表达式（Go 镜像体 + 迁移 + embeddata
	//   副本 + runner 注册四处投递），且会让历史行与新行口径不一致。
	//   本字段**只**覆盖 failure_detail_code ⇒ error_kind / request_status /
	//   所有既有计数**零变化**，只有明细码变得可区分。
	//
	// ★ 词表单一事实源不变：覆盖值必须由 mapGatewayErrorToDetail 产出
	//   （见 rateLimitDetailCode）⇒ "gw_tpm_exceeded" 这条臂与前端标签都是
	//   既有的（前端 locales 的 requests.gwErrorKind.gw_tpm_exceeded），
	//   本次只是**接线**，不是新增词表。
	FailureDetailOverride string

	// 2026-07-15: 请求性质维度（侧表 request_context_attrs 消费）。
	// 这些字段是最佳努力存储，权威 turn_no 用 ROW_NUMBER 派生查询。
	AttemptNo   int    // 网关 failover 轮次（≥1）
	IsRetry     bool   // 客户端重试 / follow-up（FollowUpDepth > 0 或 client_request_id 重复）
	TurnNo      int    // 会话内轮次（best-effort，由 session 已知请求计数取）
	OriginStage string // self_check/node_probe/system_health/business/probe_*

	// 2026-08-06: 父子关联维度。Set from the X-Gw-Parent-Request-Id and
	// X-Gw-Source-Actor headers at handler entry (admin/auto_title_generator.go
	// forwards them on its loopback LLM call). Flow into
	// _request_logs_hot.parent_request_id / origin_actor so operators can SQL
	// JOIN child ↔ parent and filter "all rows emitted by the auto-title
	// generator".
	ParentRequestID string // user request_id that triggered this loopback
	OriginActor     string // emitting component, e.g. "auto-title-generator"

	// 2026-07-17: 同步探测 hold 维度。executor 进入 no_candidate 分支时
	// 通过 OnProbeHoldStart/End 回调更新这三个字段；_request_logs 写入时
	// 可序列化进 attachment JSON 用于运维追查。
	ProbeHoldStartedAt  *time.Time // hold 开始时刻（探针进入）
	ProbeHoldDurationMs int        // hold 总毫秒（OnProbeHoldEnd 计算）
	ProbeHoldRecovered  bool       // hold 结束时是否至少一个候选恢复

	// 2026-06-19 quality fix mode (017_quality_fix_mode.sql).
	// QualityFlags accumulates detected issues across the response
	// post-processing pass. QualityFixActions is the JSON-encoded
	// per-flag action summary written by relay/tool_call_quality.go.
	// QualityScore is the 0..1 score from computeScore; nil when the
	// provider is in 'off' mode. Streaming path appends to QualityFlags
	// incrementally as each delta chunk is processed.
	QualityFlags      []string
	QualityFixActions []byte
	QualityScore      *float64

	// 2026-06-30: 上游错误诊断字段 (migration 320)
	UpstreamStatusCode *int
	ClientTimeout      bool
	ClientEndpoint     string
	StreamChunkErrors  int
	StreamChunksSent   int
	streamChunkErrors  atomic.Int64
	streamChunksSent   atomic.Int64

	// 2026-10-16: 客户端实收 HTTP 状态码。网关自造失败（鉴权/额度/会话/
	// 策略/内部错误）根本不经过上游，UpstreamStatusCode 恒为 nil，下游
	// （session v2 镜像、lite sink）只能退回字面 500，于是 401 鉴权失败
	// 全部以 status_code=500 落库。nil = 该出口没有记录实收状态，下游必须
	// 走自己的推导；**不代表 500**。见 SetClientStatus。
	ClientStatusCode *int

	// 2026-07-01: 附件元数据字段 (migration 325)
	// 存储从请求体中提取的 base64/data-URI 附件元数据，写入 _request_logs.attachments JSONB。
	Attachments []attachments.AttachmentMetadata

	// RoutingTracker (2026-07-20) 记录所有路由轮次，供 buildEntry 写入
	// _request_logs.routing_attempts。nil 表示不追踪（旧路径/降级）。
	RoutingTracker *executors.RoutingAttemptsTracker

	// V3.1 dispatch queue timestamps (from ExecuteResult / ExecuteError after
	// Pipeline.Submit). Applied onto RequestLogEntry in buildEntry so both
	// success and failure rows persist T0–T9 when the V2 pipeline ran.
	T0ArrivedAt       *time.Time
	T1TotalEnqueuedAt *time.Time
	T2TotalDequeuedAt *time.Time
	T3ModelEnqueuedAt *time.Time
	T4ModelDequeuedAt *time.Time
	T5CredEnqueuedAt  *time.Time
	T6CredDequeuedAt  *time.Time
	T7ForwardStartAt  *time.Time
	T8ResponseStartAt *time.Time
	T9ResponseEndAt   *time.Time

	// 2026-07-25: 请求/响应体大小（用于 Redis 实时统计和看板展示）
	RequestBodySize  int
	ResponseBodySize int

	// StreamCapture (2026-07-28 §5.5) is the single source of truth
	// for stream_chunks_sent / stream_chunk_errors. The executor
	// stores it on the log context so BuildFailureEntry and the
	// success-path emit read the same numbers; StreamCapture pins the
	// counters at MarkDone / MarkInterrupted, so concurrent emit
	// calls cannot observe a torn read.
	StreamCapture *audit.StreamCapture

	meta     requestAttemptMeta
	logged   atomic.Bool
	terminal atomic.Bool

	// R52：body-marker 识别结果 memo（resolved 置位后不再重复全 body
	// JSON 扫描；识别不出同样置位避免每次 refreshMeta 重扫）。
	// bodyMarkerHadBody（2026-10-29）：memo 是否在【有 body】时得出结论；
	// 空 body 下的空结论不终判，body 到达后重算一次（见 refreshMeta）。
	bodyMarkerResolved bool
	bodyMarkerHadBody  bool
	bodyMarker         string
}

func (c *RequestLogContext) SetError(code, msg string) {
	if c == nil {
		return
	}
	c.ErrCode = code
	c.ErrMsg = msg
}

// SetUpstreamStatus records the upstream HTTP status code extracted from upstream.Error.
func (c *RequestLogContext) SetUpstreamStatus(statusCode int) {
	if c == nil || statusCode <= 0 {
		return
	}
	c.UpstreamStatusCode = &statusCode
}

func (c *RequestLogContext) captureExecutionFailure(err error) {
	if c == nil {
		return
	}
	var executed *executors.ExecuteError
	if errors.As(err, &executed) && executed != nil {
		c.ApplyQueueTimestampsFromError(executed)
		if n := len(executed.Attempts); n > 0 {
			c.SetUpstreamStatus(executed.Attempts[n-1].HTTPStatus)
		}
	}
	if upstream, ok := extractUpstreamError(err); ok {
		c.SetUpstreamStatus(upstream.StatusCode)
	}
}

// SetClientStatus records the HTTP status the client is about to receive (or has
// received) on this connection. It is the client-facing counterpart of
// SetUpstreamStatus and is the only source of truth for gateway-authored
// rejections: those never reach an upstream, so UpstreamStatusCode stays nil
// and every downstream consumer used to substitute a literal 500.
//
// Must be called BEFORE the terminal emit on an exit that writes the status
// after emitting, because EmitFailure/EmitRateLimited snapshot the entry
// synchronously. Ordering is emit-then-write on every pre-response exit.
func (c *RequestLogContext) SetClientStatus(statusCode int) {
	if c == nil || statusCode <= 0 {
		return
	}
	c.ClientStatusCode = &statusCode
}

// SetClientTimeout marks that the client disconnected or timed out.
func (c *RequestLogContext) SetClientTimeout(timeout bool) {
	if c == nil {
		return
	}
	c.ClientTimeout = timeout
}

// SetClientEndpoint records the client request endpoint path (e.g., /v1/chat/completions).
func (c *RequestLogContext) SetClientEndpoint(endpoint string) {
	if c == nil || endpoint == "" {
		return
	}
	c.ClientEndpoint = endpoint
}

// IncrementStreamChunkErrors increments the count of stream chunk
// errors. The counter is mirrored onto an atomic int so streaming
// bridges and the safety net can race freely on the same request
// without a mutex. The legacy int field is kept in sync for tests
// that read or write it directly.
func (c *RequestLogContext) IncrementStreamChunkErrors() {
	if c == nil {
		return
	}
	c.streamChunkErrors.Add(1)
	c.StreamChunkErrors = int(c.streamChunkErrors.Load())
}

// IncrementStreamChunksSent increments the count of successfully sent
// stream chunks. See IncrementStreamChunkErrors for the rationale.
func (c *RequestLogContext) IncrementStreamChunksSent() {
	if c == nil {
		return
	}
	c.streamChunksSent.Add(1)
	c.StreamChunksSent = int(c.streamChunksSent.Load())
}

// StreamChunkErrors returns the current value of the atomic counter in
// a way that callers (e.g. emitTelemetry) can copy into the immutable
// _request_logs row.
func (c *RequestLogContext) StreamChunkErrorsValue() int {
	if c == nil {
		return 0
	}
	return int(c.streamChunkErrors.Load())
}

// StreamChunksSentValue returns the current value of the atomic counter.
func (c *RequestLogContext) StreamChunksSentValue() int {
	if c == nil {
		return 0
	}
	return int(c.streamChunksSent.Load())
}

// SetStreamChunkCounters is the bulk setter used by legacy tests and
// by handler paths that compute the final count before persisting. It
// keeps the int fields (which the schema layer still reads) in sync
// with the atomic counters, so a torn read cannot produce a mismatch
// between BuildFailureEntry and emitTelemetry.
func (c *RequestLogContext) SetStreamChunkCounters(chunkErrors, chunksSent int) {
	if c == nil {
		return
	}
	if chunkErrors < 0 {
		chunkErrors = 0
	}
	if chunksSent < 0 {
		chunksSent = 0
	}
	c.streamChunkErrors.Store(int64(chunkErrors))
	c.streamChunksSent.Store(int64(chunksSent))
	c.StreamChunkErrors = chunkErrors
	c.StreamChunksSent = chunksSent
}

// AddQualityFlag appends a single detected issue tag, deduplicating
// against the running slice. Safe to call from both non-stream
// (once) and streaming (per chunk) paths — dedup is required because
// the same flag will fire on every chunk that contains an empty
// name, and we don't want 50 rows of `empty_tool_name` in the array.
func (c *RequestLogContext) AddQualityFlag(flag string) {
	if c == nil || flag == "" {
		return
	}
	for _, s := range c.QualityFlags {
		if s == flag {
			return
		}
	}
	c.QualityFlags = append(c.QualityFlags, flag)
}

// SetQualityScore is called once per request after the quality pass
// has run. nil clears the score (off-mode / unevaluated).
func (c *RequestLogContext) SetQualityScore(score *float64) {
	if c == nil {
		return
	}
	c.QualityScore = score
}

// RecordFix merges a single {flag: {detected, renamed, dropped}} entry
// into the running QualityFixActions JSONB blob. JSONB merge is shallow:
// later keys with the same name overwrite earlier ones. Callers should
// only call this when the body was actually rewritten (mode == 'fix').
func (c *RequestLogContext) RecordFix(actions map[string]any) {
	if c == nil || len(actions) == 0 {
		return
	}
	var existing map[string]any
	if len(c.QualityFixActions) > 0 {
		// A decode failure here would leave `existing` nil and silently
		// overwrite every previously recorded fix action.
		if err := json.Unmarshal(c.QualityFixActions, &existing); err != nil {
			c.recordMetadataLoss("quality_fix_actions", err)
		}
	}
	if existing == nil {
		existing = map[string]any{}
	}
	for k, v := range actions {
		existing[k] = v
	}
	out, err := json.Marshal(existing)
	if err != nil {
		c.recordMetadataLoss("quality_fix_actions", err)
		return
	}
	c.QualityFixActions = out
}

// NewRequestLogContext starts a per-request log cache. Call EnsureCaptured early.
func (h *ChatHandler) NewRequestLogContext(r *http.Request, requestID string, start time.Time) *RequestLogContext {
	// R59 audit (S6-2): T0 must default to the request arrival time. Before
	// this, T0ArrivedAt was only stamped on the dispatch-queue path, so
	// pre-dispatch rejections (auth/budget/rate-limit) and synthetic probe
	// rows landed with t0_arrived_at NULL — 99.5% of _request_logs_hot, which
	// poisoned every time-window query that filtered on it (154 critical
	// audit R3). Dispatch-path ApplyQueueTimestamps* still overwrite with
	// the queue-side stamp when one exists.
	return &RequestLogContext{
		handler:     h,
		RequestID:   requestID,
		StartTime:   start,
		T0ArrivedAt: &start,
		Request:     r,
	}
}

func (c *RequestLogContext) SetSession(session *session.Session) {
	if c == nil {
		return
	}
	c.Session = session
	c.meta.Namespace = ""
	if session != nil {
		c.meta.Namespace = strings.TrimSpace(session.Namespace)
	}
}

func (c *RequestLogContext) SetKey(keyInfo *authentication.KeyInfo) {
	c.KeyInfo = keyInfo
	c.refreshMeta()
}

func (c *RequestLogContext) SetClientModel(model string) {
	if strings.TrimSpace(model) != "" {
		c.ClientModel = strings.TrimSpace(model)
	}
}

// SetFailureDetailOverride pins the failure_detail_code of the row this
// context will emit, overriding the code derived from the error kind.
//
// Used by the rate-limit surfaces to tell the two gateway gates apart (RPM
// count vs TPM token budget) without touching error_kind — see the
// FailureDetailOverride field doc for why error_kind must stay put.
func (c *RequestLogContext) SetFailureDetailOverride(code string) {
	c.FailureDetailOverride = strings.TrimSpace(code)
}

// SetWorkType records a declared or inferred work type for request telemetry.
func (c *RequestLogContext) SetWorkType(wt string) {
	c.WorkType = strings.TrimSpace(wt)
}

// SetTestMode stores the parsed X-Gw-Test-Mode value on the in-process
// context. Empty value clears the field (live / header absent).
func (c *RequestLogContext) SetTestMode(mode string) {
	c.TestMode = strings.TrimSpace(mode)
}

// TestModeValue returns the request's test mode, or "" for live. Nil-safe
// so audit / shutdown paths can call it on a possibly-nil context.
func (c *RequestLogContext) TestModeValue() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.TestMode)
}

func (c *RequestLogContext) SetOutboundModel(model string) {
	if strings.TrimSpace(model) != "" {
		c.OutboundModel = strings.TrimSpace(model)
	}
}

func (c *RequestLogContext) SetRoute(providerID, credentialID *int) {
	c.ProviderID = providerID
	c.CredentialID = credentialID
}

// SetPreflightCompress is retained for compatibility with older callers. New
// candidate-aware compression should be represented in compression metadata.
// Empty/nil logCtx is a no-op so callers don't need nil-guard.
func (c *RequestLogContext) SetPreflightCompress(estimatedTokens, postBytes int) {
	if c == nil {
		return
	}
	c.PreflightCompressedTokens = &estimatedTokens
	c.PreflightCompressedPostBytes = &postBytes
}

// ApplyQueueTimestampsFromResult copies V3.1 T0–T9 from a successful ExecuteResult.
func (c *RequestLogContext) ApplyQueueTimestampsFromResult(res *executors.ExecuteResult) {
	if c == nil || res == nil {
		return
	}
	c.T0ArrivedAt = res.T0ArrivedAt
	c.T1TotalEnqueuedAt = res.T1TotalEnqueuedAt
	c.T2TotalDequeuedAt = res.T2TotalDequeuedAt
	c.T3ModelEnqueuedAt = res.T3ModelEnqueuedAt
	c.T4ModelDequeuedAt = res.T4ModelDequeuedAt
	c.T5CredEnqueuedAt = res.T5CredEnqueuedAt
	c.T6CredDequeuedAt = res.T6CredDequeuedAt
	c.T7ForwardStartAt = res.T7ForwardStartAt
	c.T8ResponseStartAt = res.T8ResponseStartAt
	c.T9ResponseEndAt = res.T9ResponseEndAt
}

// ApplyQueueTimestampsFromError copies V3.1 T0–T9 from a dispatch-path ExecuteError.
func (c *RequestLogContext) ApplyQueueTimestampsFromError(ee *executors.ExecuteError) {
	if c == nil || ee == nil {
		return
	}
	c.T0ArrivedAt = ee.T0ArrivedAt
	c.T1TotalEnqueuedAt = ee.T1TotalEnqueuedAt
	c.T2TotalDequeuedAt = ee.T2TotalDequeuedAt
	c.T3ModelEnqueuedAt = ee.T3ModelEnqueuedAt
	c.T4ModelDequeuedAt = ee.T4ModelDequeuedAt
	c.T5CredEnqueuedAt = ee.T5CredEnqueuedAt
	c.T6CredDequeuedAt = ee.T6CredDequeuedAt
	c.T7ForwardStartAt = ee.T7ForwardStartAt
	c.T8ResponseStartAt = ee.T8ResponseStartAt
	c.T9ResponseEndAt = ee.T9ResponseEndAt
}

func applyWorkTypeField(entry *telemetry.RequestLogEntry, c *RequestLogContext) {
	if entry == nil || c == nil || c.WorkType == "" {
		return
	}
	entry.WorkType = strPtr(c.WorkType)
}

// applyParentCorrelationFields (2026-08-06) flows the X-Gw-Parent-Request-Id
// and X-Gw-Source-Actor headers (read at handler entry into logCtx.ParentRequestID
// / logCtx.OriginActor) into the persisted RequestLogEntry.
//
// This is what makes the auto-title loopback SQL-joinable to its parent user
// request:
//
//	SELECT child.request_id, child.parent_request_id, child.origin_actor
//	FROM session_turns_hot child
//	WHERE child.origin_actor = 'auto-title-generator'
//	  AND child.ts > now() - interval '1 hour';
//
// Without this, the turn row's parent_request_id is always NULL on title
// rows and operators have no way to correlate "08aa2a8a → 3a03f7db".
func applyParentCorrelationFields(entry *telemetry.RequestLogEntry, c *RequestLogContext) {
	if entry == nil || c == nil {
		return
	}
	if c.ParentRequestID != "" {
		entry.ParentRequestID = strPtr(c.ParentRequestID)
	}
	if c.OriginActor != "" {
		entry.OriginActor = strPtr(c.OriginActor)
	}
}

func applyAutoRouteFields(entry *telemetry.RequestLogEntry, c *RequestLogContext) {
	if entry == nil || c == nil {
		return
	}
	applyWorkTypeField(entry, c)
	if !c.IsAutoRequest {
		return
	}
	entry.IsAutoRequest = boolPtr(true)
	if c.TaskType != "" {
		entry.TaskType = strPtr(c.TaskType)
	}
	if c.AutoProfile != "" {
		entry.AutoProfile = strPtr(c.AutoProfile)
	}
	if len(c.AutoDecision) > 0 {
		v := string(c.AutoDecision)
		entry.AutoDecision = &v

		// P7.2: also populate the 4 promoted columns from the
		// JSON payload. Parses the same wire format that
		// relay/auto_route.go emits (autoRouteDecision) so the
		// columns track the JSONB field exactly. Tolerates partial
		// JSON or unexpected shapes — missing fields stay NULL.
		var wire autoRouteDecision
		if err := json.Unmarshal(c.AutoDecision, &wire); err == nil {
			if wire.TaskType != "" {
				entry.TaskTypeChosen = strPtr(wire.TaskType)
			}
			if wire.Confidence > 0 {
				c := wire.Confidence
				entry.ConfidenceNum = &c
			}
			if wire.ChosenModel != "" {
				entry.ModelChosen = strPtr(wire.ChosenModel)
			}
		}
	}
	if c.AutoConfidence > 0 {
		conf := c.AutoConfidence
		entry.AutoConfidence = &conf
	}
}

func (c *RequestLogContext) SetResponseBody(body []byte) {
	if len(body) > 0 {
		c.ResponseBody = body
	}
}

// preferCapturedBody keeps the request-context snapshot authoritative when a
// downstream result omitted a body. Executor results may be minimal on async
// or stream paths, while the context retains the original client payload.
func preferCapturedBody(primary, fallback []byte) []byte {
	if len(primary) > 0 {
		return primary
	}
	return fallback
}

// EnsureCaptured buffers the JSON body (restores r.Body) and fills key/identity meta.
//
// A read failure here is NOT benign: readRequestBody returns whatever it read
// before the timeout or size limit, and bufferRequestBody installs that partial
// payload as r.Body. The truncated prompt is therefore both persisted AND
// forwarded upstream, while the row still looks like an ordinary short request.
// The loss is recorded so it stops being invisible.
func (c *RequestLogContext) EnsureCaptured() {
	if c == nil || c.Request == nil {
		return
	}
	if err := ensureRequestBodyBuffered(c.Request, &c.Body, &c.ClientModel); err != nil {
		c.recordBodyCaptureFailure(err)
	}
	c.recordReceiptTokenEstimate()
	// 2026-07-27: 智能体兜底识别 — 从已缓冲 body 抽出 system prompt,
	// 让 fillAttemptMeta 能在 AgentName == "unknown" 时调用语义匹配。
	// 只在第一次捕获后填一次,避免每次 refresh 都重新解析。
	if c.meta.SystemPrompt == "" && len(c.Body) > 0 {
		c.meta.SystemPrompt = agenttelemetry.ExtractSystemPromptFromBody(c.Body, c.Request.URL.Path)
	}
	// R52：body-marker 覆盖判定从 EnsureCaptured 移入 refreshMeta——
	// 首个 EnsureCaptured 调用点（chat 主路径 handler.go:1960）先于
	// SetKey（:2102）执行 header 链，AgentName 恒为 ""，旧位置上 body
	// 结论会无条件压过 UA/X-Agent-Name（UA=zcode/2.0 + model=deepseek-*
	// 的真实客户端被记成 deepseek-code）。见 refreshMeta。
	c.refreshMeta()
}

// shouldOverrideWithBodyMarker reports whether the header-derived AgentName
// is weak enough that a body-marker-based identification should win.
//
// Mirrors the policy in request_meta.go:shouldOverrideAgentName — generic
// HTTP client libraries (go-client / python-client / curl / postman /
// insomnia) and "unknown" don't tell us anything about the AI agent using
// them, while a body marker almost always does.
//
// 2026-09-21 audit.
func shouldOverrideWithBodyMarker(headerName string) bool {
	switch headerName {
	case "", "unknown",
		"go-client", "python-client",
		"curl", "postman", "insomnia":
		return true
	}
	return false
}

// recordMetadataLoss reports request metadata dropped by a marshal/unmarshal
// failure. Metadata loss degrades diagnosis rather than the request itself, so
// it is recorded at medium severity; field name and reason only, never content.
func (c *RequestLogContext) recordMetadataLoss(field string, err error) {
	if c == nil {
		return
	}
	if c.handler == nil {
		slog.Warn("data loss: "+AnomalyMetadataDropped,
			"request_id", c.RequestID, "field", field, "error", err)
		return
	}
	ctx := context.Background()
	if c.Request != nil {
		ctx = c.Request.Context()
	}
	c.handler.recordDataLoss(ctx, AnomalyMetadataDropped, string(SeverityMedium), c.RequestID,
		field+" dropped: "+err.Error(),
		map[string]any{"field": field})
}

// recordBodyCaptureFailure reports a truncated or unreadable request body.
// Sizes and the reason only — the body itself is a user prompt.
func (c *RequestLogContext) recordBodyCaptureFailure(err error) {
	reason := "read_error"
	severity := SeverityHigh
	switch {
	case errors.Is(err, errBodyTooLarge):
		reason = "body_too_large"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "read_timeout"
	case errors.Is(err, context.Canceled):
		// Client went away mid-upload: the partial body is expected rather than
		// a gateway defect, so it is recorded at a lower severity.
		reason = "client_canceled"
		severity = SeverityMedium
	}
	if c.handler == nil {
		slog.Warn("data loss: "+AnomalyRequestBodyTruncated,
			"request_id", c.RequestID, "reason", reason,
			"captured_bytes", len(c.Body), "error", err)
		return
	}
	c.handler.recordDataLoss(c.Request.Context(), AnomalyRequestBodyTruncated, string(severity), c.RequestID,
		"request body capture failed ("+reason+"): "+err.Error(),
		map[string]any{
			"reason":         reason,
			"captured_bytes": len(c.Body),
			"path":           c.Request.URL.Path,
		})
}

func (c *RequestLogContext) recordReceiptTokenEstimate() {
	if c == nil || c.PromptTokensEstimate != nil || len(c.Body) == 0 {
		return
	}
	tokens := EstimateInputTokens(c.Body)
	c.PromptTokensEstimate = &tokens
}

func (c *RequestLogContext) CapturePartialBody(body []byte) {
	capturePartialBodyOnReadError(body, &c.Body, &c.ClientModel)
	c.recordReceiptTokenEstimate()
}

func (c *RequestLogContext) refreshMeta() {
	if c == nil || c.handler == nil || c.Request == nil {
		return
	}
	c.handler.fillAttemptMeta(c.Request, c.KeyInfo, &c.meta)
	// R52：body-marker 第三层识别在 header 链（fillAttemptMeta）之后跑，
	// 只有弱名（unknown / 通用 HTTP 客户端库）才被 body 证据覆盖——与
	// shouldOverrideWithBodyMarker 的语义一致。识别结果 memo 一次（识别
	// 不出也置位），避免每次 refreshMeta 重复全 body JSON 扫描。
	// 2026-10-29 identification round: responses/messages 主流程现在是
	// SetKey（auth 后，Body 尚未缓冲）→ EnsureCaptured（body 读后）两段
	// refreshMeta；若首次 memo 在空 body 上置位，metadata.* 标记将永久
	// 失检。memo 因此 body 感知：空 body 下置位的空结论，在 body 到达后
	// 重算一次（chat 路径首跑即有 body，行为不变）。
	if !c.bodyMarkerResolved || (!c.bodyMarkerHadBody && len(c.Body) > 0) {
		c.bodyMarkerResolved = true
		c.bodyMarkerHadBody = len(c.Body) > 0
		if len(c.Body) > 0 {
			c.bodyMarker = agenttelemetry.ExtractClientTypeFromBody(c.Body, c.Request.Header.Get("X-Code-Session-Id"))
		} else if c.Request != nil && c.Request.Header.Get("X-Code-Session-Id") != "" {
			c.bodyMarker = "minimax-code"
		}
	}
	if c.bodyMarker != "" && (c.meta.AgentName == "" || shouldOverrideWithBodyMarker(c.meta.AgentName)) {
		c.meta.AgentName = c.bodyMarker
	}
}

func (c *RequestLogContext) SessionTask() (sessionID, taskID string) {
	return gwSessionTaskFromRequest(c.Request, c.Session)
}

func (c *RequestLogContext) LatencyMs() int {
	if c == nil || c.StartTime.IsZero() {
		return 0
	}
	return int(time.Since(c.StartTime).Milliseconds())
}

func (c *RequestLogContext) RequestMode() string {
	if c.meta.RequestMode != "" {
		return c.meta.RequestMode
	}
	if c.Request != nil {
		return requestModeFromPath(c.Request.URL.Path)
	}
	return "chat"
}

// SetTerminal atomically claims the request terminal transition.
// kind is the high-level outcome (success/failure/disconnect/...).
// payload is the entry the caller intends to persist; it is captured
// for downstream logs+audit consumers but does not replace the
// per-handler builder. Returns true exactly once per request lifetime;
// subsequent callers (including MarkLogged) observe won=false.
//
// 2026-07-28 §10 Step 2: replace the previous single-arg variant so
// the gate can carry the snapshot of the entry chosen by the winner.
func (c *RequestLogContext) SetTerminal(kind string, payload *telemetry.RequestLogEntry) bool {
	if c == nil || kind == "" {
		return false
	}
	if !c.terminal.CompareAndSwap(false, true) {
		return false
	}
	c.terminalMu.Lock()
	c.terminalKind = kind
	c.terminalEntry = payload
	c.terminalMu.Unlock()
	// A gateway rejection has no debit and need not wait for telemetry.
	// A provider failure can still have billable usage, so leave its estimate
	// to be reconciled by the ledger and terminal fact.
	if (kind == "failure" || kind == "rate_limited") && payload != nil &&
		payload.ProviderID == nil && payload.CredentialID == nil &&
		(payload.CreditsCharged == nil || *payload.CreditsCharged == 0) {
		if cancel := c.releaseAdmission.Swap(nil); cancel != nil {
			(*cancel)()
		}
	}
	return true
}

// TerminalKind returns the kind captured by the winning SetTerminal
// caller. Returns "" when no winner has claimed the terminal yet or
// the receiver is nil. Safe for concurrent reads.
func (c *RequestLogContext) TerminalKind() string {
	if c == nil {
		return ""
	}
	c.terminalMu.RLock()
	defer c.terminalMu.RUnlock()
	return c.terminalKind
}

// TerminalEntry returns the entry captured by the winning SetTerminal
// caller (if any). Returns nil when no winner has claimed the terminal
// yet or the receiver is nil. Safe for concurrent reads.
func (c *RequestLogContext) TerminalEntry() *telemetry.RequestLogEntry {
	if c == nil {
		return nil
	}
	c.terminalMu.RLock()
	defer c.terminalMu.RUnlock()
	return c.terminalEntry
}

func (c *RequestLogContext) IsTerminal() bool {
	return c != nil && c.terminal.Load()
}

func (c *RequestLogContext) MarkLogged() {
	if c != nil {
		// Logging completion and request terminality are independent lifecycle
		// transitions. In particular, an early placeholder or a safety-net
		// marker must not win the terminal CAS and prevent the real outcome from
		// being captured later.
		c.logged.Store(true)
	}
}
func (c *RequestLogContext) IsLogged() bool {
	return c != nil && c.logged.Load()
}

// MarkProbeHoldStart is invoked by the executor when it enters the
// synchronous no-candidate probe hold. The timestamp is later used
// by MarkProbeHoldEnd to compute ProbeHoldDurationMs for trace /
// _request_logs correlation. Idempotent.
func (c *RequestLogContext) MarkProbeHoldStart() {
	if c == nil {
		return
	}
	now := time.Now()
	c.ProbeHoldStartedAt = &now
}

// MarkProbeHoldEnd is invoked by the executor when the synchronous
// probe finishes. recovered is true iff at least one (cred,model)
// pair recovered and the request was retried. If MarkProbeHoldStart
// was not called first the duration is recorded as 0.
func (c *RequestLogContext) MarkProbeHoldEnd(recovered bool) {
	if c == nil {
		return
	}
	c.ProbeHoldRecovered = recovered
	if c.ProbeHoldStartedAt != nil {
		c.ProbeHoldDurationMs = int(time.Since(*c.ProbeHoldStartedAt).Milliseconds())
	}
}

// SetAutoDecision stores the auto-route decision for persistence in
// _request_logs.auto_decision JSONB. Called from relay/handler.go when
// model="auto" was resolved.
func (c *RequestLogContext) SetAutoDecision(wire *autoRouteDecision) {
	if c == nil {
		return
	}
	c.IsAutoRequest = true
	if wire == nil {
		return
	}
	c.TaskType = wire.TaskType
	c.AutoProfile = wire.Profile
	c.AutoConfidence = wire.Confidence
	c.AutoSignals = wire.signals
	if wire.workType != "" {
		c.SetWorkType(wire.workType)
	}
	// D5: extract the ordered, canonical fallback sequence. The process-local
	// tier plan is preferred because the wire CandidatesTop3 is an audit view
	// and may omit lower tiers; the wire list remains the compatibility fallback.
	fallbacks := wire.failoverModels
	if len(fallbacks) == 0 {
		fallbacks = make([]string, 0, len(wire.CandidatesTop3))
		for _, cand := range wire.CandidatesTop3 {
			fallbacks = append(fallbacks, cand.Model)
		}
	}
	c.AutoFallbackModels = orderedAutoFallbackModels(wire.ChosenModel, fallbacks)
	// 根修 5：宽退路池（进程内字段，不进审计 JSON）。
	c.AutoReselectModels = orderedAutoFallbackModels(wire.ChosenModel, wire.reselectModels)

	b, err := jsonMarshal(wire)
	if err == nil {
		c.AutoDecision = b
	} else {
		// Without this the row shows is_auto_request=true with a NULL
		// auto_decision — indistinguishable from a row written before the
		// column existed.
		c.recordMetadataLoss("auto_decision", err)
	}
}

// orderedAutoFallbackModels canonicalizes and de-duplicates the model-level
// failover sequence while preserving the router-provided order.
func orderedAutoFallbackModels(chosen string, models []string) []string {
	chosen = modelname.CanonicalizeClientModel(chosen)
	seen := make(map[string]struct{}, len(models))
	out := make([]string, 0, len(models))
	for _, raw := range models {
		name := modelname.CanonicalizeClientModel(raw)
		if name == "" || name == chosen {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// BuildFailureEntry assembles a failure row from cached context + exit metadata.
func (c *RequestLogContext) BuildFailureEntry(errCode, errMessage string, providerID, credentialID *int) *telemetry.RequestLogEntry {
	return c.buildEntry(errCode, errMessage, providerID, credentialID, telemetry.RequestStatusFailure)
}

// buildEntry is the shared builder for non-success exits. status distinguishes
// a genuine system error ("failure") from a client-side rejection
// ("rate_limited"). Success is false in both cases — the request did not
// complete — but request_status lets dashboards count rate-limit rejections
// out of the error numerator while still keeping them in the denominator.
func (c *RequestLogContext) buildEntry(errCode, errMessage string, providerID, credentialID *int, status string) *telemetry.RequestLogEntry {
	if c == nil {
		return nil
	}
	c.recordReceiptTokenEstimate()
	if providerID != nil {
		c.ProviderID = providerID
	}
	if credentialID != nil {
		c.CredentialID = credentialID
	}
	c.refreshMeta()

	clientModel := c.ClientModel
	outboundModel := c.OutboundModel
	if clientModel == "" && len(c.Body) > 0 {
		clientModel = extractModelFromBody(c.Body)
	}

	gwSessionID, gwTaskID := c.SessionTask()
	// R50 F15：730 sessions 归因三列的采集点（role/父会话头；父任务复用
	// gwTaskID）。仅进 Mirror-only 传输字段，_request_logs 列契约不动。
	agentRole, parentSessionID := gwAgentAttributionFromRequest(c.Request)
	clientProfile := c.meta.ClientProfile
	identityHash := c.meta.IdentityHash
	if c.Request != nil && (clientProfile == "" || identityHash == "") {
		cp, ih := failedRequestIdentity(c.Request, c.KeyInfo)
		if clientProfile == "" {
			clientProfile = cp
		}
		if identityHash == "" {
			identityHash = ih
		}
	}

	var requestBodyText *string
	if len(c.Body) > 0 {
		v := string(redactAttachmentBodyIfEnabled(c.Body))
		requestBodyText = &v
	}
	var responseBodyText *string
	if len(c.ResponseBody) > 0 {
		// E-#2 (audit round2): upstream error bodies can echo credentials
		// (Bearer / sk-* / api_key= on 401/403); the telemetry client only
		// repairs UTF-8, it does not redact. Redact at the entry builder,
		// same as the candidate-failure path; full body is preserved
		// (redaction without truncation).
		v := string(errorsx.RedactCredentialShapes(c.ResponseBody))
		responseBodyText = &v
	}

	latency := c.LatencyMs()
	eventAt := c.StartTime
	if latency > 0 {
		eventAt = c.StartTime.Add(time.Duration(latency) * time.Millisecond)
	}
	tenantID := "default"
	apiKeyID := apiKeyIDForLog(c.KeyInfo, &c.meta)
	var applicationID *int
	if c.KeyInfo != nil {
		tenantID = c.KeyInfo.TenantID
		applicationID = appID(c.KeyInfo)
	}

	var requestPreviewPtr *string
	if preview := requestPreview(redactAttachmentBodyIfEnabled(c.Body)); preview != "" {
		requestPreviewPtr = strPtr(preview)
	}
	var responsePreviewPtr *string
	if preview := responsePreview(errorsx.RedactCredentialShapes(c.ResponseBody)); preview != "" {
		responsePreviewPtr = strPtr(preview)
	}

	detailCode := mapGatewayErrorToDetail(errCode)
	if c.FailureDetailOverride != "" {
		// 限流闸等原因分型：明细码取调用方给定的覆盖值（词表仍由
		// mapGatewayErrorToDetail 单一持有，见 rateLimitDetailCode）。
		detailCode = c.FailureDetailOverride
	}
	failureStage := classifyFailureStage(errCode)

	var clientRequestIDPtr *string
	if c.ClientRequestID != "" {
		v := c.ClientRequestID
		clientRequestIDPtr = &v
	}

	// 2026-06-30: 准备上游诊断字段
	var clientEndpointPtr *string
	if c.ClientEndpoint != "" {
		clientEndpointPtr = &c.ClientEndpoint
	}

	var clientTimeoutPtr *bool
	if c.ClientTimeout {
		v := true
		clientTimeoutPtr = &v
	}

	// 2026-07-28 §5.5: prefer StreamCapture.Snapshot() over the
	// RequestLogContext atomics when the capture is attached. The
	// capture is the single source of truth and is pinned at
	// MarkDone / MarkInterrupted, so success + failure emit calls
	// read the same numbers. Fall back to the atomics when no
	// capture is attached (legacy test paths).
	sent, errs := streamCountersFromContext(c)
	var streamChunkErrorsPtr *int
	if errs > 0 {
		streamChunkErrorsPtr = &errs
	}

	// 2026-07-01 P0 fix: stream_chunks_sent is NOT NULL (migration 320).
	// Always provide a value (0 for uninitialized/negative sentinel) so
	// the INSERT/UPDATE never violates the NOT NULL constraint. This
	// mirrors the fix in BuildSuccessEntry (handler.go:2212) and ensures
	// both success and failure paths honour the schema contract.
	var streamChunksSentPtr *int
	if sent < 0 {
		sent = 0
	}
	streamChunksSentPtr = &sent

	// 2026-07-01: 序列化附件元数据为 JSONB
	attachmentsJSON, attachmentsErr := attachmentsJSON(c.Attachments)
	if attachmentsErr != nil {
		c.recordMetadataLoss("attachments", attachmentsErr)
	}

	// 2026-08-06: populate end_user_id from the unified resolver so
	// failure-path rows (auth_unavailable / invalid_key / model_forbidden /
	// session_forbidden / etc.) carry the same end-user identity as the
	// success-path emits. Previously this column was NULL on every
	// failure-row because buildEntry had no EndUserID field — the
	// dc767386f... incident is the user-facing symptom. See resolveEndUser
	// in handler.go for the full priority chain.
	//
	// Audit fix: also stash the resolved value into c.EndUser so the
	// client-disconnect probe and request_context_attrs side-table
	// (which both read c.EndUser) match the main request row. Previously
	// c.EndUser was a dead field (no production assignment), causing
	// parity divergence between the main row and side paths.
	endUser := resolveEndUser("", c.Request, c.Body)
	c.EndUser = endUser
	var endUserPtr *string
	if endUser != "" {
		endUserPtr = &endUser
	}

	reqLog := &telemetry.RequestLogEntry{
		RequestID:         c.RequestID,
		EventAt:           &eventAt,
		TenantID:          tenantID,
		ApplicationID:     applicationID,
		APIKeyID:          apiKeyID,
		EndUserID:         endUserPtr,
		ClientModel:       strPtr(clientModel),
		OutboundModel:     strPtr(outboundModel),
		ProviderID:        c.ProviderID,
		CredentialID:      c.CredentialID,
		ClientProfile:     strPtr(clientProfile),
		IdentityHash:      strPtr(identityHash),
		RequestMode:       strPtr(c.RequestMode()),
		GwSessionID:       strPtr(gwSessionID),
		GwTaskID:          strPtr(gwTaskID),
		AgentRole:         strPtr(agentRole),
		ParentSessionID:   strPtr(parentSessionID),
		LatencyMs:         &latency,
		Success:           false,
		RequestStatus:     strPtr(status),
		ErrorKind:         strPtr(errCode),
		FailureStage:      strPtr(failureStage),
		FailureDetailCode: strPtr(detailCode),
		RequestBody:       requestBodyText,
		RequestPreview:    requestPreviewPtr,
		ResponseBody:      responseBodyText,
		ResponsePreview:   responsePreviewPtr,
		ClientRequestID:   clientRequestIDPtr,
		// 2026-06-30: 上游诊断字段
		UpstreamStatusCode: c.UpstreamStatusCode,
		// 2026-10-16: 客户端实收状态码（网关自造失败的唯一真值来源）。
		// 与 UpstreamStatusCode 独立：后者是上游返回的，网关自造失败没有上游。
		ClientStatusCode:  c.ClientStatusCode,
		ClientTimeout:     clientTimeoutPtr,
		ClientEndpoint:    clientEndpointPtr,
		StreamChunkErrors: streamChunkErrorsPtr,
		StreamChunksSent:  streamChunksSentPtr,
		// 2026-07-01: 附件元数据
		Attachments: attachmentsJSON,
		// V3.1 dispatch queue timestamps (migration 491)
		T0ArrivedAt:       c.T0ArrivedAt,
		T1TotalEnqueuedAt: c.T1TotalEnqueuedAt,
		T2TotalDequeuedAt: c.T2TotalDequeuedAt,
		T3ModelEnqueuedAt: c.T3ModelEnqueuedAt,
		T4ModelDequeuedAt: c.T4ModelDequeuedAt,
		T5CredEnqueuedAt:  c.T5CredEnqueuedAt,
		T6CredDequeuedAt:  c.T6CredDequeuedAt,
		T7ForwardStartAt:  c.T7ForwardStartAt,
		T8ResponseStartAt: c.T8ResponseStartAt,
		T9ResponseEndAt:   c.T9ResponseEndAt,
	}
	if c.PromptTokensEstimate != nil {
		v := *c.PromptTokensEstimate
		reqLog.PromptTokens = &v
		reqLog.UsageSource = strPtr(UsageSourceEstimated)
	}
	// 2026-08-19: token-band observability. Failures after the
	// SessionCompressor ran carry the band on the log context so operators
	// can distinguish "session over the force threshold but upstream died"
	// from a fresh-session failure.
	if c.OutboundTokenBand != "" {
		v := c.OutboundTokenBand
		reqLog.TokenBand = &v
	}
	enrichRequestLogFromMeta(reqLog, c.KeyInfo, &c.meta)
	applyAutoRouteFields(reqLog, c)
	// 2026-08-06: flow X-Gw-Parent-Request-Id / X-Gw-Source-Actor into the
	// persisted row so operators can SQL JOIN auto-title rows back to their
	// parent user request.
	applyParentCorrelationFields(reqLog, c)
	// V6-W1.6 R8 (migration 608): 完成态 UPDATE 携带请求类型（幂等）。
	if reqLog.RequestClass == nil {
		reqLog.RequestClass = requestClassPtr(c)
		reqLog.DueAt = requestDueAtPtr(c)
	}
	if len(c.OutboundBody) > 0 {
		reqLog.OutboundBody = json.RawMessage(c.OutboundBody)
	}

	// 2026-07-20: serialize routing attempts into _request_logs
	if c.RoutingTracker != nil {
		jsonBytes, err := c.RoutingTracker.ToJSONBytesForLog(c.localInference())
		switch {
		case err != nil:
			// The failover chain is exactly the data needed to debug the
			// failure this row records. ToJSONBytes also legitimately returns
			// (nil, nil), so without this the error case is fully masked.
			c.recordMetadataLoss("routing_attempts", err)
		case jsonBytes != nil:
			reqLog.RoutingAttempts = jsonBytes
		}
		if summary := c.RoutingTracker.Summary(); summary != "" {
			reqLog.RoutingSummary = &summary
		}
	}

	// 2026-09-25: failure/rate_limited terminal rows lost origin metadata —
	// this builder never applied the OriginMiddleware context (only the
	// success path's initial INSERT did), so probe/self-check traffic that
	// exits early (gw_rpm_exceeded / no_candidate) landed with origin_stage
	// NULL and client_ip lost. Apply ctx + DB-system-key fallback here, and
	// propagate the stage onto the log context so the side-table
	// request_context_attrs row derives is_probe for the 仅探测 filter.
	var originCtx context.Context
	if c.Request != nil {
		originCtx = c.Request.Context()
	}
	applyOriginMetadata(reqLog, c.KeyInfo, originCtx)
	if reqLog.OriginStage != nil && c.OriginStage == "" {
		c.SetOriginStage(*reqLog.OriginStage)
	}

	if c.localInference() {
		reqLog.OmitInferenceContent()
	}
	return reqLog
}

// recordTerminalEntryLoss makes a failed terminal-entry build observable. A
// nil entry must never silently consume the terminal transition: operators need
// to distinguish a terminal request-log metadata loss from an ordinary outcome.
func (c *RequestLogContext) recordTerminalEntryLoss(kind, errCode string) {
	if c == nil {
		return
	}
	cause := errors.New("BuildFailureEntry returned nil")
	c.recordMetadataLoss("terminal_request_log_entry", cause)
	ctx := context.Background()
	if c.Request != nil {
		ctx = c.Request.Context()
	}
	if c.handler != nil {
		c.handler.recordDataLoss(ctx, "terminal_request_log_entry_missing", string(SeverityHigh), c.RequestID,
			"terminal request log entry missing; outcome="+kind+" error_code="+errCode,
			map[string]any{"outcome": kind, "error_code": errCode, "terminal": true})
		return
	}
	slog.Error("terminal request log entry missing", "request_id", c.RequestID, "outcome", kind, "error_code", errCode)
}

// minimalTerminalEntry preserves a terminal row when the rich builder fails.
// It intentionally contains only stable identity/outcome fields and is not a
// substitute for the metadata-loss anomaly emitted by recordTerminalEntryLoss.
func (c *RequestLogContext) minimalTerminalEntry(errCode, status string) *telemetry.RequestLogEntry {
	if c == nil {
		return nil
	}
	now := time.Now()
	return &telemetry.RequestLogEntry{
		RequestID:         c.RequestID,
		EventAt:           &now,
		TenantID:          "default",
		Success:           false,
		RequestStatus:     strPtr(status),
		ErrorKind:         strPtr(errCode),
		FailureDetailCode: strPtr("terminal_request_log_entry_missing"),
	}
}

// EmitFailure writes/updates _request_logs for a non-success exit.
func (c *RequestLogContext) EmitFailure(errCode, errMessage string, providerID, credentialID *int) {
	if c == nil || c.handler == nil {
		return
	}
	markRequestJourneyFailure(c.Request, c.KeyInfo, errCode)
	// Build before claiming terminal so a nil entry cannot consume the terminal
	// CAS. The winner captures the exact entry it emits.
	reqLog := c.BuildFailureEntry(errCode, errMessage, providerID, credentialID)
	if reqLog == nil {
		c.recordTerminalEntryLoss("failure", errCode)
		reqLog = c.minimalTerminalEntry(errCode, telemetry.RequestStatusFailure)
	}
	if !c.SetTerminal("failure", reqLog) {
		return
	}
	if c.handler.requestLogHook != nil {
		c.handler.requestLogHook(reqLog)
	}
	if c.handler.telemetryClient != nil && c.handler.telemetryClient.Enabled() {
		c.handler.telemetryClient.EmitRequestLogUpdate(reqLog)
	}
	// 2026-09-08 audit (Track A): auto-route failures are the signal the
	// routing feedback loop was missing — before this, decision-time feedback
	// was hardcoded IsSuccess=true and failures never reached the optimizer.
	// The degenerate minimalTerminalEntry rows carry no IsAutoRequest marker,
	// so they are (safely) skipped by the nil check.
	if reqLog.IsAutoRequest != nil && *reqLog.IsAutoRequest {
		autoroute.ReportRoutingOutcome(routingOutcomeFromEntry(reqLog))
	}
	// 2026-07-15: 侧表 request_context_attrs（best-effort）。
	if c.handler.telemetryClient != nil {
		if attrs := BuildContextAttrsEntry(c, c.KeyInfo, &c.meta, c.Request.Context()); attrs != nil {
			c.handler.telemetryClient.EmitContextAttrs(attrs)
		}
	}
	c.logged.Store(true)
}

// EmitRateLimited records a gateway-side rate-limit rejection (RPM/concurrent
// cap or a throttled key) as request_status="rate_limited" rather than
// "failure". Rate limiting is an expected, client-caused outcome — not a
// system error — so it must not inflate provider error counts, yet it stays
// in the dashboard denominator so success-rate is not artificially inflated.
// The provider/credential are always nil because the request never reached
// the executor or any upstream.
func (c *RequestLogContext) EmitRateLimited(errCode, errMessage string, providerID, credentialID *int) {
	if c == nil || c.handler == nil {
		return
	}
	markRequestJourneyFailure(c.Request, c.KeyInfo, errCode)
	// Build before claiming terminal so a nil entry cannot consume the terminal
	// CAS. The winner captures the exact entry it emits.
	reqLog := c.buildEntry(errCode, errMessage, providerID, credentialID, telemetry.RequestStatusRateLimited)
	if reqLog == nil {
		c.recordTerminalEntryLoss("rate_limited", errCode)
		reqLog = c.minimalTerminalEntry(errCode, telemetry.RequestStatusRateLimited)
	}
	if !c.SetTerminal("rate_limited", reqLog) {
		return
	}
	if c.handler.requestLogHook != nil {
		c.handler.requestLogHook(reqLog)
	}
	if c.handler.telemetryClient != nil && c.handler.telemetryClient.Enabled() {
		c.handler.telemetryClient.EmitRequestLogUpdate(reqLog)
	}
	// 2026-09-09 audit round 3 (#4): rate-limited requests previously left NO
	// routing_decision_log signal at all — the only gateway early-exit class
	// that didn't (every other early exit goes through emitFailedDecisionLog).
	// Emit an explicit not-run-class row so a rate-limit storm is visible in
	// the decision log, not just request_logs. Reuses the EXISTING vocabulary
	// (no new enum): success=false, error_class/failure_detail_code = the
	// rate-limit error code (rate_limit_exceeded / key_throttled / ...),
	// failure_stage="gateway" — the documented two-value stage enum already
	// means "never reached an upstream provider". chosen_provider_id /
	// chosen_credential_id stay nil (nothing was chosen, nothing ran), so
	// provider/credential-scoped aggregations (ErrorDetailTab, candidate
	// failure stats) are unaffected; the row only surfaces in
	// request-scoped decision views.
	c.emitRateLimitedDecisionLog(errCode)
	// Track A note (2026-09-08): rate-limited requests deliberately do NOT
	// report a routing outcome — the request never reached any upstream, so
	// there is nothing to learn about the chosen model here. The stashed
	// decision-time feedback simply expires via the registry TTL (legacy
	// placeholder semantics), mirroring how the settle worker abandons
	// selections with no request_log row.
	if c.handler.telemetryClient != nil {
		if attrs := BuildContextAttrsEntry(c, c.KeyInfo, &c.meta, c.Request.Context()); attrs != nil {
			c.handler.telemetryClient.EmitContextAttrs(attrs)
		}
	}
	c.logged.Store(true)
}

// failAndMark emits a failure row immediately (explicit exit paths).
//
// 2026-10-16: clientStatus is the HTTP status the client is about to receive (or
// has already received, on the render-then-emit exits). Same contract and same
// reason as captureAndEmitFailure's parameter: these exits emit before they
// write, the entry is snapshotted synchronously, and every consumer downstream
// (session v2 mirror statusCode, lite sink liteEntryStatusCode) otherwise has to
// fall back to the literal 500 — which is how 401/503/410/429 rejections all
// landed as status_code=500 in session_turns.
//
// Each call site must state the status taken from the adjacent code path that
// actually decides the client response (the writeErrorJSON* argument, the
// classification result, or the already-rendered prewarmed/SSE terminal). Do
// not pass an upstream status and do not invent a plausible default: for the
// prewarmed and in-stream terminal shapes the client really did receive 200,
// and mislabelling those as 5xx would be a second fidelity bug.
func (c *RequestLogContext) failAndMark(errCode, errMsg string, providerID, credentialID *int, clientStatus int) {
	c.SetClientStatus(clientStatus)
	c.EmitFailure(errCode, errMsg, providerID, credentialID)
}

// clientStatusForPrewarmed resolves the status the client actually receives on
// the shared post-execute error shape.
//
// Every Exhausted / provider_error branch has the same two-arm structure:
// `if preStreamPrepared { writePrewarmedStreamError*(w, ...) } else { writeErrorJSON*(w, <explicit>) }`.
// The pre-stream keepalive already committed the response, and
// writePrewarmedStreamError / writePrewarmedStreamErrorFull only ever call
// safeWriteSSE — they set no status — so on that path the client received 200
// and the error travels as an in-stream SSE envelope (the branch's own comment
// calls it "an empty 200"). The explicit arm puts the given status on the wire.
//
// Using this instead of hardcoding either value is what keeps the prewarmed arm
// from being recorded as an upstream 5xx: the client genuinely saw 200.
func clientStatusForPrewarmed(preStreamPrepared bool, explicitStatus int) int {
	if preStreamPrepared {
		return http.StatusOK
	}
	return explicitStatus
}

// terminalTraceOutcome derives the request trace's terminal status + failed
// stage from the request's own outcome record.
//
// 2026-10-16 (defect: routing-stage failures were finalized as success): the
// caller used to read `ErrCode == ""` as "this request succeeded". ErrCode is
// only written by SetError, so it described a *subset* of the failure exits:
//
//   - captureAndEmitFailure calls SetError first  → ErrCode set → correct.
//   - failAndMark / EmitFailure / EmitRateLimited never touch ErrCode; they put
//     the code on the entry (BuildFailureEntry → ErrorKind) and claim the
//     terminal transition instead.
//
// Every routing-stage rejection (invalid_model, model_not_found, no_candidate,
// rate-limited, provider_error …) therefore finalized as FinalSuccess. Measured
// on the local PG: three real failing requests had final_status=success and no
// failed event, while the 260 auth failures that DO go through SetError were
// correctly finalized as failed — exactly the split the mechanism predicts.
//
// The judgement is therefore anchored on the terminal record (TerminalKind /
// TerminalEntry.ErrorKind), which every emit path writes, with ErrCode kept as
// the fallback for the SetError-only exits that emit no terminal row.
//
// Behaviour change: failed_at_stage for the failAndMark class is now the
// stage ClassifyFailureToStage maps the real error kind to (e.g. no_candidate →
// route_resolve, model_not_found → upstream_request) instead of the previous
// catch-all request_complete, because ClassifyFailureToStage("") returned the
// default. That is the point of the fix — the stage was previously wrong for
// the same reason the status was.
func terminalTraceOutcome(c *RequestLogContext) (gwtrace.FinalStatus, gwtrace.Stage) {
	if c == nil {
		return gwtrace.FinalSuccess, ""
	}
	failureCode := ""
	switch c.TerminalKind() {
	case "failure", "rate_limited":
		if e := c.TerminalEntry(); e != nil && e.ErrorKind != nil {
			failureCode = strings.TrimSpace(*e.ErrorKind)
		}
		if failureCode == "" {
			// The terminal row carries no error kind (degenerate minimal entry).
			// The kind itself is still a failure verdict, and classifying it keeps
			// the stage at the documented request_complete default.
			failureCode = c.TerminalKind()
		}
	case "success":
		return gwtrace.FinalSuccess, ""
	}
	if failureCode == "" {
		failureCode = c.ErrCode
	}
	if failureCode == "" {
		return gwtrace.FinalSuccess, ""
	}
	return gwtrace.FinalFailed, gwtrace.ClassifyFailureToStage(failureCode)
}

// emitRateLimitedDecisionLog writes the explicit not-run-class
// routing_decision_log row for a gateway rate-limit rejection (2026-09-09
// audit round 3 #4). Shape mirrors emitFailedDecisionLog: success=false,
// error_class = failure_detail_code = errCode, candidates_tried=0 — plus
// failure_stage="gateway" (the existing two-value stage enum meaning "never
// reached an upstream provider", which is exactly the rate-limit case).
// No provider/credential is attributed: the request was never dispatched,
// so provider-scoped error statistics cannot be polluted. Best-effort, same
// Enabled()/nil guards as the sibling emitters.
func (c *RequestLogContext) emitRateLimitedDecisionLog(errCode string) {
	if c == nil || c.handler == nil || c.handler.telemetryClient == nil || !c.handler.telemetryClient.Enabled() {
		return
	}
	c.handler.telemetryClient.EmitDecisionLog(c.buildRateLimitedDecisionEntry(errCode))
}

// buildRateLimitedDecisionEntry projects a gateway rate-limit rejection onto
// the not-run-class routing_decision_log row. Pure: no I/O, safe on nil
// receiver (returns a minimal row with the required identity fields).
func (c *RequestLogContext) buildRateLimitedDecisionEntry(errCode string) *telemetry.DecisionLogEntry {
	entry := &telemetry.DecisionLogEntry{
		RequestID:         "",
		TenantID:          "default",
		Model:             modelattr.UnknownPlaceholder,
		Success:           false,
		ErrorClass:        strPtr(errCode),
		FailureStage:      strPtr("gateway"),
		FailureDetailCode: strPtr(errCode),
	}
	if c == nil {
		return entry
	}
	entry.RequestID = c.RequestID
	entry.LatencyMs = c.LatencyMs()
	clientModel := c.ClientModel
	if clientModel == "" {
		clientModel = modelattr.UnknownPlaceholder
	}
	entry.Model = clientModel
	entry.ClientModel = strPtr(clientModel)
	if ki := c.KeyInfo; ki != nil {
		kid := ki.ID
		entry.APIKeyID = &kid
		entry.TenantID = ki.TenantID
	}
	return entry
}

// applySessionCompressorFields copies v3 session compressor outbound fields
// from RequestLogContext into a RequestLogEntry. Call this after building
// the entry so the outbound_body / outbound_msg_count / outbound_token_est /
// outbound_msg_hashes columns are populated.
//
// Also merges window_triggered and summary_marker into compression_meta JSONB
// (adds keys without overwriting existing v7 fields) and sets
// compression_strategy to the session compressor strategy when v7 left it
// empty.
func applySessionCompressorFields(entry *telemetry.RequestLogEntry, c *RequestLogContext) {
	if entry == nil || c == nil {
		return
	}

	// outbound_msg_count / outbound_token_est are always populated
	// (even when no compression strategy was applied) so the columns
	// in request_logs.*_hot are non-NULL for session-scoped requests.
	entry.OutboundMsgCount = c.OutboundMsgCount
	entry.OutboundTokenEst = c.OutboundTokenEst

	// 2026-07-27 (bugfix: outbound_body NULL on delta-only / fresh-session
	// requests): the handler now populates c.OutboundBody from
	// executor's result.RequestBody for every request path, not only when
	// compression fired. Persist the body unconditionally so the admin UI's
	// v3 转发体 tab always reflects what was forwarded upstream.
	if len(c.OutboundBody) > 0 {
		entry.OutboundBody = json.RawMessage(c.OutboundBody)
	}
	if c.OutboundStrategy == "" && c.OutboundTokenBand == "" && len(c.OutboundProvenance) == 0 {
		return // no compression rewrite, threshold observation, or provenance to persist
	}
	if len(c.OutboundMsgHashes) > 0 {
		entry.OutboundMsgHashes = json.RawMessage(c.OutboundMsgHashes)
	}

	// compression_strategy: prefer v7 value if set, else use v3 strategy.
	if c.OutboundStrategy != "" && (entry.CompressionStrategy == nil || *entry.CompressionStrategy == "") {
		entry.CompressionStrategy = strPtr(c.OutboundStrategy)
	}
	if c.OutboundCompressionReason != "" && (entry.CompressionReason == nil || *entry.CompressionReason == "") {
		entry.CompressionReason = strPtr(c.OutboundCompressionReason)
	}

	// Merge window-triggered, summary, and multi-layer threshold facts into
	// compression_meta without clobbering fields written by other transforms.
	if c.OutboundWindowTriggered != "" || c.OutboundSummaryMarker != "" || c.OutboundTokenBand != "" || len(c.OutboundProvenance) > 0 {
		merged, err := mergeCompressionMetaV3(entry.CompressionMeta,
			c.OutboundWindowTriggered, c.OutboundSummaryMarker,
			c.OutboundTokenBand, c.OutboundTokenEst, c.OutboundPriorLayerTokens,
			c.OutboundProvenance)
		if err != nil {
			c.recordMetadataLoss("compression_meta", err)
		}
		if len(merged) > 0 {
			entry.CompressionMeta = merged
		}
	}
}

// submitModeHeaderName is the client-supplied header the SubmitModeDetector
// treats as its P0 (authoritative) signal. Distinct from SessionHeadersPriority
// (which the gateway strips + reassigns); this one is read-only passthrough.
const submitModeHeaderName = "X-Gw-Submit-Mode"

// applySubmitModeHeader copies the X-Gw-Submit-Mode request header onto the
// telemetry entry so the v2 mirror can forward it to the SubmitModeDetector.
// Best-effort: absent header leaves the field nil and the detector falls back
// to LCS inference. Only the recognised values are forwarded so a malformed
// header cannot poison the turn's submit_mode.
func applySubmitModeHeader(entry *telemetry.RequestLogEntry, c *RequestLogContext) {
	if entry == nil || c == nil || c.Request == nil {
		return
	}
	v := strings.ToLower(strings.TrimSpace(c.Request.Header.Get(submitModeHeaderName)))
	switch v {
	case "delta", "snapshot", "full", "attachment_only":
		entry.SubmitModeHeader = strPtr(v)
	}
}

// mergeCompressionMetaV3 adds session-compression facts to the existing
// compression_meta JSONB without clobbering v7 fields.
//
// Returns (result, droppedErr). A decode failure must NOT be merged into an
// empty map: doing so returns a blob containing only the two new keys and
// silently deletes the pre-existing v7 compression fields. On decode failure
// the existing blob is preserved untouched and the error is reported so the
// caller can record it.
func mergeCompressionMetaV3(
	existing json.RawMessage,
	windowTriggered, summaryMarker, tokenBand string,
	outboundTokens *int,
	priorLayerTokens int,
	provenance json.RawMessage,
) (json.RawMessage, error) {
	m := make(map[string]any)
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &m); err != nil {
			return existing, err
		}
	}
	if windowTriggered != "" {
		m["window_triggered"] = windowTriggered
	}
	if summaryMarker != "" {
		m["summary_marker"] = summaryMarker
	}
	if tokenBand != "" {
		m["token_band"] = tokenBand
		m["prior_layer_tokens"] = priorLayerTokens
		if outboundTokens != nil {
			m["outbound_tokens"] = *outboundTokens
		}
	}
	if len(provenance) > 0 {
		var prov map[string]any
		if err := json.Unmarshal(provenance, &prov); err == nil {
			for k, v := range prov {
				// First writer wins: an earlier transform's own provenance
				// key is never clobbered by the producer-side block (the
				// transform ran later in the chain and its view is more
				// specific). "Producer wins" would be backwards here.
				if _, exists := m[k]; !exists {
					m[k] = v
				}
			}
		}
	}
	if len(m) == 0 {
		return existing, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return existing, err
	}
	return b, nil
}

// buildOutboundProvenance assembles the R35 provenance write-through payload:
// the compressor's AlignmentMap (identity/occurrence per source message), the
// sanitizer's SanitizedMessageRefs, and provider-window source telemetry — the
// per-request counts of retained / summary-folded / dropped messages that no
// exporter previously answered. Both record slices are hash-only (no
// plaintext) and hard-capped so compression_meta stays far below its JSONB
// comfort zone; on overflow the arrays are truncated and a *_truncated flag
// kept, on runaway size only the counters survive.
func buildOutboundProvenance(r *http.Request, alignment []compression.AlignmentInfo, source ...compression.MessageSnapshot) []byte {
	prov := make(map[string]any, 3)
	if len(source) > 0 && !source[0].IsZero() {
		prov["compression_source_snapshot"] = source[0]
	}

	windowSource := map[string]int{}
	for _, a := range alignment {
		kind := a.TargetKind
		if kind == "" {
			if a.IsCompressed {
				kind = "summary"
			} else {
				kind = "retained"
			}
		}
		windowSource[kind]++
	}
	if len(windowSource) > 0 {
		prov["window_source"] = windowSource
	}

	const maxRecords = 256
	if len(alignment) > 0 {
		if len(alignment) > maxRecords {
			alignment = alignment[:maxRecords]
			prov["alignment_map_truncated"] = true
		}
		prov["alignment_map"] = alignment
	}

	if r != nil {
		if info, ok := compression.SanitizeInfoFromContext(r.Context()); ok && len(info.MessageRefs) > 0 {
			refs := info.MessageRefs
			if len(refs) > maxRecords {
				refs = refs[:maxRecords]
				prov["sanitize_refs_truncated"] = true
			}
			prov["sanitize_message_refs"] = refs
			prov["sanitize_map_ref"] = info.MapRef
			prov["sanitize_map_generation"] = info.MapGeneration
			prov["raw_snapshot"] = info.RawSnapshot
			prov["sanitized_snapshot"] = info.SanitizedSnapshot
		}
	}

	if len(prov) == 0 {
		return nil
	}
	b, err := json.Marshal(prov)
	if err != nil {
		return nil
	}
	if len(b) > 128*1024 {
		// Counters-only fallback: never let provenance bloat the JSONB meta.
		fallback := map[string]any{"window_source": windowSource}
		if b, err := json.Marshal(fallback); err == nil {
			return b
		}
		return nil
	}
	return b
}

// applyRoutingMetadata (spec §12 GAP 3) merges the per-request
// routing_state_source and conversion_path into the _request_logs
// metadata so each row can be attributed to its routing decision
// (authoritative / fallback / canary / off) and its transport path
// (ir / legacy). Until a dedicated routing_state_source column is
// migrated (TODO migration), the values land in the existing
// compression_meta JSONB — a generic metadata map that
// applySessionCompressorFields already merges additively, so this is
// purely additive and avoids a schema change in the observability-only
// GAP.
//
// Best-effort: RoutingSourceForRequest returns empty values when the
// entry was never recorded or was evicted (bounded map); in that case
// nothing is merged and the row keeps its pre-GAP-3 metadata, never a
// failure.
func applyRoutingMetadata(entry *telemetry.RequestLogEntry, requestID string) {
	if entry == nil || requestID == "" {
		return
	}
	source, conversionPath := executors.RoutingSourceForRequest(requestID)
	if source == "" && conversionPath == "" {
		return
	}
	m := make(map[string]any)
	if len(entry.CompressionMeta) > 0 {
		// Decode failure: preserve the existing blob untouched rather
		// than clobbering pre-existing compression fields (same contract
		// as mergeCompressionMetaV3). Record the loss for diagnosis.
		if err := json.Unmarshal(entry.CompressionMeta, &m); err != nil {
			return
		}
	}
	changed := false
	if source != "" {
		m["routing_state_source"] = string(source)
		changed = true
	}
	if conversionPath != "" {
		m["conversion_path"] = conversionPath
		changed = true
	}
	if !changed {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	entry.CompressionMeta = b
}

// ─── 2026-07-15: 请求性质维度 setter ───

// SetAttemptNo 记录网关 failover 轮次（从候选执行器取，≥1）。
func (c *RequestLogContext) SetAttemptNo(n int) {
	if c == nil || n <= 0 {
		return
	}
	if n > c.AttemptNo {
		c.AttemptNo = n
	}
}

// MarkRetry 标记为重试请求（客户端重试或 follow-up）。
func (c *RequestLogContext) MarkRetry() {
	if c == nil {
		return
	}
	c.IsRetry = true
}

// SetTurnNo 显式设置轮次号（best-effort；权威口径见 ROW_NUMBER 派生）。
func (c *RequestLogContext) SetTurnNo(n int) {
	if c == nil || n <= 0 {
		return
	}
	c.TurnNo = n
}

// SetOriginStage 设置 origin_stage（business/self_check/node_probe/system_health/...）。
func (c *RequestLogContext) SetOriginStage(stage string) {
	if c == nil {
		return
	}
	c.OriginStage = strings.TrimSpace(stage)
}

// trustedPlatformOrigin derives platform attribution only from an
// authenticated, allowlisted system-key owner. Middleware-captured claims
// are revalidated by ResolveOriginForSystemKey; ordinary request headers,
// proxy addresses, and the global-auth sentinel do not grant this status.
func trustedPlatformOrigin(ctx context.Context, keyInfo *authentication.KeyInfo) (string, string, bool) {
	if keyInfo == nil || !keyInfo.IsSystem || keyInfo.OwnerUser == nil || strings.TrimSpace(*keyInfo.OwnerUser) == "" || *keyInfo.OwnerUser == "global-auth-passed" {
		return "", "", false
	}
	stage, actor, ok := middleware.ResolveOriginForSystemKey(ctx, strings.TrimSpace(*keyInfo.OwnerUser))
	return stage, actor, ok && stage != "" && stage != "business"
}

func platformOriginForKey(ctx context.Context, keyInfo *authentication.KeyInfo) string {
	stage, _, ok := trustedPlatformOrigin(ctx, keyInfo)
	if !ok {
		return ""
	}
	return reconciliationPlatformClass(stage)
}

func reconciliationPlatformClass(stage string) string {
	switch stage {
	case "system_health":
		return "health"
	case "self_check":
		return "self_check"
	case "manual":
		return "admin_test"
	case "node_probe", "probe_direct", "probe_v2", "model_probe", "passive_probe":
		return "probe"
	default:
		return ""
	}
}

func reconciliationBusinessKey(keyInfo *authentication.KeyInfo) bool {
	return keyInfo != nil && keyInfo.ID > 0 && keyInfo.TenantID != "" && !keyInfo.IsSystem
}

func platformBillingExemptionEnabled() bool {
	return os.Getenv("LLM_GATEWAY_RECONCILIATION_PLATFORM_BILLING_ENABLED") == "true"
}

func tenantBillingExempt(ctx context.Context, keyInfo *authentication.KeyInfo) bool {
	return platformBillingExemptionEnabled() && platformOriginForKey(ctx, keyInfo) != ""
}

// applyOriginMetadata 把 origin 元数据落到 telemetry 条目上（2026-09-25）。
//
// ① ctx 路径：OriginMiddleware 已判定的值（可信 worker 的声明 stage，或
//
//	business 缺省）——成功路径的初始 INSERT 此前是唯一应用点
//	（recordInitialRequestLog），failure/rate_limited 终态行从不应用。
//
// ② DB 系统键兜底：auth 中间件对 sk-* 数据面键不注册 owner（DB 校验发生在
//
//	handler 内、晚于 OriginMiddleware），后者的信任判定因此永远走剥头
//	降级路径——持 DB 系统 key（如自检 worker 自动生成的 sk-selfcheck-*）
//	的探测请求被标成 business；而提前退出（gw_rpm_exceeded /
//	no_candidate）的行连初始 INSERT 都没有，origin 全空。本地部署 8 小时
//	内积压 4.1 万条 NULL-stage 的 'user: ping' 行，会话视图无法识别为
//	探测即此缺陷。此处用已解析的 owner 重跑信任判定，把声明 stage（或
//	owner 规范映射）补写到条目上；owner 来自 api_keys.is_system 行而非
//	客户端输入，业务 key 不会命中信任清单，无伪造面。
func applyOriginMetadata(entry *telemetry.RequestLogEntry, keyInfo *authentication.KeyInfo, ctx context.Context) {
	applyLargeArchiveMetadata(entry, ctx)
	if entry == nil {
		return
	}
	if ctx != nil {
		entry.ApplyOriginFromContext(ctx)
	}
	if keyInfo == nil || !keyInfo.IsSystem || keyInfo.OwnerUser == nil || *keyInfo.OwnerUser == "" {
		return
	}
	stage, actor, ok := middleware.ResolveOriginForSystemKey(ctx, *keyInfo.OwnerUser)
	if !ok {
		return
	}
	if entry.OriginStage == nil || *entry.OriginStage == "" || *entry.OriginStage == "business" {
		entry.OriginStage = strPtr(stage)
		if actor != "" && (entry.OriginActor == nil || *entry.OriginActor == "") {
			entry.OriginActor = strPtr(actor)
		}
	}
}

// applyRequestContextFields 把「请求上下文字段」补到终态 entry 上
// （2026-10-23 审计 · 探测打标）。
//
// ── 背景（154 生产实测，2026-10-23）────────────────────────────────────
//
// 「从请求上下文派生的字段」此前只在两处被应用：
//
//	① recordInitialRequestLog —— 初始 in_progress INSERT
//	② buildEntry —— 失败 / 限流终态
//
// 而 session v2 镜像（internal/sessionv2mirror/hook.go:82）**只镜像终态
// entry**：初始 INSERT 被刻意跳过（turn 幂等、写入后不可更新），所以它
// 带的字段永远到不了 session_turns。
//
// ⇒ 成功请求落到 session_turns 的**唯一**入口是 emitTelemetry 构造的终态
// entry，而它是从零构造的、不带任何请求上下文派生字段。
//
// 实测后果（154，session_turns_hot）：
//
//   - origin_stage 非空的行 **100% 是 success=false**；为空的行 **100% 是
//     success=true**。
//   - 同一组 (credential_id, model, request_preview) 三元组，失败行打了
//     node_probe 标、成功行一个标都没有（如 cred 29 +
//     nemotron-3-ultra-550b-a55b + "user: ping"：失败侧 186 行有标，
//     成功侧 50 行无标）。
//   - 目标请求 af1eb6d83ef39610cc4f8be4e181b5a8 在侧表
//     request_context_attrs 里是 origin_stage=node_probe /
//     client_ip=127.0.0.1 / is_probe=t，在 session_turns_hot 里这四列
//     全空 ⇒ 实时拓扑把它当业务流量 ⇒ 用户看到的「探测请求没打标、有漏掉
//     的」。
//
// 丢的不只是 origin：applyAutoRouteFields 同样只在初始 INSERT 与失败路径
// 被调用 ⇒ 成功行的 is_auto_request / task_type / task_type_chosen 也是
// 空的。而 task_type 正是 stats 侧判定探测的三个标记之一
// （quality_flags / task_type / origin_actor，见 domains/stats/
// minute_entry.go）⇒ 成功路径同时破坏了 stats 面的探测排除。
//
// ── 修法 ──────────────────────────────────────────────────────────────
//
// 把成功终态与失败终态对齐，逐项补齐 buildEntry 已有的那套派生字段：
//
//	applyAutoRouteFields    → IsAutoRequest / TaskType / AutoDecision /
//	                          AutoConfidence / TaskTypeChosen / WorkType
//	applyOriginMetadata     → OriginStage / OriginActor / ClientIP /
//	                          ClientForwardedFor（ctx 权威 + DB 系统键兜底）
//	ClientEndpoint /
//	ClientRequestID         → 客户端请求端点与客户端自报 id
//
// 语义**分两族**，不是统一的「只补空位」：
//
//	★ origin 族（OriginStage / OriginActor / ClientIP / ClientForwardedFor /
//	  ClientEndpoint / ClientRequestID）= **只补空位**（first-write-wins）
//	  ⇒ entry 上已有值不被覆盖。
//	★ auto-route 族（IsAutoRequest / TaskType / TaskTypeChosen / WorkType /
//	  AutoProfile / AutoDecision / AutoConfidence / ModelChosen）
//	  = **无条件覆盖**（见 applyAutoRouteFields / applyWorkTypeField）。
//
// ★ 2026-10-24 12h 审计轮订正：原注释把两族都写成「只补空位」⇒ **与实现不符**
//
//	（而 auto-route 那几列恰恰是驱动 stats 侧探测排除统计的列）⇒ ★ 注释是契约，
//	契约与代码不一致时，**改注释**（行为侧今天无影响：两个调用点用的都是新建 entry）。
//
// 因此调用点可以放在终态构造之后、发射之前，与 buildEntry 内部的
// 「applyAutoRouteFields → applyParentCorrelationFields →
// applyOriginMetadata」顺序保持一致。
func applyRequestContextFields(entry *telemetry.RequestLogEntry, keyInfo *authentication.KeyInfo, c *RequestLogContext) {
	if entry == nil {
		return
	}
	var originCtx context.Context
	if c != nil && c.Request != nil {
		originCtx = c.Request.Context()
	}
	if keyInfo == nil && c != nil {
		keyInfo = c.KeyInfo
	}
	applyAutoRouteFields(entry, c)
	applyOriginMetadata(entry, keyInfo, originCtx)
	if c == nil {
		return
	}
	if entry.ClientEndpoint == nil && c.ClientEndpoint != "" {
		entry.ClientEndpoint = strPtr(c.ClientEndpoint)
	}
	if entry.ClientRequestID == nil && c.ClientRequestID != "" {
		entry.ClientRequestID = strPtr(c.ClientRequestID)
	}
}

// streamCountersFromContext (2026-07-28 §5.5) returns the
// (chunksSent, chunkErrors) counters, preferring the per-request
// StreamCapture (single source of truth, pinned at finalisation)
// over the legacy RequestLogContext atomics. When the capture is
// attached we also refresh the log-context atomics so other readers
// stay in sync.
func streamCountersFromContext(c *RequestLogContext) (sent, errs int) {
	if c == nil {
		return 0, 0
	}
	if c.StreamCapture != nil {
		sent, errs = c.StreamCapture.ChunkCountersSnapshot()
		if sent < 0 {
			sent = 0
		}
		if errs < 0 {
			errs = 0
		}
		c.SetStreamChunkCounters(errs, sent)
		return sent, errs
	}
	return c.StreamChunksSentValue(), c.StreamChunkErrorsValue()
}
