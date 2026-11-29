package billing

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dbPackTestPool 起/复用一次性 Postgres（LLM_GATEWAY_BILLING_TEST_DSN），
// 应用迁移 001 后供 DBPackManager 真库判据使用；无 DSN 时 SKIP
// （与仓内 realdb 门同一约定：本地默认跳过、CI/真库环境全绿）。
func dbPackTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("LLM_GATEWAY_BILLING_TEST_DSN")
	if dsn == "" {
		t.Skip("LLM_GATEWAY_BILLING_TEST_DSN not set; DBPackManager realdb gate skipped")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	// 应用迁移（幂等：IF NOT EXISTS / ON CONFLICT DO NOTHING）
	migration, err := os.ReadFile("migrations/001_create_billing_tables.sql")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), string(migration))
	require.NoError(t, err, "migration 001 must apply cleanly (A-1: expression unique index)")

	return pool
}

func dbPackTestTenant() string {
	return fmt.Sprintf("tenant_dbpack_%d", time.Now().UnixNano()%1000000)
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
