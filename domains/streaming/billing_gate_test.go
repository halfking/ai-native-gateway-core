package streaming

// 数据面 billing 引擎闸判据（2026-11-29 P0 任务 3 接线包）。
//
// 四层判据（gate-with-call-site 纪律）：
//   1. TestApplyBillingEngineGate_*：判定体行为（各模式分派 / fail-open /
//      stop 阻断 / 开关关闸），桩注入，负控可红；
//   2. TestBillingEngineGateHasCallSites：三面入口源码锚（调用点缺失当场红）；
//   3. TestObserveBillingConsumption_*：完成侧记账/扣减行为；
//   4. TestBillingStackGateAdapter_*：main.go 装配适配器（真 loader/factory
//      内存形，SetupStack 同构）。
//
// 真库腿（LLM_GATEWAY_BILLING_TEST_DSN）在 maas/billing 包内
//（setup_smoke_realdb / db_pack_manager_realdb），本文件不重复建库。

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/maas/billing"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─────────────────────────────────────────────────────────────
// 桩：billingEngineGate 的可控行为
// ─────────────────────────────────────────────────────────────

type fakeBillingGate struct {
	config    *billing.BillingConfig
	loadErr   error
	engines   map[billing.BillingMode]billing.BillingEngine
	quotaUsed map[string]int64
	// 窗口面（2026-12-03 套餐窗口轮）：windows nil = 未配置（判定体走
	// 「全部不限」路径）；windowUsage 注入指定窗口的读数；windowReadErr
	// 注入读失败形态；windowRecorded 收集完成侧记账（窗口→credits）。
	windows        *billing.WindowQuotasConfig
	windowUsage    map[billing.WindowKind]int64
	windowReadErr  error
	windowRecorded map[billing.WindowKind]int64
}

func (f *fakeBillingGate) LoadConfigForTenant(ctx context.Context, tenantID string) (*billing.BillingConfig, error) {
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	return f.config, nil
}

func (f *fakeBillingGate) WindowQuotas(ctx context.Context, tenantID string) (*billing.WindowQuotasConfig, error) {
	return f.windows, nil
}

func (f *fakeBillingGate) WindowUsage(ctx context.Context, tenantID string, kind billing.WindowKind, period billing.TimePeriod) (int64, error) {
	if f.windowReadErr != nil {
		return 0, f.windowReadErr
	}
	return f.windowUsage[kind], nil
}

func (f *fakeBillingGate) RecordWindowUsage(ctx context.Context, tenantID string, kind billing.WindowKind, period billing.TimePeriod, credits int64) error {
	if f.windowRecorded == nil {
		f.windowRecorded = map[billing.WindowKind]int64{}
	}
	f.windowRecorded[kind] += credits
	return nil
}

func (f *fakeBillingGate) EngineForMode(mode billing.BillingMode) (billing.BillingEngine, error) {
	e, ok := f.engines[mode]
	if !ok {
		return nil, fmt.Errorf("no engine for %s", mode)
	}
	return e, nil
}

// BuildEngineForConfig 桩形态：直接返回预置引擎（fake 里 config 与 engines
// 同批注入，判定体只验「分派到了哪个引擎」）。nil 引擎 = 未注册形态。
func (f *fakeBillingGate) BuildEngineForConfig(config *billing.BillingConfig) (billing.BillingEngine, error) {
	return f.EngineForMode(config.BillingMode)
}

func (f *fakeBillingGate) RecordQuotaUsage(ctx context.Context, tenantID string, credits int64) error {
	if f.quotaUsed == nil {
		f.quotaUsed = map[string]int64{}
	}
	f.quotaUsed[tenantID] += credits
	return nil
}

// gateHandler 构造只带 billingGate 的最小 handler。
func gateHandler(gate billingEngineGate) *ChatHandler {
	h := &ChatHandler{}
	h.billingGate = gate
	return h
}

// ─────────────────────────────────────────────────────────────
// 1. 判定体行为
// ─────────────────────────────────────────────────────────────

