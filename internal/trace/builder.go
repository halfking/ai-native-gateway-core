package trace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	i18n "github.com/kaixuan/llm-gateway-go/i18n"
)

// StageDisplayName 把 Stage 映射到 i18n key (前端 i18n 表用,后端只填占位)。
//
// 不在后端做实际翻译,避免后端耦合前端 i18n 资源。
// 后端只填 "trace.stage.receive_request" 这种 key,前端查表替换。
func StageDisplayNameKey(s Stage) string {
	return "trace.stage." + string(s)
}

// EventBuilder 是给调用方用的"事件构造器",按阶段封装常用字段。
//
// 用法示例:
//
//	trace.ReceiveRequest("POST", "/v1/chat/completions", "1.2.3.4").Append(ctx, recorder, requestID)
//
// 所有方法都返回 EventBuilder,可链式调用 .WithDuration / .WithDetails。
type EventBuilder struct {
	stage    Stage
	module   Module
	status   Status
	duration time.Duration
	details  map[string]any
	errMsg   string
	snap     *Snapshot
	ts       time.Time
}

// ReceiveRequest 构造 receive_request 事件。
func ReceiveRequest(method, path, clientIP string) EventBuilder {
	return EventBuilder{
		stage:  StageReceiveRequest,
		module: ModuleMiddleware,
		status: StatusSuccess,
		details: map[string]any{
			"method":    method,
			"path":      path,
			"client_ip": clientIP,
		},
	}
}

// Authenticate 构造 authenticate 事件。
func Authenticate(apiKeyID int64, tenantID string, ok bool) EventBuilder {
	st := StatusSuccess
	errMsg := ""
	if !ok {
		st = StatusFailed
		errMsg = "auth_failed"
	}
	return EventBuilder{
		stage:  StageAuthenticate,
		module: ModuleAuth,
		status: st,
		errMsg: errMsg,
		details: map[string]any{
			"api_key_id": apiKeyID,
			"tenant_id":  tenantID,
		},
	}
}

// RateLimitCheck 构造 rate_limit_check 事件。
func RateLimitCheck(passed bool, kind string, remaining int) EventBuilder {
	st := StatusSuccess
	if !passed {
		st = StatusFailed
	}
	return EventBuilder{
		stage:  StageRateLimit,
		module: ModuleRatelimit,
		status: st,
		details: map[string]any{
			"passed":    passed,
			"kind":      kind,
			"remaining": remaining,
		},
	}
}

// BodyParse 构造 body_parse 事件。
func BodyParse(bodySize int, err error) EventBuilder {
	st := StatusSuccess
	errMsg := ""
	if err != nil {
		st = StatusFailed
		errMsg = err.Error()
	}
	return EventBuilder{
		stage:  StageBodyParse,
		module: ModuleHandler,
		status: st,
		errMsg: errMsg,
		details: map[string]any{
			"body_size": bodySize,
		},
	}
}

// SessionLookup 构造 session_lookup 事件。
func SessionLookup(sessionID string, isNew bool, err error) EventBuilder {
	st := StatusSuccess
	errMsg := ""
	if err != nil {
		st = StatusFailed
		errMsg = err.Error()
	}
	return EventBuilder{
		stage:  StageSessionLookup,
		module: ModuleSession,
		status: st,
		errMsg: errMsg,
		details: map[string]any{
			"session_id": sessionID,
			"is_new":     isNew,
		},
	}
}

// RouteResolve 构造 route_resolve 事件。
func RouteResolve(model string, candidateCount int) EventBuilder {
	return EventBuilder{
		stage:  StageRouteResolve,
		module: ModuleHandler,
		status: StatusSuccess,
		details: map[string]any{
			"model":           model,
			"candidate_count": candidateCount,
		},
	}
}

// RouteCredential 构造 route_credential 事件。
func RouteCredential(providerID, credentialID int, model, rawModel, tier, billingMode string) EventBuilder {
	return EventBuilder{
		stage:  StageRouteCredential,
		module: ModuleExecutor,
		status: StatusSuccess,
		details: map[string]any{
			"provider_id":   providerID,
			"credential_id": credentialID,
			"model":         model,
			"raw_model":     rawModel,
			"tier":          tier,
			"billing_mode":  billingMode,
		},
	}
}

