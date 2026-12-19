package admin

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/admin/dashboardapi"
	"github.com/kaixuan/llm-gateway-go/domains/metrics"
)

const dashboardReadCacheTTL = 15 * time.Second

// cachedHTTPResponse 是经 serveDashboardAPI 捕获的成功响应快照。
type cachedHTTPResponse struct {
	status int
	header http.Header
	body   []byte
}

type capturingResponseWriter struct {
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
}

func newCapturingResponseWriter() *capturingResponseWriter {
	return &capturingResponseWriter{header: make(http.Header), status: http.StatusOK}
}

func (w *capturingResponseWriter) Header() http.Header { return w.header }

func (w *capturingResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.status = statusCode
	w.wroteHeader = true
}

func (w *capturingResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(p)
}

func writeCachedHTTPResponse(w http.ResponseWriter, resp *cachedHTTPResponse) {
	for k, vs := range resp.header {
		w.Header()[k] = append([]string(nil), vs...)
	}
	w.WriteHeader(resp.status)
	if len(resp.body) > 0 {
		_, _ = w.Write(resp.body)
	}
}

type dashboardResponseWriter struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
}

func (w *dashboardResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.statusCode = statusCode
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *dashboardResponseWriter) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (h *Handler) serveDashboardAPI(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	startedAt := time.Now()
	request := dashboardAPIRequest(r)
	auth := GetAuthContext(r)
	if r.Method == http.MethodGet && auth != nil {
		if h.serveDashboardAPICached(w, r, request, next, auth, startedAt) {
			return
		}
	}
	wrapped := &dashboardResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
	next(wrapped, request)
	h.recordDashboardAccess(r, auth, wrapped.statusCode, time.Since(startedAt), false)
}

// serveDashboardAPICached 处理 GET 看板请求的 TTL 结果缓存（15s + singleflight）。
// 仅缓存 200 且带 JSON Content-Type 的响应；返回 true 表示响应已写出。
func (h *Handler) serveDashboardAPICached(
	w http.ResponseWriter,
	r *http.Request,
	request *http.Request,
	next http.HandlerFunc,
	auth *AuthContext,
	startedAt time.Time,
) bool {
	rc := h.responseReadCache()
	key := "dashboard|" + r.URL.Path + "?" + r.URL.Query().Encode() + "|" + requestAuthScopeKey(r)
	if raw, ok := rc.get(key); ok {
		if cached, ok := raw.(*cachedHTTPResponse); ok {
			writeCachedHTTPResponse(w, cached)
			h.recordDashboardAccess(r, auth, cached.status, time.Since(startedAt), true)
			return true
		}
	}
	// 必须从 request.Context() 派生计算上下文：request 携带 dashboardapi 的
	// 认证信息（dashboardAPIRequest 注入）；若从 r.Context() 派生会丢掉该值，
	// 导致缓存路径上的真实 handler 全部返回 401 authentication required。
	raw, err := rc.getOrCompute(request.Context(), key, dashboardReadCacheTTL, func(base context.Context) (any, error) {
		cctx, cancel := context.WithTimeout(base, 30*time.Second)
		defer cancel()
		rec := newCapturingResponseWriter()
		next(rec, request.WithContext(cctx))
		out := &cachedHTTPResponse{
			status: rec.status,
			header: rec.header.Clone(),
			body:   append([]byte(nil), rec.body.Bytes()...),
		}
		// 只缓存成功 JSON 响应；其余响应交给调用方原样写出但不落缓存。
		if out.status != http.StatusOK || len(out.body) == 0 ||
			!strings.Contains(strings.ToLower(out.header.Get("Content-Type")), "json") {
			return uncacheable{Value: out}, nil
		}
		return out, nil
	})
	if err != nil {
		if r.Context().Err() != nil {
			// 调用方已断开：无需再写响应。
			return true
		}
		return false
	}
	out, ok := raw.(*cachedHTTPResponse)
	if !ok || out == nil {
		return false
	}
	writeCachedHTTPResponse(w, out)
	h.recordDashboardAccess(r, auth, out.status, time.Since(startedAt), false)
	return true
}

func (h *Handler) recordDashboardAccess(r *http.Request, auth *AuthContext, statusCode int, elapsed time.Duration, cacheHit bool) {
	if h.dashboardEventRecorder == nil || auth == nil {
		return
	}
	h.dashboardEventRecorder.RecordAccess(
		auth.TenantID,
		strconv.Itoa(auth.UserID),
		auth.Role,
		"",
		r.URL.Path,
		r.Method,
		statusCode,
		elapsed,
		cacheHit,
	)
}

func dashboardAPIRequest(r *http.Request) *http.Request {
	auth := GetAuthContext(r)
	if auth == nil {
		return r
	}
	info := dashboardapi.AuthInfo{
		UserID:       strconv.Itoa(auth.UserID),
		TenantID:     auth.TenantID,
		Username:     auth.Username,
		UserRole:     auth.Role,
		IsSuperAdmin: auth.Role == "super_admin",
		IsJWT:        auth.IsJWT,
	}
	return r.WithContext(dashboardapi.SetAuthInfoToContext(r.Context(), info))
}

func (h *Handler) handleDashboardSessionOverviewAudited(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewSessionOverviewHandler(h.db, nil)
	h.serveDashboardAPI(w, r, handler.HandleSessionOverview)
}

// handleDashboardSessionTrend 处理会话趋势请求
//
// GET /api/admin/dashboard/session-trend
func (h *Handler) handleDashboardSessionTrend(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewSessionTrendHandler(h.db)
	h.serveDashboardAPI(w, r, handler.HandleSessionTrend)
}

func (h *Handler) dashboardSessionV2(section metrics.SessionDashboardSection) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.serveDashboardAPI(w, r, func(w http.ResponseWriter, r *http.Request) {
			dashboardapi.HandleProjectedSessionDashboard(w, r, h.db, section)
		})
	}
}

// handleDashboardSessionHealth 处理会话健康度请求
//
// GET /api/admin/dashboard/session-health
func (h *Handler) handleDashboardSessionHealth(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewSessionHealthHandler(h.db)
	h.serveDashboardAPI(w, r, handler.HandleSessionHealth)
}

// handleDashboardSessionActive 处理活跃会话请求
//
// GET /api/admin/dashboard/session-active
func (h *Handler) handleDashboardSessionActive(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewSessionActiveHandler(h.db)
	h.serveDashboardAPI(w, r, handler.HandleSessionActive)
}

// handleDashboardModuleStats 处理模块统计请求
//
// GET /api/admin/dashboard/module-stats
func (h *Handler) handleDashboardModuleStats(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewModuleStatsHandler(h.db)
	h.serveDashboardAPI(w, r, handler.HandleModuleStats)
}

// handleDashboardErrors 处理错误统计请求
//
// GET /api/admin/dashboard/errors
func (h *Handler) handleDashboardErrors(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewErrorsHandler(h.db)
	h.serveDashboardAPI(w, r, handler.HandleErrors)
}

// handleDashboardPerformance 处理性能指标请求
//
// GET /api/admin/dashboard/performance
func (h *Handler) handleDashboardPerformance(w http.ResponseWriter, r *http.Request) {
	handler := dashboardapi.NewPerformanceHandler(h.db)
	h.serveDashboardAPI(w, r, handler.HandlePerformance)
}
