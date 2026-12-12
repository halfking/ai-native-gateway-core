// Package admin — auto-route analytics endpoints (Phase 2a/2b).
//
//	GET /api/admin/auto-route/analytics/matrix
//	GET /api/admin/auto-route/analytics/flow
//	GET /api/admin/auto-route/analytics/model-task-index
//	GET /api/admin/auto-route/analytics/decision/{request_id}
//	GET /api/admin/auto-route/analytics/funnel
//
// NOTE: All SELECTs on tenant-scoped tables (_request_logs,
// routing_decision_log) in this file are wrapped with tenantLogsClause()
// (admin/session_tenant.go) — adds "AND tenant_id = $N" for tenant_admin
// callers on non-default tenants. Super-admin / legacy admin_key /
// default-tenant callers see all rows.
package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/internal/probekind"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// SpecifiedModelTaskKey is the synthetic task_type label used to bucket
// "client specified a model" requests in analytics. The double-underscore
// prefix protects against collision with any future real task_type values
// emitted by the L1 classifier.
const SpecifiedModelTaskKey = "__specified__"

// SpecifiedModelDisplayLabel is the human-readable label rendered in the
// analytics UI. The backend always emits SpecifiedModelTaskKey; the
// frontend may substitute this label at render time.
const SpecifiedModelDisplayLabel = "指定模型"

// AnalyticsHandlers serves matrix / flow / model-task-index endpoints.
type AnalyticsHandlers struct {
	db *pgxpool.Pool
}

// NewAnalyticsHandlers constructs the analytics handler set.
func NewAnalyticsHandlers(db *pgxpool.Pool) *AnalyticsHandlers {
	return &AnalyticsHandlers{db: db}
}

// RegisterAnalyticsRoutes mounts analytics endpoints onto the admin mux.
func (h *AnalyticsHandlers) RegisterAnalyticsRoutes(mux *http.ServeMux, adminWrap func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/admin/auto-route/analytics/matrix", adminWrap(h.handleMatrix))
	mux.HandleFunc("/api/admin/auto-route/analytics/flow", adminWrap(h.handleFlow))
	mux.HandleFunc("/api/admin/auto-route/analytics/model-task-index", adminWrap(h.handleModelTaskIndex))
	mux.HandleFunc("/api/admin/auto-route/analytics/funnel", adminWrap(h.handleFunnel))
	mux.HandleFunc("/api/admin/auto-route/analytics/decision/", adminWrap(h.handleDecisionReplay))
}

// parseAnalyticsWindow resolves the ?window= query parameter shared by the
// analytics matrix / flow / funnel endpoints.
//
// 2026-11-19 时间范围统一轮：在既有 24h / 7d 两档之外接受 Nd 形式
// （1..90 天，如 window=3d / 14d / 30d / 90d），与全站 KxDateRangePicker
// 的 span 口径对齐。24h/7d 字面量保留原语义；7d 仍可命中
// routing_analytics_7d 物化视图（useMaterializedView 只认 "7d" 标签，
// 其它窗口自动走基表，freshness 优先）。非法值回落 7d（旧行为）。
func parseAnalyticsWindow(raw string) (string, time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "7d":
		return "7d", 7 * 24 * time.Hour, nil
	case "24h":
		return "24h", 24 * time.Hour, nil
	}
	// Nd 形式：1..90 天。"0d"/"91d"/"abc" 一律回落 7d。
	if len(s) >= 2 && s[len(s)-1] == 'd' {
		if n, err := strconv.Atoi(s[:len(s)-1]); err == nil && n >= 1 && n <= 90 {
			return fmt.Sprintf("%dd", n), time.Duration(n) * 24 * time.Hour, nil
		}
	}
	return "", 0, fmt.Errorf("window must be 24h, 7d, or Nd (1-90 days)")
}

func parseAnalyticsMetric(raw string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(raw))
	if m == "" {
		return "count", nil
	}
	switch m {
	case "count", "success_rate", "p95_ms", "cost_usd":
		return m, nil
	default:
		return "", fmt.Errorf("metric must be one of: count, success_rate, p95_ms, cost_usd")
	}
}

// buildMatrixQuery assembles the SELECT query used by handleMatrix.
// Extracted so it can be unit-tested without a real database.
//
// Axis orientation (2026-06-22 swap):
//   - ROW  = model   (canonical, alias-collapsed). Was col before the swap.
//   - COL  = task_type | work_type, depending on rowDim. Was row before.
//
// The query buckets auto requests by their L1 task_type and explicit-model
// requests under the synthetic __specified__ task label. The model axis
// falls back from outbound_model to client_model so that explicit-model
// requests still appear in the heatmap even when no L1/L2 rewrite
// populated outbound_model.
//
// Why swap: with 50+ models and only 7-8 task types, putting models on
// rows makes the table tall and narrow — easy to scan each model's full
// task distribution without horizontal scroll.
//
// 2026-06-24 fix: the explicit-model branch used `is_auto_request = FALSE`,
// which excludes rows where is_auto_request IS NULL (PG three-valued
// logic). Historical _request_logs rows have is_auto_request IS NULL because
// the writer only learned to set TRUE/FALSE later. The query now uses
// `is_auto_request IS NOT TRUE` so NULL rows are admitted alongside TRUE
// auto requests.
// buildMatrixQuery 构造基表 matrix 查询。
//
// ★ 2026-11-23 批判式审计轮：时间谓词参数化（timeWhere）。
//   - 预设窗口（days/window）：`ts >= NOW() - $1::interval`（旧语义逐字不变）；
//   - 自定义区间（start/end）：`ts >= $1 AND ts < $2`（参数化时间戳）。
//     ⇒ 两种形态共用同一段查询骨架，只换 WHERE 里的时间条件与参数个数。
//
// timeWhere 为可选参数：省略时用预设形态（保持既有调用点与单测的签名兼容）。
func buildMatrixQuery(rowDim, metric string, timeWhereOpt ...string) (string, error) {
	timeWhere := "ts >= NOW() - $1::interval"
	if len(timeWhereOpt) > 0 && timeWhereOpt[0] != "" {
		timeWhere = timeWhereOpt[0]
	}
	if rowDim != "task_type" && rowDim != "work_type" {
		return "", fmt.Errorf("row must be task_type or work_type")
	}
	switch metric {
	case "count", "success_rate", "p95_ms", "cost_usd":
	default:
		return "", fmt.Errorf("metric must be one of: count, success_rate, p95_ms, cost_usd")
	}

	var metricExpr string
	switch metric {
	case "count":
		metricExpr = "COUNT(*)::float8"
	case "success_rate":
		metricExpr = "AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END)"
	case "p95_ms":
		metricExpr = "percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)"
	case "cost_usd":
		metricExpr = "COALESCE(SUM(cost_usd), 0)"
	}

	// Row = model. Falls back outbound_model -> client_model for explicit-model
	// requests where the gateway did not rewrite the body.
	rowExpr := "COALESCE(NULLIF(outbound_model, ''), client_model)"
	rowNullFilter := "COALESCE(NULLIF(outbound_model, ''), client_model) IS NOT NULL"

	// Col = task or work_type. Same effective-task logic as before; the
	// __specified__ synthetic key still appears as a column. The col
	// null filter is the same one used previously for the row axis;
	// the row axis (now model) is gated by its own rowNullFilter above.
	colExpr := fmt.Sprintf(`COALESCE(NULLIF(task_type, ''), CASE WHEN is_auto_request THEN 'unknown' ELSE '%s' END)`, SpecifiedModelTaskKey)
	if rowDim == "work_type" {
		colExpr = `COALESCE(NULLIF(work_type, ''), 'unknown')`
	}

	return fmt.Sprintf(`
		SELECT %s AS row_key,
		       %s AS col_key,
		       %s AS val
		FROM routing_analytics_source
		WHERE %s
		  AND %s
		  AND %s IS NOT NULL
		  AND %s
		  AND (
		    is_auto_request = TRUE
		    OR (is_auto_request IS NOT TRUE AND client_model IS NOT NULL AND client_model <> '')
		  )
		GROUP BY (%s), (%s)
	`, rowExpr, colExpr, metricExpr, timeWhere, rowNullFilter, colExpr, businessRequestFilter(""), rowExpr, colExpr), nil
}

