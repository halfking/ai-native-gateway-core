package settings

// 路由/探测/指纹槽阈值常量表（Wave 2 任务一，2026-09-22 设计差距审计 C5/C8/C9）。
//
// 背景：节点失败 streak、Disabled 冷却、sticky 失败阈值、fp slot 归还 TTL、
// 探测 worker 并发此前散落为各包 const，运维只能改代码发版。本文件把它们
// 集中为 system_settings 平台级键（默认值=代码原值，行为零漂移），并提供
// 带防御性 clamp 的读取 helper（env 注入越界值时运行时仍被夹回安全区间）。
//
// 读取语义：
//   - 热路径读者（每次路由决策/每次请求落账）走 CachedPlatformInt：管理端
//     写入经 store_db.go InvalidatePlatformValue 立即失效，其余读者 ≤5s 生效；
//   - 启动期读者（探测 worker 池大小）走 GetPlatformInt：goroutine 池在
//     Start 时固定，热更无法改变池大小，spec 如实标 HotReload=false。
import "time"

const (
	KeyNodeFailStreakLimit         = "routing.node_fail_streak_limit"
	KeyNodeDisabledCooldownSeconds = "routing.node_disabled_cooldown_seconds"
	// KeyNodeDisabledBackoffCapSeconds 反复禁用的指数退避封顶（P0-B，
	// 2026-10-28 两层路由审计）：第 N 次禁用时长 = cooldown × 2^(N−1)，
	// 封顶本值。与 URSM v2 BackoffCapSeconds（config.go，默认 1800）同公式
	// 同封顶——两套 Redis 状态面在"判死退避"上对齐，NodeState 的
	// disable_count 字段从"只写不读"变为被消费。
	KeyNodeDisabledBackoffCapSeconds = "routing.node_disabled_backoff_cap_seconds"
	KeyStickyFailureThreshold        = "routing.sticky_failure_threshold"
	// KeyStickyDegradedMemoryTTLSeconds 会话级「降级记忆」的存活时长
	// （2026-12-22 · L461／第 330 轮「路由记忆与回切」轮新增）。
	//
	// 语义：节点失败（余额用尽 / 临时错误 / 永久停止 / 并发限制）时，
	// 会话**保留**对原节点的记忆（不迁移），并把这条记忆的过期时间延长到
	// now + 本值 ⇒ 原节点恢复后，下一次请求自动回到它。
	//
	// 为什么需要独立于普通 sticky TTL：普通 L1 TTL 只有 10min～30min
	// （settings/sticky_ttl.go），而「等一个坏掉的凭据恢复」通常以小时计
	// （充值 / 换 key / 上游恢复）；按普通 TTL 计时会让记忆在半路过期 ⇒
	// 等于没有记忆。
	KeyStickyDegradedMemoryTTLSeconds = "routing.sticky_degraded_memory_ttl_seconds"
	KeyFpSlotTTLSeconds               = "disguise.fp_slot_ttl_seconds"
	KeyErrorProbeWorkers              = "error_probe.workers"

	// KeyProbeStateAgingHours 健康证据老化窗（Wave 3 B2①，2026-09-22）：
	// healthy_confirmed 绑定在该窗内既无成功请求也无 ok 探测即视为证据
	// 陈旧，降回 recovering 走共识复核（设计"2h 无证据→可疑→后台 ping"）。
	KeyProbeStateAgingHours = "probe.state_aging_hours"
)

