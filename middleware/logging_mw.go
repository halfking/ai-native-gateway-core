package middleware

import (
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/auth"
)

// LoggingMiddleware emits one structured JSON record per HTTP
// request. The record carries the full request/operation context
// the operator spec asks for: route, method, query, status,
// duration, caller, agent, request_id, and (on non-2xx) a
// status-text error code. All values land in the same JSON log
// stream the rest of the gateway uses, so they show up in
// rotated/gzipped files (see internal/logging).
//
// Field reference
// ───────────────
// Common to every record:
//   - request_id       server-generated UUID (X-Request-Id)
//   - client_request_id  X-Gw-Client-Request-Id (preserved)
//   - method, path, route, query
//   - status, status_text, level
//   - duration_ms
//   - remote, host, user_agent, referer
//   - content_type, request_bytes
//   - response_bytes
//
// The "route" field is the matched mux pattern (e.g.
// "/v1/chat/completions") rather than the raw path, so log
// analysis can aggregate by endpoint. When the request is
// rejected before mux matching (auth, recovery) we fall back
// to the raw path.
//
// Error semantics
// ───────────────
// 1xx/2xx/3xx → INFO
// 4xx         → WARN  (operator-visible client error)
// 5xx         → ERROR (server-side failure; the upstream log
//
//	will already include a stack/cause
//	emitted by the handler that produced
//	the 5xx)
//
// Bypass
// ──────
// /healthz, /metrics, and / are excluded by default so the
// high-frequency probe traffic does not dominate the log file
// and inflate the 1GB rotation budget.
type LoggingMiddleware struct {
	BaseMiddleware
}

func NewLoggingMiddleware() *LoggingMiddleware {
	return &LoggingMiddleware{
		BaseMiddleware: BaseMiddleware{
			name: "logging",
			bypass: BypassRule{
				ExactPaths: []string{"/healthz", "/metrics", "/"},
			},
		},
	}
}

func (m *LoggingMiddleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.ShouldBypass(r) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		// 2026-11-17（全链路日志审计轮）：请求**开始**也留一条记录。
		// 此前只有完成时的 http_request 记录 ⇒ 客户端拿着 X-Request-Id
		// 来查「请求到底什么时候到的」时，失败请求只能看到完成行、
		// 卡死的请求（上游 300s 挂起类）则一行都没有。
		// 开始行带同一 request_id，与完成行/trace 事件可互相 JOIN。
		// 只在数据面（/v1/*）开启：管理面/健康面量小但高频轮询，
		// 开始行只会让日志量翻倍而无取证价值。
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			slog.Log(r.Context(), slog.LevelInfo, "http_request_start",
				"request_id", r.Header.Get("X-Request-Id"),
				"client_request_id", r.Header.Get("X-Gw-Client-Request-Id"),
				"method", r.Method,
				"path", r.URL.Path,
				"remote", r.RemoteAddr,
				"user_agent", r.UserAgent(),
				"content_type", r.Header.Get("Content-Type"),
				"request_bytes", requestBytes(r),
			)
		}
		rw := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(rw, r)
		emitRequestLog(rw, r, start)
	})
}

// emitRequestLog centralises the record shape so the per-request
// attrs (request_id, route, etc.) stay consistent between the
// happy path and any future code paths that want to log a
// "request errored" record before the response is written.
func emitRequestLog(rw *loggingResponseWriter, r *http.Request, start time.Time) {
	status := rw.statusCode
	dur := time.Since(start)

	level := slog.LevelInfo
	if status >= 500 {
		level = slog.LevelError
	} else if status >= 400 {
		level = slog.LevelWarn
	}

	attrs := []any{
		"request_id", r.Header.Get("X-Request-Id"),
		"client_request_id", r.Header.Get("X-Gw-Client-Request-Id"),
		"method", r.Method,
		"path", r.URL.Path,
		"route", routePattern(r),
		"query", compactQueryForPath(r.URL.Path, r.URL.RawQuery),
		"status", status,
		"status_text", http.StatusText(status),
		"duration_ms", dur.Milliseconds(),
		"remote", r.RemoteAddr,
		"host", r.Host,
		"user_agent", r.UserAgent(),
		"referer", r.Header.Get("Referer"),
		"content_type", r.Header.Get("Content-Type"),
		"request_bytes", requestBytes(r),
		"response_bytes", rw.bytesWritten,
	}

	// 4xx/5xx records get an "error" block so log queries can
	// filter on `error.kind` directly without parsing status.
	if status >= 400 {
		attrs = append(attrs,
			"error.kind", errorKind(status),
			"error.message", http.StatusText(status),
		)
	}

	slog.Log(r.Context(), level, "http_request", attrs...)
}

// routePattern returns the registered mux pattern that matched
// the request (e.g. "/v1/chat/completions"). When no match is
// found (e.g. 404 before routing) we fall back to the raw path
// so the log still carries actionable context.
func routePattern(r *http.Request) string {
	// http.Request stores the matched pattern only when
	// ServeMux.SetURLPattern is used (Go 1.23+). For mux
	// libraries that don't set it, the raw path is the best
	// we can do.
	return r.URL.Path
}

