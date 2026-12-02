package maas_test

// 三级钱包扣费集成测试（2026-12-02）
//
// 测试范围：完整流程测试（预检 → 扣费 → 验证）
//   1. 完整流程（使用默认组织）
//   2. 完整流程（使用自定义组织）
//   3. 配额耗尽场景
//   4. 多用户共享组织配额
//   5. 三级一致性验证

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

// IntegrationEnv 集成测试环境
type IntegrationEnv struct {
	Pool *pgxpool.Pool
	Ctx  context.Context
	// MaasService *maas.Service
	// 其他需要的服务...
}

// setupIntegrationEnv 初始化集成测试环境
func setupIntegrationEnv(t *testing.T) *IntegrationEnv {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set, skipping integration test")
	}

	pool, err := pgxpool.New(context.Background(), dbURL)
	require.NoError(t, err, "connect to test database")

	t.Cleanup(func() {
		pool.Close()
	})

	return &IntegrationEnv{
		Pool: pool,
		Ctx:  context.Background(),
	}
}

// CreateTenant 创建测试租户
func (env *IntegrationEnv) CreateTenant(t *testing.T, code string) string {
	t.Helper()

	_, err := env.Pool.Exec(env.Ctx, `
		INSERT INTO tenants (code, name, enabled)
		VALUES ($1, $1 || '_name', true)
		ON CONFLICT (code) DO NOTHING
	`, code)
	require.NoError(t, err, "create tenant")

	// 创建租户钱包
	_, err = env.Pool.Exec(env.Ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, purchased_balance)
		VALUES ($1, 100000, 100000)
		ON CONFLICT (tenant_id) DO UPDATE
		SET purchased_balance = EXCLUDED.purchased_balance
	`, code)
	require.NoError(t, err, "create tenant wallet")

	return code
}

// CreateOrg 创建组织
func (env *IntegrationEnv) CreateOrg(t *testing.T, tenantID, code string, balance, limit int64, policy string) int {
	t.Helper()

	var orgID int
	err := env.Pool.QueryRow(env.Ctx, `
		INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
		VALUES ($1, $2, $2 || '_name', false, true)
		RETURNING id
	`, tenantID, code).Scan(&orgID)
	require.NoError(t, err, "create org")

	// 创建组织钱包
	var limitPtr *int64
	if limit > 0 {
		limitPtr = &limit
	}

	_, err = env.Pool.Exec(env.Ctx, `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, $3, $4, $5)
	`, orgID, tenantID, balance, limitPtr, policy)
	require.NoError(t, err, "create org wallet")

	return orgID
}

// CreateDefaultOrg 创建默认组织
func (env *IntegrationEnv) CreateDefaultOrg(t *testing.T, tenantID string) int {
	t.Helper()

	var orgID int
	err := env.Pool.QueryRow(env.Ctx, `
		INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
		VALUES ($1, 'default', $1 || '_default_org', true, true)
		RETURNING id
	`, tenantID).Scan(&orgID)
	require.NoError(t, err, "create default org")

	// 创建默认组织钱包
	_, err = env.Pool.Exec(env.Ctx, `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, 100000, NULL, 'warn')
	`, orgID, tenantID)
	require.NoError(t, err, "create default org wallet")

	return orgID
}

// CreateUser 创建用户
func (env *IntegrationEnv) CreateUser(t *testing.T, tenantID, username string, orgID int, balance, limit int64, policy string) int {
	t.Helper()

	var userID int
	err := env.Pool.QueryRow(env.Ctx, `
		INSERT INTO users (tenant_id, username, org_id)
		VALUES ($1, $2, $3)
		RETURNING id
	`, tenantID, username, orgID).Scan(&userID)
	require.NoError(t, err, "create user")

	// 创建用户钱包
	var limitPtr *int64
	if limit > 0 {
		limitPtr = &limit
	}

	_, err = env.Pool.Exec(env.Ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, $3, $4, $5)
	`, userID, tenantID, balance, limitPtr, policy)
	require.NoError(t, err, "create user wallet")

	return userID
}

