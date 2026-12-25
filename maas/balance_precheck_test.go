package maas

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPreCheckBalance_SufficientBalance 测试余额充足的情况
func TestPreCheckBalance_SufficientBalance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	// 设置：余额=5000，信用额度=1000，策略=warn
	tenantID := setupTestTenant(t, pool, 5000, 1000, "warn")

	// 执行：预估成本=100
	decision, err := svc.PreCheckBalance(ctx, tenantID, 100)

	// 验证
	require.NoError(t, err)
	assert.True(t, decision.Allow, "should allow request with sufficient balance")
	assert.Equal(t, "allow", decision.Policy)
	assert.Equal(t, int64(5000), decision.BalanceBefore)
	assert.Equal(t, int64(1000), decision.CreditLimit)
	assert.Equal(t, int64(100), decision.EstimatedCost)
	assert.Contains(t, decision.Reason, "sufficient balance")
}

// TestPreCheckBalance_InDebtWarnMode 测试余额不足但在信用额度内（warn模式）
func TestPreCheckBalance_InDebtWarnMode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	// 设置：余额=-200，信用额度=1000，策略=warn
	tenantID := setupTestTenant(t, pool, -200, 1000, "warn")

	// 执行：预估成本=100
	decision, err := svc.PreCheckBalance(ctx, tenantID, 100)

	// 验证
	require.NoError(t, err)
	assert.True(t, decision.Allow, "should allow request in warn mode within credit limit")
	assert.Equal(t, "warn", decision.Policy)
	assert.Equal(t, int64(-200), decision.BalanceBefore)
	assert.Equal(t, int64(800), decision.AvailableCredit) // -200 + 1000
	assert.Contains(t, decision.Reason, "using credit line")
}

// TestPreCheckBalance_InDebtBlockMode 测试余额不足（block模式）
func TestPreCheckBalance_InDebtBlockMode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	// 设置：余额=-200，信用额度=1000，策略=block
	tenantID := setupTestTenant(t, pool, -200, 1000, "block")

	// 执行：预估成本=100
	decision, err := svc.PreCheckBalance(ctx, tenantID, 100)

	// 验证
	require.NoError(t, err)
	assert.False(t, decision.Allow, "should block request in block mode when balance negative")
	assert.Equal(t, "block", decision.Policy)
	assert.Equal(t, int64(-200), decision.BalanceBefore)
	assert.Contains(t, decision.Reason, "policy=block")
}

// TestPreCheckBalance_OverCreditLimit 测试超过信用额度（强制阻断）
func TestPreCheckBalance_OverCreditLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	// 设置：余额=-1200，信用额度=1000，策略=warn
	tenantID := setupTestTenant(t, pool, -1200, 1000, "warn")

	// 执行：预估成本=100
	decision, err := svc.PreCheckBalance(ctx, tenantID, 100)

	// 验证
	require.NoError(t, err)
	assert.False(t, decision.Allow, "should block when over credit limit")
	assert.Equal(t, "block", decision.Policy)
	assert.Equal(t, int64(-200), decision.AvailableCredit) // -1200 + 1000
	assert.Contains(t, decision.Reason, "over credit limit")
}

func TestPreCheckBalance_NonexistentTenant(t *testing.T) {
	s := quotaTestService(t)
	decision, err := s.PreCheckBalance(context.Background(), "nonexistent-tenant-id", 100)
	require.NoError(t, err)
	require.False(t, decision.Allow)
	require.Equal(t, "block", decision.Policy)
	waitForQuotaLogs(t, s, 1)
}

func TestPreCheckBalance_DBFailureStillFailsOpen(t *testing.T) {
	s := quotaTestService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	decision, err := s.PreCheckBalance(ctx, "sample", 100)
	require.NoError(t, err)
	require.True(t, decision.Allow)
	require.Contains(t, decision.Reason, "fail-open")
}

func TestPreCheckBalance_MaaSDisabled(t *testing.T) {
	ctx := context.Background()
	svc := &Service{} // pool未设置，表示MaaS未启用

	decision, err := svc.PreCheckBalance(ctx, "any-tenant", 100)

	require.NoError(t, err)
	assert.True(t, decision.Allow)
	assert.Equal(t, "skipped", decision.Policy)
	assert.Contains(t, decision.Reason, "maas disabled")
}

