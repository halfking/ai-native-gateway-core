package kernel

import "sort"

// ObservabilitySnapshot 是内核状态的**只读元数据快照**。
//
// ★ 它只含开关、模式、执行点、租户名单与插件 ID —— 绝不含正文、Prompt、
//
//	响应片段或任何 PII（与 shadow diff 事件同一纪律）。
//
// ★ 披露面只有一个：管理员鉴权端点
//
//	（cmd/gateway 的 GET /api/admin/security/kernel）。匿名 /version 是
//	「构建元数据」端点，刻意不附带内核姿态 —— 租户名单与插件 ID 属于部署
//	姿态，不该对匿名探测者披露。
type ObservabilitySnapshot struct {
	// Enabled 是全局总开关（LLM_GATEWAY_SECURITY_KERNEL_ENABLED）。
	Enabled bool `json:"enabled"`

	// Mode 是 off | shadow | active。
	Mode string `json:"mode"`

	// Points 是当前**已生效**的执行点（未被显式关掉的）。
	Points []string `json:"points"`

	// Tenants 是被内核接管的租户名单。
	Tenants []string `json:"tenants,omitempty"`

	// BankProfile 表示全局开启了 Bank Security Profile。
	BankProfile bool `json:"bank_profile"`

	// BankTenants 是按租户开启 Bank 画像的名单。
	BankTenants []string `json:"bank_tenants,omitempty"`

	// Builtins 是已注册的内置默认插件 ID。
	Builtins []string `json:"builtins,omitempty"`

	// Externals 是已注册的外置安全插件 ID。
	Externals []string `json:"externals,omitempty"`

	// ConfigError 是配置解析错误（若有），用来暴露「静默降级」。
	ConfigError string `json:"config_error,omitempty"`
}

// Observe 返回内核当前状态的元数据快照。
func (k *Kernel) Observe() ObservabilitySnapshot {
	out := ObservabilitySnapshot{Mode: string(ModeOff)}
	if k == nil {
		return out
	}
	cfg := k.Config()
	out.Enabled = cfg.Enabled
	out.Mode = string(cfg.Mode)
	out.BankProfile = cfg.BankProfileEnabled
	out.ConfigError = cfg.ConfigError

	for p, on := range cfg.EnabledPoints {
		if on {
			out.Points = append(out.Points, string(p))
		}
	}
	sort.Strings(out.Points)

	for t, on := range cfg.Tenants {
		if on {
			out.Tenants = append(out.Tenants, t)
		}
	}
	sort.Strings(out.Tenants)

	for t, on := range cfg.BankProfileTenants {
		if on {
			out.BankTenants = append(out.BankTenants, t)
		}
	}
	sort.Strings(out.BankTenants)

	for _, ref := range k.RegisteredPlugins() {
		if ref.Builtin {
			out.Builtins = append(out.Builtins, ref.PluginID)
		} else {
			out.Externals = append(out.Externals, ref.PluginID)
		}
	}
	sort.Strings(out.Builtins)
	sort.Strings(out.Externals)

	return out
}
