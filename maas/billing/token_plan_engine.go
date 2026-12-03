package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// TokenPlanEngine 实现包月套餐计费模式
//
// 计费逻辑：
//   - 固定月费（无论是否使用）
//   - 套餐内配额免费
//   - 超额部分按量计费
//
// 示例：
//
//	套餐：1000万tokens/月，月费¥1000
//	使用：1200万tokens
//	计费：¥1000（基础月费）+ 200万 × 超额费率
//
// 适用场景：
//   - 稳定的中大型客户
//   - 可预测的使用量
//   - 希望成本可控
type TokenPlanEngine struct {
	// PlanID 套餐ID（关联billing_plans表）
	PlanID int64

	// PlanName 套餐名称（用于展示）
	PlanName string

	// MonthlyQuota 月度配额（tokens或credits）
	MonthlyQuota int64

	// BasePrice 基础月费（分）
	BasePrice int64

	// OverageRate 超额费率（每个token/credit的价格，分）
	// 例如：0.015 表示每个token/credit收费0.015分
	OverageRate float64

	// Currency 货币
	Currency string

	// 配额管理器（用于跟踪实时使用量）
	quotaManager QuotaManager

	// WindowQuotas 窗口限额配置（five_hour/weekly，engine_config.window_quotas；
	// nil = 未配置 = 全部不限）。判定面在数据面预检（billing_gate.go 的
	// applyWindowQuotaGate），本引擎只在 FromConfigTokenPlan 时携带配置。
	// 2026-12-03 套餐窗口轮。
	WindowQuotas *WindowQuotasConfig
}

// QuotaManager 配额管理接口
//
// 负责跟踪和管理租户的配额使用情况。
// 生产环境应使用Redis实现，确保高性能和实时性。
type QuotaManager interface {
	// GetUsage 获取当前周期的使用量
	GetUsage(ctx context.Context, tenantID string, period TimePeriod) (*QuotaUsage, error)

	// RecordUsage 记录使用量
	RecordUsage(ctx context.Context, tenantID string, amount int64) error

	// ResetQuota 重置配额（周期开始时调用）
	ResetQuota(ctx context.Context, tenantID string, period TimePeriod) error

	// GetRemainingQuota 获取剩余配额
	GetRemainingQuota(ctx context.Context, tenantID string, period TimePeriod) (int64, error)
}

// QuotaUsage 配额使用情况
type QuotaUsage struct {
	TenantID       string
	PeriodStart    time.Time
	PeriodEnd      time.Time
	TotalQuota     int64 // 总配额
	UsedQuota      int64 // 已使用
	RemainingQuota int64 // 剩余
	OverageAmount  int64 // 超额量
}

// TimePeriod 时间周期
type TimePeriod struct {
	Start time.Time
	End   time.Time
}

// NewTokenPlanEngine 创建包月套餐引擎
func NewTokenPlanEngine(planID int64, planName string, monthlyQuota, basePrice int64, overageRate float64, currency string, quotaManager QuotaManager) *TokenPlanEngine {
	if currency == "" {
		currency = "CNY" // 套餐制默认人民币
	}

	return &TokenPlanEngine{
		PlanID:       planID,
		PlanName:     planName,
		MonthlyQuota: monthlyQuota,
		BasePrice:    basePrice,
		OverageRate:  overageRate,
		Currency:     currency,
		quotaManager: quotaManager,
	}
}

// Name 返回引擎标识符
func (e *TokenPlanEngine) Name() string {
	return fmt.Sprintf("token_plan_%d", e.PlanID)
}

// SupportedMode 返回支持的计费模式
func (e *TokenPlanEngine) SupportedMode() BillingMode {
	return ModeTokenPlan
}

