package admin

// auto_route_correlations.go — P7.2: admin endpoint for auto-route
// correlation analysis.
//
// Reads the promoted columns on _request_logs (task_type_chosen,
// confidence_num, model_chosen, strategy_used) to answer questions
// like:
//   - For a given (task_type, strategy), which models had the
//     best success rate in the last 7 days?
//   - For a given model, what's the success rate by task type?
//   - Is there a model that performs poorly on reasoning tasks
//     but well on chat? (would be a candidate to blacklist
//     via routing overrides)
//
// Endpoint:
//
//	GET /api/admin/auto-route/correlations?days=7
//	    ?by=strategy|model|task_type (default: model)
//	    ?min_samples=20 (default: 20)
//
// Returns 5 correlation tables:
//   - byModel:  per-model success/latency/cost
//   - byStrategy: per-strategy success/latency/cost
//   - byTaskType: per-task_type success/latency/cost
//   - byModelTask: per-(model, task_type) detail (catches outliers)
//   - verdict: top-3 models by composite score per task type
//
// NOTE: All SELECTs on _request_logs in this file are wrapped with
// tenantLogsClause() (admin/session_tenant.go) — adds
// "AND tenant_id = $N" for tenant_admin callers on non-default tenants.
// Super-admin / legacy admin_key / default-tenant callers see all rows.

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// AutoRouteCorrelationsResponse is the JSON wire format returned by
// the correlations endpoint. Fields are stable for the admin UI.
type AutoRouteCorrelationsResponse struct {
	WindowDays  int                  `json:"window_days"`
	ByModel     []CorrelationRow     `json:"by_model"`
	ByStrategy  []CorrelationRow     `json:"by_strategy"`
	ByTaskType  []CorrelationRow     `json:"by_task_type"`
	ByModelTask []CorrelationRowMT   `json:"by_model_task"`
	Verdict     []CorrelationVerdict `json:"verdict"`
	GeneratedAt string               `json:"generated_at"`
}

// CorrelationRow is a generic (label, samples, success, latency,
// cost, quality) row.
type CorrelationRow struct {
	Label      string  `json:"label"`
	Samples    int     `json:"samples"`
	Success    float64 `json:"success_rate"`
	AvgLatency int     `json:"avg_latency_ms"`
	AvgCost    float64 `json:"avg_cost_usd"`
	Quality    float64 `json:"avg_quality"` // optional: present when tuning_signals is joined
}

// CorrelationRowMT extends CorrelationRow with task_type for the
// per-(model, task_type) breakdown.
type CorrelationRowMT struct {
	Model      string  `json:"model"`
	TaskType   string  `json:"task_type"`
	Samples    int     `json:"samples"`
	Success    float64 `json:"success_rate"`
	AvgLatency int     `json:"avg_latency_ms"`
	AvgCost    float64 `json:"avg_cost_usd"`
}

// CorrelationVerdict is the top-N models per task type (ranked by
// success rate, ties broken by latency).
type CorrelationVerdict struct {
	TaskType   string  `json:"task_type"`
	Model      string  `json:"model"`
	Success    float64 `json:"success_rate"`
	AvgLatency int     `json:"avg_latency_ms"`
	Rank       int     `json:"rank"`
}

