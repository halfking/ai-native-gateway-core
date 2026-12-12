//go:build integration

package admin

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRequestCostAnalysisQueries_ExecuteOnRealDatabase —— 请求成本分析的**真库腿**。
//
// 原实现（c1790da63b）的 SQL 读 `FROM request_logs`，而该表已被迁移 890 整族
// 删除：这个错误只有 PostgreSQL 解析语句时才暴露（42P01）。单测钉的是「语句文本
// 不引用已退役关系」，但「语句在真 schema 上能跑、列能扫进目标类型」只有真库
// 能证明 —— 这正是本仓「列可空性只能在真库腿上钉」那条教训的同类。
//
// 四条语句逐条执行；另用「不存在的租户」证明空窗口返回 0 / 空切片而不是报错。
//
//	TEST_PG_URL='postgres://postgres@127.0.0.1:5432/llm_gateway' \
//		  go test -tags=integration ./admin/ -run TestRequestCostAnalysisQueries
func TestRequestCostAnalysisQueries_ExecuteOnRealDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_PG_URL")
	if dsn == "" {
		t.Skip("TEST_PG_URL unset — skipping does NOT constitute evidence that the cost analysis SQL parses")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	end := time.Now()
	start := end.Add(-24 * time.Hour)

	stats, err := queryRequestCostStats(ctx, pool, start, end, "")
	if err != nil {
		t.Fatalf("requestCostStatsSQL 执行失败: %v", err)
	}
	if stats.Mean < 0 || stats.P95 < 0 || stats.P5 < 0 {
		t.Fatalf("统计出现负数: %+v", stats)
	}

	empty, err := queryRequestCostStats(ctx, pool, start, end, "__no_such_tenant__")
	if err != nil {
		t.Fatalf("requestCostStatsTenantSQL 执行失败（空窗口必须是 0 而不是 NULL 扫描错）: %v", err)
	}
	if empty != (RequestCostStats{}) {
		t.Fatalf("不存在的租户应返回全 0，实际 %+v", empty)
	}

	if _, err := queryTopCostRequests(ctx, pool, start, end, ""); err != nil {
		t.Fatalf("topCostRequestsSQL 执行失败: %v", err)
	}
	rows, err := queryTopCostRequests(ctx, pool, start, end, "__no_such_tenant__")
	if err != nil {
		t.Fatalf("topCostRequestsTenantSQL 执行失败: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("不存在的租户应返回空列表，实际 %d 行", len(rows))
	}
}
