# 三级钱包扣费实现设计方案（修订版 v2.0）

**文档版本：** v2.0（架构修订版）  
**修订日期：** 2026-12-02  
**修订原因：** 补充默认组织和组织层级支持  
**状态：** 设计方案（待评审）  
**优先级：** P0  

---

## 修订说明

**v2.0 核心变更：**

1. ✅ **支持默认组织**：每个租户有一个默认组织，用户未显式分配时使用默认组织
2. ✅ **考虑组织层级**：设计预留组织层级扩展能力（当前schema为平面结构）
3. ✅ **完善降级策略**：明确各种边界情况的处理逻辑
4. ✅ **增加Schema扩展方案**：为未来的组织层级功能提供迁移路径

**与 v1.0 的主要差异：**
- v1.0 假设用户可能无组织（org_id = NULL），设计为可选
- v2.0 明确每个用户必须有组织（通过默认组织保证三层完整）
- v2.0 预留组织层级扩展点

---

## 一、架构需求明确

### 1.1 核心约束

**约束1：三层结构必须完整**

```
租户 (Tenant)
  └── 组织 (Organization) [必须存在，每租户至少有默认组织]
        └── 用户 (User) [必须属于某个组织]
```

**约束2：默认组织机制**

每个租户必须有一个默认组织：
- 用户创建时未指定组织 → 自动分配到租户的默认组织
- 保证三层结构完整性
- 默认组织的钱包策略建议：warn（允许负债）

**约束3：组织层级扩展性**

虽然当前schema为平面结构，但设计需考虑未来支持：
```
租户
  └── 组织A (parent_org_id = NULL)
        ├── 组织B (parent_org_id = A.id)
        │     └── 用户1
        └── 组织C (parent_org_id = A.id)
              └── 用户2
```

**扣费层级决策（当支持层级时）：**
- **方案A（推荐）：** 只扣用户的直接所属组织（叶子组织）
- **方案B：** 扣整条组织链（复杂度高，不推荐）

### 1.2 当前Schema状态分析

**现有表结构（迁移1003）：**

```sql
CREATE TABLE organizations (
    id INT PRIMARY KEY,
    tenant_id VARCHAR(64) NOT NULL,  -- 所属租户
    code VARCHAR(64) NOT NULL,       -- 组织代码
    name VARCHAR(256) NOT NULL,
    description TEXT,
    enabled BOOLEAN DEFAULT true,
    created_at TIMESTAMPTZ DEFAULT now(),
    updated_at TIMESTAMPTZ DEFAULT now(),
    UNIQUE (tenant_id, code)
);

CREATE TABLE users (
    id INT PRIMARY KEY,
    -- ... 其他字段 ...
    org_id INT REFERENCES organizations(id),  -- 可为NULL（v2.0需强制非NULL）
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ
);
```

**缺失的Schema元素（需要补充）：**

1. ❌ **默认组织标记** - 无 `is_default` 或 `default_org_id`
2. ❌ **组织层级** - 无 `parent_org_id`
3. ❌ **用户组织强约束** - `users.org_id` 可为NULL（应改为NOT NULL）

---

## 二、Schema扩展方案

### 2.1 迁移计划：支持默认组织

#### 迁移 1004A：添加默认组织标记