// TestPreCheckBalance_EdgeCases 测试边界情况
func TestPreCheckBalance_EdgeCases(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	t.Run("zero balance exactly", func(t *testing.T) {
		tenantID := setupTestTenant(t, pool, 0, 1000, "warn")
		decision, err := svc.PreCheckBalance(ctx, tenantID, 100)
		require.NoError(t, err)
		assert.True(t, decision.Allow, "the configured credit line covers the estimate")
		assert.Equal(t, "warn", decision.Policy)
	})

	t.Run("exactly at credit limit", func(t *testing.T) {
		tenantID := setupTestTenant(t, pool, -1000, 1000, "warn")
		decision, err := svc.PreCheckBalance(ctx, tenantID, 0)
		require.NoError(t, err)
		assert.True(t, decision.Allow, "exactly at limit with zero cost should allow")
	})

	t.Run("one credit over limit", func(t *testing.T) {
		tenantID := setupTestTenant(t, pool, -1001, 1000, "warn")
		decision, err := svc.PreCheckBalance(ctx, tenantID, 1)
		require.NoError(t, err)
		assert.False(t, decision.Allow, "even one credit over should block")
	})

	t.Run("zero credit limit", func(t *testing.T) {
		tenantID := setupTestTenant(t, pool, -100, 0, "warn")
		decision, err := svc.PreCheckBalance(ctx, tenantID, 10)
		require.NoError(t, err)
		assert.False(t, decision.Allow, "negative balance with zero limit should block")
	})

	t.Run("very large cost estimate", func(t *testing.T) {
		tenantID := setupTestTenant(t, pool, 1000000, 1000, "warn")
		decision, err := svc.PreCheckBalance(ctx, tenantID, 10000000)
		require.NoError(t, err)
		assert.False(t, decision.Allow, "cost larger than balance should block")
	})
}

// TestUpdateTenantCreditPolicy 测试策略更新
func TestUpdateTenantCreditPolicy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	tenantID := setupTestTenant(t, pool, 1000, 1000, "warn")

	// 更新策略为block
	err := svc.UpdateTenantCreditPolicy(ctx, tenantID, "block")
	require.NoError(t, err)

	// 验证更新成功
	_, _, policy, err := svc.GetTenantCreditInfo(ctx, tenantID)
	require.NoError(t, err)
	assert.Equal(t, "block", policy)

	// 测试无效策略
	err = svc.UpdateTenantCreditPolicy(ctx, tenantID, "invalid")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid policy")
}

// TestUpdateTenantCreditLimit 测试信用额度更新
func TestUpdateTenantCreditLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	tenantID := setupTestTenant(t, pool, 1000, 1000, "warn")

	// 更新额度为2000
	err := svc.UpdateTenantCreditLimit(ctx, tenantID, 2000)
	require.NoError(t, err)

	// 验证更新成功
	_, limit, _, err := svc.GetTenantCreditInfo(ctx, tenantID)
	require.NoError(t, err)
	assert.Equal(t, int64(2000), limit)

	// 测试负数额度
	err = svc.UpdateTenantCreditLimit(ctx, tenantID, -100)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid credit limit")
}