// Calculate 计算包月套餐账单
//
// 计费逻辑：
// 1. 基础月费（固定）
// 2. 获取本周期使用量
// 3. 计算超额部分
// 4. 超额费用 = 超额量 × 超额费率
// 5. 总费用 = 基础月费 + 超额费用
func (e *TokenPlanEngine) Calculate(ctx context.Context, consumption *Consumption) (*BillingResult, error) {
	if consumption == nil {
		return nil, fmt.Errorf("consumption cannot be nil")
	}

	// 验证配置
	if e.MonthlyQuota <= 0 {
		return nil, fmt.Errorf("monthly_quota must be positive, got: %d", e.MonthlyQuota)
	}

	if e.BasePrice < 0 {
		return nil, fmt.Errorf("base_price cannot be negative, got: %d", e.BasePrice)
	}

	// 1. 基础月费（转换为主货币单位）
	baseFee := float64(e.BasePrice) / 100.0

	// 2. 获取本周期使用量
	// 2026-11-29 接线包 A-7（12h 审计 §三.A）整周期口径统一：超额对照的
	// MonthlyQuota 是**整个月度周期**的配额，配额管理器按 YYYY-MM 建键
	// （buildKey 只取 PeriodStart 的年月）。原降级路径在 GetUsage 失败时拿
	// **单批次** CreditsCharged 直接对照月配额——调度器按批调用时该值只是
	// 本批用量，系统性少开超额账单。
	// 现状口径（2026-11-29 审计晚轮订正注释虚报）：GetUsage 可用时读整周期
	// 键（billCycle，与 quota manager 建键同窗）＝主路径整周期口径成立；
	// GetUsage 失败时**无法**凭空取得周期内其它批次的量（quota manager 接口
	// 没有「读旧值再归并」的事务面），降级只能退回本批值对照月配额——
	// 该局限由 usage_source=fallback_batch 如实标注，供对账甄别与补账。
	// 彻底修法＝quota manager 增加「读-改-写归并」接口（登记待 owner）。
	period := TimePeriod{
		Start: consumption.PeriodStart,
		End:   consumption.PeriodEnd,
	}

	// 账单周期 = PeriodStart 所在的自然月（与 quota manager 建键口径一致）
	billCycle := TimePeriod{
		Start: time.Date(consumption.PeriodStart.Year(), consumption.PeriodStart.Month(), 1, 0, 0, 0, 0, consumption.PeriodStart.Location()),
		End:   billCycleEnd(consumption.PeriodStart),
	}

	var totalUsed int64
	usageSource := "quota_manager"
	if e.quotaManager != nil {
		usage, err := e.quotaManager.GetUsage(ctx, consumption.TenantID, billCycle)
		if err != nil {
			// 配额管理器失败：整周期口径下已知的最优近似 = 本批用量
			//（无法凭空取得周期内其它批次的量），如实标注降级来源。
			totalUsed = consumption.CreditsCharged
			usageSource = "fallback_batch"
		} else {
			totalUsed = usage.UsedQuota
			// Consumption 是「本计费批」时（批窗口 ≤ 账单周期），把本批用量
			// 合并进整周期累计，防止 GetUsage 里恰好没记到本批的窗口错位。
			//
			// ★★ L309 修正轮（2026-12-03）终审：★【保留 `本批 > 累计` 触发条件】、
			//    ★ 推翻同轮早前的「恒合并」草案 ★★
			//
			//	★ 恒合并草案被三条实测证伪：
			//	  ① TestTokenPlanEngine_RealWorldScenario 构造了【月底批结算】
			//	    形态——先记账 600 万再 Calculate 全周期批 ⇒ 累计已含本批 ⇒
			//	    恒合并 = 重复计（totalUsed 翻倍、假超额 720 元）。这不是测试
			//	    假象：它是 Calculate 作为「批结算器」的合法用法。
			//	  ② booster_pack stop 模式的预检 Block 直接以 Calculate 结果为准
			//	    ⇒ 假超额 = 误阻断生产流量（资金面相反方向的伤害）。
			//	  ③ A-7 的 usage_source 分流锚也建立在条件语义之上。
			//	★ 场景 3（预检请求粒度 + 并发窗口：累计含其它请求记账、本批没进
			//	  累计 ⇒ 本批 ≤ 累计 ⇒ 不合并 ⇒ 预判漏计单批）在【保守方向】：
			//	  预检是【超额预判】不是最终账单——完成侧 RecordUsage 按实际
			//	  用量记账，账单面不受影响；漏计只让预判晚一个批次触发。
			//	  ⇒ 登记为【已知精度局限】（预判保守、无资金损失、与 A-7 兼容），
			//	    不再向「恒合并」方向修。
			//	★ L308 的修复【本条件内的真合并】（原来是空操作）继续承重：
			//	  变异（合并臂退化回空操作）→ overage 臂红（L309 实测）。
			if isSubPeriod(period, billCycle) && consumption.CreditsCharged > usage.UsedQuota {
				// ★ `usage_source` 标签【保持 quota_manager】：它是两值判别式，
				//   下游按它分流（测试 A-7 断言）⇒ 合并细节走日志。
				totalUsed = usage.UsedQuota + consumption.CreditsCharged
				slog.Info("billing: merged batch usage into bill-cycle total",
					"tenant_id", consumption.TenantID,
					"bill_cycle_used", usage.UsedQuota,
					"batch_credits", consumption.CreditsCharged,
					"total_used", totalUsed)
			}
		}
	} else {
		// 无配额管理器，使用consumption数据
		totalUsed = consumption.CreditsCharged
		usageSource = "consumption"
	}

	// 3. 计算超额部分
	var overageAmount int64
	var overageFee float64

	if totalUsed > e.MonthlyQuota {
		overageAmount = totalUsed - e.MonthlyQuota
		overageFee = float64(overageAmount) * e.OverageRate / 100.0
	}

	// 4. 总费用
	totalAmount := baseFee + overageFee

	// 5. 构建账单明细
	breakdown := []LineItem{
		{
			Description: fmt.Sprintf("套餐月费 - %s", e.PlanName),
			Quantity:    1,
			UnitPrice:   baseFee,
			Amount:      baseFee,
			Category:    "base_fee",
		},
	}

	// 配额使用明细
	quotaUsageDesc := fmt.Sprintf("配额使用: %d / %d", totalUsed, e.MonthlyQuota)
	breakdown = append(breakdown, LineItem{
		Description: quotaUsageDesc,
		Quantity:    float64(totalUsed),
		UnitPrice:   0, // 套餐内免费
		Amount:      0,
		Category:    "quota_usage",
	})

	// 超额费用明细
	if overageAmount > 0 {
		breakdown = append(breakdown, LineItem{
			Description: fmt.Sprintf("超额使用: %d (超额费率: %.4f分/单位)", overageAmount, e.OverageRate),
			Quantity:    float64(overageAmount),
			UnitPrice:   e.OverageRate / 100.0,
			Amount:      overageFee,
			Category:    "overage",
		})
	}

	// 6. 构建结果
	result := &BillingResult{
		TotalAmount: totalAmount,
		Currency:    e.Currency,
		Breakdown:   breakdown,
		EngineName:  e.Name(),
		BillingMode: ModeTokenPlan,
		Metadata: map[string]interface{}{
			"plan_id":           e.PlanID,
			"plan_name":         e.PlanName,
			"monthly_quota":     e.MonthlyQuota,
			"total_used":        totalUsed,
			"usage_source":      usageSource,
			"overage_amount":    overageAmount,
			"base_fee":          baseFee,
			"overage_fee":       overageFee,
			"quota_remaining":   e.MonthlyQuota - totalUsed,
			"quota_utilization": float64(totalUsed) / float64(e.MonthlyQuota) * 100,
			"period_start":      consumption.PeriodStart.Format("2006-01-02"),
			"period_end":        consumption.PeriodEnd.Format("2006-01-02"),
		},
	}

	return result, nil
}