// TestApplyBillingEngineGate_NoConfig_Allows：租户无 billing_configs 行
// （billing_configs 空表形态）⇒ 放行（默认部署的零行为变化面）。
func TestApplyBillingEngineGate_NoConfig_Allows(t *testing.T) {
	h := gateHandler(&fakeBillingGate{config: nil})
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block)
}

// TestApplyBillingEngineGate_LoadError_FailOpen：真加载失败 ⇒ 放行 + 不 panic
// （分层计费故障不挡存量流量）。
func TestApplyBillingEngineGate_LoadError_FailOpen(t *testing.T) {
	h := gateHandler(&fakeBillingGate{loadErr: fmt.Errorf("db down")})
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block)
}

// TestApplyBillingEngineGate_NoRowsIsNotAnError：无配置行的两种形态
// （pgx sentinel wrap 与 loader 的非 %w wrap 文本「no rows in result set」）
// 都按「租户未接入」静默放行——211 部署后实锤：sentinel 判据判不中
// loader 的无 %w wrap ⇒ 每请求一条 Warn（3 分钟 84 条）。本判据钉两形态。
func TestApplyBillingEngineGate_NoRowsIsNotAnError(t *testing.T) {
	cases := []error{
		fmt.Errorf("load from database: %w", pgx.ErrNoRows),     // sentinel wrap 形态
		fmt.Errorf("load from database: no rows in result set"), // loader 实际形态（无 %w）
	}
	for i, loadErr := range cases {
		h := gateHandler(&fakeBillingGate{loadErr: loadErr})
		v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
		assert.False(t, v.Block, "case %d must pass silently", i)
	}
}

// TestApplyBillingEngineGate_UnknownMode_Allows：未知模式 ⇒ 放行
// （配置错误不该变成请求故障）。
func TestApplyBillingEngineGate_UnknownMode_Allows(t *testing.T) {
	h := gateHandler(&fakeBillingGate{
		config:  &billing.BillingConfig{TenantID: "tenant-x", BillingMode: "mystery_mode"},
		engines: map[billing.BillingMode]billing.BillingEngine{},
	})
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block)
}

// TestApplyBillingEngineGate_PayAsYouGo_Allows：PAYG 租户 ⇒ 纯算账放行。
func TestApplyBillingEngineGate_PayAsYouGo_Allows(t *testing.T) {
	h := gateHandler(&fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModePayAsYouGo,
			EngineConfig: map[string]interface{}{"cents_per_credit": 2.5, "currency": "CNY"},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModePayAsYouGo: billing.NewPayAsYouGoEngine(2.5, "CNY"),
		},
	})
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 1000)
	assert.False(t, v.Block)
	assert.Equal(t, billing.ModePayAsYouGo, v.Mode)
}

// TestApplyBillingEngineGate_TokenPlan_Allows：token_plan 租户 ⇒ 算账放行
// （配额记账在完成侧，预检不记）。
func TestApplyBillingEngineGate_TokenPlan_Allows(t *testing.T) {
	f := &fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModeTokenPlan,
			PlanID:       int64Ptr(1),
			EngineConfig: map[string]interface{}{"monthly_quota": 1000000.0, "base_price": 100000.0, "overage_rate": 0.015},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModeTokenPlan: billing.NewTokenPlanEngine(1, "Standard", 1000000, 100000, 0.015, "CNY", billing.NewInMemoryQuotaManager()),
		},
	}
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 500)
	assert.False(t, v.Block)
	assert.Equal(t, billing.ModeTokenPlan, v.Mode)
	// 预检阶段不记配额。
	assert.Empty(t, f.quotaUsed, "precheck must not record quota usage")
}

