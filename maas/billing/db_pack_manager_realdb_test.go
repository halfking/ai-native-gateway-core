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

// TestDBPackManager_ConcurrentScarceStockShapes 并发抢稀缺库存的**形态矩阵**：
// 每个形态都是「总需求 ≥ 库存」⇒ 正确行为是**库存被抢干净**（★ 不超卖、★
// 也不剩尾款 ★）。
//
// ★ 【★ 为什么要有这个矩阵 ★】★★★：★ L166 那条断言（★ 10×30000／库存 10 万 ★）
// ★ 只覆盖了**一个**形态 ⇒ ⇒ 而并发扣减的形态差异很大（★ 尾款恰好小于某个
// worker 的额度、★ 恰好整除、★ 库存只有 1、★ 单 worker 独占 ★……）★ ⇒ ⇒ 单条
// 断言覆盖不到「尾款被整段跳过」那一族 ⇒ ⇒ 这里用 8 个形态把它钉住 ★
//
// ★ 【★ 每条形态都断言三件事 ★】★★★：
// ★ ① **总扣减 ≡ 库存**（★ 稀缺库存被抢干净 —— ★ 这正是 L166 的既有断言 ★）
// ★ ② **总扣减 ≤ 库存**（★ 绝不超卖 ★）
// ★ ③ **库存余额归零**（★ 没有尾款被整段留在包里 ★）
//
// ★ 而【★ 有三个形态是专门为「旧实现漏扣尾款」挑的 ★】★★★：★ 尾款是「小于
// 某个 worker 额度」的那几个（★ 100000/30000 ⇒ 尾款 10000 ★、★ 999/500 ⇒
// 尾款 499 ★、★ 7/3 ⇒ 尾款 1 ★）★ ⇒ ⇒ 旧实现在这三个形态上会**留下尾款** ★
func TestDBPackManager_ConcurrentScarceStockShapes(t *testing.T) {
	shapes := []struct {
		name    string
		stock   int64
		workers int
		each    int64
	}{
		{"L166 原形态：10×30000 抢 10 万", 100000, 10, 30000},
		{"尾款 499：3×500 抢 999", 999, 3, 500},
		{"尾款 1：7×3 抢 7", 7, 7, 3},
		{"整除：20×100 抢 1000", 1000, 20, 100},
		{"两人对半：2×100 抢 100", 100, 2, 100},
		{"尾款 50：3×50 抢 100", 100, 3, 50},
		{"库存只有 1：4×1 抢 1", 1, 4, 1},
		{"单 worker 独占：1×50 抢 50", 50, 1, 50},
	}

	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			pool := dbPackTestPool(t)
			ctx := context.Background()
			m := NewDBPackManager(pool)
			tenant := dbPackTestTenant()

			require.NoError(t, m.AddPack(ctx, &Pack{
				TenantID: tenant, PackType: "token_pack", QuotaAmount: shape.stock,
				RemainingAmount: shape.stock, PriceCents: 10000, Currency: "CNY",
				PurchasedAt: time.Now(), Status: "active",
			}))

			results := make(chan int64, shape.workers)
			for i := 0; i < shape.workers; i++ {
				go func() {
					deducted, _, err := m.DeductFromPacks(ctx, tenant, shape.each, "fifo")
					if err != nil {
						results <- -1
						return
					}
					results <- deducted
				}()
			}

			totalDeducted := int64(0)
			for i := 0; i < shape.workers; i++ {
				d := <-results
				require.GreaterOrEqual(t, d, int64(0), "★ 单个 worker 的扣减量不得为负 ★")
				totalDeducted += d
			}

			assert.LessOrEqual(t, totalDeducted, shape.stock, "★ must never oversell ★")
			assert.Equal(t, shape.stock, totalDeducted,
				"★ scarce stock fully consumed by racing workers（★ 尾款不得被整段跳过 ★）★")

			total, err := m.GetTotalRemaining(ctx, tenant)
			require.NoError(t, err)
			assert.Equal(t, int64(0), total, "★ 库存必须被抢干净、不得剩尾款 ★")
		})
	}
}

