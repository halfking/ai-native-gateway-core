package settings

// PIAnalysisSpecs 是 PI 错误分析的平台级配置族（2026-11-25 取证轮）。
//
//	目前只有「请求错误发现器」的三个旋钮：它把请求在上游尝试阶段的失败
//	（网关自己持久化的候选失败记录）送进 PI 分析——窗口内达到阈值的
//	(错误类型, 供应商, 模型) 分组各入队一条样本，分析前自动取证该请求的
//	账本行 / 上游尝试 / 服务日志。
//
//	★ 三个旋钮都走设置项（管理面可改、热生效），不新增环境变量——
//	  新增环境变量要过部署引擎的透传清单与登记门，而这是运维会按现场流量
//	  反复调的阈值。
//	★ 分析本身的开关（采集 / 分析 / 模型 / 超时）仍是既有的环境变量族
//	  （LLMGatewayPIError*，见 cmd/gateway/pi_agent_init.go），本族不重复。
func PIAnalysisSpecs() []*Spec {
	return []*Spec{
		{
			Key:         "pi_analysis.request_error_discovery_enabled",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategorySecurity,
			Default:     true,
			Description: "把请求在上游尝试阶段的失败自动送进 PI 错误分析",
			DescriptionLong: "开启后 PI 分析 worker 每轮先读候选失败记录（candidate_failure_logs_hot）的最近窗口，" +
				"把达到 pi_analysis.request_error_threshold 的 (错误类型, 供应商, 模型) 分组各入队一条样本，走既有分析管线" +
				"（分析前自动取证请求账本 / 上游尝试 / 服务日志）。同一分组 24 小时内只分析一次；" +
				"客户端主动取消类失败（canceled）不入队。关闭后 PI 分析只处理 PI 检测器自身与输出守卫的入队。",
			HotReload:   true,
			DangerLevel: Safe,
		},
		{
			Key:         "pi_analysis.request_error_threshold",
			Type:        TypeInt,
			Scope:       ScopePlatform,
			Category:    CategorySecurity,
			Default:     5,
			Description: "请求失败分组在窗口内出现多少次才送进 PI 分析（默认 5）",
			DescriptionLong: "防噪与省模型费用：偶发的单次失败不值得调一次模型。211 实测一小时有 1400+ 条候选失败、30 个分组，" +
				"阈值过低会把分析队列冲垮。调大 ⇒ 只关注高频失败；调小 ⇒ 更灵敏但分析更多。",
			HotReload:   true,
			DangerLevel: Safe,
		},
		{
			Key:         "pi_analysis.request_error_window_minutes",
			Type:        TypeInt,
			Scope:       ScopePlatform,
			Category:    CategorySecurity,
			Default:     60,
			Description: "请求失败分组的统计窗口（分钟，5..1440；默认 60）",
			HotReload:   true,
			DangerLevel: Safe,
		},
		// ── 运维面动作自动应用（2026-12-04 运维自动化轮）─────────────────────
		//
		//	★ 默认 **false**：自动降级生产凭据是运营决策，得由 owner 显式打开，
		//	  而不是升级即生效。
		//	★ DangerLevel=Dangerous：打开它意味着 LLM 的建议可以改生产流量可用性。
		{
			Key:         "pi_analysis.ops_auto_apply_enabled",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategorySecurity,
			Default:     false,
			Description: "自动执行 PI 分析给出的高置信度运维动作（凭据降级）",
			DescriptionLong: "开启后，后台 worker 每轮按 confidence_score 排序，对达到 " +
				"pi_analysis.ops_auto_apply_min_confidence 的结果自动执行 ops_actions 里的 " +
				"credential_demote（凭据进入 cooling 并带恢复时间，到点自愈）。" +
				"disable_node 不会被自动执行——完整禁用语义（该 provider 下全部凭据 + URSM v2 同步）" +
				"只有 PATCH /api/admin/providers/{id}/enable 才有，自动执行会留下 PG 与 URSM 的分裂态。" +
				"关闭时所有建议只读，由人在管理面点「应用」。",
			HotReload:   true,
			DangerLevel: Dangerous,
		},
		{
			Key:         "pi_analysis.ops_auto_apply_min_confidence",
			Type:        TypeFloat,
			Scope:       ScopePlatform,
			Category:    CategorySecurity,
			Default:     0.90,
			Description: "自动执行运维动作的最低置信度（默认 0.90，不允许低于 0.90）",
			DescriptionLong: "硬门在代码里是 0.90（高于规则类修复的 0.80：规则改错＝误拦一段文本，" +
				"通道摘错＝生产流量打不出去）。本设置只能调高，不能调低——" +
				"设置是运维旋钮，不是绕过硬门的后门。",
			HotReload:   true,
			DangerLevel: Dangerous,
		},
		{
			Key:             "pi_analysis.ops_auto_apply_max_per_round",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategorySecurity,
			Default:         3,
			Description:     "单轮最多自动执行几条运维动作（默认 3，上限 10）",
			DescriptionLong: "防一次把整池凭据摘光。调大 ⇒ 收敛更快但爆炸半径更大。",
			HotReload:       true,
			DangerLevel:     Dangerous,
		},
		{
			Key:         "pi_analysis.ops_auto_apply_interval_minutes",
			Type:        TypeInt,
			Scope:       ScopePlatform,
			Category:    CategorySecurity,
			Default:     5,
			Description: "运维动作自动应用的轮询间隔（分钟，默认 5）",
			HotReload:   true,
			DangerLevel: Safe,
		},
	}
}
