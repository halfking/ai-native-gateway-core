package billing

// 2026-11-29 P1 Task 4: 分层计费定时任务（billing-next-steps 任务 4）。
//
// SetupCronJobs 配置三个定时任务：
//   1. 配额重置（每月 1 号 0 点）：遍历所有 token_plan 客户，重置配额
//   2. 增值包过期检查（每天 0 点）：遍历所有租户，检查过期的 booster_pack
//   3. 热数据预加载（每 5 分钟）：调用 Loader.PreloadHotConfigs 预热缓存
//
// 参数：
//   - loader: 配置加载器（提供 PreloadHotConfigs 和租户枚举）
//   - quotaManager: 配额管理器（提供 ResetQuota）
//   - packManager: 增值包管理器（提供 ExpirePacks）
//
// 返回的 stop 函数用于优雅停机（调用 stop() 停止所有定时任务）。

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"
)

// TenantLister 提供租户枚举能力（用于定时任务）。
type TenantLister interface {
	ListTenantsByMode(ctx context.Context, mode BillingMode) ([]string, error)
}

// QuotaLimitLister 可选接口：能列出各租户当前的**月度配额上限**。
//
// ★ 为什么需要它（12h 审计轮 A-5）：配额使用率 = used / total，而
//
//	RedisQuotaManager 只持有 Redis 计数器 ⇒ 它只知道 used、**拿不到
//	total** ⇒ total 恒 0 ⇒
//	① `billing_quota_usage_ratio` **永不写入**（ObserveQuotaUsage 的
//	   `if total > 0` 分支从不进入）；
//	② `billing_quota_remaining_tokens` **恒 0**（remaining = 0-used 被 clamp）。
//	⇒ Prometheus 规则 `absent(billing_quota_usage_ratio)==1` 与
//	`billing_quota_remaining_tokens<=0` **永久常亮** ⇒ 常亮告警淹没真告警。
//
// ★ total 的真值在 billing_configs.engine_config.monthly_quota；它与引擎
//
//	自己的比较 totalUsed > MonthlyQuota **同量纲**（都是 credits）⇒ 本项
//	**不涉及** A-1 的 token/credits 单位契约（那项仍待 owner 裁决）。
type QuotaLimitLister interface {
	ListTenantQuotaLimits(ctx context.Context, mode BillingMode) (map[string]int64, error)
}

// CronJobs 定时任务句柄（用于停止）。
type CronJobs struct {
	stopChan chan struct{}
	done     chan struct{}
}

// SetupCronJobs 启动定时任务，返回句柄用于停止。
//
// 参数：
//   - lister: 租户枚举器（提供 ListTenantsByMode，用于配额重置）
//   - preloader: 配置预加载器（提供 PreloadHotConfigs，用于缓存预热）
//   - quotaManager: 配额管理器（nil 时跳过配额重置任务）
//   - packManager: 增值包管理器（nil 时跳过过期检查任务）
//   - windowReader: 窗口配额读取器（nil 时跳过窗口配额采集，2026-12-04 L332）
//   - windowConfigLister: 窗口配额**配置**查询器（nil 时跳过窗口配额采集，
//     2026-12-05 L341）
//   - subscriptionResetter: 订阅配额重置器（nil 时跳过按订阅周期重置，
//     2026-12-08；非 nil 时优先使用，替代旧的每月1号统一重置）
//
// ★ ★★ **★ 为什么【窗口配置查询器】要【单独成一个参数】、★ 而不像原来那样
// ★ 对 lister 做类型断言 ★★（★ 2026-12-05 L341 轮实测出的真缺陷 ★）：
//
//	原实现：`if configLister, ok := lister.(WindowQuotaConfigLister); ok {…}`
//	⇒ 而生产装配传的 lister 是 `*DatabaseConfigLoader`（TenantLister 的实现）
//	⇒ 它的方法清单里**没有** `ListTenantWindowConfigs`
//	⇒ ⇒ **断言恒失败** ⇒ ⇒ 窗口配额指标**编译通过但静默不出数**
//	⇒ ⇒ 而 `NewDBWindowQuotaConfigLister` 全仓**零实例化** ⇒ 没人接得上
//
// ★ ⇒ **所以【断言是错的接缝】**：★ 它把「实现者恰好也实现了另一个接口」
// ★ 当成了接线 ⇒ ⇒ 编译期与运行期都**不报错** ⇒ ⇒ 指标面静默缺失
// ★ ⇒ **修法＝把依赖【显式声明】成参数** ⇒ ⇒ 少传就是少装（可见）、
// ★ 多传就是真接上（可验）★
//
// ★ 而【为什么不是「让 DatabaseConfigLoader 实现该接口」】★：
// ★ 那会把「加载单个租户配置」与「枚举全量窗口配置」两种职责混进一个类型
// ★ ⇒ 而窗口配置枚举有自己的查询形态（jsonb_array_length 过滤）⇒ **分家更清楚** ★
//
// 至少一个参数非 nil 才启动 cron 循环；全部为 nil 时返回 no-op 句柄。
func SetupCronJobs(
	lister TenantLister,
	preloader *DatabaseConfigLoader,
	quotaManager QuotaManager,
	packManager PackManager,
	windowReader WindowQuotaReader,
	windowConfigLister WindowQuotaConfigLister,
	subscriptionResetter *SubscriptionQuotaResetter,
) *CronJobs {
	if lister == nil && preloader == nil && quotaManager == nil && packManager == nil &&
		windowReader == nil && windowConfigLister == nil && subscriptionResetter == nil {
		slog.Warn("billing cron: all components nil, no jobs scheduled")
		return &CronJobs{} // no-op
	}

	cj := &CronJobs{
		stopChan: make(chan struct{}),
		done:     make(chan struct{}),
	}

	go cj.run(lister, preloader, quotaManager, packManager, windowReader, windowConfigLister, subscriptionResetter)
	slog.Info("billing cron jobs started")
	return cj
}

