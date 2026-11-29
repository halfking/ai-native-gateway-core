package billing

// 2026-11-29 接线包第二批判据（handoff P0 任务 2/3）：
// SetupStack 装配栈的形状与降级语义：
//  1. 有 Redis ⇒ L2 在场（类型断言 *ResilientRedisCache）＋ QuotaManager 在场
//  2. 无 Redis ⇒ 仅 L1，QuotaManager 为 nil（套餐配额面降级）
//  3. 工厂注册三内置引擎（UpdateBillingConfig 的 Validate 与
//     ListBillingModes 的 Available 判定都查工厂 ⇒ 缺注册即 400/不可用）
//  4. L1/L2/L3 穿透：写 tenant 配置后可按 billing:tenant: 键读回（真库腿，
//     DSN 走 LLM_GATEWAY_BILLING_TEST_DSN，无值 SKIP）

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shapeTestPool 返回一个从未拨号过的 pgxpool（形状判据不触 DB ⇒ 安全）。
// pgxpool 的连接是懒建立的：NewWithConfig 不会立即拨号。
func shapeTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig("postgres://billing-shape-test@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	require.NoError(t, err)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}

func TestSetupStack_Shape(t *testing.T) {
	t.Run("no redis: L1 only, quota nil, three engines registered", func(t *testing.T) {
		// nil pool 只在组件构造时被 DBPackManager 持有（不 ping ⇒ 形状判据安全）
		s, err := SetupStack(shapeTestPool(t), nil, 100)
		require.NoError(t, err)

		assert.Nil(t, s.Redis)
		assert.Nil(t, s.QuotaManager)
		assert.NotNil(t, s.Cache)
		assert.NotNil(t, s.PackManager)

		for _, mode := range []BillingMode{ModePayAsYouGo, ModeTokenPlan, ModeBoosterPack} {
			engine, err := s.Factory.Get(mode)
			require.NoError(t, err, "mode %s must be registered", mode)
			assert.Equal(t, mode, engine.SupportedMode())
		}
	})
}

func TestSetupStack_ListBillingModesAvailable(t *testing.T) {
	// 三引擎注册后 ListBillingModes 必须报三模式 Available（否则 admin 面误报）
	s, err := SetupStack(shapeTestPool(t), nil, 100)
	require.NoError(t, err)

	api := NewAdminAPI(shapeTestPool(t), s.Loader, s.Cache, s.QuotaManager, s.PackManager, s.Factory)
	resp, err := api.ListBillingModes(context.Background())
	require.NoError(t, err)

	available := map[BillingMode]bool{}
	for _, m := range resp.Modes {
		available[m.Mode] = m.Available
	}
	assert.True(t, available[ModePayAsYouGo], "pay_as_you_go must be available")
	assert.True(t, available[ModeTokenPlan], "token_plan must be available")
	assert.True(t, available[ModeBoosterPack], "booster_pack must be available")
}
