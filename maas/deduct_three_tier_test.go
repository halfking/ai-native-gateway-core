package maas

// 三级钱包扣费单元测试（2026-12-02）
//
// 测试范围：
//   1. 默认组织场景
//   2. 三级都存在的正常扣费
//   3. 用户钱包缺失的降级
//   4. 幂等性验证
//   5. 事务原子性（回滚）
//   6. 并发安全（同用户）
//   7. 并发安全（同组织）
//   8. 锁顺序正确性（防死锁）

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestThreeTierDB 初始化测试数据库（需要 TEST_DATABASE_URL）
func setupTestThreeTierDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set, skipping database test")
	}

	pool, err := pgxpool.New(context.Background(), dbURL)
	require.NoError(t, err, "connect to test database")

	t.Cleanup(func() {
		pool.Close()
	})

	// 2026-12-05（L337 审计轮）：本测试的夹具**只建不删**（test-tenant-* 租户、组织、
	// 用户、三级钱包、credit_ledger 行），而事实源统一下发的 TEST_DATABASE_URL 可以
	// 指向产品库 ⇒ 必须与同包先例一致地拒绝非 `_test` 库，否则一次运行就把目标库
	// 污染成 211 的形态（2026-12-04 实录：106 租户 / 95 组织 / 101 用户 / 761 ledger
	// 行，清理至今待 owner 拍板；154/245 共用生产库当时幸免只因没在上面跑）。
	// 先例：TestChargeRequest_IdempotentConcurrentReplay_RealDB、commerce_audit_realdb_test。
	// 用 Fatal 而非 Skip：指错库是环境错误，静默跳过会让「跑过」被读成「绿过」。
	var database string
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT current_database()`).Scan(&database),
		"current_database")
	if !strings.HasSuffix(database, "_test") {
		t.Fatalf("refusing to write fixtures in %q; dedicated *_test database required (TEST_DATABASE_URL)", database)
	}

	return pool
}

// setupThreeTierWallets 创建租户、组织、用户和钱包
//
// 返回值：
//   - tenantID: 租户ID
//   - orgID: 组织ID
//   - userID: 用户ID
//   - ownerUser: 用户名
func setupThreeTierWallets(
	t *testing.T,
	pool *pgxpool.Pool,
	tenantBalance, orgBalance, userBalance int64,
) (tenantID string, orgID, userID int, ownerUser string) {
	t.Helper()
	ctx := context.Background()

	// 1. 创建租户
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID = fmt.Sprintf("test-tenant-%s", suffix)

	_, err := pool.Exec(ctx, `
		INSERT INTO tenants (code, name, status)
		VALUES ($1::VARCHAR, $1::VARCHAR || '_name', 'active')
		ON CONFLICT (code) DO NOTHING
	`, tenantID)
	require.NoError(t, err, "create tenant")

	// 2. 创建租户钱包
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, granted_balance, purchased_balance)
		VALUES ($1, $2, 0, $2)
		ON CONFLICT (tenant_id) DO UPDATE
		SET purchased_balance = EXCLUDED.purchased_balance
	`, tenantID, tenantBalance)
	require.NoError(t, err, "create tenant wallet")

	// 3. 创建组织（非默认组织，用于测试）
	err = pool.QueryRow(ctx, `
		INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
		VALUES ($1, $2::VARCHAR, $2::VARCHAR || '_name', false, true)
		RETURNING id
	`, tenantID, fmt.Sprintf("org-%s", suffix)).Scan(&orgID)
	require.NoError(t, err, "create organization")

	// 4. 创建组织钱包
	_, err = pool.Exec(ctx, `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy)
		VALUES ($1, $2, $3, 'warn')
	`, orgID, tenantID, orgBalance)
	require.NoError(t, err, "create org wallet")

	// 5. 创建用户
	ownerUser = fmt.Sprintf("user-%s", suffix)
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, org_id, password_hash)
		VALUES ($1, $2, $3, 'test-password-hash')
		RETURNING id
	`, tenantID, ownerUser, orgID).Scan(&userID)
	require.NoError(t, err, "create user")

	// 6. 创建用户钱包
	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_policy)
		VALUES ($1, $2, $3, 'warn')
	`, userID, tenantID, userBalance)
	require.NoError(t, err, "create user wallet")

	return tenantID, orgID, userID, ownerUser
}