// businessRequestFilter returns the shared predicate used by routing
// analytics to exclude self-check/probe traffic while retaining historical
// rows whose origin_stage was never populated. alias is optional (for joined
// queries, e.g. "rl").
//
// origin_stage 排除集来自 internal/probekind.SQLStageList()（SSOT）——
// 2026-11-02 探测隔离方案：禁止再手写一份 stage 字面量。
func businessRequestFilter(alias string) string {
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	return fmt.Sprintf(`COALESCE(%sorigin_stage, '') NOT IN (%s)
		  AND COALESCE(%stask_type, '') <> 'probe_triggered'
		  AND COALESCE(%srequest_id, '') NOT LIKE 'probe-%%'`, prefix, probekind.SQLStageList(), prefix, prefix)
}

// probeRequestFilter 是 businessRequestFilter 的对偶：只保留探测标记行。
//
// ★ 2026-11-02 U4：本谓词只作用于**业务表**（rl = session_turns_hot ∪
// session_turns）。物理隔离开启后，**新**探测在 session_turns_probe_hot，
// 必须走 /api/admin/probe/lane/requests。因此 /api/logs?lane=probe（及
// 别名 probe_history）读到的永远是隔离开启**前**留在业务表上的历史行
// —— 响应必须标 source=history（见 listLogs），不得被误读成「当前探测」。
func probeRequestFilter(alias string) string {
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	return fmt.Sprintf(`(COALESCE(%sorigin_stage, '') IN (%s)
		  OR COALESCE(%stask_type, '') = 'probe_triggered'
		  OR COALESCE(%srequest_id, '') LIKE 'probe-%%')`, prefix, probekind.SQLStageList(), prefix, prefix)
}

// isLogsProbeHistoryLane reports whether the lane param selects the
// business-table historical probe view (U4). Accepts both the legacy
// name "probe" and the explicit alias "probe_history".
func isLogsProbeHistoryLane(lane string) bool {
	return lane == "probe" || lane == "probe_history"
}

// resolveLogsTrafficLanePredicate 决定请求列表默认业务隔离谓词。
//
//	lane=all 或 includeProbe → 不加谓词（显式全量）
//	lane=probe / probe_history → 仅业务表上的历史探测行（见 probeRequestFilter）
//	其余（含空 / business）→ 默认排除探测（历史兜底；物理分表后新探测本就不在业务表）
func resolveLogsTrafficLanePredicate(lane string, includeProbe bool, alias string) string {
	if includeProbe || lane == "all" {
		return ""
	}
	if isLogsProbeHistoryLane(lane) {
		return probeRequestFilter(alias)
	}
	return businessRequestFilter(alias)
}

// effectiveTaskExpr returns the SQL expression that produces the row
// axis key for both auto and explicit-model requests. Auto requests use
// their L1-classified task_type (or 'unknown' if the classifier missed);
// explicit-model requests collapse to the synthetic SpecifiedModelTaskKey
// so the heatmap/Sankey can show "client chose model X" as a first-class
// row instead of a silent gap.
func effectiveTaskExpr() string {
	return fmt.Sprintf(`COALESCE(NULLIF(task_type, ''), CASE WHEN is_auto_request THEN 'unknown' ELSE '%s' END)`, SpecifiedModelTaskKey)
}

// effectiveModelExpr returns the SQL expression that produces the
// column axis key: outbound_model for auto requests (where the gateway
// rewrites the body), client_model for explicit-model requests (where
// no rewrite happens and outbound_model is typically NULL).
func effectiveModelExpr() string {
	return `COALESCE(NULLIF(outbound_model, ''), client_model)`
}

// buildFlowL12Query assembles the L1→L2 (task → model) Sankey SELECT.
// It is a pure helper kept separate from the handler so the SQL can be
// unit-tested without standing up a database.
//
// 2026-06-24 fix: see buildMatrixQuery — uses `is_auto_request IS NOT TRUE`
// so historical rows with NULL is_auto_request are not silently dropped.
func buildFlowL12Query(timeWhereOpt ...string) string {
	timeWhere := "ts >= NOW() - $1::interval"
	if len(timeWhereOpt) > 0 && timeWhereOpt[0] != "" {
		timeWhere = timeWhereOpt[0]
	}
	taskExpr := effectiveTaskExpr()
	modelExpr := effectiveModelExpr()
	return fmt.Sprintf(`
		SELECT %s AS src,
		       %s AS dst,
		       COUNT(*)::float8 AS val
		FROM routing_analytics_source
		WHERE %s
		  AND %s IS NOT NULL
		  AND %s
		  AND (
		    is_auto_request = TRUE
		    OR (is_auto_request IS NOT TRUE AND client_model IS NOT NULL AND client_model <> '')
		  )
		GROUP BY (%s), (%s)
	`, taskExpr, modelExpr, timeWhere, taskExpr, businessRequestFilter(""), taskExpr, modelExpr)
}

