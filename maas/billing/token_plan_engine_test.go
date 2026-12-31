package billing

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewTokenPlanEngine tests engine creation
func TestNewTokenPlanEngine(t *testing.T) {
	quotaManager := NewInMemoryQuotaManager()

	engine := NewTokenPlanEngine(
		1,            // planID
		"Standard",   // planName
		1000000,      // monthlyQuota
		100000,       // basePrice (1000元，100000分)
		1.5,          // overageRate (0.015元/token)
		"CNY",        // currency
		quotaManager, // quotaManager
	)

	assert.NotNil(t, engine)
	assert.Equal(t, int64(1), engine.PlanID)
	assert.Equal(t, "Standard", engine.PlanName)
	assert.Equal(t, int64(1000000), engine.MonthlyQuota)
	assert.Equal(t, int64(100000), engine.BasePrice)
	assert.Equal(t, 1.5, engine.OverageRate)
	assert.Equal(t, "CNY", engine.Currency)
	assert.Equal(t, ModeTokenPlan, engine.SupportedMode())
}

// TestTokenPlanEngine_Calculate tests billing calculation
func TestTokenPlanEngine_Calculate(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name              string
		monthlyQuota      int64
		basePrice         int64
		overageRate       float64
		usedAmount        int64
		wantTotalAmount   float64
		wantBaseFee       float64
		wantOverageFee    float64
		wantOverageAmount int64
	}{
		{
			name:              "within quota - no overage",
			monthlyQuota:      1000000,
			basePrice:         100000, // 1000元
			overageRate:       0.015,  // 0.015分/token
			usedAmount:        800000,
			wantTotalAmount:   1000.0,
			wantBaseFee:       1000.0,
			wantOverageFee:    0,
			wantOverageAmount: 0,
		},
		{
			name:              "exact quota - no overage",
			monthlyQuota:      1000000,
			basePrice:         100000,
			overageRate:       0.015,
			usedAmount:        1000000,
			wantTotalAmount:   1000.0,
			wantBaseFee:       1000.0,
			wantOverageFee:    0,
			wantOverageAmount: 0,
		},
		{
			name:              "over quota - with overage",
			monthlyQuota:      1000000,
			basePrice:         100000,
			overageRate:       0.015, // 0.015分/token
			usedAmount:        1200000,
			wantTotalAmount:   1030.0, // 1000 + 200000*0.015/100 = 1000 + 30
			wantBaseFee:       1000.0,
			wantOverageFee:    30.0,
			wantOverageAmount: 200000,
		},
		{
			name:              "heavy overage",
			monthlyQuota:      1000000,
			basePrice:         100000,
			overageRate:       0.02,
			usedAmount:        2000000, // 超额100%
			wantTotalAmount:   1200.0,  // 1000 + 1000000*0.02/100 = 1000 + 200
			wantBaseFee:       1000.0,
			wantOverageFee:    200.0,
			wantOverageAmount: 1000000,
		},
		{
			name:              "zero usage",
			monthlyQuota:      1000000,
			basePrice:         100000,
			overageRate:       0.015,
			usedAmount:        0,
			wantTotalAmount:   1000.0, // 仍需支付基础月费
			wantBaseFee:       1000.0,
			wantOverageFee:    0,
			wantOverageAmount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			quotaManager := NewInMemoryQuotaManager()
			engine := NewTokenPlanEngine(1, "Test Plan", tt.monthlyQuota, tt.basePrice, tt.overageRate, "CNY", quotaManager)

			// 记录使用量
			period := TimePeriod{
				Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				End:   time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC),
			}
			quotaManager.RecordUsage(ctx, "tenant_1", tt.usedAmount)

			consumption := &Consumption{
				TenantID:       "tenant_1",
				PeriodStart:    period.Start,
				PeriodEnd:      period.End,
				CreditsCharged: tt.usedAmount,
			}

			result, err := engine.Calculate(ctx, consumption)
			require.NoError(t, err)
			require.NotNil(t, result)

			// 验证总金额
			assert.InDelta(t, tt.wantTotalAmount, result.TotalAmount, 0.01, "total amount mismatch")

			// 验证货币
			assert.Equal(t, "CNY", result.Currency)

			// 验证模式
			assert.Equal(t, ModeTokenPlan, result.BillingMode)

			// 验证元数据
			assert.Equal(t, int64(1), result.Metadata["plan_id"])
			assert.Equal(t, tt.usedAmount, result.Metadata["total_used"])
			assert.Equal(t, tt.wantOverageAmount, result.Metadata["overage_amount"])
			assert.InDelta(t, tt.wantBaseFee, result.Metadata["base_fee"], 0.01)
			assert.InDelta(t, tt.wantOverageFee, result.Metadata["overage_fee"], 0.01)

			// 验证明细
			assert.GreaterOrEqual(t, len(result.Breakdown), 2, "should have at least base_fee and quota_usage")
			assert.Equal(t, "base_fee", result.Breakdown[0].Category)

			if tt.wantOverageAmount > 0 {
				// ★ ★★ **★ 而【这里用 `require` 而不是 `assert`】★★
				//   ★ 根因：★ 原来用 `assert.Equal(t, 3, len(...))` ⇒ ★ ⇒ **断言失败【不中断】** ★
				//   ★ ⇒ ★ ⇒ 下一行直接 `result.Breakdown[2]` ⇒ ★ ⇒ **越界 panic** ★
				//   ★ ⇒ ★ ⇒ 而【一个 panic 会把【整个包】的测试结果全部吞掉】⇒ ★ ⇒
				//   ★ ⇒ ★ ⇒ **后面那些测试根本没跑、★ 而报告上只看到一句 panic** ★
				//   ★ ⇒ ★ ⇒ **⇒ 故：★ 用 `require.Len`（★ 失败即停在这个用例 ★）★★
				require.Len(t, result.Breakdown, 3, "should have overage line item")
				assert.Equal(t, "overage", result.Breakdown[2].Category)
			}
		})
	}
}

