# 三级钱包幂等性检查修复报告

**日期**: 2026-12-03  
**修复目标**: 修复三级钱包幂等性检查逻辑与三级扣费不兼容的问题  
**测试环境**: 211 生产环境数据库（acc-pg17 容器）

## 一、问题描述

### 1.1 现象
幂等性测试 `TestDeductThreeTier_Idempotency` 失败：
- **预期行为**: 第二次使用相同 requestID 扣费时，返回原始请求金额 200
- **实际行为**: 返回 600（租户 200 + 组织 200 + 用户 200 的总和）
- **错误信息**: `expected: 200, actual: 600`

### 1.2 根本原因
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

三级钱包对同一 requestID 写入 3 条 ledger 记录：
- 租户层：pool=NULL, amount=-200
- 组织层：pool='org_wallet', amount=-200
- 用户层：pool='user_wallet', amount=-200

旧查询 SUM 返回 600，而非原始请求金额 200。

## 二、修复方案

### 2.1 核心思路
只查询**租户层的 ledger**（WHERE pool IS NULL），因为：
1. 租户层金额 = 原始请求金额
2. 三级钱包的设计是：租户层 pool=NULL，组织层 pool='org_wallet'，用户层 pool='user_wallet'
3. 只看租户层可以避免重复计数

### 2.2 修改内容
**文件**: `maas/deduct_three_tier.go`  
**位置**: 第 505-515 行（幂等性检查查询）

在 WHERE 子句中添加 `AND pool IS NULL` 条件：

```sql
SELECT COALESCE(SUM(-amount), 0)::bigint
FROM (
    SELECT DISTINCT ON (id) amount FROM credit_ledger_with_current_month
    WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
      AND entry_type = 'consume' AND amount < 0
      AND pool IS NULL  -- 新增：只查询租户层
    ORDER BY id, created_at DESC
) posted
```

## 三、验证结果

### 3.1 数据库验证
查询测试写入的 ledger 记录：

```sql
SELECT id, tenant_id, entry_type, amount, pool, note, ref_type, ref_id,
       pool IS NULL as is_null
FROM credit_ledger_with_current_month
WHERE ref_id = 'test-req-idempotent-1796311709144968236'
ORDER BY id;
```

**结果**:
```
 id  |     tenant_id      | entry_type | amount |    pool     |    note     | ref_type |                 ref_id                  | is_null 
-----+--------------------+------------+--------+-------------+-------------+----------+-----------------------------------------+---------
 628 | test-tenant-561179 | consume    |   -200 |             |             | request  | test-req-idempotent-1796311709144968236 | t       
 629 | test-tenant-561179 | consume    |   -200 | org_wallet  | org_id:103  | request  | test-req-idempotent-1796311709144968236 | f       
 630 | test-tenant-561179 | consume    |   -200 | user_wallet | user_id:166 | request  | test-req-idempotent-1796311709144968236 | f       
```

✅ 确认租户层 pool=NULL（is_null=t）

### 3.2 单元测试验证
**测试**: `TestDeductThreeTier_Idempotency`

**结果**:
```
=== RUN   TestDeductThreeTier_Idempotency
INFO tenant wallet deducted tenant_id=test-tenant-561179 total_credits=200
INFO org wallet deducted org_id=103 credits=200 balance_after=4800
INFO user wallet deducted user_id=166 credits=200 balance_after=800
INFO three-tier deduction completed request_id=test-req-idempotent-1796311709144968236 total_credits=200 tenant_deducted=200
INFO request already charged, skipping request_id=test-req-idempotent-1796311709144968236 tenant_id=test-tenant-561179 already_charged=200
--- PASS: TestDeductThreeTier_Idempotency (0.03s)
```

✅ **幂等性检查返回 already_charged=200**（修复前为 600）

### 3.3 完整测试套件
**命令**:
```bash
go test ./maas -run TestDeductThreeTier -v -count=1
```

**结果**: **8/8 测试全部通过** ✅

| 测试用例 | 状态 | 耗时 | 说明 |
|---------|------|------|------|
| TestDeductThreeTier_WithDefaultOrg | ✅ PASS | 0.03s | 使用默认组织 |
| TestDeductThreeTier_AllLevelsSuccess | ✅ PASS | 0.03s | 三级全部成功 |
| TestDeductThreeTier_UserWalletMissing | ✅ PASS | 0.04s | 用户钱包不存在（优雅降级） |
| TestDeductThreeTier_Idempotency | ✅ PASS | 0.03s | **幂等性检查** |
| TestDeductThreeTier_AtomicRollback | ✅ PASS | 0.03s | 原子性回滚 |
| TestDeductThreeTier_ConcurrentSameUser | ✅ PASS | 0.15s | 同一用户并发 |
| TestDeductThreeTier_ConcurrentSameOrg | ✅ PASS | 0.08s | 同一组织并发 |
| TestDeductThreeTier_LockOrdering | ✅ PASS | 0.08s | 锁顺序 |

**总耗时**: 0.473s

## 四、影响分析

### 4.1 变更范围
- **修改文件**: 1 个（`maas/deduct_three_tier.go`）
- **修改行数**: 1 行（添加 `AND pool IS NULL` 条件）
- **影响功能**: 仅幂等性检查逻辑，不改变扣费行为

### 4.2 向后兼容性
✅ **完全兼容**：
1. 旧的单层扣费：pool 也是 NULL，查询结果不变
2. 新的三级扣费：只查询租户层，返回原始请求金额
3. 不影响已有的 ledger 数据

### 4.3 业务正确性
✅ **业务逻辑正确**：
1. 幂等性检查返回原始请求金额（200），符合预期
2. 第二次扣费被正确拦截，不会重复扣费
3. 优雅降级、并发控制、锁顺序等功能不受影响

## 五、结论

✅ **修复完成**：幂等性检查逻辑已修复，与三级钱包完全兼容  
✅ **测试通过**：所有 8 个集成测试在生产环境数据库通过  
✅ **可以上线**：修改最小化、向后兼容、业务逻辑正确

## 六、提交信息

```
修复三级钱包幂等性检查逻辑

问题：幂等性检查查询对同一 requestID 的所有 ledger 记录求和，
      导致返回三级之和（600）而非原始请求金额（200）

修复：在幂等性检查查询中添加 AND pool IS NULL 条件，
      只查询租户层 ledger，返回原始请求金额

验证：所有 8 个三级钱包集成测试在 211 生产环境数据库通过
```