// TestDBPackManager_StaleSnapshotTailIsDeducted 确定性复现那道缺陷（★ 真库 ★）：
// ① 读到快照（余额 10 万）★；★ ② **另一个 worker 抢走 9 万**（★ 真库上的并发
// 写 ★）⇒ 余额只剩 1 万 ★；★ ③ 拿着**过期快照**去扣 3 万 ⇒ ⇒ ★
//
// ★ 【★ 为什么这条是【★ 确定性的 ★】★★：★ 而上面那条形态矩阵（★ 并发跑 10 个
// worker ★）是【★ 概率性的 ★】——★ 因为「快照过期」这件事【★ 得真的发生在读快照
// 与扣减之间 ★】★ ⇒ ⇒ 旧实现在那条矩阵上【★ 时红时绿 ★】（★ 实测：★ 同一份
// 旧实现、★ 10×30000 那个形态跑一次红（90000≠100000）、★ 另一次绿 ★）★ ⇒ ⇒
// ★ **概率性的判据不能当「旧实现必错」的证据** ★ ⇒ ⇒ 所以这里用**显式制造快照
// 过期**（★ 第②步的并发写 ★）把它变成**每次必红** ★
//
// ★ 【★ 而【★ 为什么第②步必须把余额抢到【★ 低于本次要扣的额度 ★】★★】★★：
// ★ 守卫是 `remaining_amount >= $1` ⇒ ⇒ 若并发抢完后余额仍**大于等于**本次额度
// （★ 例：抢到还剩 9 万、★ 而本次只扣 3 万 ★）⇒ ⇒ UPDATE **不会失配**、★
// 第一次就扣成功 ⇒ ⇒ 那条路径根本走不到「失配重试」⇒ ⇒ **测不出本轮修的东西** ★
// ★ ⇒ ⇒ 必须把余额抢到**低于**本次额度（★ 1 万 < 3 万 ★）⇒ ⇒ 失配必然发生 ★
func TestDBPackManager_StaleSnapshotTailIsDeducted(t *testing.T) {
	pool := dbPackTestPool(t)
	ctx := context.Background()
	m := NewDBPackManager(pool)
	tenant := dbPackTestTenant()

	require.NoError(t, m.AddPack(ctx, &Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PriceCents: 10000, Currency: "CNY",
		PurchasedAt: time.Now(), Status: "active",
	}))

	// ① 读快照：余额 10 万
	snapshot, err := m.GetPacks(ctx, tenant)
	require.NoError(t, err)
	require.Len(t, snapshot, 1)
	require.Equal(t, int64(100000), snapshot[0].RemainingAmount)

	// ② 另一个 worker 抢走 9 万 ⇒ 余额只剩 1 万（★ 低于本次要扣的 3 万 ★）
	tag, err := pool.Exec(ctx,
		`UPDATE booster_packs SET remaining_amount = 10000 WHERE pack_id = $1`,
		snapshot[0].PackID)
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected(), "★ 并发写必须真的生效 ★")

	// ③ 拿过期快照扣 3 万 ⇒ 必须吃掉 1 万的尾款
	deducted, remaining, err := deductFromPacksCore(ctx, pool, snapshot, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(10000), deducted, "★ 过期快照下的尾款必须被吃掉（★ 旧实现这里扣成 0 ★）★")
	assert.Equal(t, int64(20000), remaining, "★ 扣不到的 2 万仍由调用方走 fallback ★")

	total, err := m.GetTotalRemaining(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(0), total, "★ 该包必须被扣空、不得剩尾款 ★")
}

// TestDBPackManager_GenuinelyEmptyPackYieldsZero 另一侧的确定性判据：
// 并发者把该包**彻底抢空**（余额 0）⇒ 扣减必须为 0（★ 而「扣不到就换下一包」
// 的原语义不受影响 ★）—— 这条保证本轮的修法**没有把「放弃该包」也一并改掉**。
func TestDBPackManager_GenuinelyEmptyPackYieldsZero(t *testing.T) {
	pool := dbPackTestPool(t)
	ctx := context.Background()
	m := NewDBPackManager(pool)
	tenant := dbPackTestTenant()

	require.NoError(t, m.AddPack(ctx, &Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PriceCents: 10000, Currency: "CNY",
		PurchasedAt: time.Now(), Status: "active",
	}))

	snapshot, err := m.GetPacks(ctx, tenant)
	require.NoError(t, err)
	require.Len(t, snapshot, 1)

	// 并发者彻底抢空该包（余额 0、★ 状态仍 active ★）
	tag, err := pool.Exec(ctx,
		`UPDATE booster_packs SET remaining_amount = 0 WHERE pack_id = $1`,
		snapshot[0].PackID)
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected())

	deducted, remaining, err := deductFromPacksCore(ctx, pool, snapshot, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(0), deducted, "★ 已被抢空的包扣不到任何额度 ★")
	assert.Equal(t, int64(30000), remaining)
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
