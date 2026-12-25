package admin

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// UsageStats represents aggregated usage statistics for a scope (tenant/org/user)
type UsageStats struct {
	ModelCount      int     `json:"model_count"`
	TotalRequests   int64   `json:"total_requests"`
	TotalTokens     int64   `json:"total_tokens"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CacheTokens     int64   `json:"cache_tokens"`
	CacheRate       float64 `json:"cache_rate"`
	SuccessRate     float64 `json:"success_rate"`
	ConsumedCredits float64 `json:"consumed_credits"`
}

// handleUsageStats returns aggregated usage statistics
// GET /api/admin/billing/usage-stats?scope=tenant|org|user&tenant_id=...&org_id=...&user_id=...&start=YYYY-MM-DD&end=YYYY-MM-DD
//
// 2026-12-16 核实修复（监控面假数据）：原先返回硬编码模拟值
// （total_requests=50000 / success_rate=98.5 / consumed_credits=1250.5），
// scope 过滤参数全是 `_ =` 空实现。现改从真实事实表 `usage_facts`
// （现网 79 万行、按 occurred_at 分区）聚合：
//   - tenant: usage_facts.tenant_id = $tenant
//   - org:    请求时组织，旧数据回退至同一请求的组织流水
//   - user:   请求所属账号，旧数据回退至密钥所属账号
//
// 时间范围缺省为最近 7 天（UTC）；显式给出 start/end 日期时按整日闭区间
// （end 当日 24:00 为排他上界）。查不到数据返回全 0（真零，而不是假数）。
func (h *Handler) handleUsageStats(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	q := r.URL.Query()
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "tenant"
	}
	tenantID := strings.TrimSpace(q.Get("tenant_id"))
	orgIDStr := strings.TrimSpace(q.Get("org_id"))
	userIDStr := strings.TrimSpace(q.Get("user_id"))
	var orgIDParsed, userIDParsed int64

	start, endExclusive, err := parseUsageStatsRange(q.Get("start"), q.Get("end"), time.Now().UTC())
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	args := []any{start, endExclusive}

	where := "f.occurred_at >= $1 AND f.occurred_at < $2"
	join := ""
	switch scope {
	case "tenant":
		// 2026-12-16 复审修复（低-4）：scope=tenant 缺 tenant_id 不再静默聚合
		// 全租户（会把所有租户用量混成一个租户的数）。
		if tenantID == "" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required for scope=tenant", nil)
			return
		}
		args = append(args, tenantID)
		where += " AND f.tenant_id = $" + strconv.Itoa(len(args))
	case "org":
		orgID, perr := strconv.ParseInt(orgIDStr, 10, 64)
		if perr != nil || orgID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "org_id is required and must be positive for scope=org", nil)
			return
		}
		orgIDParsed = orgID
		join = usageSubjectJoin
		args = append(args, orgID)
		where += " AND " + usageOrg + " = ($" + strconv.Itoa(len(args)) + "::bigint)::text"
	case "user":
		userID, perr := strconv.ParseInt(userIDStr, 10, 64)
		if perr != nil || userID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "user_id is required and must be positive for scope=user", nil)
			return
		}
		userIDParsed = userID
		join = usageSubjectJoin
		args = append(args, userID)
		where += " AND u.id = $" + strconv.Itoa(len(args))
	default:
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid scope (expected tenant|org|user)", nil)
		return
	}

	// 2026-12-23 权限层级：super_admin/admin_key 任意范围；tenant_admin 限本租户
	// （org/user 须属本租户）；org_admin 仅本组织与其组织内用户；其余 403。
	if !h.authorizeUsageStatsScope(w, r, scope, tenantID, orgIDParsed, userIDParsed) {
		return
	}

	if scope != "tenant" {
		if auth := GetAuthContext(r); auth != nil && !auth.HasRole(RoleSuperAdmin) && !auth.HasRole("admin_key") {
			args = append(args, auth.TenantID)
			where += " AND f.tenant_id = $" + strconv.Itoa(len(args))
			if scope == "user" && auth.EffectiveTopRole() == RoleOrgAdmin {
				// Bind the caller's organization in both the read and cache key.
				// A concurrent transfer may no longer qualify for this scope.
				actorOrg, err := h.actorOrgID(r.Context(), r)
				if err != nil || actorOrg <= 0 {
					respPkg.WriteJSONError(w, http.StatusForbidden, "organization scope unavailable", nil)
					return
				}
				args = append(args, actorOrg)
				param := "$" + strconv.Itoa(len(args))
				where += " AND u.org_id=" + param + " AND " + usageOrg + " = (" + param + "::bigint)::text"
				orgIDStr = strconv.Itoa(actorOrg)
			}
		}
	}

	// 30s 结果缓存 + singleflight：同参数重复请求/并发请求只扫一次 usage_facts。
	// 键含显式查询参数与身份作用域（缺省时间窗以 "default" 归一，30s 内的
	// 「最近 7 天」复用同一结果）。
	cacheKey := "usage-stats|" + scope + "|" + tenantID + "|" + orgIDStr + "|" + userIDStr + "|" +
		strings.TrimSpace(q.Get("start")) + "|" + strings.TrimSpace(q.Get("end")) + "|" + requestAuthScopeKey(r)
	ttl := 30 * time.Second
	if endExclusive.After(time.Now().Add(-time.Minute)) || q.Get("fresh") == "1" {
		// Requests may have settled since the last settings or reconciliation view.
		ttl = 0
		cacheKey += "|live"
	}
	stats, err := computeCached(r.Context(), h.responseReadCache(), cacheKey, ttl, func(base context.Context) (UsageStats, error) {
		ctx, cancel := context.WithTimeout(base, 10*time.Second)
		defer cancel()

		query := `
		SELECT
			COUNT(DISTINCT NULLIF(f.raw_model_name, ''))::bigint AS model_count,
			COUNT(*)::bigint AS total_requests,
			COALESCE(SUM(f.total_tokens), 0)::bigint AS total_tokens,
			COALESCE(SUM(f.prompt_tokens), 0)::bigint AS input_tokens,
			COALESCE(SUM(f.completion_tokens), 0)::bigint AS output_tokens,
			COALESCE(SUM(f.cache_read_tokens + f.cache_write_tokens), 0)::bigint AS cache_tokens,
			COALESCE(SUM(f.credits_charged), 0)::bigint AS consumed_credits,
			COUNT(*) FILTER (WHERE f.status = 'success')::bigint AS success_requests
		FROM usage_facts f` + usageFactsDedupJoin + join + `
		WHERE ` + where

		var out UsageStats
		var modelCount, consumedCredits, successRequests int64
		if err := h.policyDB().QueryRow(ctx, query, args...).Scan(
			&modelCount,
			&out.TotalRequests,
			&out.TotalTokens,
			&out.InputTokens,
			&out.OutputTokens,
			&out.CacheTokens,
			&consumedCredits,
			&successRequests,
		); err != nil {
			return UsageStats{}, err
		}
		out.ModelCount = int(modelCount)
		out.ConsumedCredits = float64(consumedCredits)
		if out.TotalRequests > 0 {
			out.SuccessRate = float64(successRequests) / float64(out.TotalRequests) * 100
		}
		if out.InputTokens > 0 {
			out.CacheRate = float64(out.CacheTokens) / float64(out.InputTokens) * 100
		}
		return out, nil
	})
	if err != nil {
		writeInternalErr(w, "query usage stats failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, stats)
}

// authorizeUsageStatsScope 校验用量查询范围是否在 actor 权限内。
// auth==nil 视为内部/历史直调（生产路径由 AdminMiddleware 注入身份）。
func (h *Handler) authorizeUsageStatsScope(w http.ResponseWriter, r *http.Request, scope, tenantID string, orgID, userID int64) bool {
	auth := GetAuthContext(r)
	if auth == nil || auth.HasRole("super_admin") || auth.HasRole("admin_key") {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	switch {
	case auth.HasRole("tenant_admin"):
		switch scope {
		case "tenant":
			if tenantID != auth.TenantID {
				respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only query own tenant usage", nil)
				return false
			}
			return true
		case "org":
			var ok bool
			if err := h.policyDB().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND tenant_id = $2)`, orgID, auth.TenantID).Scan(&ok); err != nil {
				writeInternalErr(w, "usage stats org scope check failed", err)
				return false
			}
			if !ok {
				respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only query organizations in own tenant", nil)
			}
			return ok
		case "user":
			var ok bool
			if err := h.policyDB().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND tenant_id = $2)`, userID, auth.TenantID).Scan(&ok); err != nil {
				writeInternalErr(w, "usage stats user scope check failed", err)
				return false
			}
			if !ok {
				respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only query users in own tenant", nil)
			}
			return ok
		}
	case auth.HasRole("org_admin"):
		if scope == "tenant" {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin cannot query tenant-level usage", nil)
			return false
		}
		actorOrg, err := h.actorOrgID(ctx, r)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin identity unavailable", nil)
			return false
		}
		if scope == "org" {
			if orgID != int64(actorOrg) {
				respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only query own organization usage", nil)
				return false
			}
			return true
		}
		if scope == "user" {
			var ok bool
			if err := h.policyDB().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND tenant_id = $2 AND org_id = $3)`, userID, auth.TenantID, actorOrg).Scan(&ok); err != nil {
				writeInternalErr(w, "usage stats user scope check failed", err)
				return false
			}
			if !ok {
				respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only query users in own organization", nil)
			}
			return ok
		}
	}
	respPkg.WriteJSONError(w, http.StatusForbidden, "insufficient role for usage stats", nil)
	return false
}

