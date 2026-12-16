package admin

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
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
//   - org:    api_keys.owner_user → users(username,tenant_id) → users.org_id = $org
//   - user:   api_keys.owner_user → users(username,tenant_id) → users.id = $user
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
		join = " JOIN api_keys k ON k.id = f.api_key_id" +
			" JOIN users u ON u.username = k.owner_user AND u.tenant_id = f.tenant_id"
		args = append(args, orgID)
		where += " AND u.org_id = $" + strconv.Itoa(len(args))
	case "user":
		userID, perr := strconv.ParseInt(userIDStr, 10, 64)
		if perr != nil || userID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "user_id is required and must be positive for scope=user", nil)
			return
		}
		join = " JOIN api_keys k ON k.id = f.api_key_id" +
			" JOIN users u ON u.username = k.owner_user AND u.tenant_id = f.tenant_id"
		args = append(args, userID)
		where += " AND u.id = $" + strconv.Itoa(len(args))
	default:
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid scope (expected tenant|org|user)", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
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
		FROM usage_facts f` + join + `
		WHERE ` + where

	var stats UsageStats
	var modelCount, consumedCredits, successRequests int64
	if err := h.policyDB().QueryRow(ctx, query, args...).Scan(
		&modelCount,
		&stats.TotalRequests,
		&stats.TotalTokens,
		&stats.InputTokens,
		&stats.OutputTokens,
		&stats.CacheTokens,
		&consumedCredits,
		&successRequests,
	); err != nil {
		writeInternalErr(w, "query usage stats failed", err)
		return
	}
	stats.ModelCount = int(modelCount)
	stats.ConsumedCredits = float64(consumedCredits)
	if stats.TotalRequests > 0 {
		stats.SuccessRate = float64(successRequests) / float64(stats.TotalRequests) * 100
	}
	if stats.InputTokens > 0 {
		stats.CacheRate = float64(stats.CacheTokens) / float64(stats.InputTokens) * 100
	}

	respPkg.WriteJSON(w, http.StatusOK, stats)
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
	start, err = time.Parse("2006-01-02", startStr)
	if err != nil {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"invalid start date (expected YYYY-MM-DD)"}
	}
	end, err := time.Parse("2006-01-02", endStr)
	if err != nil {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"invalid end date (expected YYYY-MM-DD)"}
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, &usageStatsRangeError{"end date must not be before start date"}
	}
	return start, end.AddDate(0, 0, 1), nil
}

type usageStatsRangeError struct{ msg string }

func (e *usageStatsRangeError) Error() string { return e.msg }
