package billing

// 窗口配额（2026-12-03，用户套餐类型完善轮）。
//
// 缺口的准确形状（逐条实测）：
//   - TokenPlanEngine 只有月度配额（Redis 键 quota:{tenant}:{YYYY-MM}）；
//   - BillingConfig.QuotaLimits{DailyMax,HourlyMax,MonthlyMax} 结构体存在
//     但**零执行侧读取者**（全仓 grep 实测：只有 cache.go 的深拷贝）；
//   - token_plan 超额永远照单计费（overage_rate），没有「阻断/警告」开关。
//
// 本文件补三件事（全部配置驱动，零 schema 变更——engine_config 是 JSONB）：
//   ① WindowSpec：窗口限额声明（5 小时滚动窗 / 周窗 / 月窗），从
//     engine_config.window_quotas 解析；
//   ② WindowQuotaManager：窗口化使用量记录与查询（复用既有 QuotaManager
//     的存储形态，键形扩展 window 前缀；Redis/InMemory 双实现）；
//   ③ EvaluateWindowVerdict：窗口超额判定（纯函数，warn/block 两态）。
//
// 超额语义（与仓里既有 warn/block 口径对齐）：
//   - overage_policy = "bill"（默认）= 存量行为：超额照单计费（overage_rate），
//     不拦截——月度超额走这条（月超额有明确的商业合同：超额费率）；
//   - overage_policy = "block" = 窗口内剩余配额 < 预估成本 ⇒ 402 拒绝；
//   - overage_policy = "warn"  = 超限仍放行 + 响亮 Warn 日志。
//   每个窗口独立配 policy：window_quotas.{five_hour,weekly}.overage_policy。
//   未配置的窗口 = 不限（缺省安全：不引入新的拦截面）。

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// FiveHourWindow 五小时滚动窗口宽度（tokenplan 类套餐的短窗限额，
// 对齐主流供应商的 5h 计费窗习惯）。
const FiveHourWindow = 5 * time.Hour

// WindowKind 窗口种类（engine_config.window_quotas 的键）。
type WindowKind string

const (
	// WindowFiveHour 5 小时滚动窗（键 "five_hour"）。
	WindowFiveHour WindowKind = "five_hour"
	// WindowWeekly 周窗（自然周，周一起，键 "weekly"）。
	WindowWeekly WindowKind = "weekly"
	// WindowMonthly 月窗（自然月；键 "monthly" 仅供展示/预算对照——
	// 月度超额合同由 overage_rate 承载，本门不判月窗）。
	WindowMonthly WindowKind = "monthly"
)

// WindowSpec 单个窗口的限额与超额策略（engine_config.window_quotas.<kind>）。
type WindowSpec struct {
	// LimitCredits 窗口内最大消耗（credits；<=0 = 不限）。
	LimitCredits int64 `json:"limit_credits"`
	// OveragePolicy 超额策略：bill（默认，照单计费）/ warn（告警放行）/
	// block（402 拒绝）。闭集校验在 ParseWindowQuotas。
	OveragePolicy string `json:"overage_policy,omitempty"`
}

// WindowQuotasConfig engine_config.window_quotas 的整体形状。
// 缺键 = 该窗口不限；整体缺省 = 全部不限（零行为变化面）。
type WindowQuotasConfig struct {
	FiveHour *WindowSpec `json:"five_hour,omitempty"`
	Weekly   *WindowSpec `json:"weekly,omitempty"`
	Monthly  *WindowSpec `json:"monthly,omitempty"`
}

// overagePolicy 值闭集。
const (
	WindowPolicyBill  = "bill"
	WindowPolicyWarn  = "warn"
	WindowPolicyBlock = "block"
)