// buildFlowL23Query assembles the L2→L3 (model × task → provider)
// Sankey SELECT. The task column still carries the synthetic
// __specified__ key for explicit-model requests so the Sankey link
// color matches the heatmap row.
//
// 2026-06-24 fix: see buildMatrixQuery — uses
// `rl.is_auto_request IS NOT TRUE` so historical rows with NULL
// is_auto_request are not silently dropped.
func buildFlowL23Query(timeWhereOpt ...string) string {
	timeWhere := "rl.ts >= NOW() - $1::interval"
	if len(timeWhereOpt) > 0 && timeWhereOpt[0] != "" {
		timeWhere = timeWhereOpt[0]
	}
	taskExpr := effectiveTaskExpr()
	modelExpr := effectiveModelExpr()
	return fmt.Sprintf(`
		SELECT %s AS task_type,
		       %s AS src,
		       COALESCE(p.display_name, 'unknown') AS dst,
		       COUNT(*)::float8 AS val
		FROM routing_analytics_source rl
		LEFT JOIN providers p ON p.id = COALESCE(rl.provider_id, (
		    SELECT cr.provider_id FROM credentials cr WHERE cr.id = rl.credential_id LIMIT 1
		))
		WHERE %s
		  AND %s IS NOT NULL
		  AND %s
		  AND (
		    rl.is_auto_request = TRUE
		    OR (rl.is_auto_request IS NOT TRUE AND rl.client_model IS NOT NULL AND rl.client_model <> '')
		  )
		GROUP BY (%s), (%s), p.display_name
	`, taskExpr, modelExpr, timeWhere, taskExpr, businessRequestFilter("rl"), taskExpr, modelExpr)
}

