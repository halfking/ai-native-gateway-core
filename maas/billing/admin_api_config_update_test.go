package billing

// 计费配置写路径判据（2026-12-16 多级额度核实修复）。
//
// 钉住原先 3 处写路径断链的后端半边：
//  1. 只发 engine_config（缺 billing_mode/plan_id）时沿用既有配置，不再 400；
//  2. cache_priority / cache_ttl_seconds 缺省（0）补安全默认（5 / 300），
//     不再把 0 交给表 CHECK（priority 1..10 / ttl > 0）触发 23514；
//  3. PATCH 语义做 engine_config 顶层合并，PUT 整体替换；
//  4. 落库后必须 InvalidateCache（否则读面/数据面继续拿旧配置）。

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tokenPlanExisting() *BillingConfig {
	plan := int64(7)
	return &BillingConfig{
		TenantID:    "tenant_tp",
		BillingMode: ModeTokenPlan,
		PlanID:      &plan,
		EngineConfig: map[string]interface{}{
			"monthly_quota": float64(1000),
			"base_price":    float64(100),
			"overage_rate":  float64(0.5),
			"window_quotas": map[string]interface{}{
				"five_hour": map[string]interface{}{"limit_credits": float64(10), "overage_policy": "warn"},
			},
		},
		CacheHint: CacheHint{Priority: 7, TTL: 600 * time.Second},
	}
}

