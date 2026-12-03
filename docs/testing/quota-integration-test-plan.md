# 配额系统测试覆盖分析与集成测试方案

**版本：** v1.0  
**日期：** 2026-12-02  
**状态：** 测试规划  
**优先级：** P0（三级扣费实施前必须完成）

---

## 一、现有测试覆盖分析

### 1.1 已有测试清单

#### ✅ 单元测试（覆盖良好）

| 测试文件 | 覆盖范围 | 测试用例数 | 质量评级 |
|---------|---------|-----------|---------|
| `domains/tenant/quota_test.go` | 租户速率限制 | ~15 | 🟢 优秀 |
| `domains/attachments/quota_test.go` | 附件配额管理 | ~12 | 🟢 优秀 |
| `maas/tiered_balance_precheck_test.go` | 三级预检逻辑 | 8 | 🟢 优秀 |
| `maas/balance_precheck_test.go` | 租户级预检 | ~6 | 🟢 良好 |
| `maas/calculate_credits_test.go` | 积分计算 | ~5 | 🟢 良好 |
| `maas/charge_idempotency_realdb_test.go` | 幂等性验证 | ~3 | 🟢 良好 |

**优点：**
- 核心预检逻辑测试完善
- 包含调用点验证（gate-with-call-site discipline）
- 覆盖fail-open场景
- 包含真实数据库测试

**缺点：**
- 仅测试预检，不测试实际扣费
- 无三级扣费测试（功能尚未实现）
- 缺少端到端集成测试

#### ⚠️ 集成测试（框架存在，实现缺失）

| 测试文件 | 状态 | 问题 |
|---------|------|------|
| `maas/integration_test.go` | 🟡 Skeleton | 4个测试全部t.Skip() |
| `maas/bills_realdb_test.go` | 🟢 实现 | 只测账单生成 |
| `domains/streaming/billing_gate_realdb_test.go` | 🟢 实现 | 只测租户级 |

**关键发现：**
```go
// 现状：所有集成测试都是空壳
func TestIntegration_CalculateAndDeductCredits(t *testing.T) {
    t.Skip("需要真实数据库连接，仅在集成测试环境运行")
    // ... 注释掉的测试代码 ...
}
```

---

## 二、测试覆盖缺口分析

### 2.1 P0级缺口（阻塞三级扣费上线）

#### 🔴 缺口1：三级钱包扣费逻辑测试

**缺失范围：**
- ❌ 单次扣费扣减三级钱包（tenant/org/user）
- ❌ 事务原子性（三级同时成功或回滚）
- ❌ 钱包不存在时的降级逻辑
- ❌ 锁顺序正确性（防止死锁）
- ❌ credit_ledger写入三条记录

**影响：** 无法验证三级扣费实现正确性

#### 🔴 缺口2：三级一致性验证

**缺失范围：**
- ❌ 同一请求三级扣费金额一致
- ❌ 累计消费一致性（tenant_consumed = org_consumed = user_consumed）
- ❌ 钱包余额与ledger流水对账

**影响：** 无法检测数据一致性问题

#### 🔴 缺口3：并发安全性测试

**缺失范围：**
- ❌ 同一用户并发请求（user钱包锁竞争）
- ❌ 同一组织并发请求（org钱包锁竞争）
- ❌ 幂等性在三级扣费下的有效性

**影响：** 无法验证高并发场景正确性

### 2.2 P1级缺口（影响可观测性和稳定性）

#### 🟡 缺口4：端到端流程测试

**缺失范围：**
- ⚠️ 完整请求流：预检 → 执行 → 扣费 → 验证
- ⚠️ 预检拒绝场景（各级配额耗尽）
- ⚠️ 预检通过但扣费失败的异常处理

#### 🟡 缺口5：性能基准测试

**缺失范围：**
- ⚠️ 扣费延迟基准（P50/P95/P99）
- ⚠️ 锁等待时间测量
- ⚠️ 高并发吞吐量测试