// 默认值 = 集中前的各包 const（单一事实来源，Spec 定义与访问器 fallback 共用）。
const (
	// DefaultNodeFailStreakLimit 节点连续失败熔断阈值（原 credentialfpslot.nodeFailStreakLimit=3）。
	DefaultNodeFailStreakLimit = 3
	// DefaultNodeDisabledCooldownSeconds 节点 Disabled 冷却秒数（原 nodeDisabledCooldownSec=300）。
	DefaultNodeDisabledCooldownSeconds = 300
	// DefaultNodeDisabledBackoffCapSeconds 反复禁用指数退避封顶（秒）。
	// 默认 1800 与 URSM v2 BackoffCapSeconds（domains/ursm/v2/config.go:241）
	// 同值——P0-B 的对齐要求是"同一公式、同一封顶"，两套状态面在
	// cool×2^(N−1) 的行为上不可分叉。
	DefaultNodeDisabledBackoffCapSeconds = 1800
	// DefaultStickyFailureThreshold sticky 连续失败踢出阈值（原 executors/sticky.go AUDIT-1 用户语义=2）。
	DefaultStickyFailureThreshold = 2
	// DefaultStickyDegradedMemoryTTLSeconds 降级记忆默认存活 2 小时
	// （2026-12-22 · L461）：比普通 L1 sticky TTL（10min～30min）长一个
	// 量级，够覆盖「充值 / 换 key / 上游恢复」的典型等待窗口；又远短于
	// L3 客户端基线 TTL（24h），避免把会话长期钉在坏节点上。
	DefaultStickyDegradedMemoryTTLSeconds = 7200
	// DefaultFpSlotTTLSeconds 指纹槽无请求自动归还 TTL（原 slotTTLSeconds=1800）。
	DefaultFpSlotTTLSeconds = 1800
	// DefaultErrorProbeWorkers 错误触发主动探测 worker 并发（设计 §5.6 "执行并发 ≤5"）。
	DefaultErrorProbeWorkers = 5
	// MaxErrorProbeWorkers 探测并发硬上限。
	MaxErrorProbeWorkers = 5

	// DefaultModelNotFoundInitialCooldownSeconds MNF 首次冷却（30min 档，
	// Wave 2 任务二③ 三级化：聚合器临时 404/上游临时下架快速复位）。
	DefaultModelNotFoundInitialCooldownSeconds = 1800
	// DefaultModelNotFoundSustainedCooldownSeconds MNF 冷却期内二次 404 升级档
	// （7 天，原 writer.go 一刀切值，语义收窄为"疑似持续下架"）。
	DefaultModelNotFoundSustainedCooldownSeconds = 7 * 24 * 3600
	// DefaultModelDeprecatedCooldownSeconds 权威 deprecation 冷却
	// （30 天，原 writer.go 值不变）。
	DefaultModelDeprecatedCooldownSeconds = 30 * 24 * 3600

	// DefaultEmptyResponseStreakThreshold 空响应连击降级阈值（2026-11-11
	// 节点状态链断链①收口）。同一 (tenant,provider,credential,model) 节点
	// 连续 N 次 KindEmptyResponse ⇒ 绑定级冷却（auto_empty_response_streak）。
	// 生产依据：glm-5.3-flash 经 NIM 中继空流 48 起/6h 全失败而节点状态零痕迹
	// ——「短促突发仍只走 URSM 软信号」（既有语义，3 次以内不罚）与
	// 「持续性空响应必须有持久降级器」的分界线取 5。
	DefaultEmptyResponseStreakThreshold = 5

	// MinEmptyResponseStreakThreshold / MaxEmptyResponseStreakThreshold 是
	// 空响应连击阈值的**唯一**下限/上限口径（★ 2026-11-11 审计 B-7）。
	//
	// ★ 此前这个区间散在**三处**且彼此不一致：
	//
	//	① admin UI 契约（spec 的 Min: 2 / Max: 50）
	//	② 运行时防御性 clamp（clampThresholdInt(..., 2, 50)）—— 两处
	//	③ reducer 的注入值有效性守卫（domains/nodehealth 的 `n > 0` ⇒ 1 会被接受）
	//
	// ★★ 三处各写各的字面量 ⇒ ★★ 改一处忘另一处 ⇒ ★★ 迟早漂移
	// ★★（★ 这正是本仓反复出现的「同一口径散在多处」形态）。
	// ⇒ ★★ 现在**只有这一处**定义；②③ 一律引用它。
	//
	// ★ 为什么下限是 2 而不是 1：★ 阈值 **1** 等于「一次空响应即降级」，
	// ★ 与既有语义「短促突发（3 次以内）只走 URSM 软信号」冲突
	// ★ ⇒ admin 契约与运行时 clamp 一律把它夹到 2。
	MinEmptyResponseStreakThreshold = 2
	MaxEmptyResponseStreakThreshold = 50

	// DefaultEmptyResponseCooldownSeconds 空响应连击首次冷却（10min 档）：
	// 覆盖上游思考预算失控/中继半故障的常见恢复尺度；冷却期内连击再触发
	// 升级为 3×（30min）。远小于 MNF 档（30min/7d）——空响应是质量问题而非
	// 模型不存在，探测/请求成功即自动复位。
	DefaultEmptyResponseCooldownSeconds = 600
	// DefaultEmptyResponseSustainedCooldownSeconds 冷却期内二次连击升级档。
	DefaultEmptyResponseSustainedCooldownSeconds = 1800

	// DefaultProbeStateAgingHours 健康证据老化窗默认 2 小时（设计 §6.3
	// "2h 无证据节点转可疑"；watchdog 30min tick 读取，改值下一 tick 生效）。
	DefaultProbeStateAgingHours = 2
)

