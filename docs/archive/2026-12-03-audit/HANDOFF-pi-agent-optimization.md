# HANDOFF: PI 智能体全面优化项目

**交接日期**: 2026-12-02  
**交接人**: ZCode AI Agent  
**接手人**: [待分配]  
**项目周期**: 3 个月（12 周）  
**优先级**: P0（高）

---

## § 交接摘要

### 已完成工作

✅ **全面分析 PI 智能体现状**（2026-12-02）
- 深入分析了 10+ 个核心代码文件
- 识别出 6 个维度的自动取证系统
- 确认了 LLM 分析引擎的完整能力
- 发现了 3 个关键缺口（P0×2，P1×1）
- 整理了生产实证案例（r1057 节省 98% 排查时间）

✅ **完整优化方案设计**
- 创建了详细的技术方案文档（15KB）
- 设计了 4 个优先级模块（P0×2，P1×1，P2×2）
- 制定了 3 个月实施路线图
- 明确了 12 个度量指标（KPI）
- 识别了 5 个关键风险及缓解措施

✅ **文档交付**
- `/docs/pi-agent-comprehensive-plan.md` (完整方案)
- `/docs/HANDOFF-pi-agent-optimization.md` (本文档)
- 包含完整的代码改动点、API 设计、SQL 迁移

### 待执行工作

**核心任务清单**（按优先级排序）：

1. **P0-1: 标题总结功能** (Week 1-2, 2 周)
   - 状态：❌ 未开始
   - 阻塞项：无
   - 预估工时：10 人天
   - 关键交付：会话自动标题生成，<$0.10/session

2. **P0-2: 自动修正执行闭环** (Week 3-4, 2 周)
   - 状态：❌ 未开始
   - 阻塞项：需要 owner 批准 Safety Level 策略
   - 预估工时：12 人天
   - 关键交付：自动执行 + 回滚机制

3. **P1: 任务意图识别系统化** (Week 5-6, 2 周)
   - 状态：❌ 未开始
   - 阻塞项：需要完成 P0-1，P0-2
   - 预估工时：10 人天
   - 关键交付：分类准确率 >90%

4. **P2: 模型路由智能优化** (Week 7-11, 5 周)
   - 状态：❌ 未开始
   - 阻塞项：需要完成 P1
   - 预估工时：20 人天
   - 关键交付：P95 延迟降低 15%

5. **P2: 成本优化智能建议** (Week 9-10, 2 周)
   - 状态：❌ 未开始
   - 阻塞项：可与路由优化并行
   - 预估工时：10 人天
   - 关键交付：识别节省机会 >20%

---

## § 1. P0-1：标题总结功能

### § 1.1 任务概述

**目标**: 为会话自动生成简洁的标题（max 50 chars），提升会话管理体验。

**关键指标**:
- 人工评分 >4.0/5.0
- 成本 <$0.10/session
- P95 延迟 <500ms（异步）

### § 1.2 技术方案

**核心组件**:

```
1. domains/session/title_generator.go (新增)
   - GenerateTitle() 核心逻辑
   - 提示词模板管理
   - 成本控制（缓存）

2. admin/session_title_handler.go (新增)
   - POST /api/sessions/{id}/title/regenerate
   - PUT /api/sessions/{id}/title
   - GET /api/sessions?include_title=true

3. bg/session_title_worker.go (新增)
   - 异步生成队列
   - 批量处理优化

4. Schema 迁移
   - ADD COLUMN auto_title TEXT
   - ADD COLUMN title_version INT
   - ADD COLUMN is_manual_title BOOLEAN
```

**提示词模板**:
```
System: You are a session title generator. Generate a concise, descriptive title (max 50 chars) based on the conversation below.

User: {first_user_message}
Assistant: {first_assistant_message}

Output only the title, no explanation.
```

### § 1.3 执行步骤

**Day 1-2: 设计验证**
```bash
# 创建 3 个提示词变体
# A/B 测试 50 个真实会话
# 选出最佳模板
```