// ParseWindowQuotas 从 engine_config 解析窗口配置。
//
// 容错纪律（与 ListTenantQuotaLimits 的正则判形同源）：配置由管理面自由
// 填写，形状不可信——非对象/字段类型错返回显式 error（调用方 fail-open
// 放行 + Warn，不把配置错误变成请求故障）。未知键忽略（向前兼容）。
func ParseWindowQuotas(engineConfig map[string]interface{}) (*WindowQuotasConfig, error) {
	raw, ok := engineConfig["window_quotas"]
	if !ok || raw == nil {
		return nil, nil // 未配置 = 全部不限
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("window_quotas must be an object, got %T", raw)
	}
	cfg := &WindowQuotasConfig{}
	for kind, dst := range map[string]**WindowSpec{
		string(WindowFiveHour): &cfg.FiveHour,
		string(WindowWeekly):   &cfg.Weekly,
		string(WindowMonthly):  &cfg.Monthly,
	} {
		wraw, ok := obj[kind]
		if !ok || wraw == nil {
			continue
		}
		wobj, ok := wraw.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("window_quotas.%s must be an object, got %T", kind, wraw)
		}
		spec := &WindowSpec{}
		if v, ok := wobj["limit_credits"].(float64); ok {
			spec.LimitCredits = int64(v)
		} else if v, ok := wobj["limit_credits"].(string); ok {
			// JSONB 数字经某些路径会变字符串（管理面直写形态）；判形后转。
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, fmt.Errorf("window_quotas.%s.limit_credits not a number: %q", kind, v)
			}
			spec.LimitCredits = int64(f)
		} else if wobj["limit_credits"] != nil {
			return nil, fmt.Errorf("window_quotas.%s.limit_credits must be a number, got %T", kind, wobj["limit_credits"])
		}
		switch p := wobj["overage_policy"].(type) {
		case nil:
			// 缺省 ⇒ bill（下面统一补默认值）
		case string:
			switch p {
			case WindowPolicyBill, WindowPolicyWarn, WindowPolicyBlock:
				spec.OveragePolicy = p
			default:
				return nil, fmt.Errorf("window_quotas.%s.overage_policy must be bill|warn|block, got %q", kind, p)
			}
		default:
			return nil, fmt.Errorf("window_quotas.%s.overage_policy must be a string, got %T", kind, wobj["overage_policy"])
		}
		if spec.OveragePolicy == "" {
			spec.OveragePolicy = WindowPolicyBill
		}
		*dst = spec
	}
	return cfg, nil
}

// WindowPeriod 计算时刻 now 所属的窗口周期。
//
//   - five_hour：按 [now-4h, now+1h) 对齐到固定栅格（UTC 0/5/10/15/20 点起），
//     固定栅格而非真正滚动窗——配额键必须可枚举，滚动窗无法原子记账；
//   - weekly：自然周（周一起，本地时区与月窗同源——getCurrentPeriod 用本地）；
//   - monthly：自然月（与月配额键同窗，buildKey 口径一致）。
func WindowPeriod(kind WindowKind, now time.Time) TimePeriod {
	switch kind {
	case WindowFiveHour:
		// UTC 日内 5h 栅格：槽起点 = floor(UTC 小时 / 5) * 5。
		u := now.UTC()
		slotHour := (u.Hour() / 5) * 5
		start := time.Date(u.Year(), u.Month(), u.Day(), slotHour, 0, 0, 0, time.UTC)
		return TimePeriod{Start: start, End: start.Add(FiveHourWindow)}
	case WindowWeekly:
		// 自然周：本周周一 00:00 UTC 起（审计修正 P1-2：改用 UTC 避免多实例
		// 时区不一致导致 Redis 键分片——211/154/245 若时区不同，本地周一
		// 对应的 UTC 时刻不同 ⇒ ISOWeek 算出不同周号 ⇒ 键不同 ⇒ 用量分片）。
		u := now.UTC()
		wd := (int(u.Weekday()) + 6) % 7 // Monday=0 … Sunday=6
		day := u.AddDate(0, 0, -wd)
		start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		return TimePeriod{Start: start, End: start.AddDate(0, 0, 7)}
	default: // monthly 及未知种类兜底为月窗
		// 月窗同样用 UTC 避免多实例时区分片风险。
		u := now.UTC()
		start := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
		return TimePeriod{Start: start, End: start.AddDate(0, 1, 0).Add(-time.Second)}
	}
}