// TestApplyBillingEngineGate_BoosterPack_Sufficient_Allows：booster_pack
// 库存足够（fallback=pay_as_you_go）⇒ 放行。
func TestApplyBillingEngineGate_BoosterPack_Sufficient_Allows(t *testing.T) {
	packs := billing.NewInMemoryPackManager()
	ctx := context.Background()
	require.NoError(t, packs.AddPack(ctx, &billing.Pack{
		TenantID: "tenant-x", PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PurchasedAt: time.Now(), Status: "active",
	}))
	h := gateHandler(&fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModeBoosterPack,
			EngineConfig: map[string]interface{}{"deduction_strategy": "fifo", "fallback_mode": "pay_as_you_go", "fallback_rate": 0.015},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModeBoosterPack: billing.NewBoosterPackEngine("fifo", "pay_as_you_go", 0.015, "CNY", packs),
		},
	})
	v := h.applyBillingEngineGate(ctx, "tenant-x", 50000)
	assert.False(t, v.Block)
	// 预检是纯预演（A-2）：库存不动。
	total, err := packs.GetTotalRemaining(ctx, "tenant-x")
	require.NoError(t, err)
	assert.Equal(t, int64(100000), total, "precheck must not deduct (A-2 pure-calculate contract)")
}

// TestApplyBillingEngineGate_BoosterPack_Stop_Exhausted_Blocks：booster_pack
// fallback_mode=stop 且库存不足 ⇒ 唯一阻断形态（402）。
func TestApplyBillingEngineGate_BoosterPack_Stop_Exhausted_Blocks(t *testing.T) {
	packs := billing.NewInMemoryPackManager()
	ctx := context.Background()
	require.NoError(t, packs.AddPack(ctx, &billing.Pack{
		TenantID: "tenant-x", PackType: "token_pack", QuotaAmount: 100,
		RemainingAmount: 100, PurchasedAt: time.Now(), Status: "active",
	}))
	h := gateHandler(&fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModeBoosterPack,
			EngineConfig: map[string]interface{}{"deduction_strategy": "fifo", "fallback_mode": "stop", "fallback_rate": 0.015},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModeBoosterPack: billing.NewBoosterPackEngine("fifo", "stop", 0.015, "CNY", packs),
		},
	})
	v := h.applyBillingEngineGate(ctx, "tenant-x", 500) // 要 500 只有 100
	assert.True(t, v.Block, "stop-mode exhaustion must block")
	assert.Contains(t, v.Reason, "insufficient pack balance")
}

// TestApplyBillingEngineGate_NilGate_Inert：未接线（nil gate）⇒ 完全惰性。
func TestApplyBillingEngineGate_NilGate_Inert(t *testing.T) {
	h := &ChatHandler{}
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block)
}

// TestBillingDataPlaneDisabled_BypassesGate：settings 开关 false ⇒ 跳过本闸
// （接线前行为）。负控面：同形态开闸（默认）时会走到加载点、分派引擎。
func TestBillingDataPlaneDisabled_BypassesGate(t *testing.T) {
	prevGlobal := settings.Global
	t.Cleanup(func() { settings.Global = prevGlobal })

	// 配置了一个「加载即报错」的 gate：开闸时判定体会走加载点（fail-open
	// 放行但引擎分派被请求）；关闸时加载点根本不碰。
	gate := &fakeBillingGate{loadErr: fmt.Errorf("must not be touched while gate off")}
	h := gateHandler(gate)

	withBillingDataPlaneSetting(t, false)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block, "gate off must allow")

	// 恢复默认（开）⇒ 走加载点 ⇒ fail-open 放行。
	withBillingDataPlaneSetting(t, true)
	v = h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block, "fail-open must allow on load error")
}

// withBillingDataPlaneSetting 把 settings.Global 钉在给定开闸值上，恢复交
// t.Cleanup（形状复用 session_routing_test.go 的 fakeSettingsBackend）。
func withBillingDataPlaneSetting(t *testing.T, enabled bool) {
	t.Helper()
	prevGlobal := settings.Global
	t.Cleanup(func() { settings.Global = prevGlobal })

	store := map[string][]byte{
		"billing.data_plane_enabled": []byte(map[bool]string{true: "true", false: "false"}[enabled]),
	}
	registry := settings.NewRegistry()
	registry.RegisterBackend(settings.ScopePlatform, fakeSettingsBackend{store: store})
	for _, spec := range settings.BillingDataPlaneSpecs() {
		registry.MustRegisterSpec(spec)
	}
	settings.Global = registry
}

// ─────────────────────────────────────────────────────────────
// 2. 调用点源码锚（team_budget_gate 教训：判定体零调用点 = 门静默失效）
// ─────────────────────────────────────────────────────────────

