package admin

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

func (h *Handler) handleUsage(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	remaining := r.URL.Path[len("/api/usage/"):]
	switch remaining {
	case "summary":
		h.usageSummary(w, r)
	case "dashboard":
		h.usageDashboard(w, r)
	case "hot-keys":
		h.usageHotKeys(w, r)
	case "by-provider":
		h.usageByProvider(w, r)
	case "by-model":
		h.usageByModel(w, r)
	case "by-key":
		h.usageByKey(w, r)
	case "by-application":
		h.usageByApplication(w, r)
	case "by-tenant":
		h.usageByTenant(w, r)
	case "tenants":
		h.listTenants(w, r)
	default:
		if strings.HasPrefix(remaining, "providers/") {
			h.handleUsageProviderRoutes(w, r, remaining)
			return
		}
		h.usageKeyDetail(w, r)
	}
}

// HandleUsageAdmin 处理 /api/admin/usage/* 路由（T1.4 增强端点）
func (h *Handler) HandleUsageAdmin(w http.ResponseWriter, r *http.Request) {
	remaining := r.URL.Path[len("/api/admin/usage/"):]
	switch remaining {
	case "cost-trend", "period-compare", "cache-economics":
		// These legacy reports treat an empty SQL tenant as all tenants.
		// Only platform admins or a tenant admin with a resolved tenant may use them.
		if _, ok := requestReconciliationScope(r, ""); !ok {
			respPkg.WriteJSONError(w, http.StatusForbidden, "usage reporting requires administrator access", nil)
			return
		}
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	switch remaining {
	case "cost-trend":
		h.usageCostTrend(w, r)
	case "period-compare":
		h.usagePeriodCompare(w, r)
	case "cache-economics":
		h.usageCacheEconomics(w, r)
	case "trend-series":
		// 2026-10-02 看板轮：按模型拆分的用量趋势序列（看板卡 + 全页视图共用）。
		h.usageTrendSeries(w, r)
	case "trend-models":
		h.usageTrendModels(w, r)
	case "top-rankings":
		// 2026-11-21：Top5 用量排行（模型/客户端/用户/API Key/项目/任务）
		h.usageTopRankings(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "endpoint not found", nil)
	}
}

func (h *Handler) handleUsageSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	h.usageSummary(w, r)
}

// usageAggregateTimeout 是本文件所有聚合读端点的查询预算。
//
// 为什么从 5s 放宽到 30s（2026-10-13，证据在下面，不是拍脑袋）：
//
//	真机 iPhone 6s / iOS 15.8.8 上「用量」整页报「加载失败 / summary query failed」。
//	245 canary@8782 的 journalctl 里同一批：
//	  "op":"summary query failed","caller":"usage.go:154",
//	  "err":"timeout: context deadline exceeded"，duration_ms 恒为 5xxx。
//
//	线上库 pg_stat_statements（245，统计窗口内）：
//	  SELECT ul.raw_model_name … GROUP BY ul.raw_model_name, p.code
//	    calls=7  mean=1556.5ms  **max=4941.0ms**
//	  SELECT p.id, COALESCE(p.display_name, p.code) …
//	    calls=3  mean=2105.8ms  max=2527.5ms
//	⇒ 均值就在 1.5–2.1s，**峰值贴着 5s 顶**，于是同一个接口
//	  时而 200、时而 500 —— 手机上表现为「有时能看有时报错」。
//
//	★ 5s 这条线是数据量涨上来之后**没跟着调**的：账本已经从当初的万级
//	  涨到 7 天 208,541 条（2026-10-13 实测 total_requests）。
//	  预算不动、只读范围变大 ⇒ 必然跨界。
//
//	⚠️ 放宽预算**不等于**这条查询变快了：它只是把「报错」换成「慢」。
//	  真正的提速是 856 迁移的覆盖索引（usage_ledger_ts_tenant_cover_agg_idx），
//	  它把 summary 的 Execution Time 从 2.28s 压到 1s 上下。
//	  两件事缺一不可：只有索引，峰值仍会撞 5s；只有预算，仍然慢到不可用。
//
//	为什么是 30s 而不是 5s 或 60s：同包已有先例 ——
//	  admin/user_usage_stats.go 用 15s、admin/probe_history.go 用 5m，
//	  都比 5s 长。30s 覆盖实测峰值（4.9s）的 6 倍余量，
//	  又不至于让一个坏查询把连接占满整个池。
const usageAggregateTimeout = 30 * time.Second

func (h *Handler) usageSummary(w http.ResponseWriter, r *http.Request) {
	days := queryInt(r, "days", 7)
	if days < 1 {
		days = 1
	}
	if days > 90 {
		days = 90
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	var summary struct {
		TotalRequests       int     `json:"total_requests"`
		TotalPromptTokens   int     `json:"total_prompt_tokens"`
		TotalCompletionTok  int     `json:"total_completion_tokens"`
		TotalCostUSD        float64 `json:"total_cost_usd"`
		TotalCreditsCharged int64   `json:"total_credits_charged"`
		AvgLatencyMs        float64 `json:"avg_latency_ms"`
		SuccessRate         float64 `json:"success_rate"`
		// 恒发（无 omitempty）：积分与主指标可能来自**不同**的数据源，
		// 主查询成功不代表 credits 没降级。少了这两个字段，
		// 「总积分消耗 0」就与「真的没消耗积分」在 API 层同形。
		Degraded       bool   `json:"degraded"`
		DegradedReason string `json:"degraded_reason,omitempty"`
		MissingView    string `json:"missing_view,omitempty"`
		Hint           string `json:"hint,omitempty"`
	}
	tid := statsTenantScope(r)
	whereClause := "ts >= now() - ($1 * INTERVAL '1 day')"
	args := []any{days}
	if tid != "" {
		whereClause += " AND tenant_id = $2"
		args = append(args, tid)
	}
	row := h.db.QueryRow(ctx, `
		SELECT
			COUNT(*)                                        AS total_requests,
			COALESCE(SUM(prompt_tokens), 0)                 AS total_prompt_tokens,
			COALESCE(SUM(completion_tokens), 0)             AS total_completion_tokens,
			COALESCE(SUM(cost_usd), 0.0)                    AS total_cost_usd,
			COALESCE(AVG(latency_ms), 0.0)                  AS avg_latency_ms,
			COALESCE(
				SUM(CASE WHEN success THEN 1 ELSE 0 END)::FLOAT
				/ NULLIF(COUNT(*), 0), 1.0
			)                                               AS success_rate
		FROM usage_ledger_with_current_month
		WHERE `+whereClause,
		args...)
	if err := row.Scan(
		&summary.TotalRequests,
		&summary.TotalPromptTokens,
		&summary.TotalCompletionTok,
		&summary.TotalCostUSD,
		&summary.AvgLatencyMs,
		&summary.SuccessRate,
	); err != nil {
		if IsMissingRelationError(err) {
			view := ReportMissingRelation(slog.Default(), "usageSummary", err)
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{
				"total_requests":          0,
				"total_prompt_tokens":     0,
				"total_completion_tokens": 0,
				"total_cost_usd":          0.0,
				"total_credits_charged":   0,
				"avg_latency_ms":          0.0,
				"success_rate":            0.0,
				"degraded":                true,
				"missing_view":            view,
				"error_code":              "VIEW_MISSING",
				"hint":                    fmt.Sprintf("数据视图 %s 尚未初始化，请先执行数据聚合迁移", view),
			})
			return
		}
		writeInternalErr(w, "summary query failed", err)
		return
	}
	// 2026-10-03：credits 与主查询是**两个独立数据源**。主查询成功而 credits
	// 降级时，载荷会带着真实的请求/费用数字、只有 total_credits_charged 是 0。
	// 那种载荷若不带标记，看板上就是「这个月花了 X 钱、消耗 0 积分」——
	// 而真相是「积分没算出来」。两者在页面上完全同形。
	credits, creditsDegradedView := h.queryTotalCreditsCharged(ctx, tid, days)
	summary.TotalCreditsCharged = credits
	if creditsDegradedView != "" {
		summary.Degraded = true
		summary.DegradedReason = creditsDegradedView
		summary.MissingView = creditsDegradedView
		summary.Hint = fmt.Sprintf("积分聚合视图 %s 尚未初始化，total_credits_charged 不可信", creditsDegradedView)
	}
	shadowEnd := time.Now().UTC()
	h.enqueueStatsShadow(
		"usage_summary",
		tid,
		shadowEnd.Add(-time.Duration(days)*24*time.Hour),
		shadowEnd,

		statsSummaryValues{
			Requests:     int64(summary.TotalRequests),
			PromptTokens: int64(summary.TotalPromptTokens),
			Completion:   int64(summary.TotalCompletionTok),
			TotalTokens:  int64(summary.TotalPromptTokens + summary.TotalCompletionTok),
			Credits:      summary.TotalCreditsCharged,
			CostUSD:      summary.TotalCostUSD,
			AvgLatencyMs: summary.AvgLatencyMs,
		},
	)
	respPkg.WriteJSON(w, http.StatusOK, summary)
}