#### 🟡 缺口6：故障注入测试

**缺失范围：**
- ⚠️ 数据库连接失败
- ⚠️ 事务超时/回滚
- ⚠️ 部分失败场景（如：租户扣费成功，组织扣费失败）

---

## 三、三级扣费测试方案（P0）

### 3.1 单元测试规范

#### 文件：`maas/deduct_three_tier_test.go`

```go
package maas

import (
    "context"
    "testing"
    "github.com/stretchr/testify/assert"
    "github.com/stretchr/testify/require"
)

// TestDeductThreeTier_AllLevelsSuccess 测试三级钱包都存在且扣费成功
func TestDeductThreeTier_AllLevelsSuccess(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping database test in short mode")
    }
    
    // Setup
    pool := setupTestDB(t)
    svc := NewService(pool)
    tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 
        10000,  // tenant balance
        5000,   // org balance
        1000,   // user balance
    )
    
    // Execute
    requestID := "test-req-001"
    credits := int64(100)
    deducted, err := svc.DeductCreditsWithDetail(
        context.Background(),
        tenantID, ownerUser, requestID, credits, nil,
    )
    
    // Verify
    require.NoError(t, err)
    assert.Equal(t, credits, deducted)
    
    // 验证三级余额都减少了
    tenantBalance := getWalletBalance(t, pool, "tenant", tenantID)
    orgBalance := getWalletBalance(t, pool, "org", orgID)
    userBalance := getWalletBalance(t, pool, "user", userID)
    
    assert.Equal(t, int64(9900), tenantBalance, "tenant balance decreased")
    assert.Equal(t, int64(4900), orgBalance, "org balance decreased")
    assert.Equal(t, int64(900), userBalance, "user balance decreased")
    
    // 验证ledger有3条记录
    ledgerCount := countLedgerEntries(t, pool, requestID)
    assert.Equal(t, 3, ledgerCount, "should have 3 ledger entries (tenant+org+user)")
    
    // 验证每条ledger记录的pool正确
    pools := getLedgerPools(t, pool, requestID)
    assert.Contains(t, pools, "purchased")     // tenant
    assert.Contains(t, pools, "org_wallet")    // org
    assert.Contains(t, pools, "user_wallet")   // user
}

// TestDeductThreeTier_OrgWalletMissing 测试组织钱包不存在时优雅降级
func TestDeductThreeTier_OrgWalletMissing(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping database test in short mode")
    }
    
    pool := setupTestDB(t)
    svc := NewService(pool)
    
    // 只创建租户和用户钱包，不创建org钱包
    tenantID, _, userID, ownerUser := setupThreeTierWallets(t, pool, 
        10000,  // tenant balance
        0,      // org balance = 0 表示不创建
        1000,   // user balance
    )
    
    credits := int64(100)
    deducted, err := svc.DeductCreditsWithDetail(
        context.Background(),
        tenantID, ownerUser, "test-req-002", credits, nil,
    )
    
    // 应该成功（org钱包不存在 = 该层不限制）
    require.NoError(t, err)
    assert.Equal(t, credits, deducted)
    
    // 验证只有tenant和user扣费
    ledgerCount := countLedgerEntries(t, pool, "test-req-002")
    assert.Equal(t, 2, ledgerCount, "only tenant+user ledger entries")
    
    pools := getLedgerPools(t, pool, "test-req-002")
    assert.Contains(t, pools, "purchased")
    assert.Contains(t, pools, "user_wallet")
    assert.NotContains(t, pools, "org_wallet", "org wallet missing, no entry")
}

// TestDeductThreeTier_Idempotency 测试三级扣费幂等性
func TestDeductThreeTier_Idempotency(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping database test in short mode")
    }
    
    pool := setupTestDB(t)
    svc := NewService(pool)
    tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 
        10000, 5000, 1000,
    )
    
    requestID := "idempotent-req-003"
    credits := int64(200)
    
    // 第一次扣费
    deducted1, err1 := svc.DeductCreditsWithDetail(
        context.Background(),
        tenantID, ownerUser, requestID, credits, nil,
    )
    require.NoError(t, err1)
    assert.Equal(t, credits, deducted1)
    
    // 记录第一次扣费后的余额
    tenantBal1 := getWalletBalance(t, pool, "tenant", tenantID)
    orgBal1 := getWalletBalance(t, pool, "org", orgID)
    userBal1 := getWalletBalance(t, pool, "user", userID)
    
    // 第二次扣费（相同request_id）
    deducted2, err2 := svc.DeductCreditsWithDetail(
        context.Background(),
        tenantID, ownerUser, requestID, credits, nil,
    )
    require.NoError(t, err2)
    assert.Equal(t, credits, deducted2, "idempotent: returns same amount")
    
    // 验证余额没有再次减少
    tenantBal2 := getWalletBalance(t, pool, "tenant", tenantID)
    orgBal2 := getWalletBalance(t, pool, "org", orgID)
    userBal2 := getWalletBalance(t, pool, "user", userID)
    
    assert.Equal(t, tenantBal1, tenantBal2, "tenant balance unchanged")
    assert.Equal(t, orgBal1, orgBal2, "org balance unchanged")
    assert.Equal(t, userBal1, userBal2, "user balance unchanged")
    
    // 验证ledger记录数没有增加（仍然3条）
    ledgerCount := countLedgerEntries(t, pool, requestID)
    assert.Equal(t, 3, ledgerCount, "ledger entries not duplicated")
}

// TestDeductThreeTier_AtomicRollback 测试事务回滚（模拟中间步骤失败）
func TestDeductThreeTier_AtomicRollback(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping database test in short mode")
    }
    
    pool := setupTestDB(t)
    svc := NewService(pool)
    tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 
        10000, 5000, 1000,
    )
    
    // 记录初始余额
    tenantBal0 := getWalletBalance(t, pool, "tenant", tenantID)
    orgBal0 := getWalletBalance(t, pool, "org", orgID)
    userBal0 := getWalletBalance(t, pool, "user", userID)
    
    // 注入故障：在扣user钱包前关闭连接池（模拟失败）
    // （这需要在实现中支持故障注入点）
    svc.injectFailureAt = "deduct_user_wallet"
    
    credits := int64(100)
    _, err := svc.DeductCreditsWithDetail(
        context.Background(),
        tenantID, ownerUser, "rollback-req-004", credits, nil,
    )
    
    // 应该失败
    require.Error(t, err)
    
    // 验证三级余额都没有变化（事务回滚）
    tenantBal1 := getWalletBalance(t, pool, "tenant", tenantID)
    orgBal1 := getWalletBalance(t, pool, "org", orgID)
    userBal1 := getWalletBalance(t, pool, "user", userID)
    
    assert.Equal(t, tenantBal0, tenantBal1, "tenant balance rolled back")
    assert.Equal(t, orgBal0, orgBal1, "org balance rolled back")
    assert.Equal(t, userBal0, userBal1, "user balance rolled back")
    
    // 验证ledger没有任何记录
    ledgerCount := countLedgerEntries(t, pool, "rollback-req-004")
    assert.Equal(t, 0, ledgerCount, "no ledger entries on rollback")
}

// TestDeductThreeTier_ConcurrentSameUser 测试同一用户并发扣费
func TestDeductThreeTier_ConcurrentSameUser(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping database test in short mode")
    }
    
    pool := setupTestDB(t)
    svc := NewService(pool)
    tenantID, _, _, ownerUser := setupThreeTierWallets(t, pool, 
        100000, 50000, 10000,  // 足够的余额
    )
    
    concurrency := 20
    creditsPerReq := int64(100)
    done := make(chan error, concurrency)
    
    // 启动20个并发扣费（不同request_id）
    for i := 0; i < concurrency; i++ {
        go func(index int) {
            requestID := fmt.Sprintf("concurrent-req-%d", index)
            _, err := svc.DeductCreditsWithDetail(
                context.Background(),
                tenantID, ownerUser, requestID, creditsPerReq, nil,
            )
            done <- err
        }(i)
    }
    
    // 收集结果
    for i := 0; i < concurrency; i++ {
        err := <-done
        assert.NoError(t, err, "concurrent deduction %d should succeed", i)
    }
    
    // 验证总扣费金额正确
    totalDeducted := concurrency * creditsPerReq
    
    userBalance := getWalletBalance(t, pool, "user", getUserID(t, pool, ownerUser))
    expectedBalance := 10000 - totalDeducted
    assert.Equal(t, expectedBalance, userBalance, 
        "user balance should reflect all concurrent deductions")
    
    // 验证ledger记录数正确（20个请求 × 3层 = 60条）
    totalLedgerCount := countAllLedgerEntries(t, pool, "concurrent-req-")
    assert.Equal(t, concurrency*3, totalLedgerCount, "60 ledger entries total")
}

// TestDeductThreeTier_LockOrdering 测试锁顺序防止死锁
func TestDeductThreeTier_LockOrdering(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping database test in short mode")
    }
    
    // 此测试验证即使并发扣费，也不会发生死锁
    // 通过在多个goroutine中随机延迟来增加死锁可能性
    
    pool := setupTestDB(t)
    svc := NewService(pool)
    
    // 创建2个用户，属于同一组织
    tenant1, org1, user1, owner1 := setupThreeTierWallets(t, pool, 
        100000, 50000, 10000,
    )
    _, _, user2, owner2 := setupUserInOrg(t, pool, tenant1, org1, 10000)
    
    concurrency := 10
    done := make(chan bool, concurrency*2)
    
    // 启动10个并发扣费user1
    for i := 0; i < concurrency; i++ {
        go func(index int) {
            time.Sleep(time.Duration(rand.Intn(10)) * time.Millisecond)
            _, _ = svc.DeductCreditsWithDetail(
                context.Background(),
                tenant1, owner1, fmt.Sprintf("u1-req-%d", index), 100, nil,
            )
            done <- true
        }(i)
    }
    
    // 同时启动10个并发扣费user2（共享同一org钱包）
    for i := 0; i < concurrency; i++ {
        go func(index int) {
            time.Sleep(time.Duration(rand.Intn(10)) * time.Millisecond)
            _, _ = svc.DeductCreditsWithDetail(
                context.Background(),
                tenant1, owner2, fmt.Sprintf("u2-req-%d", index), 100, nil,
            )
            done <- true
        }(i)
    }
    
    // 等待所有完成（带超时）
    timeout := time.After(30 * time.Second)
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
}

// Helper functions

func setupThreeTierWallets(t *testing.T, pool *pgxpool.Pool, 
    tenantBal, orgBal, userBal int64) (string, int, int, string) {
    // ... implementation ...
}

func getWalletBalance(t *testing.T, pool *pgxpool.Pool, level string, id interface{}) int64 {
    // ... implementation ...
}

func countLedgerEntries(t *testing.T, pool *pgxpool.Pool, requestID string) int {
    // ... implementation ...
}

func getLedgerPools(t *testing.T, pool *pgxpool.Pool, requestID string) []string {
    // ... implementation ...
}
```