// Wave 2 任务二③（C4 三级化）新增键。
const (
	KeyModelNotFoundInitialCooldownSeconds   = "credential.model_not_found_initial_cooldown_seconds"
	KeyModelNotFoundSustainedCooldownSeconds = "credential.model_not_found_sustained_cooldown_seconds"
	KeyModelDeprecatedCooldownSeconds        = "credential.model_deprecated_cooldown_seconds"

	// 2026-11-11 节点状态链断链①（KindEmptyResponse 持久降级）新增键。
	KeyEmptyResponseStreakThreshold          = "nodehealth.empty_response_streak_threshold"
	KeyEmptyResponseCooldownSeconds          = "credential.empty_response_cooldown_seconds"
	KeyEmptyResponseSustainedCooldownSeconds = "credential.empty_response_sustained_cooldown_seconds"
)

// ThresholdSpecs returns the centralized routing/probe/fp-slot threshold specs.
func ThresholdSpecs() []*Spec {
	return []*Spec{
		{
			Key:             KeyNodeFailStreakLimit,
			EnvName:         "LLM_GATEWAY_ROUTING_NODE_FAIL_STREAK_LIMIT",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryRouting,
			Min:             floatPtr(1),
			Max:             floatPtr(10),
			Default:         DefaultNodeFailStreakLimit,
			Description:     "节点连续失败熔断阈值",
			DescriptionLong: "同一（凭据,模型）节点在滑动窗口内连续失败达到该次数即置 Disabled 进入冷却。原为 credentialfpslot 包内常量 3，Wave 2 集中化后可热更（热路径读者 ≤5s 生效，管理端写入立即生效）。",
			Unit:            "次",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyNodeDisabledCooldownSeconds,
			EnvName:         "LLM_GATEWAY_ROUTING_NODE_DISABLED_COOLDOWN_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryRouting,
			Min:             floatPtr(30),
			Max:             floatPtr(7200),
			Default:         DefaultNodeDisabledCooldownSeconds,
			Description:     "节点 Disabled 冷却时长（秒）",
			DescriptionLong: "节点被置 Disabled 后的冷却秒数，冷却到期由 IsUsable 自动恢复进路由池。原为 credentialfpslot 包内常量 300（5 分钟），Wave 2 集中化后可热更。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyNodeDisabledBackoffCapSeconds,
			EnvName:         "LLM_GATEWAY_ROUTING_NODE_DISABLED_BACKOFF_CAP_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryRouting,
			Min:             floatPtr(60),
			Max:             floatPtr(7200),
			Default:         DefaultNodeDisabledBackoffCapSeconds,
			Description:     "节点反复禁用指数退避封顶（秒）",
			DescriptionLong: "P0-B（2026-10-28 两层路由审计 G2）：同一节点第 N 次被禁用的冷却时长 = node_disabled_cooldown_seconds × 2^(N−1)，封顶本值。冷却到期后首个真实请求失败立即再禁用时同样按此公式递增（disable_count 先消费再自增）。与 URSM v2 record_request.lua 的 cool×2^disable_count 封顶 1800 同公式同封顶，两套 Redis 状态面的判死退避对齐。防抖语义：反复翻红的节点冷却指数拉长、可用容量下降——这正是目的（防抖优先于容量），封顶保证不失控。成功恢复（冷却到期后首个请求成功）时 disable_count 归零、退避从第一档重新开始。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyStickyFailureThreshold,
			EnvName:         "LLM_GATEWAY_ROUTING_STICKY_FAILURE_THRESHOLD",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryRouting,
			Min:             floatPtr(1),
			Max:             floatPtr(10),
			Default:         DefaultStickyFailureThreshold,
			Description:     "Sticky 连续失败踢出阈值",
			DescriptionLong: "同一 sticky 绑定连续失败达到该次数即删除绑定，下次请求重新走路由选择（两次失败间隔 >10s 时计数重置）。原为 executors/sticky.go AUDIT-1 用户语义默认 2，Wave 2 集中化后可热更；调用方显式传参时以传参为准。",
			Unit:            "次",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyStickyDegradedMemoryTTLSeconds,
			EnvName:         "LLM_GATEWAY_ROUTING_STICKY_DEGRADED_MEMORY_TTL_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryRouting,
			Min:             floatPtr(300),
			Max:             floatPtr(86400),
			Default:         DefaultStickyDegradedMemoryTTLSeconds,
			Description:     "会话降级记忆 TTL（秒）",
			DescriptionLong: "节点失败（余额用尽/临时错误/永久停止/并发限制）时，会话保留对原节点的记忆并按本 TTL 续期；原节点恢复后下一次请求自动回到它。默认 7200（2 小时），远长于普通 L1 sticky TTL（10min～30min）、远短于 L3 客户端基线 TTL（24h）。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyFpSlotTTLSeconds,
			EnvName:         "LLM_GATEWAY_DISGUISE_FP_SLOT_TTL_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategorySecurity,
			Min:             floatPtr(300),
			Max:             floatPtr(86400),
			Default:         DefaultFpSlotTTLSeconds,
			Description:     "指纹槽自动归还 TTL（秒）",
			DescriptionLong: "指纹槽最后一次请求后经过该时长即由 Redis 过期自动归还，新客户端可立即获取。原为 credentialfpslot 包内常量 1800（30 分钟），Wave 2 集中化后可热更；后台 reclaim 的 idle 阈值跟随此值（管理端显式配置 disguise.reclaim_idle_seconds 时以该配置为准）。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyErrorProbeWorkers,
			EnvName:         "LLM_GATEWAY_ERROR_PROBE_WORKERS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryErrorProbe,
			Min:             floatPtr(1),
			Max:             floatPtr(float64(MaxErrorProbeWorkers)),
			Default:         DefaultErrorProbeWorkers,
			Description:     "错误触发主动探测 worker 并发",
			DescriptionLong: "错误触发的主动探测队列执行并发（设计 §5.6：执行并发 ≤5）。原 main.go 硬编码 1、仅 LLM_GATEWAY_ERROR_PROBE_WORKERS 环境变量可调；接入 settings 后优先级为 settings_kv > 环境变量 > 默认 5。worker 池在进程启动时固定，修改后需重启网关生效。",
			Unit:            "个",
			DangerLevel:     Warning,
			HotReload:       false,
		},
		{
			Key:             KeyModelNotFoundInitialCooldownSeconds,
			EnvName:         "LLM_GATEWAY_CREDENTIAL_MODEL_NOT_FOUND_INITIAL_COOLDOWN_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryCircuitBreaker,
			Min:             floatPtr(60),
			Max:             floatPtr(604800),
			Default:         DefaultModelNotFoundInitialCooldownSeconds,
			Description:     "MNF 首次冷却（秒）",
			DescriptionLong: "请求路径 model_not_found（404）首次写绑定时（凭据,模型）的冷却时长。30 分钟档覆盖聚合器临时 404/上游临时下架/路由抖动，到期自动复位；冷却期内二次 404 才升级到持续档（credential.model_not_found_sustained_cooldown_seconds）。2026-09-22 Wave 2 三级化：原 writer 一刀切 7 天。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyModelNotFoundSustainedCooldownSeconds,
			EnvName:         "LLM_GATEWAY_CREDENTIAL_MODEL_NOT_FOUND_SUSTAINED_COOLDOWN_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryCircuitBreaker,
			Min:             floatPtr(1800),
			Max:             floatPtr(2592000),
			Default:         DefaultModelNotFoundSustainedCooldownSeconds,
			Description:     "MNF 持续冷却（秒）",
			DescriptionLong: "绑定已在 MNF 冷却期内再次收到请求路径 404 时的升级冷却时长（疑似持续下架）。默认 7 天；探测梯（≤6h 上限）仍是误升级的权威自愈通道——直连+网关双轮成功即恢复。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyModelDeprecatedCooldownSeconds,
			EnvName:         "LLM_GATEWAY_CREDENTIAL_MODEL_DEPRECATED_COOLDOWN_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryCircuitBreaker,
			Min:             floatPtr(86400),
			Max:             floatPtr(31536000),
			Default:         DefaultModelDeprecatedCooldownSeconds,
			Description:     "模型下线（deprecation）冷却（秒）",
			DescriptionLong: "上游权威下线信号（HTTP 410 Gone/明确 deprecated 报文）写绑定时（凭据,模型）的冷却时长。deprecation 是权威结论（模型不会回来），默认 30 天，与 2026-08-05 语义一致。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyEmptyResponseStreakThreshold,
			EnvName:         "LLM_GATEWAY_NODEHEALTH_EMPTY_RESPONSE_STREAK_THRESHOLD",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryCircuitBreaker,
			Min:             floatPtr(MinEmptyResponseStreakThreshold),
			Max:             floatPtr(MaxEmptyResponseStreakThreshold),
			Default:         DefaultEmptyResponseStreakThreshold,
			Description:     "空响应连击降级阈值（次）",
			DescriptionLong: "同一 (凭据,模型) 绑定连续 N 次 empty_response（上游 200 但零内容，如 NIM 中继空流/思考型模型烧光预算）时写绑定级冷却（auto_empty_response_streak），从候选池摘除一段时间。阈值以下仍只记 URSM 软信号，不影响绑定可用性。2026-11-11 节点状态链断链①：此前空响应在断路器/绑定/探针三处均无痕迹，48 起/6h 全失败仅剩窗口分软信号。",
			Unit:            "次",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyEmptyResponseCooldownSeconds,
			EnvName:         "LLM_GATEWAY_CREDENTIAL_EMPTY_RESPONSE_COOLDOWN_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryCircuitBreaker,
			Min:             floatPtr(60),
			Max:             floatPtr(86400),
			Default:         DefaultEmptyResponseCooldownSeconds,
			Description:     "空响应连击首次冷却（秒）",
			DescriptionLong: "空响应连击达到阈值后绑定级冷却的首次时长（默认 10 分钟）。探测/请求成功即自动复位。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyEmptyResponseSustainedCooldownSeconds,
			EnvName:         "LLM_GATEWAY_CREDENTIAL_EMPTY_RESPONSE_SUSTAINED_COOLDOWN_SECONDS",
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryCircuitBreaker,
			Min:             floatPtr(180),
			Max:             floatPtr(604800),
			Default:         DefaultEmptyResponseSustainedCooldownSeconds,
			Description:     "空响应连击升级冷却（秒）",
			DescriptionLong: "绑定已在空响应冷却期内连击再次触发时的升级时长（默认 30 分钟）。空响应是质量问题而非模型不存在，故整体远小于 MNF 档（30min/7d）。",
			Unit:            "秒",
			DangerLevel:     Warning,
			HotReload:       true,
		},
		{
			Key:             KeyProbeStateAgingHours,
			EnvName:         EnvNameAuto(KeyProbeStateAgingHours),
			Type:            TypeInt,
			Scope:           ScopePlatform,
			Category:        CategoryErrorProbe,
			Min:             floatPtr(1),
			Max:             floatPtr(24),
			Default:         DefaultProbeStateAgingHours,
			Description:     "健康证据老化窗（小时）",
			DescriptionLong: "healthy_confirmed 绑定在该窗内既无成功请求也无 ok 探测即视为证据陈旧：非常用模型看门狗不再顺延其下次探测，而是降回 recovering 走共识复核（设计\"2h 无证据→可疑→后台 ping\"）。watchdog 每 30 分钟 tick 读取，改值下一 tick 生效。",
			Unit:            "小时",
			DangerLevel:     Warning,
			HotReload:       true,
		},
	}
}

