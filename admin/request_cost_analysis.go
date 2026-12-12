package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// 请求成本分析端点（2026-12-12 引入；2026-12-13 三日修订审计轮重写）。
//
// 原实现（c1790da63b）三处不可用，逐条取证如下：
//
//	① 对 *pgxpool.Pool 调 database/sql 的 QueryRowContext/QueryContext，且
//	  "encoding/json" 导入未使用 ⇒ admin 包编译红（干净树 go build ./... 实测）。
//	② SQL 读 `FROM request_logs` —— 该表已被迁移 890 整族删除（211 真库
//	  information_schema 实测只剩 session_turns / session_turns_hot 与 canonical
//	  视图 request_logs_with_current_month）⇒ 即使编译过，每次调用也恒 42P01。
//	③ 与前端契约不一致：后端必填 view/start/end、回 {stats, top_requests[{id,…}]}；
//	  前端发 start_time/end_time、读 cost_stats 与 top_requests[].request_id …
//	  ⇒ 恒 400（或恒空卡片）。
//	④ 空区间 AVG/PERCENTILE_CONT 返回 NULL，直接 Scan 进 float64 ⇒ 500。
//
// 本版按前端页面真实读数的字段重定契约（见 RequestCostAnalysisResponse），
// 数据源只用 canonical 视图，时间范围走 parseStatsTimeRange（系统时区日历日、
// 跨度上限与其它统计端点同口径），错误分类走聚合读面统一守卫。

// requestCostAnalysisDefaultDays 是未给 start/end 时的默认滚动窗口（天）。
const requestCostAnalysisDefaultDays = 7

// requestCostAnalysisTopLimit 是高成本请求列表的固定条数上限。
const requestCostAnalysisTopLimit = 50

// requestCostQueryTimeout 是单次查询（统计 + 明细各一次）的时间预算。
const requestCostQueryTimeout = 30 * time.Second

// RequestCostStats 单请求 cost_usd（USD）在窗口内的均值与分位数。
type RequestCostStats struct {
	Mean float64 `json:"mean"`
	P95  float64 `json:"p95"`
	P5   float64 `json:"p5"`
}