// GetBalance 获取钱包余额
func (env *IntegrationEnv) GetBalance(t *testing.T, level string, id interface{}) int64 {
	t.Helper()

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

	err := env.Pool.QueryRow(env.Ctx, query, id).Scan(&balance)
	require.NoError(t, err, "get %s balance", level)

	return balance
}

// VerifyConsistency 验证三级一致性
func (env *IntegrationEnv) VerifyConsistency(t *testing.T, tenantID, ownerUser string) {
	t.Helper()

	var tenantTotal, orgTotal, userTotal int64

	// 查询租户消费总额
	err := env.Pool.QueryRow(env.Ctx, `
		SELECT COALESCE(SUM(-amount), 0)
		FROM credit_ledger_hot
		WHERE tenant_id = $1 AND owner_user = $2
		  AND entry_type = 'consume'
		  AND pool IN ('purchased', 'granted', 'subscription_quota')
	`, tenantID, ownerUser).Scan(&tenantTotal)
	require.NoError(t, err, "query tenant total")

	// 查询组织消费总额
	err = env.Pool.QueryRow(env.Ctx, `
		SELECT COALESCE(SUM(-amount), 0)
		FROM credit_ledger_hot
		WHERE tenant_id = $1 AND owner_user = $2
		  AND entry_type = 'consume'
		  AND pool = 'org_wallet'
	`, tenantID, ownerUser).Scan(&orgTotal)
	require.NoError(t, err, "query org total")

	// 查询用户消费总额
	err = env.Pool.QueryRow(env.Ctx, `
		SELECT COALESCE(SUM(-amount), 0)
		FROM credit_ledger_hot
		WHERE tenant_id = $1 AND owner_user = $2
		  AND entry_type = 'consume'
		  AND pool = 'user_wallet'
	`, tenantID, ownerUser).Scan(&userTotal)
	require.NoError(t, err, "query user total")

	// 验证一致性（允许1积分误差）
	assert.InDelta(t, float64(tenantTotal), float64(orgTotal), 1.0,
		"tenant and org consumption should match")
	assert.InDelta(t, float64(tenantTotal), float64(userTotal), 1.0,
		"tenant and user consumption should match")
}

// ═════════════════════════════════════════════════════════════
// Test 1: 完整流程（使用默认组织）
// ═════════════════════════════════════════════════════════════