// handleAutoRouteCorrelations: GET /auto-route/correlations
func (h *AutoRouteHandlers) handleAutoRouteCorrelations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	// ★ 2026-11-23 时间范围静默改写收口轮：改用 parseStatsTimeRange 支持真实区间
	tr, err := parseStatsTimeRange(r, 7)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	minSamples := 20
	if m := r.URL.Query().Get("min_samples"); m != "" {
		v, err := strconv.Atoi(m)
		if err != nil || v < 1 || v > 1000 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "min_samples must be 1-1000", nil)
			return
		}
		minSamples = v
	}

	resp := AutoRouteCorrelationsResponse{
		WindowDays:  tr.Days,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	}

	// ── By model ─────────────────────────────────────────────
	// ★ 2026-10-20（890 真删轮）：读面从 `request_logs_with_current_month_without_request_class_due_at`
	// 换成**会话族原生源** db.SessionFamilyTurnsSourceSQL()（hot ∪ parent + details 特征层）。
	//
	// 为什么必须换：那两张包装视图**直读 v1 族**（真库实测：定义体第一行就是
	// `FROM _request_logs_hot`），而 v1 族自 2026-10-13 停写后**恒 0 行**
	// ⇒ 本端点此前**恒返回空**（不报错）；890 删掉 v1 族后它们会变成 **42P01**。
	//
	// 为什么换过去不会丢列（旧注释担心的「turns 段把 model_chosen/strategy_used
	// 投影为 NULL」）：会话族原生源**自带 details 特征层的 LEFT JOIN**
	// ⇒ `model_chosen` / `strategy_used` 来自 `session_turn_details*`、
	// `task_type_chosen` 来自 `session_turns*` ⇒ 本文件依赖的列**都有值**
	// （无 details 行的轮次这三列为 NULL，而查询本来就用 `IS NOT NULL` 过滤）。
	predicate, predicateArgs := tr.sqlPredicate("ts", 1)
	byModelQuery := `
		SELECT
		    model_chosen,
		    COUNT(*) AS samples,
		    AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END) AS success,
		    COALESCE(AVG(latency_ms), 0)::int AS avg_latency,
		    COALESCE(AVG(cost_usd), 0) AS avg_cost
		FROM ` + dbpkg.SessionFamilyTurnsSourceSQL() + ` rl
		WHERE is_auto_request = TRUE
		  AND model_chosen IS NOT NULL
		  AND ` + predicate + `
		GROUP BY model_chosen
		HAVING COUNT(*) >= $` + strconv.Itoa(len(predicateArgs)+1) + `
		ORDER BY success DESC, avg_latency ASC
	`
	byModelArgs := append(predicateArgs, minSamples)
	byModelQ, byModelArgs := applyTenantFilterToQuery(r, byModelQuery, byModelArgs)
	if err := h.queryCorrelations(w, r, byModelQ, byModelArgs, &resp.ByModel, "model_chosen"); err != nil {
		return
	}

	// ── By strategy ───────────────────────────────────────────
	byStrategyQuery := `
		SELECT
		    strategy_used,
		    COUNT(*) AS samples,
		    AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END) AS success,
		    COALESCE(AVG(latency_ms), 0)::int AS avg_latency,
		    COALESCE(AVG(cost_usd), 0) AS avg_cost
		FROM ` + dbpkg.SessionFamilyTurnsSourceSQL() + ` rl
		WHERE is_auto_request = TRUE
		  AND strategy_used IS NOT NULL
		  AND ` + predicate + `
		GROUP BY strategy_used
		HAVING COUNT(*) >= $` + strconv.Itoa(len(predicateArgs)+1) + `
		ORDER BY success DESC, avg_latency ASC
	`
	byStrategyArgs := append(predicateArgs, minSamples)
	byStrategyQ, byStrategyArgs := applyTenantFilterToQuery(r, byStrategyQuery, byStrategyArgs)
	if err := h.queryCorrelations(w, r, byStrategyQ, byStrategyArgs, &resp.ByStrategy, "strategy_used"); err != nil {
		return
	}

	// ── By task type ──────────────────────────────────────────
	byTaskTypeQuery := `
		SELECT
		    task_type_chosen,
		    COUNT(*) AS samples,
		    AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END) AS success,
		    COALESCE(AVG(latency_ms), 0)::int AS avg_latency,
		    COALESCE(AVG(cost_usd), 0) AS avg_cost
		FROM ` + dbpkg.SessionFamilyTurnsSourceSQL() + ` rl
		WHERE is_auto_request = TRUE
		  AND task_type_chosen IS NOT NULL
		  AND ` + predicate + `
		GROUP BY task_type_chosen
		HAVING COUNT(*) >= $` + strconv.Itoa(len(predicateArgs)+1) + `
		ORDER BY samples DESC
	`
	byTaskTypeArgs := append(predicateArgs, minSamples)
	byTaskTypeQ, byTaskTypeArgs := applyTenantFilterToQuery(r, byTaskTypeQuery, byTaskTypeArgs)
	if err := h.queryCorrelations(w, r, byTaskTypeQ, byTaskTypeArgs, &resp.ByTaskType, "task_type_chosen"); err != nil {
		return
	}

	// ── Per-(model, task_type) — the outlier detector ─────────
	byModelTaskQuery := `
		SELECT
		    model_chosen,
		    task_type_chosen,
		    COUNT(*) AS samples,
		    AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END) AS success,
		    COALESCE(AVG(latency_ms), 0)::int AS avg_latency,
		    COALESCE(AVG(cost_usd), 0) AS avg_cost
		FROM ` + dbpkg.SessionFamilyTurnsSourceSQL() + ` rl
		WHERE is_auto_request = TRUE
		  AND model_chosen IS NOT NULL
		  AND task_type_chosen IS NOT NULL
		  AND ` + predicate + `
		GROUP BY model_chosen, task_type_chosen
		HAVING COUNT(*) >= $` + strconv.Itoa(len(predicateArgs)+1) + `
		ORDER BY success DESC, model_chosen, task_type_chosen
	`
	byModelTaskArgs := append(predicateArgs, minSamples)
	byModelTaskQ, byModelTaskArgs := applyTenantFilterToQuery(r, byModelTaskQuery, byModelTaskArgs)
	rows, err := h.db.Query(r.Context(), byModelTaskQ, byModelTaskArgs...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var r CorrelationRowMT
		if err := rows.Scan(&r.Model, &r.TaskType, &r.Samples, &r.Success,
			&r.AvgLatency, &r.AvgCost); err != nil {
			writeAutoRouteInternalErr(w, err)
			return
		}
		resp.ByModelTask = append(resp.ByModelTask, r)
	}
	if err := rows.Err(); err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}

	// ── Verdict: top-3 models per task type ────────────────────
	// R46 F9: 本查询在 main 上从未成功执行过（部署冒烟首次实跑暴露）——
	// ①内层 SELECT 裸取 success/latency_ms 而 GROUP BY 只有两维（42803，
	// 端点每次调用 500）；②外层聚合无 GROUP BY；③Scan 期望 5 列（含
	// rank）而查询只产出 4 列。重写为：聚合收敛到内层 GROUP BY，rank 由
	// 聚合值计算并作为第 5 列投影，外层直接透传。
	verdictQuery := `
		SELECT
		    task_type_chosen,
		    model_chosen,
		    success,
		    avg_latency,
		    rn
		FROM (
			SELECT
			    task_type_chosen,
			    model_chosen,
			    AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END) AS success,
			    COALESCE(AVG(latency_ms), 0)::int AS avg_latency,
			    ROW_NUMBER() OVER (
			        PARTITION BY task_type_chosen
			        ORDER BY AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END) DESC, AVG(latency_ms) ASC
			    ) AS rn
			FROM ` + dbpkg.SessionFamilyTurnsSourceSQL() + ` rl
			WHERE is_auto_request = TRUE
			  AND task_type_chosen IS NOT NULL
			  AND model_chosen IS NOT NULL
			  AND ` + predicate + `
			GROUP BY task_type_chosen, model_chosen
			HAVING COUNT(*) >= $` + strconv.Itoa(len(predicateArgs)+1) + `
		) ranked
		WHERE rn <= 3
		ORDER BY task_type_chosen, rn
	`
	verdictArgs := append(predicateArgs, minSamples)
	verdictQ, verdictArgs := applyTenantFilterToQuery(r, verdictQuery, verdictArgs)
	rows2, err := h.db.Query(r.Context(), verdictQ, verdictArgs...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer rows2.Close()
	for rows2.Next() {
		var v CorrelationVerdict
		if err := rows2.Scan(&v.TaskType, &v.Model, &v.Success, &v.AvgLatency, &v.Rank); err != nil {
			writeAutoRouteInternalErr(w, err)
			return
		}
		resp.Verdict = append(resp.Verdict, v)
	}
	if err := rows2.Err(); err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}

	// 2026-10-03：五个切片字段全是「零行时保持 nil」的写法，而 nil 切片
	// json.Marshal 成 null。前端 CorrelationsView.vue 模板直接写
	// `resp.by_model.length` —— null.length 抛 TypeError，/correlations 整页白屏。
	// 收敛在写出口而不是逐个查询处初始化：字段以后还会加，漏一个就白屏一次。
	normalizeCorrelationsResponse(&resp)
	respPkg.WriteJSON(w, http.StatusOK, resp)
	slog.Debug("auto-route correlations computed",
		"window_label", tr.label(), "by_model", len(resp.ByModel),
		"by_strategy", len(resp.ByStrategy),
		"by_task_type", len(resp.ByTaskType),
		"by_model_task", len(resp.ByModelTask),
		"verdict", len(resp.Verdict))
}