// TopCostRequest 高成本请求行。tenant_id / user 在 canonical 视图里都是 text
// （不是数字 ID）；user 取 owner_user（没有数值 user_id 列）。
type TopCostRequest struct {
	RequestID    string    `json:"request_id"`
	TenantID     string    `json:"tenant_id"`
	User         string    `json:"user"`
	Model        string    `json:"model"`
	CostUSD      float64   `json:"cost_usd"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	Timestamp    time.Time `json:"timestamp"`
	Success      bool      `json:"success"`
	LatencyMs    int       `json:"latency_ms"`
}

// RequestCostAnalysisResponse 是 GET /api/admin/request-cost-analysis 的响应体
// （与 web/src/api/admin.ts 的 RequestCostAnalysisResponse 逐字段对齐）。
type RequestCostAnalysisResponse struct {
	CostStats   RequestCostStats `json:"cost_stats"`
	TopRequests []TopCostRequest `json:"top_requests"`
}

// HandleRequestCostAnalysis 处理请求成本分析：
// GET /api/admin/request-cost-analysis?start=YYYY-MM-DD&end=YYYY-MM-DD[&tenant_id=…]
// （或 ?days=N 走滚动窗口；两者口径见 parseStatsTimeRange）。
//
// 权限：superAdmin（路由注册处）。只读聚合，不写库。
func (h *Handler) HandleRequestCostAnalysis(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	tr, err := parseStatsTimeRange(r, requestCostAnalysisDefaultDays)
	if err != nil {
		writeJSONErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var start, end time.Time
	if tr.Custom {
		start, end = tr.Start, tr.End
	} else {
		end = time.Now()
		start = end.Add(-time.Duration(tr.Hours) * time.Hour)
	}
	// tenant_id 在 canonical 视图里是 text：原样按字符串过滤，不做数值转换。
	tenantID := queryString(r, "tenant_id")

	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not available", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), requestCostQueryTimeout)
	defer cancel()

	stats, err := queryRequestCostStats(ctx, h.db, start, end, tenantID)
	if writeAggQueryErr(w, ctx, "request cost analysis stats", err) {
		return
	}
	top, err := queryTopCostRequests(ctx, h.db, start, end, tenantID)
	if writeAggQueryErr(w, ctx, "request cost analysis top requests", err) {
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, RequestCostAnalysisResponse{CostStats: stats, TopRequests: top})
}

// requestCostQueryer 是两条查询需要的最小读面：*pgxpool.Pool 与测试替身
// （pgxmock）都满足（与本包 firstTurnQueryer 等既有写法同款）。
type requestCostQueryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// 四条查询各写成**整条字面量**（不在运行期拼接 WHERE 片段）：canonical 视图读点
// 登记簿（admin/canonical_read_points_registry_test.go）按字面量统计每个读点
// 引用到的列，拼接片段会让登记的列集合不完整。
// 占位符：$1=start、$2=end；带租户过滤的变体多一个 $3=tenant_id。
const requestCostStatsSQL = `
	SELECT
		COALESCE(AVG(cost_usd), 0)::float8                                          AS mean,
		COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY cost_usd), 0)::float8 AS p95,
		COALESCE(PERCENTILE_CONT(0.05) WITHIN GROUP (ORDER BY cost_usd), 0)::float8 AS p5
	FROM request_logs_with_current_month
	WHERE ts >= $1 AND ts < $2 AND cost_usd IS NOT NULL`

const requestCostStatsTenantSQL = `
	SELECT
		COALESCE(AVG(cost_usd), 0)::float8                                          AS mean,
		COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY cost_usd), 0)::float8 AS p95,
		COALESCE(PERCENTILE_CONT(0.05) WITHIN GROUP (ORDER BY cost_usd), 0)::float8 AS p5
	FROM request_logs_with_current_month
	WHERE ts >= $1 AND ts < $2 AND cost_usd IS NOT NULL AND tenant_id = $3`

const topCostRequestsSQL = `
	SELECT
		request_id,
		COALESCE(tenant_id, ''),
		COALESCE(owner_user, ''),
		COALESCE(outbound_model, client_model, ''),
		COALESCE(prompt_tokens, 0),
		COALESCE(completion_tokens, 0),
		cost_usd,
		COALESCE(success, false),
		COALESCE(latency_ms, 0),
		ts
	FROM request_logs_with_current_month
	WHERE ts >= $1 AND ts < $2 AND cost_usd IS NOT NULL
	ORDER BY cost_usd DESC, ts DESC, request_id
	LIMIT $3`

const topCostRequestsTenantSQL = `
	SELECT
		request_id,
		COALESCE(tenant_id, ''),
		COALESCE(owner_user, ''),
		COALESCE(outbound_model, client_model, ''),
		COALESCE(prompt_tokens, 0),
		COALESCE(completion_tokens, 0),
		cost_usd,
		COALESCE(success, false),
		COALESCE(latency_ms, 0),
		ts
	FROM request_logs_with_current_month
	WHERE ts >= $1 AND ts < $2 AND cost_usd IS NOT NULL AND tenant_id = $3
	ORDER BY cost_usd DESC, ts DESC, request_id
	LIMIT $4`

// queryRequestCostStats 计算窗口内单请求成本的 mean / P95 / P5。
// 空窗口时聚合返回 NULL ⇒ 全部 COALESCE 成 0（不把「没数据」表达成 500）。
func queryRequestCostStats(ctx context.Context, q requestCostQueryer, start, end time.Time, tenantID string) (RequestCostStats, error) {
	query, args := requestCostStatsSQL, []any{start, end}
	if tenantID != "" {
		query, args = requestCostStatsTenantSQL, []any{start, end, tenantID}
	}

	var stats RequestCostStats
	err := q.QueryRow(ctx, query, args...).Scan(&stats.Mean, &stats.P95, &stats.P5)
	if err != nil {
		return RequestCostStats{}, err
	}
	return stats, nil
}

// queryTopCostRequests 取窗口内成本最高的前 requestCostAnalysisTopLimit 条请求
// （按 cost_usd 降序）。无数据时返回空切片（JSON 编码成 []，而不是 null）。
func queryTopCostRequests(ctx context.Context, q requestCostQueryer, start, end time.Time, tenantID string) ([]TopCostRequest, error) {
	query, args := topCostRequestsSQL, []any{start, end, requestCostAnalysisTopLimit}
	if tenantID != "" {
		query, args = topCostRequestsTenantSQL, []any{start, end, tenantID, requestCostAnalysisTopLimit}
	}

	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	requests := make([]TopCostRequest, 0, requestCostAnalysisTopLimit)
	for rows.Next() {
		var req TopCostRequest
		if err := rows.Scan(
			&req.RequestID, &req.TenantID, &req.User, &req.Model,
			&req.InputTokens, &req.OutputTokens, &req.CostUSD,
			&req.Success, &req.LatencyMs, &req.Timestamp,
		); err != nil {
			return nil, err
		}
		requests = append(requests, req)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return requests, nil
}