// handleMatrix returns a canonical_model × row_dim heatmap.
//
// Query params: window=24h|7d, row=task_type|work_type, metric=count|success_rate|p95_ms|cost_usd
// Row keys are canonical model names (meta.row_aliases maps canonical → raw
// outbound/client names). Column keys are task_type or work_type values
// depending on the row query param.
//
// Axis orientation (2026-06-22 swap): rows = models, columns = tasks.
// The frontend renders the matrix directly from data.rows / data.cols;
// swapping at the source keeps the API contract aligned with the visual.
func (h *AnalyticsHandlers) handleMatrix(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	windowLabel, windowDur, err := parseAnalyticsWindow(r.URL.Query().Get("window"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	// 2026-11-23 批判式审计轮：同时接受真实区间 ?start=&end=。
	// 此前 start/end 被静默忽略 ⇒ 前端组件里选的自定义区间拿到的是别的窗口。
	statsRange, rangeErr := parseStatsTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}
	customRange := statsRange.Custom
	if customRange {
		windowLabel = statsRange.label()
		windowDur = time.Duration(statsRange.Hours) * time.Hour
	}
	rowDim := strings.TrimSpace(r.URL.Query().Get("row"))
	if rowDim == "" {
		rowDim = "task_type"
	}
	if rowDim != "task_type" && rowDim != "work_type" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "row must be task_type or work_type", nil)
		return
	}
	metric, err := parseAnalyticsMetric(r.URL.Query().Get("metric"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var query string
	var args []any

	// Try to use materialized view for better performance
	//
	// 2026-11-23：自定义区间**不走物化视图**——MV 只覆盖固定窗口
	// （useMaterializedView 按 windowLabel 选），用它会把自定义区间
	// 悄悄换成 MV 的窗口（与「静默改写」同一类缺陷）。
	useMV := !customRange && useMaterializedView(ctx, h.db, windowLabel)
	if useMV {
		query, err = buildMatrixQueryMaterialized(rowDim, metric)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		tenantFrag, tenantArgs, _ := tenantLogsClause(r, 1)
		args = []any{}
		if tenantFrag != "" {
			// Inject tenant filter for materialized view
			query = strings.Replace(query, "WHERE ", "WHERE tenant_id = $1 AND ", 1)
			args = append(args, tenantArgs...)
		}
	} else {
		// Fallback to base view
		//
		// 2026-11-23：时间谓词两种形态——
		//   预设：`ts >= NOW() - $1::interval`（$1 = 秒数字符串，旧语义不变）
		//   自定义：`ts >= $1 AND ts < $2`（参数化时间戳）
		timeWhere := "ts >= NOW() - $1::interval"
		var tenantFrag string
		var tenantArgs []any
		if customRange {
			timeWhere = "ts >= $1 AND ts < $2"
			tenantFrag, tenantArgs, _ = tenantLogsClause(r, 3)
			args = []any{statsRange.Start, statsRange.End}
		} else {
			tenantFrag, tenantArgs, _ = tenantLogsClause(r, 2)
			args = []any{fmt.Sprintf("%d seconds", int(windowDur.Seconds()))}
		}
		query, err = buildMatrixQuery(rowDim, metric, timeWhere)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		if tenantFrag != "" {
			query = strings.Replace(query, "GROUP BY", tenantFrag+"\n\t\tGROUP BY", 1)
			args = append(args, tenantArgs...)
		}
	}

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer rows.Close()

	type cellKey struct{ row, col string }
	cellMap := map[cellKey]float64{}
	// rawRowSet collects the model name strings (raw, pre-canonicalization)
	// seen in the row key — the row is now the model axis (2026-06-22 swap).
	rawRowSet := map[string]struct{}{}

	for rows.Next() {
		var rowKey, colKey string
		var val float64
		if err := rows.Scan(&rowKey, &colKey, &val); err != nil {
			warnRowSkip("analytics matrix", err)
			continue
		}
		rawRowSet[rowKey] = struct{}{}
		cellMap[cellKey{rowKey, colKey}] = val
	}
	if writeAggRowsErr(w, r.Context(), "analytics matrix", rows.Err()) {
		return
	}

	// R67-A 修正：别名索引**缺失或被截断**时，canonical 列会静默退化成
	// raw 名，运维看到的是「模型好像改了名字」而不是一次加载失败。
	// 端点本身仍照常返回（别名只是展示层的归并），但必须留痕。
	aliasIdx, aliasErr := loadModelAliasIndex(ctx, h.db)
	if aliasErr != nil {
		warnRowSkip("analytics.matrix/loadModelAliasIndex", aliasErr)
	}
	canonRowAliases := map[string][]string{}
	canonRowSet := map[string]struct{}{}
	rawToCanon := map[string]string{}
	for raw := range rawRowSet {
		canon := raw
		if aliasIdx != nil {
			canon = aliasIdx.canonicalFor(raw)
		}
		if canon == "" {
			canon = normalizeModelName(raw)
		}
		rawToCanon[raw] = canon
		canonRowSet[canon] = struct{}{}
		canonRowAliases[canon] = appendUnique(canonRowAliases[canon], raw)
	}

	colSet := map[string]struct{}{}
	for k := range cellMap {
		colSet[k.col] = struct{}{}
	}
	colKeys := make([]string, 0, len(colSet))
	for k := range colSet {
		colKeys = append(colKeys, k)
	}
	sort.Strings(colKeys)

	rowKeys := make([]string, 0, len(canonRowSet))
	for k := range canonRowSet {
		rowKeys = append(rowKeys, k)
	}
	sort.Strings(rowKeys)

	cells := make([][]float64, len(rowKeys))
	for i, rk := range rowKeys {
		cells[i] = make([]float64, len(colKeys))
		for j, ck := range colKeys {
			var sum float64
			for raw, canon := range rawToCanon {
				if canon != rk {
					continue
				}
				sum += cellMap[cellKey{raw, ck}]
			}
			cells[i][j] = sum
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"rows":  rowKeys,
		"cols":  colKeys,
		"cells": cells,
		"meta": map[string]interface{}{
			"window":      windowLabel,
			"metric":      metric,
			"row":         rowDim,
			"row_aliases": canonRowAliases,
		},
	})
}

// handleFlow returns a 3-layer Sankey dataset:
// task_type → canonical_model → provider_name.
// Middle column uses standard/canonical model names (same as matrix cols), not raw outbound names.
func (h *AnalyticsHandlers) handleFlow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	windowLabel, windowDur, err := parseAnalyticsWindow(r.URL.Query().Get("window"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	// 2026-11-23 批判式审计轮：同时接受真实区间 ?start=&end=。
	// 此前 start/end 被静默忽略 ⇒ 前端组件里选的自定义区间拿到的是别的窗口。
	statsRange, rangeErr := parseStatsTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}
	customRange := statsRange.Custom
	if customRange {
		windowLabel = statsRange.label()
		windowDur = time.Duration(statsRange.Hours) * time.Hour
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	// R67-A 修正：别名索引**缺失或被截断**时，canonical 列会静默退化成
	// raw 名，运维看到的是「模型好像改了名字」而不是一次加载失败。
	// 端点本身仍照常返回（别名只是展示层的归并），但必须留痕。
	aliasIdx, aliasErr := loadModelAliasIndex(ctx, h.db)
	if aliasErr != nil {
		warnRowSkip("analytics.matrix/loadModelAliasIndex", aliasErr)
	}
	canonModel := func(raw string) string {
		canon := raw
		if aliasIdx != nil {
			canon = aliasIdx.canonicalFor(raw)
		}
		if canon == "" {
			canon = normalizeModelName(raw)
		}
		return canon
	}

	// Try to use materialized view for better performance
	//
	// 2026-11-23：自定义区间**不走物化视图**（MV 只覆盖固定窗口）。
	useMV := !customRange && useMaterializedView(ctx, h.db, windowLabel)

	var l12Query string
	var l12Args []any

	if useMV {
		tenantFrag, tenantArgs, _ := tenantLogsClause(r, 2)
		// Use materialized view
		l12Query = buildFlowL12QueryMaterialized()
		l12Args = []any{}
		if tenantFrag != "" {
			// Inject tenant filter for materialized view
			l12Query = strings.Replace(l12Query, "WHERE ", "WHERE tenant_id = $1 AND ", 1)
			l12Args = append(l12Args, tenantArgs...)
		}
	} else {
		// Fallback to base view
		//
		// 2026-11-23：时间谓词两种形态（同 matrix）。
		timeWhere := "ts >= NOW() - $1::interval"
		var tenantFrag string
		var tenantArgs []any
		if customRange {
			timeWhere = "ts >= $1 AND ts < $2"
			tenantFrag, tenantArgs, _ = tenantLogsClause(r, 3)
			l12Args = []any{statsRange.Start, statsRange.End}
		} else {
			tenantFrag, tenantArgs, _ = tenantLogsClause(r, 2)
			l12Args = []any{fmt.Sprintf("%d seconds", int(windowDur.Seconds()))}
		}
		l12Query = buildFlowL12Query(timeWhere)
		if tenantFrag != "" {
			l12Query = strings.Replace(l12Query, "GROUP BY", tenantFrag+"\n\tGROUP BY", 1)
			l12Args = append(l12Args, tenantArgs...)
		}
	}

	l12Rows, err := h.db.Query(ctx, l12Query, l12Args...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	type link struct {
		Source   string  `json:"source"`
		Target   string  `json:"target"`
		Value    float64 `json:"value"`
		TaskType string  `json:"task_type"`
	}
	type node struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Layer int    `json:"layer"`
	}
	type linkKey struct {
		source, target string
	}
	type l23Key struct {
		source, target, taskType string
	}
	links := make([]link, 0)
	nodeMap := map[string]node{}
	l12Agg := map[linkKey]float64{}

	for l12Rows.Next() {
		var src, dstRaw string
		var val float64
		if err := l12Rows.Scan(&src, &dstRaw, &val); err != nil {
			warnRowSkip("analytics flow l12", err)
			continue
		}
		if val <= 0 {
			continue
		}
		dstCanon := canonModel(dstRaw)
		srcID := "task:" + src
		dstID := "model:" + dstCanon
		nodeMap[srcID] = node{ID: srcID, Label: src, Layer: 0}
		nodeMap[dstID] = node{ID: dstID, Label: dstCanon, Layer: 1}
		k := linkKey{source: srcID, target: dstID}
		l12Agg[k] += val
	}
	if writeAggRowsErr(w, r.Context(), "analytics flow l12", l12Rows.Err()) {
		return
	}
	l12Rows.Close()
	for k, val := range l12Agg {
		taskType := strings.TrimPrefix(k.source, "task:")
		links = append(links, link{Source: k.source, Target: k.target, Value: val, TaskType: taskType})
	}

	// Layer 2→3: task_type × canonical_model → provider_name
	// Grouped by task_type so each link carries the original task color.
	// Includes both auto requests and explicit-model requests; the latter
	// use client_model as the model anchor and __specified__ as the task.
	// NOTE: providers table column is display_name, NOT name.
	var l23Query string
	var l23Args []any

	if useMV {
		// Use materialized view
		l23Query = buildFlowL23QueryMaterialized()
		l23Args = []any{}
		mvTenantFrag, mvTenantArgs, _ := tenantLogsClause(r, 1)
		if mvTenantFrag != "" {
			// Inject tenant filter for materialized view
			l23Query = strings.Replace(l23Query, "WHERE ", "WHERE mv.tenant_id = $1 AND ", 1)
			l23Args = append(l23Args, mvTenantArgs...)
		}
	} else {
		// Fallback to base view
		//
		// 2026-11-23：时间谓词两种形态（同 matrix / L12）。
		timeWhere := "rl.ts >= NOW() - $1::interval"
		var tenantFrag string
		var tenantArgs []any
		if customRange {
			timeWhere = "rl.ts >= $1 AND rl.ts < $2"
			tenantFrag, tenantArgs, _ = tenantLogsClause(r, 3)
			l23Args = []any{statsRange.Start, statsRange.End}
		} else {
			tenantFrag, tenantArgs, _ = tenantLogsClause(r, 2)
			l23Args = []any{fmt.Sprintf("%d seconds", int(windowDur.Seconds()))}
		}
		l23Query = buildFlowL23Query(timeWhere)
		if tenantFrag != "" {
			l23Query = strings.Replace(l23Query, "GROUP BY", tenantFrag+"\n\tGROUP BY", 1)
			l23Args = append(l23Args, tenantArgs...)
		}
	}

	l23Rows, err := h.db.Query(ctx, l23Query, l23Args...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	l23Agg := map[l23Key]float64{}
	for l23Rows.Next() {
		var taskType, srcRaw, dst string
		var val float64
		if err := l23Rows.Scan(&taskType, &srcRaw, &dst, &val); err != nil {
			warnRowSkip("analytics flow l23", err)
			continue
		}
		if val <= 0 {
			continue
		}
		srcCanon := canonModel(srcRaw)
		srcID := "model:" + srcCanon
		dstID := "prov:" + dst
		nodeMap[srcID] = node{ID: srcID, Label: srcCanon, Layer: 1}
		nodeMap[dstID] = node{ID: dstID, Label: dst, Layer: 2}
		k := l23Key{source: srcID, target: dstID, taskType: taskType}
		l23Agg[k] += val
	}
	if writeAggRowsErr(w, r.Context(), "analytics flow l23", l23Rows.Err()) {
		return
	}
	l23Rows.Close()
	for k, val := range l23Agg {
		links = append(links, link{Source: k.source, Target: k.target, Value: val, TaskType: k.taskType})
	}

	nodes := make([]node, 0, len(nodeMap))
	for _, n := range nodeMap {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Layer != nodes[j].Layer {
			return nodes[i].Layer < nodes[j].Layer
		}
		return nodes[i].Label < nodes[j].Label
	})
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"nodes": nodes,
		"links": links,
		"meta": map[string]string{
			"window": windowLabel,
		},
	})
}

