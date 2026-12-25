package maas

// 周期性额度（2026-12-23 管理台三级额度与用量轮）。
//
// 与 tenant 级 window_quotas（token_plan 专属、配置在 billing_configs.engine_config）
// 的区别：本表对 tenant / org / user 三级通用，独立表 period_quota_policies，
// 支持 daily / weekly（周一起，UTC）/ monthly（自然月，UTC）三类自然周期，
// 由管理面「额度与用量」tab 统一读写，并在数据面预检中按超限策略
// warn（放行 + 告警）/ block（402 拒绝）执行。
//
// 口径：
//   - limit_credits <= 0 视为不限（跳过判定）；周期用量取 usage_facts.credits_charged 之和；
//   - 预检 fail-open：表不存在（未迁移）/ 查询失败 ⇒ 不拦截（与既有余额预检同纪律）；
//   - 每个生效层级只扫一次最长的适用窗口，下一次预检即可看见已提交的终态。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PeriodWindow 计算周期窗口 [start, end)（UTC）。
// 支持 daily / weekly（周一起）/ monthly（自然月）。
func PeriodWindow(period string, now time.Time) (start, end time.Time, ok bool) {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch period {
	case "daily":
		return day, day.AddDate(0, 0, 1), true
	case "weekly":
		offset := (int(day.Weekday()) + 6) % 7 // Monday=0
		start = day.AddDate(0, 0, -offset)
		return start, start.AddDate(0, 0, 7), true
	case "monthly":
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		return start, start.AddDate(0, 1, 0), true
	default:
		return time.Time{}, time.Time{}, false
	}
}

// periodQuotaRule 一条启用的周期额度规则。
type periodQuotaRule struct {
	Scope         string
	SubjectKey    string
	Period        string
	LimitCredits  int64
	OveragePolicy string
}

// preCheckPeriodQuotas 对给定的 tenant/org/user 主体按 租户→组织→用户 顺序
// 叠加检查周期额度。任一规则 overage_policy=block 且（已用+预估）超过限额
// ⇒ 返回 Allow=false 的决策；否则若任一规则超限且 policy=warn ⇒ 返回
// Allow=true/Policy=warn 的决策；都没有触发 ⇒ 返回 nil（不改变既有判定）。
//
// orgID/userID 传 0 表示该级不检查（例如租户级预检只查 tenant）。
func (s *Service) preCheckPeriodQuotas(ctx context.Context, tenantID string, orgID, userID int, includeTenant bool, requestID string, estimatedCostCredits int64) *BillingDecision {
	if !s.Enabled() || strings.TrimSpace(tenantID) == "" {
		return nil
	}

	var keys []string
	scopes := make([]string, 0, 3)
	if includeTenant {
		scopes = append(scopes, "tenant")
		keys = append(keys, tenantID)
	}
	if orgID > 0 {
		scopes = append(scopes, "org")
		keys = append(keys, strconv.Itoa(orgID))
	}
	if userID > 0 {
		scopes = append(scopes, "user")
		keys = append(keys, strconv.Itoa(userID))
	}
	if len(keys) == 0 {
		return nil
	}

	rules, err := loadPeriodQuotaRules(ctx, s.pool, scopes, keys, false)
	if err != nil {
		if isUndefinedTableErr(err) {
			// 迁移尚未应用 ⇒ 无周期额度配置（debug 即可，避免刷屏）。
			slog.Debug("period quota table absent, skip period quota precheck", "error", err)
		} else {
			slog.Warn("period quota rules query failed, fail-open", "error", err)
		}
		return nil
	}
	if len(rules) == 0 {
		return nil
	}

	if requestID != "" && hasBlockingQuota(rules) {
		d, err := s.reservePeriodQuota(ctx, tenantID, orgID, userID, scopes, keys, requestID, estimatedCostCredits)
		if err == nil {
			return d
		}
		// During a rolling upgrade the reservations table may not yet
		// exist. Continue to enforce the existing committed-usage check.
		slog.Warn("period quota reservation unavailable, checking committed usage",
			"request_id", requestID, "error", err)
	}
	return s.evaluatePeriodRules(ctx, s.pool, rules, tenantID, orgID, userID, requestID, estimatedCostCredits, time.Now().UTC(), false)
}

type quotaUsageReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Service) evaluatePeriodRules(ctx context.Context, db quotaUsageReader, rules []periodQuotaRule,
	tenantID string, orgID, userID int, requestID string, estimatedCostCredits int64, now time.Time, includePending bool) *BillingDecision {
	var err error
	periods := make(map[string][]string)
	for _, rule := range rules {
		if rule.LimitCredits > 0 && rule.enabledPeriod() {
			periods[rule.Scope] = append(periods[rule.Scope], rule.Period)
		}
	}
	var warnDecision *BillingDecision
	usage := make(map[string]map[string]int64)
	for _, rule := range rules {
		if rule.LimitCredits <= 0 || !rule.enabledPeriod() {
			continue
		}
		usedByPeriod, loaded := usage[rule.Scope]
		if !loaded {
			var orgFilter int
			if rule.Scope == "org" {
				orgFilter = orgID
			}
			pending := ""
			if includePending {
				pending = requestID
			}
			usedByPeriod, err = readPeriodQuotaUsage(ctx, db, rule.Scope, tenantID, orgFilter, userID, periods[rule.Scope], now, pending)
			if err != nil {
				slog.Warn("period quota usage query failed, fail-open",
					"request_id", requestID, "scope", rule.Scope, "subject", rule.SubjectKey, "error", err)
			}
			usage[rule.Scope] = usedByPeriod
		}
		used, ok := usedByPeriod[rule.Period]
		// Audio may have no cost estimate. An exhausted period still blocks.
		// Subtraction also avoids wrapping a large estimate + usage.
		if !ok || (used < rule.LimitCredits && estimatedCostCredits <= rule.LimitCredits-max(used, 0)) {
			continue
		}
		decision := &BillingDecision{
			Allow:         rule.OveragePolicy != "block",
			Policy:        rule.OveragePolicy,
			EstimatedCost: estimatedCostCredits,
			Reason: fmt.Sprintf("period quota exceeded (scope=%s period=%s used=%d estimated=%d limit=%d policy=%s)",
				rule.Scope, rule.Period, used, estimatedCostCredits, rule.LimitCredits, rule.OveragePolicy),
		}
		if rule.OveragePolicy == "block" {
			_, end, _ := PeriodWindow(rule.Period, now)
			decision.PeriodQuota = &PeriodQuotaWindow{Scope: rule.Scope, Period: rule.Period, ResetsAt: end}
			s.auditPeriodQuotaBlocked(rule, used, estimatedCostCredits)
			return decision
		}
		// Several rules may fire in a single scope. Log each rule, but count
		// the final decision just once, after the wallet check.
		s.auditPeriodQuotaBlocked(rule, used, estimatedCostCredits)
		if warnDecision == nil {
			warnDecision = decision
			warnDecision.periodWarnings = make(map[string]string)
		}
		if _, seen := warnDecision.periodWarnings[rule.Scope]; !seen {
			warnDecision.periodWarnings[rule.Scope] = decision.Reason
		}
	}
	return warnDecision
}

func (r periodQuotaRule) enabledPeriod() bool {
	switch r.Period {
	case "daily", "weekly", "monthly":
		return true
	default:
		return false
	}
}

func (s *Service) auditPeriodQuotaBlocked(rule periodQuotaRule, used, estimated int64) {
	slog.Warn("period quota exceeded",
		"scope", rule.Scope, "subject", rule.SubjectKey, "period", rule.Period,
		"used", used, "estimated", estimated, "limit", rule.LimitCredits,
		"policy", rule.OveragePolicy)
}

