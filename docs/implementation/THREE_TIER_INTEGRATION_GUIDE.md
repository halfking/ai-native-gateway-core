# 三级钱包扣费集成指南

**状态：** ✅ 核心实现完成，待集成  
**日期：** 2026-12-02  
**修复人：** ZCode (批判式审计后修复)

---

## 📋 修复摘要

### 发现的问题（批判式审计）

1. **致命缺陷：** `deductTenantWalletWithDetail` 返回 TODO 错误，租户层扣费未实现
2. **架构缺陷：** 缺少公共接口，无法从外部调用
3. **访问错误：** `pool()` 方法试图访问不存在的 `s.db` 字段

### 修复内容

#### 1. 实现了租户钱包扣费逻辑
```go
// 新增方法：在事务内扣减租户钱包
func (s *Service) deductTenantWalletInTx(
    ctx context.Context,
    tx pgx.Tx,
    tenantID, ownerUser, requestID string,
    credits int64,
    detail []byte,
) (deducted int64, err error)
```

**功能：**
- 从现有 `DeductCreditsWithDetail` 中提取的完整租户扣费逻辑
- 订阅配额 → 赠送余额 → 购买余额（三级扣费）
- 写入租户级 ledger 记录
- 更新 balance_credits 派生列
- 更新消费分桶（maas_credit_consumption_buckets）

#### 2. 创建了公共接口
```go
// 公共接口：三级钱包扣费
func (s *Service) DeductCreditsThreeTier(
    ctx context.Context,
    tenantID, ownerUser, requestID string,
    credits int64,
    detail []byte,
) (int64, error)
```

**功能：**
- 完整的事务管理（开启、提交、回滚）
- 幂等性检查（与现有逻辑一致）
- 解析用户和组织（使用默认组织兜底）
- 三级钱包原子扣费（tenant → org → user）
- 三级 ledger 记录

#### 3. 修复了辅助方法
```go
// 修复前：返回不存在的 s.db
func (s *Service) pool() *pgxpool.Pool {
    return s.db  // ❌ 错误：Service 没有 db 字段
}

// 修复后：直接使用 s.pool
func (s *Service) GetOrgBalance(ctx context.Context, orgID int) (int64, error) {
    err := s.pool.QueryRow(ctx, ...)  // ✅ 正确
}
```

---

## 🔌 集成方式

### 方式1：直接替换现有调用（推荐用于新功能）

```go
// 替换前
deducted, err := maasService.DeductCreditsWithDetail(
    ctx, tenantID, ownerUser, requestID, credits, detail)

// 替换后
deducted, err := maasService.DeductCreditsThreeTier(
    ctx, tenantID, ownerUser, requestID, credits, detail)
```

**适用场景：**
- 新开发的功能
- 明确需要三级扣费的场景
- 低风险的测试环境

### 方式2：通过包装层（推荐用于生产环境）

在 `maas/service.go` 中添加：

```go
// DeductCreditsWithAutoTier 自动选择单级或三级扣费
func (s *Service) DeductCreditsWithAutoTier(
    ctx context.Context,
    tenantID, ownerUser, requestID string,
    credits int64,
    detail []byte,
) (int64, error) {
    // 通过环境变量控制
    if os.Getenv("MAAS_THREE_TIER_ENABLED") == "true" {
        return s.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, credits, detail)
    }
    
    // 默认使用现有单级扣费
    return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
}
```

**优点：**
- 通过环境变量控制，零代码修改
- 易于A/B测试和灰度发布
- 快速回滚（修改环境变量即可）

### 方式3：逐步迁移（推荐用于大规模改造）

**阶段1：** 部署代码但不激活
```bash
# 211 部署时不设置环境变量
# 新方法已部署但不会被调用
```

**阶段2：** 小流量灰度
```bash
# 在211上启用（1%流量）
export MAAS_THREE_TIER_ENABLED=true
export MAAS_THREE_TIER_SAMPLE_RATE=0.01
```

**阶段3：** 全量切换
```bash
# 在所有环境启用
export MAAS_THREE_TIER_ENABLED=true
```

---