// Stop 停止所有定时任务并等待清理完成。
func (cj *CronJobs) Stop() {
	if cj.stopChan == nil {
		return // no-op
	}
	close(cj.stopChan)
	<-cj.done
	slog.Info("billing cron jobs stopped")
}

// run 是主循环，每分钟检查一次是否到了执行时间。
func (cj *CronJobs) run(
	lister TenantLister,
	preloader *DatabaseConfigLoader,
	quotaManager QuotaManager,
	packManager PackManager,
	windowReader WindowQuotaReader,
	windowConfigLister WindowQuotaConfigLister,
	subscriptionResetter *SubscriptionQuotaResetter,
) {
	defer close(cj.done)

	// ★ 兜底 recover（2026-12-14 12h 审计轮补）：本循环是**后台 goroutine**
	// ★ ⇒ 任一计费任务 panic 会带崩整个网关进程；且 panic 路径下
	// ★ `defer close(cj.done)` 不会执行 ⇒ Stop() 会永久等待 done 通道。
	defer func() {
		if r := recover(); r != nil {
			slog.Error("billing cron: panic recovered",
				"panic", r,
				"stack", string(debug.Stack()))
		}
	}()

	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	var lastQuotaReset time.Time
	var lastPackExpiry time.Time
	var lastPreload time.Time
	var lastMetricsCollect time.Time

	for {
		select {
		case <-cj.stopChan:
			return
		case now := <-ticker.C:
			// 任务 1: 配额重置（2026-12-08 改进：优先使用按订阅周期重置）
			//
			// ★ 旧实现：每月 1 号统一重置所有租户 ⇒ 流量尖峰 + 用户预期不符
			// ★ 新实现：每天检查，只重置到了订阅周期的租户（如：15 号订阅 ⇒ 每月 15 号重置）
			//
			// 优先级：subscriptionResetter（新） > 旧的统一重置（向后兼容）
			if subscriptionResetter != nil && shouldCheckPackExpiry(now, lastQuotaReset) {
				// 每天 0 点检查是否有租户到了重置日
				slog.Info("billing cron: starting subscription-based quota reset")
				// ★ 用闭包包住（2026-12-14 12h 审计轮补）：cancel 改为 defer
				// ★ ⇒ 既不会在 panic 路径下泄漏 5 分钟 ctx，也不会把 cancel
				// ★ 推迟到整个 run() 退出（那会让 ctx 在整个主循环期间都挂着）。
				func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
					defer cancel()
					if err := subscriptionResetter.ResetDueSubscriptions(ctx); err != nil {
						slog.Error("billing cron: subscription quota reset failed", "error", err)
					}
				}()
				lastQuotaReset = now
			} else if lister != nil && quotaManager != nil && shouldResetQuota(now, lastQuotaReset) {
				// fallback：旧的每月 1 号统一重置（向后兼容，subscriptionResetter 为 nil 时使用）
				slog.Info("billing cron: starting legacy monthly quota reset (all tenants on day 1)")
				resetMonthlyQuotas(lister, quotaManager)
				lastQuotaReset = now
			}

			// 任务 2: 增值包过期检查（每天 0 点）
			if packManager != nil && shouldCheckPackExpiry(now, lastPackExpiry) {
				slog.Info("billing cron: starting daily pack expiry check")
				checkExpiredPacks(lister, packManager)
				lastPackExpiry = now
			}

			// 任务 3: 热数据预加载（每 5 分钟）
			if preloader != nil && shouldPreload(now, lastPreload) {
				slog.Debug("billing cron: starting hot config preload")
				preloadHotConfigs(preloader)
				lastPreload = now
			}

			// 任务 4: 指标采集（每分钟，2026-11-29 P1 Task 5 + 2026-12-04 L332）
			if shouldCollectMetrics(now, lastMetricsCollect) {
				collectMetrics(lister, quotaManager, packManager, windowReader, windowConfigLister)
				lastMetricsCollect = now
			}
		}
	}
}