```sql
-- ============================================================
-- 迁移 1004A: 默认组织支持（三级配额制完整性保障）
-- 目的：确保每个租户至少有一个默认组织，用户必须属于某个组织
-- 日期：2026-12-02
-- 依赖：1003（organizations 表）
-- ============================================================

BEGIN;

-- 1. 为 organizations 表添加 is_default 标记
ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS is_default BOOLEAN NOT NULL DEFAULT false;

-- 2. 为每个租户创建默认组织（如果不存在）
INSERT INTO organizations (tenant_id, code, name, description, is_default, enabled)
SELECT 
    t.code as tenant_id,
    'default' as code,
    t.code || '_default_org' as name,
    'Default organization for tenant ' || t.code as description,
    true as is_default,
    true as enabled
FROM tenants t
WHERE NOT EXISTS (
    SELECT 1 FROM organizations o 
    WHERE o.tenant_id = t.code AND o.is_default = true
)
ON CONFLICT (tenant_id, code) DO NOTHING;

-- 3. 为每个默认组织创建钱包（如果不存在）
INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy)
SELECT 
    o.id,
    o.tenant_id,
    0 as balance_credits,
    0 as locked_credits,
    NULL as credit_limit_credits,  -- 无限额
    'warn' as credit_policy
FROM organizations o
WHERE o.is_default = true
  AND NOT EXISTS (
      SELECT 1 FROM org_credit_wallets w WHERE w.org_id = o.id
  );

-- 4. 为所有 org_id=NULL 的用户分配到租户的默认组织
UPDATE users u
SET org_id = (
    SELECT o.id FROM organizations o 
    WHERE o.tenant_id = u.tenant_id AND o.is_default = true
    LIMIT 1
)
WHERE u.org_id IS NULL;

-- 5. 添加唯一约束：每个租户只能有一个默认组织
CREATE UNIQUE INDEX IF NOT EXISTS idx_orgs_tenant_default
    ON organizations(tenant_id, is_default)
    WHERE is_default = true;

-- 6. 添加注释
COMMENT ON COLUMN organizations.is_default IS
  '是否为租户的默认组织（每租户唯一）；用户未显式分配时使用默认组织';

-- 7. 台账自登记
INSERT INTO public.schema_migrations (version, description)
VALUES ('1004A', 'default organization support: is_default flag + auto-create default org per tenant')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
```

#### 迁移 1004B：强制用户必须属于组织（可选，风险较高）

```sql
-- ============================================================
-- 迁移 1004B: 强制用户组织归属（三级完整性强约束）
-- 目的：users.org_id 改为 NOT NULL，保证三层结构完整
-- ⚠️ 风险：必须先执行 1004A 确保所有用户有 org_id
-- 日期：2026-12-02
-- 依赖：1004A（默认组织已创建）
-- ============================================================

BEGIN;

-- 1. 验证前置条件：所有用户都已分配组织
DO $$
DECLARE
    null_count INT;
BEGIN
    SELECT COUNT(*) INTO null_count FROM users WHERE org_id IS NULL;
    IF null_count > 0 THEN
        RAISE EXCEPTION 'Cannot add NOT NULL constraint: % users have org_id=NULL', null_count;
    END IF;
END $$;

-- 2. 添加 NOT NULL 约束
ALTER TABLE users 
ALTER COLUMN org_id SET NOT NULL;

-- 3. 添加注释
COMMENT ON COLUMN users.org_id IS
  '所属组织ID（NOT NULL，三级配额制强约束）';

-- 4. 台账自登记
INSERT INTO public.schema_migrations (version, description)
VALUES ('1004B', 'enforce users.org_id NOT NULL (three-tier integrity)')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
```

### 2.2 迁移计划：支持组织层级（未来扩展）

#### 迁移 1005：组织层级支持（预留）

```sql
-- ============================================================
-- 迁移 1005: 组织层级支持（parent_org_id）
-- 目的：支持多级组织结构
-- 状态：⏳ 预留设计，根据业务需求决定是否实施
-- ============================================================

BEGIN;

-- 1. 添加 parent_org_id 列
ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS parent_org_id INT REFERENCES organizations(id) ON DELETE RESTRICT;

-- 2. 添加层级路径缓存列（可选，性能优化）
ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS path LTREE;  -- 需要 ltree 扩展

-- 3. 添加层级约束（防止循环引用）
CREATE OR REPLACE FUNCTION check_org_hierarchy_cycle()
RETURNS TRIGGER AS $$
DECLARE
    visited_ids INT[] := ARRAY[NEW.id];
    current_id INT := NEW.parent_org_id;
BEGIN
    -- 检测循环引用
    WHILE current_id IS NOT NULL LOOP
        IF current_id = ANY(visited_ids) THEN
            RAISE EXCEPTION 'Organization hierarchy cycle detected';
        END IF;
        visited_ids := visited_ids || current_id;
        SELECT parent_org_id INTO current_id FROM organizations WHERE id = current_id;
    END LOOP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_check_org_hierarchy
    BEFORE INSERT OR UPDATE OF parent_org_id ON organizations
    FOR EACH ROW
    EXECUTE FUNCTION check_org_hierarchy_cycle();

-- 4. 索引
CREATE INDEX IF NOT EXISTS idx_orgs_parent ON organizations(parent_org_id);

-- 5. 台账自登记
INSERT INTO public.schema_migrations (version, description)
VALUES ('1005', 'organization hierarchy support (parent_org_id + cycle check)')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
```