## 📝 调用示例

### 示例1：基本用法
```go
package main

import (
    "context"
    "log"
    
    "github.com/kaixuan/llm-gateway-go/maas"
)

func main() {
    // 初始化服务
    svc := maas.NewService(pool)
    
    // 执行三级扣费
    deducted, err := svc.DeductCreditsThreeTier(
        context.Background(),
        "tenant-001",           // 租户ID
        "user@example.com",     // 用户名
        "req-12345",            // 请求ID（幂等键）
        1000,                   // 积分数
        detailJSON,             // 五因子详情
    )
    
    if err != nil {
        log.Fatalf("deduct failed: %v", err)
    }
    
    log.Printf("Successfully deducted %d credits", deducted)
}
```

### 示例2：在异步扣费中使用
```go
// 在 internal/executor/chat_executor.go 中
func (e *ChatExecutor) afterResponse(ctx context.Context, ...) {
    // 异步扣费
    go func() {
        _, err := e.maasService.DeductCreditsThreeTier(
            context.Background(),
            req.TenantID,
            req.OwnerUser,
            req.RequestID,
            telemetry.Credits,
            detailJSON,
        )
        
        if err != nil {
            slog.Error("three-tier deduction failed",
                "request_id", req.RequestID,
                "error", err)
        }
    }()
}
```

---

## ✅ 验证清单

### 1. 编译检查
```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go-3
go build -o /dev/null ./maas
```

**预期：** 无错误输出

### 2. 单元测试
```bash
go test ./maas -run TestDeductThreeTier -v
```

**预期：** 所有测试通过（需要 TEST_DATABASE_URL）

### 3. 数据库迁移验证
```sql
-- 检查默认组织
SELECT tenant_id, code, is_default 
FROM organizations 
WHERE is_default = true 
LIMIT 10;

-- 检查默认组织钱包
SELECT o.tenant_id, o.code, w.balance_credits
FROM organizations o
JOIN org_credit_wallets w ON w.org_id = o.id
WHERE o.is_default = true
LIMIT 10;

-- 检查用户分配
SELECT COUNT(*) as users_with_null_org
FROM users
WHERE org_id IS NULL;
```

**预期：**
- 每个租户有一个默认组织
- 每个默认组织有钱包
- users.org_id 全部非 NULL（如果运行了 1004A）

### 4. 功能验证（手动测试）
```bash
# 1. 部署到211测试环境
./scripts/deploy-three-tier.sh 211

# 2. 触发一次真实请求
curl -X POST https://llm-211.example.com/v1/chat/completions \
  -H "Authorization: Bearer xxx" \
  -d '{"model": "gpt-4", "messages": [...]}'

# 3. 检查三级ledger记录
psql $DATABASE_URL -c "
SELECT pool, amount, balance_after, note
FROM credit_ledger
WHERE ref_id = 'req-xxx'
ORDER BY created_at;
"
```

**预期：** 看到3条记录（tenant/org_wallet/user_wallet）

---

## 🚨 已知限制

### 1. 用户钱包优雅降级
- 如果用户钱包不存在，会跳过用户层扣费（Warn日志）
- 租户和组织层仍会正常扣费
- **建议：** 在用户创建时同步创建钱包

### 2. 迁移依赖
- **必需：** 1004A（默认组织机制）
- **可选：** 1004B（org_id NOT NULL约束）
- **预留：** 1005（组织层级支持）

### 3. 性能考虑
- 三级扣费比单级多2次UPDATE + 2次INSERT
- 在高并发场景下可能增加锁竞争
- **建议：** 先在测试环境压测

### 4. 向后兼容性
- 新方法不会自动被现有代码使用
- 需要显式调用 `DeductCreditsThreeTier`
- 或通过包装层（方式2）统一切换

---

## 📊 性能影响评估

### 单次请求增加的操作

| 操作 | 单级扣费 | 三级扣费 | 增量 |
|------|---------|---------|------|
| SELECT | 3次 | 4次 | +1 |
| UPDATE | 1-2次 | 3-4次 | +2 |
| INSERT (ledger) | 1-3次 | 3-5次 | +2 |
| **总计** | 5-8次 | 10-13次 | +5 |

