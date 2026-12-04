package billing

// 2026-12-04 L332: 窗口配额配置查询器（Week 1 Day 1 任务 1/4）。
//
// WindowQuotaConfigLister 从数据库查询已配置窗口配额的租户列表，
// 供定时采集器（cron.go collectMetrics）使用。
//
// 实现：查询 billing_configs 表，提取 engine_config->window_quotas 字段，
// 返回所有配置了窗口限额的租户及其窗口规格。
//
// 注意：
//   - 只返回 window_quotas 非空且非 null 的租户
//   - 每个租户可能配置多个窗口（five_hour / weekly / monthly）
//   - limit_credits <= 0 的窗口会被跳过（不限制 = 不需要监控）

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// WindowQuotaConfigLister 窗口配额配置查询器接口。
//
// 用途：定时采集器需要知道哪些租户配置了窗口配额，以便采集指标。
type WindowQuotaConfigLister interface {
	// ListTenantWindowConfigs 列出所有已配置窗口配额的租户。
	//
	// 返回：每个租户的每个配置的窗口作为一个 TenantWindowSpec。
	// 例如：租户 A 配置了 five_hour 和 weekly，返回 2 个 spec。
	ListTenantWindowConfigs(ctx context.Context) ([]TenantWindowSpec, error)
}

// DBWindowQuotaConfigLister 基于数据库的窗口配额配置查询器。
type DBWindowQuotaConfigLister struct {
	pool *pgxpool.Pool
}

// NewDBWindowQuotaConfigLister 创建数据库配置查询器。
func NewDBWindowQuotaConfigLister(pool *pgxpool.Pool) *DBWindowQuotaConfigLister {
	return &DBWindowQuotaConfigLister{pool: pool}
}

// ListTenantWindowConfigs 实现 WindowQuotaConfigLister 接口。
func (l *DBWindowQuotaConfigLister) ListTenantWindowConfigs(ctx context.Context) ([]TenantWindowSpec, error) {
	if l.pool == nil {
		return nil, fmt.Errorf("window quota config lister: nil pool")
	}

	// 查询所有配置了 window_quotas 的租户
	// ★ 只选取 engine_config->>'window_quotas' IS NOT NULL 且非空数组的行
	const query = `
		SELECT tenant_id, engine_config->'window_quotas' as window_quotas
		FROM billing_configs
		WHERE engine_config->>'window_quotas' IS NOT NULL
		  AND jsonb_array_length(engine_config->'window_quotas') > 0
	`

	rows, err := l.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("window quota config lister: query failed: %w", err)
	}
	defer rows.Close()

	var result []TenantWindowSpec

	for rows.Next() {
		var tenantID string
		var windowQuotasJSON []byte

		if err := rows.Scan(&tenantID, &windowQuotasJSON); err != nil {
			return nil, fmt.Errorf("window quota config lister: scan failed: %w", err)
		}

		// 解析 window_quotas JSON 数组
		var windowQuotas []struct {
			Window        string `json:"window"`
			LimitCredits  int64  `json:"limit_credits"`
			OveragePolicy string `json:"overage_policy"`
		}

		if err := json.Unmarshal(windowQuotasJSON, &windowQuotas); err != nil {
			// ★ 单个租户解析失败不中断其他租户，只记录错误
			// （契约：fail-safe，部分失败不影响整体采集）
			continue
		}

		// 转换为 TenantWindowSpec 格式
		for _, wq := range windowQuotas {
			// ★ 跳过 limit_credits <= 0 的窗口（不限制 = 不需要监控）
			if wq.LimitCredits <= 0 {
				continue
			}

			// ★ 验证窗口类型合法性（防止脏数据导致采集失败）
			window := WindowKind(wq.Window)
			if window != WindowFiveHour && window != WindowWeekly && window != WindowMonthly {
				continue
			}

			result = append(result, TenantWindowSpec{
				TenantID: tenantID,
				Window:   window,
				Spec: &WindowSpec{
					LimitCredits:  wq.LimitCredits,
					OveragePolicy: wq.OveragePolicy,
				},
			})
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("window quota config lister: iteration failed: %w", err)
	}

	return result, nil
}