---

## 三、扣费逻辑设计（v2.0）

### 3.1 核心流程（包含默认组织处理）

```go
func (s *Service) DeductCreditsWithDetail(
    ctx context.Context,
    tenantID, ownerUser, requestID string,
    credits int64,
    detail []byte,
) (int64, error) {
    // 1. 幂等性检查
    lockKey := fmt.Sprintf("%d:%s:%s", len(tenantID), tenantID, requestID)
    _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", hashLockKey(lockKey))
    if err != nil {
        return 0, err
    }
    
    // 检查是否已扣费
    alreadyDeducted, err := s.checkAlreadyDeducted(ctx, tx, requestID)
    if err != nil {
        return 0, err
    }
    if alreadyDeducted > 0 {
        return alreadyDeducted, nil  // 幂等返回
    }
    
    // 2. 解析用户和组织
    var userID, orgID int
    var orgExists, userExists bool
    
    if ownerUser != "" {
        userID, orgID, err = s.resolveUserOrgWithDefault(ctx, tx, tenantID, ownerUser)
        if err != nil {
            // 解析失败：降级到租户级扣费
            slog.Warn("failed to resolve user/org, degrade to tenant-level only",
                "owner_user", ownerUser, "error", err)
            userID, orgID = 0, 0
        } else {
            userExists = (userID > 0)
            orgExists = (orgID > 0)
        }
    }
    
    // 3. 三级扣费（事务内原子操作）
    return s.deductThreeTier(ctx, tx, 
        tenantID, 
        orgID, orgExists,
        userID, userExists,
        ownerUser, requestID, credits, detail)
}

// resolveUserOrgWithDefault 解析用户和组织，保证返回有效的 orgID
func (s *Service) resolveUserOrgWithDefault(
    ctx context.Context, 
    tx pgx.Tx,
    tenantID, ownerUser string,
) (userID, orgID int, err error) {
    // 查询用户及其组织
    err = tx.QueryRow(ctx, `
        SELECT u.id, COALESCE(u.org_id, default_org.id) as resolved_org_id
        FROM users u
        LEFT JOIN organizations default_org 
            ON default_org.tenant_id = u.tenant_id 
            AND default_org.is_default = true
        WHERE u.tenant_id = $1 AND u.username = $2
    `, tenantID, ownerUser).Scan(&userID, &orgID)
    
    if err == pgx.ErrNoRows {
        return 0, 0, fmt.Errorf("user not found: %s", ownerUser)
    }
    if err != nil {
        return 0, 0, err
    }
    
    // 二次验证：确保 orgID 有效
    if orgID == 0 {
        // 理论上不应该到这里（有默认组织兜底）
        slog.Warn("user has no org and no default org found",
            "tenant_id", tenantID, "owner_user", ownerUser)
        return userID, 0, nil
    }
    
    return userID, orgID, nil
}

// deductThreeTier 三级扣费核心实现
func (s *Service) deductThreeTier(
    ctx context.Context,
    tx pgx.Tx,
    tenantID string,
    orgID int, orgExists bool,
    userID int, userExists bool,
    ownerUser, requestID string,
    credits int64,
    detail []byte,
) (int64, error) {
    // 步骤1：扣减租户钱包（现有逻辑）
    tenantDeducted, err := s.deductTenantWallet(ctx, tx, tenantID, credits, detail)
    if err != nil {
        return 0, fmt.Errorf("deduct tenant wallet: %w", err)
    }
    
    // 写租户级 ledger（现有逻辑）
    if err := s.writeTenantLedger(ctx, tx, tenantID, ownerUser, requestID, 
        -credits, tenantDeducted, detail); err != nil {
        return 0, err
    }
    
    // 步骤2：扣减组织钱包（新增）
    if orgExists && orgID > 0 {
        orgBalance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
        if err != nil {
            // 组织钱包扣费失败：整体回滚
            return 0, fmt.Errorf("deduct org wallet (org_id=%d): %w", orgID, err)
        }
        
        // 写组织级 ledger
        if err := s.writeOrgLedger(ctx, tx, tenantID, ownerUser, orgID, requestID,
            -credits, orgBalance); err != nil {
            return 0, err
        }
        
        slog.Info("org wallet deducted",
            "org_id", orgID, "credits", credits, "balance_after", orgBalance)
    } else {
        slog.Debug("org wallet skipped (no org assigned or org not found)",
            "org_id", orgID, "org_exists", orgExists)
    }
    
    // 步骤3：扣减用户钱包（新增）
    if userExists && userID > 0 {
        userBalance, err := s.deductUserWallet(ctx, tx, userID, credits)
        if err != nil {
            // 用户钱包扣费失败：整体回滚
            return 0, fmt.Errorf("deduct user wallet (user_id=%d): %w", userID, err)
        }
        
        // 写用户级 ledger
        if err := s.writeUserLedger(ctx, tx, tenantID, ownerUser, userID, requestID,
            -credits, userBalance); err != nil {
            return 0, err
        }
        
        slog.Info("user wallet deducted",
            "user_id", userID, "credits", credits, "balance_after", userBalance)
    } else {
        slog.Debug("user wallet skipped (user not found)",
            "user_id", userID, "user_exists", userExists)
    }
    
    // 步骤4：更新消费桶（现有逻辑）
    if err := s.updateConsumptionBucket(ctx, tx, tenantID, credits); err != nil {
        // 消费桶更新失败不影响扣费（best-effort）
        slog.Warn("failed to update consumption bucket", "error", err)
    }
    
    return credits, nil
}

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
        // 组织钱包不存在（理论上不应该发生，因为默认组织有钱包）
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
        // 用户钱包不存在（允许，因为可能是新用户未初始化钱包）
        // 此时应该优雅降级，不阻断扣费
        slog.Warn("user wallet not found, skip user-level deduction",
            "user_id", userID)
        return 0, nil  // 返回 nil error，表示跳过但不失败
    }
    
    return balanceAfter, err
}
```