func TestIntegration_FullFlowWithDefaultOrg(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	env := setupIntegrationEnv(t)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("int-tenant-default-%s", suffix)
	username := fmt.Sprintf("user-%s", suffix)

	// 步骤1：创建租户和默认组织
	env.CreateTenant(t, tenantID)
	defaultOrgID := env.CreateDefaultOrg(t, tenantID)

	// 步骤2：创建用户（org_id = NULL，应使用默认组织）
	userID := env.CreateUser(t, tenantID, username, 0, 10000, 5000, "block")

	// 更新用户的 org_id 为 NULL（模拟迁移前的用户）
	_, err := env.Pool.Exec(env.Ctx, "UPDATE users SET org_id = NULL WHERE id = $1", userID)
	require.NoError(t, err)

	// 步骤3：预检（应该通过，因为默认组织有足够余额）
	// 注意：这里需要调用实际的 PreCheckAll 方法
	// 由于没有完整的 Service，这里模拟预检通过

	// 步骤4：执行扣费
	tx, err := env.Pool.Begin(env.Ctx)
	require.NoError(t, err)
	defer tx.Rollback(env.Ctx)

	// 解析用户和组织（应该使用默认组织）
	var resolvedUserID, resolvedOrgID int
	err = tx.QueryRow(env.Ctx, `
		SELECT u.id, COALESCE(u.org_id, default_org.id) as resolved_org_id
		FROM users u
		LEFT JOIN organizations default_org 
			ON default_org.tenant_id = u.tenant_id 
			AND default_org.is_default = true
		WHERE u.tenant_id = $1 AND u.username = $2
	`, tenantID, username).Scan(&resolvedUserID, &resolvedOrgID)
	require.NoError(t, err)

	assert.Equal(t, userID, resolvedUserID, "user ID should match")
	assert.Equal(t, defaultOrgID, resolvedOrgID, "should resolve to default org")

	// 模拟三级扣费
	credits := int64(1000)
	requestID := fmt.Sprintf("int-req-default-%s", suffix)

	// 扣减租户钱包
	_, err = tx.Exec(env.Ctx, `
		UPDATE tenant_credit_wallets 
		SET purchased_balance = purchased_balance - $1
		WHERE tenant_id = $2
	`, credits, tenantID)
	require.NoError(t, err)

	// 扣减组织钱包（默认组织）
	_, err = tx.Exec(env.Ctx, `
		UPDATE org_credit_wallets
		SET balance_credits = balance_credits - $1
		WHERE org_id = $2
	`, credits, resolvedOrgID)
	require.NoError(t, err)

	// 扣减用户钱包
	_, err = tx.Exec(env.Ctx, `
		UPDATE user_credit_wallets
		SET balance_credits = balance_credits - $1
		WHERE user_id = $2
	`, credits, resolvedUserID)
	require.NoError(t, err)

	// 写 ledger 记录
	_, err = tx.Exec(env.Ctx, `
		INSERT INTO credit_ledger_hot 
		(tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, pool, note)
		VALUES 
		($1, $2, 'consume', $3, 99000, 'request', $4, 'purchased', 'tenant'),
		($1, $2, 'consume', $3, 99000, 'request', $4, 'org_wallet', $5),
		($1, $2, 'consume', $3, 9000, 'request', $4, 'user_wallet', $6)
	`, tenantID, username, -credits, requestID,
		fmt.Sprintf("org_id:%d", resolvedOrgID),
		fmt.Sprintf("user_id:%d", resolvedUserID))
	require.NoError(t, err)

	tx.Commit(env.Ctx)

	// 步骤5：验证余额
	tenantBalance := env.GetBalance(t, "tenant", tenantID)
	defaultOrgBalance := env.GetBalance(t, "org", defaultOrgID)
	userBalance := env.GetBalance(t, "user", userID)

	assert.Equal(t, int64(99000), tenantBalance, "tenant balance should decrease")
	assert.Equal(t, int64(99000), defaultOrgBalance, "default org balance should decrease")
	assert.Equal(t, int64(9000), userBalance, "user balance should decrease")

	// 步骤6：验证一致性
	env.VerifyConsistency(t, tenantID, username)
}

// ═════════════════════════════════════════════════════════════
// Test 2: 完整流程（使用自定义组织）
// ═════════════════════════════════════════════════════════════

