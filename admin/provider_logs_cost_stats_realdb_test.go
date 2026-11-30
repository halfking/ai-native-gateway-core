// provider_logs_cost_stats_realdb_test.go —— 供应商请求列表「成本可见性」的判据。
//
// ★ 这道测试钉什么（2026-11-30 成本可见性轮）：
//
// 缺陷形态（211 生产实测，provider 36 = Vapeur AI）：
//
//  1. **成本列恒为 0.00000000**：该供应商的 model_offers 没有价格 ⇒
//     AssignRequestCost 返回 nil（「算不出来」）⇒ 会话族写路径用裸 float64
//     ⇒ 落库 0 ⇒ 「未计价」被伪装成「免费」（七天 1798 行、0 行有价）。
//  2. **缓存与积分根本没查**：请求列表的 SQL 只选了 prompt/completion/
//     total 三个 token 列 ⇒ 页面上「有 token 数、看不到缓存」。
//  3. **没有平均成本、没有 p95、没有「最贵的那 5%」**：
//     ⇒ 用户无法回答「这个供应商平均每次多少钱」「最贵的请求长什么样」。
//
// ★ 判据单位＝危害单位：危害是「**这个 API 返回的成本口径**」，
// 所以断言的是**响应体**（stats + items），不是某个内部函数。
//
// ★ 期望值来源纪律：**不手写第二套判定语义**（那是「期望值由被测对象生成」
// 的变体）⇒ 这里的期望值是「100 行 fixture 里成本 1..100、5 行未计价(NULL)、
// 2000 行历史零值」这一条**事实**算出来的数（均值 50.5、p95 90.05、
// Top5% 阈值 95.05 ⇒ 命中 5 行）。
//
// ★ 未计价行必须**不参与**均值/分位（SQL 的 AVG/percentile_cont 天然忽略
// NULL）⇒ 这正是「NULL ≠ 0」这条纪律在成本面上的落点。
//
// ★★ 2026-12-01 真机实测补：夹具里加了 **2000 行历史零值**（cost_usd=0）。
// 原因见 fixture 函数内的注释：上一版夹具只有 NULL 形态 ⇒ 「IS NOT NULL
// 口径」在判据里是绿的，上线后被 211 生产实测当场打掉（p95=0 ⇒ Top5%
// 退化成不过滤）。这批零值行是那道缺陷的**唯一**触发条件。
//
// 用法（一次性 scratch 库 / 隔离 schema）：
//
//	TEST_ADMIN_500_DSN=postgres://... go test ./admin/ -run 'ProviderLogsCost' -count=1 -v
package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const providerLogsCostProviderID = 36