// TestBillingEngineGateHasCallSites：三个数据面入口文件必须各自调用
// applyBillingEngineGate；main.go 必须装配 SetBillingEngineGate。
func TestBillingEngineGateHasCallSites(t *testing.T) {
	expectations := []struct {
		file    string
		mustHit []string
	}{
		{"handler.go", []string{"applyBillingEngineGate"}},   // chat 面
		{"messages.go", []string{"applyBillingEngineGate"}},  // /v1/messages
		{"responses.go", []string{"applyBillingEngineGate"}}, // /v1/responses
	}
	for _, e := range expectations {
		src, err := os.ReadFile(e.file)
		require.NoError(t, err, "read streaming surface source")
		for _, hit := range e.mustHit {
			assert.True(t, strings.Contains(string(src), hit),
				"%s must reference %s (billing gate call site missing ⇒ gate silently dead)",
				e.file, hit)
		}
	}

	// 装配点：main.go 必须把 SetupStack 产物接进数据面。
	mainSrc, err := os.ReadFile("../../cmd/gateway/main.go")
	require.NoError(t, err, "read main.go")
	assert.True(t, strings.Contains(string(mainSrc), "SetBillingEngineGate"),
		"main.go must wire SetBillingEngineGate (data-plane billing wiring missing)")
	assert.True(t, strings.Contains(string(mainSrc), "BillingStackGate"),
		"main.go must construct BillingStackGate adapter")
}

// TestBillingGateCompletionObserverWired：完成侧 ObserveBillingConsumption
// 必须挂在 emitTelemetry 的计费分支（单一收口）。
func TestBillingGateCompletionObserverWired(t *testing.T) {
	src, err := os.ReadFile("handler.go")
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(src), "ObserveBillingConsumption"),
		"emitTelemetry must call ObserveBillingConsumption (completion-side billing observation missing)")
}

// ─────────────────────────────────────────────────────────────
// 3. 完成侧行为
// ─────────────────────────────────────────────────────────────

// TestObserveBillingConsumption_TokenPlan_RecordsQuota：token_plan 完成侧
// 记配额。
func TestObserveBillingConsumption_TokenPlan_RecordsQuota(t *testing.T) {
	f := &fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModeTokenPlan,
			PlanID:       int64Ptr(1),
			EngineConfig: map[string]interface{}{"monthly_quota": 1000000.0, "base_price": 100000.0, "overage_rate": 0.015},
		},
	}
	h := gateHandler(f)
	h.ObserveBillingConsumption(context.Background(), "tenant-x", 777)
	assert.Equal(t, int64(777), f.quotaUsed["tenant-x"], "token_plan completion must record quota")
}

// TestObserveBillingConsumption_BoosterPack_SettlesDeduction：booster_pack
// 完成侧真实扣减（A-2 SettleConsumption 唯一扣款入口在数据面的落地）。
func TestObserveBillingConsumption_BoosterPack_SettlesDeduction(t *testing.T) {
	packs := billing.NewInMemoryPackManager()
	ctx := context.Background()
	require.NoError(t, packs.AddPack(ctx, &billing.Pack{
		TenantID: "tenant-x", PackType: "token_pack", QuotaAmount: 10000,
		RemainingAmount: 10000, PurchasedAt: time.Now(), Status: "active",
	}))
	h := gateHandler(&fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModeBoosterPack,
			EngineConfig: map[string]interface{}{"deduction_strategy": "fifo", "fallback_mode": "pay_as_you_go", "fallback_rate": 0.015},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModeBoosterPack: billing.NewBoosterPackEngine("fifo", "pay_as_you_go", 0.015, "CNY", packs),
		},
	})
	h.ObserveBillingConsumption(ctx, "tenant-x", 3000)
	total, err := packs.GetTotalRemaining(ctx, "tenant-x")
	require.NoError(t, err)
	assert.Equal(t, int64(7000), total, "booster_pack completion must settle real deduction")
}

// TestObserveBillingConsumption_NoConfig_Skips：无配置租户完成侧静默跳过。
func TestObserveBillingConsumption_NoConfig_Skips(t *testing.T) {
	f := &fakeBillingGate{config: nil}
	h := gateHandler(f)
	h.ObserveBillingConsumption(context.Background(), "tenant-x", 100)
	assert.Empty(t, f.quotaUsed)
}

