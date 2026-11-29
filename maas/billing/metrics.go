package billing

// 2026-11-29 P1 Task 5: 分层计费 Prometheus 监控指标（billing-next-steps 任务 5）。
//
// 本模块提供以下指标：
//   1. billing_config_cache_hits_total{layer="l1|l2|l3"} - 缓存命中计数
//   2. billing_config_cache_misses_total{layer="l1|l2|l3"} - 缓存未命中计数
//   3. billing_quota_usage_ratio{tenant_id} - 配额使用率 (0.0-1.0)
//   4. billing_quota_remaining_tokens{tenant_id} - 剩余配额 token 数
//   5. billing_pack_total_remaining{tenant_id} - 增值包总剩余量
//   6. billing_config_load_duration_seconds{layer} - 配置加载耗时
//   7. billing_usage_record_errors_total{mode} - 使用量记录失败计数
//
// 使用方式：
//   - Loader/Cache 在每次查询时调用 RecordCacheHit/Miss
//   - QuotaManager 在 RecordUsage 时调用 ObserveQuotaUsage
//   - PackManager 在扣减时调用 ObservePackUsage
//   - 定期（如每分钟）调用 CollectQuotaMetrics 更新 gauge

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// 缓存命中/未命中计数器
	cacheHitsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "billing_config_cache_hits_total",
			Help: "Total number of billing config cache hits by layer (l1=memory, l2=redis, l3=database)",
		},
		[]string{"layer"},
	)

	cacheMissesTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "billing_config_cache_misses_total",
			Help: "Total number of billing config cache misses by layer",
		},
		[]string{"layer"},
	)

	// 配额使用率 gauge（需要定期更新）
	quotaUsageRatio = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "billing_quota_usage_ratio",
			Help: "Quota usage ratio (0.0-1.0) for token_plan tenants",
		},
		[]string{"tenant_id"},
	)

	// 配额剩余量 gauge
	quotaRemainingTokens = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "billing_quota_remaining_tokens",
			Help: "Remaining quota tokens for token_plan tenants",
		},
		[]string{"tenant_id"},
	)

	// 增值包总剩余量 gauge
	packTotalRemaining = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "billing_pack_total_remaining",
			Help: "Total remaining tokens across all active booster packs",
		},
		[]string{"tenant_id"},
	)

	// 配置加载耗时直方图
	configLoadDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "billing_config_load_duration_seconds",
			Help:    "Duration of billing config load operations by layer",
			Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1},
		},
		[]string{"layer"},
	)

	// 使用量记录错误计数器
	usageRecordErrors = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "billing_usage_record_errors_total",
			Help: "Total number of usage recording errors by billing mode",
		},
		[]string{"mode"},
	)

	// ★ 2026-11-30 12h 审计轮 A-6：数据面 billing 引擎闸的三个指标。
	//
	// 缺陷：闸的 fail-open 语义（加载失败/引擎构建失败/算账失败一律放行）
	//   **无上界、无数值、无告警** ⇒ DB 持续故障时闸持续放行且零计费，
	//   运营侧无任何信号（闸内 metrics 引用数为 0）。本组指标把「闸放行了」
	//   与「闸为什么放行」变成可观测事实。
	billingGateRequests = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "billing_gate_requests_total",
			Help: "Data-plane billing engine gate decisions by result (allowed|blocked|fail_open)",
		},
		[]string{"result"},
	)
	billingGateFailures = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "billing_gate_failures_total",
			Help: "Data-plane billing engine gate failures by stage (config_load|engine_build|calculate|quota_record|pack_settle)",
		},
		[]string{"stage"},
	)
	billingGateActive = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "billing_gate_active",
			Help: "1 when the data-plane billing engine gate is wired and enabled, 0 otherwise",
		},
	)
)

// ★ 2026-11-30 12h 审计轮 A-6 记点。
//
// RecordBillingGateRequest 记闸的判定结果（allowed / blocked / fail_open）。
// ★ "fail_open" 与 "allowed" **必须分开**：allowed 是正常放行（计费成功），
//
//	fail_open 是「本该计费但没计成」的放行 ⇒ 运营需要盯的是后者。
func RecordBillingGateRequest(result string) {
	billingGateRequests.WithLabelValues(result).Inc()
}

// RecordBillingGateFailure 记闸在哪个阶段失败（fail-open 的原因）。
func RecordBillingGateFailure(stage string) {
	billingGateFailures.WithLabelValues(stage).Inc()
}

// SetBillingGateActive 记闸是否装配且开启（0 ⇒ 闸静默失活，
// ★ 覆盖「SetupStack 失败 ⇒ 整个数据面闸失活」这条无声路径）。
func SetBillingGateActive(active bool) {
	if active {
		billingGateActive.Set(1)
		return
	}
	billingGateActive.Set(0)
}