// shouldResetQuota 检查是否到了每月配额重置时间（每月 1 号 0:00-0:59）。
func shouldResetQuota(now, last time.Time) bool {
	// 每月 1 号，且距上次重置超过 20 小时（避免同一天重复重置）
	return now.Day() == 1 && now.Hour() == 0 && now.Sub(last) > 20*time.Hour
}

// shouldCheckPackExpiry 检查是否到了每日过期检查时间（每天 0:00-0:59）。
func shouldCheckPackExpiry(now, last time.Time) bool {
	// 每天 0 点，且距上次检查超过 20 小时
	return now.Hour() == 0 && now.Sub(last) > 20*time.Hour
}

// shouldPreload 检查是否到了预加载时间（每 5 分钟，分钟数能被 5 整除）。
func shouldPreload(now, last time.Time) bool {
	// 每 5 分钟，且距上次预加载超过 4 分钟（避免重复）
	return now.Minute()%5 == 0 && now.Sub(last) > 4*time.Minute
}

// shouldCollectMetrics 检查是否到了指标采集时间（每分钟）。
func shouldCollectMetrics(now, last time.Time) bool {
	// 每分钟采集一次，避免重复（距上次超过 50 秒）
	return now.Sub(last) > 50*time.Second
}

// resetMonthlyQuotas 遍历所有 token_plan 客户，重置配额。
func resetMonthlyQuotas(lister TenantLister, quotaManager QuotaManager) {
	if lister == nil || quotaManager == nil {
		slog.Warn("billing cron: quota reset skipped (lister or quota manager nil)")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 查询所有 token_plan 租户
	tenantIDs, err := lister.ListTenantsByMode(ctx, ModeTokenPlan)
	if err != nil {
		slog.Error("billing cron: failed to list token_plan tenants", "error", err)
		return
	}

	if len(tenantIDs) == 0 {
		slog.Info("billing cron: no token_plan tenants to reset")
		return
	}

	// 构造当前月份的 TimePeriod
	now := time.Now()
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 1, 0).Add(-time.Second)
	period := TimePeriod{Start: periodStart, End: periodEnd}

	successCount := 0
	failCount := 0

	// 逐个重置配额
	for _, tenantID := range tenantIDs {
		if err := quotaManager.ResetQuota(ctx, tenantID, period); err != nil {
			slog.Error("billing cron: quota reset failed",
				"tenant_id", tenantID,
				"error", err)
			failCount++
		} else {
			successCount++
		}
	}

	slog.Info("billing cron: monthly quota reset completed",
		"total", len(tenantIDs),
		"success", successCount,
		"failed", failCount)
}