// UpstreamRequest 构造 upstream_request 事件。
func UpstreamRequest(url string, timeoutMs int, viaProxy bool) EventBuilder {
	return EventBuilder{
		stage:  StageUpstreamRequest,
		module: ModuleUpstream,
		status: StatusSuccess,
		details: map[string]any{
			"url":        sanitizeTraceURL(url),
			"timeout_ms": timeoutMs,
			"via_proxy":  viaProxy,
		},
	}
}

// UpstreamFailure 是 UpstreamRequest 的失败版本 (带 Snapshot)。
func UpstreamFailure(url string, statusCode int, err error, model string, credentialID int) EventBuilder {
	eb := EventBuilder{
		stage:  StageUpstreamRequest,
		module: ModuleUpstream,
		status: StatusFailed,
		errMsg: fmt.Sprintf("http_status=%d err=%v", statusCode, err),
		details: map[string]any{
			"url":         sanitizeTraceURL(url),
			"http_status": statusCode,
		},
	}
	if err != nil {
		eb.details["error"] = err.Error()
	}
	if statusCode > 0 {
		eb.details["http_status"] = statusCode
	}
	if hint := classifyUpstreamError(err, statusCode); hint != "" {
		eb.details["failure_hint"] = hint
	}
	return eb
}

// UpstreamFailureWithBody carries the upstream HTTP status and a body digest.
// Raw response bodies and headers never enter trace storage.
func sanitizeTraceURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String()
}

func UpstreamFailureWithBody(url string, uErr error) EventBuilder {
	eb := EventBuilder{
		stage:  StageUpstreamRequest,
		module: ModuleUpstream,
		status: StatusFailed,
		errMsg: "upstream request failed",
		details: map[string]any{
			"url": sanitizeTraceURL(url),
		},
	}
	if uErr == nil {
		return eb
	}

	// Keep trace decoupled from the concrete upstream package while allowing
	// errors.As to traverse ExecuteError/retry/fmt.Errorf wrapping chains.
	type upstreamError interface {
		error
		UpstreamStatusCode() int
		UpstreamBody() []byte
	}

	var statusCode int
	var body []byte
	var ue upstreamError
	if errors.As(uErr, &ue) {
		statusCode = ue.UpstreamStatusCode()
		body = ue.UpstreamBody()
	}

	if statusCode > 0 {
		eb.details["http_status"] = statusCode
	}
	if len(body) > 0 {
		eb.details["response_body_len"] = len(body)
		eb.details["response_body_sha256"] = fmt.Sprintf("%x", sha256.Sum256(body))
	}

	hint := classifyUpstreamError(uErr, statusCode)
	if hint == "" {
		hint = "upstream_error"
	}
	eb.errMsg = hint
	eb.details["error"] = hint
	eb.details["failure_hint"] = hint

	return eb
}

// UpstreamAttemptFailure 构造「上游执行失败」的摘要事件（失败链路补齐）。
//
// 背景（2026-12-17 审计）：上游调用失败时此前链路里只有 route_resolve →
// request_complete，没有任何事件说明上游返回了什么（245 实测 provider_error /
// rate_limit 样本皆如此），诊断只能靠账本的 error_kind 猜。这里把 handler
// 收到的最终执行错误压成一条 upstream_request 失败事件，携带上游 HTTP 状态、
// 错误分类、尝试次数与脱敏后的错误摘要（调用方负责脱敏与截断）。
func UpstreamAttemptFailure(statusCode int, errKind string, tried int, errSummary string) EventBuilder {
	details := map[string]any{}
	if statusCode > 0 {
		details["http_status"] = statusCode
	}
	if errKind != "" {
		details["error_kind"] = errKind
	}
	if tried > 0 {
		details["tried"] = tried
	}
	if errSummary != "" {
		details["error_summary"] = errSummary
	}
	return EventBuilder{
		stage:   StageUpstreamRequest,
		module:  ModuleUpstream,
		status:  StatusFailed,
		errMsg:  errSummary,
		details: details,
	}
}