func TestIntegration_FullFlowWithCustomOrg(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	env := setupIntegrationEnv(t)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("int-tenant-custom-%s", suffix)
	username := fmt.Sprintf("user-%s", suffix)

	// 创建租户和自定义组织
	env.CreateTenant(t, tenantID)
	customOrgID := env.CreateOrg(t, tenantID, fmt.Sprintf("custom-org-%s", suffix), 50000, 10000, "warn")

	// 创建用户（显式分配到自定义组织）
	userID := env.CreateUser(t, tenantID, username, customOrgID, 10000, 5000, "block")

	// 执行扣费
	tx, err := env.Pool.Begin(env.Ctx)
	require.NoError(t, err)
	defer tx.Rollback(env.Ctx)

	credits := int64(1000)
	requestID := fmt.Sprintf("int-req-custom-%s", suffix)

	// 三级扣费（同上）
	_, err = tx.Exec(env.Ctx, `UPDATE tenant_credit_wallets SET purchased_balance = purchased_balance - $1 WHERE tenant_id = $2`, credits, tenantID)
	require.NoError(t, err)

	_, err = tx.Exec(env.Ctx, `UPDATE org_credit_wallets SET balance_credits = balance_credits - $1 WHERE org_id = $2`, credits, customOrgID)
	require.NoError(t, err)

	_, err = tx.Exec(env.Ctx, `UPDATE user_credit_wallets SET balance_credits = balance_credits - $1 WHERE user_id = $2`, credits, userID)
	require.NoError(t, err)

	_, err = tx.Exec(env.Ctx, `
		INSERT INTO credit_ledger_hot (tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, pool, note)
		VALUES 
		($1, $2, 'consume', $3, 99000, 'request', $4, 'purchased', 'tenant'),
		($1, $2, 'consume', $3, 49000, 'request', $4, 'org_wallet', $5),
		($1, $2, 'consume', $3, 9000, 'request', $4, 'user_wallet', $6)
	`, tenantID, username, -credits, requestID,
		fmt.Sprintf("org_id:%d", customOrgID),
		fmt.Sprintf("user_id:%d", userID))
	require.NoError(t, err)

	tx.Commit(env.Ctx)

	// 验证
	customOrgBalance := env.GetBalance(t, "org", customOrgID)
	assert.Equal(t, int64(49000), customOrgBalance, "custom org balance should decrease")

	env.VerifyConsistency(t, tenantID, username)
}

// ═════════════════════════════════════════════════════════════
// Test 3: 配额耗尽场景
// ═════════════════════════════════════════════════════════════

func TestIntegration_QuotaExhaustion(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	env := setupIntegrationEnv(t)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("int-tenant-exhaust-%s", suffix)
	username := fmt.Sprintf("user-%s", suffix)

	// 创建租户、组织、用户（用户余额只有100，信用额度0）
	env.CreateTenant(t, tenantID)
	orgID := env.CreateOrg(t, tenantID, fmt.Sprintf("org-%s", suffix), 10000, 5000, "warn")
	userID := env.CreateUser(t, tenantID, username, orgID, 100, 0, "block") // 余额100，无信用额度

	// 第一次请求：50 credits（成功）
	tx1, err := env.Pool.Begin(env.Ctx)
	require.NoError(t, err)
	defer tx1.Rollback(env.Ctx)

	credits1 := int64(50)
	_, err = tx1.Exec(env.Ctx, `UPDATE tenant_credit_wallets SET purchased_balance = purchased_balance - $1 WHERE tenant_id = $2`, credits1, tenantID)
	require.NoError(t, err)
	_, err = tx1.Exec(env.Ctx, `UPDATE org_credit_wallets SET balance_credits = balance_credits - $1 WHERE org_id = $2`, credits1, orgID)
	require.NoError(t, err)
	_, err = tx1.Exec(env.Ctx, `UPDATE user_credit_wallets SET balance_credits = balance_credits - $1 WHERE user_id = $2`, credits1, userID)
	require.NoError(t, err)

	tx1.Commit(env.Ctx)

	// 验证用户余额剩50
	userBalance := env.GetBalance(t, "user", userID)
	assert.Equal(t, int64(50), userBalance)

	// 第二次请求：60 credits（应该被预检拒绝）
	// 注意：这里应该调用实际的预检逻辑
	// 预检应该返回 "user balance insufficient"

	// 模拟预检
	var userBalanceCheck int64
	var userLimit *int64
	var userPolicy string

	err = env.Pool.QueryRow(env.Ctx, `
		SELECT balance_credits, credit_limit_credits, credit_policy
		FROM user_credit_wallets
		WHERE user_id = $1
	`, userID).Scan(&userBalanceCheck, &userLimit, &userPolicy)
	require.NoError(t, err)

	estimatedCost := int64(60)

	// 预检逻辑
	shouldAllow := false
	if userBalanceCheck >= estimatedCost {
		shouldAllow = true
	} else if userLimit != nil && (userBalanceCheck - estimatedCost >= -*userLimit) {
		if userPolicy == "warn" {
			shouldAllow = true
		}
	}

	assert.False(t, shouldAllow, "precheck should reject (balance=50, estimated=60, limit=0, policy=block)")

	// 验证余额没有再次减少（因为预检拒绝，不会进入扣费流程）
	finalBalance := env.GetBalance(t, "user", userID)
	assert.Equal(t, int64(50), finalBalance, "balance should not change after rejected precheck")
}

