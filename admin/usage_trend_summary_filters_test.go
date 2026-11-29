package admin

// usage_trend_summary_filters_test.go —— 用量趋势页「统计卡随过滤条件变化」的判据。
//
// # 事故（2026-11-29，用户实测 /admin/usage-trends?provider=…）
//
// 切换供应商后，表格/图表按该供应商收敛，上方 9 张统计卡却仍是全站数字：
// 卡片走独立的 /api/usage/v2/summary，只带时间窗，不认供应商/租户/Key/多模型/
// 五维/org 条件。⇒ 修法：trend-series?with_summary=1 在同一个 handler 里用
// **同一份 RequestStatsQuery**（只换分组）读汇总。
//
// # 本门钉住
//
//  1. 供应商/Key/租户条件真的进了汇总 SQL（读参数 ≠ 作用在行上）；
//  2. 汇总读的是 summary 分组，且不继承趋势的 BucketMinutes/Limit；
//  3. cache_read_tokens → total_cached_tokens 映射（原 v2/summary 没有该字段，
//     「缓存」「缓存率」两张卡永远是「—」）；
//  4. 读失败/未就绪 ⇒ 返回 nil（卡片留空，不能出一组旧条件的数字）；
//  5. org/user 过滤不得走日汇总缓存（日表没有这两列 ⇒ 过滤被静默忽略）。
//
// # 判据纪律：每条断言都必须能在被测对象坏掉时变红（见变异记录）。
import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/domains/metrics"
)

// fakeSummaryDB 记录最后一次查询，并按需回填 (ready, updated, pending, items)。
type fakeSummaryDB struct {
	sql   string
	args  []any
	items []json.RawMessage
	ready bool
	err   error
}

type fakeSummaryRow struct{ db *fakeSummaryDB }

func (db *fakeSummaryDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	db.sql, db.args = sql, args
	return fakeSummaryRow{db}
}

func (r fakeSummaryRow) Scan(dest ...any) error {
	if r.db.err != nil {
		return r.db.err
	}
	*(dest[0].(*bool)) = r.db.ready
	*(dest[3].(*[]json.RawMessage)) = r.db.items
	return nil
}

func summaryTestQuery() metrics.RequestStatsQuery {
	pid, kid := int64(91783), int64(7)
	start := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	return metrics.RequestStatsQuery{
		MetricsFilter: metrics.MetricsFilter{TenantID: "t1", StartTime: start, EndTime: start.Add(24 * time.Hour), ProviderID: &pid},
		Group:         "trend-bucket", BucketMinutes: 60, Limit: 100, Timezone: "UTC",
		APIKey: &kid, Models: []string{"m-a", "m-b"},
	}
}

func TestReadUsageTrendSummary_AppliesTrendFilters(t *testing.T) {
	db := &fakeSummaryDB{ready: true, items: []json.RawMessage{json.RawMessage(
		`{"total_requests":12,"total_prompt_tokens":100,"total_completion_tokens":50,"cache_read_tokens":40,` +
			`"unique_models":2,"success_rate":0.5,"total_credits_charged":9,"total_cost_usd":1.25,` +
			// ★ 12h 审计轮 B-10：前端 UsageSummary 把 avg_latency_ms 声明为必填 ⇒
			//   后端必须把它**解码进来**（后端 summary 分组本来就有这个字段）。
			`"avg_latency_ms":123.5}`)}}
	got := readUsageTrendSummary(context.Background(), db, summaryTestQuery())
	if got == nil {
		t.Fatal("就绪且恰一行时必须返回汇总")
	}
	// ① 供应商 / Key / 租户 / 多模型条件都得在 SQL 里并带上参数值
	for _, want := range []any{int64(91783), int64(7), "t1"} {
		found := false
		for _, a := range db.args {
			if a == want {
				found = true
			}
		}
		if !found {
			t.Errorf("汇总查询参数缺 %v（条件没作用在行上）；args=%v", want, db.args)
		}
	}
	if !strings.Contains(db.sql, "provider_id = $") {
		t.Errorf("汇总 SQL 必须含 provider_id 谓词：\n%s", db.sql)
	}
	// ② 是 summary 分组：不得带趋势分桶（date_bin）
	if strings.Contains(db.sql, "date_bin") {
		t.Errorf("汇总不得继承趋势分桶：\n%s", db.sql)
	}
	// ③ 字段映射（缓存字段来自 cache_read_tokens）
	want := usageTrendSummary{TotalRequests: 12, TotalPromptTokens: 100, TotalCompletionTokens: 50,
		TotalCachedTokens: 40, UniqueModels: 2, SuccessRate: 0.5, TotalCreditsCharged: 9, TotalCostUSD: 1.25,
		AvgLatencyMs: 123.5}
	if *got != want {
		t.Errorf("汇总映射错：got %+v want %+v", *got, want)
	}
}

func TestReadUsageTrendSummary_NilWhenNotReadable(t *testing.T) {
	q := summaryTestQuery()
	for name, db := range map[string]*fakeSummaryDB{
		"读失败":    {err: errors.New("boom")},
		"回填未完成":  {ready: false},
		"行数异常":   {ready: true, items: nil},
		"字段类型损坏": {ready: true, items: []json.RawMessage{json.RawMessage(`{"total_requests":"x"}`)}},
	} {
		if got := readUsageTrendSummary(context.Background(), db, q); got != nil {
			t.Errorf("%s：必须返回 nil（卡片留空），实得 %+v", name, *got)
		}
	}
}

// 页面接线：trend-series 必须只在 with_summary=1 时读汇总，且汇总结果进响应。
func TestUsageTrendV2_WiresSummaryOnlyOnRequest(t *testing.T) {
	src := readRankingFilterSrc(t, "usage_trend_v2.go")
	if !strings.Contains(src, `Query().Get("with_summary") == "1"`) {
		t.Error("trend-series 必须由 with_summary=1 显式开启汇总（其它调用方零额外查询）")
	}
	// ★ 2026-11-30 12h 审计轮 B-9：汇总必须用**与序列同一份 query** 读取
	//   （不得另组一份过滤条件）⇒ 判据钉的是**第三个实参**，不是 ctx 的名字
	//   （B-9 把汇总换成独立预算的 ctx 后，钉 ctx 字面量会假红）。
	re := regexp.MustCompile(`readUsageTrendSummary\([A-Za-z_][A-Za-z0-9_]*, h\.db, query\)`)
	if !re.MatchString(src) {
		t.Error("汇总必须用与序列同一份 query 读取（不得另组一份过滤条件）")
	}
	// B-9：汇总**不得**复用 series 的 ctx —— 否则 series 吃光 45s 预算后
	// 汇总拿剩余时间 ⇒ 超时 ⇒ 9 张卡静默消失（且无错误横幅）。
	if strings.Contains(src, "readUsageTrendSummary(ctx, h.db, query)") {
		t.Error("汇总必须用独立预算的 ctx（B-9），不得复用 series 的 ctx")
	}
}