// handleModelTaskIndex returns the latest model_task_index bucket,
// optionally filtered by task_type, with canonical names joined.
func (h *AnalyticsHandlers) handleModelTaskIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	taskType := strings.TrimSpace(r.URL.Query().Get("task_type"))
	top := 20
	if v, err := strconv.Atoi(r.URL.Query().Get("top")); err == nil && v > 0 && v <= 500 {
		top = v
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var latestBucket sql.NullTime
	if err := h.db.QueryRow(ctx, `SELECT MAX(bucket) FROM model_task_index`).Scan(&latestBucket); err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	if !latestBucket.Valid {
		respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"bucket":  nil,
			"items":   []map[string]interface{}{},
			"warning": "model_task_index is empty; awaiting first bg worker refresh",
		})
		return
	}
	bucket := latestBucket.Time

	query := `
		SELECT mti.canonical_id,
		       COALESCE(mc.canonical_name, '') AS canonical_name,
		       mti.task_type,
		       mti.sample_count,
		       mti.success_rate,
		       mti.avg_latency_ms,
		       mti.p95_latency_ms,
		       mti.avg_cost_per_1k_usd,
		       mti.primary_credential_id,
		       mti.updated_at
		FROM model_task_index mti
		LEFT JOIN models_canonical mc ON mc.id = mti.canonical_id
		WHERE mti.bucket = $1
	`
	args := []interface{}{bucket}
	if taskType != "" {
		args = append(args, taskType)
		query += fmt.Sprintf(" AND mti.task_type = $%d", len(args))
	}
	args = append(args, top)
	query += fmt.Sprintf(" ORDER BY mti.sample_count DESC LIMIT $%d", len(args))

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer rows.Close()

	items := make([]map[string]interface{}, 0)
	for rows.Next() {
		var canonID, sampleCount, avgLatency, p95Latency *int
		var primaryCredID *int
		var canonName, task string
		var successRate, avgCost *float64
		var updatedAt time.Time
		if err := rows.Scan(&canonID, &canonName, &task, &sampleCount,
			&successRate, &avgLatency, &p95Latency, &avgCost,
			&primaryCredID, &updatedAt); err != nil {
			warnRowSkip("analytics model-task index", err)
			continue
		}
		entry := map[string]interface{}{
			"task_type": task,
		}
		if canonID != nil {
			entry["canonical_id"] = *canonID
		}
		if canonName != "" {
			entry["canonical_name"] = canonName
		}
		if sampleCount != nil {
			entry["sample_count"] = *sampleCount
		}
		if successRate != nil {
			entry["success_rate"] = *successRate
		}
		if avgLatency != nil {
			entry["avg_latency_ms"] = *avgLatency
		}
		if p95Latency != nil {
			entry["p95_latency_ms"] = *p95Latency
		}
		if avgCost != nil {
			entry["avg_cost_per_1k_usd"] = *avgCost
		}
		if primaryCredID != nil {
			entry["primary_credential_id"] = *primaryCredID
		}
		entry["updated_at"] = updatedAt.Format(time.RFC3339)
		items = append(items, entry)
	}
	if writeAggRowsErr(w, r.Context(), "analytics model-task index", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"bucket": bucket.Format(time.RFC3339),
		"items":  items,
	})
}