// Validate 验证计费配置
func (e *TokenPlanEngine) Validate(config *BillingConfig) error {
	if config == nil {
		return &ValidationError{Field: "config", Message: "config cannot be nil"}
	}

	if config.BillingMode != ModeTokenPlan {
		return &ValidationError{
			Field:   "billing_mode",
			Message: fmt.Sprintf("expected token_plan, got %s", config.BillingMode),
		}
	}

	// 验证PlanID
	if config.PlanID == nil || *config.PlanID <= 0 {
		return &ValidationError{
			Field:   "plan_id",
			Message: "plan_id is required and must be positive",
		}
	}

	// 验证EngineConfig中的必需字段
	requiredFields := []string{"monthly_quota", "base_price", "overage_rate"}
	for _, field := range requiredFields {
		if _, exists := config.EngineConfig[field]; !exists {
			return &ValidationError{
				Field:   field,
				Message: fmt.Sprintf("%s is required", field),
			}
		}
	}

	// 验证monthly_quota
	monthlyQuota, ok := config.EngineConfig["monthly_quota"].(float64)
	if !ok {
		return &ValidationError{
			Field:   "monthly_quota",
			Message: "monthly_quota must be a number",
		}
	}
	if monthlyQuota <= 0 {
		return &ValidationError{
			Field:   "monthly_quota",
			Message: fmt.Sprintf("monthly_quota must be positive, got %.0f", monthlyQuota),
		}
	}

	// 验证base_price
	basePrice, ok := config.EngineConfig["base_price"].(float64)
	if !ok {
		return &ValidationError{
			Field:   "base_price",
			Message: "base_price must be a number",
		}
	}
	if basePrice < 0 {
		return &ValidationError{
			Field:   "base_price",
			Message: fmt.Sprintf("base_price cannot be negative, got %.0f", basePrice),
		}
	}

	// 验证overage_rate
	overageRate, ok := config.EngineConfig["overage_rate"].(float64)
	if !ok {
		return &ValidationError{
			Field:   "overage_rate",
			Message: "overage_rate must be a number",
		}
	}
	if overageRate < 0 {
		return &ValidationError{
			Field:   "overage_rate",
			Message: fmt.Sprintf("overage_rate cannot be negative, got %.4f", overageRate),
		}
	}

	// 验证窗口配置（2026-12-03 套餐窗口轮）：window_quotas 在场 ⇒ 形状
	// 必须合法（管理面写配置时当场报错，而不是等数据面 fail-open 静默
	// 放行）。解析成功即合法（limit/policy 闭集校验都在 ParseWindowQuotas）。
	if _, ok := config.EngineConfig["window_quotas"]; ok {
		if _, err := ParseWindowQuotas(config.EngineConfig); err != nil {
			return &ValidationError{
				Field:   "window_quotas",
				Message: err.Error(),
			}
		}
	}

	return nil
}