func (h *Handler) usageDashboard(w http.ResponseWriter, r *http.Request) {
	days := queryInt(r, "days", 7)
	if days < 1 {
		days = 1
	}
	if days > 365 {
		days = 365
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	tid := statsTenantScope(r)
	var overview struct {
		TotalAPIKeys          int `json:"total_api_keys"`
		ActiveAPIKeys         int `json:"active_api_keys"`
		ActiveAPIKeysInWindow int `json:"active_api_keys_in_window"`
		TotalModels           int `json:"total_models"`
		ActiveModelsInWindow  int `json:"active_models_in_window"`
		TotalProviders        int `json:"total_providers"`
		ActiveProviders       int `json:"active_providers"`
		OfflineModels         int `json:"offline_models"`
		OfflineCredentials    int `json:"offline_credentials"`
		TotalCredentials      int `json:"total_credentials"`
	}

	// Build dynamic query based on whether tenant filter is needed
	var query string
	var args []any
	args = append(args, days) // $1 = days

	if tid != "" {
		// Tenant-scoped query
		args = append(args, tid) // $2 = tenant_id
		query = `
			WITH usage_window AS (
				SELECT *
				  FROM usage_ledger_with_current_month
				 WHERE tenant_id = $2
				   AND ts >= now() - ($1 * INTERVAL '1 day')
			),
			active_key_window AS (
				SELECT COUNT(DISTINCT api_key_id) AS cnt
				  FROM usage_window
				 WHERE api_key_id IS NOT NULL
			),
			active_model_window AS (
				SELECT COUNT(DISTINCT COALESCE(NULLIF(raw_model_name, ''), canonical_id::text)) AS cnt
				  FROM usage_window
				 WHERE raw_model_name IS NOT NULL OR canonical_id IS NOT NULL
			)
			SELECT
				(SELECT COUNT(*) FROM api_keys WHERE tenant_id = $2)                                                  AS total_api_keys,
				(SELECT COUNT(*) FROM api_keys WHERE tenant_id = $2 AND enabled = TRUE)                               AS active_api_keys,
				(SELECT COALESCE(cnt, 0) FROM active_key_window)                                                             AS active_api_keys_in_window,
				(SELECT COUNT(*) FROM models_canonical)                                                                      AS total_models,
				(SELECT COALESCE(cnt, 0) FROM active_model_window)                                                           AS active_models_in_window,
				(SELECT COUNT(*) FROM providers WHERE tenant_id = $2)                                                  AS total_providers,
				(SELECT COUNT(*) FROM providers WHERE tenant_id = $2 AND enabled = TRUE)                              AS active_providers,
				(SELECT COUNT(*) FROM models_canonical mc WHERE COALESCE(mc.status, 'active') <> 'active')                    AS offline_models,
				(SELECT COUNT(*) FROM credentials c WHERE c.tenant_id = $2 AND COALESCE(c.status, 'active') <> 'active') AS offline_credentials,
				(SELECT COUNT(*) FROM credentials c WHERE c.tenant_id = $2)                                            AS total_credentials
		`
	} else {
		// All-tenants query (super_admin)
		query = `
			WITH usage_window AS (
				SELECT *
				  FROM usage_ledger_with_current_month
				 WHERE ts >= now() - ($1 * INTERVAL '1 day')
			),
			active_key_window AS (
				SELECT COUNT(DISTINCT api_key_id) AS cnt
				  FROM usage_window
				 WHERE api_key_id IS NOT NULL
			),
			active_model_window AS (
				SELECT COUNT(DISTINCT COALESCE(NULLIF(raw_model_name, ''), canonical_id::text)) AS cnt
				  FROM usage_window
				 WHERE raw_model_name IS NOT NULL OR canonical_id IS NOT NULL
			)
			SELECT
				(SELECT COUNT(*) FROM api_keys)                                                  AS total_api_keys,
				(SELECT COUNT(*) FROM api_keys WHERE enabled = TRUE)                               AS active_api_keys,
				(SELECT COALESCE(cnt, 0) FROM active_key_window)                                                             AS active_api_keys_in_window,
				(SELECT COUNT(*) FROM models_canonical)                                                                      AS total_models,
				(SELECT COALESCE(cnt, 0) FROM active_model_window)                                                           AS active_models_in_window,
				(SELECT COUNT(*) FROM providers)                                                  AS total_providers,
				(SELECT COUNT(*) FROM providers WHERE enabled = TRUE)                              AS active_providers,
				(SELECT COUNT(*) FROM models_canonical mc WHERE COALESCE(mc.status, 'active') <> 'active')                    AS offline_models,
				(SELECT COUNT(*) FROM credentials c WHERE COALESCE(c.status, 'active') <> 'active') AS offline_credentials,
				(SELECT COUNT(*) FROM credentials c)                                            AS total_credentials
		`
	}

	row := h.db.QueryRow(ctx, query, args...)
	if err := row.Scan(
		&overview.TotalAPIKeys,
		&overview.ActiveAPIKeys,
		&overview.ActiveAPIKeysInWindow,
		&overview.TotalModels,
		&overview.ActiveModelsInWindow,
		&overview.TotalProviders,
		&overview.ActiveProviders,
		&overview.OfflineModels,
		&overview.OfflineCredentials,
		&overview.TotalCredentials,
	); err != nil {
		if IsMissingRelationError(err) {
			view := ReportMissingRelation(slog.Default(), "usageDashboard", err)
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{
				"total_api_keys":            0,
				"active_api_keys":           0,
				"active_api_keys_in_window": 0,
				"total_models":              0,
				"active_models_in_window":   0,
				"total_providers":           0,
				"active_providers":          0,
				"offline_models":            0,
				"offline_credentials":       0,
				"total_credentials":         0,
				"degraded":                  true,
				"missing_view":              view,
				"error_code":                "VIEW_MISSING",
				"hint":                      fmt.Sprintf("数据视图 %s 尚未初始化，请先执行数据聚合迁移", view),
			})
			return
		}
		writeInternalErr(w, "dashboard query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, overview)
}

func (h *Handler) usageHotKeys(w http.ResponseWriter, r *http.Request) {
	days := queryInt(r, "days", 7)
	if days < 1 {
		days = 1
	}
	if days > 365 {
		days = 365
	}
	limit := queryInt(r, "limit", 10)
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	tid := statsTenantScope(r)

	// Build dynamic query
	var query string
	var args []any
	args = append(args, days, limit) // $1 = days, $2 = limit

	if tid != "" {
		args = append(args, tid) // $3 = tenant_id
		query = `
			SELECT
				ul.api_key_id,
				ak.key_prefix,
				app.code AS application_code,
				ak.owner_user,
				COUNT(*)                                         AS request_count,
				COALESCE(SUM(ul.total_tokens), 0)                AS total_tokens,
				COALESCE(SUM(ul.cost_usd), 0.0)                  AS total_cost_usd,
				MAX(ul.ts)                                       AS last_used_at
			FROM usage_ledger_with_current_month ul
			LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
			LEFT JOIN applications app ON app.id = ak.application_id
			WHERE ul.tenant_id = $3
			  AND ul.ts >= now() - ($1 * INTERVAL '1 day')
			  AND ul.api_key_id IS NOT NULL
			GROUP BY ul.api_key_id, ak.key_prefix, app.code, ak.owner_user
			ORDER BY total_tokens DESC, total_cost_usd DESC, request_count DESC
			LIMIT $2
		`
	} else {
		query = `
			SELECT
				ul.api_key_id,
				ak.key_prefix,
				app.code AS application_code,
				ak.owner_user,
				COUNT(*)                                         AS request_count,
				COALESCE(SUM(ul.total_tokens), 0)                AS total_tokens,
				COALESCE(SUM(ul.cost_usd), 0.0)                  AS total_cost_usd,
				MAX(ul.ts)                                       AS last_used_at
			FROM usage_ledger_with_current_month ul
			LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
			LEFT JOIN applications app ON app.id = ak.application_id
			WHERE ul.ts >= now() - ($1 * INTERVAL '1 day')
			  AND ul.api_key_id IS NOT NULL
			GROUP BY ul.api_key_id, ak.key_prefix, app.code, ak.owner_user
			ORDER BY total_tokens DESC, total_cost_usd DESC, request_count DESC
			LIMIT $2
		`
	}

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		if IsMissingRelationError(err) {
			view := ReportMissingRelation(slog.Default(), "usageHotKeys", err)
			respPkg.
				// 2026-10-03: 原为 `[]` —— 数组载荷无处放降级标记，抽屉会把
				// 「聚合视图没迁移」渲染成「没有热点 key」。
				WriteJSON(w, http.StatusOK, degradedList(view))
			return
		}
		// ★ 2026-11-30 12h 审计轮 B-1 收口：查询错误改走与 rows 错误同口径的
		//   分类器（取消⇒499 / 超时⇒503 / 其余⇒500）⇒ 查询阶段撞预算的请求
		//   不再被记成内部错误。
		writeAggQueryErr(w, r.Context(), "hot-keys", err)
		return
	}
	defer rows.Close()

	type hotKey struct {
		APIKeyID        *int       `json:"api_key_id"`
		KeyPrefix       *string    `json:"key_prefix"`
		ApplicationCode *string    `json:"application_code"`
		OwnerUser       *string    `json:"owner_user"`
		RequestCount    int        `json:"request_count"`
		TotalTokens     int        `json:"total_tokens"`
		TotalCostUSD    float64    `json:"total_cost_usd"`
		LastUsedAt      *time.Time `json:"last_used_at"`
	}
	keys := make([]hotKey, 0)
	for rows.Next() {
		var k hotKey
		if err := rows.Scan(
			&k.APIKeyID,
			&k.KeyPrefix,
			&k.ApplicationCode,
			&k.OwnerUser,
			&k.RequestCount,
			&k.TotalTokens,
			&k.TotalCostUSD,
			&k.LastUsedAt,
		); err != nil {
			warnRowSkip("usageHotKeys", err)
			continue
		}
		keys = append(keys, k)
	}
	if writeAggRowsErr(w, r.Context(), "usageHotKeys", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, keys)
}

func (h *Handler) usageByProvider(w http.ResponseWriter, r *http.Request) {
	startTime, endTime, rangeErr := resolveUsageTimeRange(r, 1)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}
	limit := queryInt(r, "limit", 50)
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	tid := EffectiveTenantIDAll(r)

	var query string
	var args []any
	args = append(args, startTime, endTime, limit)

	if tid != "" {
		args = append(args, tid)
		query = `
			SELECT
				p.id,
				COALESCE(p.display_name, p.code)                                              AS provider_name,
				COALESCE(p.code, 'unknown')                                                   AS provider_code,
				COUNT(*)                                                                     AS request_count,
				COALESCE(SUM(u.prompt_tokens), 0)                                            AS prompt_tokens,
				COALESCE(SUM(u.completion_tokens), 0)                                        AS completion_tokens,
				COALESCE(SUM(u.cost_usd), 0.0)                                               AS total_cost_usd,
				COALESCE(AVG(CASE WHEN u.success THEN 1 ELSE 0 END), 0.0)                    AS success_rate
			FROM usage_ledger_with_current_month u
			JOIN credentials c ON c.id = u.credential_id
			JOIN providers p ON p.id = c.provider_id
			WHERE u.tenant_id = $4
			  AND u.ts >= $1 AND u.ts < $2
			GROUP BY p.id, p.display_name, p.code
			ORDER BY total_cost_usd DESC, request_count DESC
			LIMIT $3
		`
	} else {
		query = `
			SELECT
				p.id,
				COALESCE(p.display_name, p.code)                                              AS provider_name,
				COALESCE(p.code, 'unknown')                                                   AS provider_code,
				COUNT(*)                                                                     AS request_count,
				COALESCE(SUM(u.prompt_tokens), 0)                                            AS prompt_tokens,
				COALESCE(SUM(u.completion_tokens), 0)                                        AS completion_tokens,
				COALESCE(SUM(u.cost_usd), 0.0)                                               AS total_cost_usd,
				COALESCE(AVG(CASE WHEN u.success THEN 1 ELSE 0 END), 0.0)                    AS success_rate
			FROM usage_ledger_with_current_month u
			JOIN credentials c ON c.id = u.credential_id
			JOIN providers p ON p.id = c.provider_id
			WHERE u.ts >= $1 AND u.ts < $2
			GROUP BY p.id, p.display_name, p.code
			ORDER BY total_cost_usd DESC, request_count DESC
			LIMIT $3
		`
	}

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		if IsMissingRelationError(err) {
			view := ReportMissingRelation(slog.Default(), "usageByProvider", err)
			respPkg.WriteJSON(w, http.StatusOK, degradedList(view))
			return
		}
		writeInternalErr(w, "by-provider query failed", err)
		return
	}
	defer rows.Close()

	type providerUsage struct {
		ProviderID       int     `json:"provider_id"`
		ProviderName     string  `json:"provider_name"`
		ProviderCode     string  `json:"provider_code"`
		RequestCount     int     `json:"request_count"`
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		TotalCostUSD     float64 `json:"total_cost_usd"`
		SuccessRate      float64 `json:"success_rate"`
	}
	usage := make([]providerUsage, 0)
	for rows.Next() {
		var u providerUsage
		if err := rows.Scan(
			&u.ProviderID, &u.ProviderName, &u.ProviderCode,
			&u.RequestCount, &u.PromptTokens, &u.CompletionTokens,
			&u.TotalCostUSD, &u.SuccessRate,
		); err != nil {
			warnRowSkip("usageByProvider", err)
			continue
		}
		usage = append(usage, u)
	}
	if writeAggRowsErr(w, r.Context(), "usageByProvider", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, usage)
}

