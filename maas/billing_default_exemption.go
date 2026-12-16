package maas

import "github.com/kaixuan/llm-gateway-go/settings"

// tenantDefaultExempt 统一判断 "default" 租户是否豁免 maas 计费/扣减。
//
// 2026-12-16 多级额度核实修复（缺口 #3）：原先多个判定体/扣减入口硬编码
// `tenantID == "default"` 早退，与组织/用户级预检使用的
// settings.TieredExemptDefaultTenant() 开关不同源 ⇒ 开关关闭时 default
// 租户仍然不过闸也不扣费。现全部改走本函数（默认 true = 存量行为）。
func tenantDefaultExempt(tenantID string) bool {
	return tenantID == "default" && settings.TieredExemptDefaultTenant()
}
