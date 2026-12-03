# 三级钱包扣费实现设计方案

**文档版本：** v1.0  
**创建日期：** 2026-12-02  
**状态：** 设计方案（待评审）  
**优先级：** P0  

---

## 一、问题陈述

### 1.1 当前状态

**已实现：**
- ✅ 三级预检（tenant/org/user）完整实现 (`maas/tiered_balance_precheck.go`)
- ✅ 预检在请求前执行，任一级 block 即拒绝请求
- ✅ 租户级扣费完整实现 (`maas/deduct_credits.go`)

**缺失：**
- ❌ 组织钱包（`org_credit_wallets`）余额从不被扣减
- ❌ 用户钱包（`user_credit_wallets`）余额从不被扣减

### 1.2 影响

```
时间 T0: 用户钱包余额 = 1000
  ↓
请求1 (100 credits): 预检通过 (1000 >= 100)
  ↓
扣费: 只扣租户钱包，用户钱包仍为 1000 ❌
  ↓
请求2 (100 credits): 预检通过 (1000 >= 100) ❌ 应该是 900
  ↓
...持续N次后...
  ↓
用户钱包余额仍显示 1000，但实际已消费 N*100 credits
```

**后果：**
1. 组织/用户层配额预检逐渐失效（余额永不下降）
2. 只能依赖信用额度（credit_limit）阻断，无法实现真实余额控制
3. 组织/用户实际消费无法准确统计
4. 账单与钱包余额不一致

---

## 二、设计目标

### 2.1 功能目标

1. **三级扣费原子性**：同一事务内扣减 tenant/org/user 三级钱包
2. **审计完整性**：每级扣费独立记录 `credit_ledger` 流水
3. **向后兼容**：不破坏现有租户级扣费逻辑
4. **Fail-safe**：org/user 不存在时优雅降级

### 2.2 非功能目标

1. **性能**：单次扣费延迟 < 50ms（P95）
2. **并发安全**：使用行级锁防止超卖
3. **幂等性**：request_id 去重机制保持有效
4. **可观测**：结构化日志记录三级扣费详情

---

##三、数据模型分析

### 3.1 现有表结构

#### credit_ledger (已有 owner_user 列)