### 3.2 集成测试规范

#### 文件：`maas/integration_three_tier_test.go`

```go
package maas_test

// TestIntegration_FullFlowWithThreeTierQuota 完整流程测试
//
// 场景：
// 1. 三级预检（tenant/org/user）
// 2. 执行模拟请求
// 3. 三级扣费
// 4. 验证一致性
func TestIntegration_FullFlowWithThreeTierQuota(t *testing.T) {
    if testing.Short() {
        t.Skip("integration test requires real database")
    }
    
    // Setup
    env := setupIntegrationEnv(t)
    defer env.Cleanup()
    
    // 步骤1：创建租户/组织/用户，配置配额
    tenant := env.CreateTenant("integration-tenant-001")
    org := env.CreateOrg(tenant, "integration-org-001", 
        OrgQuota{Balance: 100000, Limit: 10000, Policy: "warn"})
    user := env.CreateUser(tenant, org, "integration-user-001",
        UserQuota{Balance: 10000, Limit: 5000, Policy: "block"})
    
    // 步骤2：三级预检
    precheck := env.MaasService.PreCheckAll(env.Ctx, tenant.ID, user.Username, 1000)
    require.True(t, precheck.TenantAllow, "tenant precheck should allow")
    require.True(t, precheck.OrgAllow, "org precheck should allow")
    require.True(t, precheck.UserAllow, "user precheck should allow")
    
    // 步骤3：模拟请求执行（计算credits）
    credits, err := env.MaasService.CalculateCredits(env.Ctx, CalculateInput{
        TenantID:         tenant.ID,
        CanonicalName:    "gpt-4",
        PromptTokens:     1000,
        CompletionTokens: 500,
    })
    require.NoError(t, err)
    require.Greater(t, credits, int64(0))
    
    // 步骤4：三级扣费
    requestID := "integration-req-001"
    deducted, err := env.MaasService.DeductCreditsWithDetail(
        env.Ctx, tenant.ID, user.Username, requestID, credits, nil,
    )
    require.NoError(t, err)
    assert.Equal(t, credits, deducted)
    
    // 步骤5：验证三级余额一致
    consistency := env.VerifyThreeTierConsistency(tenant.ID, user.Username, requestID)
    assert.True(t, consistency.Valid, "three-tier deduction should be consistent")
    assert.Equal(t, credits, consistency.TenantDeducted)
    assert.Equal(t, credits, consistency.OrgDeducted)
    assert.Equal(t, credits, consistency.UserDeducted)
    
    // 步骤6：验证再次预检（余额应该减少）
    precheckAfter := env.MaasService.PreCheckAll(env.Ctx, tenant.ID, user.Username, 1000)
    // org/user余额应该减少了，但仍在允许范围
    assert.True(t, precheckAfter.UserAllow)
}

// TestIntegration_QuotaExhaustion 配额耗尽场景
//
// 场景：
// 1. 用户余额设置为100
// 2. 第一次请求消耗50（成功）
// 3. 第二次请求消耗60（预检拒绝）
func TestIntegration_QuotaExhaustion(t *testing.T) {
    if testing.Short() {
        t.Skip("integration test requires real database")
    }
    
    env := setupIntegrationEnv(t)
    defer env.Cleanup()
    
    tenant := env.CreateTenant("quota-exhaustion-tenant")
    org := env.CreateOrg(tenant, "quota-exhaustion-org", 
        OrgQuota{Balance: 10000, Limit: 5000, Policy: "warn"})
    user := env.CreateUser(tenant, org, "quota-exhaustion-user",
        UserQuota{Balance: 100, Limit: 0, Policy: "block"})  // 余额100，无信用额度
    
    // 第一次请求：50 credits
    precheck1 := env.MaasService.PreCheckAll(env.Ctx, tenant.ID, user.Username, 50)
    require.True(t, precheck1.UserAllow, "first request should pass precheck")
    
    _, err := env.MaasService.DeductCreditsWithDetail(
        env.Ctx, tenant.ID, user.Username, "exhaust-req-1", 50, nil,
    )
    require.NoError(t, err)
    
    // 第二次请求：60 credits（余额只剩50）
    precheck2 := env.MaasService.PreCheckAll(env.Ctx, tenant.ID, user.Username, 60)
    require.False(t, precheck2.UserAllow, "second request should fail precheck")
    assert.Contains(t, precheck2.UserReason, "over credit limit")
    
    // 尝试扣费（应该不会到这一步，但验证预检有效）
    // 注：在真实系统中，预检失败后不会进入扣费流程
}

// TestIntegration_OrgSharedByMultipleUsers 组织配额被多用户共享
//
// 场景：
// 1. 组织余额1000
// 2. 用户A消耗600
// 3. 用户B消耗500（组织余额不足，拒绝）
func TestIntegration_OrgSharedByMultipleUsers(t *testing.T) {
    if testing.Short() {
        t.Skip("integration test requires real database")
    }
    
    env := setupIntegrationEnv(t)
    defer env.Cleanup()
    
    tenant := env.CreateTenant("shared-org-tenant")
    org := env.CreateOrg(tenant, "shared-org", 
        OrgQuota{Balance: 1000, Limit: 0, Policy: "block"})  // 组织余额1000，无信用
    
    userA := env.CreateUser(tenant, org, "user-a",
        UserQuota{Balance: 10000, Limit: 5000, Policy: "warn"})  // 用户A余额充足
    userB := env.CreateUser(tenant, org, "user-b",
        UserQuota{Balance: 10000, Limit: 5000, Policy: "warn"})  // 用户B余额充足
    
    // 用户A消耗600（成功）
    _, err := env.MaasService.DeductCreditsWithDetail(
        env.Ctx, tenant.ID, userA.Username, "shared-req-a", 600, nil,
    )
    require.NoError(t, err)
    
    // 验证组织余额剩400
    orgBalance := env.GetOrgBalance(org.ID)
    assert.Equal(t, int64(400), orgBalance)
    
    // 用户B尝试消耗500（预检应拒绝）
    precheckB := env.MaasService.PreCheckAll(env.Ctx, tenant.ID, userB.Username, 500)
    require.False(t, precheckB.OrgAllow, "org quota exhausted, should reject user B")
    assert.Contains(t, precheckB.OrgReason, "over credit limit")
}
```