### 并发锁粒度

```
单级扣费：tenant_credit_wallets (行锁)
三级扣费：tenant_credit_wallets (行锁)
         + org_credit_wallets (行锁)
         + user_credit_wallets (行锁)
```

**锁顺序（防死锁）：**
1. 分布式锁（advisory lock on request_id）
2. tenant_credit_wallets FOR UPDATE
3. org_credit_wallets (UPDATE with RETURNING)
4. user_credit_wallets (UPDATE with RETURNING)

### 预期延迟增加
- **测试环境：** +2-5ms（本地PG）
- **生产环境：** +5-10ms（网络延迟）
- **高负载：** +10-20ms（锁竞争）

---

## 🔄 回滚方案

### 场景1：发现致命Bug需要立即回滚

```bash
# 方式1：通过环境变量禁用（最快）
unset MAAS_THREE_TIER_ENABLED
# 或
export MAAS_THREE_TIER_ENABLED=false

# 重启服务
systemctl restart llm-gateway
```

### 场景2：回滚到上一个版本

```bash
# 1. 回滚代码
git revert <commit-sha>
git push origin main

# 2. 重新部署
./scripts/deploy.sh 211
./scripts/deploy.sh 154
./scripts/deploy.sh 245
```

### 场景3：数据修复（如果三级ledger有问题）

```sql
-- 查询可疑的三级ledger记录
SELECT tenant_id, owner_user, pool, amount, balance_after, created_at
FROM credit_ledger
WHERE pool IN ('org_wallet', 'user_wallet')
  AND created_at > '2026-12-02'
ORDER BY created_at DESC
LIMIT 100;

-- 如需删除（慎重！）
-- DELETE FROM credit_ledger WHERE pool = 'org_wallet' AND created_at > '2026-12-02';
```

---

## 📚 相关文档

- [三级钱包扣费设计文档](../design/three-tier-wallet-deduction-design-v2.md)
- [迁移SQL详解](../../sql/migrations/startup/1004A_default_org_support.sql)
- [测试用例文档](../testing/quota-integration-test-plan.md)
- [部署脚本](../../scripts/deploy-three-tier.sh)

---

## 🆘 故障排查

### 问题1：用户不存在错误
```
Error: user not found: tenant=xxx, username=yyy
```

**原因：** 用户未在数据库中注册  
**解决：** 确保用户在调用扣费前已创建

### 问题2：组织钱包不存在
```
Error: org wallet not found: org_id=123
```

**原因：** 迁移1004A未运行，或组织创建时未同步创建钱包  
**解决：** 运行迁移，或手动创建钱包

```sql
INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy)
VALUES (123, 'tenant-001', 0, 'warn');
```

### 问题3：事务超时
```
Error: could not obtain lock on relation "tenant_credit_wallets"
```

**原因：** 高并发下锁竞争  
**解决：** 
1. 检查是否有长事务未提交
2. 增加 lock_timeout 配置
3. 优化并发策略（减少锁持有时间）

### 问题4：三级余额不一致
```
-- 租户扣了100，但组织/用户没扣
```

**排查步骤：**
```sql
-- 1. 检查ledger记录
SELECT pool, amount, balance_after 
FROM credit_ledger 
WHERE ref_id = 'req-xxx';

-- 2. 检查三级余额
SELECT 
    t.balance_credits as tenant_balance,
    o.balance_credits as org_balance,
    u.balance_credits as user_balance
FROM tenant_credit_wallets t
JOIN org_credit_wallets o ON o.tenant_id = t.tenant_id
JOIN user_credit_wallets u ON u.tenant_id = t.tenant_id
WHERE t.tenant_id = 'xxx';
```

**原因：** 事务回滚或部分失败  
**解决：** 检查日志，重新触发扣费（幂等性保证）

---

## 📞 联系方式

如遇到问题，请联系：
- **技术负责人：** [待定]
- **文档维护：** ZCode AI Assistant
- **紧急联系：** [待定]

**最后更新：** 2026-12-02