// providerLogsCostFixture 建一张与「请求列表」读的那张视图同形的表。
//
// ★ 只建**被测 SQL 真正读到**的列：多建一列不会让本测试变绿/变红，
// 少建一列会 42703 ⇒ 列集合本身就是一道口径约束。
func providerLogsCostFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		CREATE TABLE request_logs_with_current_month (
			id BIGSERIAL PRIMARY KEY,
			ts TIMESTAMPTZ NOT NULL DEFAULT now(),
			request_id TEXT,
			credential_id BIGINT,
			provider_id BIGINT,
			client_model TEXT,
			outbound_model TEXT,
			success BOOLEAN DEFAULT TRUE,
			error_kind TEXT,
			prompt_tokens INTEGER,
			completion_tokens INTEGER,
			total_tokens INTEGER,
			cost_usd NUMERIC(14,8),
			latency_ms INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			credits_charged BIGINT,
			cost_display NUMERIC(14,8),
			cost_currency TEXT,
			usage_source TEXT
		)`); err != nil {
		t.Fatalf("create fixture table: %v", err)
	}
	// 100 行已计价（成本 1..100）+ 5 行**未计价**（cost_usd IS NULL）。
	// ⇒ 已计价的均值 = mean(1..100) = 50.5；p95 = 95.05。
	for i := 1; i <= 100; i++ {
		if _, err := pool.Exec(ctx, `
			INSERT INTO request_logs_with_current_month
				(ts, request_id, credential_id, provider_id, client_model, outbound_model,
				 prompt_tokens, completion_tokens, total_tokens, cost_usd, latency_ms,
				 cache_read_tokens, cache_write_tokens, credits_charged, usage_source)
			VALUES (now() - make_interval(secs => $1::float8), $2, 99042, $3, 'claude-sonnet-5-5',
			        'claude-sonnet-5-5', 1000, 100, 1100, $4, 120, 10, 5, 3, 'llm')`,
			i, fmt.Sprintf("plc-cost-%03d", i), providerLogsCostProviderID, i); err != nil {
			t.Fatalf("insert priced row %d: %v", i, err)
		}
	}
	for i := 1; i <= 5; i++ {
		if _, err := pool.Exec(ctx, `
			INSERT INTO request_logs_with_current_month
				(ts, request_id, credential_id, provider_id, client_model, outbound_model,
				 prompt_tokens, completion_tokens, total_tokens, cost_usd, latency_ms,
				 cache_read_tokens, cache_write_tokens, usage_source)
			VALUES (now() - make_interval(secs => $1::float8), $2, 99042, $3, 'claude-sonnet-5-5',
			        'claude-sonnet-5-5', 1000, 100, 1100, NULL, 120, 0, 0, 'llm')`,
			200+i, fmt.Sprintf("plc-unpriced-%03d", i), providerLogsCostProviderID); err != nil {
			t.Fatalf("insert unpriced row %d: %v", i, err)
		}
	}
	// ★★ 2000 行**历史零值**（cost_usd = 0）—— 生产上真实存在的形态：
	//
	// 旧版写路径用裸 float64，把「算不出来」落成 0.00000000（不是 NULL）。
	// 这批行**不是**「免费」，而是「当时没有价格 ⇒ 成本算不出来」；
	// 本轮 C2 把新语义改成 NULL（只对部署后新行生效）⇒ 历史 0 仍在库里。
	//
	// ★ 这批行是本轮真机实测抓到的缺陷的**唯一**触发条件：
	// 若「已计价」判据写成 `cost_usd IS NOT NULL`，这 2000 行会被算成
	// 「已计价」⇒ p95 = 0 ⇒ Top5% 门槛 = 0 ⇒ `cost_usd >= 0` 把全部行留下
	// ⇒ 「只看成本最高的 5%」退化成「不过滤」（211 生产已实测复现：
	// requests=5440 priced_requests=5440 p95=0 ⇒ 过滤返回 5440 行）。
	//
	// ★ 数量取 2000 是为了**复现生产的比例**（零值行 > 95%）⇒ 旧口径下
	// p95 落回 0 ⇒ 负控必然红，而不是「差一点」。
	if _, err := pool.Exec(ctx, `
		INSERT INTO request_logs_with_current_month
			(ts, request_id, credential_id, provider_id, client_model, outbound_model,
			 prompt_tokens, completion_tokens, total_tokens, cost_usd, latency_ms,
			 cache_read_tokens, cache_write_tokens, usage_source)
		SELECT now() - make_interval(secs => (3000 + g)::float8),
		       'plc-legacyzero-' || lpad(g::text, 5, '0'), 99042, $1, 'claude-sonnet-5-5',
		       'claude-sonnet-5-5', 1000, 100, 1100, 0, 120, 0, 0, 'llm'
		FROM generate_series(1, 2000) g`, providerLogsCostProviderID); err != nil {
		t.Fatalf("insert legacy-zero rows: %v", err)
	}
}

type providerLogsCostResponse struct {
	Total int `json:"total"`
	Items []struct {
		RequestID        string   `json:"request_id"`
		CostUSD          *float64 `json:"cost_usd"`
		CacheReadTokens  *int     `json:"cache_read_tokens"`
		CacheWriteTokens *int     `json:"cache_write_tokens"`
		CreditsCharged   *int64   `json:"credits_charged"`
		UsageSource      *string  `json:"usage_source"`
	} `json:"items"`
	Stats struct {
		Requests         int      `json:"requests"`
		PricedRequests   int      `json:"priced_requests"`
		ZeroCostRequests int      `json:"zero_cost_requests"`
		UnpricedRequests int      `json:"unpriced_requests"`
		TotalCostUSD     float64  `json:"total_cost_usd"`
		AvgCostUSD       *float64 `json:"avg_cost_usd"`
		P50CostUSD       *float64 `json:"p50_cost_usd"`
		P95CostUSD       *float64 `json:"p95_cost_usd"`
		MaxCostUSD       *float64 `json:"max_cost_usd"`
		CreditedRequests int      `json:"credited_requests"`
		TotalCredits     float64  `json:"total_credits"`
		AvgCredits       *float64 `json:"avg_credits"`
		CacheReadTokens  float64  `json:"cache_read_tokens"`
		CacheWriteTokens float64  `json:"cache_write_tokens"`
	} `json:"stats"`
	CostTopPct       float64  `json:"cost_top_pct"`
	CostThresholdUSD *float64 `json:"cost_threshold_usd"`
}

func providerLogsCostCall(t *testing.T, h *Handler, query string) providerLogsCostResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/providers/36/logs"+query, nil)
	rec := httptest.NewRecorder()
	h.providerLogs(rec, req, providerLogsCostProviderID)
	if rec.Code != http.StatusOK {
		t.Fatalf("providerLogs %s => HTTP %d: %s", query, rec.Code, rec.Body.String())
	}
	var resp providerLogsCostResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

// TestProviderLogsCostStats —— 平均成本 / p95 / 计价覆盖率 / 缓存 / 积分。
//
// ★ 负控（两条）：
//
//	① 把「未计价行」当成 0 参与均值 ⇒ avg 会变成 (1+..+100)/105 ≈ 48.1
//	   而不是 50.5 ⇒ 本条当场红；同理 priced_requests 也会从 100 变成 105。
//	② 把**历史零值行**（2000 行 cost_usd=0）当成已计价 ⇒ priced_requests
//	   变成 2105、avg 变成 5050/2105 ≈ 2.4、p95 变成 0 ⇒ 本条当场红。
//	   ★ 这条负控是 2026-12-01 真机实测后才补上的：上一版判据的夹具
//	   **没有历史零值行** ⇒ 「IS NOT NULL 口径」在判据里是绿的，
//	   上线后被生产实测当场打掉（见 admin/provider_models.go 阈值段注释）。
func TestProviderLogsCostStats(t *testing.T) {
	dsn := admin500DSN(t)
	pool, ctx := newIsolatedSchemaPool(t, dsn)
	providerLogsCostFixture(t, ctx, pool)
	h := &Handler{db: pool}

	resp := providerLogsCostCall(t, h, "")

	// 100 已计价 + 5 未计价(NULL) + 2000 历史零值 = 2105。
	if resp.Stats.Requests != 2105 {
		t.Fatalf("requests = %d, 期望 2105（100 已计价 + 5 未计价 + 2000 历史零值）", resp.Stats.Requests)
	}
	if resp.Stats.PricedRequests != 100 {
		t.Fatalf("priced_requests = %d, 期望 100（未计价行与历史零值行都不得被计入）", resp.Stats.PricedRequests)
	}
	// 历史零值行必须**单列**报出来（不隐藏、不混进分母）。
	if resp.Stats.ZeroCostRequests != 2000 {
		t.Fatalf("zero_cost_requests = %d, 期望 2000（历史未计价落 0 的行数）", resp.Stats.ZeroCostRequests)
	}
	// 未计价（NULL）行同样单列 ⇒ 三段口径闭合：100 + 2000 + 5 = 2105。
	if resp.Stats.UnpricedRequests != 5 {
		t.Fatalf("unpriced_requests = %d, 期望 5（cost_usd IS NULL 的行数）", resp.Stats.UnpricedRequests)
	}
	if sum := resp.Stats.PricedRequests + resp.Stats.ZeroCostRequests + resp.Stats.UnpricedRequests; sum != resp.Stats.Requests {
		t.Fatalf("三段口径不闭合：有价 %d ＋ 零值 %d ＋ 未计价 %d = %d，期望等于总行数 %d",
			resp.Stats.PricedRequests, resp.Stats.ZeroCostRequests, resp.Stats.UnpricedRequests, sum, resp.Stats.Requests)
	}
	if resp.Stats.AvgCostUSD == nil {
		t.Fatal("avg_cost_usd 为 nil：已计价行存在时必须有均值")
	}
	if got, want := *resp.Stats.AvgCostUSD, 50.5; got < want-0.001 || got > want+0.001 {
		t.Fatalf("avg_cost_usd = %v, 期望 %v（未计价行不参与均值）", got, want)
	}
	if resp.Stats.P95CostUSD == nil {
		t.Fatal("p95_cost_usd 为 nil")
	}
	if got, want := *resp.Stats.P95CostUSD, 95.05; got < want-0.01 || got > want+0.01 {
		t.Fatalf("p95_cost_usd = %v, 期望 %v", got, want)
	}
	if resp.Stats.MaxCostUSD == nil || *resp.Stats.MaxCostUSD != 100 {
		t.Fatalf("max_cost_usd = %v, 期望 100", resp.Stats.MaxCostUSD)
	}
	if got, want := resp.Stats.TotalCostUSD, 5050.0; got != want {
		t.Fatalf("total_cost_usd = %v, 期望 %v", got, want)
	}
	// 缓存与积分：fixture 100 行每行 cache_read=10 / cache_write=5 / credits=3。
	if got, want := resp.Stats.CacheReadTokens, 1000.0; got != want {
		t.Fatalf("cache_read_tokens = %v, 期望 %v", got, want)
	}
	if got, want := resp.Stats.CacheWriteTokens, 500.0; got != want {
		t.Fatalf("cache_write_tokens = %v, 期望 %v", got, want)
	}
	if resp.Stats.CreditedRequests != 100 {
		t.Fatalf("credited_requests = %d, 期望 100", resp.Stats.CreditedRequests)
	}
	if got, want := resp.Stats.TotalCredits, 300.0; got != want {
		t.Fatalf("total_credits = %v, 期望 %v", got, want)
	}
	// 行级字段必须随行返回（此前缓存/积分**根本没查**）。
	if len(resp.Items) == 0 {
		t.Fatal("items 为空")
	}
	first := resp.Items[0]
	if first.CacheReadTokens == nil || first.CacheWriteTokens == nil {
		t.Fatalf("行级缓存列缺失：cache_read=%v cache_write=%v", first.CacheReadTokens, first.CacheWriteTokens)
	}
	if first.CreditsCharged == nil {
		t.Fatal("行级 credits_charged 缺失")
	}
	if first.UsageSource == nil {
		t.Fatal("行级 usage_source 缺失")
	}
}

// TestProviderLogsCostTopPctFilter —— 「只看成本最高的 5%」过滤。
//
// ★ 口径：阈值 = 同口径下**已计价行**的 p95（95.05）⇒ 保留 cost_usd >= 95.05
//
//	的行 ⇒ 成本 96..100 共 5 行（100 行里 5%）。
//
// ★ 未计价的 5 行（NULL）**不参与**分位，也**不通过**阈值（NULL >= 95.05 为
//
//	NULL ⇒ 不命中）⇒ 结果里不会混进未计价行。
//
// ★ 历史零值行（2000 行 cost_usd=0）同样不参与分位、也不命中阈值
//
//	⇒ 它们既不污染 p95，也不会混进「最贵的那批」。
func TestProviderLogsCostTopPctFilter(t *testing.T) {
	dsn := admin500DSN(t)
	pool, ctx := newIsolatedSchemaPool(t, dsn)
	providerLogsCostFixture(t, ctx, pool)
	h := &Handler{db: pool}

	resp := providerLogsCostCall(t, h, "?cost_top_pct=5")

	if resp.CostTopPct != 5 {
		t.Fatalf("cost_top_pct 回传 = %v, 期望 5", resp.CostTopPct)
	}
	if resp.CostThresholdUSD == nil {
		t.Fatal("cost_threshold_usd 为 nil：过滤生效时必须回传门槛，否则页面无法说明自己在看什么")
	}
	if got, want := *resp.CostThresholdUSD, 95.05; got < want-0.01 || got > want+0.01 {
		t.Fatalf("cost_threshold_usd = %v, 期望 %v", got, want)
	}
	if resp.Total != 5 {
		t.Fatalf("total = %d, 期望 5（成本 96..100）", resp.Total)
	}
	if len(resp.Items) != 5 {
		t.Fatalf("items = %d, 期望 5", len(resp.Items))
	}
	for _, it := range resp.Items {
		if it.CostUSD == nil {
			t.Fatalf("命中行 %s 的 cost_usd 为 nil：未计价行不得混进 Top5%%", it.RequestID)
		}
		if *it.CostUSD < *resp.CostThresholdUSD {
			t.Fatalf("命中行 %s 的成本 %v 低于门槛 %v", it.RequestID, *it.CostUSD, *resp.CostThresholdUSD)
		}
	}
	// 过滤后的统计口径必须与列表同源。
	if resp.Stats.PricedRequests != 5 {
		t.Fatalf("过滤后 priced_requests = %d, 期望 5", resp.Stats.PricedRequests)
	}
	if resp.Stats.ZeroCostRequests != 0 {
		t.Fatalf("过滤后 zero_cost_requests = %d, 期望 0（历史零值行不该混进「最贵的那批」）", resp.Stats.ZeroCostRequests)
	}
}

// TestProviderLogsCostTopPctDisabledByDefault —— 不传参数时**不过滤**。
//
// ★ 这是「默认行为逐字不变」的守卫：老调用方（不带 cost_top_pct）拿到的
//
//	仍然是全量列表。
func TestProviderLogsCostTopPctDisabledByDefault(t *testing.T) {
	dsn := admin500DSN(t)
	pool, ctx := newIsolatedSchemaPool(t, dsn)
	providerLogsCostFixture(t, ctx, pool)
	h := &Handler{db: pool}

	resp := providerLogsCostCall(t, h, "")
	if resp.Total != 2105 {
		t.Fatalf("total = %d, 期望 2105（默认不过滤）", resp.Total)
	}
	if resp.CostThresholdUSD != nil {
		t.Fatalf("未启用过滤时不应回传阈值：%v", *resp.CostThresholdUSD)
	}
	if resp.CostTopPct != 0 {
		t.Fatalf("未启用过滤时 cost_top_pct 应为 0：%v", resp.CostTopPct)
	}
}
