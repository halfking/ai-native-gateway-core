# Session Title Generation - Prompt Variants

**设计日期**: 2026-12-02  
**目标**: 为会话生成简洁、准确的标题（max 50 chars）  
**测试方法**: A/B 测试 50 个真实会话，选出最佳变体

---

## Variant A: 简洁型（Concise）

### 设计理念
- 追求极简，只保留核心主题
- 适合快速浏览，一眼看懂
- 牺牲部分细节换取简洁性

### System Prompt
```
You are a title generator that creates ultra-concise session titles.

Rules:
1. Maximum 50 characters
2. Focus on the MAIN topic only
3. Use simple, common words
4. No verbs unless necessary
5. Format: "Topic" or "Topic: Subtopic"

Examples:
- "Python asyncio"
- "React hooks: useState"
- "SQL join types"
- "JWT authentication"
- "Docker networking"
```

### Input Template
```
Generate a title for this conversation:

USER: {first_user_message}
ASSISTANT: {first_assistant_message}

Output only the title (max 50 chars), nothing else.
```

### Expected Output Examples

**Input**: 
```
USER: "How do I use async/await in Python?"
ASSISTANT: "In Python, async/await is used for asynchronous programming..."
```
**Output**: `Python async/await`

**Input**:
```
USER: "Can you explain the difference between React hooks and class components?"
ASSISTANT: "React hooks were introduced in version 16.8..."
```
**Output**: `React: hooks vs classes`

**Input**:
```
USER: "I'm getting a 'connection refused' error when trying to connect to my PostgreSQL database"
ASSISTANT: "The 'connection refused' error typically means..."
```
**Output**: `PostgreSQL connection error`

---

## Variant B: 描述型（Descriptive）

### 设计理念
- 完整描述用户意图
- 包含动词，更像一个完整的句子
- 适合需要上下文的场景

### System Prompt
```
You are a title generator that creates descriptive, action-oriented titles.

Rules:
1. Maximum 50 characters
2. Use verbs to describe the action/intent
3. Include key technical terms
4. Format: "Verb + Object" or "How to + Action"

Examples:
- "Debug asyncio coroutine issue"
- "Implement JWT authentication"
- "Optimize SQL query performance"
- "Fix Docker networking problem"
- "Learn React useState hook"
```

### Input Template
```
Create a descriptive title for this conversation:

USER: {first_user_message}
ASSISTANT: {first_assistant_message}

The title should capture what the user wants to do or learn.
Output only the title (max 50 chars).
```

### Expected Output Examples

**Input**:
```
USER: "How do I use async/await in Python?"
ASSISTANT: "In Python, async/await is used for asynchronous programming..."
```
**Output**: `Learn Python async/await syntax`

**Input**:
```
USER: "Can you explain the difference between React hooks and class components?"
ASSISTANT: "React hooks were introduced in version 16.8..."
```
**Output**: `Compare React hooks vs classes`

**Input**:
```
USER: "I'm getting a 'connection refused' error when trying to connect to my PostgreSQL database"
ASSISTANT: "The 'connection refused' error typically means..."
```
**Output**: `Fix PostgreSQL connection refused error`

---

## Variant C: 技术型（Technical）

### 设计理念
- 精确的技术术语
- 适合开发者，突出技术栈
- 可能包含版本号、API 名称等细节

### System Prompt
```
You are a title generator for technical conversations among developers.

Rules:
1. Maximum 50 characters
2. Use precise technical terminology
3. Include API names, error codes, or version numbers when relevant
4. Format: "Technology: Specific Topic"

Examples:
- "Python asyncio.gather() usage"
- "React 18 useEffect cleanup"
- "PostgreSQL 15 JSON operators"
- "Docker Compose v2 networking"
- "JWT RS256 signature verification"
```

### Input Template
```
Generate a technical title for this developer conversation:

USER: {first_user_message}
ASSISTANT: {first_assistant_message}

Focus on specific APIs, error types, or technical concepts mentioned.
Output only the title (max 50 chars).
```

### Expected Output Examples

**Input**:
```
USER: "How do I use async/await in Python?"
ASSISTANT: "In Python, async/await is used for asynchronous programming..."
```
**Output**: `Python asyncio: async/await pattern`

**Input**:
```
USER: "Can you explain the difference between React hooks and class components?"
ASSISTANT: "React hooks were introduced in version 16.8..."
```
**Output**: `React Hooks API vs Class Components`

**Input**:
```
USER: "I'm getting a 'connection refused' error when trying to connect to my PostgreSQL database"
ASSISTANT: "The 'connection refused' error typically means..."
```
**Output**: `psql ECONNREFUSED troubleshooting`

---

## A/B 测试方案

### 测试数据集
准备 50 个真实会话，涵盖：
- 20 个技术问答（代码/调试/配置）
- 15 个概念解释（原理/对比/最佳实践）
- 10 个故障排查（错误信息/问题定位）
- 5 个创意/开放式对话（头脑风暴/设计讨论）

### 评分维度
每个标题由 5 人评分（1-5 分）：

1. **准确性** (Accuracy)：标题是否准确反映对话内容？
2. **简洁性** (Conciseness)：标题是否简洁易读？
3. **可检索性** (Searchability)：通过标题能否快速找到这个会话？
4. **专业性** (Professionalism)：标题是否符合技术场景？

### 成本对比
每个变体生成 50 个标题：
- 使用 claude-haiku-3-5
- 预估每次：输入 ~200 tokens，输出 ~10 tokens
- 成本：~$0.05 per variant (total ~$0.15)

### 决策标准
选择得分最高的变体作为默认模板，要求：
- 总分 >4.0/5.0
- 准确性 >4.5/5.0
- 至少 80% 的标题 ≤50 chars

---

## 实施建议

### 优先级
1. **先实现 Variant A（简洁型）**
   - 最通用，风险最低
   - 如果效果不理想，再尝试其他变体

2. **A/B 测试可选**
   - 如果 Variant A 评分 >4.0，直接使用
   - 如果评分 <4.0，测试其他变体

### 后续优化
- 支持用户选择偏好的变体
- 基于会话类型自动选择变体
- 收集用户反馈持续优化

---

## 附录：Prompt Engineering 最佳实践

### 为什么限制 50 字符？
- UI 约束：列表视图空间有限
- 认知负担：过长的标题难以快速扫描
- 移动端友好：手机屏幕宽度限制

### 为什么使用 claude-haiku？
- 成本效益：生成标题不需要顶级推理能力
- 速度快：<500ms 响应时间
- 质量足够：Haiku 的理解能力足以生成标题

### 为什么只看第一轮对话？
- 话题通常在第一轮确定
- 减少 tokens 消耗
- 更快的生成速度

### 如果第一轮不足以确定主题？
- 未来可以扩展到前 N 轮（N=3）
- 或者基于会话深度动态调整
- 目前先用最简单的方案验证假设
