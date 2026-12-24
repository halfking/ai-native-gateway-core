package settings

// PlatformSpecs returns all platform-scoped Specs registered in Phase 1.
// New Specs added in Phase 2 (continuous migration) are appended here.
func PlatformSpecs() []*Spec {
	out := []*Spec{}
	out = append(out, CompressionSpecs()...)
	out = append(out, DisguiseSpecs()...)
	out = append(out, SessionSpecs()...)
	out = append(out, RateLimitPlatformSpecs()...)
	out = append(out, PassthroughSpecs()...)
	out = append(out, ModuleSpecs()...)
	out = append(out, LogSpecs()...)
	out = append(out, StorageSpecs()...)
	out = append(out, SessionAuditSpecs()...)
	out = append(out, ProbeSpecs()...)
	out = append(out, SelfCheckSpecs()...)
	// 2026-12-01: 本地推理服务（ollama 等）自动感知轮 —— 周期扫描 + 幂等注册。
	out = append(out, LocalServiceSpecs()...)
	out = append(out, FreeRoutingSpec())
	// 2026-07-13: 错误触发的主动探测（连续失败立即直连上游探测）
	out = append(out, ErrorProbeSpecs()...)
	// 2026-07-15: shadow-only routing state, probe, and capability coordinators.
	out = append(out, RoutingStateSpecs()...)
	// 2026-10-14: /v1/models discovery-surface controls (r1027).
	out = append(out, ModelsSpecs()...)
	out = append(out, LifecycleSpecs()...)
	out = append(out, SessionAnalyticsSpecs()...)
	// 2026-11-20: 错误处理手册（错误类型→预定执行方案）的自动化开关族。
	out = append(out, ErrorPlaybookSpecs()...)
	// 2026-11-25: PI 错误分析的取证轮旋钮（请求错误发现器）。
	out = append(out, PIAnalysisSpecs()...)
	out = append(out, DashboardSpecs()...)
	// 2026-08-19: read-only legacy/canonical statistics shadow comparison.
	out = append(out, StatsShadowSpecs()...)
	// 2026-07-17: Sessions V2 feature flags (Migration 430)
	out = append(out, SessionsV2Specs()...)
	// 2026-07-18: dedicated session-manager service JWT gate.
	out = append(out, SessionServiceAuthSpecs()...)
	// 2026-07-26: Provider Profile System (供应商画像系统) - 7-dimension provider quality scoring.
	out = append(out, ProviderProfileSpecs()...)
	// 2026-08-06: 即时会话总结 pipeline 的运行时常量
	out = append(out, AutoSummarySpecs()...)
	// 2026-08-06: Model Quality Monitoring (模型质量监控) - MMLU benchmark testing for featured models
	out = append(out, ModelQualitySpecs()...)
	// 2026-10-29: 模型可信度检测（防掺水/防偷换模型）—— 身份维度的主动探测与判定。
	out = append(out, ModelCredibilitySpecs()...)
	// 2026-08-07: V2 session read-path master switch (docs/omni-ref3 A1).
	// Platform-scoped, default on, kill-switch via admin/platform settings.
	out = append(out, SessionsV2CompressionPlatformSpecs()...)
	// 2026-09-08: 会话摘要 per-turn digest 输入层（24h 审计第二轮 B#4）。
	// Platform-scoped, default off（改变摘要输入即改变线上摘要输出，显式开启）。
	out = append(out, SessionsSummaryPerTurnDigestPlatformSpecs()...)
	// 2026-08-11: V2 多层队列调度（模型/凭据队列 + 并发模式削峰 + 分层故障转移）。
	out = append(out, DispatchSpecs()...)
	// 2026-08-17: per-credential, per-client quota enforcement (FP-slot + concurrency).
	// Parked (AUDIT_24H_20260817.md B1): the package has zero production
	// importers and no code reads credential_client_quota.mode. Surfacing a
	// no-op knob lets operators believe enforcement is "shadow"-on when nothing
	// is recorded. Re-register when the dispatch path is actually wired.
	// out = append(out, CredentialClientQuotaSpecs()...)
	// 2026-08-20: 项目归属（LLM 推断）平台级主开关，默认关闭。
	out = append(out, ProjectAttributionSpecs()...)
	// Gateway admission controls are platform-scoped and must be registered so
	// settings_kv values can override the environment fallback.
	out = append(out, GatewaySpecs()...)
	// 2026-09-21: R51 代理出口平台级默认禁用地区（海外默认禁 HK 的规避 overlay）。
	out = append(out, ProxySpecs()...)
	// 2026-09-22: Wave 2 任务一 —— 路由/探测/指纹槽阈值常量表集中化
	// （节点 streak / Disabled 冷却 / sticky 阈值 / fp slot TTL / 探测并发）。
	out = append(out, ThresholdSpecs()...)
	// 2026-09-22: Wave 3 B5 —— 流式继续/重试词典（zh/en/ja，hotconfig 通道）
	// 与敏感词评分阈值（security.sensitive_block/warn_score）。
	out = append(out, NodeFailoverSpecs()...)
	out = append(out, SensitiveSpecs()...)
	out = append(out, SanitizeRulesSpecs()...)
	// 2026-09-22: Wave 3 B1 —— 峰谷倍率时段表（maas.rate_periods，
	// Go/SQL 双侧同源取档）。
	out = append(out, MaasRatePeriodSpecs()...)
	// 2026-09-25: 对账报表每日聚合钟点（reports.daily_rollup.hour，
	// 默认凌晨 02:00 UTC，HotReload）。
	out = append(out, ReportRollupSpecs()...)
	out = append(out, ReconciliationCalendarSpec())
	// 2026-11-28: 三级/四级配额闸豁免独立开关（owner 决策落地：default 租户
	// 与内部 key 的豁免从判定体写死改为独立可配置，默认值=存量行为零变化）。
	out = append(out, TieredQuotaExemptionSpecs()...)
	// 2026-12-17: 三级钱包扣减（租户→组织→用户）的分阶段启用开关
	// （全局主开关 + 观测模式 + 租户白名单 + 组织黑名单，默认关闭零行为变化）。
	out = append(out, ThreeTierDeductionSpecs()...)
	// 2026-11-29: 数据面 billing 引擎闸（P0 任务 3 接线包：分层计费栈进数据面，
	// 判定体 fail-open，默认值=接线前行为零变化）。
	out = append(out, BillingDataPlaneSpecs()...)
	// 2026-10-14: P0-2 交互等待预算分级下调——生存协调器 deadline 的
	// settings_kv 热加载覆盖（survival.interactive_deadline_seconds）。
	out = append(out, SurvivalSpecs()...)
	// 2026-10-14: P0-3 断流原地续问——上游 EOF 无终态标记时同候选
	// assistant-prefill 续问一次并无缝拼接（survival.stream_continuation_enabled）。
	out = append(out, StreamContinuationSpecs()...)
	// 2026-10-30 magpie 对比轮: 候选计划面热加载旋钮
	//（routing.max_candidates / survival.attempt_budget）。
	out = append(out, RoutingPlanSpecs()...)
	// 2026-11-08 token 桶 W1: 429 节奏校准冷却
	//（routing.rate.window_refill_seconds / routing.rate.pace_violation_threshold）。
	out = append(out, RatePolicySpecs()...)
	// 2026-10-21 R72f: URSM v2 平台级设置（键此前只存在于读方 ⇒ 写不进去）。
	out = append(out, UrsmSpecs()...)
	// 2026-11-02: P1-2③ memora 上下文预热注入灰度开关
	//（memory.prewarm.enabled / tenant_allowlist，读者 internal/memoraprewarm）。
	out = append(out, MemoryPrewarmSpecs()...)
	// 2026-11-05: 报价系统 MVP 红线数值（sales/quote.go 读方，
	// DealHub 三维阈值 + 默认有效期，待裁决建议值）。
	out = append(out, SalesSpecs()...)
	// 2026-11-20: 系统时区（system.timezone，默认 Asia/Shanghai）——
	// 管理面时间范围日切/日期解析的统一口径（admin/settings_timezone.go 读方）。
	out = append(out, TimezoneSpecs()...)
	// 2026-11-20: 基础设置轮 —— 系统级公共配置三键
	//（gateway.display_name / system.skin / storage.attachment_public_base_url），
	// admin basic-config 聚合端点 + settingsPut 即时热应用（读方见 system_config.go）。
	out = append(out, SystemConfigSpecs()...)
	// 2026-11-28: 会话无进展循环守卫（loop_guard.*，domains/streaming/
	// session_loop_guard.go 读方）——agent 宿主等待裁决期间整段上下文
	// 固定节奏重发的空转循环：自动回退 + 超次数关闭。
	out = append(out, LoopGuardSpecs()...)
	// 2026-12-03: 认证体系配置（auth.mode / auth.casdoor.*）——
	// 原生认证与 Casdoor 认证切换、配置持久化。
	out = append(out, AuthSpecs()...)
	return out
}

// TenantSpecs returns all tenant-scoped Specs registered in Phase 1.
func TenantSpecs() []*Spec {
	out := RateLimitTenantSpecs()
	// 会话全景分析模块的租户级调优配置（model/strategy/cluster 等）。
	out = append(out, SessionAnalyticsTenantSpecs()...)
	// 2026-10-28 W1.3: 录制同意（默认 off）+ 正文保留/容量（与 request_logs 解耦）。
	out = append(out, RecordingConsentSpecs()...)
	return out
}

func FreeRoutingSpec() *Spec {
	return &Spec{Key: "omnifree.routing_mode", Type: TypeEnum, Scope: ScopePlatform, Category: CategoryRouting,
		Options: []string{"standard", "latency", "quota", "round-robin"}, Default: "standard",
		Description: "免费模型组合的候选排序策略", DangerLevel: Safe, HotReload: true}
}