**Day 3-5: 核心实现**
```bash
# 创建文件
touch domains/session/title_generator.go
touch domains/session/title_generator_test.go

# 实现核心逻辑
# - GenerateTitle(ctx, session)
# - CacheKey(session) 
# - EstimateCost(session)
```

**Day 6-8: API 端点**
```bash
# 创建 handler
touch admin/session_title_handler.go

# 注册路由
# POST /api/sessions/{id}/title/regenerate
# PUT /api/sessions/{id}/title
```

**Day 9-10: 异步队列**
```bash
# 创建 worker
touch bg/session_title_worker.go

# 集成到会话创建流程
# telemetry/session.go
```

**Day 11-12: 前端集成**
```bash
# 管理界面展示标题
# 手动编辑功能
```

**Day 13-14: 验收**
```bash
# 100 个会话测试
# 人工评分收集
# 成本验证
```

### § 1.4 验收标准

```bash
# 运行测试
go test ./domains/session/ -v -count=1

# 验证指标
# - 生成成功率 >99%
# - 平均耗时 <300ms
# - 成本 <$0.10/session

# 人工评分
# - 随机抽取 100 个
# - 5 人评分取平均
# - 目标 >4.0/5.0
```

---

## § 2. P0-2：自动修正执行闭环

### § 2.1 任务概述

**目标**: 让 Playbook Engine 能够安全地自动执行修复动作。

**关键指标**:
- 10 个 playbook 自动执行，零误操作
- 自动回滚机制测试通过
- 执行历史可追溯

### § 2.2 技术方案

**Safety Level 分级**:

```go
type SafetyLevel string

const (
    SafetyLevelReadOnly     SafetyLevel = "read_only"      // 自动执行
    SafetyLevelConfigChange SafetyLevel = "config_change"  // 需审批
    SafetyLevelCodeChange   SafetyLevel = "code_change"    // 仅建议
)
```

**执行流程**:
```
PI 分析 → Playbook 匹配 → Safety Level 判定
                              ↓
        read_only → 自动执行 + 验证 + (失败则回滚)
        config_change → 生成审批单 → 人工批准 → 执行
        code_change → 生成方案文档 → 存档
```

### § 2.3 执行步骤

**Day 1-3: Safety Level 设计**
```bash
# 编辑文件
# domains/errorplaybook/plan.go
# - 增加 SafetyLevel 枚举
# - 更新 Plan 结构体

# 文档化策略
# docs/playbook-safety-strategy.md
```

**Day 4-7: 验证器实现**
```bash
# 创建新文件
touch domains/errorplaybook/execution_validator.go

# 实现验证逻辑
type ExecutionValidator struct {
    // 预期结果验证
    // 副作用检查
    // 性能影响监控
    // 错误率监控
}

func (v *ExecutionValidator) Validate(ctx, result) error
func (v *ExecutionValidator) Rollback(ctx, executionID) error
```

**Day 8-10: 回滚机制**
```bash
# 实现数据库事务回滚
# 实现配置版本化
# 实现状态快照

# 测试回滚
# - 模拟执行失败
# - 验证自动回滚
# - 验证状态恢复
```

**Day 11-12: 审批流程**
```bash
# 集成工单系统 API
# 实现审批单生成
# 实现审批状态查询
```

**Day 13-14: 验收**
```bash
# 准备 10 个 playbook 条目
# - 3 个 read_only
# - 4 个 config_change
# - 3 个 code_change

# 执行测试
# - read_only 自动执行通过
# - config_change 审批流程通过
# - code_change 生成方案文档

# 回滚测试
# - 模拟失败场景
# - 验证自动回滚
```

### § 2.4 Schema 迁移