// RecordCacheHit 记录缓存命中（由 Loader/Cache 调用）。
//
// layer: "l1" (内存), "l2" (Redis), "l3" (数据库)
func RecordCacheHit(layer string) {
	cacheHitsTotal.WithLabelValues(layer).Inc()
}

// RecordCacheMiss 记录缓存未命中（由 Loader/Cache 调用）。
func RecordCacheMiss(layer string) {
	cacheMissesTotal.WithLabelValues(layer).Inc()
}

// ObserveConfigLoadDuration 记录配置加载耗时（由 Loader 调用）。
func ObserveConfigLoadDuration(layer string, duration time.Duration) {
	configLoadDuration.WithLabelValues(layer).Observe(duration.Seconds())
}

// RecordUsageRecordError 记录使用量记录失败（由 QuotaManager/PackManager 调用）。
func RecordUsageRecordError(mode string) {
	usageRecordErrors.WithLabelValues(mode).Inc()
}

// ObserveQuotaUsage 更新配额使用率指标（由 QuotaManager 或定期采集器调用）。
//
// 参数：
//   - tenantID: 租户 ID
//   - used: 已使用配额
//   - total: 总配额
//
// ★ A-5（12h 审计轮）：total <= 0（= 拿不到上限）时**不写任何一条**。
//
//	旧行为会写 remaining=0 ⇒ 制造「配额已耗尽」的假读数 ⇒ Prometheus 规则
//	`billing_quota_remaining_tokens<=0` **永久常亮**。写不出分母就不写，
//	让规则保持沉默而不是撒谎（缺席由 `absent()` 规则如实反映）。
func ObserveQuotaUsage(tenantID string, used, total int64) {
	if total <= 0 {
		return
	}
	ratio := float64(used) / float64(total)
	quotaUsageRatio.WithLabelValues(tenantID).Set(ratio)
	remaining := total - used
	if remaining < 0 {
		remaining = 0
	}
	quotaRemainingTokens.WithLabelValues(tenantID).Set(float64(remaining))
}

// ObservePackRemaining 更新增值包剩余量指标（由 PackManager 或定期采集器调用）。
func ObservePackRemaining(tenantID string, remaining int64) {
	packTotalRemaining.WithLabelValues(tenantID).Set(float64(remaining))
}

// CollectQuotaMetrics 定期采集配额指标（由定时任务调用，如每分钟）。
//
// 参数：
//   - quotaManager: 配额管理器
//   - tenantIDs: 需要采集的租户列表（生产环境应从配置表查询所有 token_plan 租户）
//
// 注意：当前简化实现不遍历租户，实际生产需要：
//  1. 查询所有 token_plan 租户
//  2. 调用 quotaManager.GetUsage 逐个采集
//  3. 更新 Prometheus gauge
//
// CollectQuotaMetrics 采集配额使用指标（由定时任务调用）。
//
// ★ A-5（12h 审计轮）：limits 是各租户的**月度配额上限**（由 QuotaLimitLister
//
//	提供）。RedisQuotaManager 自己拿不到上限 ⇒ usage.TotalQuota 恒 0 ⇒
//	旧实现把 total=0 传下去 ⇒ 使用率指标永不写入、剩余量恒 0 ⇒ 两条
//	Prometheus 规则永久常亮。修法：分母优先取管理器自带的 TotalQuota，
//	取不到时回落到 limits 的真值。
func CollectQuotaMetrics(ctx context.Context, quotaManager QuotaManager, tenantIDs []string, limits map[string]int64) {
	if quotaManager == nil {
		return
	}

	// 构造当前月份的 TimePeriod
	now := time.Now()
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 1, 0).Add(-time.Second)
	period := TimePeriod{Start: periodStart, End: periodEnd}

	for _, tenantID := range tenantIDs {
		usage, err := quotaManager.GetUsage(ctx, tenantID, period)
		if err != nil {
			slog.Warn("billing metrics: failed to collect quota usage",
				"tenant_id", tenantID,
				"error", err)
			continue
		}

		if usage != nil {
			total := usage.TotalQuota
			if total <= 0 {
				total = limits[tenantID]
			}
			ObserveQuotaUsage(tenantID, usage.UsedQuota, total)
		}
	}
}

// CollectPackMetrics 定期采集增值包指标（由定时任务调用）。
func CollectPackMetrics(ctx context.Context, packManager PackManager, tenantIDs []string) {
	if packManager == nil {
		return
	}

	for _, tenantID := range tenantIDs {
		remaining, err := packManager.GetTotalRemaining(ctx, tenantID)
		if err != nil {
			slog.Warn("billing metrics: failed to collect pack remaining",
				"tenant_id", tenantID,
				"error", err)
			continue
		}

		ObservePackRemaining(tenantID, remaining)
	}
}
