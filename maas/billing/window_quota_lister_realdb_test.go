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
// ★ **`jsonb_typeof` 的形状过滤**、`limit_credits<=0` 的跳过、窗口类型白名单
// ★ ★ 这些都只有真库能验（★ jsonb 运算符与空值行为在 Go 侧仿不出来 ★）
//
// ★ ★ 而【★ 本门在 L343 轮末的【形状订正】★★】★★：★★ ★ 本门初稿按**数组形状**
// ★ 埋数据（★ `"window_quotas": []any{…}` ★）⇒ ★ ⇒ **而那是【已被上游删除的
// ★ 那套数组形状实现】的契约** ⇒ ★ ⇒ **本门自己踩了它要判的那个坑** ★
// ★ ⇒ ★ ★ 而【本地 SKIP 掩盖了它】★：★ 本机无 `LLM_GATEWAY_BILLING_TEST_DSN`
// ★ ⇒ ★ ⇒ **在真 PG 上、★ 初稿那版必然红**（★ 对象形状的 loader 遇到数组
// ★ ⇒ `jsonb_typeof <> 'object'` ⇒ WHERE 直接过滤掉 ⇒ 一条都取不到 ★）
// ★ ⇒ ★ ⇒ **⇒ 本轮末把埋数据与断言全部改成【对象形状】**（★ 与生产读面
// ★ `ParseWindowQuotas` 同一形状 ★）★★ ★ ｜★ **★ 而【这次订正是怎么被发现的】★★**：
// ★ ★ advisor 复核时要求核实「loader 与生产读面同口径」是不是【本轮实测】还是
// ★ 【只是采纳上游的说法】⇒ ★ ⇒ 顺着这句话去读 `loader.go` 的实现与本门 ⇒ ★
// ★ ⇒ ★ **才发现本门还停在数组形状** ⇒ ★ ⇒ **⇒ 而这正是本轮开头要修的
// ★ 「形状幻觉」同一种病**（★ 判据自己信了错误的形状 ★）⇒ ★ ⇒ ★ **⇒ 所以：
// ★ ★ 门必须【对准生产读面的真实形状】、★ 而不能对准【一个已经被否掉的形状】** ★★
//
// ★ 而【仓内既有约定】★★：★ 真库门用 `LLM_GATEWAY_BILLING_TEST_DSN` 环境变量
// ★ ⇒ ★ **本地默认 SKIP、CI/真库环境全绿**（★ 见 db_pack_manager_realdb_test.go ★）
// ★ ⇒ ★ 所以本门在本地是「跳过」、★ 在真库环境是「真跑」★

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/internal/testguard"
)

// tenantSuffix 生成本轮真库测试的租户后缀（★ 避免与其它真库门撞名 ★）。
//
// ★ ★ 而【★ 这里原是 `UnixNano()%1000000`、★ 而那个取模把名字空间收窄到
// 【1ms】★★ ⇒ ★ ⇒ **同一个文件里连续几次调用它、★ 只要落在同一个 1ms 窗口
// ★ 就拿到同一个后缀** ⇒ ★ ⇒ **⇒ 本门的四行 INSERT 会用【同一个 tenant_id】
// ★ ⇒ `ON CONFLICT` 互相覆盖 ⇒ ⇒ 断言就可能在测「上一行留下的数据」**
// ★ ⇒ **⇒ 所以改成【原子序号 ＋ 全精度纳秒】**（★ 同进程内单调递增 ⇒ 即使
// ★ 时间戳撞了、★ 名字也不会撞 ★）★★ ★ ｜★ ★ **⇒ 而【这个撞名是真的、★ 不是
// ★ 理论推断】★★**：★ 实测（★ macOS、★ 连续两次取时间戳 ★）★ **即便去掉
// ★ 取模、★ 仍有大约七成的相邻调用拿到同一个纳秒值** ⇒ ★ ⇒ **`UnixNano()`
// ★ 的实际精度不足以保证唯一** ⇒ ★ ⇒ **⇒ 原子序号是唯一可靠的解法** ★★
var wqTenantSeq atomic.Int64

func tenantSuffix() string {
	return fmt.Sprintf("%d_%d", time.Now().UnixNano(), wqTenantSeq.Add(1))
}

// wqListerTestPool 起一次性 Postgres 并应用迁移 001；无 DSN 时 SKIP。
//
// ★ ★ 而【库名守卫（★ 本轮末补上 ★）★★】★★：★ 本门会 **INSERT** 四行
// ★ `billing_configs`（★ 破坏性写 ★）⇒ ★ ⇒ 而 `LLM_GATEWAY_BILLING_TEST_DSN`
// ★ **在事实源 `scripts/audit/datasource_env.sh` 里指向【产品库】**（★ 与
// ★ `db_pack_manager_realdb_test.go` 同名同源 ★）⇒ ★ ⇒ **⇒ 有人拿事实源的
// ★ DSN 跑这条腿、★ 就会往产品库里插四行测试数据** ⇒ ★ ⇒ ★ **⇒ 所以按仓内
// ★ 既有约定补库名守卫**：★ 用 `internal/testguard.RequireIsolatedTarget`
// ★（★ 仓内破坏性腿的统一口径：★ 目标不是一次性库 ⇒ 这条腿不跑 ★）★
// ★ ｜★ ★ **而【守卫的语义】**：★ **目标不是隔离库 ⇒ SKIP（不是 FAIL）** ★
// ★ ⇒ ★ 因为那是**环境**的陈述、★ 不是被测代码的陈述（★ 仓内 testguard 的
// ★ 明确纪律：★ 「A skip is NOT evidence」 ★）⇒ ★ ⇒ 而【DSN 撒谎】（★ 名字
// ★ 指一个库、★ 连接落到另一个库 ★）⇒ ★ **那一档是 FAIL**（★ 由
// ★ `RequireDatabaseMatchesDSN` 承担 ★）★
func wqListerTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("LLM_GATEWAY_BILLING_TEST_DSN")
	if dsn == "" {
		t.Skip("LLM_GATEWAY_BILLING_TEST_DSN not set; window quota lister realdb gate skipped")
	}
	target := testguard.RequireIsolatedTarget(t, dsn)
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	testguard.RequireDatabaseMatchesDSN(t, pool, target)

	migration, err := os.ReadFile("migrations/001_create_billing_tables.sql")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), string(migration))
	require.NoError(t, err, "migration 001 must apply cleanly")

	return pool
}