```sql
-- sql/migrations/XXX_add_safety_level.sql

ALTER TABLE error_playbook_entries 
ADD COLUMN safety_level TEXT NOT NULL DEFAULT 'code_change';

CREATE INDEX idx_playbook_safety_level 
ON error_playbook_entries(safety_level);

ALTER TABLE error_playbook_entries
ADD COLUMN auto_execute BOOLEAN NOT NULL DEFAULT FALSE;

-- 执行历史表
CREATE TABLE playbook_execution_history (
    id BIGSERIAL PRIMARY KEY,
    playbook_id BIGINT NOT NULL REFERENCES error_playbook_entries(id),
    execution_id UUID NOT NULL,
    status TEXT NOT NULL, -- pending/running/success/failed/rolled_back
    started_at TIMESTAMPTZ NOT NULL,
    completed_at TIMESTAMPTZ,
    validation_result JSONB,
    error_message TEXT,
    rollback_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_playbook_execution_playbook 
ON playbook_execution_history(playbook_id, started_at DESC);
```

### § 2.5 验收标准

```bash
# 功能测试
go test ./domains/errorplaybook/ -v -count=1 -run TestAutoExecution
go test ./domains/errorplaybook/ -v -count=1 -run TestRollback

# 集成测试
# - 创建测试 playbook
# - 触发自动执行
# - 验证执行历史
# - 触发回滚
# - 验证回滚结果

# 审批流程测试
# - 创建 config_change playbook
# - 验证生成审批单
# - 模拟审批通过
# - 验证执行
```

---

## § 3. P1：任务意图识别系统化

### § 3.1 任务概述

**目标**: 建立系统化的任务意图识别体系，支持动态模型选择和路由优化。

**关键指标**:
- 分类准确率 >90%
- P95 延迟 <50ms
- 缓存命中率 >40%

### § 3.2 技术方案

**意图分类体系**:
```
1. InformationQuery (信息查询)
   - FactQuery: 事实查询
   - Explanation: 解释说明
   - Comparison: 比较分析

2. Generation (生成创作)
   - CodeGeneration: 代码生成
   - TextCreation: 文本创作
   - DataTransformation: 数据转换

3. Execution (任务执行)
   - Debugging: 调试分析
   - Optimization: 优化改进
   - MultiStep: 多步骤任务

4. Interactive (交互对话)
   - Brainstorming: 头脑风暴
   - Teaching: 教学辅导
   - Emotional: 情感支持
```

**三层识别策略**:
```
Layer 1: 快速规则 (<1ms)
  - 正则表达式匹配
  - 关键词识别
  - 长度/格式判断

Layer 2: 缓存查询 (<10ms)
  - 相似度匹配
  - Redis 缓存
  - TTL 1h

Layer 3: LLM 分类 (200-500ms)
  - Claude Haiku
  - 结构化输出
  - 置信度评分
```

### § 3.3 执行步骤

**Day 1-3: 分类体系定义**
```bash
# 创建文档
touch docs/intent-classification-taxonomy.md

# 定义标准
# - 4 大类定义
# - 子类定义
# - 示例数据集（500+）
```

**Day 4-8: 三层识别器实现**
```bash
# 创建核心文件
touch domains/intentrecognition/intent_classifier.go
touch domains/intentrecognition/quick_rules.go
touch domains/intentrecognition/cache.go
touch domains/intentrecognition/llm_classifier.go

# 实现核心逻辑
# - Layer 1: applyQuickRules()
# - Layer 2: FindSimilar()
# - Layer 3: llmClassify()
```

**Day 9-11: 动态模型选择集成**
```bash
# 编辑路由逻辑
# autoroute/model_selector.go

# 集成意图识别
# - 简单查询 → haiku
# - 代码生成 → sonnet
# - 复杂推理 → opus
```

**Day 12-13: 性能优化**
```bash
# 优化 Layer 1 规则
# - 编译正则表达式
# - 预计算关键词哈希

# 优化 Layer 2 缓存
# - 相似度算法优化
# - Redis pipeline

# 优化 Layer 3
# - 批量请求
# - 超时控制
```