// getWalletBalance 获取钱包余额
func getWalletBalance(t *testing.T, pool *pgxpool.Pool, level string, id interface{}) int64 {
	t.Helper()
	ctx := context.Background()

	var balance int64
	var query string

	switch level {
	case "tenant":
		query = "SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id = $1"
	case "org":
		query = "SELECT balance_credits FROM org_credit_wallets WHERE org_id = $1"
	case "user":
		query = "SELECT balance_credits FROM user_credit_wallets WHERE user_id = $1"
	default:
		t.Fatalf("unknown level: %s", level)
	}

	err := pool.QueryRow(ctx, query, id).Scan(&balance)
	require.NoError(t, err, "get %s wallet balance", level)

	return balance
}

// countLedgerEntries 统计 ledger 记录数
func countLedgerEntries(t *testing.T, pool *pgxpool.Pool, requestID string) int {
	t.Helper()
	ctx := context.Background()

	var count int
	err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM credit_ledger_with_current_month WHERE ref_id = $1
	`, requestID).Scan(&count)
	require.NoError(t, err, "count ledger entries")

	return count
}

// getLedgerPools 获取 ledger 记录的 pool 列表
func getLedgerPools(t *testing.T, pool *pgxpool.Pool, requestID string) []string {
	t.Helper()
	ctx := context.Background()

	rows, err := pool.Query(ctx, `
		SELECT DISTINCT pool FROM credit_ledger_with_current_month WHERE ref_id = $1 ORDER BY pool
	`, requestID)
	require.NoError(t, err, "query ledger pools")
	defer rows.Close()

	var pools []string
	for rows.Next() {
		var pool sql.NullString
		require.NoError(t, rows.Scan(&pool), "scan pool")
		if pool.Valid {
			pools = append(pools, pool.String)
		}
	}

	return pools
}

// ═════════════════════════════════════════════════════════════
// Test 1: 默认组织场景
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_WithDefaultOrg(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	// 创建租户和默认组织
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("test-tenant-default-%s", suffix)

	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name) VALUES ($1::VARCHAR, $1::VARCHAR)`, tenantID)
	require.NoError(t, err)

	// 创建默认组织
	var defaultOrgID int
	err = pool.QueryRow(ctx, `
		INSERT INTO organizations (tenant_id, code, name, is_default)
		VALUES ($1, 'default', $1::VARCHAR || '_default_org', true)
		RETURNING id
	`, tenantID).Scan(&defaultOrgID)
	require.NoError(t, err)

	// 创建默认组织钱包
	_, err = pool.Exec(ctx, `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy)
		VALUES ($1, $2, 10000, 'warn')
	`, defaultOrgID, tenantID)
	require.NoError(t, err)

	// 创建用户（org_id = NULL，应自动使用默认组织）
	ownerUser := fmt.Sprintf("user-default-%s", suffix)
	var userID int
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, org_id, password_hash)
		VALUES ($1, $2, NULL, 'test-password-hash')
		RETURNING id
	`, tenantID, ownerUser).Scan(&userID)
	require.NoError(t, err)

	// 创建用户钱包
	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits)
		VALUES ($1, $2, 5000)
	`, userID, tenantID)
	require.NoError(t, err)

	// 创建租户钱包
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, purchased_balance)
		VALUES ($1, 20000, 20000)
	`, tenantID)
	require.NoError(t, err)

	// 执行扣费
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)

	resolvedUserID, resolvedOrgID, err := svc.resolveUserOrgWithDefault(ctx, tx, tenantID, ownerUser)
	require.NoError(t, err, "resolve user org with default")
	assert.Equal(t, userID, resolvedUserID, "user ID should match")
	assert.Equal(t, defaultOrgID, resolvedOrgID, "should use default org")

	// 扣费
	requestID := "test-req-default-001"
	credits := int64(100)

	deducted, err := svc.deductThreeTier(ctx, tx, tenantID, resolvedOrgID, resolvedUserID,
		ownerUser, requestID, credits, nil, nil)
	require.NoError(t, err, "deduct three tier")
	assert.Equal(t, credits, deducted)

	tx.Commit(ctx)

	// 验证默认组织钱包被扣减
	defaultOrgBalance := getWalletBalance(t, pool, "org", defaultOrgID)
	assert.Equal(t, int64(9900), defaultOrgBalance, "default org wallet deducted")

	// 验证用户钱包被扣减
	userBalance := getWalletBalance(t, pool, "user", userID)
	assert.Equal(t, int64(4900), userBalance, "user wallet deducted")
}

// ═════════════════════════════════════════════════════════════
// Test 2: 三级都存在的正常扣费
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_AllLevelsSuccess(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 10000, 5000, 1000)

	// 执行扣费（使用公共接口，使用唯一的 requestID 避免重复运行干扰）
	requestID := fmt.Sprintf("test-req-all-%d", time.Now().UnixNano())
	credits := int64(100)

	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, credits, nil)
	require.NoError(t, err)
	assert.Equal(t, credits, deducted)

	// 验证三级余额都减少了
	tenantBalance := getWalletBalance(t, pool, "tenant", tenantID)
	orgBalance := getWalletBalance(t, pool, "org", orgID)
	userBalance := getWalletBalance(t, pool, "user", userID)

	assert.Equal(t, int64(9900), tenantBalance, "tenant balance decreased")
	assert.Equal(t, int64(4900), orgBalance, "org balance decreased")
	assert.Equal(t, int64(900), userBalance, "user balance decreased")

	// 验证 ledger 有3条记录
	count := countLedgerEntries(t, pool, requestID)
	assert.Equal(t, 3, count, "should have 3 ledger entries")

	// 验证每条 ledger 的 pool 正确（租户层 pool 为 NULL，不会被收集）
	pools := getLedgerPools(t, pool, requestID)
	assert.Contains(t, pools, "org_wallet", "should have org_wallet entry")
	assert.Contains(t, pools, "user_wallet", "should have user_wallet entry")
	assert.Contains(t, pools, string(PoolPurchased), "should have tenant purchase entry")
}

// ═════════════════════════════════════════════════════════════
// Test 3: 用户钱包缺失时降级
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_UserWalletMissing(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 10000, 5000, 1000)

	// 删除用户钱包（模拟新用户未初始化钱包）
	_, err := pool.Exec(ctx, "DELETE FROM user_credit_wallets WHERE user_id = $1", userID)
	require.NoError(t, err)

	// 执行扣费（应该优雅降级，使用公共接口，使用唯一的 requestID）
	requestID := fmt.Sprintf("test-req-nowallet-%d", time.Now().UnixNano())
	credits := int64(100)

	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, credits, nil)
	require.NoError(t, err, "should succeed even without user wallet")
	assert.Equal(t, credits, deducted)

	// 验证租户和组织钱包被扣减
	tenantBalance := getWalletBalance(t, pool, "tenant", tenantID)
	orgBalance := getWalletBalance(t, pool, "org", orgID)

	assert.Equal(t, int64(9900), tenantBalance, "tenant balance decreased")
	assert.Equal(t, int64(4900), orgBalance, "org balance decreased")

	// 验证只有2条 ledger 记录（tenant + org）
	count := countLedgerEntries(t, pool, requestID)
	assert.Equal(t, 2, count, "should have 2 ledger entries (no user wallet)")

	pools := getLedgerPools(t, pool, requestID)
	assert.Contains(t, pools, "org_wallet")
	assert.Contains(t, pools, string(PoolPurchased), "should have tenant purchase entry")
	assert.NotContains(t, pools, "user_wallet", "user wallet missing, no entry")
}

// ═════════════════════════════════════════════════════════════
// Test 4: 幂等性验证
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_Idempotency(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 10000, 5000, 1000)

	requestID := fmt.Sprintf("test-req-idempotent-%d", time.Now().UnixNano())
	credits := int64(200)

	// 第一次扣费（使用公共接口，包含幂等性检查）
	deducted1, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, credits, nil)
	require.NoError(t, err)
	assert.Equal(t, credits, deducted1)

	// 记录第一次扣费后的余额
	tenantBal1 := getWalletBalance(t, pool, "tenant", tenantID)
	orgBal1 := getWalletBalance(t, pool, "org", orgID)
	userBal1 := getWalletBalance(t, pool, "user", userID)

	assert.Equal(t, int64(9800), tenantBal1, "tenant wallet deducted by credits")
	assert.Equal(t, int64(4800), orgBal1, "org wallet deducted by credits")
	assert.Equal(t, int64(800), userBal1, "user wallet deducted by credits")

	// 第二次扣费（相同 requestID，应该被幂等性检查拦截）
	deducted2, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, credits, nil)
	require.NoError(t, err)
	assert.Equal(t, credits, deducted2, "should return same amount for idempotent request")

	// 验证余额没有再次减少
	tenantBal2 := getWalletBalance(t, pool, "tenant", tenantID)
	orgBal2 := getWalletBalance(t, pool, "org", orgID)
	userBal2 := getWalletBalance(t, pool, "user", userID)

	assert.Equal(t, tenantBal1, tenantBal2, "tenant balance should not change on idempotent request")
	assert.Equal(t, orgBal1, orgBal2, "org balance should not change on idempotent request")
	assert.Equal(t, userBal1, userBal2, "user balance should not change on idempotent request")

	// 验证 ledger 记录数没有增加（仍然是 3 条：租户+组织+用户）
	count := countLedgerEntries(t, pool, requestID)
	assert.Equal(t, 3, count, "should still have only 3 ledger entries after idempotent request")
}

func TestDeductThreeTier_SplitPoolsAndReplay(t *testing.T) {
	pool := setupTestThreeTierDB(t)
	ctx := t.Context()
	tenant, orgID, userID, owner := setupThreeTierWallets(t, pool, 2, 18, 12)
	svc := NewService(pool)
	requestID := tenant + "-split"

	_, err := pool.Exec(ctx, `UPDATE tenant_credit_wallets
		SET granted_balance = 3, balance_credits = 5 WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
	var planID int
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO subscription_plans
		(code, tier, name, price_cents, monthly_credits)
		VALUES ($1, 'basic', $1, 0, 2) RETURNING id`, tenant).Scan(&planID))
	_, err = pool.Exec(ctx, `INSERT INTO tenant_subscriptions
		(tenant_id, plan_id, period_start, period_end, quota_remaining)
		VALUES ($1, $2, now()-interval '1 hour', now()+interval '1 hour', 2)`, tenant, planID)
	require.NoError(t, err)

	const credits = int64(9)
	detail := []byte(`{"rate_multiplier":1}`)
	charged, err := svc.DeductCreditsThreeTier(ctx, tenant, owner, requestID, credits, detail)
	require.NoError(t, err)
	require.Equal(t, credits, charged)
	for _, deduct := range []func(context.Context, string, string, string, int64, []byte) (int64, error){
		svc.DeductCreditsThreeTier, svc.DeductCreditsWithDetail,
	} {
		charged, err = deduct(ctx, tenant, owner, requestID, credits+1, detail)
		require.NoError(t, err)
		require.Equal(t, credits, charged)
	}
	charged, err = svc.ChargeRequestMultimodal(ctx, tenant, requestID, "", TokenUsage{PromptTokens: 100000})
	require.NoError(t, err)
	require.Equal(t, credits, charged)

	type posting struct {
		pool          string
		amount, after int64
		note          string
	}
	rows, err := pool.Query(ctx, `SELECT pool, amount, balance_after, note, owner_user, detail
		FROM credit_ledger_hot WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
		  AND entry_type = 'consume' ORDER BY id`, tenant, requestID)
	require.NoError(t, err)
	defer rows.Close()
	var postings []posting
	for rows.Next() {
		var row posting
		var postedOwner string
		var postedDetail []byte
		require.NoError(t, rows.Scan(&row.pool, &row.amount, &row.after, &row.note, &postedOwner, &postedDetail))
		assert.Equal(t, owner, postedOwner)
		if row.pool != "org_wallet" && row.pool != "user_wallet" {
			assert.JSONEq(t, string(detail), string(postedDetail))
		}
		postings = append(postings, row)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []posting{
		{string(PoolSubscription), -2, 5, ""},
		{string(PoolGranted), -3, 2, ""},
		{string(PoolPurchased), -4, -2, ""},
		{"org_wallet", -9, 9, fmt.Sprintf("org_id:%d", orgID)},
		{"user_wallet", -9, 3, fmt.Sprintf("user_id:%d", userID)},
	}, postings)
	assert.Equal(t, int64(-2), getWalletBalance(t, pool, "tenant", tenant))
	assert.Equal(t, int64(9), getWalletBalance(t, pool, "org", orgID))
	assert.Equal(t, int64(3), getWalletBalance(t, pool, "user", userID))
	var quota, bucketCredits, bucketRequests int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT quota_remaining FROM tenant_subscriptions WHERE tenant_id = $1`, tenant).Scan(&quota))
	require.NoError(t, pool.QueryRow(ctx, `SELECT SUM(credits), SUM(request_count)
		FROM maas_credit_consumption_buckets WHERE tenant_id = $1`, tenant).Scan(&bucketCredits, &bucketRequests))
	assert.Zero(t, quota)
	assert.Equal(t, credits, bucketCredits)
	assert.Equal(t, int64(1), bucketRequests)
}