// checkExpiredPacks 遍历所有 booster_pack 租户，检查并过期增值包。
//
// ★ 12h 审计轮 A-7：旧实现**传空 tenantID**（注释写「ExpirePacks 的语义：
// tenantID 为空时检查所有租户（如果支持）」——**实际不支持**）：
// DBPackManager.ExpirePacks 的 SQL 是 `WHERE tenant_id = $1` ⇒ 空串匹配不到
// 任何真实租户行 ⇒ **过期增值包永远清不掉**，而 cron 仍打印「pack expiry
// check completed」＝**假成功**。
// 修法：**逐租户调用**（不改已投递通道的 SQL 语义 ⇒ 不触碰存量库对账）。
func checkExpiredPacks(lister TenantLister, packManager PackManager) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if lister == nil || packManager == nil {
		slog.Warn("billing cron: pack expiry check skipped (lister or pack manager nil)")
		return
	}

	tenantIDs, err := lister.ListTenantsByMode(ctx, ModeBoosterPack)
	if err != nil {
		slog.Error("billing cron: failed to list booster_pack tenants", "error", err)
		return
	}
	if len(tenantIDs) == 0 {
		slog.Info("billing cron: no booster_pack tenants to expire")
		return
	}

	failed := 0
	for _, tenantID := range tenantIDs {
		if err := packManager.ExpirePacks(ctx, tenantID); err != nil {
			failed++
			slog.Error("billing cron: pack expiry failed", "tenant_id", tenantID, "error", err)
		}
	}
	if failed > 0 {
		// ★ 不再打印「completed」——有租户失败就不是完成（假成功比不成功更坏）。
		slog.Error("billing cron: pack expiry check incomplete",
			"tenants", len(tenantIDs), "failed", failed)
		return
	}
	slog.Info("billing cron: pack expiry check completed", "tenants", len(tenantIDs))
}

// preloadHotConfigs 预加载热数据（最活跃的 N 个租户配置）。
func preloadHotConfigs(loader *DatabaseConfigLoader) {
	if loader == nil {
		return // 降级：loader 未装配
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 预加载前 1000 个热配置（按访问频率）
	if err := loader.PreloadHotConfigs(ctx, 1000); err != nil {
		slog.Error("billing cron: hot config preload failed", "error", err)
	}
}

// collectMetrics 采集配额、增值包和窗口配额指标（2026-11-29 P1 Task 5 + 2026-12-04 L332）。
//
// ★ windowConfigLister 是【显式入参】而不是对 lister 做类型断言
// （★ 2026-12-05 L341：★ 原断言对生产装配恒失败 ⇒ 指标静默不出数 ★）。
func collectMetrics(
	lister TenantLister,
	quotaManager QuotaManager,
	packManager PackManager,
	windowReader WindowQuotaReader,
	windowConfigLister WindowQuotaConfigLister,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 采集 token_plan 租户的配额指标
	if lister != nil && quotaManager != nil {
		tenantIDs, err := lister.ListTenantsByMode(ctx, ModeTokenPlan)
		if err != nil {
			slog.Warn("billing metrics: failed to list token_plan tenants", "error", err)
		} else {
			// A-5：把各租户的**月度配额上限**一并取来 ⇒ 使用率/剩余量指标
			// 才有分母（否则分母恒 0 ⇒ 两条告警永久常亮）。
			limits := map[string]int64{}
			if ql, ok := lister.(QuotaLimitLister); ok {
				limits, err = ql.ListTenantQuotaLimits(ctx, ModeTokenPlan)
				if err != nil {
					slog.Warn("billing metrics: failed to list tenant quota limits", "error", err)
					limits = map[string]int64{}
				}
			}
			CollectQuotaMetrics(ctx, quotaManager, tenantIDs, limits)
		}
	}

	// 采集增值包租户的剩余量指标
	if lister != nil && packManager != nil {
		tenantIDs, err := lister.ListTenantsByMode(ctx, ModeBoosterPack)
		if err != nil {
			slog.Warn("billing metrics: failed to list booster_pack tenants", "error", err)
		} else {
			CollectPackMetrics(ctx, packManager, tenantIDs)
		}
	}

	// 采集窗口配额指标（2026-12-04 L332；★ 2026-12-05 L341 改显式入参 ★）
	//
	// ★ 两个依赖缺一不可：
	//   - windowReader：能读窗口**用量**（Redis 面）
	//   - windowConfigLister：能列窗口**配置**（PG 面）
	// ★ 而原实现把后者写成对 lister 的类型断言 ⇒ 生产恒失败 ⇒ **静默不出数**
	if windowReader != nil && windowConfigLister != nil {
		tenantWindows, err := windowConfigLister.ListTenantWindowConfigs(ctx)
		if err != nil {
			slog.Warn("billing metrics: failed to list window configs", "error", err)
		} else {
			CollectWindowQuotaMetrics(ctx, windowReader, tenantWindows)
		}
	}
}