// queryCorrelations is a small helper for the three identical-shape
// queries (byModel, byStrategy, byTaskType). It runs the query,
// scans the result, and appends to the destination slice.
//
// labelCol is the column name used as the row's Label.
func (h *AutoRouteHandlers) queryCorrelations(
	w http.ResponseWriter, r *http.Request,
	query string, args []any,
	dest *[]CorrelationRow, labelCol string,
) error {
	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row CorrelationRow
		var label *string
		if err := rows.Scan(&label, &row.Samples, &row.Success,
			&row.AvgLatency, &row.AvgCost); err != nil {
			writeAutoRouteInternalErr(w, err)
			return err
		}
		if label != nil {
			row.Label = *label
		}
		*dest = append(*dest, row)
	}
	if err := rows.Err(); err != nil {
		writeAutoRouteInternalErr(w, err)
		return err
	}
	return nil
}

// RegisterAutoRouteCorrelationsRoute mounts the endpoint. We expose
// a separate Register function (vs the inline call in
// RegisterAutoRouteRoutes) so the new endpoint is easy to find.
func (h *AutoRouteHandlers) RegisterAutoRouteCorrelationsRoute(mux *http.ServeMux, adminWrap func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/admin/auto-route/correlations", adminWrap(h.handleAutoRouteCorrelations))
}

