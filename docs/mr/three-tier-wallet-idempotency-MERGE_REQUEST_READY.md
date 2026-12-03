# MR 创建就绪 - 三级钱包幂等性检查修复

**日期**: 2026-12-04  
**状态**: ✅ 所有准备工作已完成，可创建 MR

---

## 📋 修复摘要

### 问题
幂等性测试 `TestDeductThreeTier_Idempotency` 失败：
- 预期返回 200（原始请求金额）
- 实际返回 600（租户 200 + 组织 200 + 用户 200）

### 修复
在 `maas/deduct_three_tier.go` 第 510 行幂等性检查中添加 `AND pool IS NULL` 条件，只查询租户层 ledger。

### 验证
✅ 所有 8 个三级钱包集成测试在 211 生产环境数据库通过

---

## 🔧 技术细节

### 修改内容

**文件**: `maas/deduct_three_tier.go`  
**行数**: 1 行修改

```go
// 修改前
WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
  AND entry_type = 'consume' AND amount < 0

// 修改后
WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
  AND entry_type = 'consume' AND amount < 0
  AND pool IS NULL  // 新增：只查询租户层
```

### 新增文件

1. `docs/three-tier-wallet-idempotency-fix-2026-12-03.md` - 详细修复报告
2. `MR_DESCRIPTION.md` - MR 描述模板

---

## ✅ 测试结果

### 完整测试套件（8/8 通过）

```
=== 三级钱包集成测试 (211 生产环境数据库) ===

TestDeductThreeTier_WithDefaultOrg       ✅ PASS (0.03s)
TestDeductThreeTier_AllLevelsSuccess     ✅ PASS (0.03s)
TestDeductThreeTier_UserWalletMissing    ✅ PASS (0.04s)
TestDeductThreeTier_Idempotency   ✅ PASS (0.03s)  ← 本次修复
TestDeductThreeTier_AtomicRollback       ✅ PASS (0.03s)
TestDeductThreeTier_ConcurrentSameUser   ✅ PASS (0.15s)
TestDeductThreeTier_ConcurrentSameOrg    ✅ PASS (0.08s)
TestDeductThreeTier_LockOrdering         ✅ PASS (0.08s)

总耗时: 0.473s
```

### 关键验证

| 项目 | 结果 |
|------|------|
| 幂等性返回值 | ✅ 修复前 600 → 修复后 200 |
| 第二次请求被拦截 | ✅ 已验证 |
| 生产环境数据库 | ✅ 211 acc-pg17 |
| 所有测试通过 | ✅ 8/8 |

---

## 📌 git 信息

### 分支

- **源分支**: `fix/three-tier-wallet-idempotency`
- **目标分支**: `main`
- **提交**: `eee3b2cbf` （包含所有修改）
- **状态**: ✅ 已推送到远端

### 推送验证

```bash
git ls-remote origin refs/heads/fix/three-tier-wallet-idempotency
# 输出: eee3b2cbf0bf86c7...
```

---

## 🌐 在 Codeup 创建 MR

### 方式 1: Web 界面（推荐）

1. 访问仓库：https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go
2. 左侧菜单 → 合并请求 → 新建合并请求
3. 填写：
   - **源分支**: `fix/three-tier-wallet-idempotency`
   - **目标分支**: `main`
   - **标题**: `修复三级钱包幂等性检查逻辑`
   - **描述**: 见下方

### 方式 2: Git 命令行（如支持）

```bash
git push origin fix/three-tier-wallet-idempotency \
  -o merge_request.create \
  -o merge_request.target=main \
  -o merge_request.title="修复三级钱包幂等性检查逻辑"
```

---

## 📝 MR 完整描述

### 标题
```
修复三级钱包幂等性检查逻辑
```

### 描述

```markdown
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

三级钱包对同一 requestID 写入 3 条 ledger 记录：
- 租户层：pool=NULL, amount=-200
- 组织层：pool='org_wallet', amount=-200
- 用户层：pool='user_wallet', amount=-200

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
2. 租户层 pool=NULL，组织层 pool='org_wallet'，用户层 pool='user_wallet'
3. 只看租户层可以避免重复计数

## 测试结果

✅ **所有 8 个三级钱包集成测试在 211 生产环境数据库通过**

| 测试用例 | 状态 |
|---------|------|
| TestDeductThreeTier_WithDefaultOrg | ✅ PASS |
| TestDeductThreeTier_AllLevelsSuccess | ✅ PASS |
| TestDeductThreeTier_UserWalletMissing | ✅ PASS |
| **TestDeductThreeTier_Idempotency** | ✅ PASS |
| TestDeductThreeTier_AtomicRollback | ✅ PASS |
| TestDeductThreeTier_ConcurrentSameUser | ✅ PASS |
| TestDeductThreeTier_ConcurrentSameOrg | ✅ PASS |
| TestDeductThreeTier_LockOrdering | ✅ PASS |

## 修改内容

- **maas/deduct_three_tier.go**: 幂等性检查添加 pool IS NULL 条件（1 行）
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
```

---

## ✨ 下一步

### 创建 MR

1. 使用上述任一方式创建 MR
2. 添加 Reviewers（根据项目规定）
3. 添加适当的标签：bugfix, hotfix, three-tier-wallet

### MR 审查

审查人员可以：
- 查看 1 行代码修改
- 查看完整的测试报告
- 验证生产环境测试结果

### 合并后

1. 删除源分支（可选）
2. 部署到生产环境
3. 监控幂等性相关的日志

---

## 📄 交付物清单

| 文件 | 类型 | 状态 |
|------|------|------|
| maas/deduct_three_tier.go | 代码修改 | ✅ 完成 |
| docs/three-tier-wallet-idempotency-fix-2026-12-03.md | 文档 | ✅ 完成 |
| MR_DESCRIPTION.md | 文档 | ✅ 完成 |
| MERGE_REQUEST_READY.md | 文档 | ✅ 完成 |

---

## 🎯 验收标准

| 项目 | 要求 | 结果 |
|------|------|------|
| 代码修改量 | 最小化 | ✅ 1 行 |
| 测试覆盖 | 全部通过 | ✅ 8/8 |
| 生产验证 | 211 环境 | ✅ 完成 |
| 向后兼容 | 完全兼容 | ✅ 验证 |
| 文档完整 | 详细报告 | ✅ 完成 |

---

**修复已完成并可创建 MR**
