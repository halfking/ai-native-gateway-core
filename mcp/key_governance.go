package mcp

// key_governance.go — Key 到期与最近使用治理视图（2027-W01 R3 收尾）。
//
// 背景（只读核查结论，事实）：
//   - `mcp/key_usage_store.go` 里 Store 只经 `TouchKey` 写 `Key.LastUsedAt`，
//     没有任何按 key 的调用次数/令牌计数数据源；
//   - 审计环只有最近 200 条内存事件（重启丢失、样本不全），用它聚合「用量」
//     会把估算当计量 ⇒ 因此本视图**不**从审计环推算调用量，而是显式返回
//     `usage.available=false`（calls/tokens 恒 null），把「按 Key 用量台账口径」
//     登记为待 owner 决策，不伪造用量数字。
//
// 本文件只做**只读**派生（不落盘、不改授权判定）：
//   - 在脱敏后的 Key 之上附加生命周期/到期/最近使用派生字段；
//   - 汇总当前可见 Key 集合的生命周期分布（与 `GET /keys` 的 keys 同口径）；
//   - 过期判定与本地账本一致：`Key.Active(now)`（状态 active 且 now 未晚于
//     ExpiresAt）。`lifecycle` 取值 active / expired / revoked / inactive，
//     按状态优先于到期的优先级区分 revoked/inactive/expired/active。

import "time"

// keyExpiringSoonWindow 是「即将到期」的提示窗口（不改授权，仅治理视图标注）。
const keyExpiringSoonWindow = 7 * 24 * time.Hour

// KeyGovernanceView 是 GET /keys 的只读治理视图：在脱敏 Key 字段之上附加
// 派生字段（不落盘、不参与授权判定）。
type KeyGovernanceView struct {
	Key
	// Lifecycle 生命周期：active / expired / revoked / inactive。
	Lifecycle string `json:"lifecycle"`
	// Active 与 Key.Active(now) 同口径（状态有效且未过期）。
	Active bool `json:"active"`
	// Expired 是否已过到期时间（与 Key.Active 同口径：now 晚于 ExpiresAt）。
	Expired bool `json:"expired"`
	// ExpiringSoon 有效且将在 keyExpiringSoonWindow（7 天）内到期。
	ExpiringSoon bool `json:"expiring_soon"`
	// NeverUsed LastUsedAt 为空（从未经 TouchKey 记录过使用）。
	NeverUsed bool `json:"never_used"`
	// ExpiresInSeconds 距到期的秒数（无 ExpiresAt 时省略；已过期为负值）。
	ExpiresInSeconds *int64 `json:"expires_in_seconds,omitempty"`
	// LastUsedAgeSeconds 距最近一次使用的秒数（负数按 0 处理；从未使用则省略）。
	LastUsedAgeSeconds *int64 `json:"last_used_age_seconds,omitempty"`
}

// KeyGovernanceSummary 汇总当前可见 Key 集合的生命周期分布（与 keys 同口径，
// 分区计数之和等于 total）。
type KeyGovernanceSummary struct {
	Total        int `json:"total"`
	Active       int `json:"active"`
	Expired      int `json:"expired"`
	Revoked      int `json:"revoked"`
	Inactive     int `json:"inactive"`
	ExpiringSoon int `json:"expiring_soon"`
	NeverUsed    int `json:"never_used"`
}

// KeyUsageAvailability 说明「按 Key 调用量/令牌计数」的台账可用性。
// 当前无数据源 ⇒ Available=false、Calls/Tokens 恒为 null；口径待 owner 决策。
type KeyUsageAvailability struct {
	Available bool   `json:"available"`
	Calls     *int64 `json:"calls"`
	Tokens    *int64 `json:"tokens"`
	Source    string `json:"source"`
	Note      string `json:"note"`
}

// newUnavailableKeyUsage 返回当前事实口径：无调用量/令牌数据源。
func newUnavailableKeyUsage() KeyUsageAvailability {
	return KeyUsageAvailability{
		Available: false,
		Source:    "unavailable",
		Note:      "per-key call/token counts are unavailable: the MCP key store records only last_used_at (TouchKey); ledger definition pending owner decision",
	}
}

// keyGovernanceLifecycle 归一出单个 Key 的生命周期（状态优先于到期）。
func keyGovernanceLifecycle(k Key, now time.Time) (lifecycle string, expired, active bool) {
	expired = k.ExpiresAt != nil && now.After(*k.ExpiresAt)
	active = k.Active(now)
	switch {
	case k.Status == StatusRevoked:
		lifecycle = StatusRevoked
	case k.Status != StatusActive:
		lifecycle = StatusInactive
	case expired:
		lifecycle = "expired"
	default:
		lifecycle = StatusActive
	}
	return lifecycle, expired, active
}

// buildKeyGovernanceView 基于已脱敏的 Key 构造治理视图（只读派生）。
func buildKeyGovernanceView(k Key, now time.Time) KeyGovernanceView {
	lifecycle, expired, active := keyGovernanceLifecycle(k, now)
	view := KeyGovernanceView{
		Key:       k,
		Lifecycle: lifecycle,
		Active:    active,
		Expired:   expired,
		NeverUsed: k.LastUsedAt == nil,
	}
	if k.ExpiresAt != nil {
		secs := int64(k.ExpiresAt.Sub(now) / time.Second)
		view.ExpiresInSeconds = &secs
		if active && k.ExpiresAt.After(now) && k.ExpiresAt.Sub(now) <= keyExpiringSoonWindow {
			view.ExpiringSoon = true
		}
	}
	if k.LastUsedAt != nil {
		age := int64(now.Sub(*k.LastUsedAt) / time.Second)
		if age < 0 {
			age = 0
		}
		view.LastUsedAgeSeconds = &age
	}
	return view
}

// accumulate 把一条视图计入汇总（与 keys 同口径）。
func (s *KeyGovernanceSummary) accumulate(view KeyGovernanceView) {
	s.Total++
	switch view.Lifecycle {
	case StatusActive:
		s.Active++
	case "expired":
		s.Expired++
	case StatusRevoked:
		s.Revoked++
	default:
		s.Inactive++
	}
	if view.ExpiringSoon {
		s.ExpiringSoon++
	}
	if view.NeverUsed {
		s.NeverUsed++
	}
}