// parseUsageStatsRange 解析时间范围（UTC）。
// 缺省：最近 7 天；显式日期按 [start 00:00, end+1d 00:00) 处理。
func parseUsageStatsRange(startStr, endStr string, now time.Time) (start, endExclusive time.Time, err error) {
	startStr = strings.TrimSpace(startStr)
	endStr = strings.TrimSpace(endStr)
	if startStr == "" && endStr == "" {
		return now.AddDate(0, 0, -7), now, nil
	}
	if startStr == "" || endStr == "" {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"both start and end are required"}
	}
	// ★ 2026-12-24 12h 修订审计 FIX-10（★ P1：日切口径与前端不一致 ★）：
	//
	//   前端「用量查询」传的日期串是**系统时区**日历日（systemTzDateStr，
	//   全站日切真源），而此处原用 time.Parse（无时区 ⇒ 按 UTC 零点解释）
	//   ⇒ Asia/Shanghai 部署下每日报数静默偏 8 小时（多含次日 8 点、
	//   少含首日 8 点），且与同交付的台账页口径互相矛盾。
	//
	//   ⇒ 改用 settings.ParseSystemDate（= SystemDayRangeUtc 的同一真源，
	//   仓内 admin/session_request_rankings_v2.go、admin/dashboardapi/
	//   dashboard_window.go 已是同款）。错误文案保持不变（前端可见契约）。
	start, err = settings.ParseSystemDate(startStr)
	if err != nil {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"invalid start date (expected YYYY-MM-DD)"}
	}
	end, err := settings.ParseSystemDate(endStr)
	if err != nil {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"invalid end date (expected YYYY-MM-DD)"}
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"end date must not be before start date"}
	}
	return start.UTC(), end.AddDate(0, 0, 1).UTC(), nil
}

type usageStatsRangeError struct{ msg string }

func (e *usageStatsRangeError) Error() string { return e.msg }
