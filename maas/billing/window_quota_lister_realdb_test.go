package billing

// 2026-12-05 L343 轮：窗口配额配置查询器的**真库**判据。
//
// ★ ★ 而【实现者是谁】★：★ 并行车道的批判式审计轮 N1 删除了本车道原建的
// ★ `DBWindowQuotaConfigLister`（★ 按数组形状解析、★ 与生产读面的对象形状
// ★ 矛盾 ⇒ 形状幻觉 ★）⇒ ★ 改由 `*DatabaseConfigLoader` 实现该接口
// ★ ⇒ ★ 本门随之对齐上游实现者 ★
//
// ★ 为什么需要这道门（★ 本轮装配门只用了 stub ★）：
// ★ 装配门证明的是【接线通了、指标会被写】★
// ★ ⇒ ★ 而【查询本身对不对】是另一件事：★ SQL 的 jsonb 路径、
// ★ `jsonb_array_length` 的过滤、`limit_credits<=0` 的跳过、窗口类型白名单
// ★ ★ 这些都只有真库能验（★ jsonb 运算符与空数组行为在 Go 侧仿不出来 ★）
//
// ★ 而【仓内既有约定】★★：★ 真库门用 `LLM_GATEWAY_BILLING_TEST_DSN` 环境变量
// ★ ⇒ ★ **本地默认 SKIP、CI/真库环境全绿**（★ 见 db_pack_manager_realdb_test.go ★）
// ★ ⇒ ★ 所以本门在本地是「跳过」、★ 在真库环境是「真跑」★

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// tenantSuffix 生成本轮真库测试的租户后缀（★ 避免与其它真库门撞名 ★）。
func tenantSuffix() string {
	return fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
}

// wqListerTestPool 起一次性 Postgres 并应用迁移 001；无 DSN 时 SKIP。
func wqListerTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("LLM_GATEWAY_BILLING_TEST_DSN")
	if dsn == "" {
		t.Skip("LLM_GATEWAY_BILLING_TEST_DSN not set; window quota lister realdb gate skipped")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	migration, err := os.ReadFile("migrations/001_create_billing_tables.sql")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), string(migration))
	require.NoError(t, err, "migration 001 must apply cleanly")

	return pool
}

// TestWindowQuotaConfigLister_RealDB 真库判据：
//
// ★ 埋三行数据、★ 逐条断言 lister 的**过滤与跳过**行为 ★
func TestWindowQuotaConfigLister_RealDB(t *testing.T) {
	pool := wqListerTestPool(t)
	ctx := context.Background()
	lister := NewDatabaseConfigLoader(pool, nil)

	tenant := "tenant_wqlister_" + tenantSuffix()

	// ★ 行 1：两个窗口、★ 其中一个 limit_credits=0（★ 应当被跳过 ★）★
	// ★ 行 2：window_quotas 为空数组（★ 应当被 WHERE 过滤掉 ★）★
	// ★ 行 3：非法窗口类型（★ 应当被白名单跳过 ★）★
	// ★ 行 4：完全没配 window_quotas（★ 应当被过滤掉 ★）★
	rows := []struct {
		tenantID string
		engine   map[string]any
	}{
		{tenant, map[string]any{
			"window_quotas": []any{
				map[string]any{"window": "five_hour", "limit_credits": 1000, "overage_policy": "block"},
				map[string]any{"window": "weekly", "limit_credits": 0, "overage_policy": "bill"},
			},
		}},
		{tenant + "_empty", map[string]any{
			"window_quotas": []any{},
		}},
		{tenant + "_badkind", map[string]any{
			"window_quotas": []any{
				map[string]any{"window": "daily", "limit_credits": 500, "overage_policy": "bill"},
			},
		}},
		{tenant + "_noconfig", map[string]any{
			"mode": "token_plan",
		}},
	}
	for _, r := range rows {
		raw, err := json.Marshal(r.engine)
		require.NoError(t, err)
		_, err = pool.Exec(ctx,
			`INSERT INTO billing_configs (tenant_id, engine_config) VALUES ($1, $2)
			 ON CONFLICT (tenant_id) DO UPDATE SET engine_config = EXCLUDED.engine_config`,
			r.tenantID, raw)
		require.NoError(t, err)
	}

	specs, err := lister.ListTenantWindowConfigs(ctx)
	require.NoError(t, err)

	// ★ 逐条断言：★ 只有 tenant 的 five_hour 应当被返回 ★
	var got []TenantWindowSpec
	for _, s := range specs {
		if s.TenantID == tenant {
			got = append(got, s)
		}
	}
	require.Len(t, got, 1, "★ 只应有 1 条（★ weekly 的 limit_credits=0 应当被跳过 ★）")
	require.Equal(t, WindowFiveHour, got[0].Window)
	require.NotNil(t, got[0].Spec)
	require.Equal(t, int64(1000), got[0].Spec.LimitCredits)
	require.Equal(t, "block", got[0].Spec.OveragePolicy)

	// ★ 而【非法窗口类型的那行】应当一个都没有 ★
	for _, s := range specs {
		require.NotEqual(t, tenant+"_badkind", s.TenantID,
			"★ 非法窗口类型（daily）应当被白名单跳过 ★")
		require.NotEqual(t, tenant+"_empty", s.TenantID,
			"★ 空数组应当被 WHERE 过滤 ★")
		require.NotEqual(t, tenant+"_noconfig", s.TenantID,
			"★ 没配 window_quotas 的租户应当被过滤 ★")
	}
}
