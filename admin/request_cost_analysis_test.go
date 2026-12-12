package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

// 这组断言钉住请求成本分析端点（2026-12-13 三日修订审计轮重写）的几条事实。
//
// 背景：原实现（c1790da63b）在三处不可用，且都属「只有上线/真调用才看得见」的形态：
//
//	① 对 *pgxpool.Pool 调 database/sql 的 QueryRowContext/QueryContext ⇒ 编译红；
//	② SQL 读 `FROM request_logs` —— 该表已被迁移 890 整族删除（211 真库实测不存在）
//	  ⇒ 即使编译过也恒 42P01；
//	③ 与前端契约不一致（后端要 view/start/end、回 {stats,…}；前端发 start_time/
//	  end_time、读 cost_stats）⇒ 恒 400 / 恒空。
//
// ⇒ 本文件分别钉住：数据源只能是 canonical 视图、参数口径与其它统计端点一致、
// 响应体形状与 web/src/api/admin.ts 逐字段对齐。

// requestCostAnalysisAllSQL 是本端点会发给数据库的全部语句（新增变体时必须补进来）。
var requestCostAnalysisAllSQL = map[string]string{
	"stats":        requestCostStatsSQL,
	"stats_tenant": requestCostStatsTenantSQL,
	"top":          topCostRequestsSQL,
	"top_tenant":   topCostRequestsTenantSQL,
}

// TestRequestCostAnalysisSQLReadsOnlyCanonicalView：四条语句都必须读 canonical 视图，
// 且不得引用任何已退役的 v1 族关系名（按标识符边界判定）。
func TestRequestCostAnalysisSQLReadsOnlyCanonicalView(t *testing.T) {
	for name, sql := range requestCostAnalysisAllSQL {
		if !sqlMentionsRelation(sql, "request_logs_with_current_month") {
			t.Errorf("%s：语句没有读 canonical 视图 request_logs_with_current_month", name)
		}
		if hits := retiredV1RelationsInSQL(sql); len(hits) > 0 {
			t.Errorf("%s：语句引用了已退役的 v1 族关系 %v（迁移 890 之后不存在 ⇒ 恒 42P01）", name, hits)
		}
	}
	// 判据自证：原实现的那条 v1 形态必须被上面两条判据同时认出来，
	// 否则本门就是恒绿的。
	const v1Shape = `SELECT AVG(cost_usd) FROM request_logs WHERE ts >= $1 AND ts < $2`
	if sqlMentionsRelation(v1Shape, "request_logs_with_current_month") {
		t.Fatalf("阳性对照失真：v1 形态不应被认成 canonical 视图读点")
	}
	if hits := retiredV1RelationsInSQL(v1Shape); len(hits) == 0 {
		t.Fatalf("阳性对照失败：v1 形态 `FROM request_logs` 没有被判成已退役关系 ⇒ 本门没有牙齿")
	}
}

// TestRequestCostAnalysisSQLPlaceholders：占位符个数与参数个数逐条对上
// （带租户的明细变体是 $1..$4：start / end / tenant / limit）。
func TestRequestCostAnalysisSQLPlaceholders(t *testing.T) {
	want := map[string]int{
		requestCostStatsSQL:       2,
		requestCostStatsTenantSQL: 3,
		topCostRequestsSQL:        3,
		topCostRequestsTenantSQL:  4,
	}
	for sql, n := range want {
		if got := strings.Count(sql, "$"); got != n {
			t.Errorf("占位符个数 = %d，期望 %d：\n%s", got, n, sql)
		}
	}
}