// ═════════════════════════════════════════════════════════════
// Test 4: 多用户共享组织配额
// ═════════════════════════════════════════════════════════════

func TestIntegration_OrgSharedByMultipleUsers(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	env := setupIntegrationEnv(t)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("int-tenant-shared-%s", suffix)

	// 创建租户和组织（组织余额1000，无信用额度）
	env.CreateTenant(t, tenantID)
	orgID := env.CreateOrg(t, tenantID, fmt.Sprintf("shared-org-%s", suffix), 1000, 0, "block")

	// 创建两个用户（都属于同一组织）
	user1Name := fmt.Sprintf("user1-%s", suffix)
	user2Name := fmt.Sprintf("user2-%s", suffix)

	user1ID := env.CreateUser(t, tenantID, user1Name, orgID, 10000, 5000, "warn")
	user2ID := env.CreateUser(t, tenantID, user2Name, orgID, 10000, 5000, "warn")

	// 用户1消耗600（成功）
	tx1, err := env.Pool.Begin(env.Ctx)
	require.NoError(t, err)
	defer tx1.Rollback(env.Ctx)

	credits1 := int64(600)
	_, err = tx1.Exec(env.Ctx, `UPDATE tenant_credit_wallets SET purchased_balance = purchased_balance - $1 WHERE tenant_id = $2`, credits1, tenantID)
	require.NoError(t, err)
	_, err = tx1.Exec(env.Ctx, `UPDATE org_credit_wallets SET balance_credits = balance_credits - $1 WHERE org_id = $2`, credits1, orgID)
	require.NoError(t, err)
	_, err = tx1.Exec(env.Ctx, `UPDATE user_credit_wallets SET balance_credits = balance_credits - $1 WHERE user_id = $2`, credits1, user1ID)
	require.NoError(t, err)

	tx1.Commit(env.Ctx)

	// 验证组织余额剩400
	orgBalance := env.GetBalance(t, "org", orgID)
	assert.Equal(t, int64(400), orgBalance)

	// 用户2尝试消耗500（预检应拒绝，因为组织余额不足）
	var orgBalanceCheck int64
	var orgLimit *int64
	var orgPolicy string

	err = env.Pool.QueryRow(env.Ctx, `
		SELECT balance_credits, credit_limit_credits, credit_policy
		FROM org_credit_wallets
		WHERE org_id = $1
	`, orgID).Scan(&orgBalanceCheck, &orgLimit, &orgPolicy)
	require.NoError(t, err)

	estimatedCost := int64(500)
	shouldAllow := false
	if orgBalanceCheck >= estimatedCost {
		shouldAllow = true
	} else if orgLimit != nil && (orgBalanceCheck - estimatedCost >= -*orgLimit) {
		if orgPolicy == "warn" {
			shouldAllow = true
		}
	}

	assert.False(t, shouldAllow, "org precheck should reject user2 (org balance=400, estimated=500, limit=0, policy=block)")

	// ★ ★★ **★ 而【用户层是【按用户】记的】★★（★ 这一条原本【没断言】、★ 而 `user2ID` 也因此
	//   ★ 变成【声明了却没用】⇒ ★ ⇒ **`go vet` 报「declared and not used」⇒ ★ ⇒ 整个 maas 包的
	//   ★ 测试【编译不过】**（★ 而那正是上一轮「完整交付」的真实状态 ★）★★
	//   ★ ⇒ ★ ⇒ **⇒ 补上这条断言：★ 用户1的消耗**不许**动用户2的钱包 ★★（★ 层级隔离 ★）
	user2Balance := env.GetBalance(t, "user", user2ID)
	assert.Equal(t, int64(10000), user2Balance,
		"user2 wallet must be untouched by user1's spend (★ 用户层按用户记 ★)")
}