func (h *Handler) usageByModel(w http.ResponseWriter, r *http.Request) {
	days := queryInt(r, "days", 7)
	if days < 1 {
		days = 1
	}
	if days > 90 {
		days = 90
	}
	limit := queryInt(r, "limit", 50)
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	tid := statsTenantScope(r)

	var query string
	var args []any
	args = append(args, days, limit) // $1 = days, $2 = limit

	if tid != "" {
		args = append(args, tid) // $3 = tenant_id
		query = `
			SELECT
				ul.raw_model_name                                              AS model,
				COALESCE(p.code, 'unknown')                                    AS provider_code,
				COUNT(*)                                                       AS total_requests,
				COALESCE(SUM(ul.total_tokens),
				         SUM(ul.prompt_tokens) + SUM(ul.completion_tokens), 0) AS total_tokens,
				COALESCE(SUM(ul.cost_usd), 0.0)                                AS total_cost_usd,
				COALESCE(AVG(ul.latency_ms), 0.0)                              AS avg_latency_ms
			FROM usage_ledger_with_current_month ul
			LEFT JOIN providers p ON p.id = ul.provider_id
			WHERE ul.tenant_id = $3
			  AND ul.ts >= now() - ($1 * INTERVAL '1 day')
			GROUP BY ul.raw_model_name, p.code
			ORDER BY total_cost_usd DESC, total_requests DESC
			LIMIT $2
		`
	} else {
		query = `
			SELECT
				ul.raw_model_name                                              AS model,
				COALESCE(p.code, 'unknown')                                    AS provider_code,
				COUNT(*)                                                       AS total_requests,
				COALESCE(SUM(ul.total_tokens),
				         SUM(ul.prompt_tokens) + SUM(ul.completion_tokens), 0) AS total_tokens,
				COALESCE(SUM(ul.cost_usd), 0.0)                                AS total_cost_usd,
				COALESCE(AVG(ul.latency_ms), 0.0)                              AS avg_latency_ms
			FROM usage_ledger_with_current_month ul
			LEFT JOIN providers p ON p.id = ul.provider_id
			WHERE ul.ts >= now() - ($1 * INTERVAL '1 day')
			GROUP BY ul.raw_model_name, p.code
			ORDER BY total_cost_usd DESC, total_requests DESC
			LIMIT $2
		`
	}

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		if IsMissingRelationError(err) {
			view := ReportMissingRelation(slog.Default(), "usageByModel", err)
			respPkg.WriteJSON(w, http.StatusOK, degradedList(view))
			return
		}
		writeInternalErr(w, "by-model query failed", err)
		return
	}
	defer rows.Close()

	type modelUsage struct {
		Model         string  `json:"model"`
		ProviderCode  string  `json:"provider_code"`
		TotalRequests int     `json:"total_requests"`
		TotalTokens   int     `json:"total_tokens"`
		TotalCostUSD  float64 `json:"total_cost_usd"`
		AvgLatencyMs  float64 `json:"avg_latency_ms"`
	}
	usage := make([]modelUsage, 0)
	for rows.Next() {
		var u modelUsage
		if err := rows.Scan(
			&u.Model,
			&u.ProviderCode,
			&u.TotalRequests,
			&u.TotalTokens,
			&u.TotalCostUSD,
			&u.AvgLatencyMs,
		); err != nil {
			warnRowSkip("usageByModel", err)
			continue
		}
		usage = append(usage, u)
	}
	if writeAggRowsErr(w, r.Context(), "usageByModel", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, usage)
}