// StreamStart 构造 stream_start 事件。
func StreamStart(ttfbMs int) EventBuilder {
	return EventBuilder{
		stage:  StageStreamStart,
		module: ModuleUpstream,
		status: StatusSuccess,
		details: map[string]any{
			"ttfb_ms": ttfbMs,
		},
	}
}

// StreamChunk 构造 stream_chunk 事件（按一次请求汇总写入，而非每个 chunk 写 Redis）。
func StreamChunk(chunkCount int, totalBytes int) EventBuilder {
	return EventBuilder{
		stage:  StageStreamChunk,
		module: ModuleUpstream,
		status: StatusSuccess,
		details: map[string]any{
			"chunk_count": chunkCount,
			"total_bytes": totalBytes,
		},
	}
}

// StreamComplete 构造 stream_complete 事件 (流式响应结束)。
func StreamComplete(chunkCount int, totalBytes int, finishReason string) EventBuilder {
	return EventBuilder{
		stage:  StageStreamComplete,
		module: ModuleUpstream,
		status: StatusSuccess,
		details: map[string]any{
			"chunk_count":   chunkCount,
			"total_bytes":   totalBytes,
			"finish_reason": finishReason,
		},
	}
}

// RequestComplete 构造 request_complete 事件 (整次请求退出)。
func RequestComplete(finalStatus FinalStatus, failedStage Stage, errMsg string, snapshot *Snapshot) EventBuilder {
	eb := EventBuilder{
		stage:  StageRequestComplete,
		module: ModuleHandler,
		status: Status(finalStatus), // 复用 Status 枚举(final_status 也是 success/failed/timeout)
		errMsg: errMsg,
		details: map[string]any{
			"failed_stage": string(failedStage),
		},
		snap: snapshot,
	}
	return eb
}

// ─── 链式方法 ────────────────────────────────────────────────────────────────

// WithDuration 显式指定 duration (覆盖 time.Since)。
func (b EventBuilder) WithDuration(d time.Duration) EventBuilder {
	b.duration = d
	return b
}

// WithDetails 追加 details 字段 (后写覆盖先写)。
func (b EventBuilder) WithDetails(kv ...any) EventBuilder {
	if b.details == nil {
		b.details = map[string]any{}
	}
	for i := 0; i+1 < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			continue
		}
		b.details[k] = kv[i+1]
	}
	return b
}

// WithError 设置错误信息。
func (b EventBuilder) WithError(err error) EventBuilder {
	if err != nil {
		b.status = StatusFailed
		b.errMsg = err.Error()
	}
	return b
}

// WithSnapshot 在失败事件上挂载快照。
func (b EventBuilder) WithSnapshot(snap *Snapshot) EventBuilder {
	b.snap = snap
	return b
}

// WithTimestamp 显式指定时间 (用于"事件发生 → 注入 trace" 中间有时延的情况)。
func (b EventBuilder) WithTimestamp(ts time.Time) EventBuilder {
	b.ts = ts
	return b
}

// Build 渲染为 TraceEvent。供 Append 时使用。
func (b EventBuilder) Build() TraceEvent {
	ts := b.ts
	if ts.IsZero() {
		ts = time.Now()
	}
	return TraceEvent{
		Stage:      b.stage,
		StageName:  StageDisplayNameKey(b.stage),
		Module:     b.module,
		Timestamp:  ts,
		DurationMs: int(b.duration.Milliseconds()),
		Status:     b.status,
		Details:    b.details,
		Error:      b.errMsg,
		Snapshot:   b.snap,
	}
}

