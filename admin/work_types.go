// Package admin — work type config handlers (Phase 1).
//
// Endpoints:
//
//	GET    /api/admin/work-types              — list
//	POST   /api/admin/work-types              — create
//	GET    /api/admin/work-types/stats        — 24h stats
//	POST   /api/admin/work-types/sync-from-acc — ACC sync placeholder
//	GET    /api/admin/work-types/:key         — detail + model routes
//	PATCH  /api/admin/work-types/:key         — update
//	DELETE /api/admin/work-types/:key         — soft delete (enabled=false)
//	PUT    /api/admin/work-types/:key/routes  — replace model routes
//
// NOTE: All SELECTs on tenant-scoped tables (_request_logs etc.) in this file
// are wrapped with tenantLogsClause() (admin/session_tenant.go) — adds
// "AND tenant_id = $N" for tenant_admin callers on non-default tenants.
// Super-admin / legacy admin_key / default-tenant callers see all rows.
package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// WorkTypeHandlers serves admin CRUD for work_type_config.
type WorkTypeHandlers struct {
	db *pgxpool.Pool
	// l1CountsFetch is the DB-query function used by listL1TaskTypes. When nil
	// (the default), the handler queries h.db directly. Tests inject a stub
	// to exercise the merge/sort logic without spinning up a real DB pool.
	l1CountsFetch func(ctx context.Context) (map[string]int, error)
}

// NewWorkTypeHandlers constructs the handler set.
func NewWorkTypeHandlers(db *pgxpool.Pool) *WorkTypeHandlers {
	return &WorkTypeHandlers{db: db}
}

// RegisterWorkTypeRoutes mounts work-type admin endpoints.
func (h *WorkTypeHandlers) RegisterWorkTypeRoutes(mux *http.ServeMux, adminWrap func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/admin/work-types", adminWrap(h.handleRoot))
	mux.HandleFunc("/api/admin/work-types/stats", adminWrap(h.handleStats))
	mux.HandleFunc("/api/admin/work-types/sync-from-acc", adminWrap(h.handleSyncFromACC))
	mux.HandleFunc("/api/admin/work-types/", adminWrap(h.handleSub))
}

// L1TaskTypeMeta describes one L1 task type as returned by
// GET /api/admin/work-types/l1-task-types. The label / icon are merged
// from the canonical 8-task-type taxonomy (seed list, see canonicalL1TaskTypes
// below); the `count` is the live count of work_type_config rows that
// reference this L1 key. Source-of-truth for which L1 types exist:
// UNION (canonical 8) + (SELECT DISTINCT l1_task_type FROM work_type_config).
// Empty DB still returns the canonical 8 so the "create first work type"
// flow has something to pick.
type L1TaskTypeMeta struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
	Count int    `json:"count"` // number of work_type_config rows using this L1
}

// canonicalL1TaskTypes are the 8 L1 categories that the LLM classifier's
// heuristic recognises. They are seeded into every listL1TaskTypes response
// even when the DB is empty so the work-type creation flow has choices.
// Adding/removing entries here is a system-wide schema change — the LLM
// classifier would need to learn the new categories too. Keep in sync with
// web/src/api-work-types.ts canonicalL1TaskTypes if you change either side.
var canonicalL1TaskTypes = []L1TaskTypeMeta{
	{Key: "chat", Label: "通用对话", Icon: "💬"},
	{Key: "reasoning", Label: "逻辑推理", Icon: "🧠"},
	{Key: "code", Label: "代码", Icon: "💻"},
	{Key: "agent", Label: "Agent", Icon: "🤖"},
	{Key: "creative", Label: "创意", Icon: "✍️"},
	{Key: "long_context", Label: "长文档", Icon: "📚"},
	{Key: "vision", Label: "视觉", Icon: "👁️"},
	{Key: "function_call", Label: "函数调用", Icon: "🔧"},
}

func (h *WorkTypeHandlers) handleRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listWorkTypes(w, r)
	case http.MethodPost:
		h.createWorkType(w, r)
	default:
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
	}
}

func (h *WorkTypeHandlers) handleSub(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/work-types/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		writeJSONErrCtx(w, r, http.StatusNotFound, "admin_not_found")
		return
	}

	// Reserved sub-paths that are NOT work-type keys. Must be matched
	// before the generic key dispatch below, otherwise getWorkType would
	// try to look up "l1-task-types" as a work type and 404.
	if rest == "l1-task-types" {
		h.listL1TaskTypes(w, r)
		return
	}

	parts := strings.SplitN(rest, "/", 2)
	key := parts[0]
	suffix := ""
	if len(parts) > 1 {
		suffix = parts[1]
	}

	if suffix == "route-learning" {
		h.handleRouteLearning(w, r, key)
		return
	}
	if suffix == "routes" {
		if r.Method == http.MethodPut {
			h.putRoutes(w, r, key)
			return
		}
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}
	if suffix != "" {
		writeJSONErrCtx(w, r, http.StatusNotFound, "admin_not_found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getWorkType(w, r, key)
	case http.MethodPatch:
		h.updateWorkType(w, r, key)
	case http.MethodDelete:
		h.deleteWorkType(w, r, key)
	default:
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
	}
}

