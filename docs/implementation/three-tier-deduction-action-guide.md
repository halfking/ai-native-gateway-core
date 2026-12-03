# 三级钱包扣费实施行动指南

**版本：** v2.0  
**更新日期：** 2026-12-02  
**状态：** 🟢 准备就绪  

---

## 快速概览

### 核心架构变更

**v1.0 → v2.0 关键差异：**

```diff
旧设计 (v1.0):
  租户 → 组织（可选）→ 用户

新设计 (v2.0):
- 租户 → 组织（必须，默认组织兜底）→ 用户
+ 每个租户自动拥有一个默认组织
+ 支持未来的组织层级扩展（parent_org_id）
```

**三个关键保证：**

1. ✅ **三层结构完整性**：每个用户必须属于某个组织（通过默认组织保证）
2. ✅ **向后兼容**：现有用户自动分配到租户的默认组织
3. ✅ **层级扩展性**：设计预留组织层级支持（parent_org_id）

---

## 实施步骤（总计3.5人天）

### 第一步：Schema准备（0.5人天）⭐️ 关键

#### 任务 1.1：执行迁移 1004A（默认组织支持）

**文件位置：** `sql/migrations/startup/1004A_default_org_support.sql`

**操作清单：**

```bash
# 1. 在测试环境执行迁移
psql $TEST_DATABASE_URL -f sql/migrations/startup/1004A_default_org_support.sql

# 2. 验证默认组织已创建
psql $TEST_DATABASE_URL -c "
SELECT tenant_id, COUNT(*) as default_org_count
FROM organizations
WHERE is_default = true
GROUP BY tenant_id
HAVING COUNT(*) != 1;
"
# 预期输出：0 rows（每个租户恰好一个默认组织）

# 3. 验证所有用户已分配组织
psql $TEST_DATABASE_URL -c "
SELECT COUNT(*) as users_without_org FROM users WHERE org_id IS NULL;
"
# 预期输出：0

# 4. 验证默认组织钱包已创建
psql $TEST_DATABASE_URL -c "
SELECT o.id, o.tenant_id, o.code
FROM organizations o
WHERE o.is_default = true
  AND NOT EXISTS (
      SELECT 1 FROM org_credit_wallets w WHERE w.org_id = o.id
  );
"
# 预期输出：0 rows
```

**回滚预案：**

```sql
-- 如果需要回滚迁移 1004A
BEGIN;
-- 1. 移除 is_default 标记
UPDATE organizations SET is_default = false WHERE is_default = true;
ALTER TABLE organizations DROP COLUMN IF EXISTS is_default;

-- 2. 恢复用户的 org_id（备份数据）
-- （需要事先备份：SELECT id, org_id INTO users_org_backup FROM users;）

-- 3. 删除默认组织（如果是本次迁移创建的）
DELETE FROM organizations WHERE code = 'default';

-- 4. 移除台账记录
DELETE FROM schema_migrations WHERE version = '1004A';
COMMIT;
```

#### 任务 1.2：（可选）执行迁移 1004B（强制 org_id NOT NULL）

**⚠️ 高风险操作，建议延后到代码稳定后执行**

```bash
# 仅在以下条件全部满足时执行：
# 1. 迁移 1004A 已运行 ✅
# 2. 所有用户都有 org_id ✅
# 3. 代码已部署并稳定运行 1 周 ✅
# 4. 计划内维护窗口 ✅

psql $PRODUCTION_DATABASE_URL -f sql/migrations/startup/1004B_enforce_org_not_null.sql
```

---

### 第二步：代码实现（2人天）

#### 任务 2.1：扩展 MaaS Service（1人天）

**文件：** `maas/service.go`

**新增方法：**

```go
// resolveUserOrgWithDefault 解析用户和组织，保证返回有效的 orgID
func (s *Service) resolveUserOrgWithDefault(
    ctx context.Context, 
    tx pgx.Tx,
    tenantID, ownerUser string,
) (userID, orgID int, err error) {
    err = tx.QueryRow(ctx, `
        SELECT 
            u.id, 
            COALESCE(u.org_id, default_org.id) as resolved_org_id
        FROM users u
        LEFT JOIN organizations default_org 
            ON default_org.tenant_id = u.tenant_id 
            AND default_org.is_default = true
        WHERE u.tenant_id = $1 AND u.username = $2
    `, tenantID, ownerUser).Scan(&userID, &orgID)
    
    if err == pgx.ErrNoRows {
        return 0, 0, fmt.Errorf("user not found: %s", ownerUser)
    }
    
    return userID, orgID, err
}
```