---

## 四、性能测试方案（P1）

### 4.1 基准测试

#### 文件：`maas/deduct_benchmark_test.go`

```go
package maas

import (
    "context"
    "fmt"
    "testing"
)

// BenchmarkDeductCredits_TenantOnly 租户级扣费基准（现有实现）
func BenchmarkDeductCredits_TenantOnly(b *testing.B) {
    pool := setupBenchmarkDB(b)
    svc := NewService(pool)
    tenantID := setupBenchmarkTenant(b, pool, 1000000)
    
    b.ResetTimer()
    for i := 0; i < b.N; i++ {
        requestID := fmt.Sprintf("bench-req-%d", i)
        _, _ = svc.DeductCreditsWithDetail(
            context.Background(),
            tenantID, "", requestID, 100, nil,
        )
    }
    // 预期：~15ms P95
}

// BenchmarkDeductCredits_ThreeTier 三级扣费基准（新实现）
func BenchmarkDeductCredits_ThreeTier(b *testing.B) {
    pool := setupBenchmarkDB(b)
    svc := NewService(pool)
    tenantID, ownerUser := setupBenchmarkThreeTier(b, pool, 
        1000000, 500000, 100000,
    )
    
    b.ResetTimer()
    for i := 0; i < b.N; i++ {
        requestID := fmt.Sprintf("bench-3tier-req-%d", i)
        _, _ = svc.DeductCreditsWithDetail(
            context.Background(),
            tenantID, ownerUser, requestID, 100, nil,
        )
    }
    // 目标：~25ms P95（+10ms可接受）
}

// BenchmarkDeductCredits_Concurrent 并发扣费基准
func BenchmarkDeductCredits_Concurrent(b *testing.B) {
    pool := setupBenchmarkDB(b)
    svc := NewService(pool)
    tenantID, ownerUser := setupBenchmarkThreeTier(b, pool, 
        10000000, 5000000, 1000000,  // 足够大的余额
    )
    
    b.ResetTimer()
    b.RunParallel(func(pb *testing.PB) {
        i := 0
        for pb.Next() {
            requestID := fmt.Sprintf("bench-concurrent-%d", i)
            _, _ = svc.DeductCreditsWithDetail(
                context.Background(),
                tenantID, ownerUser, requestID, 100, nil,
            )
            i++
        }
    })
    // 目标：QPS > 100 on 4-core machine
}
```

