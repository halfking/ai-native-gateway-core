package admin

// read_cache_endpoints_test.go — 逐端点验证本轮优化触及的后端读缓存面。
//
// 既有 read_cache_test.go 只验证通用包装器与两个代表性路径；验证轮要求
// 「对 API 逐个测试与验证」⇒ 本文件为每个被缓存的看板端点单独建子测试：
//   1. 路由注册（寄存器 + mux.Handler 命中真实 pattern，非 404）；
//   2. 真实 handler 在 db 不可用时返回 503 JSON，且两次调用均不落缓存；
//   3. 同路径成功 200 JSON：第二次请求命中 15s 缓存（next 只调 1 次）；
//   4. 不同认证作用域（租户）不共用缓存条目；
//   5. 非 GET（POST）不进入缓存计数。
// 同时逐个验证 usage-stats / tenant stats v2 / logs files|stats 的路由已注册。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kaixuan/llm-gateway-go/admin/dashboardapi"
	"github.com/kaixuan/llm-gateway-go/domains/metrics"
)

type dashboardEndpointCase struct {
	path    string
	handler func(*Handler) http.HandlerFunc
}

func dashboardCachedEndpointCases() []dashboardEndpointCase {
	return []dashboardEndpointCase{
		{"/api/admin/dashboard/session-overview", func(h *Handler) http.HandlerFunc { return h.handleDashboardSessionOverviewAudited }},
		{"/api/admin/dashboard/session-trend", func(h *Handler) http.HandlerFunc { return h.handleDashboardSessionTrend }},
		{"/api/admin/dashboard/session-health", func(h *Handler) http.HandlerFunc { return h.handleDashboardSessionHealth }},
		{"/api/admin/dashboard/session-active", func(h *Handler) http.HandlerFunc { return h.handleDashboardSessionActive }},
		{"/api/admin/dashboard/module-stats", func(h *Handler) http.HandlerFunc { return h.handleDashboardModuleStats }},
		{"/api/admin/dashboard/errors", func(h *Handler) http.HandlerFunc { return h.handleDashboardErrors }},
		{"/api/admin/dashboard/performance", func(h *Handler) http.HandlerFunc { return h.handleDashboardPerformance }},
		{"/api/admin/dashboard/v2/session-overview", func(h *Handler) http.HandlerFunc {
			return h.dashboardSessionV2(metrics.SessionDashboardOverview)
		}},
		{"/api/admin/dashboard/v2/session-trend", func(h *Handler) http.HandlerFunc {
			return h.dashboardSessionV2(metrics.SessionDashboardTrend)
		}},
		{"/api/admin/dashboard/v2/session-health", func(h *Handler) http.HandlerFunc {
			return h.dashboardSessionV2(metrics.SessionDashboardHealth)
		}},
		{"/api/admin/dashboard/v2/session-active", func(h *Handler) http.HandlerFunc {
			return h.dashboardSessionV2(metrics.SessionDashboardActive)
		}},
	}
}

func cachedEndpointAuthRequest(method, path string, auth *AuthContext) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	return SetAuthContext(req, auth)
}

// TestCachedReadEndpoints_RoutesRegistered 逐一验证 15 个缓存端点在路由表上
// 真实注册（mux.Handler 返回非空 pattern；否则是 404 = 没接线）。
func TestCachedReadEndpoints_RoutesRegistered(t *testing.T) {
	h := &Handler{}
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	// billing 路由在 db!=nil 块才注册；这里直接挂注册函数验证端点仍在 mux 上。
	h.registerBillingRoutes(mux)

	paths := []string{
		"/api/admin/billing/usage-stats",
		"/api/admin/tenants/v2/acme/stats",
		"/api/admin/logs/files",
		"/api/admin/logs/stats",
	}
	for _, tc := range dashboardCachedEndpointCases() {
		paths = append(paths, tc.path)
	}
	for _, p := range paths {
		p := p
		t.Run(p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			if _, pattern := mux.Handler(req); pattern == "" {
				t.Fatalf("route %s not registered on mux", p)
			}
		})
	}
}