// listL1TaskTypes returns the union of:
//   - canonical 8-task-type taxonomy (always present, even on empty DB)
//   - distinct l1_task_type values currently used in work_type_config
//
// Each entry includes `count` = number of work types using that L1, so
// the UI can show "(used by N work types)" hints. Frontend uses this
// for: TaskTypeRail filter, RoutingDefaultsView task_type picker,
// WorkTypesView l1_task_type dropdown, l1Label() helper, and
// RoutingDashboardView task pills.
func (h *WorkTypeHandlers) listL1TaskTypes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Counts from DB (best-effort; fall back to canonical-only on error)
	dbCounts, _ := h.fetchL1Counts(ctx)
	items := mergeL1TaskTypes(dbCounts)
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{"items": items})
}

// fetchL1Counts returns a map of l1_task_type → number of work_type_config
// rows using it. Errors are returned to the caller, which falls back to
// canonical-only. Split out so tests can stub the DB.
func (h *WorkTypeHandlers) fetchL1Counts(ctx context.Context) (map[string]int, error) {
	if h.l1CountsFetch != nil {
		return h.l1CountsFetch(ctx)
	}
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `
		SELECT l1_task_type, COUNT(*)::int
		FROM work_type_config
		WHERE l1_task_type IS NOT NULL AND l1_task_type <> ''
		GROUP BY l1_task_type
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var c int
		if err := rows.Scan(&k, &c); err == nil {
			out[k] = c
		} else {
			warnRowSkip("workTypes.fetchL1Counts", err)
		}
	}
	// Caller 已显式声明"出错则回退 canonical-only"，所以这里必须把迭代中断
	// 也算作出错——否则调用方的 `dbCounts, _ :=` 会拿到半个 map 并当成全量。
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("l1 task type counts: %w", err)
	}
	return out, nil
}

// mergeL1TaskTypes returns canonical 8 with DB counts overlaid, plus any
// operator-added L1 keys discovered in DB (appended in sorted order with
// default label/icon). Pure function — testable without a DB.
//
// Defensive: filters out empty-string keys from dbCounts. The SQL
// already enforces `l1_task_type <> ”` but this is a safety net for any
// future caller that constructs the map in-process.
func mergeL1TaskTypes(dbCounts map[string]int) []L1TaskTypeMeta {
	merged := make([]L1TaskTypeMeta, 0, len(canonicalL1TaskTypes)+len(dbCounts))
	seen := map[string]bool{}
	for _, c := range canonicalL1TaskTypes {
		merged = append(merged, L1TaskTypeMeta{
			Key:   c.Key,
			Label: c.Label,
			Icon:  c.Icon,
			Count: dbCounts[c.Key],
		})
		seen[c.Key] = true
	}
	extraKeys := make([]string, 0, len(dbCounts))
	for k := range dbCounts {
		if k == "" || seen[k] {
			continue
		}
		extraKeys = append(extraKeys, k)
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		merged = append(merged, L1TaskTypeMeta{
			Key:   k,
			Label: k, // unknown category — fall back to key as label
			Icon:  "◆",
			Count: dbCounts[k],
		})
	}
	return merged
}

// parseStatsWindow resolves the ?days= query parameter into a window label
// and duration. Backward compatible: absent/invalid values fall back to the
// historical 24h window. Allowed range 1..90 days (matches the UI preset
// cap; larger spans would scan month-partitioned history and belong on the
// analytics endpoints instead).
func parseStatsWindow(raw string) (string, time.Duration) {
	n := 0
	if raw != "" {
		n, _ = strconv.Atoi(strings.TrimSpace(raw))
	}
	if n < 1 || n > 90 {
		n = 24
	}
	if n%24 == 0 && n >= 24 {
		return fmt.Sprintf("%dh", n), time.Duration(n) * time.Hour
	}
	return fmt.Sprintf("%dd", n), time.Duration(n) * 24 * time.Hour
}

func (h *WorkTypeHandlers) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// 2026-11-19 时间范围统一轮：窗口从固定 24h 参数化为 ?days=N（1..90，
	// 缺省仍为 24h，旧行为不变）。INTERVAL 不能参数化，n 已被 Atoi+范围
	// 夹紧为纯整数，拼接无注入面。
	//
	// 2026-11-23 批判式审计轮：同时接受真实区间 ?start=&end=（YYYY-MM-DD，
	// 系统时区）。此前 start/end 被**静默忽略**并回落 24h ⇒ 前端组件里选
	// 的自定义区间拿到的却是另一个窗口（静默错误答案）。实测证据见
	// admin/stats_time_range.go 头注释。
	windowLabel, windowDur := parseStatsWindow(r.URL.Query().Get("days"))
	windowInterval := fmt.Sprintf("NOW() - INTERVAL '%d hours'", int(windowDur.Hours()))
	windowRange, rangeErr := parseStatsTimeRange(r, 1)
	if rangeErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rangeErr.Error(), nil)
		return
	}
	var windowRangeArgs []any
	if windowRange.Custom {
		// 自定义区间 ⇒ 谓词参数化（[start, end) 半开区间，end 日全天计入）。
		// 参数序号从 1 开始，后续 tenant 片段顺延（见下方 wtArgIdx）。
		windowInterval, windowRangeArgs = windowRange.sqlPredicate("ts", 1)
		windowLabel = windowRange.label()
		windowDur = time.Duration(windowRange.Hours) * time.Hour
	}

	out := map[string]interface{}{
		"window":          windowLabel,
		"window_hours":    int(windowDur.Hours()),
		"by_work_type":    map[string]interface{}{},
		"by_l1_task":      map[string]int{},
		"total_auto":      0,
		"total_specified": 0,
	}

	// Direct work_type column (future)
	//
	// 2026-06-24 fix: the explicit-model branch used `is_auto_request = FALSE`,
	// which is NULL for historical _request_logs rows (the writer only learned
	// to set TRUE/FALSE later). PostgreSQL three-valued logic excluded every
	// NULL row, so explicit-model requests never appeared in by_work_type /
	// by_l1_task / top_models. Use `is_auto_request IS NOT TRUE` so NULL
	// rows are admitted alongside TRUE auto requests.
	wtArgs := []any{}
	// 2026-11-23：自定义区间时 window 参数占 $1..$2，
	// tenant 片段的占位符必须顺延，否则 tenant 条件会绑到时间戳上。
	wtArgs = append(wtArgs, windowRangeArgs...)
	wtArgIdx := 1 + len(windowRangeArgs)
	wtTenantFrag, wtTenantArgs, _ := tenantLogsClause(r, wtArgIdx)
	wtTenantWhere := ""
	if wtTenantFrag != "" {
		wtTenantWhere = wtTenantFrag
		wtArgs = append(wtArgs, wtTenantArgs...)
	}
	// R37 (R35-R2 灰度口径): gateway-synthetic rounds (goal-% shadow rounds,
	// internal title/summary loopbacks) never count as business usage.
	wtSyntheticExclude := autoroute.SQLExcludeSyntheticActors("")
	// 2026-10-13 S3 波 2（停写切换）：源 _request_logs_hot → canonical 视图
	// （停写后新流量只落 session_turns；视图会话臂服务新流量、v1 臂服务
	// 历史，反连接去重）。「指定模型」判据从 client_model 单列扩为
	// client→outbound→canonical 回退链：会话臂 client_model 依赖 734
	// details 层（缺 details 的轮次为 NULL），不加回退臂会让非 auto 新流量
	// 整类从统计消失；对 v1 历史行这是纯放宽（client 空、outbound 有值的
	// 行原本被排除），口径变化已登记。
	wtModelPresent := `(COALESCE(NULLIF(client_model, ''), NULLIF(outbound_model, ''), NULLIF(canonical_model, '')) IS NOT NULL)`
	wtDirect := map[string]int{}
	rows, err := h.db.Query(ctx, `
		SELECT COALESCE(work_type, 'unknown'), COUNT(*)
		FROM request_logs_with_current_month
		WHERE ts >= `+windowInterval+`
		  AND work_type IS NOT NULL AND work_type <> ''
		  AND (
		    is_auto_request = TRUE
		    OR (is_auto_request IS NOT TRUE AND `+wtModelPresent+`)
		  )`+wtSyntheticExclude+wtTenantWhere+`
		GROUP BY work_type
	`, wtArgs...)
	if err == nil {
		for rows.Next() {
			var k string
			var c int
			if err := rows.Scan(&k, &c); err == nil {
				wtDirect[k] = c
			} else {
				warnRowSkip("workTypes.stats.byWorkType", err)
			}
		}
		// This handler previously swallowed the rows error entirely, which
		// shipped an empty/undercounted by_work_type to the UI with a 200.
		if writeAggRowsErr(w, r.Context(), "workTypes.stats.byWorkType", rows.Err()) {
			return
		}
		rows.Close()
	}

	// L1 task_type distribution (mapped to work types). Includes
	// __specified__ for explicit-model requests so the L1-task view
	// is also complete. 2026-06-24 NULL-safe filter.
	//
	// 2026-06-24 GROUP BY fix: the original query used `GROUP BY task_type`
	// while the SELECT expression reads `is_auto_request` inside the CASE
	// branch. PostgreSQL rejects this with "column ... must appear in the
	// GROUP BY clause", and the handler swallowed the rows err so by_l1_task
	// silently came back empty. Use `GROUP BY (expr)` so PG accepts the
	// composite key. Same fix as the audit handler task_distribution.
	taskExpr := fmt.Sprintf(`COALESCE(NULLIF(task_type, ''), CASE WHEN is_auto_request THEN 'unknown' ELSE '%s' END)`, SpecifiedModelTaskKey)
	l1Dist := map[string]int{}
	// 窗口查询走 canonical 视图（windowInterval 参数化，2026-11-19 时间范围统一轮）
	// 符合 docs/partition/partition-standards.md 查询规范
	// R37 fix: wtSyntheticExclude contains '%' (LIKE 'goal-%') — embedding it
	// in the Sprintf template corrupted the verb stream and the handler's
	// swallowed rows-err turned by_l1_task into an empty map (caught live by
	// work_types_stats_integration_test). Pass it as a %s argument instead.
	rows, err = h.db.Query(ctx, fmt.Sprintf(`
		SELECT %s, COUNT(*)
		FROM request_logs_with_current_month
		WHERE ts >= `+windowInterval+`
		  AND (
		    is_auto_request = TRUE
		    OR (is_auto_request IS NOT TRUE AND %s)
		  )%s%s
		GROUP BY (%s)
	`, taskExpr, wtModelPresent, wtSyntheticExclude, wtTenantWhere, taskExpr), wtArgs...)
	if err == nil {
		for rows.Next() {
			var k string
			var c int
			if err := rows.Scan(&k, &c); err == nil {
				l1Dist[k] = c
			} else {
				warnRowSkip("workTypes.stats.byL1Task", err)
			}
		}
		// 2026-06-24 的 R37 事故就是这个吞错形态把 by_l1_task 变成空 map 的：
		// 查询侧失败与迭代中断都必须显式分类，不能让 200 掩盖空聚合。
		if writeAggRowsErr(w, r.Context(), "workTypes.stats.byL1Task", rows.Err()) {
			return
		}
		rows.Close()
	}
	out["by_l1_task"] = l1Dist

	// Total counters — `NOT is_auto_request` is NULL when the bool
	// column is NULL, and SUM ignores NULL, so total_specified was
	// always 0 even when by_l1_task / top_models showed thousands of
	// explicit-model requests. Wrap with COALESCE so NULL rows are
	// counted as non-auto. Same fix applied in admin/auto_route.go
	// handleAudit (2026-06-24).
	var totalAuto, totalSpec int
	// 窗口查询走 canonical 视图（windowInterval 参数化，2026-11-19 时间范围统一轮）
	// 符合 docs/partition/partition-standards.md 查询规范
	_ = h.db.QueryRow(ctx, `
		SELECT
		  COALESCE(SUM(CASE WHEN is_auto_request THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN NOT COALESCE(is_auto_request, FALSE) AND `+wtModelPresent+` THEN 1 ELSE 0 END), 0)
		FROM request_logs_with_current_month
		WHERE ts >= `+windowInterval+``+wtSyntheticExclude+wtTenantWhere+`
	`, wtArgs...).Scan(&totalAuto, &totalSpec)
	out["total_auto"] = totalAuto
	out["total_specified"] = totalSpec

	// Build per-work-type stats from config + L1 mapping
	type wtRow struct {
		Key         string
		Label       string
		Category    string
		L1TaskType  string
		CountDirect int
		CountL1     int
	}
	configRows, err := h.db.Query(ctx, `
		SELECT key, label, category, l1_task_type
		FROM work_type_config
		WHERE enabled = TRUE
		ORDER BY sort_order, key
	`)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer configRows.Close()

	byWT := map[string]interface{}{}
	for configRows.Next() {
		var row wtRow
		if err := configRows.Scan(&row.Key, &row.Label, &row.Category, &row.L1TaskType); err != nil {
			warnRowSkip("workTypes.stats.config", err)
			continue
		}
		row.CountDirect = wtDirect[row.Key]
		row.CountL1 = l1Dist[row.L1TaskType]
		// Prefer direct work_type count; fall back to L1 share (split evenly among same L1 keys is too noisy — use L1 total as proxy)
		count := row.CountDirect
		if count == 0 {
			count = row.CountL1
		}
		byWT[row.Key] = map[string]interface{}{
			"key":            row.Key,
			"label":          row.Label,
			"category":       row.Category,
			"l1_task_type":   row.L1TaskType,
			"count_24h":      count,
			"count_window":   count,
			"count_direct":   row.CountDirect,
			"count_l1_proxy": row.CountL1,
		}
	}
	if writeAggRowsErr(w, r.Context(), "workTypes.stats.config", configRows.Err()) {
		return
	}
	out["by_work_type"] = byWT

	// Top models 24h (union auto + specified, with client_model fallback).
	// 2026-06-24: same NULL-safe filter as the other two queries above.
	topModels := make([]map[string]interface{}, 0)
	// 窗口查询走 canonical 视图（windowInterval 参数化，2026-11-19 时间范围统一轮）
	// 符合 docs/partition/partition-standards.md 查询规范
	rows, err = h.db.Query(ctx, `
		SELECT COALESCE(NULLIF(outbound_model, ''), client_model, canonical_model) AS m, COUNT(*) AS c
		FROM request_logs_with_current_month
		WHERE ts >= `+windowInterval+`
		  AND COALESCE(NULLIF(outbound_model, ''), client_model, canonical_model) IS NOT NULL
		  AND (
		    is_auto_request = TRUE
		    OR (is_auto_request IS NOT TRUE AND `+wtModelPresent+`)
		  )`+wtSyntheticExclude+wtTenantWhere+`
		GROUP BY m
		ORDER BY c DESC
		LIMIT 10
	`, wtArgs...)
	if err == nil {
		for rows.Next() {
			var m string
			var c int
			if err := rows.Scan(&m, &c); err == nil {
				topModels = append(topModels, map[string]interface{}{"model": m, "count": c})
			} else {
				warnRowSkip("workTypes.stats.topModels", err)
			}
		}
		if writeAggRowsErr(w, r.Context(), "workTypes.stats.topModels", rows.Err()) {
			return
		}
		rows.Close()
	}
	out["top_models"] = topModels
	out["sync_meta"] = queryWorkTypeSyncMeta(ctx, h.db)
	respPkg.WriteJSON(w, http.StatusOK, out)
}

func (h *WorkTypeHandlers) handleSyncFromACC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	result, err := syncWorkTypesFromACC(ctx, h.db)
	if err != nil {
		respPkg.WriteJSON(w, http.StatusBadGateway, map[string]interface{}{
			"synced":    false,
			"message":   result.Message,
			"source":    "acc",
			"sync_meta": queryWorkTypeSyncMeta(ctx, h.db),
		})
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"synced":    result.Synced,
		"message":   result.Message,
		"source":    result.Source,
		"synced_at": result.SyncedAt.Format(time.RFC3339),
		"upserted":  result.Upserted,
		"routes":    result.Routes,
		"disabled":  result.Disabled,
		"acc_count": result.ACCCount,
		"sync_meta": queryWorkTypeSyncMeta(ctx, h.db),
	})
}

type workTypeConfig struct {
	Key             string       `json:"key"`
	Label           string       `json:"label"`
	Category        string       `json:"category"`
	L1TaskType      string       `json:"l1_task_type"`
	DefaultProfile  string       `json:"default_profile"`
	Tags            []string     `json:"tags"`
	PromptKeywords  []string     `json:"prompt_keywords"`
	SystemPrompt    *string      `json:"system_prompt,omitempty"`
	ACCTaskType     *string      `json:"acc_task_type,omitempty"`
	Enabled         bool         `json:"enabled"`
	SortOrder       int          `json:"sort_order"`
	SyncedFromACCAt *time.Time   `json:"synced_from_acc_at,omitempty"`
	UpdatedAt       time.Time    `json:"updated_at"`
	ModelRoutes     []modelRoute `json:"model_routes,omitempty"`
}

type modelRoute struct {
	ID            int     `json:"id,omitempty"`
	CanonicalName string  `json:"canonical_name"`
	Weight        float64 `json:"weight"`
	MinScore      float64 `json:"min_score"`
	Enabled       bool    `json:"enabled"`
	// 新增（需求 #6）：三级路由字段
	Tier             string  `json:"tier"`               // primary/secondary/fallback
	TaskQualityScore float64 `json:"task_quality_score"` // 任务质量评分 0-1
}

func (h *WorkTypeHandlers) listWorkTypes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	includeDisabled := r.URL.Query().Get("include_disabled") == "true"
	query := `
		SELECT key, label, category, l1_task_type, default_profile,
		       tags, prompt_keywords, system_prompt, acc_task_type, enabled, sort_order,
		       synced_from_acc_at, updated_at
		FROM work_type_config
	`
	if !includeDisabled {
		query += ` WHERE enabled = TRUE`
	}
	query += ` ORDER BY sort_order, key`

	rows, err := h.db.Query(ctx, query)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer rows.Close()

	out := make([]workTypeConfig, 0)
	keys := make([]string, 0)
	for rows.Next() {
		wt, err := scanWorkType(rows)
		if err != nil {
			warnRowSkip("workTypes.list", err)
			continue
		}
		out = append(out, wt)
		keys = append(keys, wt.Key)
	}
	if writeAggRowsErr(w, r.Context(), "workTypes.list", rows.Err()) {
		return
	}
	routeMap, err := h.fetchRoutesForKeys(ctx, keys)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	for i := range out {
		out[i].ModelRoutes = routeMap[out[i].Key]
	}
	respPkg.WriteJSON(w, http.StatusOK, out)
}

func (h *WorkTypeHandlers) getWorkType(w http.ResponseWriter, r *http.Request, key string) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	wt, err := h.fetchWorkType(ctx, key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSONErrCtx(w, r, http.StatusNotFound, "admin_work_type_not_found")
			return
		}
		writeAutoRouteInternalErr(w, err)
		return
	}

	routes, err := h.fetchRoutes(ctx, key)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	wt.ModelRoutes = routes
	respPkg.WriteJSON(w, http.StatusOK, wt)
}

func (h *WorkTypeHandlers) createWorkType(w http.ResponseWriter, r *http.Request) {
	var req workTypeConfig
	if err := readJSONRequired(r, &req); err != nil {
		writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_invalid_json")
		return
	}
	req.Key = strings.TrimSpace(req.Key)
	if req.Key == "" || req.Label == "" || req.Category == "" || req.L1TaskType == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "key, label, category, l1_task_type are required", nil)
		return
	}
	if req.DefaultProfile == "" {
		req.DefaultProfile = "smart"
	}
	if req.DefaultProfile != "smart" && req.DefaultProfile != "speed_first" && req.DefaultProfile != "cost_first" {
		writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_invalid_profile")
		return
	}
	if req.Tags == nil {
		req.Tags = []string{}
	}
	if req.PromptKeywords == nil {
		req.PromptKeywords = []string{}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	_, err := h.db.Exec(ctx, `
		INSERT INTO work_type_config
		    (key, label, category, l1_task_type, default_profile, tags, prompt_keywords,
		     acc_task_type, enabled, sort_order, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NOW())
	`, req.Key, req.Label, req.Category, req.L1TaskType, req.DefaultProfile,
		req.Tags, req.PromptKeywords, req.ACCTaskType, req.Enabled, req.SortOrder)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "unique") {
			writeJSONErrCtx(w, r, http.StatusConflict, "admin_key_already_exists")
			return
		}
		writeAutoRouteInternalErr(w, err)
		return
	}

	wt, err := h.fetchWorkType(ctx, req.Key)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	respPkg.WriteJSON(w, http.StatusCreated, wt)
}

func (h *WorkTypeHandlers) updateWorkType(w http.ResponseWriter, r *http.Request, key string) {
	var req map[string]interface{}
	if err := readJSONRequired(r, &req); err != nil {
		writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_invalid_json")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	setClauses := []string{"updated_at = NOW()"}
	args := []interface{}{}
	argN := 1

	stringFields := map[string]string{
		"label":           "label",
		"category":        "category",
		"l1_task_type":    "l1_task_type",
		"default_profile": "default_profile",
		"acc_task_type":   "acc_task_type",
		"system_prompt":   "system_prompt",
	}
	for jsonKey, col := range stringFields {
		if v, ok := req[jsonKey]; ok {
			s, ok := v.(string)
			if !ok {
				respPkg.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("%s must be a string", jsonKey), nil)
				return
			}
			if jsonKey == "default_profile" && s != "smart" && s != "speed_first" && s != "cost_first" {
				writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_invalid_profile")
				return
			}
			setClauses = append(setClauses, fmt.Sprintf("%s = $%d", col, argN))
			args = append(args, s)
			argN++
		}
	}
	if v, ok := req["enabled"]; ok {
		b, ok := v.(bool)
		if !ok {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "enabled must be a boolean", nil)
			return
		}
		setClauses = append(setClauses, fmt.Sprintf("enabled = $%d", argN))
		args = append(args, b)
		argN++
	}
	if v, ok := req["sort_order"]; ok {
		switch n := v.(type) {
		case float64:
			setClauses = append(setClauses, fmt.Sprintf("sort_order = $%d", argN))
			args = append(args, int(n))
			argN++
		default:
			respPkg.WriteJSONError(w, http.StatusBadRequest, "sort_order must be a number", nil)
			return
		}
	}
	if v, ok := req["tags"]; ok {
		tags, err := parseStringSlice(v)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "tags must be a string array", nil)
			return
		}
		setClauses = append(setClauses, fmt.Sprintf("tags = $%d", argN))
		args = append(args, tags)
		argN++
	}
	if v, ok := req["prompt_keywords"]; ok {
		kw, err := parseStringSlice(v)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "prompt_keywords must be a string array", nil)
			return
		}
		setClauses = append(setClauses, fmt.Sprintf("prompt_keywords = $%d", argN))
		args = append(args, kw)
		argN++
	}

	if len(setClauses) == 1 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "no fields to update", nil)
		return
	}

	args = append(args, key)
	query := fmt.Sprintf(`UPDATE work_type_config SET %s WHERE key = $%d`, strings.Join(setClauses, ", "), argN)
	tag, err := h.db.Exec(ctx, query, args...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONErrCtx(w, r, http.StatusNotFound, "admin_work_type_not_found")
		return
	}

	wt, err := h.fetchWorkType(ctx, key)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, wt)
}

func (h *WorkTypeHandlers) deleteWorkType(w http.ResponseWriter, r *http.Request, key string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tag, err := h.db.Exec(ctx, `
		UPDATE work_type_config SET enabled = FALSE, updated_at = NOW() WHERE key = $1
	`, key)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONErrCtx(w, r, http.StatusNotFound, "admin_work_type_not_found")
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{"key": key, "enabled": false, "deleted": true})
}

func (h *WorkTypeHandlers) putRoutes(w http.ResponseWriter, r *http.Request, key string) {
	var routes []modelRoute
	if err := readJSONRequired(r, &routes); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body; expected array of routes", nil)
		return
	}

	// Pre-DB validation pass: drop empty rows, enforce canonical_name
	// uniqueness (UNIQUE on (work_type_key, canonical_name)), and whitelist
	// tier values. Rejecting these here keeps the error envelope clean —
	// unknown tier values would otherwise surface as a generic SQL CHECK
	// violation 500, and duplicate canonical_names would fail mid-INSERT
	// with a unique_violation that aborts the whole transaction.
	filtered := make([]modelRoute, 0, len(routes))
	seen := make(map[string]struct{}, len(routes))
	for _, rt := range routes {
		name := strings.TrimSpace(rt.CanonicalName)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_duplicate_route")
			return
		}
		seen[name] = struct{}{}
		rt.CanonicalName = name
		// Tier whitelist. Empty string is allowed and defaults to
		// 'secondary' below so older callers don't break.
		if rt.Tier != "" && rt.Tier != "primary" && rt.Tier != "secondary" && rt.Tier != "fallback" {
			writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_invalid_tier")
			return
		}
		// Per 046_task_route_tiers.sql: task_quality_score == 0 means
		// "use the scoring formula"; >0 means operator-supplied override
		// in the 0..100 range. Clamp out-of-range values here so the SQL
		// CHECK never fires for a clean input.
		if rt.TaskQualityScore < 0 {
			rt.TaskQualityScore = 0
		}
		if rt.TaskQualityScore > 100 {
			rt.TaskQualityScore = 100
		}
		filtered = append(filtered, rt)
	}
	routes = filtered

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	tx, err := h.db.Begin(ctx)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	//nolint:errcheck // deferred rollback, best-effort
	defer tx.Rollback(ctx)

	// ACC sync upserts the same parent row before changing routes. Lock it
	// here so concurrent writers serialize even when the route list is empty.
	var lockedKey string
	if err := tx.QueryRow(ctx, `SELECT key FROM work_type_config WHERE key = $1 FOR UPDATE`, key).Scan(&lockedKey); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSONErrCtx(w, r, http.StatusNotFound, "admin_work_type_not_found")
			return
		}
		writeAutoRouteInternalErr(w, err)
		return
	}

	// Full replace for this key, deliberately unqualified by source: an
	// operator editing a key in the UI is claiming it. Restricting this
	// delete to acc-owned rows would leave synced rows the operator can
	// neither see as theirs nor remove. Rows written below are stamped
	// source='operator' so a later ACC sync leaves them alone (migration
	// 831) — the asymmetry is intentional.
	if _, err := tx.Exec(ctx, `DELETE FROM work_type_model_route WHERE work_type_key = $1`, key); err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}

	for _, rt := range routes {
		wt := rt.Weight
		if wt <= 0 {
			wt = 1
		}
		tier := rt.Tier
		if tier == "" {
			tier = "secondary"
		}
		_, err := tx.Exec(ctx, `
				INSERT INTO work_type_model_route (work_type_key, canonical_name, weight, min_score, enabled, tier, task_quality_score, source)
				VALUES ($1, $2, $3, $4, $5, $6, $7, 'operator')
			`, key, rt.CanonicalName, wt, rt.MinScore, rt.Enabled, tier, rt.TaskQualityScore)
		if err != nil {
			writeAutoRouteInternalErr(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}

	out, err := h.fetchRoutes(ctx, key)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{"key": key, "model_routes": out})
}

func (h *WorkTypeHandlers) fetchWorkType(ctx context.Context, key string) (workTypeConfig, error) {
	row := h.db.QueryRow(ctx, `
		SELECT key, label, category, l1_task_type, default_profile,
		       tags, prompt_keywords, system_prompt, acc_task_type, enabled, sort_order,
		       synced_from_acc_at, updated_at
		FROM work_type_config WHERE key = $1
	`, key)
	return scanWorkTypeRow(row)
}

func (h *WorkTypeHandlers) fetchRoutes(ctx context.Context, key string) ([]modelRoute, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, canonical_name, weight, min_score, enabled,
		       COALESCE(tier, 'secondary'), COALESCE(task_quality_score, 0)
		FROM work_type_model_route
		WHERE work_type_key = $1
		ORDER BY
		    CASE tier WHEN 'primary' THEN 0 WHEN 'secondary' THEN 1 WHEN 'fallback' THEN 2 ELSE 3 END,
		    weight DESC,
		    canonical_name
	`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]modelRoute, 0)
	for rows.Next() {
		var rt modelRoute
		var weight, minScore float64
		if err := rows.Scan(&rt.ID, &rt.CanonicalName, &weight, &minScore, &rt.Enabled,
			&rt.Tier, &rt.TaskQualityScore); err != nil {
			warnRowSkip("workTypes.fetchRoutes", err)
			continue
		}
		rt.Weight = weight
		rt.MinScore = minScore
		out = append(out, rt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work type model routes: %w", err)
	}
	return out, nil
}