func (h *Handler) usageByKey(w http.ResponseWriter, r *http.Request) {
	days := queryInt(r, "days", 7)
	if days < 1 {
		days = 1
	}
	if days > 90 {
		days = 90
	}
	limit := queryInt(r, "limit", 50)
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	tid := statsTenantScope(r)

	var query string
	var args []any
	args = append(args, days, limit) // $1 = days, $2 = limit

	if tid != "" {
		args = append(args, tid) // $3 = tenant_id
		query = `
			SELECT
				ul.api_key_id,
				ak.key_prefix,
				COUNT(*)                                       AS request_count,
				COALESCE(SUM(ul.cost_usd), 0.0)                AS cost_usd,
				COALESCE(SUM(ul.prompt_tokens), 0)             AS prompt_tokens,
				COALESCE(SUM(ul.completion_tokens), 0)         AS completion_tokens
			FROM usage_ledger_with_current_month ul
			LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
			WHERE ul.tenant_id = $3
			  AND ul.ts >= now() - ($1 * INTERVAL '1 day')
			GROUP BY ul.api_key_id, ak.key_prefix
			ORDER BY cost_usd DESC
			LIMIT $2
		`
	} else {
		query = `
			SELECT
				ul.api_key_id,
				ak.key_prefix,
				COUNT(*)                                       AS request_count,
				COALESCE(SUM(ul.cost_usd), 0.0)                AS cost_usd,
				COALESCE(SUM(ul.prompt_tokens), 0)             AS prompt_tokens,
				COALESCE(SUM(ul.completion_tokens), 0)         AS completion_tokens
			FROM usage_ledger_with_current_month ul
			LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
			WHERE ul.ts >= now() - ($1 * INTERVAL '1 day')
			GROUP BY ul.api_key_id, ak.key_prefix
			ORDER BY cost_usd DESC
			LIMIT $2
		`
	}

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		writeInternalErr(w, "by-key query failed", err)
		return
	}
	defer rows.Close()

	type keyUsage struct {
		APIKeyID         *int    `json:"api_key_id"`
		KeyPrefix        *string `json:"key_prefix"`
		RequestCount     int     `json:"request_count"`
		CostUSD          float64 `json:"cost_usd"`
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
	}
	usage := make([]keyUsage, 0)
	for rows.Next() {
		var u keyUsage
		if err := rows.Scan(
			&u.APIKeyID, &u.KeyPrefix,
			&u.RequestCount, &u.CostUSD,
			&u.PromptTokens, &u.CompletionTokens,
		); err != nil {
			warnRowSkip("usageByKey", err)
			continue
		}
		usage = append(usage, u)
	}
	if writeAggRowsErr(w, r.Context(), "usageByKey", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, usage)
}