// TestTokenPlanEngine_CalculateWithoutQuotaManager tests fallback to consumption data
func TestTokenPlanEngine_CalculateWithoutQuotaManager(t *testing.T) {
	ctx := context.Background()

	// 不提供QuotaManager，应该降级到使用Consumption中的数据
	engine := NewTokenPlanEngine(1, "Test", 1000000, 100000, 0.015, "CNY", nil)

	consumption := &Consumption{
		TenantID:       "tenant_1",
		PeriodStart:    time.Now().AddDate(0, 0, -30),
		PeriodEnd:      time.Now(),
		CreditsCharged: 1200000, // 超额20%
	}

	result, err := engine.Calculate(ctx, consumption)
	require.NoError(t, err)

	// 应该正确计算超额
	// 1000 + 200000*0.015/100 = 1000 + 30 = 1030
	assert.InDelta(t, 1030.0, result.TotalAmount, 0.01)
	assert.Equal(t, int64(200000), result.Metadata["overage_amount"])
}

// TestTokenPlanEngine_Validate tests configuration validation
func TestTokenPlanEngine_Validate(t *testing.T) {
	engine := NewTokenPlanEngine(1, "Test", 1000000, 100000, 0.015, "CNY", nil)

	tests := []struct {
		name    string
		config  *BillingConfig
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid config",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      ptrInt64(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": float64(1000000),
					"base_price":    float64(100000),
					"overage_rate":  0.015,
				},
			},
			wantErr: false,
		},
		{
			name:    "nil config",
			config:  nil,
			wantErr: true,
			errMsg:  "cannot be nil",
		},
		{
			name: "wrong mode",
			config: &BillingConfig{
				BillingMode: ModePayAsYouGo,
				PlanID:      ptrInt64(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": float64(1000000),
					"base_price":    float64(100000),
					"overage_rate":  0.015,
				},
			},
			wantErr: true,
			errMsg:  "expected token_plan",
		},
		{
			name: "missing plan_id",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				EngineConfig: map[string]interface{}{
					"monthly_quota": float64(1000000),
					"base_price":    float64(100000),
					"overage_rate":  0.015,
				},
			},
			wantErr: true,
			errMsg:  "plan_id is required",
		},
		{
			name: "missing monthly_quota",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      ptrInt64(1),
				EngineConfig: map[string]interface{}{
					"base_price":   float64(100000),
					"overage_rate": 0.015,
				},
			},
			wantErr: true,
			errMsg:  "monthly_quota is required",
		},
		{
			name: "zero monthly_quota",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      ptrInt64(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": float64(0),
					"base_price":    float64(100000),
					"overage_rate":  0.015,
				},
			},
			wantErr: true,
			errMsg:  "must be positive",
		},
		{
			name: "negative base_price",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      ptrInt64(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": float64(1000000),
					"base_price":    float64(-100),
					"overage_rate":  0.015,
				},
			},
			wantErr: true,
			errMsg:  "cannot be negative",
		},
		{
			name: "negative overage_rate",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      ptrInt64(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": float64(1000000),
					"base_price":    float64(100000),
					"overage_rate":  -0.015,
				},
			},
			wantErr: true,
			errMsg:  "cannot be negative",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := engine.Validate(tt.config)

			if tt.wantErr {
				assert.Error(t, err)
				if tt.errMsg != "" {
					assert.Contains(t, err.Error(), tt.errMsg)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestFromConfigTokenPlan tests config-based construction
func TestFromConfigTokenPlan(t *testing.T) {
	quotaManager := NewInMemoryQuotaManager()

	t.Run("valid config", func(t *testing.T) {
		config := &BillingConfig{
			BillingMode: ModeTokenPlan,
			PlanID:      ptrInt64(5),
			EngineConfig: map[string]interface{}{
				"plan_name":     "Premium",
				"monthly_quota": float64(5000000),
				"base_price":    float64(500000),
				"overage_rate":  0.012,
				"currency":      "CNY",
			},
		}

		engine, err := FromConfigTokenPlan(config, quotaManager)
		require.NoError(t, err)
		assert.Equal(t, int64(5), engine.PlanID)
		assert.Equal(t, "Premium", engine.PlanName)
		assert.Equal(t, int64(5000000), engine.MonthlyQuota)
		assert.Equal(t, int64(500000), engine.BasePrice)
		assert.Equal(t, 0.012, engine.OverageRate)
		assert.Equal(t, "CNY", engine.Currency)
	})

	t.Run("default values", func(t *testing.T) {
		config := &BillingConfig{
			BillingMode: ModeTokenPlan,
			PlanID:      ptrInt64(1),
			EngineConfig: map[string]interface{}{
				"monthly_quota": float64(1000000),
				"base_price":    float64(100000),
				"overage_rate":  0.015,
			},
		}

		engine, err := FromConfigTokenPlan(config, quotaManager)
		require.NoError(t, err)
		assert.Equal(t, "Standard Plan", engine.PlanName) // 默认名称
		assert.Equal(t, "CNY", engine.Currency)           // 默认货币
	})

	t.Run("nil config", func(t *testing.T) {
		engine, err := FromConfigTokenPlan(nil, quotaManager)
		assert.Error(t, err)
		assert.Nil(t, engine)
	})

	t.Run("invalid config", func(t *testing.T) {
		config := &BillingConfig{
			BillingMode: ModeTokenPlan,
			PlanID:      ptrInt64(1),
			EngineConfig: map[string]interface{}{
				"monthly_quota": float64(-1000), // 无效
				"base_price":    float64(100000),
				"overage_rate":  0.015,
			},
		}

		engine, err := FromConfigTokenPlan(config, quotaManager)
		assert.Error(t, err)
		assert.Nil(t, engine)
	})
}

// TestTokenPlanEngine_EstimateMonthlyBill tests bill estimation
func TestTokenPlanEngine_EstimateMonthlyBill(t *testing.T) {
	engine := NewTokenPlanEngine(1, "Standard", 1000000, 100000, 0.015, "CNY", nil)

	tests := []struct {
		name            string
		estimatedUsage  int64
		wantTotalAmount float64
		wantOverage     int64
	}{
		{
			name:            "within quota",
			estimatedUsage:  800000,
			wantTotalAmount: 1000.0,
			wantOverage:     0,
		},
		{
			name:            "slight overage",
			estimatedUsage:  1100000,
			wantTotalAmount: 1015.0, // 1000 + 100000*0.015/100 = 1000 + 15
			wantOverage:     100000,
		},
		{
			name:            "heavy overage",
			estimatedUsage:  2000000,
			wantTotalAmount: 1150.0, // 1000 + 1000000*0.015/100 = 1000 + 150
			wantOverage:     1000000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := engine.EstimateMonthlyBill(tt.estimatedUsage)

			assert.InDelta(t, tt.wantTotalAmount, result.TotalAmount, 0.01)
			assert.Equal(t, tt.estimatedUsage, result.Metadata["estimated_usage"])
			assert.Equal(t, tt.wantOverage, result.Metadata["estimated_overage"])
			assert.True(t, result.Metadata["is_estimate"].(bool))
		})
	}
}

// TestTokenPlanEngine_Name tests engine naming
func TestTokenPlanEngine_Name(t *testing.T) {
	engine := NewTokenPlanEngine(123, "Test", 1000000, 100000, 1.5, "CNY", nil)
	assert.Equal(t, "token_plan_123", engine.Name())
}

// Helper function
func ptrInt64(v int64) *int64 {
	return &v
}

// TestTokenPlanEngine_RealWorldScenario tests a realistic scenario
func TestTokenPlanEngine_RealWorldScenario(t *testing.T) {
	ctx := context.Background()
	quotaManager := NewInMemoryQuotaManager()

	// 场景：企业客户，500万tokens/月套餐，月费5000元
	engine := NewTokenPlanEngine(
		10,           // planID
		"Enterprise", // planName
		5000000,      // 500万quota
		500000,       // 5000元月费（500000分）
		0.012,        // 超额费率0.012分/token
		"CNY",
		quotaManager,
	)

	// 使用当前月份作为周期（配合InMemoryQuotaManager的实现）
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	end := start.AddDate(0, 1, 0).Add(-time.Second)

	period := TimePeriod{
		Start: start,
		End:   end,
	}

	// 模拟一个月的使用
	tenantID := "enterprise_client_001"

	// 记录每天的使用（假设每天用20万tokens）
	dailyUsage := int64(200000)
	for day := 1; day <= 30; day++ {
		quotaManager.RecordUsage(ctx, tenantID, dailyUsage)
	}

	// 月底计费
	consumption := &Consumption{
		TenantID:       tenantID,
		PeriodStart:    period.Start,
		PeriodEnd:      period.End,
		CreditsCharged: dailyUsage * 30, // 600万tokens
	}

	result, err := engine.Calculate(ctx, consumption)
	require.NoError(t, err)

	// 验证计费结果
	// 基础月费：5000元
	// 超额：100万tokens (600万 - 500万)
	// 超额费：100万 × 0.012 / 100 = 120元
	// 总计：5120元
	assert.InDelta(t, 5120.0, result.TotalAmount, 0.01)
	assert.Equal(t, int64(1000000), result.Metadata["overage_amount"])

	// 验证明细（至少有base_fee和quota_usage）
	assert.GreaterOrEqual(t, len(result.Breakdown), 2)
	assert.Equal(t, "base_fee", result.Breakdown[0].Category)
	assert.Equal(t, "quota_usage", result.Breakdown[1].Category)

	// 如果有超额，应该有第3项
	if len(result.Breakdown) >= 3 {
		assert.Equal(t, "overage", result.Breakdown[2].Category)
	}

	// 验证配额利用率
	utilization := result.Metadata["quota_utilization"].(float64)
	assert.InDelta(t, 120.0, utilization, 0.1) // 120%利用率
}

// TestFromConfigTokenPlan_BadConfigNoPanic_A6 接线包 A-6 判据（2026-11-29）：
// EngineConfig 缺失/类型错时 FromConfigTokenPlan 返回显式错误而不是 panic
// （PAYG 的 FromConfig 同款防御；负控=回退直断言时本判据 panic 红）。
func TestFromConfigTokenPlan_BadConfigNoPanic_A6(t *testing.T) {
	cases := []struct {
		name   string
		config *BillingConfig
		errMsg string
	}{
		{
			name: "monthly_quota missing",
			config: &BillingConfig{
				BillingMode:  ModeTokenPlan,
				PlanID:       int64PtrA6(1),
				EngineConfig: map[string]interface{}{},
			},
			errMsg: "monthly_quota",
		},
		{
			name: "monthly_quota wrong type",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      int64PtrA6(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": "1000000", // string, not float64
				},
			},
			errMsg: "monthly_quota",
		},
		{
			name: "base_price wrong type",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      int64PtrA6(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": 1000000.0,
					"base_price":    true,
				},
			},
			errMsg: "base_price",
		},
		{
			name: "overage_rate missing",
			config: &BillingConfig{
				BillingMode: ModeTokenPlan,
				PlanID:      int64PtrA6(1),
				EngineConfig: map[string]interface{}{
					"monthly_quota": 1000000.0,
					"base_price":    100000.0,
				},
			},
			errMsg: "overage_rate",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			engine, err := FromConfigTokenPlan(tt.config, NewInMemoryQuotaManager())
			require.Error(t, err, "bad config must error, not panic")
			assert.Nil(t, engine)
			assert.Contains(t, err.Error(), tt.errMsg)
		})
	}
}

