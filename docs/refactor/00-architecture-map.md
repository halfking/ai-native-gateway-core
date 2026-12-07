# 后端架构总览

**生成日期：** 2026-12-07  
**扫描工具：** codegraph v3.7.0 + 静态分析  
**任务：** 架构降熵 — Layer 2 后端业务逻辑扫描（架构总览）

---

## 1. 架构全景

### 1.1 核心指标

| 维度 | 数量 | 说明 |
|------|------|------|
| **Go 文件总数** | 2,684 | domains/ 目录下业务逻辑文件 |
| **代码总行数** | 673,949 | 全 domains/ 代码行数 |
| **符号总数** | 30,995 | 函数、类型、接口等 |
| **Domain 子模块数** | 83 | agent-ecosystem 到 ursm |
| **平均复杂度** | 认知 4.8 / 圈 4.7 | codegraph 全项目平均值 |
| **超标函数数** | 8,941 | 超过警告阈值的函数 |

### 1.2 技术栈

- **语言：** Go 1.21+
- **数据库：** PostgreSQL（主）+ Redis（缓存/队列）
- **HTTP 框架：** 标准库 `net/http` + 自定义 mux
- **测试：** Go 标准 testing + testify
- **依赖注入：** 手动依赖注入（无框架）

---

## 2. 模块结构

### 2.1 Top 15 大模块（按代码行数）

| 模块 | 文件数 | 代码行数 | 占比 | 说明 |
|------|--------|---------|------|------|
| **streaming** | 833 | 216,719 | 32.2% | LLM 请求处理、流式响应 |
| **hooks** | 387 | 97,565 | 14.5% | 可观测性、压缩、审计钩子 |
| **session** | 153 | 46,741 | 6.9% | 会话状态管理 |
| **dispatch** | 120 | 28,387 | 4.2% | 请求分发、路由 |
| **ursm** | 143 | 27,511 | 4.1% | 统一资源状态管理 v2 |
| **credential** | 71 | 21,243 | 3.2% | 凭证管理、熔断器 |
| **promptinjection** | 35 | 17,481 | 2.6% | Prompt 注入检测 |
| **transformation** | 52 | 11,098 | 1.6% | 请求/响应格式转换 |
| **reportrollup** | 28 | 10,231 | 1.5% | 报表汇总 |
| **attachments** | 42 | 9,676 | 1.4% | 附件处理 |
| **analysis** | 54 | 9,580 | 1.4% | 会话元数据分析 |
| **requestjourney** | 31 | 9,007 | 1.3% | 请求生命周期追踪 |
| **sanitizerules** | 41 | 8,517 | 1.3% | 敏感信息脱敏 |
| **providerprofile** | 39 | 8,135 | 1.2% | 上游 provider 画像 |
| **stats** | 38 | 7,355 | 1.1% | 统计聚合 |

**⚠️ 警告**：streaming 模块占据 32.2% 代码量，单模块过大。

### 2.2 核心入口文件

| 文件 | 行数 | 职责 | 复杂度 |
|------|------|------|--------|
| `cmd/gateway/main.go` | 9,708 | 程序入口、依赖注入 | ⚠️ 超标 |
| `domains/streaming/handler.go` | 10,991 | HTTP 请求处理主流程 | ⚠️ 超标 |
| `domains/streaming/executors/executor.go` | 4,417 | 执行器核心逻辑 | 正常 |
| `domains/streaming/executors/executor_chat.go` | 4,168 | Chat 模式执行器 | 正常 |
| `domains/dispatch/pipeline.go` | 2,212 | 分发管道 | 正常 |

---

## 3. 依赖关系

### 3.1 循环依赖检测

✅ **无循环依赖**（codegraph 验证通过）

### 3.2 单点依赖风险

#### ⚠️ 高风险：writeJSON/writeError 家族

**问题描述**：
- **10 个独立定义**散布在 10 个文件
- **4,312 次调用**分布在 290 个文件
- 缺乏统一的 HTTP 响应层