```sql
CREATE TABLE credit_ledger (
    id BIGSERIAL PRIMARY KEY,
    tenant_id VARCHAR(64) NOT NULL,
    owner_user VARCHAR(128) NOT NULL DEFAULT '',  -- ✅ 已存在
    entry_type VARCHAR(32) NOT NULL,  -- consume/topup/refund/adjust
    amount BIGINT NOT NULL,           -- 负数=扣减
    balance_after BIGINT NOT NULL,    -- 操作后余额
    ref_type VARCHAR(32),             -- 'request'/'subscription'/...
    ref_id VARCHAR(128),              -- request_id/subscription_id
    pool VARCHAR(32),                 -- subscription_quota/granted/purchased
    campaign_id BIGINT,
    detail JSONB NOT NULL DEFAULT '{}',
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

**关键观察：**
- ✅ `owner_user` 列已存在（migration 935）
- ✅ 已有索引：`(tenant_id, owner_user, created_at DESC)`
- ✅ 支持 `pool` 字段区分来源

#### org_credit_wallets / user_credit_wallets

```sql
CREATE TABLE org_credit_wallets (
    org_id INT PRIMARY KEY,
    tenant_id VARCHAR(64) NOT NULL,
    balance_credits BIGINT NOT NULL DEFAULT 0,
    locked_credits BIGINT NOT NULL DEFAULT 0,
    credit_limit_credits BIGINT DEFAULT NULL,
    credit_policy VARCHAR(8) NOT NULL DEFAULT 'warn',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE user_credit_wallets (
    user_id INT PRIMARY KEY,
    tenant_id VARCHAR(64) NOT NULL,
    balance_credits BIGINT NOT NULL DEFAULT 0,
    locked_credits BIGINT NOT NULL DEFAULT 0,
    credit_limit_credits BIGINT DEFAULT NULL,
    credit_policy VARCHAR(8) NOT NULL DEFAULT 'warn',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

**关键观察：**
- ✅ 结构与 `tenant_credit_wallets` 对齐
- ✅ 有 `balance_credits` 可直接扣减
- ⚠️ 无 `granted_balance`/`purchased_balance` 分量（简化设计）

---

## 四、核心设计

### 4.1 扣费流程设计

#### 4.1.1 事务边界

```
BEGIN TRANSACTION
  ├─ 1. 幂等性检查 (pg_advisory_xact_lock)
  ├─ 2. 解析 ownerUser → (user_id, org_id)
  ├─ 3. 扣减租户钱包 (现有逻辑)
  │    ├─ 订阅配额
  │    ├─ 赠送余额
  │    └─ 购买余额
  ├─ 4. 扣减组织钱包 (新增，if org_id > 0)
  │    └─ balance_credits -= credits
  ├─ 5. 扣减用户钱包 (新增，if user_id > 0)
  │    └─ balance_credits -= credits
  ├─ 6. 写 credit_ledger (3条流水)
  │    ├─ tenant entry (现有)
  │    ├─ org entry (新增)
  │    └─ user entry (新增)
  └─ 7. 更新消费桶 (现有)
COMMIT
```

#### 4.1.2 Ledger 条目设计

**方案A：每级独立条目（推荐）**

```json
// 租户级条目（现有）
{
  "tenant_id": "tenant_123",
  "owner_user": "user@example.com",
  "entry_type": "consume",
  "amount": -100,
  "balance_after": 900,
  "ref_type": "request",
  "ref_id": "req_abc123",
  "pool": "purchased",
  "wallet_level": "tenant"  // 新增字段（或通过 detail）
}

// 组织级条目（新增）
{
  "tenant_id": "tenant_123",
  "owner_user": "user@example.com",
  "entry_type": "consume",
  "amount": -100,
  "balance_after": 500,
  "ref_type": "request",
  "ref_id": "req_abc123",
  "pool": "org_wallet",     // 新增 pool 类型
  "wallet_level": "org",
  "note": "org_id:456"       // 组织ID
}

// 用户级条目（新增）
{
  "tenant_id": "tenant_123",
  "owner_user": "user@example.com",
  "entry_type": "consume",
  "amount": -100,
  "balance_after": 200,
  "ref_type": "request",
  "ref_id": "req_abc123",
  "pool": "user_wallet",    // 新增 pool 类型
  "wallet_level": "user",
  "note": "user_id:789"      // 用户ID
}
```

**优点：**
- ✅ 清晰的审计链路（每级独立查询）
- ✅ 易于实现组织/用户级账单统计
- ✅ 易于调试（三条记录独立可见）

**缺点：**
- ⚠️ 每次扣费写3条记录（性能影响约+50%）
- ⚠️ 需扩展 `pool` 枚举（'org_wallet', 'user_wallet'）

**方案B：单条目聚合（备选）**

```json
{
  "tenant_id": "tenant_123",
  "owner_user": "user@example.com",
  "entry_type": "consume",
  "amount": -100,
  "ref_type": "request",
  "ref_id": "req_abc123",
  "detail": {
    "tenant_balance_after": 900,
    "org_id": 456,
    "org_balance_after": 500,
    "user_id": 789,
    "user_balance_after": 200
  }
}
```

**优点：**
- ✅ 单条记录，写入性能更优
- ✅ 不扩展 pool 枚举

**缺点：**
- ❌ 组织/用户级查询需解析 JSONB（慢）
- ❌ 审计链路不清晰
- ❌ 与现有模式不一致（订阅/赠送/购买是分开的）

**🎯 推荐方案A** - 与现有模式一致，审计性更好

---

### 4.2 API 设计

#### 4.2.1 扩展现有方法

```go
// 现有签名（保持不变）
func (s *Service) DeductCreditsWithDetail(
    ctx context.Context,
    tenantID, ownerUser, requestID string,
    credits int64,
    detail []byte,
) (int64, error)

// 内部实现改为：
// 1. 调用 resolveUserOrg(ownerUser) 获取 (userID, orgID)
// 2. 调用新的内部方法 deductThreeTier()
```

#### 4.2.2 新增内部方法

```go
// 三级扣费内部实现（不导出）
func (s *Service) deductThreeTier(
    ctx context.Context,
    tx pgx.Tx,
    tenantID string,
    userID, orgID int,
    ownerUser, requestID string,
    credits int64,
    detail []byte,
) error {
    // 1. 扣减租户钱包（现有逻辑）
    // 2. 扣减组织钱包（if orgID > 0）
    // 3. 扣减用户钱包（if userID > 0）
    // 4. 写3条 ledger 记录
}
```

---

### 4.3 并发控制

#### 4.3.1 锁顺序（防止死锁）

```
固定顺序：tenant → org → user

UPDATE tenant_credit_wallets ... FOR UPDATE;  -- 锁1
UPDATE org_credit_wallets ... FOR UPDATE;     -- 锁2
UPDATE user_credit_wallets ... FOR UPDATE;    -- 锁3
```

#### 4.3.2 Fail-safe 策略

```go
// 组织钱包不存在 → 跳过（不报错）
_, err := tx.Exec(ctx, `
    UPDATE org_credit_wallets
    SET balance_credits = balance_credits - $1
    WHERE org_id = $2
`, credits, orgID)
// 如果 org_id 不存在，RowsAffected() = 0，但不返回错误

// 只在写 ledger 时检查：如果 UPDATE 返回 0 行，说明钱包不存在
// 此时不写该级的 ledger 记录
```

---

## 五、实现计划

### 5.1 阶段1：核心扣费逻辑（1人天）

**文件修改：**
- `maas/deduct_credits.go`
  - 新增 `deductThreeTier()` 内部方法
  - 修改 `DeductCreditsWithDetail()` 调用新方法

**变更内容：**
```go
func (s *Service) DeductCreditsWithDetail(...) {
    // ... 现有幂等性检查 ...
    
    // 新增：解析 ownerUser
    userID, orgID := 0, 0
    if ownerUser != "" {
        userID, orgID, _ = s.resolveUserOrg(ctx, ownerUser)
        // 解析失败不报错，继续只扣租户级
    }
    
    // 调用三级扣费
    return s.deductThreeTier(ctx, tx, tenantID, userID, orgID, 
                             ownerUser, requestID, credits, detail)
}

func (s *Service) deductThreeTier(...) error {
    // 1. 租户级扣费（现有逻辑完整保留）
    tenantConsumed := s.deductTenantWallet(...)
    
    // 2. 组织级扣费（新增）
    if orgID > 0 {
        orgBalance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
        if err == nil {  // 成功扣减
            s.writeLedger(ctx, tx, tenantID, ownerUser, -credits, 
                         orgBalance, "org_wallet", fmt.Sprintf("org_id:%d", orgID))
        }
    }
    
    // 3. 用户级扣费（新增）
    if userID > 0 {
        userBalance, err := s.deductUserWallet(ctx, tx, userID, credits)
        if err == nil {  // 成功扣减
            s.writeLedger(ctx, tx, tenantID, ownerUser, -credits, 
                         userBalance, "user_wallet", fmt.Sprintf("user_id:%d", userID))
        }
    }
    
    return nil
}
```

### 5.2 阶段2：测试（0.5人天）

**单元测试：**
- `TestDeductThreeTier_AllLevels` - 三级都存在
- `TestDeductThreeTier_OrgOnly` - 只有租户+组织
- `TestDeductThreeTier_TenantOnly` - 只有租户（向后兼容）
- `TestDeductThreeTier_Idempotency` - 幂等性保持
- `TestDeductThreeTier_Concurrency` - 并发安全

**集成测试：**
- 完整流程：预检 → 扣费 → 验证三级余额

### 5.3 阶段3：迁移与部署（0.5人天）

**数据迁移：**
```sql
-- 无需 schema 迁移（表结构已存在）
-- 仅需代码部署

-- 可选：初始化现有用户/组织钱包余额
-- （如果业务需要追溯历史消费）
```

**部署检查清单：**
- [ ] 在测试环境验证三级扣费
- [ ] 验证 ledger 记录正确性
- [ ] 性能测试（扣费延迟 P95 < 50ms）
- [ ] 灰度发布（先 10% 流量）
- [ ] 监控三级钱包余额变化

---

## 六、风险与缓解

### 6.1 性能风险

**风险：** 每次扣费多2次 UPDATE + 2次 INSERT，延迟增加

**缓解：**
- 所有操作在同一事务内（无额外网络往返）
- org/user 钱包表数据量小（只有活跃用户）
- 使用主键 UPDATE（索引扫描，快速）

**基准测试目标：**
- 现有扣费延迟：~15ms (P95)
- 三级扣费延迟：<25ms (P95)（+10ms 可接受）

### 6.2 锁竞争风险

**风险：** 高频用户的 user_credit_wallets 行锁竞争

**缓解：**
- 锁持有时间短（单个 UPDATE + INSERT）
- 使用 `FOR UPDATE` 而非 advisory lock（更轻量）
- 监控锁等待指标

### 6.3 数据一致性风险

**风险：** 三级钱包余额不一致（如：租户扣了，组织没扣）

**缓解：**
- 单一事务保证原子性
- 任一级失败则全部回滚
- 添加一致性检查查询（监控用）：
  ```sql
  -- 检查：用户总消费 <= 租户总消费
  SELECT tenant_id, 
         SUM(CASE WHEN pool='user_wallet' THEN -amount ELSE 0 END) as user_total,
         SUM(CASE WHEN pool IN ('purchased','granted','subscription_quota') THEN -amount ELSE 0 END) as tenant_total
  FROM credit_ledger
  GROUP BY tenant_id
  HAVING user_total > tenant_total;  -- 应为空集
  ```

### 6.4 向后兼容风险

**风险：** 破坏现有只依赖租户级扣费的逻辑

**缓解：**
- `ownerUser` 为空时，只扣租户级（完全向后兼容）
- 现有 API 签名不变
- 渐进式迁移：先部署代码，再逐步传入 ownerUser

---

## 七、监控与告警

### 7.1 新增指标

```
# Prometheus Metrics

# 三级扣费成功率
maas_deduct_credits_success_total{level="tenant|org|user"}

# 三级扣费延迟
maas_deduct_credits_duration_seconds{level="tenant|org|user"}

# 钱包不存在计数（skip 情况）
maas_wallet_not_found_total{level="org|user"}

# 余额一致性检查
maas_wallet_balance_consistency_errors_total
```

### 7.2 告警规则

```yaml
# 组织/用户扣费失败率过高
- alert: ThreeTierDeductionFailureRateHigh
  expr: |
    rate(maas_deduct_credits_success_total{level="org",status="error"}[5m])
    / rate(maas_deduct_credits_success_total{level="org"}[5m]) > 0.01
  for: 5m
  annotations:
    summary: "组织级扣费失败率超过1%"

# 扣费延迟过高
- alert: DeductionLatencyHigh
  expr: |
    histogram_quantile(0.95, 
      rate(maas_deduct_credits_duration_seconds_bucket[5m])) > 0.05
  for: 5m
  annotations:
    summary: "扣费P95延迟超过50ms"
```

---

## 八、成功标准

### 8.1 功能验收

- [ ] 三级钱包余额正确扣减
- [ ] credit_ledger 包含三级记录
- [ ] 幂等性保持（同一 request_id 不重复扣费）
- [ ] ownerUser 为空时降级到租户级（向后兼容）

### 8.2 性能验收

- [ ] 扣费延迟 P95 < 50ms
- [ ] 扣费成功率 > 99.9%
- [ ] 无死锁事件

### 8.3 业务验收

- [ ] 组织配额预检开始生效（余额会下降）
- [ ] 用户配额预检开始生效（余额会下降）
- [ ] 组织/用户级账单统计准确

---

## 九、后续优化方向

### 9.1 短期（1-2周）

1. **动态钱包初始化**
   - 现状：org/user 钱包需手动创建
   - 优化：首次扣费时自动创建（UPSERT 模式）

2. **批量扣费优化**
   - 现状：每次请求单独扣费
   - 优化：同一用户的批量请求合并扣费（降低锁竞争）

### 9.2 中期（1-2月）

1. **分级扣费策略**
   - 现状：三级扣费金额相同
   - 扩展：支持分摊比例（如：租户50%，组织30%，用户20%）

2. **预扣费机制**
   - 现状：请求完成后异步扣费
   - 优化：预检时预扣 → 请求完成后结算差额

### 9.3 长期（3-6月）

1. **读写分离**
   - 扣费写入 replica
   - 预检读取 primary（强一致性）

2. **分布式事务**
   - 支持跨数据库的三级钱包（如：租户在主库，用户在分库）

---

## 十、附录

### A. 代码示例（伪代码）

```go
func (s *Service) deductOrgWallet(ctx context.Context, tx pgx.Tx, orgID int, credits int64) (balanceAfter int64, err error) {
    err = tx.QueryRow(ctx, `
        UPDATE org_credit_wallets
        SET balance_credits = balance_credits - $1,
            updated_at = now()
        WHERE org_id = $2
        RETURNING balance_credits
    `, credits, orgID).Scan(&balanceAfter)
    
    if err == pgx.ErrNoRows {
        // 钱包不存在，优雅降级
        return 0, fmt.Errorf("org wallet not found: org_id=%d", orgID)
    }
    return balanceAfter, err
}

func (s *Service) deductUserWallet(ctx context.Context, tx pgx.Tx, userID int, credits int64) (balanceAfter int64, err error) {
    err = tx.QueryRow(ctx, `
        UPDATE user_credit_wallets
        SET balance_credits = balance_credits - $1,
            updated_at = now()
        WHERE user_id = $2
        RETURNING balance_credits
    `, credits, userID).Scan(&balanceAfter)
    
    if err == pgx.ErrNoRows {
        return 0, fmt.Errorf("user wallet not found: user_id=%d", userID)
    }
    return balanceAfter, err
}
```

### B. 数据一致性验证查询

```sql
-- 查询1：检查三级消费总和一致性
WITH tenant_consume AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger
    WHERE entry_type = 'consume' AND pool IN ('purchased','granted','subscription_quota')
    GROUP BY tenant_id, owner_user
),
org_consume AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger
    WHERE entry_type = 'consume' AND pool = 'org_wallet'
    GROUP BY tenant_id, owner_user
),
user_consume AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger
    WHERE entry_type = 'consume' AND pool = 'user_wallet'
    GROUP BY tenant_id, owner_user
)
SELECT 
    t.tenant_id,
    t.owner_user,
    t.total as tenant_total,
    COALESCE(o.total, 0) as org_total,
    COALESCE(u.total, 0) as user_total,
    CASE 
        WHEN t.total != COALESCE(o.total, 0) OR t.total != COALESCE(u.total, 0)
        THEN 'INCONSISTENT'
        ELSE 'OK'
    END as status
FROM tenant_consume t
LEFT JOIN org_consume o USING (tenant_id, owner_user)
LEFT JOIN user_consume u USING (tenant_id, owner_user)
WHERE t.total != COALESCE(o.total, 0) OR t.total != COALESCE(u.total, 0);

-- 查询2：检查钱包余额与 ledger 一致性
SELECT 
    w.tenant_id,
    w.balance_credits as wallet_balance,
    COALESCE(SUM(l.amount), 0) as ledger_balance,
    w.balance_credits - COALESCE(SUM(l.amount), 0) as diff
FROM tenant_credit_wallets w
LEFT JOIN credit_ledger l USING (tenant_id)
GROUP BY w.tenant_id, w.balance_credits
HAVING ABS(w.balance_credits - COALESCE(SUM(l.amount), 0)) > 1;  -- 允许1分钱误差
```

---

**审批流程：**
- [ ] 技术评审（架构师）
- [ ] 业务评审（产品经理）
- [ ] 安全评审（安全团队）
- [ ] 实施批准（CTO）

**预估工作量：** 2人天（开发1.5天 + 测试0.5天）  
**风险等级：** 🟡 中（影响核心计费逻辑）  
**实施建议：** 灰度发布，先10% → 50% → 100%