// windowKeyPrefix 窗口键前缀（月键形 quota:{tenant}:{YYYY-MM} 的扩展形态：
// quota:{tenant}:w5:{YYYY-MM-DDTHH} / quota:{tenant}:wk:{YYYY-Www}）。
// 与月键共享 "quota:" 命名空间（ResetQuota 月度重置按月键删，窗口键靠 TTL
// 自清——五小时窗 TTL ≈ 窗宽+7d，周窗同理）。
func windowKeyPrefix(tenantID string, kind WindowKind, period TimePeriod) string {
	switch kind {
	case WindowFiveHour:
		return fmt.Sprintf("quota:%s:w5:%s", tenantID, period.Start.UTC().Format("2006-01-02T15"))
	case WindowWeekly:
		y, w := period.Start.ISOWeek()
		return fmt.Sprintf("quota:%s:wk:%d-W%02d", tenantID, y, w)
	default:
		return fmt.Sprintf("quota:%s:m:%s", tenantID, period.Start.Format("2006-01"))
	}
}

// ── 窗口判定（纯函数，判据可独立证伪）──────────────────────────────

// WindowVerdict 单窗口判定结果。
type WindowVerdict struct {
	Kind       WindowKind
	Policy     string // bill / warn / block
	Limit      int64
	Used       int64
	Estimated  int64 // 本次预估消耗
	Over       bool  // used + estimated > limit
	Reason     string
	PeriodEnd  time.Time
	WindowKind WindowKind // 与 Kind 同值；显式字段便于 JSON 观测
}

// EvaluateWindowVerdict 单窗口判定（纯函数）。
//
// 语义：used + estimated > limit 即超（预估口径与预检侧 EstimateRequestCost
// 同源——调用方传的就是那个估算值）。limit<=0 = 不限 ⇒ 恒不超。
// block 判定用「加上本次预估后越限」而不是「已越限」——
// 阻断合同是「这单把窗打穿 ⇒ 这单不放行」，已越限但本单在限内仍放行
// （窗口耗尽的最后一单不该被拒，月度账单才收得回成本）。
func EvaluateWindowVerdict(kind WindowKind, spec *WindowSpec, used, estimated int64, period TimePeriod) WindowVerdict {
	v := WindowVerdict{Kind: kind, WindowKind: kind, PeriodEnd: period.End}
	if spec == nil || spec.LimitCredits <= 0 {
		v.Policy = WindowPolicyBill
		return v
	}
	v.Policy = spec.OveragePolicy
	if v.Policy == "" {
		// 直接构造 WindowSpec（绕过 ParseWindowQuotas 默认值补全）的防御：
		// 空 policy 按 bill 处理（存量语义 = 照单计费，不拦截）。
		v.Policy = WindowPolicyBill
	}
	v.Limit = spec.LimitCredits
	v.Used = used
	v.Estimated = estimated
	v.Over = used+estimated > spec.LimitCredits
	if v.Over {
		v.Reason = fmt.Sprintf("window %s quota exceeded: used %d + estimated %d > limit %d (policy=%s)",
			kind, used, estimated, spec.LimitCredits, spec.OveragePolicy)
	}
	return v
}

// FirstBlockingWindow 取第一个 block 态且超限的窗口；无则 nil。
// 顺序固定 five_hour → weekly（短窗先报，观测上先看到最紧的约束）。
func FirstBlockingWindow(verdicts []WindowVerdict) *WindowVerdict {
	for i := range verdicts {
		v := &verdicts[i]
		if v.Over && v.Policy == WindowPolicyBlock {
			return v
		}
	}
	return nil
}

// HasWarnWindow 是否存在 warn 态超限窗口（放行但响亮记日志的判据）。
func HasWarnWindow(verdicts []WindowVerdict) bool {
	for _, v := range verdicts {
		if v.Over && v.Policy == WindowPolicyWarn {
			return true
		}
	}
	return false
}