// TestDashboardCachedEndpoints_PerEndpoint 为 11 个看板缓存端点逐个跑：
// 真实 handler 503 不缓存、成功 200 命中缓存、租户隔离、POST 不进缓存。
func TestDashboardCachedEndpoints_PerEndpoint(t *testing.T) {
	auth := &AuthContext{UserID: 1, TenantID: "default", Role: "super_admin"}
	otherAuth := &AuthContext{UserID: 2, TenantID: "acme", Role: "tenant_admin"}

	for _, tc := range dashboardCachedEndpointCases() {
		tc := tc
		t.Run(tc.path, func(t *testing.T) {
			// 1) 真实 handler（零值 Handler ⇒ db 不可用）必须返回 503 JSON 且不落缓存。
			hNil := &Handler{}
			for i := 0; i < 2; i++ {
				rec := httptest.NewRecorder()
				tc.handler(hNil)(rec, cachedEndpointAuthRequest(http.MethodGet, tc.path+"?days=7", auth))
				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("call %d status=%d body=%s, want 503", i+1, rec.Code, rec.Body.String())
				}
				if ct := rec.Header().Get("Content-Type"); !strings.Contains(strings.ToLower(ct), "json") {
					t.Fatalf("call %d content-type=%q, want JSON", i+1, ct)
				}
			}
			if got := hNil.responseReadCache().ll.Len(); got != 0 {
				t.Fatalf("503 responses must not be cached; cache len=%d", got)
			}

			// 2) 成功 200 JSON：同路径第二次命中 15s 缓存。
			hOK := &Handler{}
			var calls int32
			var authLost atomic.Bool
			next := func(w http.ResponseWriter, r *http.Request) {
				info, ok := dashboardapi.GetAuthInfoFromContext(r.Context())
				if !ok || info.TenantID == "" || info.UserID == "" {
					authLost.Store(true)
				}
				n := atomic.AddInt32(&calls, 1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, `{"endpoint":%q,"n":%d}`, tc.path, n)
			}
			rec1 := httptest.NewRecorder()
			hOK.serveDashboardAPI(rec1, cachedEndpointAuthRequest(http.MethodGet, tc.path+"?days=7", auth), next)
			rec2 := httptest.NewRecorder()
			hOK.serveDashboardAPI(rec2, cachedEndpointAuthRequest(http.MethodGet, tc.path+"?days=7", auth), next)
			if rec1.Code != http.StatusOK || rec2.Code != http.StatusOK {
				t.Fatalf("GET statuses=%d/%d body=%s", rec1.Code, rec2.Code, rec1.Body.String())
			}
			if rec1.Body.String() != rec2.Body.String() {
				t.Fatalf("cached body mismatch: %q vs %q", rec1.Body.String(), rec2.Body.String())
			}
			if got := atomic.LoadInt32(&calls); got != 1 {
				t.Fatalf("same-scope GET calls=%d, want 1 (cache hit)", got)
			}
			if authLost.Load() {
				t.Fatal("dashboardapi auth context lost on cached compute path (would cause 401)")
			}
			if got := hOK.responseReadCache().ll.Len(); got != 1 {
				t.Fatalf("cache len=%d after hit, want 1", got)
			}

			// 3) 身份作用域不同不得复用缓存。
			rec3 := httptest.NewRecorder()
			hOK.serveDashboardAPI(rec3, cachedEndpointAuthRequest(http.MethodGet, tc.path+"?days=7", otherAuth), next)
			if rec3.Code != http.StatusOK {
				t.Fatalf("other-scope status=%d body=%s", rec3.Code, rec3.Body.String())
			}
			if got := atomic.LoadInt32(&calls); got != 2 {
				t.Fatalf("other-scope GET calls=%d, want 2 (scope-isolated miss)", got)
			}

			// 4) 非 GET 不进入结果缓存（即使响应是 200 JSON）。
			for i := 0; i < 2; i++ {
				rec := httptest.NewRecorder()
				hOK.serveDashboardAPI(rec, cachedEndpointAuthRequest(http.MethodPost, tc.path, auth), next)
			}
			if got := atomic.LoadInt32(&calls); got != 4 {
				t.Fatalf("POST calls=%d, want 4 (non-GET never cached)", got)
			}
			if got := hOK.responseReadCache().ll.Len(); got != 2 {
				t.Fatalf("cache len=%d after POST calls, want 2 (GET scopes only)", got)
			}
		})
	}
}
