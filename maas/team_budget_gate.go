package maas

// 团队月度预算执行门（W2-Q2，迁移 055-058）。
//
// 复用 996 的 enforcement_mode ∈ {warn, hard} 执行开关，但聚合粒度改为团队：
//   warn（默认）= 仅告警不拦截；
//   hard        = 当月团队花费达 monthly_limit_credits × cents_per_credit ⇒ 429
//
// ★ 接线现状（2027-01-02 核实，订正 2026-11-23 旧登记「尚未接线/零调用点」）：
//
//	CheckTeamMonthlyBudget 已于 2026-11-28 `e80f7b5d6f` 接入四个协议面
//	（domains/streaming/handler.go:2741 / responses.go:401 / messages.go:357 /
//	audio_service.go:1521，KeyInfo.TeamID 非 nil 且 > 0 时调用）及管理面只读
//	预览（admin/team_handlers.go GET /api/admin/teams/budget）；
//	写入/读取链已通：createKey 写 api_keys.team_id（admin/keys.go），
//	KeyInfo.TeamID 由 domains/authentication 的密钥同步与懒加载查询填充；
//	四面源码门：domains/streaming/tiered_exemption_wiring_test.go
//	TestTeamBudgetGateWiredToFourSurfaces（2027-01-02 实测 PASS）。
//	★ 仍未核实/待 owner 裁决：① 211 等部署库是否已应用 055-058 迁移并配置
//	团队预算；② DB 错误时四个调用点当前一律 fail-open 放行，未按
//	CheckTeamMonthlyBudget 下方注释声明的「Mode==hard 调用方 fail-closed」
//	区分（租户门在 Mode==hard 时确为 503）——是否改 fail-closed 属策略变更。
//
// ★ 口径（2026-11-23 审计轮**订正**了原注释的错误声明）：
//
//	原注释写「花费与租户预算门同源 …… 同一换算，禁止另起聚合」——
//	这句话**不成立**：租户门读的是 maas_credit_consumption_buckets，
//	而该表**只有租户粒度**（PK(tenant_id, bucket_start)），
//	**没有 api_key_id、也没有 period_start** ⇒
//	  ① 按「api_keys.team_id 聚合 buckets」在真实 schema 上**跑不起来**
//	     （SQLSTATE 42703 column does not exist）；
//	  ② 即使把列名改对，租户粒度的 buckets 也**无法拆出团队粒度**——
//	     那样做会把**整个租户**的消费记到每个团队头上，比不实现更危险。
//	⇒ 因此团队真源改用 **usage_facts**（537）：
//	   唯一同时具备「按 key 归因」与「credits 计费」的真源；
//	   domains/stats/reconciliation.go:42 自称 usage_facts 为 source of truth；
//	   写侧 cmd/gateway/main.go 把 keyInfo.ID 落进 api_key_id，
//	   domains/stats/inbox_consumer.go:507 落进 usage_facts。
//
//	与租户门**仍然同源的部分**（这三项才是「不能打架」的真实含义）：
//	  ① 换算单位相同：credits × cents_per_credit（AmountCentsFromCredits）；
//	  ② 窗口定义相同：UTC 自然月，半开区间 [月初, 次月初)；
//	  ③ 口径由同一套勾稽覆盖：usage_facts ↔ stats_usage_daily（stats 对账），
//	     buckets ↔ bill（maas 三方勾稽）。
//	★ **不同的部分（必须如实知道，不是缺陷）**：两张表是两个事实源，
//	  团队门读 usage_facts、租户门读 buckets ⇒ 同一笔消费在两侧的可见性
//	  取决于各自事实源的完整性（例如 usage_facts 的 api_key_id 为 NULL
//	  ⇒ 该笔消费**不计入任何团队**；这与「未归因的请求不属于任何团队」一致）。
//
// 团队预算聚合范围：api_keys.team_id = ? 的所有 keys 的消耗。
// 个人 key（team_id IS NULL）不计入任何团队预算。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// TeamBudgetVerdict 团队月度预算判决
type TeamBudgetVerdict struct {
	TeamID              int64  // 团队 ID
	EnforcementMode     string // warn/hard
	MonthlyLimitCredits int64  // 月度预算额度（credits）
	SpentCredits        int64  // 已花费（credits）
	SpentCents          int64  // 已花费（cents，用于展示）
	Over                bool   // 是否超限
}

// TeamBudgetCheckError 团队预算检查错误（DB 故障等）
type TeamBudgetCheckError struct {
	Mode string // warn/hard（用于调用方决定 fail-open 或 fail-closed）
	Err  error
}

func (e *TeamBudgetCheckError) Error() string {
	return fmt.Sprintf("team budget check failed (mode=%s): %v", e.Mode, e.Err)
}

func (e *TeamBudgetCheckError) Unwrap() error {
	return e.Err
}