// TestObserveBillingConsumption_ZeroCredits_Skips：零/负用量跳过
// （shouldChargeUsage 之外不该有记账路径）。
func TestObserveBillingConsumption_ZeroCredits_Skips(t *testing.T) {
	f := &fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModeTokenPlan,
			PlanID:       int64Ptr(1),
			EngineConfig: map[string]interface{}{"monthly_quota": 1000000.0, "base_price": 100000.0, "overage_rate": 0.015},
		},
	}
	h := gateHandler(f)
	h.ObserveBillingConsumption(context.Background(), "tenant-x", 0)
	assert.Empty(t, f.quotaUsed)
}

// ─────────────────────────────────────────────────────────────
// 4. main.go 装配适配器（真 loader/factory 内存形）
// ─────────────────────────────────────────────────────────────

// TestBillingStackGateAdapter_EndToEnd：BillingStackGate 经真 factory 分派
// PAYG 引擎算账（SetupStack 同构，内存形）。
func TestBillingStackGateAdapter_EndToEnd(t *testing.T) {
	factory := billing.NewBillingEngineFactory()
	require.NoError(t, factory.Register(billing.NewPayAsYouGoEngine(2.5, "CNY")))
	gate := &BillingStackGate{
		Factory: factory,
		Quota:   billing.NewInMemoryQuotaManager(),
	}
	h := &ChatHandler{}
	h.SetBillingEngineGate(gate)

	// 无 loader（nil）：LoadConfigForTenant 会 panic——装配契约要求成员
	// 齐备；本判据只验 factory 分派路径，loader 腿在真库判据里。
	gate.Loader = nil
	require.Panics(t, func() {
		_, _ = gate.LoadConfigForTenant(context.Background(), "t")
	}, "nil loader must be caught by wiring test, not silently degrade")

	// factory 分派。
	engine, err := gate.EngineForMode(billing.ModePayAsYouGo)
	require.NoError(t, err)
	assert.Equal(t, billing.ModePayAsYouGo, engine.SupportedMode())

	// 配置级引擎构造：PAYG 走工厂实例；booster_pack 走 FromConfigBoosterPack
	//（租户 EngineConfig 消费面——fallback_mode=stop 合同只有这条链生效）。
	paygEngine, err := gate.BuildEngineForConfig(&billing.BillingConfig{
		TenantID:    "t",
		BillingMode: billing.ModePayAsYouGo,
	})
	require.NoError(t, err)
	assert.Equal(t, billing.ModePayAsYouGo, paygEngine.SupportedMode())

	_, err = gate.BuildEngineForConfig(&billing.BillingConfig{
		TenantID:     "t",
		BillingMode:  billing.ModeBoosterPack,
		EngineConfig: map[string]interface{}{"deduction_strategy": "fifo", "fallback_mode": "stop", "fallback_rate": 0.015},
	})
	require.NoError(t, err, "engine construction itself must succeed even with nil Packs")

	// nil Packs 的引擎在算账点失败（pack manager not configured）⇒ 判定体
	// fail-open 放行——nil 注入不会变成请求故障。
	noPacksEngine, _ := gate.BuildEngineForConfig(&billing.BillingConfig{
		TenantID:     "t",
		BillingMode:  billing.ModeBoosterPack,
		EngineConfig: map[string]interface{}{"deduction_strategy": "fifo", "fallback_mode": "stop", "fallback_rate": 0.015},
	})
	_, calcErr := noPacksEngine.Calculate(context.Background(), &billing.Consumption{TenantID: "t", CreditsCharged: 1})
	assert.Error(t, calcErr, "nil Packs engine must fail at Calculate (fail-open upstream)")
}

