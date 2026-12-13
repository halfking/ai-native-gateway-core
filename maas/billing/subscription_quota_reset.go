package billing

// subscription_quota_reset.go —— 按订阅周期重置配额（2026-12-08）
//
// 改进点：
//   - 旧实现：每月 1 号统一重置所有租户 ⇒ 流量尖峰 + 用户预期不符
//   - 新实现：每天检查，只重置到了订阅周期的租户
//
// 场景：
//   - 租户在 15 号订阅 basic-tokenplan ⇒ 每月 15 号重置配额
//   - 租户在 1 号订阅 ⇒ 每月 1 号重置
//
// 依赖：
//   - billing_configs.plan_started_at：套餐生效时间
//   - billing_configs.subscription_plan_id：关联的套餐 ID
//   - subscription_plans.monthly_quota：月度配额

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SubscriptionQuotaResetter 按订阅周期重置配额
type SubscriptionQuotaResetter struct {
	db           *pgxpool.Pool
	quotaManager QuotaManager
}

// NewSubscriptionQuotaResetter 创建配额重置器
func NewSubscriptionQuotaResetter(db *pgxpool.Pool, quotaManager QuotaManager) *SubscriptionQuotaResetter {
	return &SubscriptionQuotaResetter{
		db:           db,
		quotaManager: quotaManager,
	}
}

// TenantSubscription 租户订阅信息
type TenantSubscription struct {
	TenantID      string
	PlanID        int64
	PlanStartedAt time.Time
	MonthlyQuota  int64
}

// ResetDueSubscriptions 重置所有到期的租户配额
//
// 执行频率：每天一次（cron 每天 00:00-00:59 调用）
//
// 逻辑：
//  1. 查询所有 token_plan 类型的订阅
//  2. 检查今天是否是订阅周期的重置日（如：15 号订阅 ⇒ 每月 15 号重置）
//  3. 只重置到期的租户
func (r *SubscriptionQuotaResetter) ResetDueSubscriptions(ctx context.Context) error {
	if r.db == nil || r.quotaManager == nil {
		slog.Warn("subscription quota reset: skipped (db or quota manager nil)")
		return nil
	}

	// 查询所有 token_plan 订阅（有 plan_started_at 且 monthly_quota > 0）
	subscriptions, err := r.listTokenPlanSubscriptions(ctx)
	if err != nil {
		slog.Error("subscription quota reset: failed to list subscriptions", "error", err)
		return err
	}

	if len(subscriptions) == 0 {
		slog.Info("subscription quota reset: no token_plan subscriptions found")
		return nil
	}

	now := time.Now()
	successCount := 0
	skippedCount := 0
	failCount := 0

	// 检查每个订阅是否到了重置日
	for _, sub := range subscriptions {
		if !shouldResetToday(now, sub.PlanStartedAt) {
			skippedCount++
			continue
		}

		// 构造当前账单周期
		period := calculateBillingPeriod(now, sub.PlanStartedAt)

		// 重置配额
		if err := r.quotaManager.ResetQuota(ctx, sub.TenantID, period); err != nil {
			slog.Error("subscription quota reset: failed to reset tenant",
				"tenant_id", sub.TenantID,
				"plan_id", sub.PlanID,
				"error", err)
			failCount++
		} else {
			slog.Info("subscription quota reset: success",
				"tenant_id", sub.TenantID,
				"plan_id", sub.PlanID,
				"quota", sub.MonthlyQuota,
				"period_start", period.Start.Format("2006-01-02"))
			successCount++
		}
	}

	slog.Info("subscription quota reset: batch completed",
		"total", len(subscriptions),
		"reset", successCount,
		"skipped", skippedCount,
		"failed", failCount)

	// ★ 部分失败必须冒泡（2026-12-14 12h 审计轮补）：原实现无论失败多少都
	// ★ `return nil` ⇒ 调用方（cron）把「Redis/DB 整体不可用 ⇒ 全量租户静默
	// ★ 不重置」当成成功 ⇒ 失败只体现在一行 Info 日志里、无 error 级、无告警。
	if failCount > 0 {
		return fmt.Errorf("subscription quota reset: %d/%d tenants failed", failCount, len(subscriptions))
	}
	return nil
}

