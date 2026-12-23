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
	"sync"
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

type periodQuotaUsageEntry struct {
	used    int64
	expires time.Time
}

// periodQuotaCacheStore 是周期额度用量读缓存（30s TTL）的**有界**存储。
//
// ★ 2026-12-24 12h 修订审计 FIX-6（★ P1：缓存无界增长 ★）：
//
//	原实现是裸 sync.Map，只有 Load/Store、没有 Delete ⇒ key 里含周期窗口起点
//	⇒ 每主体每天新增若干 key ⇒ 条目数只增不减 ⇒ sync.Map 的 read/dirty map
//	常驻不回收 ⇒ 进程 RSS 随运行时间单调上升（与仓内已登记的 usage_facts
//	无界增长同类问题）。
//
//	现改为：互斥量保护的小 map ＋ **写入时按阈值扫过期条目**。
//	★ 临界区里只有 map 读写（无 DB / 无网络）⇒ 持锁时间与元素数无关，
//	  不会把挂钟成本放进全局锁。
type periodQuotaCacheStore struct {
	mu      sync.Mutex
	entries map[string]periodQuotaUsageEntry
}

// periodQuotaCacheSweepThreshold 是触发一次清扫的条目数阈值。
const periodQuotaCacheSweepThreshold = 4096

func (c *periodQuotaCacheStore) load(key string) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return 0, false
	}
	if time.Now().After(e.expires) {
		delete(c.entries, key)
		return 0, false
	}
	return e.used, true
}

func (c *periodQuotaCacheStore) store(key string, used int64, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]periodQuotaUsageEntry)
	}
	c.entries[key] = periodQuotaUsageEntry{used: used, expires: time.Now().Add(ttl)}
	if len(c.entries) >= periodQuotaCacheSweepThreshold {
		now := time.Now()
		for k, v := range c.entries {
			if now.After(v.expires) {
				delete(c.entries, k)
			}
		}
	}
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
		used, uerr := s.periodQuotaUsed(ctx, rule.Scope, rule.SubjectKey, rule.Period, tenantID, orgID, userID, start, end)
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

// periodQuotaCacheKey 构造周期额度用量缓存键。
//
// ★ 2026-12-24 12h 修订审计 FIX-4（★ P1 ★）：key **必须含 period 维度** ——
// daily 与 weekly 在**周一**的窗口起点完全相同（都是周一 00:00Z）⇒ 不含 period
// 时两个周期共用同一条缓存 ⇒ 周额度拿「当日用量」判定（漏拦）、日额度可能被
// 「本周用量」判定（误拦），且先后顺序由无 ORDER BY 的 SQL 决定 ⇒ 不确定。
func periodQuotaCacheKey(scope, subjectKey, period string, start time.Time) string {
	return scope + "|" + subjectKey + "|" + period + "|" + strconv.FormatInt(start.Unix(), 10)
}

// periodQuotaUsed 返回某主体在 [start, end) 的已用积分（usage_facts.credits_charged 合计）。
// 结果缓存 30s（key 含 scope/subject/**period**/窗口起点）。
func (s *Service) periodQuotaUsed(ctx context.Context, scope, subjectKey, period, tenantID string, orgID, userID int, start, end time.Time) (int64, error) {
	key := periodQuotaCacheKey(scope, subjectKey, period, start)
	if used, ok := s.periodQuotaCache.load(key); ok {
		return used, nil
	}

	var used int64
	switch scope {
	case "tenant":
		err := s.pool.QueryRow(ctx, `
			SELECT COALESCE(SUM(f.credits_charged), 0)::bigint
			FROM usage_facts f
			JOIN stats_event_dedup d ON d.event_id = f.event_id AND d.occurred_at = f.occurred_at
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
			JOIN stats_event_dedup d ON d.event_id = f.event_id AND d.occurred_at = f.occurred_at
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
			JOIN stats_event_dedup d ON d.event_id = f.event_id AND d.occurred_at = f.occurred_at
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

	s.periodQuotaCache.store(key, used, 30*time.Second)
	return used, nil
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