**定义位置**：
```
domains/streaming/handler.go:8775    writeJSON
domains/streaming/handler.go:9350    writeErrorJSON
domains/streaming/handler.go:9448    writeErrorJSONCtx
domains/streaming/handler.go:9453    writeErrorJSONWithDebug
domains/streaming/handler.go:9484    writeErrorJSONWithKind
domains/streaming/handler.go:9954    writeErrorAnthropicWithAlternatives
domains/streaming/handler.go:10064   writeErrorAnthropic
domains/streaming/handler.go:10102   writeErrorJSONWithKindProto
domains/streaming/handler.go:10113   writeErrorJSONWithDebugProto
domains/streaming/audio_mcp.go:92    writeJSONRPCError
domains/contextagent/http.go:29      writeJSON (重复定义)
domains/session/handler.go:366       writeErrorJSON (重复定义)
domains/attachments/handler.go:260   writeJSONOK
domains/attachments/handler.go:265   writeJSONError
cmd/gateway/telemetry_fallback_buffer_handler.go:164  writeJSON (重复定义)
```

**影响**：
- 修改响应格式需要改 10 处
- 无法统一添加中间件（如 CORS、安全头）
- 难以统一错误码规范

---

## 4. God Functions（上帝函数）

### 4.1 main() 函数

**位置**：`cmd/gateway/main.go:258-9456`

**规模**：
- 物理行数：9,199
- 有效代码行数：5,561
- 认知复杂度：**2458**（阈值 15，超标 163 倍）
- 圈复杂度：**1148**（阈值 10，超标 114 倍）
- 维护性指数：**0**（极低）

**职责混杂**：
1. 子命令路由（migrate, --version）
2. 全局初始化（metrics, logging, tracer）
3. 配置加载
4. 数据库连接
5. Redis 连接
6. 83 个 domain 组件装配
7. 60+ Phase 标记的功能迭代堆叠
8. 126 个 HTTP 路由注册
9. Graceful shutdown

**代码气味**：
- 68 个 `if dbConn != nil` 条件分支
- 大量匿名闭包直接赋值给字段
- Phase 标记混乱（Phase 1/2/3 交叉出现）
- 时间跨度 2026-06 至 2026-11（6 个月功能堆积）

### 4.2 serveWithExecutor() 函数

**位置**：`domains/streaming/handler.go:2083-6599`

**规模**：
- 物理行数：4,517
- 有效代码行数：3,106
- 认知复杂度：**1191**（阈值 15，超标 79 倍）
- 圈复杂度：**635**（阈值 10，超标 63 倍）
- 维护性指数：**0**（极低）

**职责链路**（40+ 阶段）：
1. 状态机初始化
2. Body 解析与 trace
3. API key 认证
4. 预算检查（3 级：key-level / tenant-level / team-level）
5. 配额检查（MaaS credits）
6. 团队月度预算闸
7. 会话循环守卫
8. 模型策略检查（pre-auto / post-auto）
9. Auto-route 决策
10. Mock 短路
11. Tool 扩展
12. Armor 安全检查
13. Durable snapshot 切点
14. 外部钩子（onRequest）
15. Meta-tool 扩展
16. Session handoff
17. 会话压缩
18. Prompt cache 注入
19. Memora prewarm
20. 重试循环（Goal mode）
21. Request survival（SR-W2）
22. Executor 调用
23. Response interceptor
24. 外部钩子（onResponse）
25. Telemetry 发射

**代码气味**：
- 两个巨型闭包（captureAndEmitFailure 27 行、captureAndEmitRateLimited 22 行）
- 98 次调用 writeJSON/writeError 变体
- 40+ 个 `// ──` 阶段分隔注释
- 大量 `if xxx != nil` 守卫
- 时间跨度 2026-06 至 2026-11（同步演化）

### 4.3 emitTelemetry() 函数

**位置**：`domains/streaming/handler.go:6624-7834`

**规模**：
- 物理行数：1,211
- 认知复杂度：**403**（超标 26 倍）
- 圈复杂度：**261**（超标 26 倍）

---

## 5. 架构问题清单

### 5.1 P0 问题（阻塞性）

#### P0-1：main() 函数 9,199 行超级 god function
**严重程度：** 🔴 极高  
**问题描述**：
- 单函数 9,199 行物理代码
- 认知复杂度 2458（超标 163 倍）
- 修改任何功能都需要理解整个函数
- Git blame 几乎无意义（每次提交跨越大段代码）

**根因分析**：
- 增量式开发模式：每个新功能直接在 main() 末尾追加
- 缺乏模块化设计：依赖注入全部在 main() 手工完成
- Phase 标记失控：Phase 1/2/3 交叉堆叠，无清晰分层

**影响**：
- IDE 卡顿（gopls 索引 9k 行）
- Code review 困难（单文件 PR 无法阅读）
- 测试覆盖率低（main() 函数无法单测）
- 新人上手周期 > 2 周

