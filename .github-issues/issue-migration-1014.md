# Issue: Migration 1014 (autofix_approvals) 需要实施决策

## 🤔 问题描述

发现数据库迁移文件存在，但**没有任何Go代码使用**该表。

## 📋 详细信息

### 迁移文件
- **文件**: `docs/planning/autofix-week2/1014_autofix_approval.sql`   # ★ 2026-12-04 订正：原写
  `sql/migrations/startup/1014_autofix_approval.sql` —— 该路径**不存在**（`git ls-files | grep -i
  autofix_approval` 只有 `docs/planning/autofix-week2/` 下的两份）；★ 且 startup 序列里的 **1014** 实为
  `1014_plugin_config_casdoor_params.sql`，本迁移**根本不在迁移链里**
- **Down文件**: `docs/planning/autofix-week2/1014_autofix_approval.down.sql`   # ★ 2026-12-04 订正：同上
- **创建内容**: `autofix_approvals` 表

### 验证结果
```bash
# 在整个代码库中搜索
grep -r "autofix_approvals" . --include="*.go"
# 结果: 0个匹配（除了迁移文件本身）

grep -r "AutofixApproval" . --include="*.go"  
# 结果: 0个匹配
```

### 当前状态
- ❌ 迁移文件**未**进入 startup 链（★ 2026-12-04 订正：原写「已被识别」—— startup 序列的 1014 是
  `1014_plugin_config_casdoor_params.sql`；本文件只存在于 `docs/planning/autofix-week2/`）
- ✅ 已移至 `docs/planning/autofix-week2/` 规划目录
- ⏸️ 等待产品/开发决策

## 🎯 决策选项

### 选项1：实施autofix功能 ✅ 推荐
**理由**: 功能已规划，迁移文件已准备好
**步骤**:
1. 先开发Go代码实现
   - 定义 `AutofixApproval` 结构体
   - 实现审批逻辑
   - 添加API端点
2. 测试验证
3. 然后提交迁移文件
4. 部署

**工作量**: 需要评估功能范围

### 选项2：推迟实施 ⏸️
**理由**: 当前无紧急需求
**步骤**:
1. 删除Migration 1014文件
2. 保留 `docs/planning/autofix-week2/` 规划文档
3. 明确实施时间表

### 选项3：保持现状 ⚠️ 不推荐
**理由**: 迁移文件存在但不执行会造成混淆
**风险**: 
- 数据库迁移列表中有未使用的项
- 可能误导其他开发者

## 🏗️ 技术背景

### Autofix功能概述
根据规划文档，autofix功能应该包括：
- 自动修复建议的审批流程
- 审批记录存储
- 审批状态追踪

### 数据表结构
参考: `docs/planning/autofix-week2/1014_autofix_approval.sql`   # ★ 2026-12-04 订正：同上

## 📋 建议行动

### 立即需要决策的问题
1. **是否在本季度/本月实施autofix功能？**
   - 是 → 选项1（先开发代码，后提交迁移）
   - 否 → 选项2（删除迁移，保留规划）

2. **功能优先级是什么？**
   - P0 - 本周内
   - P1 - 本月内
   - P2 - 本季度内
   - P3 - 未来规划

3. **谁负责实施？**
   - 指定开发者
   - 功能范围确认

## 📎 相关文件

- `docs/planning/autofix-week2/1014_autofix_approval.sql`   # ★ 2026-12-04 订正：同上
- `docs/planning/autofix-week2/1014_autofix_approval.down.sql`   # ★ 2026-12-04 订正：同上
- `docs/planning/autofix-week2/` - 规划文档目录
- `HANDOFF-AUDIT-2026-12-03.md` - 交接文档（§待处理后续工作）

## ⚠️ 重要提醒

**"代码先行，迁移随后"原则**：
- ❌ 不要先提交迁移文件再开发代码
- ✅ 应该先开发并测试代码，确认表结构后再提交迁移
- 原因: 避免数据库中存在未使用的表

## 🏷️ 标签建议

`question`, `database`, `migration`, `needs-decision`, `planning`

## 👥 决策者

需要产品经理 + 技术负责人共同决策

---

**创建日期**: 2026-12-04
**报告者**: 两周审计工作
**参考SHA**: 28e4098f79