### 3.2 降级策略矩阵

| 场景 | 租户钱包 | 组织钱包 | 用户钱包 | 结果 | 处理策略 |
|------|---------|---------|---------|------|---------|
| 正常三级扣费 | ✅ 存在 | ✅ 存在 | ✅ 存在 | ✅ 三级都扣 | 标准流程 |
| 用户钱包缺失 | ✅ 存在 | ✅ 存在 | ❌ 不存在 | ⚠️ 只扣租户+组织 | Warn日志，继续 |
| 用户未分配组织 | ✅ 存在 | ✅ 默认组织 | ✅ 存在 | ✅ 使用默认组织 | 自动分配 |
| 默认组织钱包缺失 | ✅ 存在 | ❌ 不存在 | ✅ 存在 | ⚠️ 只扣租户+用户 | Warn日志，继续 |
| 用户不存在 | ✅ 存在 | ❌ N/A | ❌ N/A | ⚠️ 只扣租户 | 降级到租户级 |
| ownerUser为空 | ✅ 存在 | ❌ N/A | ❌ N/A | ⚠️ 只扣租户 | 向后兼容 |

**关键决策：**
- **用户必须有组织**（通过默认组织保证）→ 组织层永不跳过
- **用户钱包可缺失**（新用户未初始化）→ Warn + 跳过用户层
- **解析用户失败** → 降级到租户级（向后兼容）

### 3.3 组织层级扣费逻辑（预留）