// TestRequestCostAnalysisQueriesBindArgs：两条查询路径把窗口与租户按绑定参数发给库
// （用户输入不进 SQL 文本），并按 tenantID 是否为空选对变体。
func TestRequestCostAnalysisQueriesBindArgs(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	t.Run("stats 全量", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		mock.ExpectQuery(regexp.QuoteMeta(requestCostStatsSQL)).
			WithArgs(start, end).
			WillReturnRows(pgxmock.NewRows([]string{"mean", "p95", "p5"}).AddRow(0.5, 1.25, 0.01))
		got, err := queryRequestCostStats(context.Background(), mock, start, end, "")
		if err != nil {
			t.Fatalf("queryRequestCostStats: %v", err)
		}
		if got.Mean != 0.5 || got.P95 != 1.25 || got.P5 != 0.01 {
			t.Fatalf("stats = %+v", got)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("top 按租户", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		ts := start.Add(time.Hour)
		mock.ExpectQuery(regexp.QuoteMeta(topCostRequestsTenantSQL)).
			WithArgs(start, end, "tenant-a", requestCostAnalysisTopLimit).
			WillReturnRows(pgxmock.NewRows([]string{
				"request_id", "tenant_id", "owner_user", "model",
				"prompt_tokens", "completion_tokens", "cost_usd", "success", "latency_ms", "ts",
			}).AddRow("req-1", "tenant-a", "alice", "m1", 10, 20, 0.75, true, 321, ts))
		got, err := queryTopCostRequests(context.Background(), mock, start, end, "tenant-a")
		if err != nil {
			t.Fatalf("queryTopCostRequests: %v", err)
		}
		if len(got) != 1 || got[0].RequestID != "req-1" || got[0].User != "alice" || got[0].CostUSD != 0.75 {
			t.Fatalf("top = %+v", got)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

// TestRequestCostAnalysisResponseContract：响应体键名与前端逐字段对齐；
// 空列表编码成 []（不是 null，前端表格直接吃这个数组）。
func TestRequestCostAnalysisResponseContract(t *testing.T) {
	body, err := json.Marshal(RequestCostAnalysisResponse{
		CostStats:   RequestCostStats{Mean: 1, P95: 2, P5: 3},
		TopRequests: []TopCostRequest{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"cost_stats", "top_requests"} {
		if _, ok := got[key]; !ok {
			t.Errorf("响应缺少键 %q：%s", key, body)
		}
	}
	if string(got["top_requests"]) != "[]" {
		t.Errorf("空列表应编码成 []，实际 %s", got["top_requests"])
	}
	if _, ok := got["stats"]; ok {
		t.Errorf("不应再出现旧契约的 `stats` 键：%s", body)
	}

	row, err := json.Marshal(TopCostRequest{RequestID: "r", TenantID: "t", User: "u", Model: "m",
		CostUSD: 1, InputTokens: 2, OutputTokens: 3, Timestamp: time.Unix(0, 0).UTC(),
		Success: true, LatencyMs: 4})
	if err != nil {
		t.Fatal(err)
	}
	var rowKeys map[string]json.RawMessage
	if err := json.Unmarshal(row, &rowKeys); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"request_id", "tenant_id", "user", "model", "cost_usd",
		"input_tokens", "output_tokens", "timestamp", "success", "latency_ms"} {
		if _, ok := rowKeys[key]; !ok {
			t.Errorf("top_requests 行缺少键 %q：%s", key, row)
		}
	}
	for _, key := range []string{"id", "caller", "tokens", "user_id", "cost_cents"} {
		if _, ok := rowKeys[key]; ok {
			t.Errorf("top_requests 行不应再有虚构/旧契约键 %q：%s", key, row)
		}
	}
}

// TestHandleRequestCostAnalysisParamValidation：参数口径与其它统计端点一致 ——
// 半截区间 / 非法日期 / 超过 90 天一律 400（不静默回落）；非 GET 405；
// 参数合法但库未装配 ⇒ 503（不是 500）。
func TestHandleRequestCostAnalysisParamValidation(t *testing.T) {
	h := &Handler{}
	cases := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantBody   string
	}{
		{"非 GET", http.MethodPost, "/", http.StatusMethodNotAllowed, "method not allowed"},
		{"缺 start 与 end 之外还缺一头", http.MethodGet, "/?start=2026-12-01", http.StatusBadRequest, "start and end must both be provided"},
		{"非法日期", http.MethodGet, "/?start=2026-13-01&end=2026-12-02", http.StatusBadRequest, "invalid date range"},
		{"跨度超过 90 天", http.MethodGet, "/?start=2026-01-01&end=2026-12-31", http.StatusBadRequest, "date range cannot exceed 90 days"},
		{"参数合法但库未装配", http.MethodGet, "/?start=2026-12-01&end=2026-12-02", http.StatusServiceUnavailable, "database not available"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.HandleRequestCostAnalysis(rec, httptest.NewRequest(tc.method, tc.target, nil))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d，期望 %d；body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("body 不含 %q：%s", tc.wantBody, rec.Body.String())
			}
		})
	}
}
