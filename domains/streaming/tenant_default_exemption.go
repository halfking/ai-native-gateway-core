package streaming

import "github.com/kaixuan/llm-gateway-go/settings"

// defaultTenantExempt 统一判断 "default" 租户是否豁免额度闸/结算。
//
// 2026-12-16 多级额度核实修复（缺口 #3）：
// 原先三道额度闸（租户预检 / billing 引擎闸 / 完成侧结算）硬编码
//
//	`keyInfo.TenantID != "default"`
//
// 而组织/用户级预检已经是 `settings.TieredExemptDefaultTenant()` 开关语义（默认
// true）⇒ 同一套豁免口径被写成了两种形态，且前两处开关关掉也不生效。
// 现统一走本函数：开关默认 true = 存量行为（default 豁免）；开关置 false ⇒
// default 租户同样过闸、同样结算（热更，下一个请求即生效）。
//
// 注意：不改变默认行为——是否关闭对 default 的豁免属运营/owner 决策，需同时
// 为 default 配置钱包/额度，否则会拦掉现网 100% 实时流量。
func defaultTenantExempt(tenantID string) bool {
	return tenantID == "default" && settings.TieredExemptDefaultTenant()
}