当未来支持组织层级时（parent_org_id），扣费逻辑扩展：

```go
// resolveOrgChain 解析组织链（从叶子到根）
func (s *Service) resolveOrgChain(ctx context.Context, tx pgx.Tx, orgID int) ([]int, error) {
    // 递归查询组织链
    rows, err := tx.Query(ctx, `
        WITH RECURSIVE org_path AS (
            SELECT id, parent_org_id, 1 as level
            FROM organizations
            WHERE id = $1
            
            UNION ALL
            
            SELECT o.id, o.parent_org_id, op.level + 1
            FROM organizations o
            INNER JOIN org_path op ON o.id = op.parent_org_id
            WHERE op.level < 10  -- 防止意外的深层嵌套
        )
        SELECT id FROM org_path ORDER BY level ASC
    `, orgID)
    
    if err != nil {
        return nil, err
    }
    defer rows.Close()
    
    var chain []int
    for rows.Next() {
        var id int
        if err := rows.Scan(&id); err != nil {
            return nil, err
        }
        chain = append(chain, id)
    }
    
    return chain, rows.Err()
}

// deductOrgChain 扣减组织链（如果启用层级扣费）
func (s *Service) deductOrgChain(
    ctx context.Context, 
    tx pgx.Tx, 
    orgChain []int,  // [leaf_org, parent_org, root_org]
    credits int64,
) error {
    // 配置项：是否启用层级扣费
    if !s.config.EnableOrgHierarchyDeduction {
        // 只扣叶子组织（默认行为）
        if len(orgChain) > 0 {
            _, err := s.deductOrgWallet(ctx, tx, orgChain[0], credits)
            return err
        }
        return nil
    }
    
    // 层级扣费：从叶子到根逐级扣除
    for _, orgID := range orgChain {
        balance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
        if err != nil {
            return fmt.Errorf("deduct org %d in chain: %w", orgID, err)
        }
        
        slog.Info("org chain deducted",
            "org_id", orgID, "credits", credits, "balance_after", balance)
    }
    
    return nil
}
```

**层级扣费决策：**
- **推荐：只扣叶子组织**（简单，性能好）
- **可选：逐级扣费**（需要配置开关，复杂度高）

---

## 四、实施计划（修订版）

### 4.1 阶段0：Schema准备（0.5人天）

**任务：**
1. 实施迁移 1004A（默认组织支持）
2. 验证每个租户都有默认组织
3. 验证所有用户都已分配组织
4. 决策是否实施迁移 1004B（强制org_id NOT NULL）

**交付物：**
- [ ] 迁移SQL脚本
- [ ] 迁移前后数据一致性验证查询
- [ ] 回滚预案

**验收标准：**
```sql
-- 验证1：每个租户有且仅有一个默认组织
SELECT tenant_id, COUNT(*)
FROM organizations
WHERE is_default = true
GROUP BY tenant_id
HAVING COUNT(*) != 1;  -- 应为空集

-- 验证2：所有用户都有组织
SELECT COUNT(*) FROM users WHERE org_id IS NULL;  -- 应为0

-- 验证3：所有默认组织都有钱包
SELECT o.id, o.tenant_id
FROM organizations o
WHERE o.is_default = true
  AND NOT EXISTS (
      SELECT 1 FROM org_credit_wallets w WHERE w.org_id = o.id
  );  -- 应为空集
```

### 4.2 阶段1：核心扣费逻辑（1.5人天）

**任务：**
1. 实现 `resolveUserOrgWithDefault()`
2. 扩展 `deductThreeTier()` 支持默认组织
3. 实现 `deductOrgWallet()` 和 `deductUserWallet()`
4. 实现三级 ledger 写入

**变更文件：**
- `maas/deduct_credits.go`
- `maas/service.go`（新增 resolveUserOrgWithDefault）

**代码量估算：** ~300 行新增/修改

### 4.3 阶段2：测试（1人天）

