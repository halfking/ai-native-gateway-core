# PI 智能体全面优化方案

## 文档元信息

- **创建时间**: 2026-12-02
- **版本**: v1.0
- **状态**: 待执行
- **负责人**: 待分配
- **预计周期**: 3 个月（12 周）

---

## 一、执行摘要

### 1.1 核心发现

PI 智能体已具备完整的**错误分析与取证能力**，包括：
- ✅ 六维度自动取证系统（8秒预算内完成）
- ✅ LLM 驱动的根因分析引擎
- ✅ 错误处理手册系统（Playbook）
- ✅ 请求错误自动发现机制

但存在三个关键缺口：
- ❌ **标题总结**：用户明确需求但完全缺失（P0）
- ❌ **自动修正执行闭环**：引擎已实现但需安全策略（P0）
- ❌ **任务意图识别系统化**：有基础但未结构化（P1）

### 1.2 生产实证价值

从 memory 中的真实案例：
- **r1057 案例**：「如有此系统可节省 98% 排查时间」
- **PI 分析 401 故障**：4天130任务全401，自动识别并修复
- **三台全部署验证**：211/245/154 已生产运行

### 1.3 优化目标

- **效率提升**：MTTR 从 30min → 2min（↓93%）
- **自动化率**：60% 错误自动分析 + 30% 自动修复
- **成本控制**：标题总结 <$0.10/session，模型优化节省 20%

---

## 二、现状全景分析

### 2.1 已实现能力矩阵

#### A. 六维度自动取证系统（核心优势）

**实现位置**: `admin/pi_analysis_evidence.go` (814 行)

```
① 请求账本 (Request Ledger)
   - 模型/协议/状态/失败阶段/耗时/tokens
   - routing_attempts 路由尝试历史
   
② 上游尝试 (Upstream Attempts)
   - candidate_failure_logs_hot 表
   - 重试策略/错误码/延迟分布
   
③ 会话上下文 (Session Context)
   - 前后 30 分钟内最多 20 条相邻请求
   - 识别「前因后果」时间线
   
④ 同型错误分布 (Error Window)
   - 1 小时窗口内同类错误聚合
   - 区分「偶发」vs「持续发生」
   
⑤ 服务日志 (Service Logs)
   - 进程内日志缓冲（零 DB 查询）
   - 按请求 ID + WARN/ERROR 时间窗
   - 最多 40 行，覆盖窗口元数据
   
⑥ 错误处理手册 (Playbook)
   - error_playbook_entries 表
   - 置信度排序，最多 5 条
```

**关键设计原则**：
- 一路失败只降级不阻断（独立超时、独立 recover）
- 租户隔离按构造成立（每条 SQL 都带 tenant_id）
- 总预算 8 秒，单步 3 秒

#### B. LLM 分析引擎

**实现位置**: `domains/promptinjection/error_analyzer.go`

**输出结构**：
```go
type AnalysisResult struct {
    QueueID               int64
    AnalysisID            string
    RootCause             string              // 根因分析
    ErrorCategory         string              // 错误分类
    IsFalsePositive       bool                // 误报判定
    ConfidenceScore       float64             // 置信度
    SuggestedFix          string              // 修复建议
    RuleAdjustment        map[string]any      // 规则调整建议
    CodeChanges           map[string]any      // 代码变更建议
    SeverityLevel         string              // 严重程度
    ImpactScope           string              // 影响范围
    AffectedUsersEstimate int                 // 受影响用户估算
    SimilarCases          []map[string]any    // 相似案例
    PatternFrequency      int                 // 模式频率
    AnalysisDetails       map[string]any      // 分析详情
    LLMResponseRaw        string              // LLM 原始响应
    AnalysisDurationMs    int
    LLMTokensUsed         int
}
```

**工程化保障**：
- 批量处理（默认 10 条/批，可配置）
- 孤儿行回收（防止崩溃后卡在 processing）
- 进程内去重（inflight 集合）
- 版本化解析器（v2.0.0 容错解析）

#### C. 错误处理手册系统

**实现位置**: `domains/errorplaybook/` + `admin/error_playbook_handler.go`