// Append 一站式调用: Build + recorder.Append。
func (b EventBuilder) Append(ctx context.Context, rec Recorder, requestID string) {
	if rec == nil || requestID == "" {
		return
	}
	ev := b.Build()
	// 2026-11-17（全链路日志审计轮）：每个 trace 阶段事件同步镜像一条
	// slog 记录（gw_trace_stage）。此前阶段事件只进 Redis/PG trace 视图，
	// 滚动日志里看不到「请求走到了哪一阶段」——运维在日志里只搜
	// request_id 时，收到的是散点（upstream_http_attempt 等），没有阶段
	// 序列。镜像后日志行与 trace 视图同 key 可对账。镜像只在数据面
	// 事件（emitTrace 调用点）发生，管理面不受影响；级别按事件状态
	// 分档：failed=Warn、success=Debug，避免正常流量刷屏。
	if ev.Stage != "" && ev.Stage != StageRequestComplete {
		lvl := slog.LevelDebug
		if ev.Status == StatusFailed || ev.Status == StatusTimeout {
			lvl = slog.LevelWarn
		}
		attrs := make([]any, 0, 8)
		attrs = append(attrs,
			"request_id", requestID,
			"stage", string(ev.Stage),
			"module", string(ev.Module),
			"status", string(ev.Status),
			"duration_ms", ev.DurationMs,
		)
		for k, v := range ev.Details {
			// details 只允许元数据（emitTrace 注释：正文/凭据严禁进入），
			// 这里原样透传保持与 trace 视图一致。
			attrs = append(attrs, "detail_"+k, v)
		}
		if ev.Error != "" {
			attrs = append(attrs, "error", ev.Error)
		}
		slog.Log(ctx, lvl, "gw_trace_stage", attrs...)
	}
	if err := rec.Append(ctx, requestID, ev); err != nil {
		// recorder 内部已经 slog.Warn,这里 swallow。
		_ = err
	}
}

// ExternalHookBlock (W3, 2026-11-25) constructs external_hook_block event.
// Called when an external hook blocks a request via onRequest decision.
func ExternalHookBlock(stage, reason string) EventBuilder {
	return EventBuilder{
		stage:  Stage("external_hook_block"),
		module: ModuleHooks,
		status: StatusFailed,
		errMsg: reason,
		details: map[string]any{
			"stage":  stage,
			"reason": reason,
		},
	}
}

// ExternalHookRewrite (W3, 2026-11-25) constructs external_hook_rewrite event.
// Called when an external hook rewrites the request body via onRequest decision.
func ExternalHookRewrite(stage string) EventBuilder {
	return EventBuilder{
		stage:  Stage("external_hook_rewrite"),
		module: ModuleHooks,
		status: StatusSuccess,
		details: map[string]any{
			"stage": stage,
		},
	}
}

// ExternalHookCapture (W3, 2026-11-25) constructs external_hook_capture event.
// Called when an external hook captures response metadata via onResponse (fire-and-forget).
func ExternalHookCapture(stage string) EventBuilder {
	return EventBuilder{
		stage:  Stage("external_hook_capture"),
		module: ModuleHooks,
		status: StatusSuccess,
		details: map[string]any{
			"stage": stage,
		},
	}
}

// ─── 辅助 ────────────────────────────────────────────────────────────────────

// classifyUpstreamError 把上游错误归类为人可读提示。
// 与 docs/design/request-trace-system.md §4 的 ai-prompt 维度对应。
func classifyUpstreamError(err error, statusCode int) string {
	if err == nil && statusCode == 0 {
		return ""
	}
	// A readable HTTP response is not a transport failure, even when the error
	// carrying it has been wrapped by retry/execution layers.
	switch {
	case statusCode >= 500:
		return "upstream_5xx"
	case statusCode == 429:
		return "upstream_rate_limit"
	case statusCode == 401, statusCode == 403:
		return "upstream_auth_error"
	case statusCode == 404:
		return "upstream_not_found"
	case statusCode >= 400:
		return "upstream_4xx"
	}
	if err != nil {
		msg := err.Error()
		switch {
		case contains(msg, "timeout"):
			return "upstream_timeout"
		case contains(msg, "connection refused"):
			return "upstream_unreachable"
		case contains(msg, "reset"):
			return "upstream_reset"
		case contains(msg, "i/o"):
			return "upstream_io_error"
		}
		return "upstream_network_error"
	}
	return ""
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Avoid unused import: i18n reserved for future backend-side message catalog.
var _ = i18n.T