// NodeFailStreakLimit returns the node fail-streak circuit threshold.
// Cached read: ≤5s reload window on the routing hot path.
func NodeFailStreakLimit() int {
	return clampThresholdInt(CachedPlatformInt(KeyNodeFailStreakLimit, DefaultNodeFailStreakLimit), 1, 10)
}

// ProbeStateAgingHours returns the healthy-evidence aging window in hours
// (Wave 3 B2①). Read once per 30-min watchdog tick; uncached is fine and
// hot-reloads on the next tick.
func ProbeStateAgingHours() int {
	return clampThresholdInt(GetPlatformInt(KeyProbeStateAgingHours, DefaultProbeStateAgingHours), 1, 24)
}

// NodeDisabledCooldownSeconds returns the node Disabled cooldown in seconds.
// Cached read: ≤5s reload window on the routing hot path.
func NodeDisabledCooldownSeconds() int {
	return clampThresholdInt(CachedPlatformInt(KeyNodeDisabledCooldownSeconds, DefaultNodeDisabledCooldownSeconds), 30, 7200)
}

// NodeDisabledBackoffCapSeconds returns the cap for the exponential
// disable-backoff (P0-B): Nth disable cools cooldown×2^(N−1), capped here.
// Cached read: consumed once per RecordNodeFailure write path.
func NodeDisabledBackoffCapSeconds() int {
	return clampThresholdInt(CachedPlatformInt(KeyNodeDisabledBackoffCapSeconds, DefaultNodeDisabledBackoffCapSeconds), 60, 7200)
}