**单元测试（8个）：**
1. ✅ 正常三级扣费（租户+组织+用户）
2. ✅ 使用默认组织扣费
3. ✅ 用户钱包缺失时降级
4. ✅ 幂等性
5. ✅ 事务原子性
6. ✅ 并发安全（同用户/同组织）
7. ✅ 锁顺序正确
8. ✅ 默认组织自动分配

**集成测试（5个）：**
1. ✅ 完整流程（预检→扣费→验证）
2. ✅ 默认组织场景
3. ✅ 多用户共享组织
4. ✅ 一致性验证
5. ✅ 新用户自动分配默认组织

### 4.4 阶段3：监控与部署（0.5人天）

**任务：**
1. 添加默认组织相关指标
2. 灰度发布配置
3. 生产验证查询

**新增指标：**
```go
// 默认组织使用统计
default_org_usage_total{tenant_id}

// 用户组织分布
users_per_org_distribution{is_default="true|false"}
```

**总计工作量：** 3.5人天（比v1.0增加1.5人天）

---

## 五、风险与缓解（修订版）

### 5.1 新增风险

| 风险 | 影响 | 概率 | 缓解措施 |
|------|------|------|---------|
| 默认组织创建失败 | 🔴 高 | 🟢 低 | 迁移前验证+回滚预案 |
| 用户分配到错误的默认组织 | 🟡 中 | 🟡 中 | 迁移后数据验证查询 |
| 默认组织钱包初始化遗漏 | 🔴 高 | 🟢 低 | 迁移后验证查询 |
| org_id NOT NULL约束阻塞部署 | 🔴 高 | 🟡 中 | 分两步部署（先1004A，后1004B） |
| 组织层级扩展需要重构 | 🟡 中 | 🟢 低 | 预留扩展点，向后兼容 |

### 5.2 部署策略调整

**v2.0 推荐部署流程：**

```
步骤1：迁移 1004A（默认组织）
  ├─ 在测试环境执行
  ├─ 验证数据一致性
  └─ 在生产环境执行（计划停机窗口）
  
步骤2：代码部署（灰度）
  ├─ 10% 流量（观察24小时）
  ├─ 50% 流量（观察12小时）
  └─ 100% 流量
  
步骤3：迁移 1004B（可选，org_id NOT NULL）
  ├─ 在代码稳定运行1周后
  ├─ 确认所有新用户都有 org_id
  └─ 在维护窗口执行
```

---

## 六、FAQ

### Q1: 为什么不在用户创建时自动创建钱包？

**A:** 两种策略各有优劣：

| 策略 | 优点 | 缺点 | 推荐 |
|------|------|------|------|
| 用户创建时建钱包 | 扣费时一定存在 | 大量不活跃用户浪费空间 | ⚠️ 不推荐 |
| 首次扣费时建钱包（UPSERT） | 节省空间 | 扣费逻辑复杂 | ✅ 推荐 |

**当前方案：** 用户钱包缺失时优雅降级（Warn + 跳过）

### Q2: 默认组织的钱包策略建议？

**A:** 建议配置：
- `credit_limit_credits = NULL`（无信用额度限制）
- `credit_policy = 'warn'`（允许负债）

**理由：** 默认组织是兜底机制，不应阻断请求

### Q3: 如果未来支持组织层级，扣费逻辑需要大改吗？

**A:** 不需要。当前设计已预留扩展点：

```go
// 当前：只扣叶子组织
orgID, _ := s.resolveUserOrgWithDefault(...)
s.deductOrgWallet(ctx, tx, orgID, credits)

// 未来：扩展为链式扣费（通过配置开关）
orgChain, _ := s.resolveOrgChain(ctx, tx, orgID)
s.deductOrgChain(ctx, tx, orgChain, credits)
```

### Q4: 默认组织的命名约定？

**A:** 推荐约定：
- **code**: `"default"`
- **name**: `"{tenant_code}_default_org"`
- **is_default**: `true`

每个租户的默认组织code都是"default"，通过 `(tenant_id, code)` 唯一约束保证不冲突。

---

## 七、附录

### A. 迁移验证查询集