**修改方法：**
- `DeductCreditsWithDetail()` - 调用 `resolveUserOrgWithDefault`
- 现有的 `resolveUserOrg()` 保持不变（用于预检）

#### 任务 2.2：实现三级扣费（1人天）

**文件：** `maas/deduct_credits.go`

**新增方法：**

```go
// deductOrgWallet 扣减组织钱包
func (s *Service) deductOrgWallet(
    ctx context.Context, 
    tx pgx.Tx, 
    orgID int, 
    credits int64,
) (balanceAfter int64, err error) {
    err = tx.QueryRow(ctx, `
        UPDATE org_credit_wallets
        SET balance_credits = balance_credits - $1,
            updated_at = now()
        WHERE org_id = $2
        RETURNING balance_credits
    `, credits, orgID).Scan(&balanceAfter)
    
    if err == pgx.ErrNoRows {
        return 0, fmt.Errorf("org wallet not found: org_id=%d", orgID)
    }
    
    return balanceAfter, err
}

// deductUserWallet 扣减用户钱包
func (s *Service) deductUserWallet(
    ctx context.Context, 
    tx pgx.Tx, 
    userID int, 
    credits int64,
) (balanceAfter int64, err error) {
    err = tx.QueryRow(ctx, `
        UPDATE user_credit_wallets
        SET balance_credits = balance_credits - $1,
            updated_at = now()
        WHERE user_id = $2
        RETURNING balance_credits
    `, credits, userID).Scan(&balanceAfter)
    
    if err == pgx.ErrNoRows {
        // 用户钱包不存在：优雅降级
        slog.Warn("user wallet not found, skip user-level deduction",
            "user_id", userID)
        return 0, nil
    }
    
    return balanceAfter, err
}

// writeOrgLedger 写入组织级 ledger 记录
func (s *Service) writeOrgLedger(
    ctx context.Context,
    tx pgx.Tx,
    tenantID, ownerUser string,
    orgID int,
    requestID string,
    amount, balanceAfter int64,
) error {
    _, err := tx.Exec(ctx, `
        INSERT INTO credit_ledger_hot 
        (tenant_id, owner_user, entry_type, amount, balance_after, 
         ref_type, ref_id, pool, note, created_at)
        VALUES ($1, $2, 'consume', $3, $4, 'request', $5, 'org_wallet', $6, now())
    `, tenantID, ownerUser, amount, balanceAfter, requestID, 
       fmt.Sprintf("org_id:%d", orgID))
    
    return err
}

// writeUserLedger 写入用户级 ledger 记录
func (s *Service) writeUserLedger(
    ctx context.Context,
    tx pgx.Tx,
    tenantID, ownerUser string,
    userID int,
    requestID string,
    amount, balanceAfter int64,
) error {
    _, err := tx.Exec(ctx, `
        INSERT INTO credit_ledger_hot 
        (tenant_id, owner_user, entry_type, amount, balance_after, 
         ref_type, ref_id, pool, note, created_at)
        VALUES ($1, $2, 'consume', $3, $4, 'request', $5, 'user_wallet', $6, now())
    `, tenantID, ownerUser, amount, balanceAfter, requestID, 
       fmt.Sprintf("user_id:%d", userID))
    
    return err
}
```

**修改核心流程：**

在 `DeductCreditsWithDetail()` 中：

```go
// 旧代码：
userID, orgID, err := s.resolveUserOrg(ctx, ownerUser)

// 新代码：
userID, orgID, err := s.resolveUserOrgWithDefault(ctx, tx, tenantID, ownerUser)

// 新增：三级扣费
if orgID > 0 {
    orgBalance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
    if err != nil {
        return 0, fmt.Errorf("deduct org wallet: %w", err)
    }
    _ = s.writeOrgLedger(ctx, tx, tenantID, ownerUser, orgID, requestID, -credits, orgBalance)
}

if userID > 0 {
    userBalance, err := s.deductUserWallet(ctx, tx, userID, credits)
    if err == nil {  // 用户钱包缺失不报错
        _ = s.writeUserLedger(ctx, tx, tenantID, ownerUser, userID, requestID, -credits, userBalance)
    }
}
```

---