// loadPeriodQuotaRules 读取一级或多级主体的启用规则。
func loadPeriodQuotaRules(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, scopes, keys []string, lock bool) ([]periodQuotaRule, error) {
	var conds []string
	var args []any
	for i := range scopes {
		args = append(args, scopes[i], keys[i])
		conds = append(conds, fmt.Sprintf("(scope = $%d AND subject_key = $%d)", len(args)-1, len(args)))
	}
	query := `SELECT scope, subject_key, period, limit_credits, overage_policy
		FROM period_quota_policies
		WHERE enabled AND limit_credits > 0 AND (` + strings.Join(conds, " OR ") + `)
        ORDER BY CASE scope WHEN 'tenant' THEN 1 WHEN 'org' THEN 2 ELSE 3 END,
                 CASE period WHEN 'daily' THEN 1 WHEN 'weekly' THEN 2 ELSE 3 END`
	if lock {
		query += " FOR UPDATE"
	}
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []periodQuotaRule
	for rows.Next() {
		var r periodQuotaRule
		if err := rows.Scan(&r.Scope, &r.SubjectKey, &r.Period, &r.LimitCredits, &r.OveragePolicy); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// One historical owner per terminal request. The end_user_id field is
// supplied by the client and is not the billing account. Prefer a posting
// over the current key, and never let a recreated username inherit usage.
const usagePostingBase = `
 LEFT JOIN LATERAL (
  SELECT max(NULLIF(e.owner_user,'')) AS owner_name,
    COALESCE(max(substring(e.note FROM '^org_id:([0-9]+)$')) FILTER (WHERE e.pool='org_wallet'),
             max(NULLIF(e.detail->>'org_id',''))) AS org_id,
    COALESCE(max(substring(e.note FROM '^user_id:([1-9][0-9]{0,17})$')) FILTER (WHERE e.pool='user_wallet'),
             max(substring(e.detail->>'settlement_user_id' FROM '^([1-9][0-9]{0,17})$')))::bigint AS user_id
  FROM credit_ledger_with_current_month e
  WHERE e.tenant_id=f.tenant_id AND e.ref_type='request'
   AND e.ref_id=f.request_id AND e.entry_type='consume'`
const UsagePostingSQL = usagePostingBase + " ) posting ON true\n"
const UsageOrgSQL = `COALESCE(NULLIF(m.org_id,''),posting.org_id,'')`
const UsageOwnerSQL = `COALESCE(NULLIF(m.api_key_owner_user,''),NULLIF(m.owner_user,''),posting.owner_name,k.owner_user)`
const UsageAccountSQL = `
 LEFT JOIN api_keys k ON k.id=f.api_key_id AND k.tenant_id=f.tenant_id
 LEFT JOIN users u ON u.tenant_id=f.tenant_id AND u.username=` + UsageOwnerSQL + `
    AND CASE WHEN posting.user_id IS NOT NULL THEN u.id=posting.user_id
             ELSE u.created_at IS NULL OR u.created_at<=f.occurred_at END
`

// ReadPeriodQuotaUsage is shared by the gateway and the admin quota panel.
// Snapshot ownership survives key reassignment and organization transfers.
// For user scope a positive orgID additionally restricts the historical
// view of an org administrator. A user's own policy covers all their usage.
func ReadPeriodQuotaUsage(ctx context.Context, db quotaUsageReader, scope, tenantID string, orgID, userID int, periods []string, now time.Time) (map[string]int64, error) {
	return readPeriodQuotaUsage(ctx, db, scope, tenantID, orgID, userID, periods, now, "")
}

func readPeriodQuotaUsage(ctx context.Context, db quotaUsageReader, scope, tenantID string, orgID, userID int, periods []string, now time.Time, pending string) (map[string]int64, error) {
	if tenantID == "" || len(periods) == 0 || (scope == "org" && orgID <= 0) || (scope == "user" && userID <= 0) {
		return nil, fmt.Errorf("missing period quota subject or window")
	}
	args := []any{nil, nil, tenantID}
	joins, where := "", ""
	switch scope {
	case "tenant":
	case "org", "user":
		joins = `
            LEFT JOIN request_metrics m ON m.tenant_id=f.tenant_id AND m.fact_request_id=f.request_id
                AND m.source_fact_id=f.fact_id AND m.occurred_at=f.occurred_at
                AND m.occurred_at >= $1 AND m.occurred_at < $2
`
		if scope == "user" {
			joins += UsagePostingSQL + UsageAccountSQL
			where = ` AND u.id=$4`
			args = append(args, userID)
		} else {
			// A projection already contains the immutable organization at
			// request time. Only look up postings for missing projections.
			joins += usagePostingBase + " AND NULLIF(m.org_id,'') IS NULL ) posting ON true\n"
		}
		if orgID > 0 {
			args = append(args, strconv.Itoa(orgID))
			where += fmt.Sprintf(` AND %s=$%d`, UsageOrgSQL, len(args))
		}
	default:
		return nil, fmt.Errorf("unknown period quota scope: %s", scope)
	}
	var start, end time.Time
	values := make([]int64, len(periods))
	dest := make([]any, len(periods))
	sums := make([]string, len(periods))
	for i, period := range periods {
		lo, hi, ok := PeriodWindow(period, now)
		if !ok {
			return nil, fmt.Errorf("unknown period quota window: %s", period)
		}
		if i == 0 || lo.Before(start) {
			start = lo
		}
		if i == 0 || hi.After(end) {
			end = hi
		}
		args = append(args, lo, hi)
		sums[i] = fmt.Sprintf(`COALESCE(SUM(f.credits_charged) FILTER
                  (WHERE f.occurred_at >= $%d AND f.occurred_at < $%d),0)::bigint`, len(args)-1, len(args))
		dest[i] = &values[i]
	}
	args[0], args[1] = start, end
	// Establish the latest revision once, before the pointer and owner joins.
	// Reusing this snapshot avoids rejoining every reservation to every fact.
	recent := `WITH recent AS MATERIALIZED (
      SELECT f.request_id, f.occurred_at, f.credits_charged, f.tenant_id, f.api_key_id, f.fact_id, f.event_id
        FROM usage_facts f
        WHERE f.occurred_at >= $1 AND f.occurred_at < $2 AND f.tenant_id = $3
          AND NOT EXISTS (
            SELECT 1 FROM usage_facts newer WHERE newer.event_id=f.event_id
              AND newer.occurred_at=f.occurred_at AND newer.revision>f.revision
              AND newer.occurred_at >= $1 AND newer.occurred_at < $2
          )),
      terminal AS MATERIALIZED (
        SELECT f.* FROM recent f JOIN stats_event_dedup d
           ON d.event_id=f.event_id AND d.occurred_at=f.occurred_at
      ) `
	facts := `SELECT f.request_id, f.occurred_at, f.credits_charged
        FROM terminal f` + joins + `
        WHERE f.tenant_id=$3 AND f.credits_charged<>0` + where
	query := recent + `SELECT ` + strings.Join(sums, ",") + ` FROM (` + facts + `) f`
	if pending != "" {
		key := tenantID
		if scope == "org" {
			key = strconv.Itoa(orgID)
		} else if scope == "user" {
			key = strconv.Itoa(userID)
		}
		offset := len(args)
		args = append(args, scope, key, pending, now)
		// Only admission reads in-flight estimates. The final facts and their
		// replacement of estimates must be evaluated on the same SQL snapshot.
		query = recent + `, settled AS MATERIALIZED (` + facts + `) SELECT ` + strings.Join(sums, ",") +
			fmt.Sprintf(pendingPeriodCosts, offset+1, offset+2, offset+3, offset+4)
	}
	if err := db.QueryRow(ctx, query, args...).Scan(dest...); err != nil {
		return nil, err
	}
	result := make(map[string]int64, len(periods))
	for i, period := range periods {
		result[period] = values[i]
	}
	return result, nil
}

// isUndefinedTableErr 识别 42P01（relation does not exist），用于区分
// 「迁移未应用」与「真查询失败」。
//
// ★ 2026-12-24 12h 修订审计 FIX-5（★ P1：判定过宽 ⇒ 真故障静默 fail-open ★）：
//
//	原判定是 `strings.Contains(msg, "42P01") || strings.Contains(msg, "does not exist")`
//	⇒ 把 **42703（column does not exist，如列被改名/回滚）** 与
//	「database ... does not exist」等真故障一并吞进 debug 分支 ⇒ 生产上
//	周期额度**静默失效且无告警**，与「真查询失败」的 Warn 分支不可区分。
//
//	现按 SQLSTATE 判定（pgconn.PgError.Code == "42P01" ⇒ 仅「关系不存在」），
//	非 PgError 时只认「relation ... does not exist」这一种形态 ⇒ 其余错误一律
//	走 Warn 分支（fail-open 但**留痕**）。
func isUndefinedTableErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42P01"
	}
	msg := err.Error()
	return strings.Contains(msg, "42P01") ||
		(strings.Contains(msg, "relation") && strings.Contains(msg, "does not exist"))
}