// StickyFailureThreshold returns the sticky consecutive-failure eviction
// threshold used as the default when a RecordFailure caller passes no
// explicit threshold.
func StickyFailureThreshold() int {
	return clampThresholdInt(CachedPlatformInt(KeyStickyFailureThreshold, DefaultStickyFailureThreshold), 1, 10)
}

// StickyDegradedMemoryTTL returns the TTL of the session-scoped "degraded
// memory" — the window during which a session keeps remembering its
// original node after that node failed (balance exhausted / transient /
// permanently stopped / concurrency-limited), so the session can switch back
// automatically once the node recovers.
//
// 2026-12-22 (L461): distinct from the ordinary L1 sticky TTL (10min–30min)
// on purpose — waiting for a recharge / key replacement takes hours, while
// the ordinary TTL would expire the memory mid-wait. Bounded well below the
// 24h client-baseline TTL so a session is never pinned to a dead node for a
// whole day.
func StickyDegradedMemoryTTL() time.Duration {
	secs := clampThresholdInt(
		CachedPlatformInt(KeyStickyDegradedMemoryTTLSeconds, DefaultStickyDegradedMemoryTTLSeconds),
		300, 86400,
	)
	return time.Duration(secs) * time.Second
}

// FpSlotTTLSeconds returns the fingerprint-slot auto-release TTL in seconds.
// Cached read: slot TTL is stamped on every acquire/Lua call.
func FpSlotTTLSeconds() int {
	return clampThresholdInt(CachedPlatformInt(KeyFpSlotTTLSeconds, DefaultFpSlotTTLSeconds), 300, 86400)
}