// TestBillingPrecheckLog 测试预检日志记录
func TestBillingPrecheckLog(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	tenantID := setupTestTenant(t, pool, 5000, 1000, "warn")

	// 执行预检
	_, err := svc.PreCheckBalance(ctx, tenantID, 100)
	require.NoError(t, err)

	// 等待异步日志写入（goroutine）
	time.Sleep(100 * time.Millisecond)

	// 验证日志已写入
	var count int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM billing_precheck_log
		WHERE tenant_id = $1
	`, tenantID).Scan(&count)
	require.NoError(t, err)
	assert.Greater(t, count, 0, "precheck log should be recorded")

	// 验证日志内容
	var decision, policy, reason string
	var balance, limit, cost int64
	err = pool.QueryRow(ctx, `
		SELECT decision, policy, reason, 
		       balance_before_credits, credit_limit_credits, estimated_cost_credits
		FROM billing_precheck_log
		WHERE tenant_id = $1
		ORDER BY created_at DESC
		LIMIT 1
	`, tenantID).Scan(&decision, &policy, &reason, &balance, &limit, &cost)
	require.NoError(t, err)
	assert.Equal(t, "allow", decision)
	assert.Equal(t, "allow", policy)
	assert.Equal(t, int64(5000), balance)
	assert.Equal(t, int64(1000), limit)
	assert.Equal(t, int64(100), cost)
}

// ─────────────────────────────────────────────────────────
// Test Helpers
// ─────────────────────────────────────────────────────────

// setupTestDB 初始化测试数据库连接
func setupTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	// 使用环境变量或默认测试数据库
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set, skipping database tests")
	}

	pool, err := pgxpool.New(context.Background(), dbURL)
	require.NoError(t, err)

	t.Cleanup(func() {
		pool.Close()
	})

	return pool
}

// setupTestTenant 创建测试租户并设置余额、信用额度、策略
func setupTestTenant(t *testing.T, pool *pgxpool.Pool, balance, creditLimit int64, policy string) string {
	t.Helper()

	ctx := context.Background()
	tenantID := fmt.Sprintf("test-tenant-%d", time.Now().UnixNano())

	// 插入租户钱包记录
	_, err := pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets 
		(tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, $3, $4)
	`, tenantID, balance, creditLimit, policy)
	require.NoError(t, err)

	t.Cleanup(func() {
		// 清理测试数据
		_, _ = pool.Exec(context.Background(), `
			DELETE FROM billing_precheck_log WHERE tenant_id = $1
		`, tenantID)
		_, _ = pool.Exec(context.Background(), `
			DELETE FROM tenant_credit_wallets WHERE tenant_id = $1
		`, tenantID)
	})

	return tenantID
}

// TestPreCheckBalance_NullCreditLimitUnlimited 复审修复（高-3）：
// tenant_credit_wallets.credit_limit_credits 可空（NULL = 不限额）；预检必须
// 正常读出不限额并放行（原实现扫进 int64 会在 NULL 时 Scan 失败 ⇒ fail-open
// 且丢审计日志）。
func TestPreCheckBalance_NullCreditLimitUnlimited(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	ctx := context.Background()
	pool := setupTestDB(t)
	svc := &Service{pool: pool}

	tenantID := fmt.Sprintf("test-tenant-null-%d", time.Now().UnixNano())
	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name) VALUES ($1, $1)`, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets
		(tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, -500, NULL, 'warn')
	`, tenantID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM billing_precheck_log WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenant_credit_wallets WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenants WHERE code = $1`, tenantID)
	})

	decision, err := svc.PreCheckBalance(ctx, tenantID, 100)
	require.NoError(t, err)
	assert.True(t, decision.CreditLimitUnlimited)
	assert.Equal(t, int64(math.MaxInt64), decision.CreditLimit)
	assert.Equal(t, int64(math.MaxInt64), decision.AvailableCredit)
	assert.True(t, decision.Allow, "不限额 + warn 策略下负余额应放行")
	assert.NotContains(t, decision.Reason, "fail-open")
	assert.Contains(t, decision.Reason, "using credit line")

	// 异步日志：不限额写哨兵 -1（列 NOT NULL）
	time.Sleep(150 * time.Millisecond)
	var loggedLimit int64
	err = pool.QueryRow(ctx, `
		SELECT credit_limit_credits FROM billing_precheck_log
		WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT 1
	`, tenantID).Scan(&loggedLimit)
	require.NoError(t, err)
	assert.Equal(t, int64(-1), loggedLimit)
}

func TestPreCheckMissingTenantWalletAndSubscription(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, "DELETE FROM tenant_credit_wallets; DELETE FROM user_credit_wallets; DELETE FROM org_credit_wallets")
	require.NoError(t, err)
	require.ErrorAs(t, s.PreCheckCredits(ctx, "sample"), new(*InsufficientCreditsError))
	for _, owner := range []string{"", "ada"} {
		d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", owner, "not-funded", 0)
		require.NoError(t, err)
		require.NotNil(t, d)
		require.False(t, d.Allow)
		require.Equal(t, "block", d.Policy)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO tenant_subscriptions(tenant_id,status,period_start,quota_remaining,period_end) VALUES ('sample','active',now(),2,now()+interval '1 day')`)
	require.NoError(t, err)
	require.NoError(t, s.PreCheckCredits(ctx, "sample"))
	d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "funded", 2)
	require.NoError(t, err)
	require.Nil(t, d)
	var wallets int
	require.NoError(t, s.pool.QueryRow(ctx, "SELECT count(*) FROM tenant_credit_wallets").Scan(&wallets))
	require.Zero(t, wallets)
	waitForQuotaLogs(t, s, 3)
}
