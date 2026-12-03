package billing

// 窗口配额判据（2026-12-03 套餐窗口轮）。
//
// 门有牙齿纪律（team_budget_gate / billing_gate 同源）：判定体与负控共用
// 同一批纯函数；每个变异场景当场给出预期。覆盖面：
//   - ParseWindowQuotas：未配置/坏形状/坏策略/字符串数字四态；
//   - WindowPeriod：5h 栅格 / 周窗对齐周一 / 月窗与 getCurrentPeriod 同窗；
//   - EvaluateWindowVerdict：不限 / warn / block / 临界不超（「最后一单
//     不该被拒」合同）；
//   - FirstBlockingWindow / HasWarnWindow：多窗并存时短窗先报、互不遮蔽；
//   - InMemoryWindowQuotaManager：记账-读数闭环；
//   - FromConfigTokenPlan：window_quotas 进引擎（配置级携带）。

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── 测试桩 ───────────────────────────────────────────────────

type fakeConfigLoader struct {
	cfg *BillingConfig
	err error
}

func (f *fakeConfigLoader) LoadByTenantID(ctx context.Context, tenantID string) (*BillingConfig, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.cfg, nil
}

func (f *fakeConfigLoader) LoadByAPIKey(ctx context.Context, apiKey string) (*BillingConfig, error) {
	return nil, nil
}

func (f *fakeConfigLoader) LoadByUserID(ctx context.Context, userID string) (*BillingConfig, error) {
	return nil, nil
}

func (f *fakeConfigLoader) PreloadHotConfigs(ctx context.Context, limit int) error {
	return nil
}

func (f *fakeConfigLoader) InvalidateCache(ctx context.Context, tenantID string) error {
	return nil
}

// ── ParseWindowQuotas ────────────────────────────────────────────

func TestParseWindowQuotas_Absent_AllNil(t *testing.T) {
	cfg, err := ParseWindowQuotas(map[string]interface{}{"monthly_quota": 100.0})
	require.NoError(t, err)
	assert.Nil(t, cfg, "未配置 window_quotas = 全部不限")
}

func TestParseWindowQuotas_FullShape(t *testing.T) {
	cfg, err := ParseWindowQuotas(map[string]interface{}{
		"window_quotas": map[string]interface{}{
			"five_hour": map[string]interface{}{"limit_credits": 100000.0, "overage_policy": "block"},
			"weekly":    map[string]interface{}{"limit_credits": 2000000.0, "overage_policy": "warn"},
			"monthly":   map[string]interface{}{"limit_credits": 10000000.0},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, cfg.FiveHour)
	assert.Equal(t, int64(100000), cfg.FiveHour.LimitCredits)
	assert.Equal(t, WindowPolicyBlock, cfg.FiveHour.OveragePolicy)
	require.NotNil(t, cfg.Weekly)
	assert.Equal(t, WindowPolicyWarn, cfg.Weekly.OveragePolicy)
	require.NotNil(t, cfg.Monthly)
	// 缺省 policy = bill（存量行为：月超额照单计费）。
	assert.Equal(t, WindowPolicyBill, cfg.Monthly.OveragePolicy)
}

func TestParseWindowQuotas_BadShape_ExplicitError(t *testing.T) {
	// 非对象形态 ⇒ 显式 error（调用方 fail-open），不 panic。
	_, err := ParseWindowQuotas(map[string]interface{}{"window_quotas": "block-everything"})
	require.Error(t, err)
	// 子窗口非对象。
	_, err = ParseWindowQuotas(map[string]interface{}{"window_quotas": map[string]interface{}{
		"five_hour": 42.0,
	}})
	require.Error(t, err)
	// 坏策略（闭集外）。
	_, err = ParseWindowQuotas(map[string]interface{}{"window_quotas": map[string]interface{}{
		"weekly": map[string]interface{}{"limit_credits": 10.0, "overage_policy": "nuke"},
	}})
	require.Error(t, err)
	// limit_credits 类型错。
	_, err = ParseWindowQuotas(map[string]interface{}{"window_quotas": map[string]interface{}{
		"weekly": map[string]interface{}{"limit_credits": true},
	}})
	require.Error(t, err)
}

func TestParseWindowQuotas_StringNumeric_Accepted(t *testing.T) {
	// JSONB 经部分路径数字变字符串（管理面直写形态）⇒ 判形后接受。
	cfg, err := ParseWindowQuotas(map[string]interface{}{"window_quotas": map[string]interface{}{
		"five_hour": map[string]interface{}{"limit_credits": "250000"},
	}})
	require.NoError(t, err)
	require.NotNil(t, cfg.FiveHour)
	assert.Equal(t, int64(250000), cfg.FiveHour.LimitCredits)
}

// ── WindowPeriod ─────────────────────────────────────────────────

func TestWindowPeriod_FiveHourGrid(t *testing.T) {
	// UTC 14:30 属于 [10:00, 15:00) 槽。
	now := time.Date(2026, 12, 3, 14, 30, 0, 0, time.UTC)
	p := WindowPeriod(WindowFiveHour, now)
	assert.Equal(t, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), p.Start)
	assert.Equal(t, 5*time.Hour, p.End.Sub(p.Start))
	// 槽边界：15:00 整点进入下一槽。
	p2 := WindowPeriod(WindowFiveHour, time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC), p2.Start)
}

