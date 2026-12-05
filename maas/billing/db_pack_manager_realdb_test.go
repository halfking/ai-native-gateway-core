package billing

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/internal/testguard"
)

// dbPackTestPool 起/复用一次性 Postgres（LLM_GATEWAY_BILLING_TEST_DSN），
// 应用迁移 001 后供 DBPackManager 真库判据使用；无 DSN 时 SKIP
// （与仓内 realdb 门同一约定：本地默认跳过、CI/真库环境全绿）。
//
// ★ ★ 而【★ 库名守卫（★ 2026-12-05 L343 轮补上 ★）★★】★★：★ 本门会
// ★ **INSERT** `booster_packs`（★ 破坏性写 ★）⇒ ★ ⇒ 而
// ★ `LLM_GATEWAY_BILLING_TEST_DSN` **在事实源 `scripts/audit/datasource_env.sh`
// ★ 里指向【产品库】** ⇒ ★ ⇒ **⇒ 有人拿事实源的 DSN 跑这条腿、★ 就会往产品库
// ★ 里插测试数据** ⇒ ★ ⇒ ★ **⇒ 按仓内既有约定补库名守卫**：★ 用
// ★ `internal/testguard.RequireIsolatedTarget`（★ 仓内破坏性腿的统一口径：★
// ★ 目标不是一次性库 ⇒ 这条腿不跑 ★）＋ `RequireDatabaseMatchesDSN`（★ DSN
// ★ 撒谎那一档是 FAIL、★ 其余是 SKIP ★）★ ｜★ ★ **而【★ 为什么这条补得晚 ★】**：
// ★ ★ **★ 因为这条腿此前【从未真跑过】★★** ⇒ ★ ⇒ 它在裸 `go test` 下一直 SKIP
// ★ ⇒ ★ ⇒ 于是「它没有守卫」这件事**没有任何症状** ⇒ ★ ⇒ ★ **⇒ 直到 L343 轮
// ★ 给了它一个【能被主动调用的入口】（★ `make test-billing-realdb-gate` ★）、
// ★ 它第一次真跑、★ 才暴露出【两件事】：★ ① 它缺库名守卫（★ 本段修 ★）★
// ★ ② 它的并发用例抓出了【生产代码的一个真缺陷】（★ 登记在台账、★ 本轮不代改 ★）★★
func dbPackTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("LLM_GATEWAY_BILLING_TEST_DSN")
	if dsn == "" {
		t.Skip("LLM_GATEWAY_BILLING_TEST_DSN not set; DBPackManager realdb gate skipped")
	}
	target := testguard.RequireIsolatedTarget(t, dsn)
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	testguard.RequireDatabaseMatchesDSN(t, pool, target)

	// 应用迁移（幂等：IF NOT EXISTS / ON CONFLICT DO NOTHING）
	migration, err := os.ReadFile("migrations/001_create_billing_tables.sql")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), string(migration))
	require.NoError(t, err, "migration 001 must apply cleanly (A-1: expression unique index)")

	return pool
}

// dbPackTestTenant 生成本门独占的租户名。
//
// ★ ★ 而【★ 这里原是 `UnixNano()%1000000`、★ 而那个取模把名字空间收窄到
// 【1ms】★★ —— ⇒ 【同一个测试文件里连续几次调用它、★ 只要落在同一个 1ms
// 窗口就拿到【同一个名字】** ⇒ ★ ⇒ 那个租户里会**累积上一个用例留下的 pack**
// ⇒ ★ ⇒ ★ **⇒ 断言互相污染** ★ ｜★ ★ **而【★ 那个修法（只去掉取模）也不够 ★】**：
// ★ ★ 实测（★ L343 轮、★ macOS、★ 连续两次取时间戳 ★）：★ **去掉取模后仍有
// ★ 大约七成的相邻调用拿到同一个纳秒值** ⇒ ★ ⇒ **`time.Now().UnixNano()` 的
// ★ 实际精度不足以保证唯一** ⇒ ★ ⇒ ★ **⇒ 所以真正的修法是【加一个原子序号】**
// ★ （★ 同进程内单调递增 ⇒ 即使时间戳撞了、★ 名字也不会撞 ★）★★ ★ ｜★ ★
// ★ **而【★ 它为什么值得修 ★】**：★ ★ 本门三个用例各自 `AddPack`、★ 而它们若
// ★ 拿到同一个租户名 ⇒ ★ 库存跨用例累积 ⇒ ★ **⇒ 断言测的就不再是「本用例
// ★ 造的那点库存」** ⇒ ★ ⇒ **⇒ 而这恰恰是 L343 轮实测撞到的那道**（★ 既有
// ★ 用例红、★ 而「同样参数」的对照探针一度绿 ★ ⇒ ★ ⇒ 差别就在租户名 ★）★★
var dbPackTenantSeq atomic.Int64

func dbPackTestTenant() string {
	return fmt.Sprintf("tenant_dbpack_%d_%d", time.Now().UnixNano(), dbPackTenantSeq.Add(1))
}

