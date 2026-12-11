package main

import (
	"os"
	"strings"
	"testing"
)

// D-S4/D-S1 接线守卫（2026-11-14 审计轮；★ 2026-12-12 12h 审计轮按 C06 接线重钉 ★）：
//
// ① 管理性停用的插件**不得**被健康检查/自动重启复活（D-S1）——
//
//	HealthLoop 的 ShouldCheck 必须接到 pluginDisabledGate（→ IsDisabled）。
//
// ② activate/deactivate 不得改回「lifecycle 直调」（Restart/Stop）——
//
//	那会让停用只停在进程层，期望态与运行期的模型分裂。
//
// ★★ 2026-12-12 重钉原因（量具跟着判据走）★★
//
//	C06 接线（admin/plugins.go ＋ cmd/gateway/main.go）把 activate/deactivate
//	从「pluginapi 的运行期覆盖层」改成了「写 plugins.yml 期望态 ＋ 立即 reconcile」。
//	⇒ 原判据「main.go 里有 dedicated 路由且委托给 pluginapiHandler.ActivatePluginHandler」
//	**已随实现改形而失效**（守卫自己都写着 "refactored? re-evaluate guard"）。
//	★ 但判据要保护的**不变量没变**：管理员手动停用的插件不得被健康循环复活。
//	⇒ 现把守卫重钉到新接线上，并**加强**：新路径必须把期望态变化同步回
//	运行期豁免门（pluginDisabledGate），否则 D-S1 保护静默回归。
//
// 变异臂：
//
//	① 把 SetDesiredChangeHook 接线去掉 ⇒ 红（停用后被复活）；
//	② 把期望态同步换成 lifecycle 直调（makePluginActivateHandler）⇒ 红；
//	③ 把 pluginDisabledGate 从 pluginapiHandler.IsDisabled 改掉 ⇒ 红。
func TestPluginLifecycleRoutesDelegateToPluginAPIHandler(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ── ① 新接线必须存在：插件管理路由由 pluginMgmtHandler 注册 ──
	if !strings.Contains(text, "pluginMgmtHandler.RegisterPluginRoutes(") {
		t.Fatal("main.go: pluginMgmtHandler.RegisterPluginRoutes( missing — " +
			"C06 接线后插件的 list/get/activate/deactivate/nav 全靠它挂载（C14 路由盲区登记册也按新形态登记）")
	}

	// ── ② 期望态变化必须同步回运行期豁免门（D-S1 的新落点）──
	hookIdx := strings.Index(text, "pluginMgmtHandler.SetDesiredChangeHook(")
	if hookIdx < 0 {
		t.Fatal("D-S1 regression: pluginMgmtHandler.SetDesiredChangeHook( missing — " +
			"activate/deactivate 改走 plugins.yml 期望态后，pluginapi 的运行期停用覆盖层不再被写，\n" +
			"  ⇒ pluginDisabledGate 恒 false ⇒ HealthLoop 的 ShouldCheck 恒放行\n" +
			"  ⇒ **管理员手动停用的插件会被健康循环复活**（D-S1 保护静默回归）")
	}
	hookBlock := text[hookIdx : hookIdx+400]
	if !strings.Contains(hookBlock, "pluginapiHandler.SetDisabled(") {
		t.Fatalf("D-S1 regression: SetDesiredChangeHook 未把期望态变化同步到 pluginapiHandler.SetDisabled —— "+
			"停用后插件仍会被健康循环复活。\nblock: %s", hookBlock)
	}

	// ── ③ 豁免门本身仍必须来自 pluginapi 的覆盖层（D-S1 的原不变量）──
	if !strings.Contains(text, "pluginDisabledGate = pluginapiHandler.IsDisabled") {
		t.Fatal("D-S1 regression: pluginDisabledGate is not assigned from pluginapiHandler.IsDisabled — HealthLoop will revive admin-deactivated plugins")
	}
	if !strings.Contains(text, "ShouldCheck:      func(pluginID string) bool { return !pluginDisabledGate(pluginID) }") {
		t.Fatal("D-S1 regression: HealthLoop ShouldCheck is not wired to pluginDisabledGate")
	}

	// ── ④ 不得改回 lifecycle 直调（activate/deactivate 都一样）──
	for _, forbidden := range []string{"makePluginActivateHandler", "makePluginDeactivateHandler"} {
		if strings.Contains(hookBlock, forbidden) {
			t.Fatalf("D-S4 regression: 期望态变化通知里出现 %s —— lifecycle 直调会让停用只停在进程层，"+
				"期望态与运行期模型分裂（见审计 D-S1/D-S4）", forbidden)
		}
	}
}

// TestPluginLifecycleDedicatedRoutesNotReintroduced —— 防止有人把旧的 dedicated
// 路由形态悄悄接回来（那会让 pluginapi 的运行期覆盖层与 plugins.yml 期望态
// 变成两个并行的事实源）。
//
// ★ 与上面的守卫分工：上面守「D-S1 不变量在不在」，这里守「形态有没有分叉」。
func TestPluginLifecycleDedicatedRoutesNotReintroduced(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	for _, handler := range []string{
		"pluginapiHandler.ActivatePluginHandler",
		"pluginapiHandler.DeactivatePluginHandler",
	} {
		if strings.Contains(text, handler) {
			t.Fatalf("D-S4 regression: main.go 里重新出现 %s —— "+
				"activate/deactivate 的事实源已统一为 plugins.yml 期望态（admin.PluginManagementHandler）；\n"+
				"  再挂一条 pluginapi 的运行期路径 ⇒ 两个并行事实源 ⇒ 停用状态会分叉", handler)
		}
	}
}

func TestPluginHealthLoopRespectsAdminDisabledGate(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	if !strings.Contains(text, "pluginDisabledGate = pluginapiHandler.IsDisabled") {
		t.Fatal("D-S1 regression: pluginDisabledGate is not assigned from pluginapiHandler.IsDisabled — HealthLoop will revive admin-deactivated plugins")
	}
	if !strings.Contains(text, "ShouldCheck:      func(pluginID string) bool { return !pluginDisabledGate(pluginID) }") {
		t.Fatal("D-S1 regression: HealthLoop ShouldCheck is not wired to pluginDisabledGate")
	}
}