// ═════════════════════════════════════════════════════════════
// Test 5: 事务原子性（模拟失败回滚）
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_AtomicRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 10000, 5000, 1000)

	// 记录初始余额
	tenantBal0 := getWalletBalance(t, pool, "tenant", tenantID)
	orgBal0 := getWalletBalance(t, pool, "org", orgID)
	userBal0 := getWalletBalance(t, pool, "user", userID)

	// 执行扣费但不提交（模拟失败）
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)

	requestID := "test-req-rollback-001"
	credits := int64(100)

	_, err = svc.deductThreeTier(ctx, tx, tenantID, orgID, userID,
		ownerUser, requestID, credits, nil, nil)
	require.NoError(t, err)

	// 回滚事务
	tx.Rollback(ctx)

	// 验证三级余额都没有变化
	tenantBal1 := getWalletBalance(t, pool, "tenant", tenantID)
	orgBal1 := getWalletBalance(t, pool, "org", orgID)
	userBal1 := getWalletBalance(t, pool, "user", userID)

	assert.Equal(t, tenantBal0, tenantBal1, "tenant balance rolled back")
	assert.Equal(t, orgBal0, orgBal1, "org balance rolled back")
	assert.Equal(t, userBal0, userBal1, "user balance rolled back")

	// 验证 ledger 没有记录
	count := countLedgerEntries(t, pool, requestID)
	assert.Equal(t, 0, count, "no ledger entries on rollback")
}