### 4.2 负载测试目标

| 场景 | 并发数 | 目标QPS | 目标延迟P95 | 成功率 |
|------|--------|---------|------------|--------|
| 租户级扣费（现有） | 100 | 500 | 15ms | >99.9% |
| 三级扣费（新增） | 100 | 400 | 25ms | >99.9% |
| 高并发同用户 | 50 | 200 | 50ms | >99.5% |
| 混合场景 | 200 | 600 | 40ms | >99.8% |

---

## 五、故障注入测试方案（P1）

### 5.1 故障场景清单

```go
// TestFaultInjection_DatabaseConnectionLost 数据库连接失败
func TestFaultInjection_DatabaseConnectionLost(t *testing.T) {
    // 场景：扣费过程中数据库连接断开
    // 预期：fail-open（如果在事务前）或全部回滚（如果在事务中）
}

// TestFaultInjection_TransactionTimeout 事务超时
func TestFaultInjection_TransactionTimeout(t *testing.T) {
    // 场景：扣费事务执行超过5秒
    // 预期：事务回滚，三级余额都不变
}

// TestFaultInjection_PartialNetworkFailure 部分网络故障
func TestFaultInjection_PartialNetworkFailure(t *testing.T) {
    // 场景：扣费到一半时网络抖动
    // 预期：依赖数据库事务保证原子性
}

// TestFaultInjection_HighLockContention 极高锁竞争
func TestFaultInjection_HighLockContention(t *testing.T) {
    // 场景：1000个并发请求争夺同一用户钱包
    // 预期：串行化执行，无死锁，全部最终成功
}
```