**Day 14: 验收**
```bash
# 准备测试集（1000 条）
# 运行分类测试
go test ./domains/intentrecognition/ -v -count=1 -run TestAccuracy

# 性能测试
go test ./domains/intentrecognition/ -v -count=1 -run TestBenchmark

# 验证指标
# - 准确率 >90%
# - P95 延迟 <50ms
# - 缓存命中率 >40%
```

### § 3.4 验收标准

```bash
# 准确率测试
# - 准备 1000 条人工标注数据
# - 运行分类器
# - 计算准确率、精确率、召回率

# 性能测试
# - 1000 次分类请求
# - 记录每层延迟
# - 验证 P95 <50ms

# 缓存测试
# - 1000 次请求（含重复）
# - 验证缓存命中率 >40%
```

---

## § 4. Owner 决策清单

**立即需要决策的事项**:

### § 4.1 P0 决策（阻塞执行）

- [ ] **标题总结 LLM 成本预算**: 批准每月 $XXX 预算
- [ ] **标题总结提示词模板**: 从 3 个变体中选择 1 个
- [ ] **自动修正 Safety Level 策略**: 批准分级方案
- [ ] **自动修正审批流程**: 确认使用哪个工单系统
- [ ] **首批可自动执行的 playbook**: 批准 10 个条目清单

### § 4.2 P1 决策（影响后续）

- [ ] **意图分类体系**: 确认 4 大类是否足够
- [ ] **模型选择策略**: 批准基于意图的路由规则

### § 4.3 P2 决策（规划阶段）

- [ ] **灰度发布策略**: 确认 10% → 50% → 100% 的节奏
- [ ] **监控告警规则**: 批准告警阈值配置
- [ ] **成本优化建议**: 确认自动建议 vs 人工审核的边界

---

## § 5. 自动化执行提示词

### § 5.1 Week 1-2：标题总结（自动化）

**提示词 1: 设计提示词模板**
```
我需要为会话自动生成标题功能设计 LLM 提示词模板。

要求：
1. 分析 `domains/session/` 下的现有代码
2. 设计 3 个提示词变体（简洁型/描述型/技术型）
3. 每个变体包含：
   - System prompt
   - 输入格式（first_user_message, first_assistant_message）
   - 输出格式（纯文本，max 50 chars）
   - 示例（3-5 个）
4. 创建测试文件 `domains/session/title_generator_test.go`
5. 实现 A/B 测试逻辑

请逐步执行，每个文件创建后停下来让我验证。
```

**提示词 2: 实现核心逻辑**
```
基于上一步选定的提示词模板，实现标题生成核心逻辑。

任务：
1. 创建 `domains/session/title_generator.go`
2. 实现以下函数：
   - GenerateTitle(ctx context.Context, session Session) (string, error)
   - CacheKey(session Session) string
   - EstimateCost(session Session) float64
3. 集成 LLM 客户端（使用 claude-haiku-3-5）
4. 实现缓存逻辑（Redis，TTL 1h）
5. 实现成本控制（单次 <$0.10）
6. 编写单元测试

代码风格：
- 遵循项目现有风格
- 参考 `domains/promptinjection/error_analyzer.go` 的 LLM 调用模式
- 错误处理要完整
- 添加详细注释

请分步骤执行，每完成一个函数停下来。
```

**提示词 3: API 端点实现**
```
实现标题生成的 API 端点。

任务：
1. 创建 `admin/session_title_handler.go`
2. 实现 3 个端点：
   - POST /api/sessions/{id}/title/regenerate
   - PUT /api/sessions/{id}/title
   - GET /api/sessions?include_title=true
3. 权限控制：需要 JWT 认证
4. 错误处理：422/404/500 分流
5. 编写集成测试

参考：
- `admin/pi_analysis_evidence.go` 的 handler 风格
- `admin/error_playbook_handler.go` 的权限控制

请先实现 POST 端点，测试通过后再继续。
```