// ═════════════════════════════════════════════════════════════
// Test 6: 并发安全（同用户）
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_ConcurrentSameUser(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 100000, 50000, 10000)

	concurrency := 10
	creditsPerReq := int64(100)
	var wg sync.WaitGroup
	errors := make(chan error, concurrency)

	// 启动10个并发扣费（使用公共接口）
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()

			requestID := fmt.Sprintf("concurrent-user-req-%d", index)
			_, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, creditsPerReq, nil)

			if err != nil {
				errors <- err
				return
			}
		}(i)
	}

	wg.Wait()
	close(errors)

	// 检查错误
	for err := range errors {
		assert.NoError(t, err, "concurrent deduction should succeed")
	}

	// 验证用户余额正确
	userBalance := getWalletBalance(t, pool, "user", userID)
	expectedBalance := int64(10000) - (int64(concurrency) * creditsPerReq)
	assert.Equal(t, expectedBalance, userBalance, "user balance should reflect all concurrent deductions")

	// ★ ★★ **★ 而【组织层也要一起验】★★（★ 原来 `orgID` 只声明没用 ⇒ ★ ⇒ `go vet` 报
	//   ★ 「declared and not used」⇒ ★ ⇒ **整个 maas 包的测试编译不过** ★）
	//   ★ 语义：★ **并发扣费不许丢更新** ⇒ ★ ⇒ 组织层余额必须【恰好】少 10×100（★ 不是"少了一些" ★）★★
	//   ★ ⇒ ★ ⇒ 这条断言正是【并发安全】的真正证据（★ 少扣/多扣/丢更新都会红 ★）★★
	orgBalance := getWalletBalance(t, pool, "org", orgID)
	expectedOrgBalance := int64(50000) - (int64(concurrency) * creditsPerReq)
	assert.Equal(t, expectedOrgBalance, orgBalance,
		"org balance must reflect ALL concurrent deductions (★ 不许丢更新 ★)")
}