// TestDBPackManager_PurchaseDeductLifecycle 真库全生命周期：
// AddPack → GetPacks → PreviewDeduction（不改库存）→ DeductFromPacks → 剩余量对账。
func TestDBPackManager_PurchaseDeductLifecycle(t *testing.T) {
	pool := dbPackTestPool(t)
	ctx := context.Background()
	m := NewDBPackManager(pool)
	tenant := dbPackTestTenant()

	// 两个增值包：10 万（早买）+ 10 万（晚买）
	expire := time.Now().AddDate(0, 0, 30)
	require.NoError(t, m.AddPack(ctx, &Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PriceCents: 10000, Currency: "CNY",
		PurchasedAt: time.Now().AddDate(0, 0, -10), ExpiresAt: &expire, Status: "active",
	}))
	require.NoError(t, m.AddPack(ctx, &Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PriceCents: 10000, Currency: "CNY",
		PurchasedAt: time.Now().AddDate(0, 0, -5), ExpiresAt: &expire, Status: "active",
	}))

	packs, err := m.GetPacks(ctx, tenant)
	require.NoError(t, err)
	require.Len(t, packs, 2)

	// 预演 15 万：不改库存
	deducted, remaining, err := m.PreviewDeduction(ctx, tenant, 150000, "fifo")
	require.NoError(t, err)
	assert.Equal(t, int64(150000), deducted)
	assert.Equal(t, int64(0), remaining)
	total, err := m.GetTotalRemaining(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(200000), total, "preview must not deduct (A-2)")

	// 真实扣减 15 万：早包耗尽、晚包剩 5 万
	deducted, remaining, err = m.DeductFromPacks(ctx, tenant, 150000, "fifo")
	require.NoError(t, err)
	assert.Equal(t, int64(150000), deducted)
	assert.Equal(t, int64(0), remaining)

	packs, err = m.GetPacks(ctx, tenant)
	require.NoError(t, err)
	require.Len(t, packs, 1, "depleted pack drops out of valid list")
	assert.Equal(t, int64(50000), packs[0].RemainingAmount)
}

// TestDBPackManager_ConcurrentDeductNoOversell 并发扣减不超卖：
// 10 个 goroutine 各扣 3 万，库存只有 10 万 ⇒ 总扣减恰好 10 万、无人超扣。
func TestDBPackManager_ConcurrentDeductNoOversell(t *testing.T) {
	pool := dbPackTestPool(t)
	ctx := context.Background()
	m := NewDBPackManager(pool)
	tenant := dbPackTestTenant()

	require.NoError(t, m.AddPack(ctx, &Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PriceCents: 10000, Currency: "CNY",
		PurchasedAt: time.Now(), Status: "active",
	}))

	const workers = 10
	const each = 30000
	results := make(chan int64, workers)
	for i := 0; i < workers; i++ {
		go func() {
			deducted, _, err := m.DeductFromPacks(ctx, tenant, each, "fifo")
			if err != nil {
				results <- -1
				return
			}
			results <- deducted
		}()
	}

	totalDeducted := int64(0)
	for i := 0; i < workers; i++ {
		d := <-results
		require.GreaterOrEqual(t, d, int64(0))
		totalDeducted += d
	}
	assert.LessOrEqual(t, totalDeducted, int64(100000), "must never oversell")
	assert.Equal(t, int64(100000), totalDeducted, "scarce stock fully consumed by racing workers")

	total, err := m.GetTotalRemaining(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
}

// TestDBPackManager_ExpirePacks 过期回收：过期包被置 expired 且不再参与扣减。
func TestDBPackManager_ExpirePacks(t *testing.T) {
	pool := dbPackTestPool(t)
	ctx := context.Background()
	m := NewDBPackManager(pool)
	tenant := dbPackTestTenant()

	expired := time.Now().Add(-time.Hour)
	require.NoError(t, m.AddPack(ctx, &Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 50000,
		RemainingAmount: 50000, PriceCents: 5000, Currency: "CNY",
		PurchasedAt: time.Now().AddDate(0, 0, -2), ExpiresAt: &expired, Status: "active",
	}))

	// 过期包不参与有效列表与扣减
	packs, err := m.GetPacks(ctx, tenant)
	require.NoError(t, err)
	assert.Empty(t, packs)
	deducted, remaining, err := m.DeductFromPacks(ctx, tenant, 1000, "fifo")
	require.NoError(t, err)
	assert.Equal(t, int64(0), deducted)
	assert.Equal(t, int64(1000), remaining)

	// ExpirePacks 置 expired（幂等）
	require.NoError(t, m.ExpirePacks(ctx, tenant))
	require.NoError(t, m.ExpirePacks(ctx, tenant))
	var status string
	err = pool.QueryRow(ctx, "SELECT status FROM booster_packs WHERE tenant_id=$1", tenant).Scan(&status)
	require.NoError(t, err)
	assert.Equal(t, "expired", status)
}