// ErrorProbeWorkers returns the error-triggered active-probe worker pool
// size. Startup-only read (goroutine pool is fixed at Start).
func ErrorProbeWorkers() int {
	return clampThresholdInt(GetPlatformInt(KeyErrorProbeWorkers, DefaultErrorProbeWorkers), 1, MaxErrorProbeWorkers)
}

// ModelNotFoundInitialCooldownSeconds returns the first-tier MNF binding
// cooldown. Uncached read: the writer fires once per request-path 404
// (low frequency), so hot-reload is immediate without cache complexity.
func ModelNotFoundInitialCooldownSeconds() int {
	return clampThresholdInt(GetPlatformInt(KeyModelNotFoundInitialCooldownSeconds, DefaultModelNotFoundInitialCooldownSeconds), 60, 604800)
}

// ModelNotFoundSustainedCooldownSeconds returns the escalated MNF binding
// cooldown for a second 404 landing inside the initial cooling window.
func ModelNotFoundSustainedCooldownSeconds() int {
	return clampThresholdInt(GetPlatformInt(KeyModelNotFoundSustainedCooldownSeconds, DefaultModelNotFoundSustainedCooldownSeconds), 1800, 2592000)
}

// ModelDeprecatedCooldownSeconds returns the authoritative-deprecation
// binding cooldown.
func ModelDeprecatedCooldownSeconds() int {
	return clampThresholdInt(GetPlatformInt(KeyModelDeprecatedCooldownSeconds, DefaultModelDeprecatedCooldownSeconds), 86400, 31536000)
}