// handleDecisionReplay returns L1 (auto_decision) + L2 (routing_decision_log) for one request.
//
// Path: /api/admin/auto-route/analytics/decision/{request_id}
func (h *AnalyticsHandlers) handleDecisionReplay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}
	prefix := "/api/admin/auto-route/analytics/decision/"
	reqID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, prefix))
	if reqID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "request_id required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var ts time.Time
	// R46 F9: 四个文本字段在真库可空（探测行 task_type NULL、turns 段
	// client_model NULL）——裸 string 目标遇到 NULL 行直接 scan 崩 500。
	var taskType, prof, clientModel, outbound sql.NullString
	var apiKeyID, credentialID *int
	var confidence *float64
	var autoDecision *string
	var success bool
	var latency *int

	replayTenantFrag, replayTenantArgs, _ := tenantLogsClause(r, 2)
	replayIDs := uuidVariants(reqID)
	if len(replayIDs) == 2 {
		// UUID text storage is normally lower-case; normalize only UUIDs,
		// preserving the original variant and arbitrary probe IDs.
		replayIDs = append(replayIDs, uuidVariants(strings.ToLower(reqID))...)
	}
	replayArgs := []any{replayIDs}
	if replayTenantFrag != "" {
		replayArgs = append(replayArgs, replayTenantArgs...)
	}
	// Session-only writes retain L1 on turns and profile/client model on the
	// 733 details layer (already wired by the mirror bridge and projected by
	// the current compatibility view). Read both hot and cold layers directly,
	// ahead of legacy history. Details can promote independently, so match either
	// layer by the full tenant/request/date key, preferring hot enrichment.
	// All request-log/session IDs are text (including probe IDs); only L2 is
	// uuid. Keep the 30-day cold bound and apply tenant scope before LIMIT.
	err := h.db.QueryRow(ctx, `
		SELECT ts, task_type, auto_profile, auto_confidence,
		       client_model, outbound_model, api_key_id, credential_id,
		       auto_decision, success, latency_ms
		FROM (
		    SELECT t.ts, t.task_type, d.auto_profile, t.auto_confidence,
		           d.client_model, t.model AS outbound_model,
		           CASE WHEN t.api_key_id ~ '^[0-9]+$' THEN t.api_key_id::bigint END AS api_key_id,
		           CASE WHEN t.credential_id ~ '^[0-9]+$' THEN t.credential_id::bigint END AS credential_id,
		           NULLIF(t.auto_decision, '') AS auto_decision,
		           COALESCE(t.success, false) AS success, t.latency_ms,
		           t.tenant_id::text AS tenant_id, t.source_rank
		    FROM (
		        SELECT ts, task_type, auto_confidence, model, api_key_id, credential_id,
		               auto_decision, success, latency_ms, tenant_id, request_id, partition_date,
		               0 AS source_rank FROM session_turns_hot
		        WHERE request_id = ANY($1::text[])
		        UNION ALL
		        SELECT ts, task_type, auto_confidence, model, api_key_id, credential_id,
		               auto_decision, success, latency_ms, tenant_id, request_id, partition_date,
		               1 AS source_rank FROM session_turns
		        WHERE partition_date >= cst_day_start(cst_days_ago(30))
		          AND request_id = ANY($1::text[])
		    ) t
		    LEFT JOIN LATERAL (
		        SELECT auto_profile, client_model FROM (
		            SELECT auto_profile, client_model, 0 AS detail_rank
		            FROM session_turn_details_hot
		            WHERE tenant_id = t.tenant_id AND request_id = t.request_id
		              AND partition_date = t.partition_date
		            UNION ALL
		            SELECT auto_profile, client_model, 1 AS detail_rank
		            FROM session_turn_details
		            WHERE tenant_id = t.tenant_id AND request_id = t.request_id
		              AND partition_date = t.partition_date
		        ) details ORDER BY detail_rank LIMIT 1
		    ) d ON true
		    -- 2026-10-20（迁移 890）：v1 族（_request_logs / _request_logs_hot）整体
		    -- 退役，本查询原来的第 3/4 臂（v1 hot ∪ v1 母表）随之删除。
		    -- 剩下的两臂（session_turns_hot ∪ session_turns + 734 details 层）
		    -- 就是会话族本身：同一批轮次、同名列；source_rank 0/1 仍保证「先热
		    -- 后冷」的取行顺序与删除前逐位一致。
		) rl
		WHERE true`+replayTenantFrag+`
		ORDER BY source_rank, ts DESC
		LIMIT 1
	`, replayArgs...).Scan(
		&ts, &taskType, &prof, &confidence,
		&clientModel, &outbound, &apiKeyID, &credentialID,
		&autoDecision, &success, &latency,
	)
	// R46 F9: pgx v5 的 ErrNoRows 与 sql.ErrNoRows 不是同一值——裸 `==`
	// 永不命中，所有 miss 一律 500（预存缺陷，部署冒烟实锤）。改 errors.Is。
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		writeJSONErrCtx(w, r, http.StatusNotFound, "admin_request_not_found")
		return
	}
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}

	out := map[string]interface{}{
		"request_id":     reqID,
		"ts":             ts.Format(time.RFC3339),
		"success":        success,
		"client_model":   nullStringOrEmpty(clientModel),
		"outbound_model": nullStringOrEmpty(outbound),
	}
	if apiKeyID != nil {
		out["api_key_id"] = *apiKeyID
	}
	if credentialID != nil {
		out["credential_id"] = *credentialID
	}
	if latency != nil {
		out["latency_ms"] = *latency
	}

	l1 := map[string]interface{}{
		"task_type": nullStringOrEmpty(taskType),
		"profile":   nullStringOrEmpty(prof),
	}
	if confidence != nil {
		l1["confidence"] = *confidence
	}
	if autoDecision != nil {
		var parsed map[string]interface{}
		if err := json.Unmarshal([]byte(*autoDecision), &parsed); err == nil {
			for k, v := range parsed {
				l1[k] = v
			}
		}
	}
	out["l1"] = l1

	var rdlTS time.Time
	var chosenCredID, chosenProvID, tier, candidatesTried *int
	var rdlSuccess bool
	var resolutionPath, canonicalModel *string
	var decisionTrace *string

	// R46 F9: L2 查询与 L1 参数解耦——replayArgs[0] 现在是 uuidVariants
	// 数组（L1 双腿匹配用），routing_decision_log.request_id 是 uuid 标量
	// 列，传数组会把数组字面量当单个 uuid 解析（22P02）。L2 只服务 uuid
	// 形态的请求 id（探测等非 uuid id 不产生决策日志，跳过查询等价
	// ErrNoRows）。
	rdlArgs := []any{""}
	l2Lookup := false
	if v := uuidVariants(reqID); len(v) == 2 {
		l2Lookup = true
		rdlArgs = []any{v[1]}
	}
	if replayTenantFrag != "" {
		rdlArgs = append(rdlArgs, replayTenantArgs...)
	}
	rdlErr := pgx.ErrNoRows
	if l2Lookup {
		rdlErr = h.db.QueryRow(ctx, `
			SELECT ts, chosen_credential_id, chosen_provider_id, tier,
			       candidates_tried, success, resolution_path, canonical_model,
			       decision_trace::text
			FROM routing_decision_log
			WHERE request_id = $1::uuid`+replayTenantFrag+`
			ORDER BY ts DESC
			LIMIT 1
		`, rdlArgs...).Scan(
			&rdlTS, &chosenCredID, &chosenProvID, &tier,
			&candidatesTried, &rdlSuccess, &resolutionPath, &canonicalModel,
			&decisionTrace,
		)
	}
	if rdlErr == nil {
		l2 := map[string]interface{}{
			"ts":      rdlTS.Format(time.RFC3339),
			"success": rdlSuccess,
		}
		if chosenCredID != nil {
			l2["chosen_credential_id"] = *chosenCredID
		}
		if chosenProvID != nil {
			l2["chosen_provider_id"] = *chosenProvID
		}
		if tier != nil {
			l2["tier"] = *tier
		}
		if candidatesTried != nil {
			l2["candidates_tried"] = *candidatesTried
		}
		if resolutionPath != nil {
			l2["resolution_path"] = *resolutionPath
		}
		if canonicalModel != nil {
			l2["canonical_model"] = *canonicalModel
		}
		if decisionTrace != nil && *decisionTrace != "" && *decisionTrace != "{}" {
			var trace map[string]interface{}
			if err := json.Unmarshal([]byte(*decisionTrace), &trace); err == nil {
				l2["decision_trace"] = trace
			}
		}
		out["l2"] = l2
	} else if !errors.Is(rdlErr, pgx.ErrNoRows) && !errors.Is(rdlErr, sql.ErrNoRows) {
		writeAutoRouteInternalErr(w, rdlErr)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, out)
}

