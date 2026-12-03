# 规划文档目录

此目录用于存放未实施功能的规划文档、设计方案、原型代码等前瞻性材料。

## 目录用途

**规划文档** vs **设计文档**：
- **规划文档**（此目录）：未决定实施的方案、概念性设计、待评估的提案
- **设计文档**（`docs/design/`）：已批准实施的活跃设计规范

## 目录结构

```
docs/planning/
├── README.md                        ← 本文件
├── {feature-name}/                  ← 按功能组织的规划
│   ├── detailed-plan.md             ← 详细规划
│   ├── deployment-guide.md          ← 部署指南（草稿）
│   ├── {migration-files}            ← 数据库迁移（未提交）
│   └── ...
└── {standalone-plan}.md             ← 独立规划文档
```

## 当前规划

### autofix-week2/

**Week 2 自动修正系统规划**（未实施）

- `week2-autofix-detailed-plan.md` - 详细规划文档
- `autofix-deployment-guide.md` - 部署指南草稿
- `autofix-production-checklist.md` - 生产检查清单草稿
- `1014_autofix_approval.sql` - 数据库迁移草稿
- `1014_autofix_approval.down.sql` - 迁移回滚草稿

**状态**: 待产品决策
- 已完成规划和数据库 schema 设计
- **缺少实现代码**：无任何 Go 代码引用 `autofix_approvals` 表
- 决策前置条件：明确实施时间表、资源分配、优先级

**审计发现**（2026-12-03）：
- Migration 1014 创建了表但无实现代码
- 违反原则：数据库迁移只有在实现代码存在时才应提交
- 建议：确定实施计划后，先开发 Go 代码，再提交迁移

### pi-agent-comprehensive-plan.md

**PI Agent 综合优化规划**

**状态**: 规划中

## 管理规范

### 何时移动到正式位置

规划文档应移动到正式位置当：

1. **设计方案已批准** → 移至 `docs/design/`
2. **功能已实施** → 相关文档移至对应功能目录
3. **数据库迁移已实施** → 迁移文件移至 `sql/migrations/startup/`

### 何时归档

规划文档应归档当：

1. **方案被否决** → 移至 `docs/archive/process/specs/`
2. **功能已废弃** → 移至 `docs/archive/`
3. **被新方案替代** → 旧方案移至归档

### 何时删除

规划文档通常**不应删除**，而应归档以保留决策历史。

## 决策流程

```
概念 → 规划文档（此目录）
       ↓
    产品评审
       ↓
  ├─ 批准 → 设计文档（docs/design/）
  │          ↓
  │      实施 → 迁移到功能目录
  │
  └─ 否决 → 归档（docs/archive/）
```

## 相关索引

- [../design/](../design/) — 活跃设计文档
- [../archive/](../archive/) — 历史归档文档
- [../../sql/migrations/startup/](../../sql/migrations/startup/) — 已实施的数据库迁移

---

**创建日期**: 2026-12-03
**维护者**: LLM Gateway Team