// TestBillingStackGateAdapter_BoosterFromConfig_RespectsStop：Packs 注入后
// BuildEngineForConfig 产出的引擎尊重配置 fallback_mode=stop
// （真库判据同语义的内存形快腿）。
func TestBillingStackGateAdapter_BoosterFromConfig_RespectsStop(t *testing.T) {
	packs := billing.NewInMemoryPackManager()
	ctx := context.Background()
	require.NoError(t, packs.AddPack(ctx, &billing.Pack{
		TenantID: "t", PackType: "token_pack", QuotaAmount: 100,
		RemainingAmount: 100, PurchasedAt: time.Now(), Status: "active",
	}))
	gate := &BillingStackGate{
		Factory: billing.NewBillingEngineFactory(),
		Packs:   packs,
		Quota:   billing.NewInMemoryQuotaManager(),
	}
	engine, err := gate.BuildEngineForConfig(&billing.BillingConfig{
		TenantID:     "t",
		BillingMode:  billing.ModeBoosterPack,
		EngineConfig: map[string]interface{}{"deduction_strategy": "fifo", "fallback_mode": "stop", "fallback_rate": 0.015},
	})
	require.NoError(t, err)
	booster := engine.(*billing.BoosterPackEngine)
	assert.Equal(t, "stop", booster.FallbackMode, "config-level engine must honor fallback_mode from EngineConfig")
}

// TestBillingStackGateAdapter_QuotaMissing_ReturnsError：Quota nil ⇒
// RecordQuotaUsage 返回**显式 error**（不再静默返回 nil = 成功）。
//
// ★ 2026-11-30 12h 审计轮 A-3 收口：原语义是「nil ⇒ no-op（降级安全）」，
//
//	但调用方据此判定「配额已记」⇒ Redis 缺席时 token_plan 配额**静默零
//	记账**（无 Warn、无 metric、无重试）⇒ 计费丢失完全无声。现返回显式
//	error ⇒ billing_gate.go 的 Warn 分支 + 记错计数（billing_usage_record_errors_total）
//	生效 ⇒ 「没记上」这件事在 Prometheus 上看得见。
func TestBillingStackGateAdapter_QuotaMissing_ReturnsError(t *testing.T) {
	gate := &BillingStackGate{}
	err := gate.RecordQuotaUsage(context.Background(), "t", 100)
	require.Error(t, err, "Quota 缺席必须返回显式错误（否则调用方误判『配额已记』）")
	assert.Contains(t, err.Error(), "quota manager not configured")
}

// TestBillingStackGateAdapter_QuotaZeroCredits_Noop：credits<=0 ⇒ 不记账且
// **不报错**（与「Quota 缺席」两种不同语义，前者是正常无用量，后者是故障）。
func TestBillingStackGateAdapter_QuotaZeroCredits_Noop(t *testing.T) {
	gate := &BillingStackGate{Quota: billing.NewInMemoryQuotaManager()}
	err := gate.RecordQuotaUsage(context.Background(), "t", 0)
	assert.NoError(t, err, "credits<=0 是正常无用量，不该报错")
}

// ─────────────────────────────────────────────────────────────
// 窗口限额闸（2026-12-03 套餐窗口轮）
// ─────────────────────────────────────────────────────────────

// tokenPlanGateWithWindows 造一个带窗口配置的 token_plan 配置的 fake gate。
func tokenPlanGateWithWindows(windows *billing.WindowQuotasConfig, usage map[billing.WindowKind]int64) *fakeBillingGate {
	return &fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:    "tenant-x",
			BillingMode: billing.ModeTokenPlan,
			PlanID:      int64Ptr(1),
			EngineConfig: map[string]interface{}{
				"monthly_quota": 1000000.0, "base_price": 100000.0, "overage_rate": 0.015,
			},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModeTokenPlan: billing.NewTokenPlanEngine(1, "Standard", 1000000, 100000, 0.015, "CNY", billing.NewInMemoryQuotaManager()),
		},
		windows:     windows,
		windowUsage: usage,
	}
}

// TestApplyBillingEngineGate_WindowBlock_Blocks：5 小时窗 block 态超限
// ⇒ 402 阻断（窗口限额有牙的最小证明）。
func TestApplyBillingEngineGate_WindowBlock_Blocks(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			FiveHour: &billing.WindowSpec{LimitCredits: 100, OveragePolicy: billing.WindowPolicyBlock},
		},
		map[billing.WindowKind]int64{billing.WindowFiveHour: 95},
	)
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 10)
	assert.True(t, v.Block, "block 态窗口超限必须阻断")
	assert.Equal(t, billing.ModeTokenPlan, v.Mode)
	assert.Contains(t, v.Reason, "five_hour")
}