**核心能力**：
- CRUD 管理界面（`/api/admin/error-playbook/*`）
- 手动执行接口（`/entries/{id}/execute`）
- 自动执行引擎（`errorplaybook.Engine`）
- 执行历史追踪（成功/失败计数、最后状态）
- 多种处置计划类型（plan_kind + 可扩展的 ActionRegistry）

**权限模型**：
- 写操作需 super_admin
- 读操作需 admin
- Fail-closed：无鉴权材料不注册端点

### 2.2 当前的阻塞点

#### P0 阻塞项

1. **标题总结缺失**
   - 现状：完全未实现
   - 影响：会话管理体验差，无法快速识别会话主题
   - 阻塞原因：设计缺失，非技术困难

2. **自动修正未闭环**
   - 现状：Playbook Engine 已实现，但 `auto_execute` 默认关闭
   - 影响：分析后仍需人工干预，自动化率低
   - 阻塞原因：需要明确的安全策略和分级执行方案

#### P1 阻塞项

3. **任务意图识别非系统化**
   - 现状：有基础判断但未结构化
   - 影响：无法基于意图优化路由和模型选择
   - 阻塞原因：缺少统一的分类体系和判断流程

---

## 三、优化方案详细设计

### 3.1 P0-1：标题总结功能（新增）

#### 3.1.1 设计思路

**触发时机**：
1. 会话首次请求时 → 基于第一轮对话生成标题
2. 会话深度变化时 → 重新总结（如话题转向）
3. 手动触发 → 管理界面/API 重新生成

**提示词模板**：
```
System: You are a session title generator. Generate a concise, descriptive title (max 50 chars) based on the conversation below.

User: {first_user_message}
Assistant: {first_assistant_message}
...

Output only the title, no explanation.
```

**存储设计**：
```sql
-- Schema 迁移
ALTER TABLE sessions ADD COLUMN auto_title TEXT;
ALTER TABLE sessions ADD COLUMN title_version INT DEFAULT 1;
ALTER TABLE sessions ADD COLUMN is_manual_title BOOLEAN DEFAULT FALSE;
ALTER TABLE sessions ADD COLUMN title_generated_at TIMESTAMPTZ;

-- 索引
CREATE INDEX idx_sessions_auto_title ON sessions(auto_title);
```

**API 设计**：
```
# 自动生成
POST /api/sessions/{id}/title/regenerate
Response: {
  "session_id": "...",
  "title": "...",
  "generated_at": "...",
  "token_used": 123
}

# 手动设置
PUT /api/sessions/{id}/title
Body: { "title": "..." }

# 批量获取
GET /api/sessions?include_title=true
```

**成本控制**：
- 使用轻量级模型（claude-haiku-3-5）
- 每次生成约 100-200 tokens
- 目标成本：<$0.10/session
- 缓存相似对话首轮（TTL 1h）

#### 3.1.2 实现要点

**代码改动点**：

1. **新增域包**：
```
domains/session/title_generator.go
domains/session/title_generator_test.go
```

2. **API 端点**：
```
admin/session_title_handler.go
```

3. **异步任务**：
```
bg/session_title_worker.go
```

4. **集成点**：
```
telemetry/session.go (创建时触发)
```

**验收标准**：
- [ ] 100 个会话测试，人工评分 >4.0/5.0
- [ ] P95 延迟 <500ms（异步生成）
- [ ] 成本 <$0.10/session
- [ ] 相似对话缓存命中率 >30%

---

### 3.2 P0-2：自动修正执行闭环

#### 3.2.1 安全分级策略

**Level 1: 只读类（自动执行）**
- 配置查询
- 状态检查
- 日志采样
- **安全级别**: `read_only`
- **自动执行**: `auto_execute=true`

**Level 2: 参数调整类（需审批）**
- 超时阈值调整
- 重试策略优化
- 缓存配置变更
- **安全级别**: `config_change`
- **自动执行**: `auto_execute=false`
- **流程**: 生成 PR/工单 → 人工审批 → 执行

**Level 3: 代码变更类（仅建议）**
- 逻辑修复
- 新增守卫
- 重构建议
- **安全级别**: `code_change`
- **自动执行**: `auto_execute=false`
- **流程**: 生成详细方案 → 存档 → 人工实施

#### 3.2.2 实施流程设计

