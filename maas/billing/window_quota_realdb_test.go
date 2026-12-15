package billing

// 2026-12-15 额度管控核实轮：窗口配额【真 Redis 记账 → 真库读面 → 判定】闭环判据。
//
// ★ 为什么需要这道门（缺口形状）★：
//   - 既有窗口单测（maas/billing/window_quota_test.go、domains/streaming/billing_gate_test.go）
//     全部用 InMemory / 假实现 ⇒ Redis INCRBY 的键形、TTL、原子累加**从未在真 Redis 上验过**；
//   - 真库门（window_quota_lister_realdb_test.go）只钉**配置读面**（ListTenantWindowConfigs 的
//     过滤与跳过），**不钉记账**；
//   ⇒ 「完成侧记账真的落 Redis」与「读面读到的 used 与写面一致」两条**从未被任何门覆盖**。
//
// ★ 本门钉住四件事（★ 全部用生产装配函数、★ 不造替身 ★）★：
//   1. SetupStack(真 PG, 真 Redis) ⇒ stack.Windows 必须是真 Redis 实现
//      （nil ⇒ 生产同款降级：窗口闸恒不生效 + 记账静默 no-op）；
//   2. RecordWindowUsage ⇒ Redis 键 quota:{tenant}:w5:{HH} 真的出现、值**累加**、**TTL 已设**；
//   3. 管理面读面 GetWindowQuotaUsage（★ UI 窗口用量图读的就是它 ★）⇒
//      limit/used/remaining/utilization/policy 与 Redis 键**逐字一致**；
//   4. 判定闭环：读到的 used 喂进 EvaluateWindowVerdict ⇒ 越限 ⇒ Over=true 且
//      FirstBlockingWindow 非 nil（★ 数据面据此写 402 ★）。
//
// ★ 环境变量约定（★ 与仓内既有真库门同源 ★）★：
//   - LLM_GATEWAY_BILLING_TEST_DSN：一次性 PG（★ 库名须过 internal/testguard 的隔离守卫 ★）
//   - TEST_REDIS_URL：真 Redis（★ "host:port" 或 "redis://[:pass@]host:port[/db]" ★）
//   ★ 两个都缺 ⇒ SKIP（★ 而 SKIP 不是证据 ★）。
//
// ★ 破坏性范围 ★：本门只 INSERT/DELETE **自己那一个 tenant_id 前缀**的
// billing_configs 行、只写**自己那一个 tenant_id 前缀**的 Redis 键（★ cleanup 删除 ★）。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wqTestRedis 连接真 Redis；未配置或不可达 ⇒ SKIP（★ 不是失败：★ 环境陈述 ★）。
func wqTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("TEST_REDIS_URL"))
	if raw == "" {
		t.Skip("TEST_REDIS_URL not set; window quota real-Redis gate skipped")
	}
	opts := &redis.Options{Addr: raw}
	if strings.Contains(raw, "://") {
		parsed, err := redis.ParseURL(raw)
		if err != nil {
			t.Skipf("TEST_REDIS_URL unparsable (%v); gate skipped", err)
		}
		opts = parsed
	}
	rdb := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Skipf("TEST_REDIS_URL unreachable (%v); gate skipped", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// TestWindowQuotaRealDB_RecordReadJudge_ClosedLoop 真库 + 真 Redis 的窗口配额闭环。
func TestWindowQuotaRealDB_RecordReadJudge_ClosedLoop(t *testing.T) {
	pool := wqListerTestPool(t) // ★ 复用既有真库门的一次性 PG 装配（含隔离库守卫）★
	rdb := wqTestRedis(t)
	ctx := context.Background()
	tenant := "tenant_wqacct_" + tenantSuffix()

	// ── 生产装配形态（★ 与 cmd/gateway/main.go:3211-3237 同款 ★）──────────
	stack, err := SetupStack(pool, rdb, 100)
	require.NoError(t, err, "SetupStack（真 PG + 真 Redis）必须装配成功")
	require.NotNil(t, stack.Windows,
		"Redis 在场 ⇒ 窗口管理器必须是真 Redis 实现（nil ⇒ 生产同款降级：窗口闸恒不生效 + 记账静默 no-op）")

	// ── 配置行：token_plan + window_quotas（★ 对象形状 ★ 与生产读面同源 ★）──
	engine := map[string]any{
		"monthly_quota": 1000000,
		"base_price":    100000,
		"overage_rate":  0.015,
		"window_quotas": map[string]any{
			"five_hour": map[string]any{"limit_credits": 100, "overage_policy": "block"},
			"weekly":    map[string]any{"limit_credits": 1000, "overage_policy": "warn"},
		},
	}
	raw, err := json.Marshal(engine)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO billing_configs (tenant_id, user_id, billing_mode, engine_config)
		VALUES ($1, NULL, 'token_plan', $2)
		ON CONFLICT (tenant_id, (COALESCE(user_id, '')))
		DO UPDATE SET billing_mode = EXCLUDED.billing_mode,
		              engine_config = EXCLUDED.engine_config,
		              updated_at = NOW()
	`, tenant, raw)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM billing_configs WHERE tenant_id = $1`, tenant)
	})

	// ── ① 记账：完成侧 RecordWindowUsage（★ 生产同款调用点 ★）──────────────
	period := WindowPeriod(WindowFiveHour, time.Now())
	require.NoError(t, stack.Windows.RecordWindowUsage(ctx, tenant, WindowFiveHour, period, 60))
	require.NoError(t, stack.Windows.RecordWindowUsage(ctx, tenant, WindowFiveHour, period, 40))

	key := fmt.Sprintf("quota:%s:w5:%s", tenant, period.Start.UTC().Format("2006-01-02T15"))
	t.Cleanup(func() { _ = rdb.Del(context.Background(), key).Err() })

	got, err := rdb.Get(ctx, key).Int64()
	require.NoError(t, err, "Redis 窗口键必须真的被创建（键形 %s）", key)
	assert.Equal(t, int64(100), got, "两笔 60+40 必须原子累加成 100")

	ttl, err := rdb.TTL(ctx, key).Result()
	require.NoError(t, err)
	assert.Greater(t, ttl, time.Duration(0), "窗口键必须带 TTL（窗尾 + 7d）")

	// ── ② 管理面读面（★ UI 窗口用量图读的就是它 ★）────────────────────────
	api := NewAdminAPI(pool, stack.Loader, stack.Cache, stack.QuotaManager, stack.PackManager, stack.Factory)
	api.SetWindowQuotaManager(stack.Windows)

	usage, err := api.GetWindowQuotaUsage(ctx, tenant, string(WindowFiveHour))
	require.NoError(t, err)
	assert.Equal(t, int64(100), usage.Limit, "limit 必须来自 billing_configs")
	assert.Equal(t, int64(100), usage.Used, "used 必须与 Redis 键一致（不是估算、不是 0）")
	assert.Equal(t, int64(0), usage.Remaining)
	assert.InDelta(t, 100.0, usage.Utilization, 0.001)
	assert.Equal(t, WindowPolicyBlock, usage.OveragePolicy)

	// ── ③ 判定闭环：读到的 used 喂进判定体 ⇒ 越限 ⇒ 数据面会 402 ──────────
	cfg, err := stack.Loader.LoadByTenantID(ctx, tenant)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	wcfg, err := ParseWindowQuotas(cfg.EngineConfig)
	require.NoError(t, err)
	require.NotNil(t, wcfg)
	require.NotNil(t, wcfg.FiveHour)

	verdict := EvaluateWindowVerdict(WindowFiveHour, wcfg.FiveHour, usage.Used, 1, period)
	assert.True(t, verdict.Over, "used=100 + estimated=1 > limit=100 ⇒ 必须判超")
	blocker := FirstBlockingWindow([]WindowVerdict{verdict})
	require.NotNil(t, blocker, "policy=block ⇒ 阻断窗口必须非 nil（数据面据此写 402）")
	assert.Contains(t, blocker.Reason, "window five_hour quota exceeded")

	// 未越限时同一判定体必须放行（★ 临界不超 ★）
	under := EvaluateWindowVerdict(WindowFiveHour, wcfg.FiveHour, 90, 10, period)
	assert.False(t, under.Over, "used=90 + estimated=10 == limit=100 ⇒ 最后一单必须放行")
	assert.Nil(t, FirstBlockingWindow([]WindowVerdict{under}))

	// ── ④ 未配置租户 = 不限（★ 缺省安全：★ 不引入新的拦截面 ★）────────────
	usageNone, err := api.GetWindowQuotaUsage(ctx, tenant+"_none", string(WindowFiveHour))
	require.NoError(t, err)
	assert.Equal(t, int64(0), usageNone.Limit)
	assert.Equal(t, int64(-1), usageNone.Remaining, "limit=0 ⇒ remaining=-1 哨兵")
	assert.Equal(t, WindowPolicyBill, usageNone.OveragePolicy)
	assert.Equal(t, int64(0), usageNone.Used)
}