func TestWindowPeriod_Weekly_AlignsMonday(t *testing.T) {
	// 2026-12-03 是周四；周窗起点应是 2026-11-30（周一）00:00 UTC。
	// ★ 审计修正 P1-2：改用 UTC 避免多实例时区分片（若本地时区不同，
	//   周一 00:00 对应的 UTC 时刻不同 ⇒ ISOWeek 算出不同周号 ⇒ Redis 键不同）。
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	p := WindowPeriod(WindowWeekly, now)
	assert.Equal(t, time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), p.Start)
	assert.Equal(t, 7*24*time.Hour, p.End.Sub(p.Start))
	// 周日 12-06 仍属同一周窗。
	p2 := WindowPeriod(WindowWeekly, time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC))
	assert.Equal(t, p.Start, p2.Start)
	// 周一 12-07 进入下一窗。
	p3 := WindowPeriod(WindowWeekly, time.Date(2026, 12, 7, 0, 30, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), p3.Start)
}

func TestWindowPeriod_Monthly_MatchesLegacyMonthlyKey(t *testing.T) {
	// 月窗必须与 RedisQuotaManager.getCurrentPeriod 同窗（同一笔账的两个视角）。
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	m := NewRedisQuotaManager(nil)
	legacy := m.getCurrentPeriod(now)
	got := WindowPeriod(WindowMonthly, now)
	assert.Equal(t, legacy.Start, got.Start)
	assert.Equal(t, legacy.End, got.End)
}

// ── EvaluateWindowVerdict ────────────────────────────────────────

func TestEvaluateWindowVerdict_Semantics(t *testing.T) {
	period := WindowPeriod(WindowFiveHour, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))

	// nil spec / limit<=0 = 不限 ⇒ 恒不超。
	v := EvaluateWindowVerdict(WindowFiveHour, nil, 999, 9999, period)
	assert.False(t, v.Over)
	v = EvaluateWindowVerdict(WindowFiveHour, &WindowSpec{LimitCredits: 0}, 999, 9999, period)
	assert.False(t, v.Over)

	// block：used+estimated 越限 ⇒ Over 且 policy=block。
	spec := &WindowSpec{LimitCredits: 100, OveragePolicy: WindowPolicyBlock}
	v = EvaluateWindowVerdict(WindowFiveHour, spec, 90, 20, period)
	assert.True(t, v.Over)
	assert.Equal(t, WindowPolicyBlock, v.Policy)
	assert.NotEmpty(t, v.Reason)

	// ★ 临界不超：used+estimated == limit ⇒ 放行（「窗口耗尽的最后一单
	//   不该被拒」合同——阻断判据是「这单把窗打穿」，不是「已越限」）。
	v = EvaluateWindowVerdict(WindowFiveHour, spec, 90, 10, period)
	assert.False(t, v.Over)

	// warn：超限但 policy=warn ⇒ Over 但不进 block 面。
	v = EvaluateWindowVerdict(WindowWeekly, &WindowSpec{LimitCredits: 100, OveragePolicy: WindowPolicyWarn}, 95, 10, period)
	assert.True(t, v.Over)
	assert.Equal(t, WindowPolicyWarn, v.Policy)

	// 默认 policy（未配置）= bill ⇒ 超限也不 block。
	v = EvaluateWindowVerdict(WindowWeekly, &WindowSpec{LimitCredits: 100}, 95, 10, period)
	assert.True(t, v.Over)
	assert.Equal(t, WindowPolicyBill, v.Policy)
}