```
┌─────────────────┐
│ PI 分析生成建议 │
└────────┬────────┘
         │
         ▼
┌─────────────────┐
│ Playbook 匹配   │
│ 已有条目        │
└────────┬────────┘
         │
         ▼
┌──────────────────────────────┐
│ 按 safety_level 决定：        │
│                               │
│ read_only → 自动执行 + 记录   │
│ config_change → 生成审批单    │
│ code_change → 生成方案文档    │
└────────┬─────────────────────┘
         │
         ▼
┌─────────────────┐
│ 执行后验证       │
│ + 回滚机制       │
└─────────────────┘
```

#### 3.2.3 执行后验证器

**验证维度**：
1. **预期结果验证**：执行后状态是否符合预期
2. **副作用检查**：是否产生未预期的变化
3. **性能影响**：是否导致性能劣化
4. **错误率监控**：执行后错误率变化

**自动回滚条件**：
- 验证失败
- 错误率上升 >20%
- P95 延迟劣化 >50%
- 人工触发

#### 3.2.4 代码改动点

```
# 新增字段
domains/errorplaybook/plan.go
- SafetyLevel 枚举（read_only/config_change/code_change）

# 决策逻辑
domains/errorplaybook/engine.go
- ShouldAutoExecute() 判定逻辑

# 验证器
domains/errorplaybook/execution_validator.go (新增)
- Validate() 执行后验证
- Rollback() 自动回滚

# Schema 迁移
sql/migrations/XXX_add_safety_level.sql
ALTER TABLE error_playbook_entries ADD COLUMN safety_level TEXT NOT NULL DEFAULT 'code_change';
CREATE INDEX idx_playbook_safety_level ON error_playbook_entries(safety_level);
```

**验收标准**：
- [ ] 10 个 playbook 条目自动执行，零误操作
- [ ] 自动回滚机制测试通过
- [ ] 审批流程集成（工单系统）
- [ ] 执行历史可追溯

---

### 3.3 P1：任务意图识别系统化

#### 3.3.1 意图分类体系

**定义"任务"**：

```
1. 信息查询类 (Information Query)
   - 事实查询（"Python 3.11 发布时间？"）
   - 解释说明（"解释什么是 CORS"）
   - 比较分析（"React vs Vue 对比"）
   
2. 生成创作类 (Generation)
   - 代码生成（"写一个快排函数"）
   - 文本创作（"写一篇产品介绍"）
   - 数据转换（"JSON 转 YAML"）
   
3. 任务执行类 (Execution)
   - 调试分析（"这段代码为什么报错"）
   - 优化改进（"优化这个 SQL 查询"）
   - 多步骤任务（"设计一个用户系统"）
   
4. 交互对话类 (Interactive)
   - 头脑风暴
   - 教学辅导
   - 情感支持
```

#### 3.3.2 分层识别策略

```go
// domains/intentrecognition/intent_classifier.go

type IntentClassifier struct {
    llm     LLMClient
    cache   *IntentCache // 相似意图缓存
    rules   []IntentRule // 轻量规则
}

type IntentResult struct {
    PrimaryIntent   IntentType       // 主意图
    SubIntents      []IntentType     // 子意图
    Confidence      float64          // 置信度
    Complexity      ComplexityLevel  // 任务复杂度
    EstimatedTokens int              // 预估 token 消耗
    SuggestedModel  string           // 推荐模型
}

// 分层识别策略
func (ic *IntentClassifier) Classify(ctx context.Context, req Request) (*IntentResult, error) {
    // Layer 1: 快速规则（正则/关键词，<1ms）
    if quickResult := ic.applyQuickRules(req); quickResult != nil {
        return quickResult, nil
    }
    
    // Layer 2: 缓存查询（相似意图，<10ms）
    if cached := ic.cache.FindSimilar(req); cached != nil {
        return cached, nil
    }
    
    // Layer 3: LLM 分类（200-500ms）
    return ic.llmClassify(ctx, req)
}
```

#### 3.3.3 应用场景

**1. 动态模型选择**：
```
简单查询 → claude-haiku-3
代码生成 → claude-sonnet-4
复杂推理 → claude-opus-4
```

**2. 预算预警**：
```
识别到"多步骤任务" → 提示用户可能消耗较多 tokens
```

**3. 路由优化**：
```
批量任务 → 路由到高并发节点
实时对话 → 路由到低延迟节点
```