// ═════════════════════════════════════════════════════════════
// Test 7: 并发安全（同组织）
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_ConcurrentSameOrg(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	// 创建同一组织下的两个用户
	tenantID, orgID, user1ID, owner1 := setupThreeTierWallets(t, pool, 100000, 50000, 10000)

	// 创建第二个用户（同组织）
	owner2 := fmt.Sprintf("%s-user2", owner1)
	var user2ID int
	err := pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, org_id, password_hash)
		VALUES ($1, $2, $3, 'test-password-hash')
		RETURNING id
	`, tenantID, owner2, orgID).Scan(&user2ID)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits)
		VALUES ($1, $2, 10000)
	`, user2ID, tenantID)
	require.NoError(t, err)

	concurrency := 5
	creditsPerReq := int64(100)
	var wg sync.WaitGroup
	errors := make(chan error, concurrency*2)

	// 用户1并发扣费（使用公共接口）
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()

			requestID := fmt.Sprintf("user1-req-%d", index)
			_, err := svc.DeductCreditsThreeTier(ctx, tenantID, owner1, requestID, creditsPerReq, nil)
			if err != nil {
				errors <- err
			}
		}(i)
	}

	// 用户2并发扣费（使用公共接口）
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()

			requestID := fmt.Sprintf("user2-req-%d", index)
			_, err := svc.DeductCreditsThreeTier(ctx, tenantID, owner2, requestID, creditsPerReq, nil)
			if err != nil {
				errors <- err
			}
		}(i)
	}

	wg.Wait()
	close(errors)

	for err := range errors {
		assert.NoError(t, err)
	}

	// 验证组织余额正确（两个用户共享）
	orgBalance := getWalletBalance(t, pool, "org", orgID)
	expectedOrgBalance := int64(50000) - (int64(concurrency) * 2 * creditsPerReq)
	assert.Equal(t, expectedOrgBalance, orgBalance, "org balance should reflect both users' deductions")

	// ★ ★★ **★ 而【两个用户各自的用户层也要验】★★（★ 原来 `user1ID` 只声明没用 ⇒ ★ ⇒
	//   ★ `go vet` 报「declared and not used」⇒ ★ ⇒ **整个 maas 包的测试编译不过** ★）
	//   ★ 语义：★ **组织层共享、★ 用户层各算各的** ⇒ ★ ⇒ 用户1 只被自己那 5 笔扣、
	//   ★ ⇒ 用户2 也只被自己那 5 笔扣 ⇒ ★ ⇒ **两边都应当是 10000 − 5×100** ★★
	user1Balance := getWalletBalance(t, pool, "user", user1ID)
	user2Balance := getWalletBalance(t, pool, "user", user2ID)
	expectedUserBalance := int64(10000) - (int64(concurrency) * creditsPerReq)
	assert.Equal(t, expectedUserBalance, user1Balance, "user1 wallet reflects only user1's deductions")
	assert.Equal(t, expectedUserBalance, user2Balance, "user2 wallet reflects only user2's deductions")
}

