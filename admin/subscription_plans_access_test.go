package admin

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

// 这组断言钉住「套餐目录端点」的权限矩阵。
//
// 背景（2026-12-08）：这组断言是为了钉住一次**真实踩过的坑** ——
// 「把中间件从 h.superAdmin 换成 h.admin ⇒ tenant_admin 可访问」这个判断
// **是错的**：handler 内部还有第二道 super_admin 闸
// （`auth.Role != "super_admin" && auth.Role != "admin_key"` ⇒ 403），
// 只改中间件的话实际行为**完全不变**。
// ⇒ 判定必须抽成**可单测的纯函数**，并且把「读/写」「有无租户绑定」一起钉住，
// 否则下一次改权限模型时又会「以为改了、其实没改」。

func TestSubscriptionPlanAccessDecision(t *testing.T) {
	cases := []struct {
		name        string
		auth        *AuthContext
		method      string
		wantAllowed bool
		wantStatus  int
	}{
		{"super_admin 读", &AuthContext{Role: "super_admin", TenantID: "t1"}, http.MethodGet, true, 0},
		{"super_admin 写", &AuthContext{Role: "super_admin", TenantID: "t1"}, http.MethodPost, true, 0},
		{"admin_key 写", &AuthContext{Role: "admin_key"}, http.MethodPost, true, 0},
		{"tenant_admin 有租户绑定 读", &AuthContext{Role: "tenant_admin", TenantID: "t1"}, http.MethodGet, true, 0},
		{"tenant_admin 有租户绑定 写", &AuthContext{Role: "tenant_admin", TenantID: "t1"}, http.MethodPost, false, http.StatusForbidden},
		{"tenant_admin 无租户绑定 读", &AuthContext{Role: "tenant_admin"}, http.MethodGet, false, http.StatusForbidden},
		{"普通用户 读", &AuthContext{Role: "user", TenantID: "t1"}, http.MethodGet, false, http.StatusForbidden},
		{"未认证", nil, http.MethodGet, false, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allowed, status, msg := subscriptionPlanAccessDecision(tc.auth, tc.method)
			if allowed != tc.wantAllowed {
				t.Fatalf("allowed = %v (msg=%q), want %v", allowed, msg, tc.wantAllowed)
			}
			if !allowed && status != tc.wantStatus {
				t.Fatalf("status = %d (msg=%q), want %d", status, msg, tc.wantStatus)
			}
		})
	}
}

// TestSubscriptionPlansRouteUsesDualRoleMiddleware 防止有人把路由改回
// h.superAdmin：那会让 tenant_admin 又被挡在门外，而 handler 里的判定仍在
// ⇒ 变成「看起来有权限模型、实际 tenant_admin 永远拿不到」的静默回归。
func TestSubscriptionPlansRouteUsesDualRoleMiddleware(t *testing.T) {
	src, err := os.ReadFile("billing_handlers.go")
	if err != nil {
		t.Fatalf("read billing_handlers.go: %v", err)
	}
	text := string(src)
	plansRoutes := 0
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "/api/admin/subscription-plans") {
			continue
		}
		plansRoutes++
		if !strings.Contains(line, "h.subscriptionPlanTenantAdmin(") {
			t.Fatalf("路由未走双角色中间件：%s\n"+
				"（改回 h.superAdmin 会让 tenant_admin 又被挡在门外，而 handler 判定仍在 ⇒ 静默回归）",
				strings.TrimSpace(line))
		}
	}
	if plansRoutes == 0 {
		t.Fatal("billing_handlers.go 里找不到 /api/admin/subscription-plans 路由 —— 路由被改名/删除？")
	}
}