#### 3.3.4 验收标准

- [ ] 1000 次分类，准确率 >90%
- [ ] P95 延迟 <50ms（快速规则）
- [ ] 缓存命中率 >40%
- [ ] 模型选择正确率 >85%

---

### 3.4 P2：模型路由智能优化

#### 3.4.1 数据收集层

**新增表**：
```sql
CREATE TABLE routing_decision_history (
    id BIGSERIAL PRIMARY KEY,
    request_id TEXT NOT NULL,
    tenant_id TEXT NOT NULL,
    model TEXT NOT NULL,
    provider_id INT NOT NULL,
    credential_id INT,
    success BOOLEAN NOT NULL,
    latency_ms INT NOT NULL,
    error_kind TEXT,
    tokens_used INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_routing_history_time ON routing_decision_history(created_at DESC);
CREATE INDEX idx_routing_history_model ON routing_decision_history(model, provider_id);
```

**聚合统计**：
```sql
CREATE MATERIALIZED VIEW routing_model_stats_1h AS
SELECT 
    model,
    provider_id,
    COUNT(*) as total_requests,
    COUNT(*) FILTER (WHERE success) as success_count,
    AVG(latency_ms) as avg_latency_ms,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY latency_ms) as p95_latency_ms,
    time_bucket('1 hour', created_at) as hour_bucket
FROM routing_decision_history
WHERE created_at > NOW() - INTERVAL '7 days'
GROUP BY model, provider_id, hour_bucket;
```

#### 3.4.2 智能路由层

**健康度评分**：
```go
func calculateHealthScore(stats NodeStats) float64 {
    successRate := float64(stats.SuccessCount) / float64(stats.TotalRequests)
    latencyScore := 1.0 - (stats.AvgLatency / stats.MaxLatency)
    availabilityRate := float64(stats.AvailableTime) / float64(stats.TotalTime)
    errorRate := float64(stats.ErrorCount) / float64(stats.TotalRequests)
    
    score := successRate*0.4 + 
             latencyScore*0.3 + 
             availabilityRate*0.2 + 
             (1.0-errorRate)*0.1
    
    return score
}
```

**动态权重调整**：
```go
func adjustWeights(nodes []Node, currentLoad LoadMetrics) []Node {
    for i := range nodes {
        // 高峰期降低慢节点权重
        if currentLoad.IsHighTraffic && nodes[i].P95Latency > threshold {
            nodes[i].Weight *= 0.5
        }
        
        // 新节点逐步升权（gradual rollout）
        if nodes[i].IsNew && nodes[i].Age < 24*time.Hour {
            nodes[i].Weight = min(nodes[i].Weight*1.1, 1.0)
        }
        
        // 故障节点指数退避
        if nodes[i].ErrorRate > 0.1 {
            nodes[i].Weight *= 0.3
        }
    }
    return nodes
}
```

#### 3.4.3 实施路径

**Phase 1: 数据收集（2周）**
- [ ] 迁移增加 routing_decision_history 表
- [ ] Background worker 聚合统计
- [ ] 监控仪表盘（Grafana）

**Phase 2: 离线分析（2周）**
- [ ] 生成健康度报告
- [ ] 识别路由模式
- [ ] A/B 测试方案设计

**Phase 3: 在线应用（4周）**
- [ ] 智能路由引擎实现
- [ ] A/B 测试（10% → 50% → 100%）
- [ ] 灰度发布验证

---

### 3.5 P2：成本优化智能建议

#### 3.5.1 分析维度

**1. 租户级成本分析**：
```sql
-- Top N 高消耗租户
SELECT 
    tenant_id,
    COUNT(*) as request_count,
    SUM(prompt_tokens + completion_tokens) as total_tokens,
    SUM(estimated_cost_usd) as total_cost_usd,
    AVG(estimated_cost_usd) as avg_cost_per_request
FROM request_logs
WHERE ts > NOW() - INTERVAL '7 days'
GROUP BY tenant_id
ORDER BY total_cost_usd DESC
LIMIT 10;
```

