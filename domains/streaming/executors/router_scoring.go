package executors

import (
	"context"
	"log/slog"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
	"github.com/kaixuan/llm-gateway-go/modeliqdata"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// LoadScoreWeights 定义路由评分的权重配置（Phase 1）
type LoadScoreWeights struct {
	ConcurrencyWeight float64 // 全局并发压力权重
	IdentityWeight    float64 // 单 identity 压力权重
	LatencyWeight     float64 // 响应延迟权重
	QualityWeight     float64 // 成功率权重
	// CostWeight / IQWeight 是 M2 RT-2 的可选扩展维度，默认 0（关闭）：
	// 关闭时 composite 与历史公式逐字节一致（OffIsByteIdentical 测试钉住）。
	//   - CostWeight：shadow cost-optimized 策略的混合单价维度进入生效评分
	//     （calculateCostPenalty，未知价格=最大惩罚，不是免费）。
	//   - IQWeight：模型标准 IQ（AA Intelligence Index 0-100）进入生效评分
	//     （calculateIQPenalty，未知 IQ=中性 0.5，fail-open）。
	CostWeight float64 // 可选：混合单价（in+out per 1M）惩罚权重
	IQWeight   float64 // 可选：标准 IQ 惩罚权重
	// OutlierWeight (P1-A, 2026-10-28 两层路由审计 G3) 池内成功率离群惩罚
	// 权重（LLM_GATEWAY_ROUTING_W_OUTLIER，默认 0 —— 审计档「惩罚权重从 0
	// 开始 env 调起」）。判据见 strategy.go 的 SuccessRatePoolStats。置 0 时
	// composite 与关闭前逐字节一致（OffIsByteIdentical 同族测试钉住）。
	OutlierWeight float64 // 可选：池内成功率离群强惩罚权重
	// CacheAffinityWeight (P1-B-③, 2026-10-28 两层路由审计) prompt-cache 亲和
	// 权重（LLM_GATEWAY_ROUTING_W_CACHE，默认 0 —— 与离群同款「从 0 调起」：
	// 命中率数据先观测，运营确认分布后调起）。cachePenalty = 1 − 命中率，
	// 高命中 ⇒ 低惩罚 ⇒ 更易被选中。置 0 时 composite 逐字节一致。
	CacheAffinityWeight float64 // 可选：prompt-cache 亲和（1−命中率）惩罚权重
}

// LoadScoreEnvWeights 是 R48 §3 A2 改造的载体——把 calculateLoadScore 中
// 6 个 env+clamp 调用在 Router 启动时一次性解析缓存到结构体里。
// calculateLoadScore 走快路径时直接读 struct 字段，不再每次 planByTier
// 都重新做 envFloat + clampEnvWeight。
//
// 闭包语义保留：
//   - 旧实现用 envFloat("X", default) 解析，每次 planByTier 重新读 env
//   - 新实现 Router 启动后第一次 planCandidates 才落地 EnvWeights（NewRouter
//     时 pre-parse，且 prepParseAtRouterInit 可显式重读），**不是 Setenv 后即生效**
//   - 因此本改造满足 D01 §三 A2 描述的 "需过『先 NewRouter 后 Setenv』测试面" 约束
//   - 若业务方要在运行时调整（极罕见），可显式调用 Router.preParseLoadScoreEnvWeights()
//     重读 env
type LoadScoreEnvWeights struct {
	StickyWeight    float64 // LLM_GATEWAY_ROUTING_W_STICKY (default 0.15)
	RecencyWeight   float64 // LLM_GATEWAY_ROUTING_W_RECENCY (default 0.05)
	BalanceWeight   float64 // LLM_GATEWAY_ROUTING_W_BALANCE (default 0.05)
	PlanQuotaWeight float64 // LLM_GATEWAY_ROUTING_W_PLANQUOTA (default 0.10)
	HeadroomWeight  float64 // LLM_GATEWAY_ROUTING_W_HEADROOM (default 0.05)
	CapacityWeight  float64 // LLM_GATEWAY_ROUTING_W_CAPACITY (default 0.02)
	// RecoveryWeight (P0-A, 2026-10-28 两层路由审计 G1) 恢复期惩罚权重
	//（LLM_GATEWAY_ROUTING_W_RECOVERY，默认 0.10）——刚从熔断/禁用中恢复
	// 的候选在 ramp 窗口内线性降权。置 0 时 recovery 维度整体关闭，
	// composite 与首跳份额和关闭前逐字节一致。
	RecoveryWeight float64 // LLM_GATEWAY_ROUTING_W_RECOVERY (default 0.10)
}

// DefaultLoadScoreWeights 返回默认权重配置
//
// Audit 2026-09-14 R28 #13: this constructor is the ONLY authority for the
// live-routing hot path (P2C composite in calculateLoadScore ← Router.LoadScoreWeights).
// The admin knob routing_policy.scoring_weights_json (admin /api/routing/
// scoring-weights GET/PATCH) is a DIAGNOSTIC PREVIEW only — it feeds
// /api/routing/resolve and /api/routing/score-details, never this hot path.
// Admin responses carry "display_only":true + "note" to disclose that.
//
// CostWeight/IQWeight（M2 RT-2）默认 0（关闭）：关闭时评分与历史公式完全一致。
// 通过 env 开启：LLM_GATEWAY_ROUTING_W_COST / LLM_GATEWAY_ROUTING_W_IQ
// （沿用本文件 W_HEADROOM/W_CAPACITY 的 env 惯例），非法值回落 0。
func DefaultLoadScoreWeights() LoadScoreWeights {
	return LoadScoreWeights{
		ConcurrencyWeight: 0.4,
		IdentityWeight:    0.1,
		LatencyWeight:     0.3,
		QualityWeight:     0.2,
		// 2026-09-19 成本感知选路（docs/design/2026-09-19-two-layer-priority-
		// and-cost-routing.md §2）：边际成本模型默认启用——Round 1（订阅/
		// 计划/免费）边际成本=0 永不被价格压低，Round 2（按量）按混合单价
		// 线性惩罚。效率维度（延迟 0.3+质量 0.2）仍主导，成本在同效率候选
		// 间倾斜。env 置 0 可整体关闭（关闭时评分公式与 RT-2 之前完全一致）。
		CostWeight: envFloat("LLM_GATEWAY_ROUTING_W_COST", 0.15),
		IQWeight:   envFloat("LLM_GATEWAY_ROUTING_W_IQ", 0),
		// P1-A 默认 0（审计档「惩罚权重从 0 开始 env 调起」）——只观测不罚，
		// 运营按 llmgw_routing_outlier_candidates 观测读数调起。
		OutlierWeight: envFloat("LLM_GATEWAY_ROUTING_W_OUTLIER", 0),
		// P1-B-③ 默认 0：命中率信号（migration 915 / Candidate.RecentCacheRate）
		// 先随候选带出、随 LOAD_SCORE_V2 日志观测；分布确认后再调起。
		CacheAffinityWeight: envFloat("LLM_GATEWAY_ROUTING_W_CACHE", 0),
	}
}

// DefaultLoadScoreEnvWeights 给出 6 个维度权重的预解析默认值。
// 与 DefaultLoadScoreWeights 的默认值语义完全一致；区别在于本函数只在
// Router 启动期 NewRouter 时调用一次，结果缓存到 Router.EnvWeights。
//
// R48 §3 A2：calculateLoadScore 热路径每次 planByTier 都调用 envFloat 6 次
// ——n=10 候选场景下 60 次 hash lookup + ParseFloat + 临时字符串分配。
// 移到 Router 启动期后热路径直接读 struct 字段，0 分配、0 syscall。
func DefaultLoadScoreEnvWeights() LoadScoreEnvWeights {
	return LoadScoreEnvWeights{
		StickyWeight:    clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_STICKY", 0.15)),
		RecencyWeight:   clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_RECENCY", 0.05)),
		BalanceWeight:   clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_BALANCE", 0.05)),
		PlanQuotaWeight: clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_PLANQUOTA", 0.10)),
		HeadroomWeight:  clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_HEADROOM", 0.05)),
		CapacityWeight:  clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_CAPACITY", 0.02)),
		RecoveryWeight:  clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_RECOVERY", 0.10)),
	}
}

// readEnvWeights 返回 calculateLoadScore 所需的 7 个维度权重。
// 优先读 Router.EnvWeights 缓存（NewRouter 时一次性预解析）。
// 兼容回退：当 r == nil 或 r.EnvWeights 未初始化（早期测试 / 自定义 Router），
// 实时走 envFloat+clampEnvWeight，保持与 R47 行为逐字节一致。
func readEnvWeights(r *Router) (sticky, recency, balance, planQuota, headroom, capacity, recovery float64) {
	if r != nil && r.EnvWeights != nil {
		ew := r.EnvWeights
		return ew.StickyWeight, ew.RecencyWeight, ew.BalanceWeight, ew.PlanQuotaWeight, ew.HeadroomWeight, ew.CapacityWeight, ew.RecoveryWeight
	}
	sticky = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_STICKY", 0.15))
	recency = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_RECENCY", 0.05))
	balance = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_BALANCE", 0.05))
	planQuota = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_PLANQUOTA", 0.10))
	headroom = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_HEADROOM", 0.05))
	capacity = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_CAPACITY", 0.02))
	recovery = clampEnvWeight(envFloat("LLM_GATEWAY_ROUTING_W_RECOVERY", 0.10))
	return
}

// calculateLoadScore 计算凭据的综合负载分数
// 分数越低越好（越可能被选中）—— P2C 选择在 router.go 中取 min。
//
// 方向一致性：composite 的每一项都必须是「惩罚」。
//   - concurrency / identity / quality：天然是惩罚。
//   - latencyScore / headroom：calculateLatencyScore / calculateHeadroom 返回
//     「健康度/奖励」（越大越好，见 docs/design/2026-07-20-latency-aware-routing.md
//     §2.1 分段表：< 800ms → 1.0）。此处用 (1 - x) 转成惩罚后相加，
//     否则低延迟/高 headroom 的好凭据 composite 偏高被 P2C 惩罚，与设计意图
//     （偏好低延迟、高 headroom）相反。
//     2026-07-24 审计修正：60809965 重写后直接相加导致方向反转。
func calculateLoadScore(c provider.Candidate, r *Router, ctx context.Context, weights LoadScoreWeights, stratIn StrategyInput) float64 {
	concurrencyScore := calculateConcurrencyScore(c, r, ctx)
	identityScore := calculateIdentityScore(c, r)
	latencyScore := calculateLatencyScore(c, r)
	qualityScore := calculateQualityScore(c)

	headroom := calculateHeadroom(c, r)
	// R48 §3 A2：6 个 env+clamp 改读 r.EnvWeights（启动期 NewRouter 一次性预解析）。
	// 旧实现（注释保留在 git blame）每次 planByTier 都做 envFloat + clampEnvWeight
	// ——10 候选 × 6 = 60 次 hash lookup + ParseFloat + strconv 分配。
	// 新路径直接读 struct 字段，0 分配、0 syscalls。回退路径：当 r == nil 或
	// r.EnvWeights 未初始化（极早期/自定义测试）时仍走 env 实时读，保证向后兼容。
	stickyWeight, recencyWeight, balanceWeight, planQuotaWeight, headroomWeight, capacityWeight, recoveryWeight := readEnvWeights(r)
	latencyPenalty := 1.0 - latencyScore
	headroomPenalty := 1.0 - headroom
	// Capacity nudge (2026-08-13): a deliberately tiny term so the credential's
	// concurrency capacity (Candidate.Weight) biases the P2C score in favor of
	// higher-capacity nodes even outside exact ties. It saturates at the default
	// weight (100) so normal pools are unaffected and only sub-default nodes get
	// a small penalty; the dominant load/health terms and the capacity-aware
	// tie-breaks (pickWeightedTie) carry the real weighting. Set
	// LLM_GATEWAY_ROUTING_W_CAPACITY=0 to disable entirely.
	capacityPenalty := capacityPenaltyForWeight(c.Weight)
	composite :=
		concurrencyScore*weights.ConcurrencyWeight +
			identityScore*weights.IdentityWeight +
			latencyPenalty*weights.LatencyWeight +
			qualityScore*weights.QualityWeight +
			headroomPenalty*headroomWeight + // 高 headroom → 低惩罚 → 更易被选中
			capacityPenalty*capacityWeight

	if c.DynamicPriority != nil {
		// The rolling formula already includes latency, success and cost.
		composite -= latencyPenalty*weights.LatencyWeight + qualityScore*weights.QualityWeight
		composite += *c.DynamicPriority * (weights.LatencyWeight + weights.QualityWeight + weights.CostWeight)
	}

	// M2 RT-2 (2026-08-15): optional cost/IQ dimensions from the shadow
	// strategies enter the effective score. Guarded so the default (weights
	// zero / off) hot path stays byte-identical to the pre-RT-2 composite.
	var costPenalty, iqPenalty float64
	if weights.CostWeight > 0 && c.DynamicPriority == nil {
		costPenalty = calculateCostPenalty(c)
		composite += costPenalty * weights.CostWeight
	}
	if weights.IQWeight > 0 {
		iqPenalty = calculateIQPenalty(c)
		composite += iqPenalty * weights.IQWeight
	}

	// 2026-09-19 sticky-session load balancing: 新会话节点选择的三个新维度。
	//   - sticky 惩罚：该节点 5 分钟滑窗内的 sticky 会话数 / 并发容量，
	//     会话多且容量小的节点被压低，按容量拉平各节点承载的会话量，
	//     降低上游按并发会话封禁的风险；
	//   - recency 惩罚：节点最近一次请求距今越近惩罚越高（默认 30s
	//     线性衰减到 0），把突发的新会话在毫级粒度上摊开；
	//   - balance 惩罚：按量计费（billing round 2）凭据余额低于水位
	//     线（默认 $5）线性加重，0 余额=1；订阅/免费凭据不适用。
	// sticky/recency 仅在 Router.StickyLoad 接线后生效（未接线=纯 0，
	// 与历史 composite 逐字节一致，测试/旧部署零影响）；balance 只依赖
	// candidate 字段。三者权重均可用 env 置 0 整体关闭。
	// R48 §3 A2：stickyWeight/recencyWeight/balanceWeight/planquotaWeight 在
	// calculateLoadScore 入口已通过 readEnvWeights(r) 一次性预读（line 102）。
	// 此处不再重复 envFloat——参考 D01 §三 A2 描述。
	// R48 §4 B 方案：从 stratIn.StickySnapshot 读 sticky/recency。
	// 该 map 在 planCandidates 进入 planByTier 前由
	// r.StickyLoad.Snapshot(ids) 一次性构建（router.go:589-597 一带），
	// 把每候选 Info() 的 2 次写锁降到 n=10 时总共 1 次锁。
	// fallback: nil/缺 key → stickySessionPenalty/recentRequestPenalty 内部走 Info()。
	var stickyPenalty, recencyPenalty float64
	if r != nil && r.StickyLoad != nil {
		if stickyWeight > 0 {
			stickyPenalty = stickySessionPenalty(c, r, stratIn.StickySnapshot)
		}
		if recencyWeight > 0 {
			recencyPenalty = recentRequestPenalty(c, r, stratIn.StickySnapshot)
		}
	}
	var balancePenalty float64
	if balanceWeight > 0 {
		balancePenalty = balancePenaltyForCandidate(c)
	}
	// 2026-09-19 计划额度惩罚（5h/周窗口，docs/design §3）：周期性 tokenplan
	// 的用量探测（credentials.plan_quota_used_percent，zhipu/minimax 探针与
	// 429 被动推断写入）折成 0..1 惩罚——用量越高惩罚越高，流量被导向剩余
	// 额度多的计划凭据：窗口重置前把额度用掉（沉没成本不浪费），同时避免
	// 把单一 5h/周窗提前打爆（429→冷却→整窗闲置才是最大浪费）。无探测数据
	// fail-open=0，PAYG/免费不适用。
	// R48 §3 A2：planQuotaWeight 已在 calculateLoadScore 入口由 readEnvWeights 预读（line 104）。
	var planQuotaPenalty float64
	if planQuotaWeight > 0 {
		planQuotaPenalty = planQuotaPenaltyForCandidate(c)
	}
	// P0-A (2026-10-28 两层路由审计 G1) 恢复期渐进回流量（recovery ramp）：
	// 刚从熔断/禁用恢复的候选在 ramp 窗口内吃线性惩罚——治「1 成功即全量
	// 回池 → 二次打挂 → 再翻红」的 re-flapping 振荡（HAProxy slow-start 的
	// 打分层实现）。信号源两路（任一路「晚恢复」即生效）：
	//   - NodeState.RecoveredAt：Redis 状态面（filterHealthyNodes 已把快照
	//     挂在 c.RoutedNodeState 上，零额外 IO；authoritative 模式下此路无
	//     快照、自然不参与）；
	//   - breaker.RecoveredAt：内存熔断面（Router.CircuitRecovery，两种
	//     路由模式下 executor 都在写）。
	// 无信号/窗口外 → 0（与历史 composite 逐字节一致）；recoveryWeight=0
	// 或 ramp 窗口 env=0 时整个维度关闭。
	var recoveryPenalty float64
	if recoveryWeight > 0 {
		recoveryPenalty = recoveryPenaltyForCandidate(c, r)
	}
	// P1-A (2026-10-28 两层路由审计 G3) 慢性病离群惩罚：成功率显著低于池内
	// 同伴（均值−3×MAD）、样本充足（≥30）、池够深（≥3）的候选吃固定强惩罚。
	// 治「成功率 60% 但无连败 ⇒ 判死面（NodeState/breaker）永远抓不到」的
	// 慢性病形态——Envoy success-rate ejection 的池深护栏版，第一步只降权
	// 不硬弹出（权重默认 0，LLM_GATEWAY_ROUTING_W_OUTLIER 调起）。权重走
	// weights.OutlierWeight（与 CostWeight/IQWeight 的可选维度同族：随每次
	// 评分的 weights 下发，不进 Router 启动期缓存）。
	// 池统计为 nil（未接线/池太浅）时惩罚恒 0，composite 逐字节一致。
	var outlierPenalty float64
	if weights.OutlierWeight > 0 {
		outlierPenalty = successRateOutlierPenalty(c, stratIn.SuccessRatePoolStats)
	}
	// P1-B-③ prompt-cache 亲和（可选维度，默认 0）：与 CostWeight/IQWeight
	// 同族——随 weights 下发，无信号候选中性 0。
	var cachePenalty float64
	if weights.CacheAffinityWeight > 0 {
		cachePenalty = calculateCacheAffinityPenalty(c)
	}
	composite += stickyPenalty*stickyWeight +
		recencyPenalty*recencyWeight +
		balancePenalty*balanceWeight +
		planQuotaPenalty*planQuotaWeight +
		recoveryPenalty*recoveryWeight +
		outlierPenalty*weights.OutlierWeight +
		cachePenalty*weights.CacheAffinityWeight

	if rand.Float64() < 0.1 {
		var balUsable, balUrgency float64
		balSpendMode := "legacy"
		if n, ok := normalizedBalanceForCandidate(c); ok {
			balUsable = n.UsableUSD
			balUrgency = n.Urgency
			balSpendMode = n.SpendMode
		}
		slog.Info("LOAD_SCORE_V2",
			"credential_id", c.CredentialID,
			"concurrency_score", concurrencyScore,
			"identity_score", identityScore,
			"latency_score", latencyScore,
			"latency_penalty", latencyPenalty,
			"quality_score", qualityScore,
			"headroom", headroom,
			"headroom_penalty", headroomPenalty,
			"capacity_weight", c.Weight,
			"capacity_penalty", capacityPenalty,
			"cost_penalty", costPenalty,
			"iq_penalty", iqPenalty,
			"sticky_penalty", stickyPenalty,
			"recency_penalty", recencyPenalty,
			"balance_penalty", balancePenalty,
			"balance_usable_usd", balUsable,
			"balance_urgency", balUrgency,
			"balance_spend_mode", balSpendMode,
			"plan_quota_penalty", planQuotaPenalty,
			"recovery_penalty", recoveryPenalty,
			"outlier_penalty", outlierPenalty,
			"cache_penalty", cachePenalty,
			"composite", composite,
		)
	}

	return composite
}

// calculateCostPenalty normalizes the MARGINAL cost of the next request into a
// 0..1 penalty for calculateLoadScore.
//
// Billing-aware model (2026-09-19, docs/design/2026-09-19-two-layer-priority-
// and-cost-routing.md §2): the routing cost dimension prices the *next*
// request, not the sunk monthly fee —
//
//   - Round 1 (free / token_plan / code_plan / agent_plan / monthly): the
//     periodic plan is already paid for, so the marginal cost of using the
//     remaining quota is ≈0 → penalty 0 regardless of price fields. This also
//     fixes the pre-2026-09-19 blind spot where a subscription credential
//     without per-1M unit prices was scored as "most expensive" (unknown =
//     max penalty) even though its true marginal cost is zero.
//   - Round 2 (PAYG per_token &c.): the blended unit price
//     (PriceInPer1M + PriceOutPer1M, USD per 1M tokens) rises linearly and
//     saturates at the soft cap (env LLM_GATEWAY_ROUTING_COST_CAP, default
//     $30/1M blended — roughly the premium-model frontier) so a single
//     expensive outlier cannot dominate the composite. Unknown prices keep
//     the RT-2 "unknown is NOT free" semantics: max penalty 1.0.
//
// P1-C (audit 2026-10-28 §4): CNY-denominated offers are converted to USD via
// settings.CNYScoreFX() BEFORE the cap division — previously a ¥60/1M CNY
// offer was divided by the $30/1M USD cap and read as "2× the premium
// frontier" (max penalty) while billing booked it as ~$8.3 (记账侧
// CNYToUSDFX 同尺折算)。混币种 cohort 里 CNY 候选被系统性压死，两侧口径
// 不可比。汇率可配（LLM_GATEWAY_CNY_TO_USD_FX），默认与记账同锚 7.2。
func calculateCostPenalty(c provider.Candidate) float64 {
	if provider.BillingRound(c.BillingMode) == 1 {
		return 0
	}
	if c.PriceInPer1M == nil || c.PriceOutPer1M == nil {
		return 1.0
	}
	cap := envFloat("LLM_GATEWAY_ROUTING_COST_CAP", 30)
	if cap <= 0 {
		cap = 30
	}
	blended := *c.PriceInPer1M + *c.PriceOutPer1M
	if blended <= 0 {
		return 0
	}
	// 多币种汇率转换：将非USD币种转换为USD进行比较
	if c.Currency != "" && !strings.EqualFold(c.Currency, "USD") {
		rate, err := settings.GetExchangeRateToUSD(c.Currency)
		if err == nil && rate > 0 {
			blended /= rate
		}
		// 如果转换失败，保持原值（保守处理）
	}
	p := blended / cap
	if p > 1.0 {
		p = 1.0
	}
	return p
}

// calculateCacheAffinityPenalty (P1-B-③, audit 2026-10-28 §4) turns the
// candidate's token-weighted cached-input share (Candidate.RecentCacheRate,
// migration 915) into a 0..1 penalty: high hit rate → low penalty → preferred.
// 与 sticky 保留机制互证：sticky = 保持亲和，本维度 = 把亲和的价值量化进
// 打分（cache 折扣价 + 更低 TTFT）。
//
// 无信号语义（与 rsr 冷启动同款 fail-open）：nil rate / samples 不足 ⇒ 0
// （中性，不奖不罚）——命中率数据缺失的候选不能因为「没数据」被压。
// 实测 0 命中（样本充足）≠ 无信号：那是「上游不给这个模型缓存」的证据，
// 吃满惩罚 1.0。样本下限复用 calculateQualityScore 的 ≥10 惯例。
func calculateCacheAffinityPenalty(c provider.Candidate) float64 {
	if c.RecentCacheRate == nil || c.RecentCacheSamples < 10 {
		return 0
	}
	rate := *c.RecentCacheRate
	if rate <= 0 {
		return 1.0
	}
	if rate >= 1.0 {
		return 0
	}
	return 1.0 - rate
}

// calculateIQPenalty turns the model's standard IQ (AA Intelligence Index,
// 0-100 — the same reference table as autoroute's RT-1 gate) into a 0..1
// penalty for calculateLoadScore (M2 RT-2): higher IQ → lower penalty.
//
// Unknown-value semantics: an unknown IQ is NEUTRAL 0.5 (fail-open, matching
// RT-1's gate semantics) — an unknown model is neither rewarded nor punished,
// so a stale reference table cannot empty/bias the pool. Resolution order:
// StandardizedName first, then RawModel.
func calculateIQPenalty(c provider.Candidate) float64 {
	name := c.StandardizedName
	if name == "" {
		name = c.RawModel
	}
	iq, found, _ := modeliqdata.LookupStandardIQ(name)
	if !found {
		return 0.5
	}
	if iq < 0 {
		iq = 0
	}
	if iq > 100 {
		iq = 100
	}
	return 1.0 - iq/100.0
}

// capacityPenaltyForWeight turns a candidate's capacity weight (the credential's
// concurrency capacity, see provider.applyCapacityWeightedLB) into a 0..1
// penalty for calculateLoadScore. The default/unknown weight (100) and any
// larger weight map to 0 (no penalty); sub-default weights rise linearly to 1.
// Unknown/zero weights are treated as the default so they are never penalized.
const defaultCapacityWeight = 100

func capacityPenaltyForWeight(weight int) float64 {
	if weight <= 0 {
		weight = defaultCapacityWeight
	}
	if weight >= defaultCapacityWeight {
		return 0
	}
	return 1.0 - float64(weight)/float64(defaultCapacityWeight)
}

// calculateConcurrencyScore 计算全局并发压力分数
// 返回 0.0-1.0，值越大表示压力越大
//
// 2026-09-09 P0 修复：dispatch 路径走 AcquireAllNoCredLayer 绕过了 Limiter
// 的 credential 信号量，所以 r.Limiter.Credential().Used() 在生产环境恒为
// 0，导致 P2C 永远靠 weight tie-break 分摊，而不是按实时并发分摊。
// 优先读 Router.LiveLoad（dispatch 真正 Acquire 的 PeakCollector）；
// 仅在 LiveLoad 不可用或返回 0 时回退到 Limiter 的语义。
func calculateConcurrencyScore(c provider.Candidate, r *Router, ctx context.Context) float64 {
	if r == nil {
		return 0.5
	}
	capacity := concurrencyCapacity(c, r)
	if capacity <= 0 {
		return 0.5
	}

	used := liveInFlight(c, r)
	if used <= 0 && r.Limiter != nil {
		// Fallback: limiter may carry stale-but-non-zero signal in legacy
		// deployments where dispatch_v2 is off and dispatch uses AcquireAll.
		used = int64(r.Limiter.Credential(c.ProviderID, c.CredentialID).Used())
	}
	pressure := float64(used) / float64(capacity)
	if pressure > 1.0 {
		pressure = 1.0
	}
	return pressure
}

// calculateIdentityScore 计算单 identity 压力分数
//
// 同样的修复：优先读 LiveLoad，再回退 Limiter；同一份实时信号被两个
// scoring 维度共用，避免 weight tie-break 替代真正的并发分摊。
func calculateIdentityScore(c provider.Candidate, r *Router) float64 {
	if r == nil {
		return 0.5
	}

	capacity := concurrencyCapacity(c, r)
	if capacity <= 0 {
		return 0.5
	}

	used := liveInFlight(c, r)
	if used <= 0 && r.Limiter != nil {
		used = int64(r.Limiter.Credential(c.ProviderID, c.CredentialID).Used())
	}
	pressure := float64(used) / float64(capacity)
	if pressure > 1.0 {
		pressure = 1.0
	}
	return pressure
}

// concurrencyCapacity returns the per-credential capacity for scoring.
//
// Two valid source paths exist, depending on which dispatch path is wired:
//
//  1. dispatch_v2 (LiveLoad wired): PeakCollector is the source of truth
//     for in-flight counts; the Limiter's credential semaphore is bypassed
//     (AcquireAllNoCredLayer) and its seeded capacity is just the global
//     default (DefaultCredentialLimit = 50). We MUST use the per-credential
//     ConcurrencyLimit from the candidate snapshot (sourced from the DB),
//     otherwise every credential looks underused and the saturation
//     penalty never fires.
//
//  2. Legacy dispatch (LiveLoad nil): Limiter is the source of truth
//     for both count and capacity (AcquireAll acquires the credential
//     semaphore). The Limiter may have been hot-updated via
//     SetCredentialCapacity, so its Capacity() reflects the live
//     effective limit and is preferred over the DB snapshot.
//
// The signal that distinguishes the two is Router.LiveLoad. We do NOT
// prefer Limiter when LiveLoad is wired because its capacity would be
// the global default rather than the per-credential limit.
func concurrencyCapacity(c provider.Candidate, r *Router) int {
	if r.LiveLoad != nil {
		// dispatch_v2 path: take capacity from the candidate snapshot
		// (sourced from credentials.concurrency_limit in the DB).
		if c.ConcurrencyLimit != nil && *c.ConcurrencyLimit > 0 {
			return *c.ConcurrencyLimit
		}
		return 0
	}
	// Legacy path: Limiter is authoritative.
	if r.Limiter != nil {
		if cap := r.Limiter.Credential(c.ProviderID, c.CredentialID).Capacity(); cap > 0 {
			return cap
		}
	}
	if c.ConcurrencyLimit != nil && *c.ConcurrencyLimit > 0 {
		return *c.ConcurrencyLimit
	}
	return 0
}

// liveInFlight returns the live in-flight count for this credential-model
// pair from Router.LiveLoad. Returns 0 when the provider is nil (which is
// the signal for "fall back to Limiter").
func liveInFlight(c provider.Candidate, r *Router) int64 {
	if r.LiveLoad == nil {
		return 0
	}
	return r.LiveLoad.GetLiveConcurrent(int64(c.CredentialID), c.RawModel)
}

// calculateLatencyScore 计算延迟分数
// 使用饱和曲线：快速增长后趋于平缓
// 2026-07-20 P2-#5: concurrency-aware latency score (docs/design/2026-07-20-latency-aware-routing.md §2.1)
// idle slope × queue-amplification
func calculateLatencyScore(c provider.Candidate, r *Router) float64 {
	pressure := candidatePressure(c, r) // 复用 headroom 计算
	p95 := c.P95LatencyMs
	if p95 < 100 {
		return 0.0
	}
	// queue-amplification: pressure 超过 knee (0.6) 越多, p95 被放大
	// alpha=1.2, beta=1.8, knee=0.6 (env LLM_GATEWAY_PRESSURE_* 可改)
	alpha := envFloat("LLM_GATEWAY_PRESSURE_ALPHA", 1.2)
	beta := envFloat("LLM_GATEWAY_PRESSURE_BETA", 1.8)
	knee := envFloat("LLM_GATEWAY_PRESSURE_KNEE", 0.6)
	amp := 1.0
	if pressure > knee {
		delta := pressure - knee
		amp = 1.0 + alpha*mathPow(delta, beta)
	}
	observed := float64(p95) * amp
	// piecewise table (在 amplified observed 上)
	switch {
	case observed < 800:
		return 1.00
	case observed < 1500:
		return lerp(observed, 800, 1500, 1.00, 0.85)
	case observed < 3000:
		return lerp(observed, 1500, 3000, 0.85, 0.65)
	case observed < 10000:
		return lerp(observed, 3000, 10000, 0.65, 0.30)
	case observed < 30000:
		return lerp(observed, 10000, 30000, 0.30, 0.05)
	default:
		return 0.0 // hard block (> block threshold 默认 30s)
	}
}

// mathPow 包装 math.Pow, 处理 x<=0 边界
func mathPow(x, y float64) float64 {
	if x <= 0 {
		return 0
	}
	return math.Pow(x, y)
}

// lerp 线性插值
func lerp(x, x0, x1, y0, y1 float64) float64 {
	if x1 == x0 {
		return y0
	}
	return y0 + (y1-y0)*(x-x0)/(x1-x0)
}

// envFloat 从 env 读 float 配 fallback
func envFloat(key string, fallback float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return f
}

// candidatePressure 计算 candidate 当前的并发压力
// (在 0-1.5 范围: 1.0+ 表示超载)
//
// 2026-09-09 P0 修复：和 calculateConcurrencyScore 一样，优先读
// Router.LiveLoad（dispatch 真正 Acquire 的 PeakCollector），再回退
// 到 Limiter、ConcurrencyLimit、ActiveSessions 三级 fallback。
// 之前 dispatch_v2 路径下恒返回 0 / 0.5（取决于 Limiter 与 ConcurrencyLimit
// 是否存在），让 calculateHeadroom / calculateLatencyScore 完全失去信号。
func candidatePressure(c provider.Candidate, r *Router) float64 {
	if r == nil {
		return 0.5
	}
	capacity := concurrencyCapacity(c, r)
	if capacity > 0 {
		used := liveInFlight(c, r)
		if used <= 0 && r.Limiter != nil {
			// Legacy dispatch (AcquireAll) carries non-zero here.
			used = int64(r.Limiter.Credential(c.ProviderID, c.CredentialID).Used())
		}
		if used > 0 {
			p := float64(used) / float64(capacity)
			if p > 1.0 {
				p = 1.0
			}
			return p
		}
		return 0.5 // 有限流但实时 in-flight=0: 中性
	}
	// 无 capacity 线索（既没有 ConcurrencyLimit 也没有 Limiter）: 中性
	return 0.5
}

// calculateHeadroom bonus (P2-#5 §3.1): 奖励并发富裕的 candidate
func calculateHeadroom(c provider.Candidate, r *Router) float64 {
	gamma := envFloat("LLM_GATEWAY_HEADROOM_GAMMA", 1.0)
	pressure := candidatePressure(c, r)
	if pressure > 1.0 {
		return 0.0
	}
	return mathPow(1.0-pressure, gamma)
}

// calculateQualityScore 计算质量分数（基于成功率）
func calculateQualityScore(c provider.Candidate) float64 {
	quality := c.SuccessRate

	// 优先使用最近成功率
	if c.RecentSuccessRate != nil && c.RecentSamples >= 10 {
		quality = *c.RecentSuccessRate
	}

	// 质量低 → 分数高（惩罚）
	// 95% → 0.05, 80% → 0.20, 50% → 0.50
	return 1.0 - quality
}

// stickySessionPenalty 把"该节点 5 分钟滑窗内的 sticky 会话数"按其并发
// 容量归一成 0..1 惩罚（2026-09-19 sticky-session load balancing）。
// 会话数达到容量 → 1.0；无会话/无信号 → 0。容量未知时用保守默认值
// （env LLM_GATEWAY_STICKYLOAD_DEFAULT_CAPACITY，默认 8），避免无
// concurrency_limit 的凭据被误判为无限容量。
//
// R48 §4 B 方案：优先从 r.StickyLoad 的批量快照（planCandidates 一次性
// 调用 Snapshot(ids)）读，回退到单次 Info()。快照路径每候选 0 次写锁。
func stickySessionPenalty(c provider.Candidate, r *Router, stickySnapshot map[int]StickyLoadInfo) float64 {
	var info StickyLoadInfo
	if stickySnapshot != nil {
		info = stickySnapshot[c.CredentialID]
	} else if r != nil && r.StickyLoad != nil {
		info = r.StickyLoad.Info(c.CredentialID)
	}
	if info.Sessions <= 0 {
		return 0
	}
	capacity := stickySessionCapacity(c, r)
	ratio := float64(info.Sessions) / float64(capacity)
	if ratio > 1.0 {
		ratio = 1.0
	}
	return ratio
}

func stickySessionCapacity(c provider.Candidate, r *Router) int {
	if cap := concurrencyCapacity(c, r); cap > 0 {
		return cap
	}
	return stickyLoadEnvInt("LLM_GATEWAY_STICKYLOAD_DEFAULT_CAPACITY", 8)
}

// recentRequestPenalty 以"节点最近一次请求时间"做突发平滑（2026-09-19）：
// 距今 < 地平线（默认 30s，env LLM_GATEWAY_ROUTING_RECENCY_HORIZON_SECONDS）
// 线性衰减 1→0；无信号（从未活跃）= 0（空闲节点最优先）。
//
// R48 §4 B 方案：与 stickySessionPenalty 同——优先读 stickySnapshot，
// 缺则回退 Info()。env LLM_GATEWAY_ROUTING_RECENCY_HORIZON_SECONDS 仍走 env
// （不在 EnvWeights 里，因为 horizon 允许运营动态调整；weight 是不变的）。
func recentRequestPenalty(c provider.Candidate, r *Router, stickySnapshot map[int]StickyLoadInfo) float64 {
	var info StickyLoadInfo
	if stickySnapshot != nil {
		info = stickySnapshot[c.CredentialID]
	} else if r != nil && r.StickyLoad != nil {
		info = r.StickyLoad.Info(c.CredentialID)
	}
	if info.LastActivityMs <= 0 {
		return 0
	}
	ageMs := time.Now().UnixMilli() - info.LastActivityMs
	if ageMs <= 0 {
		return 1.0
	}
	horizonMs := envFloat("LLM_GATEWAY_ROUTING_RECENCY_HORIZON_SECONDS", 30) * 1000
	if horizonMs <= 0 {
		return 0
	}
	if ageMs >= int64(horizonMs) {
		return 0
	}
	return 1.0 - float64(ageMs)/horizonMs
}

// normalizedBalanceForCandidate 把具有 1017 余额元数据的候选归一成可比视图。
// ok=false 表示无新元数据（走 legacy 公式）。水位线仍尊重既有 env
// LLM_GATEWAY_ROUTING_BALANCE_WATERMARK（默认 $5）；<=0 视为关闭余额惩罚。
func normalizedBalanceForCandidate(c provider.Candidate) (balancenorm.Normalized, bool) {
	// ★ 2026-12-21（12h 审计轮 · F9）：门控用 HasBalanceSemantics ——
	// ★ 24h 花费统计**不**再触发新公式（否则存量凭据的「耗尽判定」与
	// ★ 「round-1 免费豁免」两条既有契约会被改写）。
	if !c.HasBalanceSemantics() {
		return balancenorm.Normalized{}, false
	}
	watermark := envFloat("LLM_GATEWAY_ROUTING_BALANCE_WATERMARK", 5)
	if watermark <= 0 {
		return balancenorm.Normalized{}, false
	}
	opts := balancenorm.DefaultOptions(time.Now())
	opts.WatermarkUSD = watermark
	return balancenorm.Normalize(c.BalanceSnapshot(), opts), true
}

// candidateBalanceExhausted 报告候选归一化后的可比余额是否耗尽。
// 无新元数据（legacy）的候选返回 false——它们的耗尽仍由旧惩罚（0 余额=1）
// 表达，不改变旧分层语义。
func candidateBalanceExhausted(c provider.Candidate) bool {
	n, ok := normalizedBalanceForCandidate(c)
	return ok && n.Exhausted
}

// balancePenaltyForCandidate 把凭据余额归一成路由惩罚（越小越优先）。
//
// 2026-12-21（余额归一化路由）：
//   - 有 1017 元数据（限时余额/到期/计划名义价值/消耗类型/fast|deferred）
//     ⇒ 走 balancenorm.Normalize（monetary/plan 两种归一 + 紧迫度 + 消耗类型），
//     结果域 [-0.25, 1]；
//   - 无新元数据 ⇒ 与旧实现逐字节一致：仅 Round 2 按量计费、低于水位线
//     线性加重（1 - bal/watermark），≤0 → 1.0；订阅/免费/计划 round 1 → 0；
//     余额未知（nil）fail-open → 0。
func balancePenaltyForCandidate(c provider.Candidate) float64 {
	// ★ 2026-12-21（12h 审计轮 · F9）：门控用 HasBalanceSemantics（理由同上）。
	if c.HasBalanceSemantics() {
		n, ok := normalizedBalanceForCandidate(c)
		if !ok {
			return 0
		}
		return n.Penalty
	}
	if c.BalanceUSD == nil {
		return 0
	}
	if provider.BillingRound(c.BillingMode) != 2 {
		return 0
	}
	bal := *c.BalanceUSD
	// R46 F8③: NaN 余额穿透比较会使惩罚变 NaN（同 planQuota 护栏）。
	if math.IsNaN(bal) {
		return 0
	}
	if bal <= 0 {
		return 1.0
	}
	watermark := envFloat("LLM_GATEWAY_ROUTING_BALANCE_WATERMARK", 5)
	if watermark <= 0 || bal >= watermark {
		return 0
	}
	return 1.0 - bal/watermark
}

// planQuotaPenaltyForCandidate 把周期性计划凭据的窗口用量
// （credentials.plan_quota_used_percent，0..100，探测数据）归一成 0..1 惩罚
// （2026-09-19 成本感知选路）。仅对 billing round 1（token_plan/code_plan/
// agent_plan/monthly）生效：free 池有自己的 quota tracker，PAYG 按量计费
// 没有窗口额度概念，二者均不适用。nil（无探测数据）fail-open → 0，不惩罚。
// 方向：用量越高惩罚越高 → 路由偏好剩余额度多的计划凭据，配合 Round 1
// 优先的整体结构实现"计划额度尽量用完不浪费，同时不把单一 5h/周窗打爆"。
func planQuotaPenaltyForCandidate(c provider.Candidate) float64 {
	if c.PlanQuotaUsedPercent == nil {
		return 0
	}
	if c.BillingMode == "" || c.BillingMode == "free" {
		return 0
	}
	if provider.BillingRound(c.BillingMode) != 1 {
		return 0
	}
	p := *c.PlanQuotaUsedPercent / 100.0
	// R46 F8③: PG float8 允许存 'NaN'，NaN 与任何比较均 false 会直接穿透
	// 下面的夹紧使 composite 变 NaN（P2C 比较恒 false、tie-break 退化）。
	if math.IsNaN(p) {
		return 0
	}
	if p < 0 {
		return 0
	}
	if p > 1.0 {
		return 1.0
	}
	return p
}

// clampEnvWeight 把 env 权重中的负值归 0（R46 F8④）。
func clampEnvWeight(w float64) float64 {
	if w < 0 {
		return 0
	}
	return w
}

// recoveryRampWindowSeconds 返回恢复期渐进回流量窗口（秒，env
// LLM_GATEWAY_ROUTING_RECOVERY_RAMP_SECONDS，默认 300）。现场 env 读而非
// EnvWeights 预解析——与 recency horizon 同理由：窗口是运营可动态调整的
// 量，权重才是启动常量。≤0 视为整个 recovery 维度关闭。
func recoveryRampWindowSeconds() float64 {
	return envFloat("LLM_GATEWAY_ROUTING_RECOVERY_RAMP_SECONDS", 300)
}

// candidateRecoveredAtUnix 返回候选的「恢复被验证」时刻（unix seconds，
// 0 = 无证据）。两路信号取**较晚**的一路：候选的总体恢复风险由最晚恢复
// 的那个状态面决定（breaker 凭据级恢复于 5min 前、NodeState (凭据,模型)
// 级恢复于 1min 前 ⇒ 以 1min 前为准）。
func candidateRecoveredAtUnix(c provider.Candidate, r *Router) int64 {
	var latest int64
	if c.RoutedNodeState != nil && c.RoutedNodeState.RecoveredAt > latest {
		latest = c.RoutedNodeState.RecoveredAt
	}
	if r != nil && r.CircuitRecovery != nil {
		// ★ P0-a (2026-11-19 审计轮): model 分量与准入一致（offer 身份），
		// 否则读到的不是准入所查的那把 breaker 的恢复时刻。
		if at := r.CircuitRecovery.RecoveredAt(c.ProviderID, c.CredentialID, circuitScopeModel(c)); !at.IsZero() {
			if sec := at.Unix(); sec > latest {
				latest = sec
			}
		}
	}
	return latest
}

// recoveryPenaltyForCandidate 把「距恢复被验证的时长」归一成 0..1 惩罚
// （P0-A）：恢复瞬间 = 1.0，ramp 窗口边界线性衰减到 0，窗口外 = 0。
// 形状同 recencyPenalty（线性衰减），区别只在与地平线的语义：recency 的
// 地平线是"最近一次请求"，recovery 的是"最近一次恢复"。无恢复证据 = 0
// （常规候选不受影响）。时钟回拨导致 age<0 时按 1.0 保守处理（刚恢复）。
//
// 顺序（批判审计轮修正）：**信号前置、env 后读**——绝大多数候选无恢复
// 证据，先查信号即可 0 分配返回；仅对真正处于恢复期的候选才读一次
// RAMP_SECONDS env（与 recentRequestPenalty 的 horizon 现场读同模式）。
func recoveryPenaltyForCandidate(c provider.Candidate, r *Router) float64 {
	recoveredAt := candidateRecoveredAtUnix(c, r)
	if recoveredAt <= 0 {
		return 0
	}
	window := recoveryRampWindowSeconds()
	if window <= 0 {
		return 0
	}
	age := float64(time.Now().Unix() - recoveredAt)
	if age < 0 {
		return 1.0
	}
	if age >= window {
		return 0
	}
	return 1.0 - age/window
}

// recoveryRampFactor 是首跳抽签份额的 ramp 因子（P0-A）：恢复瞬间 0.2，
// 窗口边界线性升到 1.0，窗口外/无证据 = 1.0（份额不受影响）。与评分惩罚
// recoveryPenaltyForCandidate 是同一窗口的两个消费面——评分把恢复节点
// 在 P2C 里排后（failover 顺序），份额把恢复节点的新会话首跳流量压到
// 20% 起步（slow-start 本体）。floor 由调用方的 max(1, …) 兜底叠加。
func recoveryRampFactor(c provider.Candidate, r *Router) float64 {
	recoveredAt := candidateRecoveredAtUnix(c, r)
	if recoveredAt <= 0 {
		return 1.0
	}
	window := recoveryRampWindowSeconds()
	if window <= 0 {
		return 1.0
	}
	age := float64(time.Now().Unix() - recoveredAt)
	if age < 0 {
		return 0.2
	}
	if age >= window {
		return 1.0
	}
	return 0.2 + 0.8*(age/window)
}

// firstHopLotteryWeights 把三新惩罚+计划额度惩罚折算成首跳加权轮询
// （promoteWeightedCandidateWithWeights）的有效权重（2026-09-19，计划额度
// 维度为 2026-09-19 成本感知轮新增）。
//
// 背景：planByTier 的首跳由纯 Weight 加权轮询决定，calculateLoadScore 的
// 惩罚只影响 failover 顺序——新会话的节点选择恰恰发生在首跳，因此惩罚必须
// 折进抽签份额。折算公式：
//
//	p   = Σ(wi·penalty_i) / Σwi            （各惩罚按评分权重归一）
//	w'  = max(1, int(Weight · (1 − 0.9·p)))（int 截断非 round——R46 F8②
//	      注释与实现对齐；测试钉的是整值，无实际偏差案例）
//
// 满载惩罚 p=1 时份额缩到 0.1（floor 防全饿死——重载节点的硬隔离始终由
// 冷却/熔断过滤负责，抽签只做倾斜）。sticky/recency 仅在 Router.StickyLoad
// 接线后参与；balance/plan_quota 只依赖 candidate 字段，无 StickyLoad 也生效。
// 四个权重 env 全为 0、或所有候选折算后不变时返回 nil，调用方走纯 Weight
// 原路径。
func firstHopLotteryWeights(cands []provider.Candidate, r *Router) []int {
	if len(cands) == 0 {
		return nil
	}
	wSticky := envFloat("LLM_GATEWAY_ROUTING_W_STICKY", 0.15)
	wRecency := envFloat("LLM_GATEWAY_ROUTING_W_RECENCY", 0.05)
	wBalance := envFloat("LLM_GATEWAY_ROUTING_W_BALANCE", 0.05)
	wPlanQuota := envFloat("LLM_GATEWAY_ROUTING_W_PLANQUOTA", 0.10)
	// ★ 2026-11-09（上游桶加权均衡轮）：限流压力惩罚权重。背景＝211 实测
	//   kimi-k3/glm-5.2/5.3 各有 15-19 个上游桶且全部 weight=100、rpm 未配
	//   ⇒ 首跳抽签等权，紧 RPM 桶拿到与无限桶相同的首跳份额，429 闪断成
	//   主形状（RecentSuccessRate 0.5-0.9）；既有 loadScore 惩罚只影响
	//   failover 顺序，救不了首跳。惩罚 = 1 − 质量信号（RecentSuccessRate
	//   last-50 优先，冷启回退 SuccessRate），进 p 折算 ⇒ 闪断桶份额缩、
	//   健康兄弟桶份额相对放大——「先倾斜、后冷却」（硬隔离仍由冷却/熔断
	//   负责）。置 0 ⇒ 与加前逐字节一致（OffIsByteIdentical 族）。
	wRate := envFloat("LLM_GATEWAY_ROUTING_W_RATE_PRESSURE", 0.20)
	// P0-A：recovery 在 lottery 侧不进 p 折算——它有自己的独立机制
	//（recoveryRampFactor 直接乘份额，见下）。读 wRecovery 只用于
	// 「整体关闭」判定：W_RECOVERY=0 或 RAMP_SECONDS=0 任一置 0，
	// scoring 惩罚与份额因子同时归零，全链路与现状逐字节一致。
	wRecovery := envFloat("LLM_GATEWAY_ROUTING_W_RECOVERY", 0.10)
	// R46 F8④: 负权重按 0 处理——负值会缩小 sum、放大他人相对份额甚至
	// 产生负折算权重（份额 > 原 Weight 的反向倾斜）。
	wSticky, wRecency, wBalance, wPlanQuota, wRate, wRecovery =
		clampEnvWeight(wSticky), clampEnvWeight(wRecency), clampEnvWeight(wBalance), clampEnvWeight(wPlanQuota), clampEnvWeight(wRate), clampEnvWeight(wRecovery)
	recoveryOff := wRecovery <= 0 || recoveryRampWindowSeconds() <= 0
	stickyWired := r != nil && r.StickyLoad != nil
	sum := wBalance + wPlanQuota + wRate
	if stickyWired {
		sum += wSticky + wRecency
	}
	if sum <= 0 && recoveryOff && cands[0].DynamicPriority == nil {
		return nil
	}

	// ★ 2026-11-09：容量份额因子（config 输入）。rpm_limit 已是受强制的
	//   准入限流（migration 407，limiter 消费）；这里让「配置容量」同时
	//   供数首跳份额：份额 ×= clamp(rpm / 队列最大 rpm, floor 0.1, 1)。
	//   队列无任何 rpm 信号 ⇒ 全 1（逐字节不变）；有信号 ⇒ 30rpm 桶相对
	//   300rpm 桶拿 ~1:10 首跳份额（floor 防饿死，硬隔离仍归冷却）。
	//   LLM_GATEWAY_ROUTING_CAPACITY_SHARE=0 关闭（全 1）。
	capacity := capacityShareFactors(cands)

	adjusted := make([]int, len(cands))
	changed := false
	for i, c := range cands {
		if c.Weight <= 0 {
			// 零/未知权重候选在原实现中本就不参与抽签，保持为零。
			adjusted[i] = c.Weight
			continue
		}
		var weighted float64
		if stickyWired {
			// firstHopLotteryWeights 不在 R48 §4 B 的快路径范围（仅 planByTier
			// 改造），保持 nil → Info() 回退语义；如未来需优化可加 StrategyInput
			// 参数传递 stickySnapshot。
			weighted += stickySessionPenalty(c, r, nil)*wSticky +
				recentRequestPenalty(c, r, nil)*wRecency
		}
		weighted += balancePenaltyForCandidate(c)*wBalance +
			planQuotaPenaltyForCandidate(c)*wPlanQuota +
			ratePressurePenaltyForCandidate(c)*wRate
		// sum<=0（四折算权重全关但 recovery 开着）：p=0 不折算，
		// 份额只由 ramp 因子决定——置零权重的语义是「不折算」，不是
		//「最大折算」。
		p := 0.0
		if sum > 0 {
			p = weighted / sum
			if p > 1.0 {
				p = 1.0
			}
			// 2026-12-21：负惩罚（限时余额/快速消耗）下限为 balancenorm.MinPenalty
			// ⇒ 首跳份额最高约 1.225×Weight，避免异常值无限放大。
			if p < balancenorm.MinPenalty {
				p = balancenorm.MinPenalty
			}
		}
		// P0-A：恢复期 ramp 因子直接乘份额（不进 p 折算）——「恢复的节点
		// 慢慢接客」做在份额层：刚恢复 0.2，ramp 窗口边界线性升到 1.0。
		// 与 p 折算叠加后满载恢复节点的份额下限仍是 max(1, W×0.1×0.2)。
		rampFactor := 1.0
		if !recoveryOff {
			rampFactor = recoveryRampFactor(c, r)
		}
		// ★ 2026-11-09：容量份额因子同在份额层直接乘（与 ramp 同层）——
		//   它是「该桶能接多少」的容量事实，不是健康惩罚。
		priorityFactor := 1.0
		if c.DynamicPriority != nil {
			priorityFactor -= 0.9 * *c.DynamicPriority
		}
		w := int(float64(c.Weight) * (1.0 - 0.9*p) * rampFactor * capacity[i] * priorityFactor)
		if w < 1 {
			w = 1
		}
		adjusted[i] = w
		if w != c.Weight {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return adjusted
}

// ratePressurePenaltyForCandidate 把候选的**活体**质量信号折成 0..1 限流压力
// 惩罚（2026-11-09 上游桶加权均衡轮）。只认 RecentSuccessRate
// （recent_success_rate() 的 last-50 业务行活体率，samples≥10 才可信）；
// **不回退**静态 SuccessRate——索引窗口统计是慢信号，会让无活体数据的
// 冷启候选也被倾斜（且把等压队列的精确配比截断破坏，见
// TestPlanCandidatesHonorsConfiguredWeights）。无活体信号 ⇒ 0（中性，
// fail-open）。惩罚 = 1 − 率：429 闪断桶（0.5-0.9）得 0.1-0.5 惩罚。
// NaN/越界防御与 balance/planQuota 同款。
func ratePressurePenaltyForCandidate(c provider.Candidate) float64 {
	if c.RecentSuccessRate == nil || c.RecentSamples < 10 {
		return 0
	}
	quality := *c.RecentSuccessRate
	if math.IsNaN(quality) || quality < 0 || quality > 1 {
		return 0
	}
	return 1.0 - quality
}

// capacityShareFactors 返回每个候选的首跳容量份额因子（0.1..1，2026-11-09
// 上游桶加权均衡轮）。因子 = clamp(rpm_limit / 队列最大 rpm_limit, 0.1, 1)；
// 无 rpm 信号的候选因子 1（不因未配置而受罚），队列内无任何 rpm 信号 ⇒ 全 1
// （与加前逐字节一致）。LLM_GATEWAY_ROUTING_CAPACITY_SHARE=0 ⇒ 关闭。
// 语义与 dispatch limiter 的 rpm 令牌桶互补：那边管「这一分钟放不放行」，
// 这里管「多桶共存时首跳份额按容量分摊」——等权（weight=100）+差异 RPM
// 的现实形状（211 实测 15-19 桶全等权）此前会平均泼向紧桶。
func capacityShareFactors(cands []provider.Candidate) []float64 {
	factors := make([]float64, len(cands))
	for i := range factors {
		factors[i] = 1.0
	}
	if envFloat("LLM_GATEWAY_ROUTING_CAPACITY_SHARE", 1) <= 0 {
		return factors
	}
	maxRPM := 0
	for _, c := range cands {
		if c.RPMLimit != nil && *c.RPMLimit > maxRPM {
			maxRPM = *c.RPMLimit
		}
	}
	if maxRPM <= 0 {
		return factors
	}
	for i, c := range cands {
		if c.RPMLimit == nil || *c.RPMLimit <= 0 {
			continue // 未配置容量的桶不折减（中性），硬上限仍由 limiter 管
		}
		f := float64(*c.RPMLimit) / float64(maxRPM)
		if f < 0.1 {
			f = 0.1
		}
		if f > 1 {
			f = 1
		}
		factors[i] = f
	}
	return factors
}
