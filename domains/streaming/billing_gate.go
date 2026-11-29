package streaming

// 数据面 billing 引擎闸（2026-11-29 P0 任务 3 接线包，handoff
// 「分层计费系统工作交接文档」任务 3 的判定体落地）。
//
// 范式 = tiered_balance_precheck 四面接线纪律（gate-with-call-site）：
//   - 判定体在本文件（applyBillingEngineGate），三面入口真实调用，
//     TestBillingEngineGateHasCallSites 源码锚钉住（team_budget_gate 教训：
//     写了判定体但零调用点 ⇒ 门静默失效）；
//   - fail-open 纪律：租户无 billing_configs 行（ErrNoRows = 租户未接入
//     分层计费 = 不限制）与加载失败一律放行——分层计费是**增量**能力，
//     不能让它的故障挡住存量流量；
//   - 引擎分派按 billing_configs.billing_mode：
//       pay_as_you_go  → Calculate 纯算账（A-2：计算零副作用）；
//       token_plan     → Calculate 算账 + quotaManager.RecordUsage 记配额；
//       booster_pack   → Calculate 预演（不改库存）；真实扣减收敛到
//                        SettleConsumption（完成侧，本轮数据面接线只做
//                        预演 + 库存侦察，扣减在请求完成计费链里）；
//     未知模式 → 放行 + Warn（配置错误不该变成请求故障）；
//   - 豁免口径与 tiered 闸同源：platform billing 豁免（tenantBillingExempt）
//     + settings.BillingDataPlaneEnabled 热更开关。
//
// 与 maas credits 预检的关系：两条独立链——maas 链（钱包余额，既有）
// 先跑；billing 引擎闸（分层计费栈）后跑。租户通常只接入其中一条
//（billing_configs 有行 = 分层计费租户），空表租户两条链都放行。

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/maas/billing"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// billingEngineGate 分层计费栈的数据面消费口（判定体依赖的最小接口）。
// main.go 用 billing.SetupStack 的产物适配：Loader 查配置、Factory 分派引擎、
// PackManager/QuotaManager 支撑按配置建引擎。nil 任何成员 = 本闸完全惰性
//（接线前行为）。
type billingEngineGate interface {
	// LoadConfigForTenant 按租户加载计费配置；无配置行返回 (nil, nil)。
	LoadConfigForTenant(ctx context.Context, tenantID string) (*billing.BillingConfig, error)
	// EngineForMode 取该模式的已注册引擎；未注册返回 error。
	// （工厂实例是模式级默认；booster_pack/token_plan 的配置级引擎经
	// BuildEngineForConfig 按租户 EngineConfig 重建。）
	EngineForMode(mode billing.BillingMode) (billing.BillingEngine, error)
	// BuildEngineForConfig 按租户配置构造模式专属引擎（FromConfig* 链；
	// nil PackManager 的形态返回 error，调用方 fail-open）。
	BuildEngineForConfig(config *billing.BillingConfig) (billing.BillingEngine, error)
	// RecordQuotaUsage 记套餐配额使用（quotaManager nil 时实现为 no-op）。
	RecordQuotaUsage(ctx context.Context, tenantID string, credits int64) error
}

// BillingStackGate billing.Stack → billingEngineGate 适配器（main.go 装配用）。
type BillingStackGate struct {
	Loader  *billing.DatabaseConfigLoader
	Factory *billing.BillingEngineFactory
	Packs   billing.PackManager
	Quota   billing.QuotaManager
}

func (g *BillingStackGate) LoadConfigForTenant(ctx context.Context, tenantID string) (*billing.BillingConfig, error) {
	return g.Loader.LoadByTenantID(ctx, tenantID)
}

func (g *BillingStackGate) EngineForMode(mode billing.BillingMode) (billing.BillingEngine, error) {
	return g.Factory.Get(mode)
}