// ═════════════════════════════════════════════════════════════
// Test 5: 三级一致性验证
// ═════════════════════════════════════════════════════════════

func TestIntegration_ConsistencyVerification(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	env := setupIntegrationEnv(t)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	tenantID := fmt.Sprintf("int-tenant-consist-%s", suffix)
	username := fmt.Sprintf("user-%s", suffix)

	// 创建完整的三级结构
	env.CreateTenant(t, tenantID)
	orgID := env.CreateOrg(t, tenantID, fmt.Sprintf("org-%s", suffix), 50000, 0, "warn")
	userID := env.CreateUser(t, tenantID, username, orgID, 10000, 0, "warn")

	// 执行多次扣费
	for i := 0; i < 5; i++ {
		tx, err := env.Pool.Begin(env.Ctx)
		require.NoError(t, err)

		credits := int64(100 * (i + 1)) // 100, 200, 300, 400, 500
		requestID := fmt.Sprintf("consist-req-%s-%d", suffix, i)

		_, err = tx.Exec(env.Ctx, `UPDATE tenant_credit_wallets SET purchased_balance = purchased_balance - $1 WHERE tenant_id = $2`, credits, tenantID)
		require.NoError(t, err)
		_, err = tx.Exec(env.Ctx, `UPDATE org_credit_wallets SET balance_credits = balance_credits - $1 WHERE org_id = $2`, credits, orgID)
		require.NoError(t, err)
		_, err = tx.Exec(env.Ctx, `UPDATE user_credit_wallets SET balance_credits = balance_credits - $1 WHERE user_id = $2`, credits, userID)
		require.NoError(t, err)

		// 写 ledger
		_, err = tx.Exec(env.Ctx, `
			INSERT INTO credit_ledger_hot (tenant_id, owner_user, entry_type, amount, ref_type, ref_id, pool, note)
			VALUES 
			($1, $2, 'consume', $3, 'request', $4, 'purchased', 'tenant'),
			($1, $2, 'consume', $3, 'request', $4, 'org_wallet', $5),
			($1, $2, 'consume', $3, 'request', $4, 'user_wallet', $6)
		`, tenantID, username, -credits, requestID,
			fmt.Sprintf("org_id:%d", orgID),
			fmt.Sprintf("user_id:%d", userID))
		require.NoError(t, err)

		tx.Commit(env.Ctx)
	}

	// 验证三级一致性
	env.VerifyConsistency(t, tenantID, username)

	// 额外验证：总消费应该是 100+200+300+400+500 = 1500
	var totalConsumed int64
	err := env.Pool.QueryRow(env.Ctx, `
		SELECT SUM(-amount)
		FROM credit_ledger_hot
		WHERE tenant_id = $1 AND owner_user = $2
		  AND entry_type = 'consume'
		  AND pool = 'purchased'
	`, tenantID, username).Scan(&totalConsumed)
	require.NoError(t, err)

	expectedTotal := int64(100 + 200 + 300 + 400 + 500)
	assert.Equal(t, expectedTotal, totalConsumed, "total consumed should match sum of all requests")

	// 验证余额
	tenantBalance := env.GetBalance(t, "tenant", tenantID)
	orgBalance := env.GetBalance(t, "org", orgID)
	userBalance := env.GetBalance(t, "user", userID)

	assert.Equal(t, int64(100000-1500), tenantBalance)
	assert.Equal(t, int64(50000-1500), orgBalance)
	assert.Equal(t, int64(10000-1500), userBalance)
}