### 第三步：测试（1人天）

#### 任务 3.1：单元测试（0.5人天）

**文件：** `maas/deduct_three_tier_test.go`

**必须实现的8个测试：**

```go
func TestDeductThreeTier_WithDefaultOrg(t *testing.T)           // ⭐️ 新增
func TestDeductThreeTier_AllLevelsSuccess(t *testing.T)
func TestDeductThreeTier_UserWalletMissing(t *testing.T)
func TestDeductThreeTier_Idempotency(t *testing.T)
func TestDeductThreeTier_AtomicRollback(t *testing.T)
func TestDeductThreeTier_ConcurrentSameUser(t *testing.T)
func TestDeductThreeTier_ConcurrentSameOrg(t *testing.T)        // ⭐️ 新增
func TestDeductThreeTier_LockOrdering(t *testing.T)
```

**运行测试：**

```bash
# 单元测试
go test ./maas/... -v -run TestDeductThreeTier

# 预期输出：8/8 passed
```

#### 任务 3.2：集成测试（0.5人天）

**文件：** `maas/integration_three_tier_test.go`

**实现5个场景：**

```go
func TestIntegration_FullFlowWithDefaultOrg(t *testing.T)       // ⭐️ 新增
func TestIntegration_FullFlowWithCustomOrg(t *testing.T)
func TestIntegration_QuotaExhaustion(t *testing.T)
func TestIntegration_OrgSharedByMultipleUsers(t *testing.T)
func TestIntegration_ConsistencyVerification(t *testing.T)
```

**运行集成测试：**

```bash
export TEST_DATABASE_URL="postgres://..."
go test ./maas/... -v -tags=integration -run TestIntegration_

# 预期输出：5/5 passed
```

---

### 第四步：部署（灰度发布）

#### 阶段 4.1：测试环境验证

```bash
# 1. 部署到测试环境
make deploy-staging

# 2. 运行端到端测试
./scripts/e2e-test-quota.sh

# 3. 验证三级钱包余额
psql $STAGING_DB -f scripts/verify-three-tier-wallets.sql
```

#### 阶段 4.2：生产环境灰度（10% → 50% → 100%）

**Day 1: 10% 流量**

```bash
# 1. 部署代码（灰度10%）
kubectl set image deployment/llm-gateway \
  llm-gateway=llm-gateway:v2.0-three-tier \
  --canary-weight=10

# 2. 监控关键指标（24小时）
# - 扣费成功率 > 99.9%
# - 扣费延迟 P95 < 50ms
# - 错误日志无 "deduct.*wallet failed"

# 3. 验证数据一致性
psql $PROD_DB -c "
WITH tenant_total AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger_hot
    WHERE entry_type = 'consume' 
      AND pool IN ('purchased','granted','subscription_quota')
      AND created_at > NOW() - INTERVAL '24 hours'
    GROUP BY tenant_id, owner_user
),
org_total AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger_hot
    WHERE entry_type = 'consume' 
      AND pool = 'org_wallet'
      AND created_at > NOW() - INTERVAL '24 hours'
    GROUP BY tenant_id, owner_user
)
SELECT 
    t.tenant_id,
    t.owner_user,
    t.total as tenant_total,
    COALESCE(o.total, 0) as org_total,
    CASE 
        WHEN ABS(t.total - COALESCE(o.total, 0)) > 1 THEN 'INCONSISTENT'
        ELSE 'OK'
    END as status
FROM tenant_total t
LEFT JOIN org_total o USING (tenant_id, owner_user)
WHERE ABS(t.total - COALESCE(o.total, 0)) > 1;
"
# 预期输出：0 rows（一致）
```

**Day 2-3: 50% 流量**

```bash
# 1. 扩大灰度（50%）
kubectl set image deployment/llm-gateway \
  llm-gateway=llm-gateway:v2.0-three-tier \
  --canary-weight=50

# 2. 继续监控（12小时）
```

**Day 4: 100% 流量**

```bash
# 1. 全量发布
kubectl set image deployment/llm-gateway \
  llm-gateway=llm-gateway:v2.0-three-tier

# 2. 移除旧版本
kubectl delete deployment llm-gateway-old
```

---

## 验收标准

### ✅ 功能验收