// CheckTeamMonthlyBudget 检查团队月度预算
//
// 输入：teamID（团队 ID）
// 输出：
//   - (*TeamBudgetVerdict, nil)：预算判决成功
//     verdict.EnforcementMode == hard 且 verdict.Over ⇒ 调用方拦 429；
//   - (nil, nil)：未配置团队预算 或 teamID 无效；
//   - (nil, *TeamBudgetCheckError)：DB 故障等
//     ★ 2027-01-02 核实：原声明「Mode==hard 时调用方 fail-closed（与租户预算门
//     同纪律）」与现有调用点不一致——四个协议面对任何 err 都 fail-open 放行
//     并记日志，未按 Mode 区分（是否改 fail-closed 待 owner 裁决；
//     若改，注意 Mode 只在「预算行读到、聚合花费失败」时才等于 hard，
//     预算行查询失败时 Mode==""）。Mode=="" 与 warn 模式故障由调用方吞掉 +
//     响亮记日志。
func (s *Service) CheckTeamMonthlyBudget(ctx context.Context, teamID int64) (*TeamBudgetVerdict, error) {
	if !s.Enabled() || teamID <= 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// 往返 1：团队预算行 + 换算率（maas_settings 单行表 LEFT JOIN）
	var limitCredits float64 // 用 float64 接收 numeric(20,6)
	var mode string
	var centsPerCredit float64
	err := s.pool.QueryRow(ctx, `
		SELECT tb.monthly_limit_credits,
		       COALESCE(NULLIF(tb.enforcement_mode, ''), $2),
		       COALESCE(ms.cents_per_credit::float8, 0)
		  FROM team_budgets tb
		  LEFT JOIN maas_settings ms ON ms.id = 1
		 WHERE tb.team_id = $1
	`, teamID, BudgetEnforcementWarn).Scan(&limitCredits, &mode, &centsPerCredit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // 未配置预算 —— 不是 0 预算，也不是故障
	}
	if err != nil {
		return nil, &TeamBudgetCheckError{Mode: "", Err: fmt.Errorf("query team budget: %w", err)}
	}
	if limitCredits <= 0 {
		return nil, nil // 0 或负数 = 不设预算
	}

	// 往返 2：本月团队花费 —— 聚合该团队所有 API keys 的消耗
	// （与 sumPeriodConsumption 同口径，但按 team_id 聚合）
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	monthEnd := monthStart.AddDate(0, 1, 0)

	teamCredits, err := s.sumTeamPeriodConsumption(ctx, teamID, monthStart, monthEnd)
	if err != nil {
		return nil, &TeamBudgetCheckError{Mode: mode, Err: fmt.Errorf("sum team month consumption: %w", err)}
	}

	return evaluateTeamMonthlyBudget(teamID, mode, int64(limitCredits), teamCredits, centsPerCredit), nil
}

// sumTeamPeriodConsumption 聚合团队在指定时间段的消耗（credits）
//
// 真源＝usage_facts（537）。★ **不是** maas_credit_consumption_buckets：
// 后者只有租户粒度（tenant_id, bucket_start），没有 api_key_id 也没有
// period_start，按团队聚合在真实 schema 上跑不起来（42703），
// 且即使改对列名也只能得到「整个租户」的消费。
//
// 口径三件（与租户门同源的部分）：单位=credits、窗口=[start,end) 半开、换算同函数。
// 归属：api_key_id → api_keys.id → api_keys.team_id。
// ★ 跨租户防串：额外要求 ak.tenant_id = t.tenant_id（键与其所属团队必须同租户），
//
//	否则一个挂在别租户团队下的 key 会把消费串进本团队预算。
//
// ★ 未归因消费（api_key_id IS NULL）不计入任何团队——INNER JOIN 天然排除。
func (s *Service) sumTeamPeriodConsumption(ctx context.Context, teamID int64, start, end time.Time) (int64, error) {
	var totalCredits int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(f.credits_charged), 0)
		  FROM usage_facts f
		  JOIN api_keys ak ON ak.id = f.api_key_id
		  JOIN teams t     ON t.id = ak.team_id
		 WHERE t.id = $1
		   AND ak.tenant_id = t.tenant_id
		   AND f.occurred_at >= $2
		   AND f.occurred_at < $3
	`, teamID, start, end).Scan(&totalCredits)
	if err != nil {
		return 0, fmt.Errorf("sum team consumption from usage_facts: %w", err)
	}
	return totalCredits, nil
}

// evaluateTeamMonthlyBudget 团队月度预算判决算术（纯函数）
// limitCredits > 0 由调用方保证（0/负数预算在上游已短路）
func evaluateTeamMonthlyBudget(teamID int64, mode string, limitCredits, spentCredits int64, centsPerCredit float64) *TeamBudgetVerdict {
	spentCents := AmountCentsFromCredits(spentCredits, centsPerCredit)
	limitCents := AmountCentsFromCredits(limitCredits, centsPerCredit)

	v := &TeamBudgetVerdict{
		TeamID:              teamID,
		EnforcementMode:     mode,
		MonthlyLimitCredits: limitCredits,
		SpentCredits:        spentCredits,
		SpentCents:          spentCents,
	}
	v.Over = spentCents >= limitCents
	return v
}
