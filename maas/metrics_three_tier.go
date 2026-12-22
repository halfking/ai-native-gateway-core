package maas

import (
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// metrics_three_tier.go —— 三级钱包扣减的监控指标（2026-12-17 分阶段启用方案）。
//
// 指标说明：
//   - maas_three_tier_deduction_total：三级扣减调用次数（按租户 + 结果分组）
//   - maas_three_tier_deduction_credits_total：三级扣减的 credits 总量（按租户 + 层级分组）
//   - maas_three_tier_observe_mode_hits_total：观测模式命中次数（Phase 1 验证）
//   - maas_three_tier_whitelist_skip_total：白名单过滤次数（Phase 2 灰度）
//   - maas_three_tier_blacklist_skip_total：黑名单过滤次数（紧急关闭）
//
// 告警规则：
//   - 失败率 > 1%（5 分钟窗口；★ 2026-12-23 L466 起 success 只含三层齐全，
//     降级提交记 degraded ⇒ 失败率分母应取 success+degraded+failure）
//   - 负余额深度 < -10000（10 分钟窗口）

var (
	// threeTierDeductionTotal 三级扣减调用次数
	// result: success|degraded|failure|skipped
	//   ★ 2026-12-23（L466／第 335 轮，R-L463-4）：原口径提交即记 success，无法区分
	//   「三层齐全」与「降级后只扣租户层/两层」。现拆分：
	//   - success  = 三层齐全（tenant+org+user 均已扣减并提交）
	//   - degraded = 事务提交但未三层齐全（缺失原因见 threeTierDegradation 的 reason）
	//   - failure  = 事务未提交 / 扣减出错
	//   - skipped  = 开关未启用/观测模式/白名单过滤/黑名单过滤
	threeTierDeductionTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "maas",
			Name:      "three_tier_deduction_total",
			Help:      "Total number of three-tier deduction calls",
		},
		[]string{"tenant_id", "result"},
	)

	// threeTierDeductionCredits 三级扣减的 credits 总量
	// tier: tenant|org|user
	threeTierDeductionCredits = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "maas",
			Name:      "three_tier_deduction_credits_total",
			Help:      "Total credits deducted by three-tier deduction",
		},
		[]string{"tenant_id", "tier"},
	)

	// threeTierObserveModeHits 观测模式命中次数（Phase 1）
	threeTierObserveModeHits = promauto.NewCounter(
		prometheus.CounterOpts{
			Namespace: "maas",
			Name:      "three_tier_observe_mode_hits_total",
			Help:      "Total number of observe-only mode hits (Phase 1 validation)",
		},
	)

	// threeTierWhitelistSkip 白名单过滤次数（Phase 2）
	threeTierWhitelistSkip = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "maas",
			Name:      "three_tier_whitelist_skip_total",
			Help:      "Total number of tenants skipped by whitelist (Phase 2 gradual rollout)",
		},
		[]string{"tenant_id"},
	)

	// threeTierBlacklistSkip 黑名单过滤次数（紧急关闭）
	threeTierBlacklistSkip = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "maas",
			Name:      "three_tier_blacklist_skip_total",
			Help:      "Total number of orgs skipped by blacklist (emergency shutoff)",
		},
		[]string{"tenant_id", "org_id"},
	)

	// threeTierDegradation 降级次数（钱包不存在等）
	//
	// ★ 2026-12-22（L462／第 331 轮）订正：此前本注释只列
	//   no_org_wallet|no_user_wallet|resolve_failed，而**这三条从未被任何代码写入**
	//   （全仓 recordThreeTierDegradation 只有 switch_read_failed / route.Reason /
	//   org_blacklisted 四类调用点）⇒ 组织/用户层「没扣」在监控面上完全不可见。
	//   现已补齐三个调用点，下面这份清单与实现一致：
	threeTierDegradation = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "maas",
			Name:      "three_tier_degradation_total",
			Help:      "Total number of three-tier deduction degradations",
		},
		// reason 取值（与 deduct_three_tier.go 的调用点一一对应）：
		//   switch_off | observe_only | not_whitelisted  —— 路由回落（decideThreeTierRoute）
		//   org_blacklisted                            —— 组织黑名单闸
		//   switch_read_failed                         —— 开关读失败
		//   resolve_failed                             —— owner 解析失败（用户不存在/无组织）
		//   no_org_wallet | no_user_wallet             —— 该层钱包行不存在
		[]string{"tenant_id", "reason"},
	)
)

// recordThreeTierDeduction 记录三级扣减调用（在 DeductCreditsThreeTier 中调用）
func recordThreeTierDeduction(tenantID string, result string) {
	threeTierDeductionTotal.WithLabelValues(tenantID, result).Inc()
}

// recordThreeTierCredits 记录三级扣减的 credits 量（在 deductThreeTier 中调用）
func recordThreeTierCredits(tenantID string, tier string, credits int64) {
	threeTierDeductionCredits.WithLabelValues(tenantID, tier).Add(float64(credits))
}

// recordObserveModeHit 记录观测模式命中（在观测模式分支调用）
func recordObserveModeHit() {
	threeTierObserveModeHits.Inc()
}

// recordWhitelistSkip 记录白名单过滤（在白名单判定分支调用）
func recordWhitelistSkip(tenantID string) {
	threeTierWhitelistSkip.WithLabelValues(tenantID).Inc()
}

// recordBlacklistSkip 记录黑名单过滤（在黑名单判定分支调用）
// ★ 2026-12-18 修：原实现 `string(rune(orgID))` 把 int 转成**单个字符**
//   （如 113 → "q"）⇒ 标签值不可读且会碰撞。改用 strconv.Itoa。
func recordBlacklistSkip(tenantID string, orgID int) {
	threeTierBlacklistSkip.WithLabelValues(tenantID, strconv.Itoa(orgID)).Inc()
}

// recordThreeTierDegradation 记录降级（在降级分支调用）
func recordThreeTierDegradation(tenantID string, reason string) {
	threeTierDegradation.WithLabelValues(tenantID, reason).Inc()
}