```bash
# 1. 三级钱包余额正确扣减
psql $PROD_DB -c "
SELECT 
    'tenant' as level, 
    COUNT(DISTINCT tenant_id) as wallets_with_deduction
FROM credit_ledger_hot 
WHERE pool IN ('purchased','granted','subscription_quota')
  AND created_at > NOW() - INTERVAL '1 hour'

UNION ALL

SELECT 
    'org', 
    COUNT(DISTINCT SPLIT_PART(note, ':', 2)::int)
FROM credit_ledger_hot 
WHERE pool = 'org_wallet'
  AND created_at > NOW() - INTERVAL '1 hour'

UNION ALL

SELECT 
    'user', 
    COUNT(DISTINCT SPLIT_PART(note, ':', 2)::int)
FROM credit_ledger_hot 
WHERE pool = 'user_wallet'
  AND created_at > NOW() - INTERVAL '1 hour';
"
# 预期：三个level都有扣费记录

# 2. 默认组织自动分配
psql $PROD_DB -c "
SELECT COUNT(*) FROM users WHERE org_id IS NULL;
"
# 预期输出：0

# 3. 幂等性验证
# （手动触发重复扣费，验证余额不变）
```

### ✅ 性能验收

```bash
# 1. 扣费延迟 P95 < 50ms
curl "http://prometheus:9090/api/v1/query?query=histogram_quantile(0.95, rate(maas_deduct_credits_duration_seconds_bucket[5m]))"
# 预期：< 0.05

# 2. 扣费成功率 > 99.9%
curl "http://prometheus:9090/api/v1/query?query=sum(rate(maas_deduct_credits_total{status='success'}[5m])) / sum(rate(maas_deduct_credits_total[5m]))"
# 预期：> 0.999
```

### ✅ 数据一致性验收

运行一致性验证查询（见上文"Day 1: 10% 流量"部分），确保：
- 租户消费 = 组织消费 = 用户消费
- 偏差 ≤ 1 积分（允许浮点误差）

---

## 回滚预案

### 场景1：测试环境发现问题

```bash
# 立即回滚代码
git revert <commit-sha>
make deploy-staging

# 回滚Schema（如果已执行 1004B）
psql $STAGING_DB -c "
BEGIN;
ALTER TABLE users ALTER COLUMN org_id DROP NOT NULL;
DELETE FROM schema_migrations WHERE version = '1004B';
COMMIT;
"
```

### 场景2：生产环境灰度期间发现问题

```bash
# 1. 立即切换流量到旧版本
kubectl set image deployment/llm-gateway \
  llm-gateway=llm-gateway:v1.0-stable \
  --canary-weight=0

# 2. 分析日志
kubectl logs -l app=llm-gateway --tail=1000 | grep "deduct.*error"

# 3. 修复问题后重新灰度
```

### 场景3：数据一致性问题

```bash
# 1. 暂停新的三级扣费（通过feature flag）
psql $PROD_DB -c "
UPDATE feature_flags 
SET enabled = false 
WHERE flag_name = 'enable_three_tier_deduction';
"

# 2. 运行数据修复脚本
psql $PROD_DB -f scripts/fix-wallet-consistency.sql

# 3. 验证修复结果
# （运行一致性查询）

# 4. 重新启用
```

---

## 常见问题排查

### Q: 用户钱包扣费失败

**症状：**
```
ERROR: user wallet not found: user_id=123
```

**排查步骤：**
```sql
-- 1. 检查用户是否存在
SELECT id, username, org_id FROM users WHERE id = 123;

-- 2. 检查用户钱包是否存在
SELECT * FROM user_credit_wallets WHERE user_id = 123;

-- 3. 如果钱包不存在，检查是否是新用户
SELECT created_at FROM users WHERE id = 123;
```

**修复方案：**
```sql
-- 为用户创建钱包（如果缺失）
INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_policy)
SELECT u.id, u.tenant_id, 0, 'warn'
FROM users u
WHERE u.id = 123
ON CONFLICT (user_id) DO NOTHING;
```

### Q: 组织钱包扣费失败

**症状：**
```
ERROR: org wallet not found: org_id=456
```

**排查步骤：**
```sql
-- 1. 检查组织是否存在
SELECT id, tenant_id, code, is_default FROM organizations WHERE id = 456;

-- 2. 检查组织钱包是否存在
SELECT * FROM org_credit_wallets WHERE org_id = 456;

-- 3. 特别检查：是否是默认组织
SELECT o.id, o.is_default, w.org_id IS NOT NULL as has_wallet
FROM organizations o
LEFT JOIN org_credit_wallets w ON w.org_id = o.id
WHERE o.id = 456;
```

