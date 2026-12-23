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
//   - 周期用量读缓存 30s（key 含 scope|subject|窗口起点），避免每请求扫 usage_facts。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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

type periodQuotaUsageEntry struct {
	used    int64
	expires time.Time
}

// preCheckPeriodQuotas 对给定的 tenant/org/user 主体按 租户→组织→用户 顺序
// 叠加检查周期额度。任一规则 overage_policy=block 且（已用+预估）超过限额
// ⇒ 返回 Allow=false 的决策；否则若任一规则超限且 policy=warn ⇒ 返回
// Allow=true/Policy=warn 的决策；都没有触发 ⇒ 返回 nil（不改变既有判定）。
//
// orgID/userID 传 0 表示该级不检查（例如租户级预检只查 tenant）。
func (s *Service) preCheckPeriodQuotas(ctx context.Context, tenantID string, orgID, userID int, requestID string, estimatedCostCredits int64) *BillingDecision {
	if !s.Enabled() || strings.TrimSpace(tenantID) == "" {
		return nil
	}

	var keys []string
	scopes := make([]string, 0, 3)
	if tenantID != "" {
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

	rules, err := s.loadPeriodQuotaRules(ctx, scopes, keys)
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

	now := time.Now().UTC()
	var warnDecision *BillingDecision
	for _, rule := range rules {
		if rule.LimitCredits <= 0 || !rule.enabledPeriod() {
			continue
		}
		start, end, ok := PeriodWindow(rule.Period, now)
		if !ok {
			continue
		}
		used, uerr := s.periodQuotaUsed(ctx, rule.Scope, rule.SubjectKey, tenantID, orgID, userID, start, end)
		if uerr != nil {
			slog.Warn("period quota usage query failed, fail-open",
				"scope", rule.Scope, "subject", rule.SubjectKey, "period", rule.Period, "error", uerr)
			continue
		}
		if used+estimatedCostCredits <= rule.LimitCredits {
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
			recordPrecheckDecision(rule.Scope, decision)
			s.auditPeriodQuotaBlocked(rule, used, estimatedCostCredits)
			return decision
		}
		recordPrecheckDecision(rule.Scope, decision)
		s.auditPeriodQuotaBlocked(rule, used, estimatedCostCredits)
		if warnDecision == nil {
			warnDecision = decision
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
func (s *Service) loadPeriodQuotaRules(ctx context.Context, scopes, keys []string) ([]periodQuotaRule, error) {
	var conds []string
	var args []any
	for i := range scopes {
		args = append(args, scopes[i], keys[i])
		conds = append(conds, fmt.Sprintf("(scope = $%d AND subject_key = $%d)", len(args)-1, len(args)))
	}
	query := `SELECT scope, subject_key, period, limit_credits, overage_policy
		FROM period_quota_policies
		WHERE enabled AND (` + strings.Join(conds, " OR ") + `)`
	rows, err := s.pool.Query(ctx, query, args...)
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

// periodQuotaUsed 返回某主体在 [start, end) 的已用积分（usage_facts.credits_charged 合计）。
// 结果缓存 30s（key 含 scope/subject/窗口起点）。
func (s *Service) periodQuotaUsed(ctx context.Context, scope, subjectKey, tenantID string, orgID, userID int, start, end time.Time) (int64, error) {
	key := scope + "|" + subjectKey + "|" + strconv.FormatInt(start.Unix(), 10)
	if v, ok := s.periodQuotaCache.Load(key); ok {
		if e, ok := v.(periodQuotaUsageEntry); ok && time.Now().Before(e.expires) {
			return e.used, nil
		}
	}

	var used int64
	switch scope {
	case "tenant":
		err := s.pool.QueryRow(ctx, `
			SELECT COALESCE(SUM(f.credits_charged), 0)::bigint
			FROM usage_facts f
			WHERE f.occurred_at >= $1 AND f.occurred_at < $2 AND f.tenant_id = $3
		`, start, end, subjectKey).Scan(&used)
		if err != nil {
			return 0, err
		}
	case "org":
		id := orgID
		if id <= 0 {
			id, _ = strconv.Atoi(subjectKey)
		}
		err := s.pool.QueryRow(ctx, `
			SELECT COALESCE(SUM(f.credits_charged), 0)::bigint
			FROM usage_facts f
			JOIN api_keys k ON k.id = f.api_key_id
			JOIN users u ON u.username = k.owner_user AND u.tenant_id = f.tenant_id
			WHERE f.occurred_at >= $1 AND f.occurred_at < $2
			  AND f.tenant_id = $3 AND u.org_id = $4
		`, start, end, tenantID, id).Scan(&used)
		if err != nil {
			return 0, err
		}
	case "user":
		id := userID
		if id <= 0 {
			id, _ = strconv.Atoi(subjectKey)
		}
		err := s.pool.QueryRow(ctx, `
			SELECT COALESCE(SUM(f.credits_charged), 0)::bigint
			FROM usage_facts f
			JOIN api_keys k ON k.id = f.api_key_id
			JOIN users u ON u.username = k.owner_user AND u.tenant_id = f.tenant_id
			WHERE f.occurred_at >= $1 AND f.occurred_at < $2
			  AND f.tenant_id = $3 AND u.id = $4
		`, start, end, tenantID, id).Scan(&used)
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("unknown period quota scope: %s", scope)
	}

	s.periodQuotaCache.Store(key, periodQuotaUsageEntry{used: used, expires: time.Now().Add(30 * time.Second)})
	return used, nil
}

// isUndefinedTableErr 识别 42P01（relation does not exist），用于区分
// 「迁移未应用」与「真查询失败」。
func isUndefinedTableErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "42P01") || strings.Contains(msg, "does not exist")
}