**提示词 4: Schema 迁移**
```
创建数据库迁移文件。

任务：
1. 创建迁移文件 `sql/migrations/XXX_add_session_title.sql`
2. 添加字段：
   - auto_title TEXT
   - title_version INT DEFAULT 1
   - is_manual_title BOOLEAN DEFAULT FALSE
   - title_generated_at TIMESTAMPTZ
3. 创建索引：
   - idx_sessions_auto_title ON sessions(auto_title)
4. 编写回滚脚本

注意：
- 使用 IF NOT EXISTS
- 考虑大表迁移的性能
- 在 211/245/154 三台上测试

请先在本地 PG 测试，成功后我再部署。
```

**提示词 5: 异步队列**
```
实现异步标题生成队列。

任务：
1. 创建 `bg/session_title_worker.go`
2. 实现 Worker：
   - ClaimPendingSessions() 领取待处理会话
   - ProcessBatch() 批量处理
   - UpdateTitle() 更新数据库
3. 集成到会话创建流程（telemetry/session.go）
4. 添加监控指标：
   - 生成成功率
   - 平均耗时
   - 队列长度
5. 编写单元测试

参考：
- `domains/promptinjection/error_analysis_worker.go`

请先实现 Worker，测试本地运行正常后再集成。
```

### § 5.2 Week 3-4：自动修正闭环（自动化）

**提示词 6: Safety Level 实现**
```
实现 Safety Level 分级机制。

任务：
1. 编辑 `domains/errorplaybook/plan.go`
2. 添加 SafetyLevel 枚举：
   type SafetyLevel string
   const (
       SafetyLevelReadOnly     SafetyLevel = "read_only"
       SafetyLevelConfigChange SafetyLevel = "config_change"
       SafetyLevelCodeChange   SafetyLevel = "code_change"
   )
3. 更新 Plan 结构体
4. 实现 ShouldAutoExecute(plan Plan) bool 判定逻辑
5. 编写单元测试

注意：
- 兼容现有 playbook 条目（默认 code_change）
- 编写迁移脚本

请逐步实现，先测试通过再继续。
```

**提示词 7: 执行验证器**
```
实现执行后验证器。

任务：
1. 创建 `domains/errorplaybook/execution_validator.go`
2. 实现 ExecutionValidator：
   type ExecutionValidator struct {
       db *sql.DB
       metrics MetricsCollector
   }
   
   func (v *ExecutionValidator) Validate(ctx, result) error
   func (v *ExecutionValidator) Rollback(ctx, executionID) error
   
3. 验证维度：
   - 预期结果验证（状态检查）
   - 副作用检查（意外变更）
   - 性能影响（延迟/错误率）
   - 错误率监控（执行后 5min 窗口）
   
4. 回滚逻辑：
   - 数据库事务回滚
   - 配置版本回退
   - 状态快照恢复
   
5. 编写完整的测试用例

参考：
- `domains/errorplaybook/engine.go` 的执行逻辑

请先实现 Validate，测试通过后再实现 Rollback。
```

**提示词 8: 审批流程集成**
```
集成工单系统审批流程。

任务：
1. 确认工单系统 API（需要 owner 提供）
2. 创建 `domains/errorplaybook/approval.go`
3. 实现审批单生成：
   - CreateApprovalTicket(plan Plan) (ticketID string, error)
   - GetTicketStatus(ticketID string) (ApprovalStatus, error)
   - ExecuteAfterApproval(ticketID string) error
4. 集成到 Engine
5. 编写模拟测试（mock 工单系统）

注意：
- 审批单包含完整上下文（plan/evidence/risk）
- 超时处理（24h 未审批自动取消）
- 审批历史记录

请先设计 API 接口，我确认后再实现。
```

### § 5.3 通用自动化提示词模板