func TestFirstBlockingWindow_ShortWindowFirst(t *testing.T) {
	period := WindowPeriod(WindowFiveHour, time.Unix(0, 0).UTC())
	// 两窗都超：five_hour=block、weekly=block ⇒ 短窗先报。
	verdicts := []WindowVerdict{
		EvaluateWindowVerdict(WindowFiveHour, &WindowSpec{LimitCredits: 10, OveragePolicy: WindowPolicyBlock}, 20, 5, period),
		EvaluateWindowVerdict(WindowWeekly, &WindowSpec{LimitCredits: 100, OveragePolicy: WindowPolicyBlock}, 200, 5, period),
	}
	b := FirstBlockingWindow(verdicts)
	require.NotNil(t, b)
	assert.Equal(t, WindowFiveHour, b.Kind)

	// warn 超限不算 block（互不遮蔽：warn 不得冒充阻断理由）。
	verdicts = []WindowVerdict{
		EvaluateWindowVerdict(WindowFiveHour, &WindowSpec{LimitCredits: 10, OveragePolicy: WindowPolicyWarn}, 20, 5, period),
		EvaluateWindowVerdict(WindowWeekly, &WindowSpec{LimitCredits: 100, OveragePolicy: WindowPolicyWarn}, 200, 5, period),
	}
	assert.Nil(t, FirstBlockingWindow(verdicts))
	assert.True(t, HasWarnWindow(verdicts))

	// 全部不超 ⇒ 无 block 无 warn。
	verdicts = []WindowVerdict{
		EvaluateWindowVerdict(WindowFiveHour, &WindowSpec{LimitCredits: 100, OveragePolicy: WindowPolicyBlock}, 20, 5, period),
	}
	assert.Nil(t, FirstBlockingWindow(verdicts))
	assert.False(t, HasWarnWindow(verdicts))
}

// ── InMemoryWindowQuotaManager ───────────────────────────────────

func TestInMemoryWindowQuotaManager_RecordAndRead(t *testing.T) {
	m := NewInMemoryWindowQuotaManager()
	ctx := context.Background()
	period := WindowPeriod(WindowFiveHour, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))

	require.NoError(t, m.RecordWindowUsage(ctx, "t1", WindowFiveHour, period, 100))
	require.NoError(t, m.RecordWindowUsage(ctx, "t1", WindowFiveHour, period, 50))
	used, err := m.GetWindowUsage(ctx, "t1", WindowFiveHour, period)
	require.NoError(t, err)
	assert.Equal(t, int64(150), used)

	// 键不存在 = 0（窗口刚开始）。
	emptyPeriod := WindowPeriod(WindowFiveHour, time.Date(2026, 12, 3, 17, 0, 0, 0, time.UTC))
	used, err = m.GetWindowUsage(ctx, "t1", WindowFiveHour, emptyPeriod)
	require.NoError(t, err)
	assert.Equal(t, int64(0), used)

	// amount<=0 拒绝（与月记账同纪律）。
	require.Error(t, m.RecordWindowUsage(ctx, "t1", WindowFiveHour, period, 0))
	require.Error(t, m.RecordWindowUsage(ctx, "t1", WindowFiveHour, period, -5))
}

// ── FromConfigTokenPlan 携带窗口配置 ─────────────────────────────

func TestFromConfigTokenPlan_CarriesWindowQuotas(t *testing.T) {
	cfg := &BillingConfig{
		TenantID:    "t1",
		BillingMode: ModeTokenPlan,
		PlanID:      int64Ptr(1),
		EngineConfig: map[string]interface{}{
			"monthly_quota": 10000000.0,
			"base_price":    100000.0,
			"overage_rate":  0.015,
			"window_quotas": map[string]interface{}{
				"five_hour": map[string]interface{}{"limit_credits": 250000.0, "overage_policy": "block"},
				"weekly":    map[string]interface{}{"limit_credits": 3000000.0, "overage_policy": "warn"},
			},
		},
	}
	engine, err := FromConfigTokenPlan(cfg, NewInMemoryQuotaManager())
	require.NoError(t, err)
	require.NotNil(t, engine.WindowQuotas)
	require.NotNil(t, engine.WindowQuotas.FiveHour)
	assert.Equal(t, WindowPolicyBlock, engine.WindowQuotas.FiveHour.OveragePolicy)
	require.NotNil(t, engine.WindowQuotas.Weekly)
	assert.Equal(t, WindowPolicyWarn, engine.WindowQuotas.Weekly.OveragePolicy)
	assert.Nil(t, engine.WindowQuotas.Monthly, "未配置的窗口必须保持 nil（不限）")
}

func TestFromConfigTokenPlan_NoWindows_NilConfig(t *testing.T) {
	cfg := &BillingConfig{
		TenantID:    "t1",
		BillingMode: ModeTokenPlan,
		PlanID:      int64Ptr(1),
		EngineConfig: map[string]interface{}{
			"monthly_quota": 10000000.0, "base_price": 100000.0, "overage_rate": 0.015,
		},
	}
	engine, err := FromConfigTokenPlan(cfg, NewInMemoryQuotaManager())
	require.NoError(t, err)
	assert.Nil(t, engine.WindowQuotas, "未配置 = 全部不限（零行为变化面）")
}