// ═════════════════════════════════════════════════════════════
// Test 8: 锁顺序正确性（防死锁）
// ═════════════════════════════════════════════════════════════

func TestDeductThreeTier_LockOrdering(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	// 创建两个用户在同一组织
	tenantID, orgID, user1ID, owner1 := setupThreeTierWallets(t, pool, 100000, 50000, 10000)

	owner2 := fmt.Sprintf("%s-u2", owner1)
	var user2ID int
	err := pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, org_id, password_hash)
		VALUES ($1, $2, $3, 'test-password-hash') RETURNING id
	`, tenantID, owner2, orgID).Scan(&user2ID)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits)
		VALUES ($1, $2, 10000)
	`, user2ID, tenantID)
	require.NoError(t, err)

	concurrency := 5
	done := make(chan bool, concurrency*2)
	timeout := time.After(10 * time.Second)

	// 用户1并发扣费（使用公共接口）
	for i := 0; i < concurrency; i++ {
		go func(index int) {
			time.Sleep(time.Duration(rand.Intn(10)) * time.Millisecond)

			requestID := fmt.Sprintf("lock-u1-req-%d", index)
			svc.DeductCreditsThreeTier(ctx, tenantID, owner1, requestID, 100, nil)
			done <- true
		}(i)
	}

	// 用户2并发扣费（使用公共接口）
	for i := 0; i < concurrency; i++ {
		go func(index int) {
			time.Sleep(time.Duration(rand.Intn(10)) * time.Millisecond)

			requestID := fmt.Sprintf("lock-u2-req-%d", index)
			svc.DeductCreditsThreeTier(ctx, tenantID, owner2, requestID, 100, nil)
			done <- true
		}(i)
	}

	// 等待所有完成（带超时）
	completed := 0
	for completed < concurrency*2 {
		select {
		case <-done:
			completed++
		case <-timeout:
			t.Fatal("deadlock detected: timeout waiting for concurrent operations")
		}
	}

	// 如果没有超时，说明没有死锁
	assert.Equal(t, concurrency*2, completed, "all operations completed without deadlock")

	// ★ ★★ **★ 而【没死锁之后、★ 还得看【余额对不对】】★★（★ 原来 `user1ID` 只声明没用 ⇒ ★ ⇒
	//   ★ `go vet` 报「declared and not used」⇒ ★ ⇒ **整个 maas 包的测试编译不过** ★）
	//   ★ 语义：★ 【没死锁】只说明【没有互相等死】、★ **不说明【扣对了】** ⇒ ★ ⇒
	//   ★ ⇒ ★ 所以补上余额断言：★ 两个用户【各自】只被自己那 5 笔扣（★ 10000 − 5×100 ★）★★
	user1Balance := getWalletBalance(t, pool, "user", user1ID)
	user2Balance := getWalletBalance(t, pool, "user", user2ID)
	expectedUserBalance := int64(10000) - (int64(concurrency) * 100)
	assert.Equal(t, expectedUserBalance, user1Balance,
		"user1 wallet reflects exactly user1's 5 deductions (★ 没死锁 ≠ 扣对了 ★)")
	assert.Equal(t, expectedUserBalance, user2Balance,
		"user2 wallet reflects exactly user2's 5 deductions (★ 没死锁 ≠ 扣对了 ★)")
}