// BuildEngineForConfig 按租户 EngineConfig 构造模式专属引擎。
//
// ★ 为什么不走工厂实例：工厂注册的是各模式的基础引擎（SetupStack 里
// booster_pack 固定 fallback_mode=pay_as_you_go），租户 EngineConfig 里的
// fallback_mode=stop 等合同字段只有 FromConfig* 链才消费——真库判据
// TestBillingGateRealDB_StopExhausted_Blocks 抓出的第一版接线缺口。
func (g *BillingStackGate) BuildEngineForConfig(config *billing.BillingConfig) (billing.BillingEngine, error) {
	switch config.BillingMode {
	case billing.ModeBoosterPack:
		return billing.FromConfigBoosterPack(config, g.Packs)
	case billing.ModeTokenPlan:
		return billing.FromConfigTokenPlan(config, g.Quota)
	default:
		// PAYG 与未知模式走工厂实例（PAYG 无配置级引擎差异）。
		return g.Factory.Get(config.BillingMode)
	}
}

func (g *BillingStackGate) RecordQuotaUsage(ctx context.Context, tenantID string, credits int64) error {
	if g.Quota == nil || credits <= 0 {
		return nil
	}
	return g.Quota.RecordUsage(ctx, tenantID, credits)
}

// SetBillingEngineGate 注入数据面 billing 引擎闸（main.go 装配点）。
// nil 完全惰性。
func (h *ChatHandler) SetBillingEngineGate(gate billingEngineGate) {
	h.billingGate = gate
	slog.Info("billing engine gate wired", "configured", gate != nil)
}

// billingGateVerdict 引擎闸判定结果。
type billingGateVerdict struct {
	// Block=true ⇒ 402 拒绝（仅 booster_pack fallback_mode=stop 且库存不足）。
	Block bool
	// Reason 拒绝原因（Block=true 时给客户端信封）。
	Reason string
	// Mode 实际分派到的模式（放行路径用于日志与观测）。
	Mode billing.BillingMode
}

// applyBillingEngineGate 数据面 billing 引擎闸判定体。
//
// 返回 verdict：Block=true 时调用方写 402 并终止请求。全放行路径
//（无配置行 / 加载失败 / 未知模式 / PAYG / token_plan / booster_pack 有库存）
// 返回 Block=false。
//
// 纪律：
//   - fail-open：加载失败只 Warn 不阻断（分层计费是增量能力）；
//   - 唯一阻断形态 = booster_pack 的 fallback_mode=stop 且预演剩余 >0
//     （「预付费客户包耗尽后停止服务」是配置明说的合同，其它形态都放行）；
//   - token_plan 的 RecordUsage 在预检阶段不做——配额记账属于完成侧
//     （与 maas credits 的「请求后计费」同口径），预检只读算账。
func (h *ChatHandler) applyBillingEngineGate(ctx context.Context, tenantID string, estimatedCredits int64) billingGateVerdict {
	if h.billingGate == nil || !settings.BillingDataPlaneEnabled() || tenantID == "" {
		return billingGateVerdict{}
	}

	config, err := h.billingGate.LoadConfigForTenant(ctx, tenantID)
	if err != nil {
		// 无配置行（ErrNoRows，含 loader 的 wrap 形态）= 租户未接入分层计费
		//（正常形态，不刷日志）。首版只判 errors.Is(err, pgx.ErrNoRows)——
		// 但 loader 把底层错误 wrap 进 fmt.Errorf 链且没有 %w 包裹原始
		// sentinel（「load from database: no rows in result set」），Is 判不中
		// ⇒ 211 部署后 3 分钟 84 条 Warn（每请求一行）。改文本锚兜底：
		// sentinel 判据 + 「no rows」短语同时命中才算「无配置行」。
		if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows in result set") {
			return billingGateVerdict{}
		}
		// 真加载失败 ≠ 无配置：fail-open（分层计费故障不挡存量流量）。
		slog.Warn("billing engine gate: config load failed, allowing (fail-open)",
			"tenant_id", tenantID, "error", err)
		return billingGateVerdict{}
	}
	if config == nil {
		// 无配置行 = 租户未接入分层计费（正常形态，不刷日志）。
		return billingGateVerdict{}
	}

	engine, err := h.billingGate.BuildEngineForConfig(config)
	if err != nil {
		slog.Warn("billing engine gate: engine build failed, allowing",
			"tenant_id", tenantID, "billing_mode", string(config.BillingMode), "error", err)
		return billingGateVerdict{}
	}

	consumption := &billing.Consumption{
		TenantID:       tenantID,
		PeriodStart:    time.Now(),
		PeriodEnd:      time.Now(),
		CreditsCharged: estimatedCredits,
	}

	result, err := engine.Calculate(ctx, consumption)
	if err != nil {
		// 算账失败（booster_pack stop 模式余额不足也走这里）：
		// stop 模式的「余额不足」是配置明说的阻断合同；其它错误 fail-open。
		if config.BillingMode == billing.ModeBoosterPack && isInsufficientPackBalance(err) {
			slog.Warn("billing engine gate: booster_pack balance exhausted, blocking",
				"tenant_id", tenantID, "estimated_credits", estimatedCredits, "reason", err.Error())
			return billingGateVerdict{Block: true, Reason: err.Error(), Mode: config.BillingMode}
		}
		slog.Warn("billing engine gate: calculate failed, allowing (fail-open)",
			"tenant_id", tenantID, "billing_mode", string(config.BillingMode), "error", err)
		return billingGateVerdict{Mode: config.BillingMode}
	}

	// 放行路径的观测点（Debug 级，生产噪声零增量）。
	slog.Debug("billing engine gate: allowed",
		"tenant_id", tenantID,
		"billing_mode", string(config.BillingMode),
		"estimated_credits", estimatedCredits,
		"total_amount", result.TotalAmount)

	// token_plan：预检阶段只算账不记账——配额记账在完成侧
	//（ObserveBillingConsumption，与请求后实际用量同口径）。
	return billingGateVerdict{Mode: config.BillingMode}
}