func int64PtrA6(v int64) *int64 { return &v }

// TestTokenPlanEngine_FallbackBatchSemantics_A7 接线包 A-7 判据（2026-11-29）：
// GetUsage 失败的降级路径必须如实标注 usage_source=fallback_batch，且
// 整周期口径（quota_manager 正常路径）读的是账单周期键而非任意窗口。
func TestTokenPlanEngine_FallbackBatchSemantics_A7(t *testing.T) {
	ctx := context.Background()

	t.Run("fallback marks usage_source", func(t *testing.T) {
		engine := NewTokenPlanEngine(1, "Plan", 1000000, 100000, 0.015, "CNY", failingQuotaManager{})
		consumption := &Consumption{
			TenantID:       "tenant_a7",
			PeriodStart:    time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			PeriodEnd:      time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC),
			CreditsCharged: 500000,
		}
		result, err := engine.Calculate(ctx, consumption)
		require.NoError(t, err)
		assert.Equal(t, "fallback_batch", result.Metadata["usage_source"])
	})

	t.Run("quota manager path reads bill cycle key", func(t *testing.T) {
		qm := NewInMemoryQuotaManager()
		engine := NewTokenPlanEngine(1, "Plan", 1000000, 100000, 0.015, "CNY", qm)

		// 按批调用形态：同月两批，各 60 万（月配额 100 万）
		batch := func(start, end time.Time, credits int64) *Consumption {
			return &Consumption{
				TenantID:       "tenant_a7b",
				PeriodStart:    start,
				PeriodEnd:      end,
				CreditsCharged: credits,
			}
		}
		qm.RecordUsage(ctx, "tenant_a7b", 600000) // 周期累计（模拟调度器先记账）

		nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		r1, err := engine.Calculate(ctx, batch(nov, nov.AddDate(0, 0, 1).Add(-time.Second), 600000))
		require.NoError(t, err)
		assert.Equal(t, "quota_manager", r1.Metadata["usage_source"])
		// 整周期累计 60 万 ≤ 月配额 ⇒ 无超额（若按单批错位口径结论相同，但
		// usage_source 证明读的是周期键）
		assert.Equal(t, int64(0), r1.Metadata["overage_amount"])
	})
}