---

## 六、实施计划

### 6.1 阶段1：P0测试（三级扣费上线前）

**时间：** 2人天

| 任务 | 负责人 | 交付物 | 验收标准 |
|------|-------|--------|---------|
| 三级扣费单元测试 | Dev | `deduct_three_tier_test.go` | 8个测试全部通过 |
| 三级扣费集成测试 | Dev | `integration_three_tier_test.go` | 4个场景全部通过 |
| 一致性验证查询 | Dev | SQL查询脚本 | 能检测不一致 |
| CI集成 | DevOps | GitHub Actions配置 | PR必须绿 |

**优先级：**
1. ✅ 基本扣费逻辑测试（TestDeductThreeTier_AllLevelsSuccess）
2. ✅ 幂等性测试（TestDeductThreeTier_Idempotency）
3. ✅ 事务原子性测试（TestDeductThreeTier_AtomicRollback）
4. ✅ 并发安全测试（TestDeductThreeTier_ConcurrentSameUser）

### 6.2 阶段2：P1测试（上线后1周内）

**时间：** 1.5人天

| 任务 | 负责人 | 交付物 | 验收标准 |
|------|-------|--------|---------|
| 性能基准测试 | Dev | Benchmark结果报告 | P95<25ms |
| 端到端流程测试 | QA | E2E测试套件 | 覆盖5个用户故事 |
| 负载测试 | SRE | k6脚本 + 报告 | 达到目标QPS |