```sql
-- 查询1：统计默认组织覆盖率
SELECT 
    COUNT(DISTINCT t.code) as total_tenants,
    COUNT(DISTINCT o.tenant_id) as tenants_with_default_org,
    COUNT(DISTINCT t.code) - COUNT(DISTINCT o.tenant_id) as missing_default_org
FROM tenants t
LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true;

-- 查询2：统计用户组织分布
SELECT 
    CASE WHEN o.is_default THEN 'default_org' ELSE 'custom_org' END as org_type,
    COUNT(*) as user_count,
    ROUND(COUNT(*)::numeric / SUM(COUNT(*)) OVER () * 100, 2) as percentage
FROM users u
LEFT JOIN organizations o ON o.id = u.org_id
GROUP BY CASE WHEN o.is_default THEN 'default_org' ELSE 'custom_org' END;

-- 查询3：检查三级钱包完整性
SELECT 
    'tenant_wallets' as wallet_type,
    COUNT(*) as count
FROM tenant_credit_wallets

UNION ALL

SELECT 
    'org_wallets_for_default_orgs',
    COUNT(*)
FROM org_credit_wallets w
INNER JOIN organizations o ON o.id = w.org_id
WHERE o.is_default = true

UNION ALL

SELECT 
    'user_wallets',
    COUNT(*)
FROM user_credit_wallets;

-- 查询4：检测孤儿数据
-- 4a. 用户的org_id指向不存在的组织
SELECT u.id, u.username, u.org_id
FROM users u
WHERE u.org_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = u.org_id);

-- 4b. 组织钱包的org_id指向不存在的组织
SELECT w.org_id
FROM org_credit_wallets w
WHERE NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = w.org_id);
```

### B. 默认组织管理API（建议）

```go
// admin/orgs.go 中新增

// POST /api/admin/tenants/{tenant_id}/default-org
// 为租户手动创建或重置默认组织
func (h *Handler) handleCreateDefaultOrg(w http.ResponseWriter, r *http.Request) {
    tenantID := mux.Vars(r)["tenant_id"]
    
    // 1. 检查是否已有默认组织
    var existingID int
    err := h.policyDB().QueryRow(r.Context(), `
        SELECT id FROM organizations 
        WHERE tenant_id = $1 AND is_default = true
    `, tenantID).Scan(&existingID)
    
    if err == nil {
        // 已存在
        writeJSON(w, http.StatusOK, map[string]any{
            "org_id": existingID,
            "message": "default organization already exists",
        })
        return
    }
    
    // 2. 创建默认组织
    var orgID int
    err = h.policyDB().QueryRow(r.Context(), `
        INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
        VALUES ($1, 'default', $1 || '_default_org', true, true)
        RETURNING id
    `, tenantID).Scan(&orgID)
    
    if err != nil {
        writeInternalWriteErr(w, "create default org failed", err)
        return
    }
    
    // 3. 创建默认组织钱包
    _, err = h.policyDB().Exec(r.Context(), `
        INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy)
        VALUES ($1, $2, 0, 'warn')
        ON CONFLICT (org_id) DO NOTHING
    `, orgID, tenantID)
    
    if err != nil {
        writeInternalWriteErr(w, "create default org wallet failed", err)
        return
    }
    
    writeJSON(w, http.StatusCreated, map[string]any{
        "org_id": orgID,
        "message": "default organization created",
    })
}
```

---

**文档修订历史：**

| 版本 | 日期 | 变更 | 作者 |
|------|------|------|------|
| v1.0 | 2026-12-02 | 初始设计 | ZCode |
| v2.0 | 2026-12-02 | 补充默认组织和组织层级支持 | ZCode |

**审批流程：**
- [ ] 技术评审（架构师）- **需重点审查默认组织机制**
- [ ] 业务评审（产品经理）- **确认组织层级需求优先级**
- [ ] 安全评审（安全团队）
- [ ] 实施批准（CTO）

**预估工作量（v2.0）：** 3.5人天（开发2.5天 + 测试1天）  
**风险等级：** 🟡 中高（涉及Schema变更 + 核心计费）  
**实施建议：** 分步部署（先Schema，后代码，最后约束）