// isInsufficientPackBalance 识别 booster_pack stop 模式的余额不足错误。
// 用文本锚而非类型（引擎返回的是 fmt.Errorf 裸错误，锚定稳定的错误短语）。
func isInsufficientPackBalance(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "insufficient pack balance")
}

// ObserveBillingConsumption 完成侧 billing 观察点（请求后计费）。
//
// 三面共用（emitTelemetry 单一收口，与 loopGuard.Observe 同范式）：
//   - token_plan：RecordUsage 记配额（整月度周期键，quota: 前缀）；
//   - booster_pack：SettleConsumption 真实扣减（A-2 唯一扣款入口；
//     幂等键责任在调用方——本调用点每请求恰好一次，emitTelemetry
//     是三面完成路径的单一收口）；
//   - pay_as_you_go：无完成侧动作（纯算账模式，账单走调度器批次）。
//
// best-effort：任何失败只 Warn，不影响请求收尾；panic 防护（deductCreditsAsync
// 同款）——完成路径的 goroutine panic 会崩进程。
func (h *ChatHandler) ObserveBillingConsumption(ctx context.Context, tenantID string, chargedCredits int64) {
	defer func() {
		if r := recover(); r != nil {
			slog.Warn("billing consumption observer panicked", "panic", r)
		}
	}()
	if h.billingGate == nil || !settings.BillingDataPlaneEnabled() || tenantID == "" || chargedCredits <= 0 {
		return
	}

	config, err := h.billingGate.LoadConfigForTenant(ctx, tenantID)
	if err != nil || config == nil {
		return // 无配置/加载失败：完成侧静默跳过（预检侧已留 Warn）
	}

	switch config.BillingMode {
	case billing.ModeTokenPlan:
		if err := h.billingGate.RecordQuotaUsage(ctx, tenantID, chargedCredits); err != nil {
			slog.Warn("billing observer: token_plan quota record failed",
				"tenant_id", tenantID, "credits", chargedCredits, "error", err)
		}
	case billing.ModeBoosterPack:
		engine, err := h.billingGate.BuildEngineForConfig(config)
		if err != nil {
			return
		}
		booster, ok := engine.(*billing.BoosterPackEngine)
		if !ok {
			return
		}
		now := time.Now()
		settleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := booster.SettleConsumption(settleCtx, &billing.Consumption{
			TenantID:       tenantID,
			PeriodStart:    now,
			PeriodEnd:      now,
			CreditsCharged: chargedCredits,
		}); err != nil {
			slog.Warn("billing observer: booster_pack settle failed",
				"tenant_id", tenantID, "credits", chargedCredits, "error", err)
		}
	}
}