### 6.3 阶段3：P2测试（上线后1月内）

**时间：** 1人天

| 任务 | 负责人 | 交付物 | 验收标准 |
|------|-------|--------|---------|
| 故障注入测试 | SRE | Chaos测试套件 | 通过5种故障场景 |
| 压力测试 | SRE | 压测报告 | 找到系统极限 |
| 长时间稳定性测试 | SRE | 24小时运行报告 | 无内存泄漏 |

---

## 七、测试数据管理

### 7.1 测试数据隔离

```sql
-- 测试租户命名规范
CREATE TABLE tenants (
    code VARCHAR(64) PRIMARY KEY,
    ...
);

-- 测试数据必须以test-/bench-/integration-前缀
-- 生产数据绝不使用这些前缀

-- 清理脚本（CI每次运行后）
DELETE FROM tenants WHERE code LIKE 'test-%';
DELETE FROM tenants WHERE code LIKE 'bench-%';
DELETE FROM tenants WHERE code LIKE 'integration-%';
```

### 7.2 测试数据库环境

| 环境 | 用途 | 数据库 | 清理策略 |
|------|------|--------|---------|
| Local | 开发自测 | Docker PG17 | 手动 |
| CI | PR门禁 | 临时容器 | 自动销毁 |
| Staging | 集成测试 | 独立PG实例 | 每日清理 |
| Load Test | 性能测试 | 生产级配置 | 测试后清理 |