// FromConfigTokenPlan 从配置创建套餐引擎
func FromConfigTokenPlan(config *BillingConfig, quotaManager QuotaManager) (*TokenPlanEngine, error) {
	if config == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}

	if config.PlanID == nil {
		return nil, fmt.Errorf("plan_id is required")
	}

	// 提取配置
	// 2026-11-29 接线包 A-6（12h 审计 §三.A）：坏配置（缺失/类型错）原样
	// 直断言会 panic 且发生在 Validate 之前——PAYG 的 FromConfig 带 ok 检查，
	// 这里对齐同款防御：先 ok 取值，失败返回显式错误。
	monthlyQuotaF, ok := config.EngineConfig["monthly_quota"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid config: monthly_quota must be a number, got %T", config.EngineConfig["monthly_quota"])
	}
	monthlyQuota := int64(monthlyQuotaF)

	basePriceF, ok := config.EngineConfig["base_price"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid config: base_price must be a number, got %T", config.EngineConfig["base_price"])
	}
	basePrice := int64(basePriceF)

	overageRate, ok := config.EngineConfig["overage_rate"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid config: overage_rate must be a number, got %T", config.EngineConfig["overage_rate"])
	}

	planName := "Standard Plan"
	if name, ok := config.EngineConfig["plan_name"].(string); ok {
		planName = name
	}

	currency := "CNY"
	if curr, ok := config.EngineConfig["currency"].(string); ok && curr != "" {
		currency = curr
	}

	engine := NewTokenPlanEngine(
		*config.PlanID,
		planName,
		monthlyQuota,
		basePrice,
		overageRate,
		currency,
		quotaManager,
	)

	// 验证配置
	if err := engine.Validate(config); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	// 窗口限额（five_hour / weekly，2026-12-03 套餐窗口轮）：
	// engine_config.window_quotas；未配置 = nil = 全部不限（零行为变化面）。
	// 坏配置返回显式 error（调用方 fail-open 放行）——与上面 A-6 的
	// ok-check 防御同纪律：配置错误不 panic、不静默。
	windows, err := ParseWindowQuotas(config.EngineConfig)
	if err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	engine.WindowQuotas = windows

	return engine, nil
}

// EstimateMonthlyBill 估算月度账单（用于展示给客户）
//
// 根据预估使用量计算账单，帮助客户选择合适的套餐。
func (e *TokenPlanEngine) EstimateMonthlyBill(estimatedUsage int64) *BillingResult {
	baseFee := float64(e.BasePrice) / 100.0

	var overageAmount int64
	var overageFee float64

	if estimatedUsage > e.MonthlyQuota {
		overageAmount = estimatedUsage - e.MonthlyQuota
		overageFee = float64(overageAmount) * e.OverageRate / 100.0
	}

	totalAmount := baseFee + overageFee

	breakdown := []LineItem{
		{
			Description: fmt.Sprintf("套餐月费 - %s", e.PlanName),
			Quantity:    1,
			UnitPrice:   baseFee,
			Amount:      baseFee,
			Category:    "base_fee",
		},
	}

	if overageAmount > 0 {
		breakdown = append(breakdown, LineItem{
			Description: fmt.Sprintf("预估超额: %d", overageAmount),
			Quantity:    float64(overageAmount),
			UnitPrice:   e.OverageRate / 100.0,
			Amount:      overageFee,
			Category:    "overage_estimate",
		})
	}

	return &BillingResult{
		TotalAmount: totalAmount,
		Currency:    e.Currency,
		Breakdown:   breakdown,
		EngineName:  e.Name(),
		BillingMode: ModeTokenPlan,
		Metadata: map[string]interface{}{
			"plan_id":           e.PlanID,
			"plan_name":         e.PlanName,
			"monthly_quota":     e.MonthlyQuota,
			"estimated_usage":   estimatedUsage,
			"estimated_overage": overageAmount,
			"quota_utilization": float64(estimatedUsage) / float64(e.MonthlyQuota) * 100,
			"is_estimate":       true,
		},
	}
}

// billCycleEnd 返回 t 所在自然月的月末最后一秒（与 quota manager 的
// getCurrentPeriod 建键窗口一致）。
func billCycleEnd(t time.Time) time.Time {
	start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return start.AddDate(0, 1, 0).Add(-time.Second)
}

// isSubPeriod 判定 a 是否完整落在 b 窗口内（a.Start ≥ b.Start 且 a.End ≤ b.End）。
func isSubPeriod(a, b TimePeriod) bool {
	return !a.Start.Before(b.Start) && !a.End.After(b.End)
}