**修复方案：**
```sql
-- 为组织创建钱包（如果缺失）
INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy)
SELECT o.id, o.tenant_id, 0, 'warn'
FROM organizations o
WHERE o.id = 456
ON CONFLICT (org_id) DO NOTHING;
```

### Q: 扣费延迟突然升高

**症状：**
- P95 延迟从 15ms 升到 100ms+

**排查步骤：**
```sql
-- 1. 检查锁等待
SELECT 
    pid, 
    usename, 
    wait_event_type, 
    wait_event,
    query
FROM pg_stat_activity
WHERE wait_event_type = 'Lock'
  AND query LIKE '%credit_wallets%';

-- 2. 检查长事务
SELECT 
    pid, 
    now() - xact_start as duration, 
    state, 
    query
FROM pg_stat_activity
WHERE state = 'active'
  AND now() - xact_start > interval '5 seconds'
ORDER BY duration DESC;
```

**修复方案：**
- 检查是否有热点用户（大量并发请求）
- 考虑增加数据库连接池大小
- 分析慢查询日志

---

## 检查清单

### Schema准备阶段 ✅

- [ ] 迁移 1004A 在测试环境执行成功
- [ ] 每个租户都有默认组织（验证查询通过）
- [ ] 所有用户都有 org_id（验证查询通过）
- [ ] 所有默认组织都有钱包（验证查询通过）
- [ ] 迁移 1004A 在生产环境执行成功
- [ ] 回滚预案已准备并测试

### 代码实现阶段 ✅

- [ ] `resolveUserOrgWithDefault()` 实现完成
- [ ] `deductOrgWallet()` 实现完成
- [ ] `deductUserWallet()` 实现完成
- [ ] `writeOrgLedger()` 实现完成
- [ ] `writeUserLedger()` 实现完成
- [ ] `DeductCreditsWithDetail()` 集成三级扣费
- [ ] 代码Review通过

### 测试阶段 ✅

- [ ] 8个单元测试全部通过
- [ ] 5个集成测试全部通过
- [ ] 性能基准测试通过（P95 < 50ms）
- [ ] 并发测试通过（无死锁）
- [ ] 一致性验证查询通过

### 部署阶段 ✅

- [ ] 测试环境部署成功
- [ ] 测试环境验证通过（24小时）
- [ ] 生产环境灰度10%成功
- [ ] 灰度10%验证通过（24小时）
- [ ] 生产环境灰度50%成功
- [ ] 灰度50%验证通过（12小时）
- [ ] 生产环境全量发布成功
- [ ] 全量验证通过（48小时）

### 监控阶段 ✅

- [ ] Prometheus指标正常上报
- [ ] Grafana Dashboard数据正常
- [ ] 告警规则加载成功
- [ ] 一致性监控查询定期运行
- [ ] 无Critical告警

---

## 相关文档

| 文档 | 路径 | 用途 |
|------|------|------|
| **v2.0设计方案** | `docs/design/three-tier-wallet-deduction-design-v2.md` | 完整技术设计 |
| **v1.0设计方案** | `docs/design/three-tier-wallet-deduction-design.md` | 参考对比 |
| **系统分析** | `docs/analysis/quota-management-analysis-2026-12-02.md` | 架构全貌 |
| **监控配置** | `docs/monitoring/quota-monitoring-setup.md` | Prometheus+Grafana |
| **测试方案** | `docs/testing/quota-integration-test-plan.md` | 测试规范 |
| **总结报告** | `docs/QUOTA-SYSTEM-REVIEW-SUMMARY-2026-12-02.md` | 执行摘要 |

---

## 联系与支持

**实施团队：**
- **Backend Dev**：核心扣费逻辑实现
- **SRE**：Schema迁移 + 灰度发布
- **QA**：测试用例实现 + 验证

**紧急联系：**
- 技术问题：Platform Team
- 部署问题：SRE On-call
- 数据一致性：DBA Team

**预估时间线：**
- Schema准备：0.5天
- 代码实现：2天
- 测试：1天
- 灰度部署：4天（含观察期）
- **总计：7.5天（1.5周）**

---

**文档版本：** v2.0  
**最后更新：** 2026-12-02  
**维护者：** ZCode AI Assistant