// ═════════════════════════════════════════════════════════════
// 2026-12-16 核实修复：三级扣减降级（缺口 #5 接线）
// ═════════════════════════════════════════════════════════════

// TestDeductCreditsThreeTier_UnknownOwnerDegradesToTenantOnly
// 公共入口在 owner 解析失败（用户不存在/无默认组织）时不再整体回滚：
// 租户层照常扣，避免历史数据缺 users 行导致整笔漏扣。
func TestDeductCreditsThreeTier_UnknownOwnerDegradesToTenantOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("test-tenant-ghost-%s", suffix)

	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name, status) VALUES ($1::VARCHAR, $1::VARCHAR || '_name', 'active')`, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, granted_balance, purchased_balance)
		VALUES ($1, 1000, 0, 1000)
	`, tenantID)
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM credit_ledger WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM tenant_credit_wallets WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM tenants WHERE code = $1`, tenantID)
	})

	requestID := fmt.Sprintf("test-req-ghost-%d", time.Now().UnixNano())
	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, "ghost-user-not-in-users", requestID, 100, nil)
	require.NoError(t, err, "unknown owner must degrade to tenant-only, not roll back")
	assert.Equal(t, int64(100), deducted)
	assert.Equal(t, int64(900), getWalletBalance(t, pool, "tenant", tenantID), "tenant layer still deducted")
	assert.Equal(t, 1, countLedgerEntries(t, pool, requestID), "only tenant ledger written")
}

// TestDeductCreditsThreeTier_OrgWalletMissingSkipsOrgLayer
// 组织钱包行缺失（历史租户）⇒ 跳过组织层并继续扣用户层，不整体回滚。
func TestDeductCreditsThreeTier_OrgWalletMissingSkipsOrgLayer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("test-tenant-noorgwallet-%s", suffix)
	ownerUser := fmt.Sprintf("user-noorgwallet-%s", suffix)

	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name, status) VALUES ($1::VARCHAR, $1::VARCHAR || '_name', 'active')`, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, granted_balance, purchased_balance)
		VALUES ($1, 10000, 0, 10000)
	`, tenantID)
	require.NoError(t, err)
	var orgID int
	err = pool.QueryRow(ctx, `
		INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
		VALUES ($1, $2::VARCHAR, $2::VARCHAR || '_name', false, true) RETURNING id
	`, tenantID, fmt.Sprintf("org-noorgwallet-%s", suffix)).Scan(&orgID)
	require.NoError(t, err)
	var userID int
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, org_id, password_hash)
		VALUES ($1, $2, $3, 'test-password-hash') RETURNING id
	`, tenantID, ownerUser, orgID).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_policy)
		VALUES ($1, $2, 500, 'warn')
	`, userID, tenantID)
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM credit_ledger WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM user_credit_wallets WHERE user_id = $1`, userID)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1`, userID)
		_, _ = pool.Exec(bg, `DELETE FROM org_credit_wallets WHERE org_id = $1`, orgID)
		_, _ = pool.Exec(bg, `DELETE FROM organizations WHERE id = $1`, orgID)
		_, _ = pool.Exec(bg, `DELETE FROM tenant_credit_wallets WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM tenants WHERE code = $1`, tenantID)
	})

	requestID := fmt.Sprintf("test-req-noorgwallet-%d", time.Now().UnixNano())
	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, 100, nil)
	require.NoError(t, err, "missing org wallet must be skipped, not roll back")
	assert.Equal(t, int64(100), deducted)
	assert.Equal(t, int64(9900), getWalletBalance(t, pool, "tenant", tenantID))
	assert.Equal(t, int64(400), getWalletBalance(t, pool, "user", userID), "user layer still deducted")
	assert.Equal(t, 2, countLedgerEntries(t, pool, requestID), "tenant + user ledgers only")
}

// TestDeductCreditsThreeTier_UserWithoutOrgKeepsUserLayer（2026-12-23 R-L463-2）
// 用户存在但 org_id 为空且租户无默认组织 ⇒ resolveUserOrgWithDefault 返回
// (userID>0, 0, err)。旧实现把 userID 一并置 0 ⇒ 用户层也被跳过；新口径只跳过
// 解析失败的组织层，用户钱包照常扣减，resolve_failed 指标仍记一次。
func TestDeductCreditsThreeTier_UserWithoutOrgKeepsUserLayer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("test-tenant-noorganization-%s", suffix)
	ownerUser := fmt.Sprintf("user-noorganization-%s", suffix)

	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name, status) VALUES ($1::VARCHAR, $1::VARCHAR || '_name', 'active')`, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, granted_balance, purchased_balance)
		VALUES ($1, 10000, 0, 10000)
	`, tenantID)
	require.NoError(t, err)
	// 注意：本租户**不建任何 organizations 行**（连默认组织也没有）。
	var userID int
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, org_id, password_hash)
		VALUES ($1, $2, NULL, 'test-password-hash') RETURNING id
	`, tenantID, ownerUser).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_policy)
		VALUES ($1, $2, 500, 'warn')
	`, userID, tenantID)
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM credit_ledger WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM user_credit_wallets WHERE user_id = $1`, userID)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1`, userID)
		_, _ = pool.Exec(bg, `DELETE FROM tenant_credit_wallets WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM tenants WHERE code = $1`, tenantID)
	})

	before := testutil.ToFloat64(threeTierDegradation.WithLabelValues(tenantID, "resolve_failed"))
	requestID := fmt.Sprintf("test-req-noorganization-%d", time.Now().UnixNano())
	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, 100, nil)
	require.NoError(t, err, "user without org must keep user layer, not skip it")
	assert.Equal(t, int64(100), deducted)
	assert.Equal(t, int64(9900), getWalletBalance(t, pool, "tenant", tenantID), "tenant layer deducted")
	assert.Equal(t, int64(400), getWalletBalance(t, pool, "user", userID), "user layer still deducted (R-L463-2)")
	assert.Equal(t, 2, countLedgerEntries(t, pool, requestID), "tenant + user ledgers only")
	after := testutil.ToFloat64(threeTierDegradation.WithLabelValues(tenantID, "resolve_failed"))
	assert.Equal(t, before+1, after, "resolve_failed counter must record the org-layer failure")
}
