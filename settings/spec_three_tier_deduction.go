package settings

import (
	"log/slog"
	"strconv"
	"strings"
)

// ThreeTierDeductionSpecs —— 三级钱包扣减（租户→组织→用户）的分阶段启用开关
// （2026-12-17 分阶段启用方案）。
//
// 背景：三级扣减代码已就绪（maas/deduct_three_tier.go），但直接全量启用存在风险：
//   - 存量钱包余额快速变负
//   - policy=block 的钱包可能立即阻断请求
//   - 无法快速回滚（已扣减无法撤销）
//
// 分阶段策略：
//   Phase 0: 准备（存量钱包处理 + 监控就绪）
//   Phase 1: 观测模式（记录但不扣减，验证逻辑正确性）
//   Phase 2: 灰度启用（白名单租户真实扣减，观测负余额趋势）
//   Phase 3: 全量启用（清空白名单，渐进启用所有租户）
//
// ★ 语义安全边界：
//   - 全局开关默认 false ⇒ 激活前零行为变化（存量仍仅扣租户层）
//   - HotReload：改完下一个请求即生效，5 分钟内快速回滚
//   - 白名单机制：灰度期间仅影响指定租户
func ThreeTierDeductionSpecs() []*Spec {
	return []*Spec{
		{
			Key:         "billing.three_tier_deduction_enabled",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategoryRateLimit,
			Default:     false,
			Description: "启用三级钱包扣减（租户→组织→用户）",
			DescriptionLong: "false（默认）⇒ 完成侧仅扣租户层（存量行为）；" +
				"true ⇒ 完成侧调用 DeductCreditsThreeTier 同时扣三层钱包。" +
				"★ 分阶段启用：Phase 1 先开 observe_only 验证逻辑，Phase 2 用白名单灰度，Phase 3 清空白名单全量启用。" +
				"★ 快速回滚：关闭本开关 5 分钟内生效（HotReload），下一请求恢复仅扣租户层。",
			Unit:        "",
			DangerLevel: Dangerous,
			HotReload:   true,
		},
		{
			Key:         "billing.three_tier_observe_only",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategoryRateLimit,
			Default:     false,
			// ★ 2026-12-18：Safe → Dangerous。
			//   ★ 原标 Safe 的理由是「只是观测、不动钱」——★ 但 2026-12-18 的
			//   ★ P0 修复把观测模式改成了「**回落只扣租户层**」⇒ ★ 它**确实
			//   ★ 改变扣减金额**（相对「开三级扣减」少扣 org/user 两层）⇒
			//   ★ 管理面必须按财务风险提示 ⇒ ★ 与 tenant_whitelist 同级 ★。
			DangerLevel: Dangerous,
			Description: "三级扣减观测模式（记录但不实际扣减）",
			DescriptionLong: "true ⇒ 记录扣减意图到日志 + 指标，但不实际修改钱包余额（Phase 1 观测期）；" +
				"false（默认）⇒ 正常扣减。" +
				"★ 用途：Phase 1 验证扣减逻辑正确性、影响面评估，零风险观测 3-7 天。" +
				"★ 指标：maas_three_tier_observe_mode_hits_total 记录观测命中次数。",
			Unit:        "",
			HotReload:   true,
		},
		{
			Key:         "billing.three_tier_tenant_whitelist",
			Type:        TypeString,
			Scope:       ScopePlatform,
			Category:    CategoryRateLimit,
			Default:     "",
			Description: "启用三级扣减的租户白名单（空=全部租户，逗号分隔）",
			DescriptionLong: "空字符串（默认）⇒ 所有租户启用（需 three_tier_deduction_enabled=true）；" +
				"非空 ⇒ 仅白名单内租户启用（Phase 2 灰度）。" +
				"★ 用途：Phase 2 灰度期间限制影响范围，先在测试租户验证 7-14 天。" +
				"★ 格式：逗号分隔，如 \"quota-e2e-20261216,internal-test-1\"",
			Unit:        "",
			DangerLevel: Dangerous,
			HotReload:   true,
		},
		{
			Key:         "billing.three_tier_org_blacklist",
			Type:        TypeString,
			Scope:       ScopePlatform,
			Category:    CategoryRateLimit,
			Default:     "",
			// ★ 2026-12-18：Safe → Dangerous（同 observe_only 的理由：
			//   ★ 命中黑名单 ⇒ 回落只扣租户层 ⇒ **金额会变** ★）。
			DangerLevel: Dangerous,
			Description: "禁用三级扣减的组织 ID 黑名单（逗号分隔）",
			DescriptionLong: "空字符串（默认）⇒ 无组织被禁用；" +
				"非空 ⇒ 黑名单内组织跳过三级扣减（仅扣租户层）。" +
				"★ 用途：紧急关闭特定组织的扣减（发现 bug 或异常扣减时）。" +
				"★ 格式：逗号分隔数字，如 \"113,456,789\"",
			Unit:        "",
			HotReload:   true,
		},
	}
}

// ThreeTierDeductionEnabled —— 判定体运行时读取口（HotReload，读失败按默认 false）。
func ThreeTierDeductionEnabled() bool {
	return GetPlatformBool("billing.three_tier_deduction_enabled", false)
}

// ThreeTierObserveOnly —— 判定体运行时读取口（HotReload，读失败按默认 false）。
func ThreeTierObserveOnly() bool {
	return GetPlatformBool("billing.three_tier_observe_only", false)
}

// ThreeTierTenantWhitelist —— 判定体运行时读取口（HotReload，读失败按默认空数组）。
// 格式：逗号分隔的租户 ID，如 "quota-e2e-20261216,internal-test-1"
func ThreeTierTenantWhitelist() []string {
	str := GetPlatformString("billing.three_tier_tenant_whitelist", "")
	if str == "" {
		return []string{}
	}
	parts := strings.Split(str, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// ThreeTierOrgBlacklist —— 判定体运行时读取口（HotReload，读失败按默认空数组）。
// 格式：逗号分隔的组织 ID 数字，如 "113,456,789"
func ThreeTierOrgBlacklist() []int64 {
	str := GetPlatformString("billing.three_tier_org_blacklist", "")
	if str == "" {
		return []int64{}
	}
	parts := strings.Split(str, ",")
	result := make([]int64, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		// ★ 2026-12-18：改用 strconv.ParseInt（★ **要求整串消费** ★）。
		//   原实现 fmt.Sscanf(trimmed, "%d", &id) 只吃**数字前缀** ⇒
		//   "113abc" / "113.5" 都会被解析成 113 ⇒ 配置里一个手滑就能把
		//   别的组织误列入黑名单（★ 黑名单是「紧急关闭扣减」的闸 ★）。
		id, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			slog.Warn("settings: three_tier org blacklist entry is not a valid int, skipped",
				"entry", trimmed, "error", err)
			continue
		}
		if id <= 0 {
			// ★ 组织 ID 是正整数（serial）⇒ 非正值一律无效（★ 负数会把
			//   「不存在的组织」写进黑名单、看起来像配过、实则永远不命中 ★）。
			slog.Warn("settings: three_tier org blacklist entry is not a positive id, skipped",
				"entry", trimmed)
			continue
		}
		result = append(result, id)
	}
	return result
}