**2. 模型选择优化**：
```sql
-- 识别"过度配置"
SELECT 
    r.tenant_id,
    r.client_model,
    COUNT(*) as request_count,
    AVG(r.total_tokens) as avg_tokens,
    -- 假设识别到的简单查询
    COUNT(*) FILTER (WHERE r.prompt_tokens < 100) as simple_query_count
FROM request_logs r
WHERE r.client_model = 'claude-opus-4'
  AND r.ts > NOW() - INTERVAL '7 days'
GROUP BY r.tenant_id, r.client_model
HAVING COUNT(*) FILTER (WHERE r.prompt_tokens < 100) > COUNT(*) * 0.5;
```

**3. 重试策略优化**：
```sql
-- 识别"无效重试"
SELECT 
    error_kind,
    provider_id,
    COUNT(*) as retry_count,
    COUNT(DISTINCT request_id) as affected_requests
FROM candidate_failure_logs_hot
WHERE ts > NOW() - INTERVAL '24 hours'
  AND retryable = false  -- 标记为不可重试但仍在重试
GROUP BY error_kind, provider_id
HAVING COUNT(*) > 10;
```

#### 3.5.2 推荐 API

```
POST /api/admin/cost-analysis/recommendations
Response: {
  "tenant_id": "acme",
  "period": "last_7_days",
  "total_cost_usd": 1250.00,
  "recommendations": [
    {
      "type": "model_downgrade",
      "current": "claude-opus-4",
      "suggested": "claude-sonnet-4",
      "affected_requests_pct": 65,
      "estimated_savings_usd": 480.00,
      "quality_impact": "minimal (task complexity analysis shows 65% requests are simple queries)",
      "confidence": 0.92,
      "action": "auto_suggest"  // 或 "manual_review"
    },
    {
      "type": "retry_optimization",
      "issue": "auth_failed errors retried 3x (never succeed)",
      "suggestion": "fail-fast on auth_failed, add playbook entry",
      "estimated_savings_usd": 85.00,
      "confidence": 0.98,
      "action": "auto_fix"
    },
    {
      "type": "caching_opportunity",
      "pattern": "repeated 'explain CORS' queries (87 times)",
      "suggestion": "enable response caching for FAQ queries",
      "estimated_savings_usd": 65.00,
      "confidence": 0.85,
      "action": "auto_suggest"
    }
  ],
  "total_potential_savings_usd": 630.00
}
```

---

## 四、实施路线图（3 个月）

### 第 1 个月：P0 功能闭环

#### Week 1-2：标题总结
- [ ] **Day 1-2**: 设计 prompt 模板（3 个变体 A/B 测试）
- [ ] **Day 3-5**: Schema 迁移 + 核心逻辑实现
  - `domains/session/title_generator.go`
  - `domains/session/title_generator_test.go`
- [ ] **Day 6-8**: API 实现
  - `admin/session_title_handler.go`
  - `POST /api/sessions/{id}/title/regenerate`
  - `PUT /api/sessions/{id}/title`
- [ ] **Day 9-10**: 异步任务队列
  - `bg/session_title_worker.go`
  - 集成到会话创建流程
- [ ] **Day 11-12**: 管理界面集成
- [ ] **Day 13-14**: 验收测试
  - 100 个会话测试，人工评分 >4.0/5.0
  - 成本验证 <$0.10/session

#### Week 3-4：自动修正闭环
- [ ] **Day 1-3**: Safety level 分级设计
  - 文档化安全策略
  - `domains/errorplaybook/plan.go` 增加 SafetyLevel
- [ ] **Day 4-7**: 执行后验证器实现
  - `domains/errorplaybook/execution_validator.go`
  - 验证逻辑 + 回滚机制
- [ ] **Day 8-10**: 回滚机制
  - 数据库事务回滚
  - 配置回滚（版本化）
- [ ] **Day 11-12**: 审批流程（工单系统集成）
- [ ] **Day 13-14**: 验收测试
  - 10 个 playbook 条目自动执行
  - 零误操作验证

### 第 2 个月：P1 功能智能化

#### Week 5-6：任务意图识别
- [ ] **Day 1-3**: 意图分类体系定义
  - 4 大类 × 子类
  - 文档化分类标准
- [ ] **Day 4-8**: 三层识别器实现
  - Layer 1: 快速规则（正则/关键词）
  - Layer 2: 缓存查询
  - Layer 3: LLM 分类
- [ ] **Day 9-11**: 动态模型选择集成
  - 基于意图的路由逻辑