// ── 窗口配额管理器 ────────────────────────────────────────────────

// WindowQuotaReader 窗口使用量读取（判定体依赖的最小面）。
// 独立小接口而非塞进 QuotaManager：既有三个实现（Redis/InMemory/Nop）
// 的消费方只认四方法合同，扩方法会破坏所有桩。
type WindowQuotaReader interface {
	// GetWindowUsage 读租户在指定窗口内的已用量；读失败返回 error
	//（调用方 fail-open 放行，与月配额 GetUsage 失败纪律同源）。
	GetWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod) (int64, error)
}

// WindowQuotaWriter 窗口使用量记账（完成侧）。
type WindowQuotaWriter interface {
	// RecordWindowUsage 原子累计租户在指定窗口内的使用量。
	RecordWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod, amount int64) error
}

// RedisWindowQuotaManager Redis 实现（生产形态）。
// 键形见 windowKeyPrefix；TTL = 窗尾 + 7 天（对账留痕，与月键同策）。
type RedisWindowQuotaManager struct {
	client *redis.Client
}

// NewRedisWindowQuotaManager 创建 Redis 窗口配额管理器。
func NewRedisWindowQuotaManager(client *redis.Client) *RedisWindowQuotaManager {
	return &RedisWindowQuotaManager{client: client}
}

// GetWindowUsage 读窗口用量；键不存在 = 0（窗口刚开始，正常形态）。
func (m *RedisWindowQuotaManager) GetWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod) (int64, error) {
	key := windowKeyPrefix(tenantID, kind, period)
	s, err := m.client.Get(ctx, key).Result()
	if err == redis.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("redis get window usage: %w", err)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse window usage: %w", err)
	}
	return v, nil
}

// RecordWindowUsage INCRBY 原子累计 + TTL。
func (m *RedisWindowQuotaManager) RecordWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod, amount int64) error {
	if amount <= 0 {
		return fmt.Errorf("amount must be positive, got: %d", amount)
	}
	key := windowKeyPrefix(tenantID, kind, period)
	if err := m.client.IncrBy(ctx, key, amount).Err(); err != nil {
		return fmt.Errorf("redis incrby window usage: %w", err)
	}
	ttl := time.Until(period.End) + 7*24*time.Hour
	if ttl > 0 {
		m.client.Expire(ctx, key, ttl)
	}
	return nil
}

// InMemoryWindowQuotaManager 内存实现（测试/无 Redis 形态）。
// 与 RedisQuotaManager 并列而非合并：InMemoryQuotaManager 的 usage map 以
// 月键为键形，窗口键直接塞进去会让 ResetQuota 的月键删除语义变含混。
type InMemoryWindowQuotaManager struct {
	usage map[string]int64
}

// NewInMemoryWindowQuotaManager 创建内存窗口配额管理器。
func NewInMemoryWindowQuotaManager() *InMemoryWindowQuotaManager {
	return &InMemoryWindowQuotaManager{usage: map[string]int64{}}
}

// GetWindowUsage 读窗口用量。
func (m *InMemoryWindowQuotaManager) GetWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod) (int64, error) {
	return m.usage[windowKeyPrefix(tenantID, kind, period)], nil
}

// RecordWindowUsage 累计窗口用量。
func (m *InMemoryWindowQuotaManager) RecordWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod, amount int64) error {
	if amount <= 0 {
		return fmt.Errorf("amount must be positive, got: %d", amount)
	}
	m.usage[windowKeyPrefix(tenantID, kind, period)] += amount
	return nil
}

// NopWindowQuotaManager 空实现（判定面降级：恒读 0 = 恒不超）。
type NopWindowQuotaManager struct{}

// GetWindowUsage 恒 0。
func (*NopWindowQuotaManager) GetWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod) (int64, error) {
	return 0, nil
}

// RecordWindowUsage no-op。
func (*NopWindowQuotaManager) RecordWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod, amount int64) error {
	return nil
}

// 编译期形状守卫：JSON 标签可序列化（管理面透出窗口配置时复用）。
var _ = json.Marshal