func TestResolveBillingConfigUpdate_DefaultsAndMerge(t *testing.T) {
	t.Run("缺 billing_mode 时沿用既有配置", func(t *testing.T) {
		existing := tokenPlanExisting()
		req := &UpdateBillingConfigRequest{
			TenantID:     "tenant_tp",
			EngineConfig: map[string]interface{}{"window_quotas": map[string]interface{}{"weekly": map[string]interface{}{"limit_credits": float64(20)}}},
			Partial:      true,
		}
		cfg, err := ResolveBillingConfigUpdate(existing, req)
		require.NoError(t, err)
		assert.Equal(t, ModeTokenPlan, cfg.BillingMode)
		require.NotNil(t, cfg.PlanID)
		assert.Equal(t, int64(7), *cfg.PlanID)
		// PATCH 合并：旧 engine_config 键保留、window_quotas 被新值覆盖
		assert.Equal(t, float64(1000), cfg.EngineConfig["monthly_quota"])
		var wq map[string]interface{}
		raw, _ := json.Marshal(cfg.EngineConfig["window_quotas"])
		require.NoError(t, json.Unmarshal(raw, &wq))
		_, hasWeekly := wq["weekly"]
		_, hasFive := wq["five_hour"]
		assert.True(t, hasWeekly)
		assert.False(t, hasFive, "PATCH 下 window_quotas 整体被请求值替换（顶层键合并），不应残留旧窗口")
		// 缓存策略沿用既有值
		assert.Equal(t, 7, cfg.CacheHint.Priority)
		assert.Equal(t, 600*time.Second, cfg.CacheHint.TTL)
	})

	t.Run("全新租户缺 cache_priority/ttl 补默认 5/300", func(t *testing.T) {
		req := &UpdateBillingConfigRequest{
			TenantID:     "new_tenant",
			BillingMode:  ModePayAsYouGo,
			EngineConfig: map[string]interface{}{},
		}
		cfg, err := ResolveBillingConfigUpdate(nil, req)
		require.NoError(t, err)
		assert.Equal(t, defaultBillingCachePriority, cfg.CacheHint.Priority)
		assert.Equal(t, defaultBillingCacheTTL*time.Second, cfg.CacheHint.TTL)
	})

	t.Run("全新租户缺 billing_mode 报错", func(t *testing.T) {
		_, err := ResolveBillingConfigUpdate(nil, &UpdateBillingConfigRequest{TenantID: "new_tenant"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "billing_mode is required")
	})

	t.Run("非法 cache_priority 拒绝", func(t *testing.T) {
		_, err := ResolveBillingConfigUpdate(nil, &UpdateBillingConfigRequest{
			TenantID: "t", BillingMode: ModePayAsYouGo, CachePriority: 11,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cache_priority")
	})

	t.Run("PUT 不合并 engine_config（整体替换）", func(t *testing.T) {
		existing := tokenPlanExisting()
		req := &UpdateBillingConfigRequest{
			TenantID:    "tenant_tp",
			BillingMode: ModeTokenPlan,
			PlanID:      existing.PlanID,
			EngineConfig: map[string]interface{}{
				"monthly_quota": float64(1000),
				"base_price":    float64(100),
				"overage_rate":  float64(0.5),
			},
		}
		cfg, err := ResolveBillingConfigUpdate(existing, req)
		require.NoError(t, err)
		_, ok := cfg.EngineConfig["window_quotas"]
		assert.False(t, ok, "PUT 语义下旧 engine_config 键不得残留")
	})
}

func TestUpdateBillingConfig_PersistsResolvedDefaultsAndInvalidatesCache(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	loader := NewMockConfigLoader()
	loader.SetConfig("tenant_tp", tokenPlanExisting())

	factory := NewBillingEngineFactory()
	factory.Register(&TokenPlanEngine{})

	api := NewAdminAPI(nil, loader, nil, nil, nil, factory)
	api.db = mock

	expectedPlanID := int64(7)
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO billing_configs (`)).
		WithArgs(
			"tenant_tp",
			ModeTokenPlan,
			&expectedPlanID,
			pgxmock.AnyArg(),
			7,   // 既有 cache_priority
			600, // 既有 cache_ttl_seconds
			false,
		).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))

	req := &UpdateBillingConfigRequest{
		TenantID: "tenant_tp",
		// 注意：不传 billing_mode / plan_id / cache_priority / cache_ttl
		EngineConfig: map[string]interface{}{
			"window_quotas": map[string]interface{}{
				"five_hour": map[string]interface{}{"limit_credits": float64(50), "overage_policy": "block"},
			},
		},
		Partial: true,
	}
	require.NoError(t, api.UpdateBillingConfig(context.Background(), req))
	require.NoError(t, mock.ExpectationsWereMet())

	// 写后必须失效缓存（MockConfigLoader 的 InvalidateCache 会删除条目）
	if _, still := loader.configs["tenant_tp"]; still {
		t.Fatal("UpdateBillingConfig 必须调用 configLoader.InvalidateCache")
	}
}

// 复审修复（中-3）：PreloadHint 改为 *bool，PATCH 缺省沿用、显式 false 可关闭。
func TestResolveBillingConfigUpdate_PreloadHintTriState(t *testing.T) {
	existing := tokenPlanExisting()
	existing.CacheHint.PreloadHint = true

	t.Run("PATCH 缺省沿用 true", func(t *testing.T) {
		cfg, err := ResolveBillingConfigUpdate(existing, &UpdateBillingConfigRequest{
			TenantID: "tenant_tp", Partial: true,
		})
		require.NoError(t, err)
		assert.True(t, cfg.CacheHint.PreloadHint)
	})

	t.Run("PATCH 显式 false 关闭", func(t *testing.T) {
		f := false
		cfg, err := ResolveBillingConfigUpdate(existing, &UpdateBillingConfigRequest{
			TenantID: "tenant_tp", Partial: true, PreloadHint: &f,
		})
		require.NoError(t, err)
		assert.False(t, cfg.CacheHint.PreloadHint)
	})

	t.Run("PATCH 显式 true 打开", func(t *testing.T) {
		existingFalse := tokenPlanExisting()
		existingFalse.CacheHint.PreloadHint = false
		tr := true
		cfg, err := ResolveBillingConfigUpdate(existingFalse, &UpdateBillingConfigRequest{
			TenantID: "tenant_tp", Partial: true, PreloadHint: &tr,
		})
		require.NoError(t, err)
		assert.True(t, cfg.CacheHint.PreloadHint)
	})
}

// 复审修复（中-2）：加载既有配置遇到真实 DB/缓存错误必须上抛，不得当成
// 「新建」拿默认值覆盖旧配置。
type failingConfigLoader struct{ err error }

func (f *failingConfigLoader) LoadByAPIKey(context.Context, string) (*BillingConfig, error) {
	return nil, f.err
}
func (f *failingConfigLoader) LoadByTenantID(context.Context, string) (*BillingConfig, error) {
	return nil, f.err
}
func (f *failingConfigLoader) LoadByUserID(context.Context, string) (*BillingConfig, error) {
	return nil, f.err
}
func (f *failingConfigLoader) PreloadHotConfigs(context.Context, int) error  { return nil }
func (f *failingConfigLoader) InvalidateCache(context.Context, string) error { return nil }

func TestUpdateBillingConfig_PropagatesLoadError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	factory := NewBillingEngineFactory()
	factory.Register(&TokenPlanEngine{})
	api := NewAdminAPI(nil, &failingConfigLoader{err: context.DeadlineExceeded}, nil, nil, nil, factory)
	api.db = mock

	err = api.UpdateBillingConfig(context.Background(), &UpdateBillingConfigRequest{
		TenantID:    "tenant_tp",
		BillingMode: ModeTokenPlan,
		Partial:     true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load existing billing config")
}