---

## 八、成功标准

### 8.1 测试覆盖率目标

| 维度 | 目标 | 当前 | 差距 |
|------|------|------|------|
| 单元测试行覆盖率 | >80% | ~65% | -15% |
| 单元测试分支覆盖率 | >70% | ~55% | -15% |
| 集成测试场景数 | ≥10 | 0（全跳过） | -10 |
| 性能基准建立 | 100% | 0% | -100% |

### 8.2 质量门禁

**PR合并条件：**
- [ ] 所有单元测试通过
- [ ] 新增代码行覆盖率≥80%
- [ ] 集成测试（如果修改核心逻辑）通过
- [ ] 性能基准无退化（P95延迟+20%以内）

**上线条件：**
- [ ] P0测试100%通过
- [ ] 灰度环境运行24小时无异常
- [ ] 一致性验证查询返回空集
- [ ] 监控指标正常（无异常峰值）

---

## 九、风险与缓解

### 9.1 测试实施风险

| 风险 | 影响 | 概率 | 缓解措施 |
|------|------|------|---------|
| 测试数据污染生产 | 🔴 高 | 🟡 中 | 强制前缀命名 + 环境隔离 |
| 集成测试不稳定 | 🟡 中 | 🟢 低 | 重试机制 + 超时保护 |
| 性能测试影响生产 | 🔴 高 | 🟢 低 | 独立环境 + 流量隔离 |
| 测试覆盖不足 | 🟡 中 | 🟡 中 | CodeCov报告 + 人工Review |

---

## 十、附录

### A. 测试工具清单

```bash
# 单元测试
go test ./maas/... -v -count=1

# 覆盖率报告
go test ./maas/... -coverprofile=coverage.out
go tool cover -html=coverage.out

# 基准测试
go test ./maas/... -bench=. -benchmem

# 竞争检测
go test ./maas/... -race

# 集成测试（需要TEST_DATABASE_URL）
export TEST_DATABASE_URL="postgres://..."
go test ./maas/... -v -tags=integration

# 负载测试（k6）
k6 run scripts/loadtest/quota-deduction.js
```

### B. CI配置示例

```yaml
# .github/workflows/quota-tests.yml
name: Quota Tests

on: [pull_request]

jobs:
  unit-tests:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:17
        env:
          POSTGRES_PASSWORD: test
        options: >-
          --health-cmd pg_isready
          --health-interval 10s
    steps:
      - uses: actions/checkout@v3
      - uses: actions/setup-go@v4
        with:
          go-version: '1.21'
      - name: Run Unit Tests
        env:
          TEST_DATABASE_URL: postgres://postgres:test@localhost/testdb
        run: |
          go test ./maas/... -v -count=1 -coverprofile=coverage.out
      - name: Upload Coverage
        uses: codecov/codecov-action@v3
        with:
          files: ./coverage.out
  
  integration-tests:
    runs-on: ubuntu-latest
    needs: unit-tests
    # ...
```

---

**维护责任人：** QA Team + Platform Team  
**审批人：** Tech Lead  
**预计工作量：** 4.5人天（P0+P1+P2）  
**实施时间表：** 与三级扣费功能同步开发