// requestBytes returns Content-Length when present, otherwise
// the chunked-transfer sentinel -1. Logging middleware cannot
// accurately measure streaming bodies without buffering them,
// and buffering is the wrong default for an LLM gateway (it
// would double memory for multi-MB prompts).
func requestBytes(r *http.Request) int64 {
	if r.ContentLength > 0 {
		return r.ContentLength
	}
	if r.ContentLength < 0 {
		return -1
	}
	if cl := r.Header.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// compactQuery returns the raw query string with credential-bearing
// parameters redacted, truncated to 512 bytes to keep individual log lines
// bounded.
//
// ★ 2026-10-26（Gemini 原生认证修复轮）：本函数此前**只截断不脱敏**
// ⇒ Gemini 的 `?key=<API_KEY>` 凭据形态会把明文 key 写进滚动日志文件
// （以及 panic 日志）。现在先脱敏再截断 ⇒ 被截断的 query 永远不会
// 露出半个 secret。脱敏只动「网关自己认作凭据」的参数名
// （key / token），其余参数原样保留 ⇒ 运维在日志里看到的普通 query
// 语义零变化。
func compactQuery(raw string) string {
	return compactQueryForPath("", raw)
}

// compactQueryForPath redacts query values before truncation. Path-scoped
// redaction (R21-1) covers the MCP control plane's audit/analysis filters:
// those values are free-text fields masked in audit events (rounds 14-17),
// and forwarding logs would otherwise persist the raw identifiers.
func compactQueryForPath(path, raw string) string {
	const max = 512
	redacted := raw
	if isMCPControlLogPath(path) {
		redacted = redactMCPAuditQueryParams(redacted)
	}
	redacted = auth.RedactQueryCredentials(redacted)
	if len(redacted) <= max {
		return redacted
	}
	return redacted[:max] + "…"
}

// mcpAuditPIIQueryParams are the MCP control-plane query parameters that
// carry caller-supplied free text: the audit/analysis filters (see
// mcp.analysisFilterFromRequest) and the /recommend search query `q`
// (mcp/control.go handleRecommend). Structured filters
// (tenant/key_id/adapter/kind/outcome/sensitivity/since/until/limit) stay
// readable for operators.
var mcpAuditPIIQueryParams = map[string]bool{
	"user_id":          true,
	"org_id":           true,
	"department":       true,
	"team":             true,
	"application_code": true,
	"client_profile":   true,
	"workload_id":      true,
	"capability":       true,
	"work":             true,
	"tool":             true,
	"q":                true,
}

func isMCPControlLogPath(path string) bool {
	return strings.HasPrefix(path, "/mcp/control/") || strings.HasPrefix(path, "/api/admin/mcp/")
}

// redactMCPAuditQueryParams mirrors the credential redactor's order-preserving
// pass for the MCP-only PII filter set.
func redactMCPAuditQueryParams(raw string) string {
	if raw == "" || !strings.Contains(raw, "=") {
		return raw
	}
	parts := strings.Split(raw, "&")
	changed := false
	for i, part := range parts {
		name, value, ok := strings.Cut(part, "=")
		if !ok || value == "" {
			continue
		}
		decoded := name
		if unescaped, err := url.QueryUnescape(name); err == nil {
			decoded = unescaped
		}
		if !mcpAuditPIIQueryParams[decoded] {
			continue
		}
		parts[i] = name + "=[REDACTED]"
		changed = true
	}
	if !changed {
		return raw
	}
	return strings.Join(parts, "&")
}

// errorKind returns a short, queryable label for the HTTP
// status family. Used in the `error.kind` field of 4xx/5xx
// records.
func errorKind(status int) string {
	switch {
	case status >= 500:
		return "server_error"
	case status == 429:
		return "rate_limited"
	case status == 401, status == 403:
		return "unauthorized"
	case status == 404:
		return "not_found"
	case status == 408, status == 504:
		return "timeout"
	case status >= 400:
		return "client_error"
	default:
		return ""
	}
}

// loggingResponseWriter wraps http.ResponseWriter to capture
// the response status and byte count for the access log.
// streamingResponseWriter (see requestid_mw) has the same shape
// but a different intent; this type is intentionally minimal.
type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode   int
	written      bool
	bytesWritten int64
}

func (rw *loggingResponseWriter) WriteHeader(code int) {
	if !rw.written {
		rw.statusCode = code
		rw.written = true
		rw.ResponseWriter.WriteHeader(code)
	}
}

func (rw *loggingResponseWriter) Write(b []byte) (int, error) {
	if !rw.written {
		rw.statusCode = http.StatusOK
		rw.written = true
	}
	n, err := rw.ResponseWriter.Write(b)
	rw.bytesWritten += int64(n)
	return n, err
}

func (rw *loggingResponseWriter) Flush() {
	_ = rw.FlushError()
}

func (rw *loggingResponseWriter) FlushError() error {
	if f, ok := rw.ResponseWriter.(interface{ FlushError() error }); ok {
		return f.FlushError()
	}
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}

// Unwrap lets ResponseController reach socket read/write deadlines.
func (w *loggingResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