func (h *Handler) usageKeyDetail(w http.ResponseWriter, r *http.Request) {
	remaining := r.URL.Path[len("/api/usage/"):]
	if remaining == "" {
		h.usageDashboard(w, r)
		return
	}

	parts := splitPath(remaining)
	keyIDStr := parts[0]
	keyID, err := strconv.Atoi(keyIDStr)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid key id", nil)
		return
	}
	// tenant_admin can only view usage for their own tenant's keys (Fix 8)
	if !h.assertKeyTenantScope(w, r, keyID) {
		return
	}

	if len(parts) > 1 {
		switch parts[1] {
		case "models":
			h.usageKeyModels(w, r, keyID)
			return
		case "trend":
			h.usageKeyTrend(w, r, keyID)
			return
		case "remaining":
			h.usageKeyRemaining(w, r, keyID)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	var keyPrefix string
	err = h.db.QueryRow(ctx, `SELECT COALESCE(key_prefix,'') FROM api_keys WHERE id = $1 AND COALESCE(status, 'active') <> 'revoked'`, keyID).Scan(&keyPrefix)
	if err != nil {
		writeLookupErr(w, "API key not found", err)
		return
	}

	// Resolve time range: explicit start/end takes precedence; otherwise
	// fall back to ?days=N (default 7). The start/end path is what
	// /keys/2 sends when the user picks a custom date range; previously
	// the backend silently ignored them and used the days default,
	// so custom-range data was always showing the last 7 days.
	startTime, endTime, rangeErr := resolveUsageTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}

	var totalReqs, promptTok, compTok, totalTok int
	var cost, avgLatency, successRate float64
	var uniqueModels int
	var firstAt, lastAt *time.Time
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0),
		       COALESCE(SUM(total_tokens),0), COALESCE(SUM(cost_usd),0)::float8,
		       COALESCE(AVG(latency_ms),0)::float8,
		       COALESCE(SUM(CASE WHEN success THEN 1 ELSE 0 END)::FLOAT / NULLIF(COUNT(*),0), 1.0),
		       COUNT(DISTINCT raw_model_name),
		       MIN(ts), MAX(ts)
		FROM usage_ledger_with_current_month WHERE api_key_id = $1 AND ts >= $2 AND ts < $3
	`, keyID, startTime, endTime).Scan(&totalReqs, &promptTok, &compTok, &totalTok, &cost, &avgLatency, &successRate, &uniqueModels, &firstAt, &lastAt); err != nil {
		slog.Warn("usageKeyDetail scan failed", "key_id", keyID, "error", err)
	}

	var gatewayRejected, upstreamFailed, peakRequests5m int
	_ = h.db.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE COALESCE(failure_stage, '') = 'gateway'
				OR COALESCE(failure_detail_code, '') LIKE 'gw_%'),
			COUNT(*) FILTER (WHERE COALESCE(failure_stage, '') = 'upstream'
				OR (NOT success AND COALESCE(failure_stage, '') = '' AND provider_id IS NOT NULL AND COALESCE(request_status, '') <> 'rate_limited')),
			COALESCE((
				SELECT MAX(bucket_count) FROM (
					SELECT COUNT(*) AS bucket_count
					  FROM request_logs_with_current_month rl2
					 WHERE rl2.api_key_id = $1
					   AND rl2.ts >= $2 AND rl2.ts < $3
					 GROUP BY date_trunc('hour', rl2.ts)
					        + (FLOOR(EXTRACT(minute FROM rl2.ts) / 5) * INTERVAL '5 minutes')
				) peaks
			), 0)
		FROM request_logs_with_current_month
		WHERE api_key_id = $1 AND ts >= $2 AND ts < $3
	`, keyID, startTime, endTime).Scan(&gatewayRejected, &upstreamFailed, &peakRequests5m)

	resp := map[string]any{
		"key_id":                  keyID,
		"key_prefix":              keyPrefix,
		"total_requests":          totalReqs,
		"total_prompt_tokens":     promptTok,
		"total_completion_tokens": compTok,
		"total_tokens":            totalTok,
		"total_cost_usd":          cost,
		"avg_latency_ms":          avgLatency,
		"success_rate":            successRate,
		"unique_models":           uniqueModels,
		"gateway_rejected":        gatewayRejected,
		"upstream_failed":         upstreamFailed,
		"peak_requests_5m":        peakRequests5m,
		"window_start":            startTime.Format(time.RFC3339),
		"window_end":              endTime.Format(time.RFC3339),
		"first_request_at":        nil,
		"last_request_at":         nil,
	}
	if firstAt != nil {
		resp["first_request_at"] = firstAt.Format(time.RFC3339)
	}
	if lastAt != nil {
		resp["last_request_at"] = lastAt.Format(time.RFC3339)
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) usageKeyModels(w http.ResponseWriter, r *http.Request, keyID int) {
	// tenant_admin can only view usage for their own tenant's keys (Fix 8)
	if !h.assertKeyTenantScope(w, r, keyID) {
		return
	}
	limit := queryInt(r, "limit", 50)
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	var keyExists int
	err := h.db.QueryRow(ctx, `SELECT 1 FROM api_keys WHERE id = $1`, keyID).Scan(&keyExists)
	if err != nil {
		writeLookupErr(w, "API key not found", err)
		return
	}

	startTime, endTime, rangeErr := resolveUsageTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT COALESCE(raw_model_name,'unknown'), COUNT(*),
		       COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0),
		       COALESCE(SUM(total_tokens),0), COALESCE(SUM(cost_usd),0)::float8,
		       COALESCE(AVG(latency_ms),0)::float8,
		       COALESCE(SUM(CASE WHEN success THEN 1 ELSE 0 END)::FLOAT / NULLIF(COUNT(*),0), 1.0),
		       MIN(ts), MAX(ts)
		FROM usage_ledger_with_current_month WHERE api_key_id = $1 AND ts >= $2 AND ts < $3
		GROUP BY raw_model_name ORDER BY SUM(cost_usd) DESC NULLS LAST LIMIT $4
	`, keyID, startTime, endTime, limit)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type modelUsage struct {
		Model            string  `json:"model"`
		RequestCount     int     `json:"request_count"`
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		TotalTokens      int     `json:"total_tokens"`
		CostUSD          float64 `json:"cost_usd"`
		AvgLatencyMs     float64 `json:"avg_latency_ms"`
		SuccessRate      float64 `json:"success_rate"`
		FirstUsedAt      *string `json:"first_used_at"`
		LastUsedAt       *string `json:"last_used_at"`
	}
	usage := make([]modelUsage, 0)
	for rows.Next() {
		var u modelUsage
		var firstAt, lastAt *time.Time
		if err := rows.Scan(&u.Model, &u.RequestCount, &u.PromptTokens, &u.CompletionTokens,
			&u.TotalTokens, &u.CostUSD, &u.AvgLatencyMs, &u.SuccessRate, &firstAt, &lastAt); err != nil {
			warnRowSkip("usageKeyModels", err)
			continue
		}
		if firstAt != nil {
			s := firstAt.Format(time.RFC3339)
			u.FirstUsedAt = &s
		}
		if lastAt != nil {
			s := lastAt.Format(time.RFC3339)
			u.LastUsedAt = &s
		}
		usage = append(usage, u)
	}
	if writeAggRowsErr(w, r.Context(), "usageKeyModels", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, usage)
}

func validateUsageTrendPeriod(period string) (string, error) {
	if period == "" {
		return "day", nil
	}
	switch period {
	case "minute", "hour", "day", "week", "month":
		return period, nil
	default:
		return "", fmt.Errorf("period must be one of: minute, hour, day, week, month")
	}
}

// minuteTrendMaxWindow allows calendar-aligned "最近 N 天" queries from
// resolveUsageTimeRange: start is truncated to UTC midnight, so a 3-day
// window can span up to 96h−1s (not a flat 72h).
const minuteTrendMaxWindow = 4*24*time.Hour - time.Second

func maxTrendWindow(period string) time.Duration {
	switch period {
	case "minute":
		return minuteTrendMaxWindow
	case "hour":
		return 31 * 24 * time.Hour
	default:
		return 366 * 24 * time.Hour
	}
}

func validateTrendGranularityWindow(start, end time.Time, period string) error {
	span := end.Sub(start)
	max := maxTrendWindow(period)
	if span > max {
		switch period {
		case "minute":
			return fmt.Errorf("minute granularity supports at most 3 days (got %.0f hours)", span.Hours())
		case "hour":
			return fmt.Errorf("hour granularity supports at most 31 days (got %.0f days)", span.Hours()/24)
		default:
			return fmt.Errorf("date range cannot exceed 366 days")
		}
	}
	return nil
}

func trendPeriodDateFormat(period string) string {
	switch period {
	case "minute", "hour":
		return "YYYY-MM-DD HH24:MI"
	case "week":
		return "IYYY-IW"
	case "month":
		return "YYYY-MM"
	default:
		return "YYYY-MM-DD"
	}
}

func (h *Handler) usageKeyTrend(w http.ResponseWriter, r *http.Request, keyID int) {
	// tenant_admin can only view usage for their own tenant's keys (Fix 8)
	if !h.assertKeyTenantScope(w, r, keyID) {
		return
	}
	period, periodErr := validateUsageTrendPeriod(queryString(r, "period"))
	if periodErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, periodErr.Error(), nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var keyExists int
	if err := h.db.QueryRow(ctx, `SELECT 1 FROM api_keys WHERE id = $1`, keyID).Scan(&keyExists); err != nil {
		writeLookupErr(w, "API key not found", err)
		return
	}

	startTime, endTime, rangeErr := resolveUsageTimeRange(r, 30)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}
	if windowErr := validateTrendGranularityWindow(startTime, endTime, period); windowErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, windowErr.Error(), nil)
		return
	}

	dateFormat := trendPeriodDateFormat(period)

	// generate_series fills buckets with zero rows so the trend chart
	// never skips empty days/weeks/months (avoids misleading line segments).
	rows, err := h.db.Query(ctx, `
		WITH buckets AS (
			SELECT generate_series(
				DATE_TRUNC($1, $4::timestamptz),
				DATE_TRUNC($1, $5::timestamptz - INTERVAL '1 microsecond'),
				('1 ' || $1)::interval
			) AS bucket
		),
		agg AS (
			SELECT DATE_TRUNC($1, ts) AS bucket,
			       COUNT(*)::int AS requests,
		       COALESCE(SUM(prompt_tokens), 0)::int AS prompt_tokens,
		       COALESCE(SUM(completion_tokens), 0)::int AS completion_tokens,
		       COALESCE(SUM(total_tokens), 0)::int AS total_tokens,
		       COALESCE(SUM(cost_usd), 0)::float8 AS cost_usd
		FROM usage_ledger_with_current_month
		WHERE api_key_id = $2 AND ts >= $4 AND ts < $5
		GROUP BY 1
		)
		SELECT TO_CHAR(b.bucket, $3) AS period,
		       COALESCE(a.requests, 0),
		       COALESCE(a.prompt_tokens, 0),
		       COALESCE(a.completion_tokens, 0),
		       COALESCE(a.total_tokens, 0),
		       COALESCE(a.cost_usd, 0)::float8
		FROM buckets b
		LEFT JOIN agg a ON a.bucket = b.bucket
		ORDER BY b.bucket
	`, period, keyID, dateFormat, startTime, endTime)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type trendEntry struct {
		Period           string  `json:"period"`
		Requests         int     `json:"requests"`
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		TotalTokens      int     `json:"total_tokens"`
		CostUSD          float64 `json:"cost_usd"`
	}
	trends := make([]trendEntry, 0)
	for rows.Next() {
		var t trendEntry
		if err := rows.Scan(&t.Period, &t.Requests, &t.PromptTokens, &t.CompletionTokens, &t.TotalTokens, &t.CostUSD); err != nil {
			warnRowSkip("usageKeyTrend", err)
			continue
		}
		trends = append(trends, t)
	}
	if writeAggRowsErr(w, r.Context(), "usageKeyTrend", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, trends)
}

// usageKeyTraffic returns per-5-minute request counts from _request_logs for
// a single API key.  Used by /keys/:id to show peak traffic and gateway vs
// upstream failure breakdown within the selected window.
func (h *Handler) usageKeyTraffic(w http.ResponseWriter, r *http.Request, keyID int) { //nolint:unused
	// tenant_admin can only view usage for their own tenant's keys (Fix 8)
	if !h.assertKeyTenantScope(w, r, keyID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	startTime, endTime, rangeErr := resolveUsageTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT
			date_trunc('hour', ts)
				+ (FLOOR(EXTRACT(minute FROM ts) / 5) * INTERVAL '5 minutes') AS bucket,
			COUNT(*) AS requests,
			COUNT(*) FILTER (WHERE success) AS success_count,
			COUNT(*) FILTER (WHERE request_status = 'failure') AS failure_count,
			COUNT(*) FILTER (
				WHERE COALESCE(failure_stage, '') = 'gateway'
				   OR COALESCE(failure_detail_code, '') LIKE 'gw_%'
			) AS gateway_rejected,
			COUNT(*) FILTER (WHERE COALESCE(failure_stage, '') = 'upstream') AS upstream_failed
		FROM request_logs_with_current_month
		WHERE api_key_id = $1 AND ts >= $2 AND ts < $3
		GROUP BY 1
		ORDER BY 1
	`, keyID, startTime, endTime)
	if err != nil {
		writeInternalErr(w, "traffic query failed", err)
		return
	}
	defer rows.Close()

	type bucket struct {
		Bucket          time.Time `json:"bucket"`
		Requests        int       `json:"requests"`
		SuccessCount    int       `json:"success_count"`
		FailureCount    int       `json:"failure_count"`
		GatewayRejected int       `json:"gateway_rejected"`
		UpstreamFailed  int       `json:"upstream_failed"`
	}
	buckets := make([]bucket, 0)
	peak := 0
	for rows.Next() {
		var b bucket
		if err := rows.Scan(&b.Bucket, &b.Requests, &b.SuccessCount, &b.FailureCount, &b.GatewayRejected, &b.UpstreamFailed); err != nil {
			warnRowSkip("usageKeyTraffic", err)
			continue
		}
		if b.Requests > peak {
			peak = b.Requests
		}
		buckets = append(buckets, b)
	}

	if writeAggRowsErr(w, r.Context(), "usageKeyTraffic", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"key_id":           keyID,
		"bucket_minutes":   5,
		"window_start":     startTime.Format(time.RFC3339),
		"window_end":       endTime.Format(time.RFC3339),
		"peak_requests_5m": peak,
		"buckets":          buckets,
	})
}