// listTokenPlanSubscriptions 查询所有 token_plan 订阅
func (r *SubscriptionQuotaResetter) listTokenPlanSubscriptions(ctx context.Context) ([]TenantSubscription, error) {
	query := `
		SELECT 
			bc.tenant_id,
			bc.subscription_plan_id,
			bc.plan_started_at,
			sp.monthly_quota
		FROM billing_configs bc
		JOIN subscription_plans sp ON sp.id = bc.subscription_plan_id
		WHERE bc.subscription_plan_id IS NOT NULL
		  AND bc.plan_started_at IS NOT NULL
		  AND sp.plan_type = 'tokenplan'
		  AND sp.monthly_quota IS NOT NULL
		  AND sp.monthly_quota > 0
		  AND sp.is_active = true
		ORDER BY bc.tenant_id
	`

	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subscriptions []TenantSubscription
	for rows.Next() {
		var sub TenantSubscription
		if err := rows.Scan(&sub.TenantID, &sub.PlanID, &sub.PlanStartedAt, &sub.MonthlyQuota); err != nil {
			return nil, err
		}
		subscriptions = append(subscriptions, sub)
	}

	return subscriptions, rows.Err()
}

// shouldResetToday 判断今天是否是重置日
//
// 规则：
//   - 如果订阅开始日是 15 号，则每月 15 号重置
//   - 如果订阅开始日是 31 号，但本月只有 30 天，则在 30 号重置
//   - 如果订阅开始日是 29/30/31 号，2 月只有 28 天，则在 28 号重置
func shouldResetToday(now, planStartedAt time.Time) bool {
	// ★ 统一时区口径（2026-12-14 12h 审计轮补）：与 calculateBillingPeriod 同款。
	planStartedAt = planStartedAt.In(now.Location())

	// 获取订阅开始日（1-31）
	startDay := planStartedAt.Day()

	// 获取本月最后一天
	lastDayOfMonth := daysInMonth(now.Year(), now.Month())

	// 如果订阅日超过本月天数，使用本月最后一天
	resetDay := startDay
	if startDay > lastDayOfMonth {
		resetDay = lastDayOfMonth
	}

	// 检查今天是否是重置日
	return now.Day() == resetDay
}

// daysInMonth 返回该年该月的天数。
//
// month 允许越界（time.Time 会归一化）：month=0 表示上一年 12 月、
// month=12 表示下一年 1 月 ⇒ 调用方不必自己处理跨年。
func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// calculateBillingPeriod 计算当前账单周期
//
// 账单周期：从上一个订阅日到下一个订阅日
// 例如：15 号订阅 ⇒ 本期 = 11-15 至 12-14，下期 = 12-15 至 1-14
func calculateBillingPeriod(now, planStartedAt time.Time) TimePeriod {
	// ★ 统一时区口径（2026-12-14 12h 审计轮补）：订阅日按 now 的时区取，
	// ★ 原实现直接用 planStartedAt 自身时区的 .Day()，与 now 可能不是同一天。
	planStartedAt = planStartedAt.In(now.Location())
	startDay := planStartedAt.Day()

	// 本期开始所在的年/月
	year, month := now.Year(), now.Month()
	if now.Day() < startDay {
		// 本期开始在上个月
		month = month - 1
	}

	// ★ 夹取（2026-12-14 12h 审计轮补）：订阅日超过该月天数时取该月最后一天。
	// ★ 原实现直接把 startDay 丢给 time.Date ⇒ 29/30/31 号订阅在短月会被
	// ★ 归一化到 3 月（如 2026-02-28 算出 03-03 ⇒ **未来**的周期起点）。
	// ★ 口径与 shouldResetToday 一致 ⇒ 判定日与周期起点不再互相打架。
	if days := daysInMonth(year, month); startDay > days {
		startDay = days
	}

	// 计算本期开始日期
	periodStart := time.Date(year, month, startDay, 0, 0, 0, 0, now.Location())

	// 计算下期开始日期（即本期结束日期 + 1 秒）
	nextPeriodStart := periodStart.AddDate(0, 1, 0)

	// 本期结束 = 下期开始 - 1 秒
	periodEnd := nextPeriodStart.Add(-time.Second)

	return TimePeriod{
		Start: periodStart,
		End:   periodEnd,
	}
}