// TestApplyBillingEngineGate_WindowWarn_Allows：warn 态超限 ⇒ 放行
// （告警但不拦截——与租户预算门 warn 模式同语义）。
func TestApplyBillingEngineGate_WindowWarn_Allows(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			Weekly: &billing.WindowSpec{LimitCredits: 100, OveragePolicy: billing.WindowPolicyWarn},
		},
		map[billing.WindowKind]int64{billing.WindowWeekly: 200},
	)
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 10)
	assert.False(t, v.Block, "warn 态窗口超限必须放行（只告警）")
	assert.Equal(t, billing.ModeTokenPlan, v.Mode)
}

// TestApplyBillingEngineGate_WindowCriticalWithinLimit_Allows：used+estimated
// == limit 临界 ⇒ 放行（「窗口耗尽的最后一单不该被拒」合同）。
func TestApplyBillingEngineGate_WindowCriticalWithinLimit_Allows(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			FiveHour: &billing.WindowSpec{LimitCredits: 100, OveragePolicy: billing.WindowPolicyBlock},
		},
		map[billing.WindowKind]int64{billing.WindowFiveHour: 90},
	)
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 10)
	assert.False(t, v.Block, "临界（不越限）必须放行")
}

// TestApplyBillingEngineGate_WindowPayAsYouGo_NoWindowGate：PAYG 模式不参与
// 窗口判定（窗口是 token_plan 的配额语义）。
func TestApplyBillingEngineGate_WindowPayAsYouGo_NoWindowGate(t *testing.T) {
	f := &fakeBillingGate{
		config: &billing.BillingConfig{
			TenantID:     "tenant-x",
			BillingMode:  billing.ModePayAsYouGo,
			EngineConfig: map[string]interface{}{"cents_per_credit": 2.5},
		},
		engines: map[billing.BillingMode]billing.BillingEngine{
			billing.ModePayAsYouGo: billing.NewPayAsYouGoEngine(2.5, "CNY"),
		},
		windows: &billing.WindowQuotasConfig{
			FiveHour: &billing.WindowSpec{LimitCredits: 1, OveragePolicy: billing.WindowPolicyBlock},
		},
		windowUsage: map[billing.WindowKind]int64{billing.WindowFiveHour: 9999},
	}
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 100)
	assert.False(t, v.Block, "PAYG 不进窗口判定（即便窗口配置在场且已超限）")
}

// TestApplyBillingEngineGate_WindowReadFail_FailOpen：窗口读数失败 ⇒ 放行
// （fail-open：窗口限额是增量控制面，misfire 代价大于漏拦）。
func TestApplyBillingEngineGate_WindowReadFail_FailOpen(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			FiveHour: &billing.WindowSpec{LimitCredits: 100, OveragePolicy: billing.WindowPolicyBlock},
		},
		nil,
	)
	f.windowReadErr = fmt.Errorf("redis down")
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 10)
	assert.False(t, v.Block, "窗口读失败必须 fail-open 放行")
}

// TestApplyBillingEngineGate_WindowUnconfigured_Allows：未配置窗口 ⇒ 行为
// 与本轮之前逐字一致（零行为变化面）。
func TestApplyBillingEngineGate_WindowUnconfigured_Allows(t *testing.T) {
	f := tokenPlanGateWithWindows(nil, nil)
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 500)
	assert.False(t, v.Block)
	assert.Empty(t, f.windowRecorded)
}

