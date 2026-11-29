package settings

// BillingDataPlaneSpecs —— 数据面 billing 引擎闸（2026-11-29 P0 任务 3 接线包）。
//
// 存量口径：数据面（chat/messages/responses 三面）此前只跑 maas credits
// 预检 + 三级配额闸 + 租户月度预算闸，billing 战役的分层计费栈
//（pay_as_you_go / token_plan / booster_pack 三引擎）只在管理面可用。
// 本开关控制分层计费栈是否进入数据面请求路径：
//   - billing.data_plane_enabled（默认 true）：false ⇒ 数据面跳过
//     billing 引擎闸（回到接线前行为）。
//
// ★ 语义安全边界：开关只关闸、不开闸——判定体本身 fail-open（租户无
//   billing_configs 行 / 加载失败 / 未知模式一律放行），默认值 = 接线前
//   行为（billing_configs 空表 ⇒ 引擎闸恒放行）⇒ 激活即日零行为变化。
// ★ 热更（HotReload）：改完下一个请求即生效，不重启。
// ★ 管理面六端点（/api/admin/billing/*）不受本开关影响——配置管理面
//   恒可用，关的只是数据面消费路径。
func BillingDataPlaneSpecs() []*Spec {
	return []*Spec{
		{
			Key:         "billing.data_plane_enabled",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategoryRateLimit,
			Default:     true,
			Description: "数据面 billing 引擎闸",
			DescriptionLong: "true（默认）⇒ 数据面请求（chat/messages/responses）在鉴权与配额闸之后进分层计费引擎闸——" +
				"租户在 billing_configs 有配置行时按 billing_mode 分派引擎（pay_as_you_go 算账 / token_plan 记配额 / booster_pack 预演扣减）；" +
				"无配置行或加载失败一律放行（fail-open）。false ⇒ 数据面跳过本闸（接线前行为）。" +
				"★ 管理面 /api/admin/billing/* 不受影响；热更，改完下个请求生效。",
			Unit:        "",
			DangerLevel: Dangerous,
			HotReload:   true,
		},
	}
}

// BillingDataPlaneEnabled —— 判定体运行时读取口（HotReload，读失败按默认 true）。
func BillingDataPlaneEnabled() bool {
	return GetPlatformBool("billing.data_plane_enabled", true)
}