// failingQuotaManager GetUsage 恒错（模拟 Redis 断连）——A-7 降级路径触发器。
type failingQuotaManager struct{}

func (failingQuotaManager) GetUsage(ctx context.Context, tenantID string, period TimePeriod) (*QuotaUsage, error) {
	return nil, fmt.Errorf("redis down")
}
func (failingQuotaManager) RecordUsage(ctx context.Context, tenantID string, amount int64) error {
	return nil
}
func (failingQuotaManager) ResetQuota(ctx context.Context, tenantID string, period TimePeriod) error {
	return nil
}
func (failingQuotaManager) GetRemainingQuota(ctx context.Context, tenantID string, period TimePeriod) (int64, error) {
	return 0, nil
}

// TestTokenPlanEngine_MergeArmTriggerCondition_C10b 钉住合并臂触发条件的【双向】
// 语义（L309 修正轮终审，2026-12-03）。
//
// 触发条件 `本批 ⊆ 周期 且 本批 > 累计` 的两条腿各自承重：
//
//	① 「本批 > 累计」腿：区分【本批没进累计】（合并救场）与【累计已含本批】
//	   （月底批结算形态，合并 = 重复计 + 假超额 ⇒ booster stop 模式误阻断）。
//	② 「本批 ⊆ 周期」腿：跨月批不合并（累计读的是月键，跨窗合并没有意义）。
//
// 已知精度局限（有意保留，预判保守方向）：预检请求粒度 + 并发窗口下，
// 累计含其它请求记账、本批没进累计且 本批 ≤ 累计 ⇒ 不合并 ⇒ 预判漏计单批。
// 预检是【超额预判】不是最终账单（完成侧 RecordUsage 按实际用量记账）⇒
// 漏计只让预判晚一个批次触发，无资金损失。不要「修」成恒合并——
// 那会把 RealWorldScenario 的批结算形态翻倍（L309 实测 +720 元假超额）。
func TestTokenPlanEngine_MergeArmTriggerCondition_C10b(t *testing.T) {
	ctx := context.Background()
	newEngine := func(qm QuotaManager) *TokenPlanEngine {
		// 月配额 100 万、超额 0.015 分/token、基础月费 1000 元
		return NewTokenPlanEngine(1, "Plan", 1000000, 100000, 0.015, "CNY", qm)
	}
	month := func(y int, m time.Month) TimePeriod {
		start := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
		return TimePeriod{Start: start, End: start.AddDate(0, 1, 0).Add(-time.Second)}
	}

	t.Run("batch-settlement form must NOT double-count", func(t *testing.T) {
		// 月底批结算：累计 60 万已含本批（本批 == 累计）⇒ 不合并 ⇒ 无假超额。
		qm := NewInMemoryQuotaManager()
		qm.RecordUsage(ctx, "tenant_c10b_a", 600000)
		engine := newEngine(qm)
		nov := month(2026, time.November)
		r, err := engine.Calculate(ctx, &Consumption{
			TenantID:       "tenant_c10b_a",
			PeriodStart:    nov.Start,
			PeriodEnd:      nov.End,
			CreditsCharged: 600000,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(600000), r.Metadata["total_used"],
			"累计已含本批 ⇒ 合并 = 重复计（RealWorld 同型）")
		assert.Equal(t, int64(0), r.Metadata["overage_amount"])
	})

	t.Run("unrecorded batch larger than cycle total must merge", func(t *testing.T) {
		// 窗口错位：累计 30 万（其它批次记账）、本批 50 万没进累计 ⇒
		// 本批 > 累计 ⇒ 合并 ⇒ totalUsed = 80 万。
		// 键错位隔离：InMemory 的 RecordUsage 按当前真实月键写 ⇒
		// 本批窗口取「本月内」让 GetUsage 与记账键对齐。
		//
		// ★ 2027-01-01 修正轮（12h 审计 F-01）：本臂原用
		//   PeriodStart = time.Now().AddDate(0, 0, -1) 取「本月内」，
		//   ★ 但该表达式在【每月 1 号】落在上月 ⇒ 记账键与账单周期键分属
		//   不同月份 ⇒ GetUsage 读数恒 0、isSubPeriod 恒假 ⇒ 用例在每月
		//   1 号当天必红（实测 2027-01-01：expected 800000 / actual 0）。
		//   ⇒ 改用 localMonthStart(now)：窗口起点 = 本地自然月起点，
		//     与 RecordUsage 的 buildKey（period.Start.Format("2006-01")）
		//     建键口径逐字对齐 ⇒ 任何一天（含 1 号）恒同月。
		qm := NewInMemoryQuotaManager()
		qm.RecordUsage(ctx, "tenant_c10b_b", 300000)
		engine := newEngine(qm)
		r, err := engine.Calculate(ctx, &Consumption{
			TenantID:       "tenant_c10b_b",
			PeriodStart:    localMonthStart(time.Now()), // 本地月起点（与记账键同口径）
			PeriodEnd:      time.Now(),
			CreditsCharged: 500000,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(800000), r.Metadata["total_used"],
			"本批 > 累计 ⇒ 累计没含本批 ⇒ 必须合并（L308 修复承重）")
	})

	t.Run("cross-month batch must not merge", func(t *testing.T) {
		// 跨月批：本批窗口 ⊄ 月键窗口 ⇒ 不合并（腿②）。
		// 本批窗口横跨 11-15 ~ 12-15；billCycle 按 PeriodStart 建 = 11 月键。
		// 断言的要点是【没合并】（totalUsed = 周期键读数，不含本批 90 万）。
		qm := NewInMemoryQuotaManager()
		engine := newEngine(qm)
		nov := month(2026, time.November)
		r, err := engine.Calculate(ctx, &Consumption{
			TenantID:       "tenant_c10b_c",
			PeriodStart:    time.Date(2026, time.November, 15, 0, 0, 0, 0, time.UTC),
			PeriodEnd:      time.Date(2026, time.December, 15, 0, 0, 0, 0, time.UTC),
			CreditsCharged: 900000, // 本批 > 累计，但跨窗 ⇒ 不合并
		})
		require.NoError(t, err)
		cycleUsed := int64(0)
		if u, guErr := qm.GetUsage(ctx, "tenant_c10b_c", nov); guErr == nil && u != nil {
			cycleUsed = u.UsedQuota
		}
		assert.Equal(t, cycleUsed, r.Metadata["total_used"],
			"跨月批 ⊄ 月键周期 ⇒ 不合并（腿②）⇒ totalUsed = 周期键读数、不含本批")
		assert.NotEqual(t, cycleUsed+900000, r.Metadata["total_used"],
			"跨窗批绝不允许被合并进月键累计")
	})

	t.Run("concurrent-window undercount is the documented conservative limit", func(t *testing.T) {
		// 场景 3（已知精度局限，固化成断言防无意识改条件）：
		// 累计 50 万（并发请求已记账）、本批 10 万没进累计且 本批 ≤ 累计
		// ⇒ 不合并 ⇒ 预判 totalUsed = 50 万（漏本批 10 万）。
		// 这是【保守方向】：预判晚一个批次触发，无资金损失。
		qm := NewInMemoryQuotaManager()
		qm.RecordUsage(ctx, "tenant_c10b_d", 500000)
		engine := newEngine(qm)
		now := time.Now()
		r, err := engine.Calculate(ctx, &Consumption{
			TenantID:       "tenant_c10b_d",
			PeriodStart:    now.Add(-time.Minute),
			PeriodEnd:      now,
			CreditsCharged: 100000,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(500000), r.Metadata["total_used"],
			"本批 ≤ 累计 ⇒ 不合并（预判保守方向，勿改恒合并——见测试头注释）")
	})
}

// localMonthStart 返回 t 所在【本地自然月】的起点。
//
// 建键口径对齐：InMemoryQuotaManager.RecordUsage 按 time.Now() 的
// 「本地年月」建键（getCurrentPeriod → buildKey 取 period.Start.Format("2006-01")），
// 而 Calculate 的账单周期 billCycle 按【consumption.PeriodStart】的年月建键
// （见 token_plan_engine.go Calculate / billCycle）。
// ⇒ 两侧口径必须同月，否则 GetUsage 读到 0 且 isSubPeriod 恒假。
// ⇒ 用例构造窗口时必须用本地自然月起点，而不是「now 减一天」
//
//	（后者在每月 1 号落在上月 ⇒ 用例被日历击穿）。
func localMonthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}