// applyTenantFilterToQuery injects "AND tenant_id = $N" (via
// tenantLogsClause) into the query just before its first "GROUP BY"
// marker, appending the tenant id to args. The first existing placeholder
// must be $1 — caller passes the existing positional args. If the caller
// is not a tenant admin on a non-default tenant, the SQL and args are
// returned unchanged (no-op).
//
// We use the "GROUP BY" anchor because every query in this file follows
// the shape: WHERE ... AND ts >= ... GROUP BY ... HAVING ... — so the
// tenant filter belongs between the WHERE and the GROUP BY.
func applyTenantFilterToQuery(r *http.Request, query string, args []any) (string, []any) {
	tenantFrag, tenantArgs, _ := tenantLogsClause(r, len(args)+1)
	if tenantFrag == "" {
		return query, args
	}
	if strings.Contains(query, "GROUP BY") {
		query = strings.Replace(query, "GROUP BY", tenantFrag+"\n\t\tGROUP BY", 1)
	} else {
		// fallback: append at end (still valid SQL — filter applies to all rows)
		query = query + tenantFrag
	}
	args = append(args, tenantArgs...)
	return query, args
}

// normalizeCorrelationsResponse 把五个切片字段里的 nil 收敛成空切片。
//
// 抽成独立函数而不是内联在 handler 里，是因为**这类 bug 只有在没有数据时
// 才复现**（有数据时切片非 nil，接口完全正常），打真实接口的集成测试基本
// 碰不到。配套单测直接构造零值结构体调用本函数，见 admin/json_contract_test.go。
func normalizeCorrelationsResponse(resp *AutoRouteCorrelationsResponse) {
	if resp.ByModel == nil {
		resp.ByModel = []CorrelationRow{}
	}
	if resp.ByStrategy == nil {
		resp.ByStrategy = []CorrelationRow{}
	}
	if resp.ByTaskType == nil {
		resp.ByTaskType = []CorrelationRow{}
	}
	if resp.ByModelTask == nil {
		resp.ByModelTask = []CorrelationRowMT{}
	}
	if resp.Verdict == nil {
		resp.Verdict = []CorrelationVerdict{}
	}
}
