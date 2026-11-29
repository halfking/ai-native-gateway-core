package admin

// 2026-11-29 billing 引擎接线包判据（12h 审计 §三.A 处置方案 + handoff 任务 7/8）。
//
// 钉住三件事：
//  1. 接线门：RegisterRoutes 必须挂 /api/admin/billing/* 六个端点（防
//     「写了 handlers 没接线」的 L143 同型缺陷）；
//  2. 角色门：billing 面（billingAdmin 注入态）对无 super_admin 身份的
//     请求 403——财务敏感面与 bills 同级；
//  3. 降级门：billingAdmin 未注入时端点 503 而不是 404（存在性与装配
//     状态分开表达）。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func readFileOrPanic(name string) string {
	data, err := os.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// TestBillingRoutesRegistered_A3Wiring 接线门：六个 billing 端点必须在 mux 上。
// RegisterRoutes 的 db!=nil 块调用 registerBillingRoutes（与 bills/sales 同级）；
// 这里直接打 registerBillingRoutes 检查注册面，另以 TestBillingInRegisterRoutesDbBlock
// 钉住「RegisterRoutes 内必须调用 registerBillingRoutes」防接线被摘。
func TestBillingRoutesRegistered_A3Wiring(t *testing.T) {
	h := &Handler{}
	mux := http.NewServeMux()
	h.registerBillingRoutes(mux)

	paths := []string{
		"/api/admin/billing/configs/tenant_x",
		"/api/admin/billing/modes",
		"/api/admin/billing/plans",
		"/api/admin/billing/quotas/tenant_x",
		"/api/admin/billing/booster-packs",
		"/api/admin/billing/booster-packs/tenant_x",
	}
	for _, p := range paths {
		// nil billingAdmin ⇒ 命中路由后经角色闸 401/403（非 404）。判据是
		// 「路由存在且被角色闸包住」。
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		switch rec.Code {
		case http.StatusForbidden, http.StatusUnauthorized:
			// ✓ 路由在 + 角色闸在
		case http.StatusNotFound:
			t.Errorf("billing route %s not registered (404)", p)
		case http.StatusOK:
			t.Errorf("billing route %s reachable without credentials (200)", p)
		}
	}
}

// TestBillingInRegisterRoutesDbBlock 源码锚门：RegisterRoutes 的 db!=nil 块
// 必须调用 registerBillingRoutes（防「handlers 写了、接线没挂」回归）。
func TestBillingInRegisterRoutesDbBlock(t *testing.T) {
	src := readFileOrPanic("handler.go")
	if !strings.Contains(src, "h.registerBillingRoutes(mux)") {
		t.Fatal("RegisterRoutes must call h.registerBillingRoutes(mux) — billing surface unwired")
	}
}

// TestBillingSurfaceRoleGate 负控：非 super_admin 的 JWT 对 billing 面 403。
// （superAdmin 中间件在无有效身份时返回 401/403——两者都证明路由被角色闸
// 拦截，不会漏到业务层。）
func TestBillingSurfaceRoleGate(t *testing.T) {
	h := &Handler{}
	mux := http.NewServeMux()
	h.registerBillingRoutes(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/billing/modes", nil))
	switch rec.Code {
	case http.StatusForbidden, http.StatusUnauthorized:
		// 角色闸拦截 ✓（billingAdmin nil 也不该走到 200）
	case http.StatusNotFound:
		t.Fatalf("billing route missing (404)")
	case http.StatusOK:
		t.Fatal("200 ⇒ 路由没被角色闸包住")
	default:
		t.Errorf("billing surface must be role-gated, got status %d (want 401/403)", rec.Code)
	}
}

// TestBillingDegradedIs503Not404 降级门：路由在但组件未装配 ⇒ 503。
// 本测试的 Handler billingAdmin 为 nil ⇒ 除角色闸外的直连路径应 503。
func TestBillingDegradedIs503Not404(t *testing.T) {
	h := NewHandler(nil, "test-secret", nil, nil)
	// 绕过角色闸直接打业务 handler（中间件层已由 TestBillingSurfaceRoleGate 钉）
	rec := httptest.NewRecorder()
	h.handleBillingModes(rec, httptest.NewRequest(http.MethodGet, "/api/admin/billing/modes", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("unwired billing surface must 503, got %d", rec.Code)
	}
}

// TestBillingStackWiredInMain_A3b 源码锚门（2026-11-29 接线包第二批）：
// main.go 必须调用 billing.SetupStack 全组件装配（loader/cache/quota/pack），
// 不得退回「NewAdminAPI(adminDB, nil, nil, nil, nil, nil)」的 db-only 兜底
// 兜底形态只允许出现在 SetupStack 失败的降级分支（有 warn 日志守卫）。
func TestBillingStackWiredInMain_A3b(t *testing.T) {
	mainSrc := readFileOrPanic("../cmd/gateway/main.go")

	if !strings.Contains(mainSrc, "billing.SetupStack(") {
		t.Fatal("main.go must call billing.SetupStack — billing stack unwired (db-only bootstrap regression)")
	}
	if !strings.Contains(mainSrc, "SetBillingAdmin(billingAPI)") {
		t.Fatal("main.go must pass the full-stack AdminAPI to SetBillingAdmin")
	}
	// 兜底分支必须有降级日志（装配失败可观测）
	if !strings.Contains(mainSrc, "billing stack setup failed") {
		t.Fatal("main.go db-only fallback must log 'billing stack setup failed'")
	}
}