#### P0-2：serveWithExecutor() 函数 4,517 行超级 pipeline
**严重程度：** 🔴 极高  
**问题描述**：
- 单函数 4,517 行
- 认知复杂度 1191（超标 79 倍）
- 40+ 个阶段串行执行
- 修改任何阶段都可能影响其他阶段

**根因分析**：
- 管道式设计：所有请求处理阶段串在一个函数
- 中间件模式缺失：每个新需求直接插入 if 块
- 状态共享：40+ 个局部变量跨阶段传递

**影响**：
- 修改风险极高（牵一发动全身）
- 分支覆盖率计算失败（635 个圈）
- 无法并行优化（所有逻辑串行）
- Bug 定位困难（40+ 个可能出错点）

#### P0-3：writeJSON/writeError 单点依赖
**严重程度：** 🔴 高  
**问题描述**：
- 10 个独立定义散布在 10 个文件
- 4,312 次调用分布在 290 个文件
- 响应格式不统一（OpenAI / Anthropic / 自定义）

**根因分析**：
- 缺乏统一 HTTP 响应层
- 浅模块复制（每个 domain 自己定义）
- 历史债务堆积

**影响**：
- 修改响应格式需要改 10 处定义 + 4312 处调用
- 无法统一添加安全头 / CORS
- 错误码不一致（同一错误不同 domain 返回不同码）

#### P0-4：streaming 模块过大（21.7 万行）
**严重程度：** 🟡 中高  
**问题描述**：
- 833 个文件、216,719 行代码
- 单模块占全项目 32.2%
- handler.go 单文件 10,991 行

**根因分析**：
- 职责不清：streaming 承担了 HTTP、执行器、转换等多重职责
- 未按业务域拆分：Chat / Completions / Audio / Images 混在一起

**影响**：
- 编译慢（Go 编译器优化失效）
- 导入慢（依赖图复杂）
- 难以并行开发（多人改同一文件冲突频繁）

### 5.2 P1 问题（需优化）

#### P1-1：83 个 domain 子模块过度碎片化
**严重程度：** 🟡 中  
**问题描述**：
- 83 个一级子目录
- 部分模块只有 1-2 个文件（如 secretmask、events）
- 命名不一致（有的用复数 `analytics`，有的用单数 `analysis`）

**推荐**：
- 合并小模块（< 500 行的合并到相关大模块）
- 建立二级分类（如 `domains/observability/{telemetry,metrics,stats}`）

#### P1-2：Phase 标记混乱
**严重程度：** 🟡 中  
**问题描述**：
- Phase 1/2/3 在代码中交叉出现
- 时间标记不一致（有的写 Round 38，有的写 Phase 2）
- 无统一演进文档

**推荐**：
- 建立 Architecture Decision Record (ADR)
- Phase 标记改为 ADR 编号

---

## 6. 推荐治理路径

### 6.1 短期（1-2 周）

1. **提取 writeJSON/writeError 统一层**
   - 创建 `internal/httputil` 包
   - 迁移所有定义到统一包
   - 逐步替换调用（可用 AST 工具自动化）

2. **main() 函数 P0 拆分**
   - 提取数据库初始化 → `initDatabase()`
   - 提取 Redis 初始化 → `initRedis()`
   - 提取路由注册 → `registerRoutes(mux, deps)`
   - 保留主流程调用链

### 6.2 中期（1-2 月）

1. **serveWithExecutor() 管道化重构**
   - 建立中间件抽象 `type Middleware func(next Handler) Handler`
   - 每个阶段独立为中间件
   - 用链式组装替代单函数

2. **streaming 模块拆分**
   - 按协议拆分：`streaming/chat`、`streaming/audio`、`streaming/images`
   - handler.go 拆分为 `handler_chat.go`、`handler_audio.go` 等

### 6.3 长期（3-6 月）

1. **依赖注入容器化**
   - 引入轻量 DI 框架（如 `wire` 或自研）
   - main() 只保留容器构建 + 启动

2. **Domain 重组**
   - 按业务能力聚合（BFF 模式）
   - 建立二级分类

---

## 7. 参考资料

- [Go 项目布局标准](https://github.com/golang-standards/project-layout)
- [Clean Architecture in Go](https://threedots.tech/post/clean-architecture-in-go/)
- [Rule 42: 设计粒度规范](~/.claude/rules/42-feature-design-granularity.md)

---

**报告生成者：** Sonnet 5.5（后端架构扫描智能体）  
**数据来源：** codegraph v3.7.0 数据库（388MB，11574 文件索引）  
**下次更新：** 完成 P0 问题修复后
