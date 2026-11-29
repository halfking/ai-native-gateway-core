package streaming

// 数据面 billing 引擎闸真库端到端判据（2026-11-29 P0 任务 3 接线包）。
//
// 链路 = main.go 装配形态的等价物在真库上重放：
//   SetupStack（真 loader/cache/DBPackManager，L2 缺席）→ BillingStackGate
//   → applyBillingEngineGate（预检）→ ObserveBillingConsumption（完成侧结算）。
//
// 钉住的四件事：
//   1. 租户有 booster_pack 配置行 ⇒ 预检预演（库存不动，A-2 契约）；
//   2. 完成侧 SettleConsumption 真实扣减（库存对账）；
//   3. 租户无配置行 ⇒ 预检/完成侧双双放行跳过（空表形态零行为变化）；
//   4. 增值包耗尽 + stop 模式 ⇒ 预检阻断（402 语义的数据面源头）。
//
// DSN 走 LLM_GATEWAY_BILLING_TEST_DSN（datasource_env.sh 已登记），
// 无值 SKIP——与 maas/billing 真库门同一约定。租户名带时间戳，即建即弃。

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/maas/billing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func billingGateTestStack(t *testing.T) (*billing.Stack, *pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv("LLM_GATEWAY_BILLING_TEST_DSN")
	if dsn == "" {
		t.Skip("LLM_GATEWAY_BILLING_TEST_DSN not set; billing data-plane realdb gate skipped")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	migration, err := os.ReadFile("../../maas/billing/migrations/001_create_billing_tables.sql")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), string(migration))
	require.NoError(t, err, "migration 001 must apply cleanly")

	stack, err := billing.SetupStack(pool, nil, 100)
	require.NoError(t, err, "SetupStack (L2-absent form) must assemble")

	tenant := fmt.Sprintf("tenant_bgp_%d", time.Now().UnixNano()%100000000)
	return stack, pool, tenant
}

// insertBoosterPackConfig 写一行 booster_pack 配置（指定 fallback 模式）。
func insertBoosterPackConfig(t *testing.T, pool *pgxpool.Pool, tenant, fallbackMode string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO billing_configs (tenant_id, billing_mode, engine_config)
		VALUES ($1, 'booster_pack', $2)
		ON CONFLICT (tenant_id, (COALESCE(user_id, '')))
		DO UPDATE SET billing_mode = EXCLUDED.billing_mode,
		              engine_config = EXCLUDED.engine_config,
		              updated_at = NOW()
	`, tenant, []byte(`{"deduction_strategy":"fifo","fallback_mode":"`+fallbackMode+`","fallback_rate":0.015}`))
	require.NoError(t, err)
}

// TestBillingGateRealDB_PreviewThenSettle_Lifecycle 真库全链路：
// 预检预演库存不动 → 完成侧真实扣减 → 库存对账。
func TestBillingGateRealDB_PreviewThenSettle_Lifecycle(t *testing.T) {
	stack, pool, tenant := billingGateTestStack(t)
	ctx := context.Background()

	// 充值 10 万。
	require.NoError(t, stack.PackManager.AddPack(ctx, &billing.Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100000,
		RemainingAmount: 100000, PriceCents: 10000, Currency: "CNY",
		PurchasedAt: time.Now(), Status: "active",
	}))
	insertBoosterPackConfig(t, pool, tenant, "pay_as_you_go")

	gate := &BillingStackGate{
		Loader:  stack.Loader,
		Factory: stack.Factory,
		Packs:   stack.PackManager,
		Quota:   stack.QuotaManager,
	}
	h := &ChatHandler{}
	h.SetBillingEngineGate(gate)

	// 预检 6 万：放行且库存不动（A-2 纯计算契约，真库实证）。
	v := h.applyBillingEngineGate(ctx, tenant, 60000)
	assert.False(t, v.Block)
	total, err := stack.PackManager.GetTotalRemaining(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(100000), total, "precheck preview must not deduct (realdb)")

	// 完成侧结算 6 万：真实扣减。
	h.ObserveBillingConsumption(ctx, tenant, 60000)
	total, err = stack.PackManager.GetTotalRemaining(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int64(40000), total, "completion settle must deduct (realdb)")
}

// TestBillingGateRealDB_NoConfigRow_FailsOpen：租户无配置行 ⇒ 预检放行、
// 完成侧跳过（空表形态 = 全部现网租户的当前形态）。
func TestBillingGateRealDB_NoConfigRow_FailsOpen(t *testing.T) {
	stack, _, tenant := billingGateTestStack(t)
	ctx := context.Background()

	gate := &BillingStackGate{Loader: stack.Loader, Factory: stack.Factory, Packs: stack.PackManager, Quota: stack.QuotaManager}
	h := &ChatHandler{}
	h.SetBillingEngineGate(gate)

	v := h.applyBillingEngineGate(ctx, tenant, 999999)
	assert.False(t, v.Block, "tenant without billing_configs row must pass")
	// 完成侧也不该有任何副作用（无配置行直接 return）。
	h.ObserveBillingConsumption(ctx, tenant, 999999)
}

// TestBillingGateRealDB_StopExhausted_Blocks：booster_pack + stop 模式 +
// 库存耗尽 ⇒ 预检阻断（数据面 402 的源头在真库上复现）。
func TestBillingGateRealDB_StopExhausted_Blocks(t *testing.T) {
	stack, pool, tenant := billingGateTestStack(t)
	ctx := context.Background()

	require.NoError(t, stack.PackManager.AddPack(ctx, &billing.Pack{
		TenantID: tenant, PackType: "token_pack", QuotaAmount: 100,
		RemainingAmount: 100, PriceCents: 100, Currency: "CNY",
		PurchasedAt: time.Now(), Status: "active",
	}))
	insertBoosterPackConfig(t, pool, tenant, "stop")

	gate := &BillingStackGate{Loader: stack.Loader, Factory: stack.Factory, Packs: stack.PackManager, Quota: stack.QuotaManager}
	h := &ChatHandler{}
	h.SetBillingEngineGate(gate)

	v := h.applyBillingEngineGate(ctx, tenant, 500)
	assert.True(t, v.Block, "stop-mode exhaustion must block (realdb)")
	assert.Contains(t, v.Reason, "insufficient pack balance")
}