func TestFromConfigTokenPlan_BadWindowConfig_ExplicitError(t *testing.T) {
	cfg := &BillingConfig{
		TenantID:    "t1",
		BillingMode: ModeTokenPlan,
		PlanID:      int64Ptr(1),
		EngineConfig: map[string]interface{}{
			"monthly_quota": 10000000.0, "base_price": 100000.0, "overage_rate": 0.015,
			"window_quotas": map[string]interface{}{
				"five_hour": map[string]interface{}{"limit_credits": "not-a-number"},
			},
		},
	}
	_, err := FromConfigTokenPlan(cfg, NewInMemoryQuotaManager())
	require.Error(t, err, "坏窗口配置必须显式报错（fail-open 上移到调用方），不 panic 不静默")
}

// TestTokenPlanValidate_WindowQuotas：管理面写配置路径（Validate）⇒ 坏
// window_quotas 当场报 ValidationError（不要等数据面 fail-open 静默放行）。
func TestTokenPlanValidate_WindowQuotas(t *testing.T) {
	engine := NewTokenPlanEngine(1, "P", 1000, 100, 0.015, "CNY", nil)

	// 合法配置 ⇒ 通过。
	good := &BillingConfig{BillingMode: ModeTokenPlan, PlanID: int64Ptr(1), EngineConfig: map[string]interface{}{
		"monthly_quota": 1000.0, "base_price": 100.0, "overage_rate": 0.015,
		"window_quotas": map[string]interface{}{
			"five_hour": map[string]interface{}{"limit_credits": 100.0, "overage_policy": "block"},
		},
	}}
	assert.NoError(t, engine.Validate(good))

	// 坏策略 ⇒ 拒绝且指名 window_quotas。
	bad := &BillingConfig{BillingMode: ModeTokenPlan, PlanID: int64Ptr(1), EngineConfig: map[string]interface{}{
		"monthly_quota": 1000.0, "base_price": 100.0, "overage_rate": 0.015,
		"window_quotas": map[string]interface{}{
			"weekly": map[string]interface{}{"limit_credits": 10.0, "overage_policy": "nope"},
		},
	}}
	err := engine.Validate(bad)
	require.Error(t, err)
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "window_quotas", ve.Field)
}

// TestAdminAPI_GetWindowQuotaUsage_Resolution：管理面窗口读数 ⇒ 配置面与
// 使用面各自如实解析（limit 未配置 = 0 = 不限哨兵 remaining=-1）。
func TestAdminAPI_GetWindowQuotaUsage_Resolution(t *testing.T) {
	api := NewAdminAPI(nil, nil, nil, nil, nil, nil)
	api.SetWindowQuotaManager(func() WindowQuotaReader {
		m := NewInMemoryWindowQuotaManager()
		period := WindowPeriod(WindowFiveHour, time.Now())
		_ = m.RecordWindowUsage(context.Background(), "t1", WindowFiveHour, period, 30)
		return m
	}())

	resp, err := api.GetWindowQuotaUsage(context.Background(), "t1", "five_hour")
	require.NoError(t, err)
	assert.Equal(t, int64(30), resp.Used)
	assert.Equal(t, WindowPolicyBill, resp.OveragePolicy, "未配置窗口 = bill")
	assert.Equal(t, int64(-1), resp.Remaining, "未配置 limit ⇒ 不限哨兵")

	// 非法窗口名 ⇒ 400 语义（error 带 expected 提示）。
	_, err = api.GetWindowQuotaUsage(context.Background(), "t1", "daily")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "five_hour|weekly|monthly")
}

// TestAdminAPI_GetWindowQuotaUsage_PAYG_FriendlyError：PAYG 租户查窗口用量
// ⇒ 友好错误而非 used=0 误导运营（审计修正 P1-1）。
func TestAdminAPI_GetWindowQuotaUsage_PAYG_FriendlyError(t *testing.T) {
	loader := &fakeConfigLoader{
		cfg: &BillingConfig{
			TenantID:    "payg-tenant",
			BillingMode: ModePayAsYouGo,
		},
	}
	api := NewAdminAPI(nil, loader, nil, nil, nil, nil)
	api.SetWindowQuotaManager(NewInMemoryWindowQuotaManager())

	_, err := api.GetWindowQuotaUsage(context.Background(), "payg-tenant", "five_hour")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not applicable to billing_mode=pay_as_you_go")
	assert.Contains(t, err.Error(), "only token_plan supports window quotas")
}

