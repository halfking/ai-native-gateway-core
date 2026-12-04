package billing

// WindowQuotaConfigLister 从配置面查询已配置窗口配额的租户列表，
// 供定时采集器（cron.go collectMetrics）消费。
//
// ★ 2026-12-05 批判式审计轮（N1 假接线根修）：
//   - 生产实现在 *DatabaseConfigLoader.ListTenantWindowConfigs（loader.go），
//     按 ParseWindowQuotas 的**对象形状**解析 ⇒ 与管理面 GET
//     /api/admin/billing/quotas 的读数同源同口径。
//   - 原驻留本文件的 DBWindowQuotaConfigLister（按**数组形状**解析）已删除：
//     形状与生产读面自相矛盾（ParseWindowQuotas / admin_api.GetWindowQuotaUsage
//     均按对象形状读）、且零构造方 ⇒ 那条接线在生产恒断（假接线）。
//
// 编译期断言（loader.go 底部）把「实现缺失」从运行时静默跳过升级为编译失败；
// cron_test.go 的 mockConfigLoader 亦实现本接口（接线用例的必要条件）。

import "context"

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