- [ ] **Day 12-13**: 性能优化
  - 目标：P95 延迟 <50ms
- [ ] **Day 14**: 验收测试
  - 1000 次分类，准确率 >90%

#### Week 7-8：路由智能优化（Phase 1+2）
- [ ] **Day 1-5**: 数据收集管道
  - `routing_decision_history` 表
  - Background worker 实现
- [ ] **Day 6-10**: 聚合统计 worker
  - 物化视图
  - 健康度计算
- [ ] **Day 11-14**: 离线分析报告
  - 生成第一份健康度报告
  - 识别路由模式

### 第 3 个月：P2 功能与生产化

#### Week 9-10：成本优化建议
- [ ] **Day 1-5**: 成本分析引擎
  - SQL 查询逻辑
  - 分析算法实现
- [ ] **Day 6-10**: 推荐算法实现
  - 模型降级建议
  - 重试优化建议
  - 缓存机会识别
- [ ] **Day 11-12**: 管理界面展示
- [ ] **Day 13-14**: 验收测试
  - 识别 3 个租户优化机会
  - 预估节省 >20%

#### Week 11：路由智能优化（Phase 3）
- [ ] **Day 1-5**: 在线应用集成
  - 智能路由引擎
  - 动态权重调整
- [ ] **Day 6-7**: A/B 测试框架
- [ ] **Day 8-10**: 灰度发布（10% 流量）
- [ ] **Day 11-14**: 验收测试
  - P95 延迟降低 15%
  - 成功率提升 2%

#### Week 12：生产化与文档
- [ ] **Day 1-3**: 监控仪表盘（Grafana）
- [ ] **Day 4-6**: 告警规则配置
- [ ] **Day 7-9**: 操作手册（Runbook）
- [ ] **Day 10-12**: 架构文档更新
- [ ] **Day 13-14**: Owner 终验，全量上线

---

## 五、关键风险与缓解

### 5.1 风险矩阵

| 风险 | 影响 | 概率 | 缓解措施 |
|-----|------|------|---------|
| **LLM 成本失控** | 高 | 中 | 1. 严格的预算上限（租户/月）<br>2. 降级策略（超预算用 haiku）<br>3. 缓存相似请求（TTL 1h）|
| **自动修正误操作** | 高 | 低 | 1. Safety level 分级<br>2. Dry-run 模式<br>3. 自动回滚机制<br>4. 人工审批闸门 |
| **性能劣化** | 中 | 中 | 1. 异步处理（非关键路径）<br>2. 超时保护（8s 总预算）<br>3. 降级方案（LLM 不可用时跳过）|
| **数据隐私** | 高 | 低 | 1. PII 脱敏（已有 sanitize 层）<br>2. 租户隔离（RLS）<br>3. 日志脱敏（取证时）|
| **误报/漏报** | 中 | 中 | 1. 置信度阈值（<0.7 人工复核）<br>2. 反馈循环（用户标记误报）<br>3. 定期模型重训练 |
| **并发车道冲突** | 中 | 高 | 1. 明确文件归属<br>2. 推送前 FF 检查<br>3. 冲突时双方都保留 |

### 5.2 回滚计划

**各功能模块的回滚策略**：

1. **标题总结**：
   - 关闭异步生成开关
   - 回滚数据库迁移（DROP COLUMN）
   - 移除 API 端点注册

2. **自动修正**：
   - 全局关闭 `auto_execute`
   - 恢复人工审批流程
   - 保留执行历史

3. **意图识别**：
   - 回退到静态规则
   - 移除 LLM 调用
   - 保留缓存数据

4. **智能路由**：
   - 切回静态配置
   - 保留统计数据
   - 移除动态权重

---

## 六、度量指标（KPI）

### 6.1 效率指标

| 指标 | 基线 | 目标 | 测量方式 |
|-----|------|------|---------|
| **MTTR (Mean Time To Resolve)** | 30min | 2min | 从错误发现到修复完成的时间 |
| **自动化率 - 分析** | 10% | 60% | 自动分析的错误数 / 总错误数 |
| **自动化率 - 修复** | 0% | 30% | 自动修复的错误数 / 可修复错误数 |
| **分析准确率** | N/A | >85% | 人工验证标注集（需建立） |

### 6.2 成本指标