// EmptyResponseStreakThreshold returns the consecutive empty-response count
// that escalates a binding-scoped cooldown (node-state chain gap #1, 2026-11-11).
func EmptyResponseStreakThreshold() int {
	return clampThresholdInt(GetPlatformInt(KeyEmptyResponseStreakThreshold, DefaultEmptyResponseStreakThreshold), MinEmptyResponseStreakThreshold, MaxEmptyResponseStreakThreshold)
}

// EmptyResponseStreakThresholdCached 是 EmptyResponseStreakThreshold 的**缓存**版。
//
// ★ 2026-11-11 审计 F-B2：★ 该阈值在 nodehealth 归约路径上**逐次**读取
// ★ ★⇒ ★★ uncached 族每次都打一次 DB（★ settings_kv 一条 SELECT、★ 5s 超时）
// ★ ★⇒ ★★ 而 uncached 版曾被放在**进程级全局锁**内调用（★ 详见 reducer.go 的修复说明）
// ★ ★⇒ ★★ DB 抖动 ⇒ ★★ 全网关的 nodehealth 归约串行化阻塞。
// ⇒ ★★ 修法：★ 走 **CachedPlatformInt**（★ 5s TTL）★ ★ 热更语义只损失 ≤5s
// ★ ★（★ ★ 该缓存族自己的注释就写着「短 TTL 保留运维热更语义」★ ★ ⇒ ★★ 属既有口径）。
func EmptyResponseStreakThresholdCached() int {
	return clampThresholdInt(CachedPlatformInt(KeyEmptyResponseStreakThreshold, DefaultEmptyResponseStreakThreshold), MinEmptyResponseStreakThreshold, MaxEmptyResponseStreakThreshold)
}

// EmptyResponseCooldownSeconds returns the initial binding cooldown for an
// empty-response streak demotion.
func EmptyResponseCooldownSeconds() int {
	return clampThresholdInt(GetPlatformInt(KeyEmptyResponseCooldownSeconds, DefaultEmptyResponseCooldownSeconds), 60, 86400)
}

// EmptyResponseSustainedCooldownSeconds returns the escalated cooldown when a
// streak fires again while the binding is already auto_empty_response_streak-cooled.
func EmptyResponseSustainedCooldownSeconds() int {
	return clampThresholdInt(GetPlatformInt(KeyEmptyResponseSustainedCooldownSeconds, DefaultEmptyResponseSustainedCooldownSeconds), 180, 604800)
}

// clampThresholdInt defends against out-of-range values arriving through
// env or a hand-edited settings_kv row (Spec.Min/Max only gate admin PUTs).
func clampThresholdInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