func (h *Handler) usageByApplication(w http.ResponseWriter, r *http.Request) {
	days := queryInt(r, "days", 30)
	if days < 1 {
		days = 1
	}
	if days > 365 {
		days = 365
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	tid := EffectiveTenantID(r)

	rows, err := h.db.Query(ctx, `
		SELECT
			COALESCE(app.code, 'unknown') AS application_code,
			COUNT(*) AS request_count,
			COALESCE(SUM(ul.cost_usd), 0.0) AS total_cost_usd,
			COALESCE(SUM(ul.total_tokens), 0) AS total_tokens,
			COALESCE(SUM(ul.prompt_tokens), 0) AS prompt_tokens,
			COALESCE(SUM(ul.completion_tokens), 0) AS completion_tokens,
			COUNT(DISTINCT ul.api_key_id) AS unique_keys,
			COUNT(DISTINCT ul.canonical_id) AS unique_models
		FROM usage_ledger_with_current_month ul
		LEFT JOIN applications app ON app.id = ul.application_id
		WHERE ul.tenant_id = $2
		  AND ul.ts >= now() - ($1 * INTERVAL '1 day')
		GROUP BY app.code
		ORDER BY total_cost_usd DESC
	`, days, tid)
	if err != nil {
		writeInternalErr(w, "by-application query failed", err)
		return
	}
	defer rows.Close()

	type appUsage struct {
		ApplicationCode  string  `json:"application_code"`
		RequestCount     int     `json:"request_count"`
		TotalCostUSD     float64 `json:"total_cost_usd"`
		TotalTokens      int     `json:"total_tokens"`
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		UniqueKeys       int     `json:"unique_keys"`
		UniqueModels     int     `json:"unique_models"`
	}
	usage := make([]appUsage, 0)
	for rows.Next() {
		var u appUsage
		if err := rows.Scan(&u.ApplicationCode, &u.RequestCount, &u.TotalCostUSD,
			&u.TotalTokens, &u.PromptTokens, &u.CompletionTokens,
			&u.UniqueKeys, &u.UniqueModels); err != nil {
			warnRowSkip("usageByApplication", err)
			continue
		}
		usage = append(usage, u)
	}
	if writeAggRowsErr(w, r.Context(), "usageByApplication", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, usage)
}

func (h *Handler) usageKeyRemaining(w http.ResponseWriter, r *http.Request, keyID int) {
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	days := queryInt(r, "days", 30)

	var keyPrefix string
	var budgetUSD *float64
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(key_prefix,''), budget_usd
		FROM api_keys WHERE id = $1 AND COALESCE(status, 'active') <> 'revoked'
	`, keyID).Scan(&keyPrefix, &budgetUSD)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "API key not found", nil)
		return
	}

	var spentUSD float64
	tid := EffectiveTenantID(r)
	if err := h.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(cost_usd), 0.0)
		FROM usage_ledger_with_current_month
		WHERE tenant_id = $3
		  AND api_key_id = $1
		  AND ts >= now() - ($2 * INTERVAL '1 day')
	`, keyID, days, tid).Scan(&spentUSD); err != nil {
		slog.Warn("usageKeyRemaining: spend query failed", "key_id", keyID, "error", err)
	}

	var remainingUSD *float64
	quotaOK := true
	if budgetUSD != nil {
		rem := *budgetUSD - spentUSD
		remainingUSD = &rem
		quotaOK = rem > 0
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"key_id":        keyID,
		"key_prefix":    keyPrefix,
		"budget_usd":    budgetUSD,
		"spent_usd":     spentUSD,
		"remaining_usd": remainingUSD,
		"quota_ok":      quotaOK,
	})
}

func (h *Handler) usageByTenant(w http.ResponseWriter, r *http.Request) {
	tenantID := queryString(r, "tenant")
	// tenant_admin: can only view their own tenant's usage.
	if IsTenantAdmin(r) {
		tenantID = GetTenantID(r)
	}
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant parameter required", nil)
		return
	}
	days := queryInt(r, "days", 30)
	if days < 1 {
		days = 1
	}
	if days > 365 {
		days = 365
	}

	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	type tenantUsage struct {
		TenantID       string  `json:"tenant_id"`
		TotalRequests  int     `json:"total_requests"`
		TotalPromptTok int     `json:"total_prompt_tokens"`
		TotalCompTok   int     `json:"total_completion_tokens"`
		TotalCostUSD   float64 `json:"total_cost_usd"`
		UniqueKeys     int     `json:"unique_keys"`
		UniqueModels   int     `json:"unique_models"`
		UniqueApps     int     `json:"unique_applications"`
	}

	var u tenantUsage
	err := h.db.QueryRow(ctx, `
		SELECT
			$1::text,
			COUNT(*),
			COALESCE(SUM(ul.prompt_tokens), 0),
			COALESCE(SUM(ul.completion_tokens), 0),
			COALESCE(SUM(ul.cost_usd), 0.0),
			COUNT(DISTINCT ul.api_key_id),
			COUNT(DISTINCT ul.canonical_id),
			COUNT(DISTINCT ul.application_id)
		FROM usage_ledger_with_current_month ul
		WHERE ul.tenant_id = $1
		  AND ul.ts >= now() - ($2 * INTERVAL '1 day')
	`, tenantID, days).Scan(
		&u.TenantID, &u.TotalRequests, &u.TotalPromptTok, &u.TotalCompTok,
		&u.TotalCostUSD, &u.UniqueKeys, &u.UniqueModels, &u.UniqueApps,
	)
	if err != nil {
		writeInternalErr(w, "tenant usage query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, u)
}

func (h *Handler) listTenants(w http.ResponseWriter, r *http.Request) {
	// tenant_admin: can only see their own tenant.
	if IsTenantAdmin(r) {
		tid := GetTenantID(r)
		ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
		defer cancel()
		rows, err := h.db.Query(ctx, `
			SELECT
				ak.tenant_id,
				COUNT(*) AS key_count,
				COALESCE(SUM(ak.total_requests), 0) AS total_requests,
				COALESCE(SUM(ak.total_prompt_tokens + ak.total_completion_tokens), 0) AS total_tokens,
				COALESCE(SUM(ak.total_cost_usd), 0)::float8 AS total_cost_usd
			FROM api_keys ak
			WHERE ak.tenant_id = $1
			GROUP BY ak.tenant_id
		`, tid)
		if err != nil {
			writeInternalErr(w, "tenants query failed", err)
			return
		}
		defer rows.Close()
		type tenantSummary struct {
			TenantID     string  `json:"tenant_id"`
			KeyCount     int     `json:"key_count"`
			TotalReqs    int64   `json:"total_requests"`
			TotalTokens  int64   `json:"total_tokens"`
			TotalCostUSD float64 `json:"total_cost_usd"`
		}
		tenants := make([]tenantSummary, 0)
		for rows.Next() {
			var t tenantSummary
			if err := rows.Scan(&t.TenantID, &t.KeyCount, &t.TotalReqs, &t.TotalTokens, &t.TotalCostUSD); err != nil {
				warnRowSkip("listTenants.cached", err)
				continue
			}
			tenants = append(tenants, t)
		}
		if writeAggRowsErr(w, r.Context(), "listTenants.cached", rows.Err()) {
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, tenants)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	rows, err := h.db.Query(ctx, `
		SELECT
			ak.tenant_id,
			COUNT(*) AS key_count,
			COALESCE(SUM(ak.total_requests), 0) AS total_requests,
			COALESCE(SUM(ak.total_prompt_tokens + ak.total_completion_tokens), 0) AS total_tokens,
			COALESCE(SUM(ak.total_cost_usd), 0)::float8 AS total_cost_usd
		FROM api_keys ak
		GROUP BY ak.tenant_id
		ORDER BY total_cost_usd DESC
	`)
	if err != nil {
		writeInternalErr(w, "tenants query failed", err)
		return
	}
	defer rows.Close()

	type tenantSummary struct {
		TenantID     string  `json:"tenant_id"`
		KeyCount     int     `json:"key_count"`
		TotalReqs    int64   `json:"total_requests"`
		TotalTokens  int64   `json:"total_tokens"`
		TotalCostUSD float64 `json:"total_cost_usd"`
	}
	tenants := make([]tenantSummary, 0)
	for rows.Next() {
		var t tenantSummary
		if err := rows.Scan(&t.TenantID, &t.KeyCount, &t.TotalReqs, &t.TotalTokens, &t.TotalCostUSD); err != nil {
			warnRowSkip("listTenants", err)
			continue
		}
		tenants = append(tenants, t)
	}
	if writeAggRowsErr(w, r.Context(), "listTenants", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, tenants)
}

// resolveUsageTimeRange parses the start/end and days query parameters
// for the per-key usage endpoints and returns the (start, end) pair
// to use in SQL.  Semantics:
//
//   - start + end provided  → use them as [start, end).  start is
//     inclusive at 00:00:00 **system timezone** (settings.system.timezone,
//     default Asia/Shanghai)；end is exclusive at 00:00:00 of the day
//     AFTER end in the same zone (so the end date itself is
//     included — matches user expectations
//     from a date picker). 返回值已换算为 UTC，与 timestamptz
//     存储口径一致且保持索引可用。
//   - start alone           → invalid; require end too.
//   - end alone             → invalid; require start too.
//   - neither               → fall back to [system-today - (defaultDays-1)
//     00:00, now)——与 boardPresetTimeRange 的「含今天」日历窗口对齐。
//
// Bounds-check: the range cannot exceed 366 days so a malicious caller
// cannot force a full-table scan on a multi-year window.
//
// 2026-11-20 时区轮：此前 start/end 按 time.Parse（UTC 零点）解释、
// days 回退按 now-N 截 UTC 零点 ⇒ 东8区用户选「今天」漏掉本地 00:00-08:00。
// 统一改走 settings.ParseSystemDate / SystemDayStart（系统时区日切）。
func resolveUsageTimeRange(r *http.Request, defaultDays int) (start, end time.Time, err error) {
	return resolveUsageTimeRangeInLocation(r, defaultDays, settings.SystemTimezoneLocation())
}

func resolveUsageTimeRangeInLocation(r *http.Request, defaultDays int, location *time.Location) (start, end time.Time, err error) {
	now := time.Now()
	startStr := queryString(r, "start")
	endStr := queryString(r, "end")

	if startStr == "" && endStr == "" {
		days := queryInt(r, "days", defaultDays)
		if days < 1 {
			days = 1
		}
		if days > 366 {
			days = 366
		}
		year, month, day := now.In(location).Date()
		todayStart := time.Date(year, month, day, 0, 0, 0, 0, location)
		return todayStart.AddDate(0, 0, -(days - 1)), now, nil
	}

	if startStr == "" || endStr == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("start and end must both be provided when using a custom range")
	}

	startDay, err1 := time.ParseInLocation(time.DateOnly, startStr, location)
	if err1 != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid start date: expected YYYY-MM-DD")
	}
	endDay, err2 := time.ParseInLocation(time.DateOnly, endStr, location)
	if err2 != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid end date: expected YYYY-MM-DD")
	}
	if endDay.Before(startDay) {
		return time.Time{}, time.Time{}, fmt.Errorf("end must be on or after start")
	}
	if endDay.Sub(startDay) > 366*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("date range cannot exceed 366 days")
	}

	// [start, end) — end is exclusive so the picker-selected end date
	// is fully included. 返回 UTC 瞬间（与 timestamptz 比较口径一致）。
	return startDay.UTC(), endDay.AddDate(0, 0, 1).UTC(), nil
}