| 指标 | 基线 | 目标 | 测量方式 |
|-----|------|------|---------|
| **标题总结成本** | N/A | <$0.10/session | LLM API 调用成本 |
| **分析成本** | N/A | <$0.50/analysis | LLM API + 取证成本 |
| **总体成本节省** | 0% | 20% | 通过模型优化建议节省的金额 |
| **误操作成本** | N/A | 接近 0 | 自动修正导致的损失 |

### 6.3 用户体验指标

| 指标 | 基线 | 目标 | 测量方式 |
|-----|------|------|---------|
| **标题质量评分** | N/A | >4.0/5.0 | 人工抽样评估（每周 100 个） |
| **误报率** | N/A | <5% | PI 检测误报数 / 总检测数 |
| **漏报率** | N/A | <10% | 错误发现漏报数 / 总错误数 |
| **自动修正成功率** | N/A | >95% | 自动修复成功数 / 总尝试数 |

### 6.4 监控仪表盘

**Grafana 面板设计**：

```
┌─────────────────────────────────────────────────────┐
│ PI 智能体 - 核心指标                                  │
├─────────────────────────────────────────────────────┤
│ MTTR: 2.3min ↓87% │ 自动化率: 58% ↑48% │ 成本节省: 18% │
├─────────────────────────────────────────────────────┤
│ ┌─────────────────┐  ┌─────────────────┐           │
│ │ 错误分析趋势     │  │ 自动修复趋势     │           │
│ │ (每小时)         │  │ (每天)           │           │
│ └─────────────────┘  └─────────────────┘           │
│ ┌─────────────────┐  ┌─────────────────┐           │
│ │ 置信度分布       │  │ Safety Level分布 │           │
│ └─────────────────┘  └─────────────────┘           │
│ ┌─────────────────────────────────────┐             │
│ │ Top 10 错误类型（本周）              │             │
│ └─────────────────────────────────────┘             │
└─────────────────────────────────────────────────────┘
```

---

## 七、依赖与前置条件

### 7.1 技术依赖

- ✅ PostgreSQL 17+ (已满足)
- ✅ Go 1.27+ (已满足)
- ✅ Docker (已满足)
- ✅ LLM API (Claude/GPT) (已满足)
- ⚠️ Grafana (需部署)
- ⚠️ 工单系统集成 (需确认)

### 7.2 人力资源

**建议团队配置**：
- **1 名后端工程师**（全职）：核心逻辑实现
- **1 名前端工程师**（50% 时间）：管理界面
- **1 名 DevOps**（20% 时间）：部署与监控
- **1 名 AI/ML 工程师**（30% 时间）：提示词优化
- **1 名 QA**（50% 时间）：测试与验收

### 7.3 Owner 决策清单

**需要明确决策的事项**：

1. **标题总结**：
   - [ ] 批准 LLM 成本预算（估算 $XXX/月）
   - [ ] 确认提示词模板（3 个变体）
   - [ ] 批准异步任务队列方案

2. **自动修正**：
   - [ ] 批准 Safety Level 分级策略
   - [ ] 确认审批流程（哪个工单系统）
   - [ ] 批准首批 10 个可自动执行的 playbook 条目

3. **意图识别**：
   - [ ] 确认分类体系（4 大类是否足够）
   - [ ] 批准模型选择策略

4. **部署计划**：
   - [ ] 确认灰度发布策略（10% → 50% → 100%）
   - [ ] 批准监控告警规则

---

## 八、附录

### 8.1 相关文档

- [PI 智能体错误自动分析系统设计 (2026-11-17)](memory://pi-agent-error-analysis-system-design-2026-11-17)
- [PI 智能体完整交付 (2026-11-17)](memory://pi-agent-integration-complete-2026-11-17)
- [PI 分析取证轮完整交付 (2026-11-26)](memory://pi-analysis-forensics-complete-2026-11-26)
- 核心代码：
  - `admin/pi_analysis_evidence.go` (814 行)
  - `domains/promptinjection/error_analyzer.go` (40 KB)
  - `domains/errorplaybook/engine.go`

### 8.2 变更历史

| 版本 | 日期 | 作者 | 变更说明 |
|-----|------|------|---------|
| v1.0 | 2026-12-02 | ZCode | 初始版本 |

---

**文档结束**