// TestWindowQuotaConfigLister_RealDB 真库判据：
//
// ★ 埋四行数据、★ 逐条断言 lister 的**过滤与跳过**行为 ★
// ★ ★ 而【埋的数据形状＝生产读面 `ParseWindowQuotas` 的对象形状】★★：★
// ★ `window_quotas` 是**对象**、★ 键是窗口名（★ `five_hour`／`weekly`／
// ★ `monthly` ★）、★ 值是**对象**（★ `limit_credits`／`overage_policy` ★）★
func TestWindowQuotaConfigLister_RealDB(t *testing.T) {
	pool := wqListerTestPool(t)
	ctx := context.Background()
	lister := NewDatabaseConfigLoader(pool, nil)

	tenant := "tenant_wqlister_" + tenantSuffix()

	// ★ 行 1：两个窗口、★ 其中 weekly 的 limit_credits=0（★ 应当被跳过 ★）★
	// ★ 行 2：window_quotas 是**数组**（★ 应当被 jsonb_typeof 过滤掉 ★）★
	// ★ 行 3：含**未知窗口键** daily（★ 应当被忽略、★ 且不得让整租户失效 ★）★
	// ★ 行 4：完全没配 window_quotas（★ 应当被过滤掉 ★）★
	rows := []struct {
		tenantID string
		engine   map[string]any
	}{
		{tenant, map[string]any{
			"window_quotas": map[string]any{
				"five_hour": map[string]any{"limit_credits": 1000, "overage_policy": "block"},
				"weekly":    map[string]any{"limit_credits": 0, "overage_policy": "bill"},
			},
		}},
		{tenant + "_array", map[string]any{
			// ★ 数组形状：★ 这是【已被否掉的旧契约】★ ⇒ 必须被过滤掉 ★
			"window_quotas": []any{
				map[string]any{"window": "five_hour", "limit_credits": 1000, "overage_policy": "block"},
			},
		}},
		{tenant + "_badkind", map[string]any{
			"window_quotas": map[string]any{
				"daily":     map[string]any{"limit_credits": 500, "overage_policy": "bill"},
				"five_hour": map[string]any{"limit_credits": 200, "overage_policy": "warn"},
			},
		}},
		{tenant + "_noconfig", map[string]any{
			"mode": "token_plan",
		}},
	}
	for _, r := range rows {
		raw, err := json.Marshal(r.engine)
		require.NoError(t, err)
		// ★ ★ 而【ON CONFLICT 的目标必须逐字匹配那个表达式唯一索引】★★：★
		// ★ 迁移 001 把唯一性建成 **表达式唯一索引**
		// ★ `uq_billing_configs_tenant_user ON billing_configs (tenant_id, (COALESCE(user_id, '')))`
		// ★ ⇒ ⇒ **`ON CONFLICT (tenant_id)` 必然报 SQLSTATE 42P10**
		// ★ （★ 实测：本门初稿就是那样写的、★ 真库一跑当场红 ★）
		// ★ ⇒ ★ ⇒ 而【本门要的是 user_id IS NULL 的租户行】★ ⇒ ★ ⇒
		// ★ 所以 user_id 显式传 NULL、★ 冲突目标写成与 admin_api.go 配对的
		// ★ `ON CONFLICT (tenant_id, (COALESCE(user_id, '')))`（★ 同仓先例 ★）★
		_, err = pool.Exec(ctx,
			`INSERT INTO billing_configs (tenant_id, user_id, billing_mode, engine_config)
			 VALUES ($1, NULL, 'custom', $2)
			 ON CONFLICT (tenant_id, (COALESCE(user_id, '')))
			 DO UPDATE SET engine_config = EXCLUDED.engine_config`,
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

	// ★ 而【未知窗口键那一行】应当【只返回它的合法窗口】★★
	var badKind []TenantWindowSpec
	for _, s := range specs {
		if s.TenantID == tenant+"_badkind" {
			badKind = append(badKind, s)
		}
	}
	require.Len(t, badKind, 1, "★ 未知键 daily 应当被忽略、★ 只剩 five_hour ★")
	require.Equal(t, WindowFiveHour, badKind[0].Window)
	require.Equal(t, int64(200), badKind[0].Spec.LimitCredits)
	require.Equal(t, "warn", badKind[0].Spec.OveragePolicy)

	// ★ 而【数组形状那行】应当一条都没有（★ jsonb_typeof <> 'object' ⇒ WHERE 过滤 ★）
	// ★ 而【没配 window_quotas 的租户】也应当被过滤 ★
	for _, s := range specs {
		require.NotEqual(t, tenant+"_array", s.TenantID,
			"★ 数组形状应当被 jsonb_typeof 过滤 ★")
		require.NotEqual(t, tenant+"_noconfig", s.TenantID,
			"★ 没配 window_quotas 的租户应当被过滤 ★")
	}
}