**通用提示词：创建新功能模块**
```
我需要实现 [功能名称]。

背景：
[功能背景说明]

技术要求：
1. 创建文件：[文件路径列表]
2. 实现功能：[核心功能描述]
3. 集成点：[与现有代码的集成点]
4. 测试要求：[测试覆盖率/场景]

参考文件：
- [参考文件1]：[参考原因]
- [参考文件2]：[参考原因]

代码风格：
- 遵循项目现有风格
- 错误处理完整
- 添加详细注释
- 编写单元测试

执行方式：
请分步骤执行，每完成一个关键步骤停下来让我验证。
```

**通用提示词：编写测试用例**
```
为 [功能模块] 编写完整的测试用例。

测试文件：[测试文件路径]

测试要求：
1. 单元测试：
   - 覆盖所有公开函数
   - 正常路径 + 边界条件
   - 错误处理分支
2. 集成测试：
   - 端到端场景
   - 真实依赖（或 mock）
3. 性能测试：
   - Benchmark
   - 并发测试
4. 变异测试（如适用）

参考：
- [参考测试文件]

请逐个测试函数实现，每完成一组让我验证。
```

---

## § 6. 进度跟踪

### § 6.1 Week 1-2 检查点

**Day 7 检查点**:
- [ ] 提示词模板已选定
- [ ] 核心逻辑实现完成
- [ ] 单元测试通过
- [ ] 成本验证通过

**Day 14 检查点**:
- [ ] API 端点实现完成
- [ ] 异步队列运行正常
- [ ] 管理界面集成完成
- [ ] 100 个会话验收测试通过
- [ ] 人工评分 >4.0/5.0

### § 6.2 Week 3-4 检查点

**Day 7 检查点**:
- [ ] Safety Level 实现完成
- [ ] 执行验证器实现完成
- [ ] 单元测试通过
- [ ] 变异测试通过

**Day 14 检查点**:
- [ ] 回滚机制测试通过
- [ ] 审批流程集成完成
- [ ] 10 个 playbook 验收测试通过
- [ ] 执行历史可追溯

### § 6.3 每周同步会议

**议程模板**:
1. 上周完成情况回顾
2. 本周计划确认
3. 阻塞项讨论
4. Owner 决策事项
5. 风险更新

**参会人**:
- 项目负责人
- 后端工程师
- 前端工程师（Week 1-2）
- DevOps（Week 3-4）
- Owner（有决策项时）

---

## § 7. 联系方式

**项目文档**:
- 完整方案：`/docs/pi-agent-comprehensive-plan.md`
- 本交接文档：`/docs/HANDOFF-pi-agent-optimization.md`

**关键代码位置**:
- PI 取证系统：`admin/pi_analysis_evidence.go`
- LLM 分析引擎：`domains/promptinjection/error_analyzer.go`
- Playbook 引擎：`domains/errorplaybook/engine.go`

**参考文档（Memory）**:
- PI 智能体错误自动分析系统设计 (2026-11-17)
- PI 智能体完整交付 (2026-11-17)
- PI 分析取证轮完整交付 (2026-11-26)

**沟通渠道**:
- 技术问题：[待确定]
- Owner 决策：[待确定]
- 进度同步：[待确定]

---

**交接确认**:

- [ ] 接手人已阅读本文档
- [ ] 接手人已阅读完整方案文档
- [ ] Owner 决策清单已确认
- [ ] 第一周任务已明确
- [ ] 自动化提示词已测试

**交接日期**: _____________  
**接手人签名**: _____________  
**交接人签名**: ZCode AI Agent

---

**附录：快速启动命令**

```bash
# 1. 查看完整方案
cat /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go/docs/pi-agent-comprehensive-plan.md

# 2. 开始 Week 1 工作
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go

# 3. 创建分支
git checkout -b feature/pi-agent-title-generation

# 4. 开始第一个提示词（复制到 AI 助手）
# 见 § 5.1 提示词 1

# 5. 运行测试
go test ./domains/session/ -v -count=1

# 6. 提交代码
git add .
git commit -m "feat(session): implement title generation (Week 1 Day 1-2)"
git push origin feature/pi-agent-title-generation
```

---

**文档版本**: v1.0  
**最后更新**: 2026-12-02
