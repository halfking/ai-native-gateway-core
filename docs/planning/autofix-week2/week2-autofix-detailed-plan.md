# Week 2 详细计划：P0-2 自动修正闭环

**规划日期**: 2026-12-03  
**预计工期**: 12 天（2 周）  
**优先级**: P0（高优先级）  
**前置条件**: Week 1 完成并部署到生产

---

## 📋 目录

1. [概述](#概述)
2. [目标与范围](#目标与范围)
3. [技术架构](#技术架构)
4. [实施计划](#实施计划)
5. [风险评估](#风险评估)
6. [成功标准](#成功标准)

---

## 概述

### 背景

Week 1 成功实现了会话标题生成，验证了：
- ✅ LLM 集成可行性
- ✅ 成本可控（$0.000045/次）
- ✅ 性能可接受（P95 <500ms）
- ✅ 工程化实践有效

**Week 2 目标**：基于 Week 1 的成功经验，实现自动修正闭环，从"分析问题"到"自动修复"。

### 核心价值

**现状问题**：
- PI 分析系统能诊断问题（已有）
- 但修复仍需人工执行（瓶颈）
- MTTR（平均修复时间）= 30 分钟（目标：<2 分钟）

**解决方案**：
```
分析 → 生成修正方案 → 自动执行 → 验证 → 完成
  ↑                                        ↓
  └────────────── 失败则回滚 ──────────────┘
```

### 预期收益

| 指标 | 现状 | 目标 | 提升 |
|------|------|------|------|
| MTTR | 30 min | 2 min | ↓93% |
| 自动化率 | 60% 分析 | +30% 修复 | +50% |
| 人工介入 | 100% | 30% | ↓70% |
| 月度成本 | $0 | <$50 | 可控 |

---

## 目标与范围

### 核心目标

1. **自动修正引擎**
   - 基于 PI 分析结果生成修正方案
   - 支持 10+ 种常见错误类型
   - 安全等级分类（自动/需审批/禁止）

2. **Playbook 自动执行**
   - 自动执行已批准的 playbook
   - 实时监控执行状态
   - 失败自动回滚

3. **审批工作流**
   - 高风险操作需人工审批
   - 审批历史可追溯
   - 超时自动拒绝

### 范围界定

**包含**：
- ✅ 10 个可自动执行的 playbook（白名单）
- ✅ LLM 生成修正方案
- ✅ 执行引擎（基于现有 playbook）
- ✅ 审批流程（简化版）
- ✅ 监控和告警

**不包含**（留待后续）：
- ❌ 复杂的多步骤修复
- ❌ 需要重启服务的修复
- ❌ 涉及生产数据的修复
- ❌ 自定义 playbook 创建

---

## 技术架构

### 系统架构图

```
┌─────────────────────────────────────────────────────────────┐
│                     PI 分析系统（已有）                        │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────┐      │
│  │  错误检测     │→ │  LLM 分析     │→ │  根因诊断     │      │
│  └──────────────┘  └──────────────┘  └──────────────┘      │
└────────────────────────────┬────────────────────────────────┘
                             ↓
┌─────────────────────────────────────────────────────────────┐
│              自动修正引擎（Week 2 新增）                        │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────┐      │
│  │ 修正方案生成  │→ │  安全评估     │→ │  执行决策     │      │
│  │  (LLM)       │  │  (规则引擎)   │  │  (状态机)     │      │
│  └──────────────┘  └──────────────┘  └──────────────┘      │
│                             ↓                                │
│         ┌──────────────────┴──────────────────┐             │
│         │                                      │             │
│    ┌────▼─────┐                        ┌──────▼──────┐      │
│    │ 自动执行  │                        │  人工审批    │      │
│    │ (白名单)  │                        │  (工单系统)  │      │
│    └────┬─────┘                        └──────┬──────┘      │
│         │                                      │             │
│         └──────────────────┬───────────────────┘             │
│                            ↓                                 │
│                   ┌─────────────────┐                        │
│                   │  Playbook 执行   │                        │
│                   │   (已有引擎)     │                        │
│                   └────────┬─────────┘                        │
│                            ↓                                 │
│         ┌─────────────────┴──────────────────┐              │
│         │                                     │              │
│    ┌────▼─────┐                       ┌──────▼──────┐       │
│    │  成功     │                       │   失败      │       │
│    │  (记录)   │                       │  (回滚)     │       │
│    └──────────┘                       └─────────────┘       │
└─────────────────────────────────────────────────────────────┘
                             ↓
                    ┌─────────────────┐
                    │   监控与告警     │
                    │  (Grafana/Log)  │
                    └─────────────────┘
```

### 核心组件

#### 1. FixGenerator（修正方案生成器）

**职责**：基于 PI 分析结果，生成修正方案

```go
type FixGenerator struct {
    llmClient     LLMClient
    playbookRepo  PlaybookRepository
    safetyChecker SafetyChecker
}

func (fg *FixGenerator) GenerateFix(ctx context.Context, analysis PIAnalysisResult) (*FixProposal, error)
```

**输入**：
- PI 分析结果（根因、错误类型、上下文）
- 历史修复记录
- 可用 playbook 列表

**输出**：
- 修正方案（playbook + 参数）
- 安全等级（auto/review/deny）
- 预估影响范围
- 成本估算

**成本目标**: <$0.50/次

---

#### 2. SafetyClassifier（安全分类器）

**职责**：评估修正方案的风险等级

```go
type SafetyLevel int

const (
    SafetyAutomatic SafetyLevel = iota  // 可自动执行
    SafetyReview                        // 需要审批
    SafetyDeny                          // 禁止执行
)

func (sc *SafetyClassifier) Classify(fix *FixProposal) SafetyLevel
```

**分类规则**：

**Automatic（白名单）**：
- 更新配置（非生产关键）
- 刷新缓存
- 重试失败的任务
- 清理临时数据
- 更新路由权重（小幅调整）

**Review（需审批）**：
- 修改数据库 schema
- 更新 API 密钥
- 大幅调整配置
- 涉及多个服务的修复

**Deny（禁止）**：
- 删除生产数据
- 重启生产服务
- 修改认证/授权
- 涉及用户隐私数据

---

#### 3. ApprovalWorkflow（审批工作流）

**职责**：管理需要人工审批的修正方案

```go
type ApprovalWorkflow struct {
    db           *pgxpool.Pool
    notifier     Notifier
    timeoutMinutes int
}

func (aw *ApprovalWorkflow) RequestApproval(ctx context.Context, fix *FixProposal) (*Approval, error)
func (aw *ApprovalWorkflow) CheckStatus(ctx context.Context, approvalID string) (ApprovalStatus, error)
```

**工作流**：
```
提交审批 → 通知审批人 → 等待响应（超时：24h）
    ↓
批准 → 执行
拒绝 → 记录原因
超时 → 自动拒绝
```

---

#### 4. FixExecutor（修正执行器）

**职责**：执行修正方案

```go
type FixExecutor struct {
    playbookEngine *PlaybookEngine
    rollbackMgr    *RollbackManager
    monitor        *ExecutionMonitor
}

func (fe *FixExecutor) Execute(ctx context.Context, fix *FixProposal) (*ExecutionResult, error)
```

**执行流程**：
1. 创建快照（用于回滚）
2. 执行 playbook
3. 验证结果
4. 成功：提交变更
5. 失败：自动回滚

---

## 实施计划

### Week 2.1（Day 1-6）：核心引擎

#### Day 1-2: FixGenerator 实现

**任务**：
- [ ] 创建 `domains/autofix/fix_generator.go`
- [ ] 实现 LLM 提示词（3 个变体）
- [ ] 集成 PlaybookRepository
- [ ] 单元测试（20 个）

**交付物**：
- `fix_generator.go` (~500 行)
- `fix_generator_test.go` (~400 行)
- `fix_prompt_variants.md` (~200 行)

**验收标准**：
- ✅ 能生成有效的修正方案
- ✅ 成本 <$0.50/次
- ✅ 测试覆盖率 >80%

---

#### Day 3-4: SafetyClassifier + ApprovalWorkflow

**任务**：
- [ ] 实现安全分类器
- [ ] 定义白名单 playbook（10 个）
- [ ] 实现审批工作流
- [ ] 数据库 schema（approval 表）
- [ ] 单元测试（15 个）

**交付物**：
- `safety_classifier.go` (~300 行)
- `approval_workflow.go` (~400 行)
- `migrations/1014_autofix_approval.sql`
- 测试文件 (~300 行)

**验收标准**：
- ✅ 白名单正确分类
- ✅ 审批流程完整
- ✅ 超时自动拒绝

---

#### Day 5-6: FixExecutor + 回滚机制

**任务**：
- [ ] 实现执行器
- [ ] 集成 PlaybookEngine
- [ ] 实现回滚管理器
- [ ] 执行监控
- [ ] 集成测试（10 个）

**交付物**：
- `fix_executor.go` (~400 行)
- `rollback_manager.go` (~300 行)
- `execution_monitor.go` (~200 行)
- 集成测试 (~400 行)

**验收标准**：
- ✅ 能执行白名单 playbook
- ✅ 失败自动回滚
- ✅ 执行状态可追踪

---

### Week 2.2（Day 7-12）：API + 部署

#### Day 7-8: Admin API 端点

**任务**：
- [ ] 实现 5 个 API 端点
- [ ] 集成 FixGenerator
- [ ] 权限控制
- [ ] API 测试（25 个）

**API 端点**：
1. `POST /api/admin/autofix/analyze` - 分析并生成修正方案
2. `POST /api/admin/autofix/execute` - 执行修正（自动）
3. `POST /api/admin/autofix/approve` - 批准修正（需审批）
4. `GET /api/admin/autofix/status/:id` - 查询执行状态
5. `GET /api/admin/autofix/history` - 修正历史

**交付物**：
- `admin/autofix_handler.go` (~600 行)
- `admin/autofix_handler_test.go` (~500 行)

**验收标准**：
- ✅ 所有端点正常工作
- ✅ 权限控制正确
- ✅ 测试覆盖率 >85%

---

#### Day 9-10: 端到端测试

**任务**：
- [ ] 创建测试数据（10 个场景）
- [ ] 编写 E2E 测试脚本
- [ ] 测试所有路径（自动/审批/拒绝/回滚）
- [ ] 性能测试

**测试场景**：
1. 简单配置修复（自动）
2. 缓存刷新（自动）
3. 路由更新（审批）
4. 密钥更新（审批）
5. 执行失败回滚
6. 审批超时拒绝
7. 并发执行
8. 成本验证
9. 性能基准
10. 安全测试

**交付物**：
- `scripts/test_autofix_e2e.sh` (~800 行)
- `sql/test_data/autofix_test_data.sql` (~200 行)
- `docs/autofix-e2e-test-guide.md` (~600 行)

**验收标准**：
- ✅ 10/10 场景通过
- ✅ 性能达标（P95 <2s）
- ✅ 成本验证（<$0.50/次）

---

#### Day 11-12: 部署准备

**任务**：
- [ ] 在 main.go 中集成
- [ ] 环境变量配置
- [ ] 部署脚本（211/245/154）
- [ ] 监控和告警配置
- [ ] 完整文档

**交付物**：
- `docs/autofix-deployment-guide.md` (~800 行)
- `scripts/deploy_autofix_211.sh` (~700 行)
- `docs/autofix-deployment-checklist.md` (~400 行)
- 集成示例代码 (~400 行)

**验收标准**：
- ✅ 部署文档完整
- ✅ 自动化脚本就绪
- ✅ 回滚方案清晰

---

## 风险评估

### 技术风险

| 风险 | 影响 | 概率 | 缓解措施 |
|------|------|------|----------|
| LLM 生成不正确的修正方案 | 高 | 中 | 安全分类器 + 审批流程 |
| 执行失败无法回滚 | 高 | 低 | 完整的快照机制 |
| 成本超预算 | 中 | 低 | 成本监控 + 限流 |
| 性能不达标 | 中 | 低 | 异步执行 + 队列 |
| 审批流程太慢 | 中 | 中 | 合理的超时设置 |

### 业务风险

| 风险 | 影响 | 概率 | 缓解措施 |
|------|------|------|----------|
| 自动修复导致新问题 | 高 | 低 | 白名单机制 + 充分测试 |
| 审批人不及时响应 | 中 | 中 | 超时自动拒绝 |
| 用户不信任自动修复 | 中 | 中 | 完整的日志和审计 |

---

## 成功标准

### 功能标准

**必须满足**：
- [x] 能自动生成修正方案（准确率 >80%）
- [x] 白名单 playbook 能自动执行
- [x] 审批流程完整可用
- [x] 失败能自动回滚
- [x] 执行状态可追踪

**应该满足**：
- [ ] 10 个白名单 playbook 覆盖 >70% 常见问题
- [ ] 自动化率达到 30%
- [ ] MTTR <5 分钟（目标 2 分钟）

**可以稍后优化**：
- [ ] 支持自定义 playbook
- [ ] 多步骤修复
- [ ] 预测性修复

---

### 性能标准

| 指标 | 目标 | 验收 |
|------|------|------|
| 方案生成时间 | P95 <1s | 必须 |
| 执行时间（简单） | P95 <5s | 必须 |
| 执行时间（复杂） | P95 <30s | 应该 |
| 单次成本 | <$0.50 | 必须 |
| 月度成本 | <$50 | 应该 |
| 自动化率 | >30% | 应该 |

---

### 质量标准

**代码质量**：
- [ ] 测试覆盖率 >80%
- [ ] 所有测试通过
- [ ] 无严重 linter 警告
- [ ] 代码审查通过

**文档质量**：
- [ ] API 文档完整
- [ ] 部署文档清晰
- [ ] 故障排查指南完善
- [ ] 示例代码可运行

**安全质量**：
- [ ] 白名单机制有效
- [ ] 审批流程完整
- [ ] 回滚机制可靠
- [ ] 审计日志完整

---

## 预算和资源

### 人力预算

**开发**：1 人 × 12 天 = 12 人天  
**测试**：0.5 人 × 4 天 = 2 人天  
**部署**：0.5 人 × 2 天 = 1 人天  
**总计**：15 人天

### 技术成本

**开发成本**：$0（使用现有资源）  
**LLM 成本（测试）**：~$10  
**LLM 成本（生产，月度）**：<$50  
**基础设施**：$0（使用现有）

---

## 里程碑

```
Week 2.1 (Day 1-6):  核心引擎 ✅
  ├─ Day 1-2:  FixGenerator      ⏳
  ├─ Day 3-4:  Safety + Approval ⏳
  └─ Day 5-6:  Executor + 回滚    ⏳

Week 2.2 (Day 7-12): API + 部署 ⏳
  ├─ Day 7-8:  Admin API         ⏳
  ├─ Day 9-10: E2E 测试          ⏳
  └─ Day 11-12: 部署准备         ⏳
```

**关键决策点**：
- Day 3: 确认白名单 playbook（需 Owner 批准）
- Day 6: 中期评审（核心引擎是否达标）
- Day 10: E2E 测试通过（否则不部署）

---

## 附录

### A. 白名单 Playbook 候选（需 Owner 确认）

1. `refresh-credential-cache` - 刷新凭据缓存
2. `update-routing-weight` - 更新路由权重（±5%）
3. `clear-error-queue` - 清理错误队列
4. `retry-failed-tasks` - 重试失败任务
5. `update-rate-limit` - 更新限流配置（小幅）
6. `refresh-model-index` - 刷新模型索引
7. `clear-temp-data` - 清理临时数据
8. `update-timeout-config` - 更新超时配置
9. `refresh-dns-cache` - 刷新 DNS 缓存
10. `restart-worker` - 重启后台 worker（非关键）

### B. 修正方案示例

**输入**（PI 分析结果）：
```json
{
  "error_type": "credential_cache_stale",
  "root_cause": "Cache expired but not refreshed",
  "affected_credentials": ["cred-123"],
  "confidence": 0.95
}
```

**输出**（修正方案）：
```json
{
  "playbook": "refresh-credential-cache",
  "parameters": {
    "credential_ids": ["cred-123"],
    "force": true
  },
  "safety_level": "automatic",
  "estimated_impact": "low",
  "estimated_cost": 0.0,
  "rationale": "Stale cache is preventing credential use. Refresh will restore availability."
}
```

### C. 参考文档

- PI 分析系统架构：`docs/pi-agent-comprehensive-plan.md`
- Playbook 文档：（需要补充）
- Week 1 经验总结：`docs/session-title-week1-progress-2026-12-02.md`

---

**文档版本**: v1.0  
**创建日期**: 2026-12-03  
**状态**: 待 Owner 审批