func (h *WorkTypeHandlers) fetchRoutesForKeys(ctx context.Context, keys []string) (map[string][]modelRoute, error) {
	out := make(map[string][]modelRoute, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `
		SELECT work_type_key, id, canonical_name, weight, min_score, enabled,
		       COALESCE(tier, 'secondary'), COALESCE(task_quality_score, 0)
		FROM work_type_model_route
		WHERE work_type_key = ANY($1)
		ORDER BY work_type_key,
		    CASE tier WHEN 'primary' THEN 0 WHEN 'secondary' THEN 1 WHEN 'fallback' THEN 2 ELSE 3 END,
		    weight DESC,
		    canonical_name
	`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var rt modelRoute
		var weight, minScore float64
		if err := rows.Scan(&key, &rt.ID, &rt.CanonicalName, &weight, &minScore, &rt.Enabled,
			&rt.Tier, &rt.TaskQualityScore); err != nil {
			warnRowSkip("workTypes.fetchRoutesForKeys", err)
			continue
		}
		rt.Weight = weight
		rt.MinScore = minScore
		out[key] = append(out[key], rt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work type model routes by key: %w", err)
	}
	return out, nil
}

type scannable interface {
	Scan(dest ...any) error
}

func scanWorkType(rows scannable) (workTypeConfig, error) {
	return scanWorkTypeRow(rows)
}

func scanWorkTypeRow(row scannable) (workTypeConfig, error) {
	var wt workTypeConfig
	var accTask *string
	var syncedAt *time.Time
	err := row.Scan(
		&wt.Key, &wt.Label, &wt.Category, &wt.L1TaskType, &wt.DefaultProfile,
		&wt.Tags, &wt.PromptKeywords, &wt.SystemPrompt, &accTask, &wt.Enabled, &wt.SortOrder,
		&syncedAt, &wt.UpdatedAt,
	)
	if err != nil {
		return wt, err
	}
	wt.ACCTaskType = accTask
	wt.SyncedFromACCAt = syncedAt
	if wt.Tags == nil {
		wt.Tags = []string{}
	}
	if wt.PromptKeywords == nil {
		wt.PromptKeywords = []string{}
	}
	return wt, nil
}

func parseStringSlice(v interface{}) ([]string, error) {
	arr, ok := v.([]interface{})
	if !ok {
		return nil, errors.New("not an array")
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, errors.New("not all strings")
		}
		out = append(out, s)
	}
	return out, nil
}
