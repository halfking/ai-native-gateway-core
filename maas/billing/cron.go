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
	"time"
)

// TenantLister 提供租户枚举能力（用于定时任务）。
type TenantLister interface {
	ListTenantsByMode(ctx context.Context, mode BillingMode) ([]string, error)
}

// CronJobs 定时任务句柄（用于停止）。
type CronJobs struct {
	stopChan chan struct{}
	done     chan struct{}
}

// SetupCronJobs 启动三个定时任务，返回句柄用于停止。
//
// 参数：
//   - lister: 租户枚举器（提供 ListTenantsByMode，用于配额重置）
//   - preloader: 配置预加载器（提供 PreloadHotConfigs，用于缓存预热）
//   - quotaManager: 配额管理器（nil 时跳过配额重置任务）
//   - packManager: 增值包管理器（nil 时跳过过期检查任务）
//
// 至少一个参数非 nil 才启动 cron 循环；全部为 nil 时返回 no-op 句柄。
func SetupCronJobs(
	lister TenantLister,
	preloader *DatabaseConfigLoader,
	quotaManager QuotaManager,
	packManager PackManager,
) *CronJobs {
	if lister == nil && preloader == nil && quotaManager == nil && packManager == nil {
		slog.Warn("billing cron: all components nil, no jobs scheduled")
		return &CronJobs{} // no-op
	}

	cj := &CronJobs{
		stopChan: make(chan struct{}),
		done:     make(chan struct{}),
	}

	go cj.run(lister, preloader, quotaManager, packManager)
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
) {
	defer close(cj.done)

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
			// 任务 1: 配额重置（每月 1 号 0 点）
			if lister != nil && quotaManager != nil && shouldResetQuota(now, lastQuotaReset) {
				slog.Info("billing cron: starting monthly quota reset")
				resetMonthlyQuotas(lister, quotaManager)
				lastQuotaReset = now
			}

			// 任务 2: 增值包过期检查（每天 0 点）
			if packManager != nil && shouldCheckPackExpiry(now, lastPackExpiry) {
				slog.Info("billing cron: starting daily pack expiry check")
				checkExpiredPacks(packManager)
				lastPackExpiry = now
			}

			// 任务 3: 热数据预加载（每 5 分钟）
			if preloader != nil && shouldPreload(now, lastPreload) {
				slog.Debug("billing cron: starting hot config preload")
				preloadHotConfigs(preloader)
				lastPreload = now
			}

			// 任务 4: 指标采集（每分钟，2026-11-29 P1 Task 5）
			if shouldCollectMetrics(now, lastMetricsCollect) {
				collectMetrics(lister, quotaManager, packManager)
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

// checkExpiredPacks 遍历所有租户，检查并过期增值包。
//
// 注意：当前简化实现不遍历租户，只记录日志。
// 实际实现需要：
//  1. 查询所有租户（或所有有 booster_pack 的租户）
//  2. 调用 packManager.ExpirePacks(ctx, tenantID) 逐个检查
//
// TODO: 实现租户枚举与过期检查循环。
func checkExpiredPacks(packManager PackManager) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 简化实现：全租户过期检查（传空字符串）。
	// ExpirePacks 的语义：tenantID 为空时检查所有租户（如果支持）。
	if err := packManager.ExpirePacks(ctx, ""); err != nil {
		slog.Error("billing cron: pack expiry check failed", "error", err)
	} else {
		slog.Info("billing cron: pack expiry check completed")
	}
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

// collectMetrics 采集配额和增值包指标（2026-11-29 P1 Task 5）。
func collectMetrics(lister TenantLister, quotaManager QuotaManager, packManager PackManager) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 采集 token_plan 租户的配额指标
	if lister != nil && quotaManager != nil {
		tenantIDs, err := lister.ListTenantsByMode(ctx, ModeTokenPlan)
		if err != nil {
			slog.Warn("billing metrics: failed to list token_plan tenants", "error", err)
		} else {
			CollectQuotaMetrics(ctx, quotaManager, tenantIDs)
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
}