// usageTopRankings 返回多维度的 Top5 用量排行（模型/客户端/用户/API Key/项目/任务）
func (h *Handler) usageTopRankings(w http.ResponseWriter, r *http.Request) {
	startTime, endTime, rangeErr := resolveUsageTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	tid := EffectiveTenantIDAll(r)

	// ★ 2026-11-23 深链钉住轮：可选过滤（供应商 / 模型 / API Key）。
	//
	//	深链钉住某个维度后（例如从会话分析「Top5 供应商」点进来），页面**下方**
	//	的「用量排行榜」也必须跟着那个维度走 —— 否则同一屏里上半部分是该供应商的
	//	数据、下半部分还是全站的 ⇒ 口径打架（"界面显示的 ≠ 数据反映的"）。
	//	★ 参数缺省 = 不过滤 ⇒ 与改动前逐字等价，其它调用方不受影响。
	//	★ 模型口径与趋势序列端点同源（usageTrendModelExprRL / usageTrendModelExpr
	//	  共用一份模板）⇒ 图表选中的模型与排行榜里看到的模型是同一批行。
	trendFilters := usageTrendFiltersFromRequest(r)

	// 支持通过查询参数控制返回数量，用户默认 Top10，其他维度默认 Top5
	defaultLimit := 5
	usersLimit := queryInt(r, "users_limit", 10)
	if usersLimit < 1 {
		usersLimit = 10
	}
	if usersLimit > 50 {
		usersLimit = 50
	}

	type RankingEntry struct {
		Name         string  `json:"name"`
		RequestCount int     `json:"request_count"`
		TotalTokens  int     `json:"total_tokens"`
		TotalCostUSD float64 `json:"total_cost_usd"`
	}

	type TopRankingsResponse struct {
		TopModels      []RankingEntry `json:"top_models"`
		TopClients     []RankingEntry `json:"top_clients"`
		TopUsers       []RankingEntry `json:"top_users"`
		TopAPIKeys     []RankingEntry `json:"top_api_keys"`
		TopProjects    []RankingEntry `json:"top_projects"`
		TopTasks       []RankingEntry `json:"top_tasks"`
		Degraded       bool           `json:"degraded,omitempty"`
		DegradedReason string         `json:"degraded_reason,omitempty"`
	}

	response := TopRankingsResponse{
		TopModels:   make([]RankingEntry, 0),
		TopClients:  make([]RankingEntry, 0),
		TopUsers:    make([]RankingEntry, 0),
		TopAPIKeys:  make([]RankingEntry, 0),
		TopProjects: make([]RankingEntry, 0),
		TopTasks:    make([]RankingEntry, 0),
	}

	// 通用查询函数
	queryTopN := func(dimension string, column string, limit int) ([]RankingEntry, error) {
		whereClause := "WHERE rl.ts >= $1 AND rl.ts < $2"
		args := []any{startTime, endTime}
		if tid != "" {
			whereClause += " AND rl.tenant_id = $3"
			args = append(args, tid)
		}
		// ★ 深链钉住轮：维度过滤（供应商 / 模型 / API Key）——与趋势序列同口径。
		if trendFilters.providerID > 0 {
			whereClause += fmt.Sprintf(" AND rl.provider_id = $%d", len(args)+1)
			args = append(args, trendFilters.providerID)
		}
		if trendFilters.apiKeyID > 0 {
			whereClause += fmt.Sprintf(" AND rl.api_key_id = $%d", len(args)+1)
			args = append(args, trendFilters.apiKeyID)
		}
		if len(trendFilters.models) > 0 {
			whereClause += fmt.Sprintf(" AND %s = ANY($%d)", usageTrendModelExprRL, len(args)+1)
			args = append(args, trendFilters.models)
		}
		// ★ 五维排行过滤（2026-11-23 用量趋势深链轮）：深链带 client_model /
		//   end_user_id / api_key_prefix / application_code / task_type 时，
		//   **排行卡片本身**也要按这些维度收敛 —— 否则页面下半屏（排行）与
		//   上半屏（图表）、以及 URL 承诺的条件**三者口径打架**
		//   （实测：URL 带 end_user_id，图表已过滤、排行仍是全站）。
		//   ★ 谓词复用 logs.go 的同一份（别名 rl）⇒ 排行分组键与过滤谓词同源。
		if dimClauses, dimArgs, _ := buildRankingDimensionClausesFor(trendFilters.dims, "rl", len(args)+1); len(dimClauses) > 0 {
			for _, c := range dimClauses {
				whereClause += " AND " + c
			}
			args = append(args, dimArgs...)
		}

		query := fmt.Sprintf(`
			SELECT
				COALESCE(%s, 'unknown') AS name,
				COUNT(*) AS request_count,
				COALESCE(SUM(rl.total_tokens), 0) AS total_tokens,
				COALESCE(SUM(rl.cost_usd), 0.0) AS total_cost_usd
			FROM request_logs_with_current_month rl
			%s
			GROUP BY %s
			ORDER BY total_cost_usd DESC, total_tokens DESC, request_count DESC
			LIMIT %d
		`, column, whereClause, column, limit)

		rows, err := h.db.Query(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		entries := make([]RankingEntry, 0)
		for rows.Next() {
			var entry RankingEntry
			if err := rows.Scan(&entry.Name, &entry.RequestCount, &entry.TotalTokens, &entry.TotalCostUSD); err != nil {
				warnRowSkip("usageTopRankings:"+dimension, err)
				continue
			}
			entries = append(entries, entry)
		}
		return entries, rows.Err()
	}

	// Top 模型
	if entries, err := queryTopN("models", "rl.outbound_model", defaultLimit); err == nil {
		response.TopModels = entries
	} else if IsMissingRelationError(err) {
		respPkg.
			// ★ 2026-11-22 审计轮修正（降级标记门 TestDegradePayloadsCarryMarker 红）：
			//	canonical 视图缺失 ⇒ 载荷必须带 degraded 标记，否则调用方无法区分
			//	「算不出来」与「真的没有数据」。
			//	⚠ 形状必须是**结构体字面量**（"Degraded: true"）：仓内的降级标记门
			//	（admin/degrade_marker_test.go 的 markerPatterns）只认构造期写法，
			//	不认事后赋值 `response.Degraded = true` ⇒ 事后赋值会被门判「未标记」。
			//	⇒ 这里直接写出降级载荷并返回（同一视图缺失时其余 5 个维度同样算不出来）。
			WriteJSON(w, http.StatusOK, TopRankingsResponse{
				Degraded:       true,
				DegradedReason: "request_logs view not available",
			})
		return
	} else {
		slog.Warn("usageTopRankings: top models query failed", "error", err)
		response.Degraded = true
		response.DegradedReason = "top models ranking unavailable"
	}

	// Top 客户端
	//
	// ★★ 2026-12-02 轮修正：**分组键此前是 client_model** ⇒ 而那一列存的是
	//   **客户端请求的那个模型名**（不是客户端身份）⇒ ⇒ 「Top 5 客户端」显示的
	//   其实是「Top 5 模型」（实测 211 现役 top-rankings v2：top_clients 与
	//   top_models 几乎逐条一样：claude-sonnet-5-5 / claude-opus-5-5 / …）。
	//   ⇒ 改按**客户端身份**分组（agent_name → client_profile → identity_hash
	//   前 8 位 → 'unknown'；口径见 internal/clientidentity）。
	//
	// ★ 与过滤侧共用 clientIdentityExpr（见 admin/ranking_client_identity.go）：
	//   空串/NULL 归 'unknown' ⇒ 排行显示 'unknown'、过滤按 'unknown' 也能命中
	//   ⇒ 卡片条数与点进去的条数一致。
	if entries, err := queryTopN("clients", clientIdentityExpr(), defaultLimit); err == nil {
		response.TopClients = entries
	} else {
		slog.Warn("usageTopRankings: top clients query failed", "error", err)
		response.Degraded = true
		response.DegradedReason = "top clients ranking unavailable"
	}

	// Top 用户（使用 Top10）
	//
	// 2026-11-23（修正「Top 10 用户」口径与显示）：
	// `end_user_id` 列存的是**客户端上报的 `user` 字段原值**（resolveEndUser
	// 的 body-sniff 兜底），而某些客户端把 `user` 报成了 JSON **对象**：
	//   {"device_id":"50f0282d-…","account_uuid":"","session_id":"5d131116-…"}
	// ⇒ 直接 GROUP BY 该列会有两个问题：
	//   ① 显示：整段 JSON 被当成「用户名」渲染（界面上一坨被截断的 JSON）；
	//   ② 口径：该 JSON 内含 session_id ⇒ 实际按**会话**分组，
	//      「Top 10 用户」里 9 条是同一个 device_id 的 9 个不同会话。
	// 现网实测（211，request_logs_with_current_month）：
	//   end_user_id 形态分布 = anonymous 379,142 / NULL 38,657 / JSON 14,674 / 纯 id 49
	//   JSON 行的 distinct device_id = 1、distinct session_id = 117、account_uuid 全空
	// ⇒ **device_id 才是真实用户标识**（account_uuid 在现网恒空，不可依赖）。
	//
	// ★ 排行侧与过滤侧**共用同一个表达式**（userIdentityExpr，见 admin/logs.go）：
	//   排行按它分组、显示名取它；点进日志页时过滤侧也拿它做等值匹配
	//   ⇒ ⇒ 卡片上的 request_count 与点进去看到的条数**逐条对得上**。
	//   ★ 两边各写一份表达式 ⇒ 改了一边忘了另一边就是「卡片 14,674 / 点进去 0 条」。
	if entries, err := queryTopN("users", userIdentityExpr, usersLimit); err == nil {
		response.TopUsers = entries
	} else {
		slog.Warn("usageTopRankings: top users query failed", "error", err)
		response.Degraded = true
		response.DegradedReason = "top users ranking unavailable"
	}

	// Top API Keys (需要关联 api_keys 表获取前缀)
	apiKeyQuery := `
		SELECT
			COALESCE(ak.key_prefix || '...' || COALESCE(ak.key_alias, ak.owner_user, ''), 'unknown') AS name,
			COUNT(*) AS request_count,
			COALESCE(SUM(rl.total_tokens), 0) AS total_tokens,
			COALESCE(SUM(rl.cost_usd), 0.0) AS total_cost_usd
		FROM request_logs_with_current_month rl
		LEFT JOIN api_keys ak ON ak.id = rl.api_key_id
	`
	whereClause := "WHERE rl.ts >= $1 AND rl.ts < $2 AND rl.api_key_id IS NOT NULL"
	args := []any{startTime, endTime}
	if tid != "" {
		whereClause += " AND rl.tenant_id = $3"
		args = append(args, tid)
	}
	// ★ 深链钉住轮：API Key 维度这条查询自带 JOIN（api_keys），过滤条件要单加一份
	//   （不能复用 queryTopN 的 whereClause —— 它的占位符编号从 $1/$2 起算）。
	if trendFilters.providerID > 0 {
		whereClause += fmt.Sprintf(" AND rl.provider_id = $%d", len(args)+1)
		args = append(args, trendFilters.providerID)
	}
	if trendFilters.apiKeyID > 0 {
		whereClause += fmt.Sprintf(" AND rl.api_key_id = $%d", len(args)+1)
		args = append(args, trendFilters.apiKeyID)
	}
	if len(trendFilters.models) > 0 {
		whereClause += fmt.Sprintf(" AND %s = ANY($%d)", usageTrendModelExprRL, len(args)+1)
		args = append(args, trendFilters.models)
	}
	// ★ 五维排行过滤：这条查询自带 JOIN（占位符编号另起）⇒ 过滤条件要单加一份
	//   （谓词形状仍复用 logs.go 的同一份，别名 rl）。
	if dimClauses, dimArgs, _ := buildRankingDimensionClausesFor(trendFilters.dims, "rl", len(args)+1); len(dimClauses) > 0 {
		for _, c := range dimClauses {
			whereClause += " AND " + c
		}
		args = append(args, dimArgs...)
	}
	apiKeyQuery += whereClause + fmt.Sprintf(`
		GROUP BY ak.key_prefix, ak.key_alias, ak.owner_user
		ORDER BY total_cost_usd DESC, total_tokens DESC, request_count DESC
		LIMIT %d
	`, defaultLimit)
	if rows, err := h.db.Query(ctx, apiKeyQuery, args...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var entry RankingEntry
			if err := rows.Scan(&entry.Name, &entry.RequestCount, &entry.TotalTokens, &entry.TotalCostUSD); err == nil {
				response.TopAPIKeys = append(response.TopAPIKeys, entry)
			}
		}
		// ★ rows 终检：迭代中断（连接断开 / 服务端错误）时 rows.Next() 会提前
		//   返回 false ⇒ 不看 rows.Err() 就会把**半截排行**当成完整排行交出去
		//   （silent truncation ⇒ 看板少了几行却看不出来）。
		//   ★ 口径与本函数其它分支一致：查询失败即报降级（不是静默少几行）。
		if err := rows.Err(); err != nil {
			slog.Warn("usageTopRankings: top api keys rows iteration failed", "error", err)
			response.Degraded = true
			response.DegradedReason = "top api keys ranking unavailable"
		}
	} else {
		slog.Warn("usageTopRankings: top api keys query failed", "error", err)
		response.Degraded = true
		response.DegradedReason = "top api keys ranking unavailable"
	}

	// Top 项目（application）
	//
	// ★ 与过滤侧共用 dimensionIdentityExpr（空串/NULL ⇒ 'unknown'）。
	if entries, err := queryTopN("projects", dimensionIdentityExpr("application_code"), defaultLimit); err == nil {
		response.TopProjects = entries
	} else {
		slog.Warn("usageTopRankings: top projects query failed", "error", err)
		response.Degraded = true
		response.DegradedReason = "top projects ranking unavailable"
	}

	// Top 任务（task_type）
	//
	// ★ 与过滤侧共用 dimensionIdentityExpr（空串/NULL ⇒ 'unknown'）。
	//   ★★ 实测现网 task_type 的**最大一组原值就是空串**（211：66,638 行）
	//     ⇒ 改之前排行卡片第一行渲染成**空白**、点击过去过滤值为空被后端忽略
	//     ⇒ 落点是**未筛选的全量**（与「过滤失效」同一种症状、另一条路径）。
	if entries, err := queryTopN("tasks", dimensionIdentityExpr("task_type"), defaultLimit); err == nil {
		response.TopTasks = entries
	} else {
		slog.Warn("usageTopRankings: top tasks query failed", "error", err)
		response.Degraded = true
		response.DegradedReason = "top tasks ranking unavailable"
	}
	respPkg.WriteJSON(w, http.StatusOK, response)
}