// handleFunnel aggregates L2 credential funnel stats for a model in a time window.
//
// Statistics口径:
//   - exact (routing_decision_log): sums decision_trace.planned_candidates / blocked_candidates
//     per request; routable = planned − blocked; success = rows where success=true.
//   - approximate (_request_logs): used when no RDL rows match; planned≈requests×3, routable≈routed×2.
//   - mixed: RDL has request count but empty traces; _request_logs supplements stage totals.
//
// Query params: model (required, canonical or raw alias), window=24h|7d
func (h *AnalyticsHandlers) handleFunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	if model == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "model parameter required", nil)
		return
	}
	windowLabel, windowDur, err := parseAnalyticsWindow(r.URL.Query().Get("window"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	// 2026-11-23 批判式审计轮：同时接受真实区间 ?start=&end=（同 matrix/flow）。
	// 三条查询（RDL 精确 / _request_logs 近似 / 混合补齐）必须**同一窗口**，
	// 否则 funnel 内部的 exact/approximate/mixed 口径会互相打架。
	statsRange, rangeErr := parseStatsTimeRange(r, 7)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}
	customRange := statsRange.Custom
	if customRange {
		windowLabel = statsRange.label()
		windowDur = time.Duration(statsRange.Hours) * time.Hour
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	intervalStr := fmt.Sprintf("%d seconds", int(windowDur.Seconds()))

	// 时间谓词形态：预设 ⇒ `ts >= NOW() - $N::interval`；自定义 ⇒ `ts >= $N AND ts < $N+1`。
	// 模型名数组的占位符随之顺延（$2 → $3）。
	tsPredicate := "ts >= NOW() - $1::interval"
	if customRange {
		tsPredicate = "ts >= $1 AND ts < $2"
	}

	scope := EffectiveTenantIDAll(r)
	if scope == "" {
		scope = "*"
	}
	cacheKey := funnelCacheKey(scope, model, windowLabel)

	// ★ 自定义区间不进缓存：缓存键只带 windowLabel（天数档位），
	// 两个不同历史区间会撞同一把键 ⇒ 串数据。宁可多查一次。
	if !customRange {
		if cached, ok := globalFunnelCache.get(cacheKey); ok {
			respPkg.WriteJSON(w, http.StatusOK, cached)
			return
		}
	}

	modelNames, _ := expandModelFilter(ctx, h.db, model)

	type funnelRow struct {
		requests     int
		traceRows    int
		totalPlanned int
		totalBlocked int
		routable     int
		chosen       int
		success      int
	}
	var fr funnelRow
	dataSource := "exact"

	// Primary: routing_decision_log decision_trace aggregates.
	// 2026-11-23：时间参数形态随 customRange 变化——
	//   预设：$1 = interval（秒数字符串），$2 = 模型名数组
	//   自定义：$1/$2 = 起止时间戳，$3 = 模型名数组
	modelArgIdx := 2
	rdlTenantFrag, rdlTenantArgs, _ := tenantLogsClause(r, 3)
	if customRange {
		modelArgIdx = 3
		rdlTenantFrag, rdlTenantArgs, _ = tenantLogsClause(r, 4)
	}
	rdlArgs := []any{intervalStr, modelNames}
	if customRange {
		rdlArgs = []any{statsRange.Start, statsRange.End, modelNames}
	}
	rdlTenantWhere := ""
	if rdlTenantFrag != "" {
		rdlTenantWhere = rdlTenantFrag
		rdlArgs = append(rdlArgs, rdlTenantArgs...)
	}
	rdlQuery := `
		SELECT
			COUNT(*)::int,
			COUNT(*) FILTER (
				WHERE decision_trace IS NOT NULL
				  AND decision_trace <> '{}'::jsonb
				  AND jsonb_array_length(COALESCE(decision_trace->'planned_candidates', '[]'::jsonb)) > 0
			)::int,
			COALESCE(SUM(jsonb_array_length(COALESCE(decision_trace->'planned_candidates', '[]'::jsonb))), 0)::int,
			COALESCE(SUM(jsonb_array_length(COALESCE(decision_trace->'blocked_candidates', '[]'::jsonb))), 0)::int,
			COALESCE(SUM(GREATEST(
				jsonb_array_length(COALESCE(decision_trace->'planned_candidates', '[]'::jsonb))
				- jsonb_array_length(COALESCE(decision_trace->'blocked_candidates', '[]'::jsonb)),
				0
			)), 0)::int,
			COUNT(*) FILTER (WHERE chosen_credential_id IS NOT NULL)::int,
			COUNT(*) FILTER (WHERE success IS TRUE)::int
		FROM routing_decision_log
		WHERE ` + tsPredicate + `
		  AND (
		    outbound_model = ANY($` + fmt.Sprint(modelArgIdx) + `) OR canonical_model = ANY($` + fmt.Sprint(modelArgIdx) + `)
		    OR client_model = ANY($` + fmt.Sprint(modelArgIdx) + `) OR model = ANY($` + fmt.Sprint(modelArgIdx) + `)
		  )
		  AND NOT EXISTS (
		    SELECT 1
		    FROM routing_analytics_source probe
		    -- ★ 这一条原本**永远不成立**，等于把「探针请求」的排除整个静默失效了：
		    --   probe.request_id 来自 routing_analytics_source ← _request_logs*.request_id::text
		    --   （text 列，无连字符 32-hex）；右侧是 uuid 列的 ::text（带连字符 36 位）。
		    --   两侧字符串恒不相等 ⇒ NOT EXISTS 恒为真 ⇒ 该过滤形同虚设。
		    WHERE probe.request_id = replace(routing_decision_log.request_id::text, '-', '')
		      AND NOT (` + businessRequestFilter("probe") + `)
		  )` + rdlTenantWhere + `
		`
	_ = h.db.QueryRow(ctx, rdlQuery, rdlArgs...).Scan(
		&fr.requests, &fr.traceRows, &fr.totalPlanned, &fr.totalBlocked,
		&fr.routable, &fr.chosen, &fr.success,
	)

	if fr.requests == 0 {
		dataSource = "approximate"
		var autoReq, routed, ok int
		approxArgs := []any{intervalStr, modelNames}
		if customRange {
			approxArgs = []any{statsRange.Start, statsRange.End, modelNames}
		}
		if rdlTenantFrag != "" {
			approxArgs = append(approxArgs, rdlTenantArgs...)
		}
		if err := h.db.QueryRow(ctx, `
				SELECT
					COUNT(*)::int,
					COUNT(*) FILTER (WHERE credential_id IS NOT NULL)::int,
					COUNT(*) FILTER (WHERE success IS TRUE)::int
				FROM routing_analytics_source
				WHERE is_auto_request = TRUE
				  AND `+tsPredicate+`
				  AND COALESCE(NULLIF(outbound_model, ''), client_model) = ANY($`+fmt.Sprint(modelArgIdx)+`)
				  AND `+businessRequestFilter("")+rdlTenantWhere+`
			`, approxArgs...).Scan(&autoReq, &routed, &ok); err != nil {
			writeAutoRouteInternalErr(w, err)
			return
		}
		fr.requests = autoReq
		fr.chosen = routed
		fr.success = ok
		if autoReq > 0 {
			fr.totalPlanned = autoReq * 3
			fr.routable = routed * 2
			if fr.routable < routed {
				fr.routable = routed
			}
		}
	} else if fr.totalPlanned == 0 {
		// RDL rows exist but traces empty — supplement from request_logs.
		dataSource = "mixed"
		var autoReq, routed, ok int
		mixedArgs := []any{intervalStr, modelNames}
		if customRange {
			mixedArgs = []any{statsRange.Start, statsRange.End, modelNames}
		}
		if rdlTenantFrag != "" {
			mixedArgs = append(mixedArgs, rdlTenantArgs...)
		}
		_ = h.db.QueryRow(ctx, `
				SELECT
					COUNT(*)::int,
					COUNT(*) FILTER (WHERE credential_id IS NOT NULL)::int,
					COUNT(*) FILTER (WHERE success IS TRUE)::int
				FROM routing_analytics_source
				WHERE is_auto_request = TRUE
				  AND `+tsPredicate+`
				  AND COALESCE(NULLIF(outbound_model, ''), client_model) = ANY($`+fmt.Sprint(modelArgIdx)+`)
				  AND `+businessRequestFilter("")+rdlTenantWhere+`
			`, mixedArgs...).Scan(&autoReq, &routed, &ok)
		if fr.requests == 0 {
			fr.requests = autoReq
		}
		if fr.chosen == 0 {
			fr.chosen = routed
		}
		if fr.success == 0 {
			fr.success = ok
		}
		if fr.totalPlanned == 0 && autoReq > 0 {
			fr.totalPlanned = autoReq * 3
			fr.routable = routed * 2
			if fr.routable < routed {
				fr.routable = routed
			}
		}
	}

	stages := []map[string]interface{}{
		{"key": "candidates", "label": "总候选", "value": fr.totalPlanned, "hint": "L2 计划候选数累计"},
		{"key": "routable", "label": "可路由", "value": fr.routable, "hint": "计划候选 − 被阻断"},
		{"key": "success", "label": "执行成功", "value": fr.success, "hint": "最终成功请求数"},
	}
	if fr.totalPlanned == 0 && fr.requests > 0 {
		stages[0]["value"] = fr.requests
		stages[0]["hint"] = "无 trace 时以请求数为基准"
	}

	confidence := "low"
	confidenceHint := "样本不足或仅有 _request_logs 近似估算"
	sampleN := fr.requests
	traceRatio := 0.0
	if fr.requests > 0 {
		traceRatio = float64(fr.traceRows) / float64(fr.requests)
	}
	switch {
	case dataSource == "exact" && fr.requests >= 30 && traceRatio >= 0.8:
		confidence = "high"
		confidenceHint = fmt.Sprintf("n=%d，%.0f%% 含完整 decision_trace", fr.requests, traceRatio*100)
	case dataSource == "exact" && fr.requests >= 10:
		confidence = "medium"
		confidenceHint = fmt.Sprintf("n=%d，trace 覆盖率 %.0f%%", fr.requests, traceRatio*100)
	case dataSource == "mixed":
		confidence = "medium"
		confidenceHint = fmt.Sprintf("n=%d，RDL 与 _request_logs 混合估算", fr.requests)
	default:
		if fr.requests > 0 {
			confidenceHint = fmt.Sprintf("n=%d，数据为近似估算", fr.requests)
		}
	}

	out := map[string]interface{}{
		"model":    model,
		"window":   windowLabel,
		"requests": fr.requests,
		"stages":   stages,
		"meta": map[string]interface{}{
			"approximate":     dataSource != "exact",
			"data_source":     dataSource,
			"blocked":         fr.totalBlocked,
			"chosen":          fr.chosen,
			"sample_n":        sampleN,
			"trace_rows":      fr.traceRows,
			"trace_ratio":     traceRatio,
			"confidence":      confidence,
			"confidence_hint": confidenceHint,
		},
	}
	// ★ 自定义区间**不入缓存**：缓存键只带 windowLabel（天数档位），
	// 两个不同历史区间会撞同一把键 ⇒ 串数据。宁可多查一次。
	if !customRange {
		globalFunnelCache.set(cacheKey, out)
	}
	respPkg.WriteJSON(w, http.StatusOK, out)
}

// uuidVariants 返回同一请求 id 在两条腿上的可能形态，供 = ANY 匹配
// （R46 F9）。真库两腿 request_id 均为 text（母表存原始 hex32，R47 实测
// 更正了此前"母表 UUID 列归一 dashed"的注释）；dashed 形态候选对位的
// 是 routing_decision_log.request_id（uuid 列，L2 腿）。
// 非 uuid 形态的 id（探测字符串等）原样返回单元素。
func uuidVariants(id string) []string {
	stripped := strings.ToLower(strings.ReplaceAll(id, "-", ""))
	if len(stripped) != 32 {
		return []string{id}
	}
	for i := 0; i < len(stripped); i++ {
		c := stripped[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return []string{id}
		}
	}
	dashed := stripped[:8] + "-" + stripped[8:12] + "-" + stripped[12:16] + "-" + stripped[16:20] + "-" + stripped[20:]
	if strings.EqualFold(id, stripped) {
		return []string{id, dashed}
	}
	if strings.EqualFold(id, dashed) {
		return []string{id, stripped}
	}
	return []string{id}
}

// nullStringOrEmpty 把可空列展开为响应字符串（R46 F9：探测/turns 行的
// task_type、client_model 等可为 NULL）。
func nullStringOrEmpty(ns sql.NullString) string {
	if ns.Valid {
		return ns.String
	}
	return ""
}
