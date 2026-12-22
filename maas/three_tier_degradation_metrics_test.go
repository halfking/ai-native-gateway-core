package maas

import (
	"os"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// TestThreeTierDegradation_ReasonsAreEmitted —— 三级扣减「降级」必须可观测。
//
// # 为什么要有这道门（背景：2026-12-22 L462／第 331 轮批判式审计）
//
// `maas/metrics_three_tier.go` 的注释把 `maas_three_tier_degradation_total` 的
// reason 维度声明为 `no_org_wallet|no_user_wallet|resolve_failed`，但**全仓
// recordThreeTierDegradation 只有四类调用点**（switch_read_failed / route.Reason ×3 /
// org_blacklisted）⇒ **声明的三条 reason 从未被任何代码写入**。
//
// 后果（211 实测）：白名单内租户 `quota-e2e-20261216` 在 2026-12-21 11:23–17:34 的
// 7 笔请求（临时 key 447–450，`owner_user` 为空）只落了 `granted` 一行租户层流水，
// 组织/用户层被跳过，而 Prometheus 里该租户**零 degradation 样本** ⇒
// 「白名单内租户的组织/用户层没扣」在监控面上完全不可见，验证脚本的
// `degradation_total(reason≠observe_only) = 0` 判据也因此恒为真（假门）。
//
// # 本门怎么判
//
//  1. 行为面：三个 reason 各自把带标签的 counter 加 1（钉住标签拼装与计数器身份）；
//  2. 源码面：三条降级路径的调用点必须存在（防止有人把指标调用删回「只有 slog」）。
//     ★ 为什么必须有源码面：扣减路径要 DB（TEST_DATABASE_URL）才能跑，
//     无库 CI 里那三条分支零覆盖 —— 这正是本缺陷能存活一个多月的原因。
func TestThreeTierDegradation_ReasonsAreEmitted(t *testing.T) {
	reasons := []string{"resolve_failed", "no_org_wallet", "no_user_wallet"}

	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			tenant := "degradation-metrics-test-" + reason
			before := testutil.ToFloat64(threeTierDegradation.WithLabelValues(tenant, reason))
			recordThreeTierDegradation(tenant, reason)
			after := testutil.ToFloat64(threeTierDegradation.WithLabelValues(tenant, reason))
			if after != before+1 {
				t.Fatalf("reason=%s: counter 期望 %v → %v，实际 %v", reason, before, before+1, after)
			}
		})
	}
}

// TestThreeTierDegradation_CallSitesPresent —— 三条降级路径的指标调用点必须留在源码里。
func TestThreeTierDegradation_CallSitesPresent(t *testing.T) {
	src, err := os.ReadFile("deduct_three_tier.go")
	if err != nil {
		t.Fatalf("读取 deduct_three_tier.go 失败：%v", err)
	}
	body := string(src)

	// 每条路径的调用点（reason 字面量必须与 metrics 注释一致）。
	required := []string{
		`recordThreeTierDegradation(tenantID, "resolve_failed")`,
		`recordThreeTierDegradation(tenantID, "no_org_wallet")`,
		`recordThreeTierDegradation(tenantID, "no_user_wallet")`,
	}
	for _, call := range required {
		if !strings.Contains(body, call) {
			t.Errorf("缺少降级指标调用点：%s\n"+
				"⇒ 该降级路径将退回「只有 slog、监控面不可见」的形态（L462 修复前的状态）。", call)
		}
	}

	// 反向门：扣减本体（deductThreeTier）里用户钱包「不存在」分支必须用 errors.Is 判定。
	// deductUserWallet 的 not-found 分支返回裸 pgx.ErrNoRows，但它的错误分支返回
	// fmt.Errorf 包装值；调用方若用 `err == pgx.ErrNoRows`，将来一旦改成包装错误就会
	// 静默失配（把「钱包不存在」当成真 DB 错误 ⇒ 整笔回滚）。
	// ★ 只看 no_user_wallet 调用点**前面一小段**：deductUserWallet 自身内部的
	//   `if err == pgx.ErrNoRows`（它读的是 pgx 裸返回值）是合法的，不在本门范围内。
	const userCall = `recordThreeTierDegradation(tenantID, "no_user_wallet")`
	idx := strings.Index(body, userCall)
	if idx < 0 {
		t.Fatalf("未找到 %s（应已被上面的 required 检查捕获）", userCall)
	}
	start := idx - 400
	if start < 0 {
		start = 0
	}
	window := body[start:idx]
	if !strings.Contains(window, "errors.Is(err, pgx.ErrNoRows)") {
		t.Errorf("no_user_wallet 调用点之前未使用 errors.Is(err, pgx.ErrNoRows) 判定；\n"+
			"窗口内容：\n%s", window)
	}
}

// TestThreeTierResolutionFailure_KeepsResolvedUserID —— R-L463-2 源码门。
//
// resolveUserOrgWithDefault 在「用户存在但无组织且租户无默认组织」时返回
// (userID>0, 0, err)。旧写法 `userID, orgID = 0, 0` 把已解析出的 userID 一并
// 丢弃 ⇒ 用户层也被跳过。本门钉住：resolve 失败分支不得再出现 `userID, orgID = 0, 0`，
// 必须只清 orgID（保留 userID）。
func TestThreeTierResolutionFailure_KeepsResolvedUserID(t *testing.T) {
	src, err := os.ReadFile("deduct_three_tier.go")
	if err != nil {
		t.Fatalf("读取 deduct_three_tier.go 失败：%v", err)
	}
	body := string(src)
	if strings.Contains(body, "userID, orgID = 0, 0") {
		t.Fatal("resolve 失败分支不得再把已解析出的 userID 一并置 0（R-L463-2）：" +
			"用户存在但无组织时，用户层仍应扣减，只跳过组织层")
	}
	const marker = `recordThreeTierDegradation(tenantID, "resolve_failed")`
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatalf("未找到 %s", marker)
	}
	tail := body[idx:]
	if len(tail) > 800 {
		tail = tail[:800]
	}
	if !strings.Contains(tail, "orgID = 0") {
		t.Errorf("resolve 失败分支必须显式清掉 orgID（只跳过组织层）；窗口内容：\n%s", tail)
	}
}
