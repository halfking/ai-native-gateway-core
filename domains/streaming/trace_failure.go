package streaming

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	gwtrace "github.com/kaixuan/llm-gateway-go/internal/trace"
)

// trace_failure.go —— 2026-12-17 请求流程日志审计（失败链路补齐）
//
// 审计背景（245 生产实测）：
//  1. 上游执行失败（provider_error / 上游 429）时链路里只有 receive_request →
//     route_resolve → request_complete，没有任何 upstream_request 事件说明
//     上游返回了什么；诊断只能靠账本 error_kind 猜。
//  2. request_complete 事件只有 details.failed_stage；error_kind /
//     failure_detail_code / failure_stage / 上游与客户端状态码都在账本里，
//     链路里看不到，导致「流程 Trace」与「请求账本」两处口径对不上。
//
// 本文件只做 best-effort 补齐（写失败不影响主流程）；写入 trace 的 error
// 摘要一律先经 errorsx.RedactCredentialShapes 脱敏并截断，正文/凭据不落链路。

const traceErrorSummaryMaxBytes = 400

// sanitizeTraceError 脱敏并压平错误文本，超长按 UTF-8 边界截断。
// 用于 trace 事件的 error / error_summary 字段：上游错误体可能回显凭据形态
// （Bearer / sk-*），而链路事件没有 telemetry 层那套脱敏。
func sanitizeTraceError(msg string) string {
	if msg == "" {
		return ""
	}
	cleaned := string(errorsx.RedactCredentialShapes([]byte(msg)))
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if len(cleaned) <= traceErrorSummaryMaxBytes {
		return cleaned
	}
	// 按 rune 边界截断，避免切出非法 UTF-8（PG JSONB 会拒绝）。
	cut := traceErrorSummaryMaxBytes
	for cut > 0 && !utf8.RuneStart(cleaned[cut]) {
		cut--
	}
	return cleaned[:cut] + "…"
}

// emitExecutionFailureTrace 在执行失败时补一条 upstream_request 失败事件，
// 记录本轮最终的上游 HTTP 状态、错误分类、尝试次数与脱敏错误摘要。
//
// 只在上游真的尝试过（tried>0）或拿到上游状态码时写；context budget 等
// 未出站的失败不写，避免把网关侧失败伪装成上游失败。
func (h *ChatHandler) emitExecutionFailureTrace(ctx context.Context, requestID string, execErr error) {
	if h == nil || h.traceRecorder == nil || requestID == "" || execErr == nil {
		return
	}
	var statusCode int
	var kind string
	var tried int
	var ee *executors.ExecuteError
	if errors.As(execErr, &ee) && ee != nil {
		tried = ee.Tried
		kind = string(ee.LastKind)
		if n := len(ee.Attempts); n > 0 {
			statusCode = ee.Attempts[n-1].HTTPStatus
		}
	}
	if statusCode == 0 {
		if ue, ok := extractUpstreamError(execErr); ok && ue != nil {
			statusCode = ue.StatusCode
		}
	}
	if tried <= 0 && statusCode <= 0 {
		return
	}
	// 客户端断连/超时导致的执行失败在 r.Context() 上已被取消 ⇒ trace 写入
	// 需脱离该 context，否则失败现场反而丢在最后一步。
	writeCtx := ctx
	if writeCtx == nil || writeCtx.Err() != nil {
		var cancel context.CancelFunc
		writeCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	h.emitTrace(writeCtx, requestID, gwtrace.UpstreamAttemptFailure(
		statusCode, kind, tried, sanitizeTraceError(inferencepath.DiagnosticText(ctx, execErr.Error()))))
}

// terminalTraceEvidence 把终态账本证据摊成 EventBuilder.WithDetails 的 kv 对。
// 每条证据都来自终态条目（或 logCtx 兜底），空值不写；不含任何正文。
func terminalTraceEvidence(c *RequestLogContext) []any {
	if c == nil {
		return nil
	}
	errCode := strings.TrimSpace(c.ErrCode)
	detail := strings.TrimSpace(c.FailureDetailOverride)
	stage := ""
	var upstreamStatus, clientStatus int
	if e := c.TerminalEntry(); e != nil {
		if e.ErrorKind != nil && strings.TrimSpace(*e.ErrorKind) != "" {
			errCode = strings.TrimSpace(*e.ErrorKind)
		}
		if e.FailureDetailCode != nil && strings.TrimSpace(*e.FailureDetailCode) != "" {
			detail = strings.TrimSpace(*e.FailureDetailCode)
		}
		if e.FailureStage != nil {
			stage = strings.TrimSpace(*e.FailureStage)
		}
		if e.UpstreamStatusCode != nil {
			upstreamStatus = *e.UpstreamStatusCode
		}
		if e.ClientStatusCode != nil {
			clientStatus = *e.ClientStatusCode
		}
	}
	var kv []any
	if errCode != "" {
		kv = append(kv, "error_kind", errCode)
	}
	if detail != "" {
		kv = append(kv, "failure_detail_code", detail)
	}
	if stage != "" {
		kv = append(kv, "failure_stage", stage)
	}
	if clientStatus > 0 {
		kv = append(kv, "client_status", clientStatus)
	}
	if upstreamStatus > 0 {
		kv = append(kv, "upstream_status", upstreamStatus)
	}
	return kv
}

// emitTerminalTrace 在 Finalize 之前写一条带账本证据的 request_complete 事件。
//
// Finalize 的 Lua 脚本发现已有 request_complete 时不会再插第二条，因此
// final_status / failed_at_stage 仍由 Finalize 统一落定，事件详情由这里补齐。
// 成功请求不写（保持原有链路形状不变）。
func (h *ChatHandler) emitTerminalTrace(ctx context.Context, requestID string, c *RequestLogContext, fs gwtrace.FinalStatus, failS gwtrace.Stage) {
	if h == nil || h.traceRecorder == nil || requestID == "" || c == nil {
		return
	}
	if fs == gwtrace.FinalSuccess {
		return
	}
	var summary string
	if !c.localInference() {
		summary = sanitizeTraceError(inferencepath.DiagnosticText(ctx, c.ErrMsg))
	}
	ev := gwtrace.RequestComplete(fs, failS, summary, nil)
	if kv := terminalTraceEvidence(c); len(kv) > 0 {
		ev = ev.WithDetails(kv...)
	}
	h.emitTrace(ctx, requestID, ev)
}
