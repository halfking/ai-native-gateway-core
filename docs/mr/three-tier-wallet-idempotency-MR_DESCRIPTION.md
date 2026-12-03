# 修复三级钱包幂等性检查逻辑

## 问题描述

幂等性测试 `TestDeductThreeTier_Idempotency` 失败：
- **预期**: 第二次使用相同 requestID 扣费时，返回原始请求金额 200
- **实际**: 返回 600（租户 200 + 组织 200 + 用户 200 的总和）

## 根本原因

旧的幂等性检查查询对同一 requestID 的**所有 ledger 记录求和**：

```sql
SELECT COALESCE(SUM(-amount), 0)::bigint
FROM (
    SELECT DISTINCT ON (id) amount FROM credit_ledger_with_current_month
    WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
      AND entry_type = 'consume' AND amount < 0
    ORDER BY id, created_at DESC
) posted
```

三级钱包对同一 requestID 写入 3 条 ledger：
- 租户层：`pool=NULL`, `amount=-200`
- 组织层：`pool='org_wallet'`, `amount=-200`
- 用户层：`pool='user_wallet'`, `amount=-200`

旧查询 SUM 返回 600，而非原始请求金额 200。

## 修复方案

在幂等性检查查询中添加 `AND pool IS NULL` 条件，只查询**租户层 ledger**：

```sql
WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
  AND entry_type = 'consume' AND amount < 0
  AND pool IS NULL  -- 新增：只查询租户层
```

**理由**：
1. 租户层金额 = 原始请求金额
2. 租户层 `pool=NULL`，组织层 `pool='org_wallet'`，用户层 `pool='user_wallet'`
3. 只看租户层可以避免重复计数

## 测试结果

✅ **所有 8 个三级钱包集成测试在 211 生产环境数据库通过**

| 测试用例 | 状态 | 说明 |
|---------|------|------|
| TestDeductThreeTier_WithDefaultOrg | ✅ PASS | 使用默认组织 |
| TestDeductThreeTier_AllLevelsSuccess | ✅ PASS | 三级全部成功 |
| TestDeductThreeTier_UserWalletMissing | ✅ PASS | 优雅降级 |
| **TestDeductThreeTier_Idempotency** | ✅ PASS | **幂等性检查（本次修复）** |
| TestDeductThreeTier_AtomicRollback | ✅ PASS | 原子性回滚 |
| TestDeductThreeTier_ConcurrentSameUser | ✅ PASS | 同一用户并发 |
| TestDeductThreeTier_ConcurrentSameOrg | ✅ PASS | 同一组织并发 |
| TestDeductThreeTier_LockOrdering | ✅ PASS | 锁顺序 |

**测试环境**: 211 生产环境数据库（acc-pg17 容器）  
**总耗时**: 0.473s

## 修改内容

- **maas/deduct_three_tier.go**: 幂等性检查添加 `pool IS NULL` 条件（1 行）
- **docs/three-tier-wallet-idempotency-fix-2026-12-03.md**: 详细修复报告

## 影响分析

### 变更范围
- 修改文件：1 个
- 修改行数：1 行
- 影响功能：仅幂等性检查逻辑，不改变扣费行为

### 向后兼容性
✅ **完全兼容**：
1. 旧的单层扣费：pool 也是 NULL，查询结果不变
2. 新的三级扣费：只查询租户层，返回原始请求金额
3. 不影响已有的 ledger 数据

### 业务正确性
✅ **业务逻辑正确**：
1. 幂等性检查返回原始请求金额（200），符合预期
2. 第二次扣费被正确拦截，不会重复扣费
3. 优雅降级、并发控制、锁顺序等功能不受影响

## Checklist

- [x] 代码修改最小化（1 行）
- [x] 所有测试通过（8/8）
- [x] 在生产环境数据库验证
- [x] 向后兼容
- [x] 业务逻辑正确
- [x] 添加详细文档

## 相关文档

详细修复报告：`docs/three-tier-wallet-idempotency-fix-2026-12-03.md`