// TestObserveBillingConsumption_WindowRecorded：完成侧记账 ⇒ 配置的窗口
// （five_hour/weekly/monthly）各记一笔；未配置的窗口不记。
func TestObserveBillingConsumption_WindowRecorded(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			FiveHour: &billing.WindowSpec{LimitCredits: 100, OveragePolicy: billing.WindowPolicyBlock},
			Weekly:   &billing.WindowSpec{LimitCredits: 1000, OveragePolicy: billing.WindowPolicyWarn},
			// monthly 不配置 ⇒ 不该有月键记账。
		},
		nil,
	)
	h := gateHandler(f)
	h.ObserveBillingConsumption(context.Background(), "tenant-x", 42)
	require.NotNil(t, f.windowRecorded)
	assert.Equal(t, int64(42), f.windowRecorded[billing.WindowFiveHour])
	assert.Equal(t, int64(42), f.windowRecorded[billing.WindowWeekly])
	assert.Equal(t, int64(0), f.windowRecorded[billing.WindowMonthly], "未配置的窗口不得记账")
	// 月配额主键仍照常记账。
	assert.Equal(t, int64(42), f.quotaUsed["tenant-x"])
}

// TestApplyBillingEngineGate_WindowBlockedReason_NotOverageRate：block 拒绝
// 的 reason 必须指向窗口（与 booster_pack 的库存拒绝、token_plan 的超额
// 照单计费三种语义互不冒充）。
func TestApplyBillingEngineGate_WindowBlockedReason_NotOverageRate(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			FiveHour: &billing.WindowSpec{LimitCredits: 100, OveragePolicy: billing.WindowPolicyBlock},
		},
		map[billing.WindowKind]int64{billing.WindowFiveHour: 95},
	)
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 10)
	require.True(t, v.Block)
	assert.Contains(t, v.Reason, "window five_hour quota exceeded")
	assert.Contains(t, v.Reason, "policy=block")
}

// TestBillingStackGateAdapter_WindowsNil_LoudDegrade：Windows 缺席（Redis
// 未配置）⇒ 读/记账返回显式 error（而非静默 0/no-op），使上层 fail-open
// 分支的 Warn + metric 生效（2026-12-16 缺口 #14）。
func TestBillingStackGateAdapter_WindowsNil_LoudDegrade(t *testing.T) {
	gate := &BillingStackGate{}
	used, err := gate.WindowUsage(context.Background(), "t", billing.WindowFiveHour, billing.TimePeriod{})
	require.Error(t, err, "nil Windows must surface an explicit error (loud degrade)")
	assert.Equal(t, int64(0), used)
	err = gate.RecordWindowUsage(context.Background(), "t", billing.WindowFiveHour, billing.TimePeriod{}, 100)
	require.Error(t, err, "nil Windows recording must not silently succeed")
	wcfg, err := gate.WindowQuotas(context.Background(), "t")
	require.NoError(t, err)
	assert.Nil(t, wcfg, "nil Loader ⇒ 无配置 ⇒ 无窗口")
}

// ─────────────────────────────────────────────────────────────
// 测试工具
// ─────────────────────────────────────────────────────────────

func int64Ptr(v int64) *int64 { return &v }

// TestApplyBillingEngineGate_MonthlyOnly_DoesNotBlock：月窗只观测不判定。
//
// 2026-12-16 核实修复（缺口 #8）：原实现 monthly start:true 且循环未读 start
// ⇒ 月窗会 402 拦请求（与三处注释相反）。配置 monthly=block 且已超限时，
// 预检必须放行；但完成侧仍记 monthly 键（供展示）。
func TestApplyBillingEngineGate_MonthlyOnly_DoesNotBlock(t *testing.T) {
	f := tokenPlanGateWithWindows(
		&billing.WindowQuotasConfig{
			Monthly: &billing.WindowSpec{LimitCredits: 1, OveragePolicy: billing.WindowPolicyBlock},
		},
		map[billing.WindowKind]int64{billing.WindowMonthly: 999999},
	)
	h := gateHandler(f)
	v := h.applyBillingEngineGate(context.Background(), "tenant-x", 10)
	assert.False(t, v.Block, "月窗只观测不阻断（monthly start=false）")
	assert.Equal(t, billing.ModeTokenPlan, v.Mode)

	// 完成侧仍按配置把 monthly 记一笔（观测语义保留）。
	h.ObserveBillingConsumption(context.Background(), "tenant-x", 50)
	assert.Equal(t, int64(50), f.windowRecorded[billing.WindowMonthly],
		"monthly 仍参与完成侧记账（仅供观测）")
}
