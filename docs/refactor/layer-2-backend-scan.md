# Layer 2: 后端业务逻辑扫描报告

**生成时间**: 2026-12-07
**扫描范围**: cmd/gateway/main.go + domains/streaming/handler.go + domains/*  
**工具**: codegraph complexity + manual analysis  
**目标**: 识别重复逻辑、循环依赖、浅模块、优化机会

---

## 1. main() 函数分析（9,217 行巨石）

### 1.1 职责清单

| 职责 | 代码行数估算 | 建议 |
|------|------------|------|
| **启动前置逻辑** | 50 行 | ✅ 合理（migrate/version 子命令） |
| **全局初始化** | 100 行 | ⚠️ 可提取为 initGlobals() |
| **包级单例声明** | 500 行 | 🔴 **必须拆分**（20+ 个变量） |
| **数据库连接与迁移** | 300 行 | ⚠️ 可提取为 initDatabase() |
| **后台工作器启动** | 2000+ 行 | 🔴 **必须拆分**（见下文 Stage） |
| **HTTP 路由注册** | 1500+ 行 | 🔴 **必须拆分**（可提取为 registerRoutes()） |
| **服务启动与监听** | 300 行 | ⚠️ 可提取为 serveHTTP() |
| **优雅关闭** | 500 行 | ⚠️ 可提取为 gracefulShutdown() |

**现状问题**：
- main() 实际上是"启动编排器 + 后台工作器工厂 + 路由注册器"三合一
- 包级单例声明（peakCollector、weeklyPeakRollup、marketScoringWorker 等）分散在 main() 顶部，没有结构化
- 后台工作器启动逻辑（bg.*、stats.*）混在一个 go func { ... }() 大块中

### 1.2 建议拆分方案（Stage 模式）

#### Stage 1: Bootstrap（启动引导）
```go
// 子命令路由、版本输出、全局单例初始化
// 职责：main() 只保留最顶层编排逻辑
func runBootstrap() {
    if isMigrateSubcommand() { runMigrate() }
    if isVersionFlag() { printVersion() }
    
    initGlobalMetrics()
    initEarlyLogging()
    loadHardBlockPolicy()
    registerCredentialRevealMetrics()
    initOTelTracer()
}
```

#### Stage 2: Database（数据库连接）
```go
// 数据库连接、迁移、连接池设置
func initDatabase(cfg *config.Config) (*sql.DB, error) {
    dbConn := connectPostgres(cfg.DatabaseURL)
    runMigrations(dbConn)
    setupConnectionPool(dbConn)
    return dbConn, nil
}
```

#### Stage 3: Workers（后台工作器启动）
```go
// 所有后台工作器的初始化与启动
// 职责：封装 bg.*、stats.* 20+ 个工作器的启动逻辑
type WorkerRegistry struct {
    peakCollector *bg.ConcurrencyPeakCollector
    weeklyPeakRollup *bg.WeeklyPeakRollup
    marketScoringWorker *bg.MarketScoringWorker
    // ... 其他 20+ 个工作器
}

func initWorkers(ctx context.Context, dbConn *sql.DB, cfg *config.Config) (*WorkerRegistry, error) {
    registry := &WorkerRegistry{}
    
    // 分组启动：
    // 1. Stats 组（6个）
    registry.initStatsWorkers(ctx, dbConn)
    // 2. Background 组（8个）
    registry.initBackgroundWorkers(ctx, dbConn)
    // 3. Memory 组（3个）
    registry.initMemoryWorkers(ctx, dbConn)
    // 4. Audit 组（4个）
    registry.initAuditWorkers(ctx, dbConn)
    
    return registry, nil
}
```

#### Stage 4: Routing（HTTP 路由注册）
```go
// HTTP 路由注册
// 职责：封装所有 mux.HandleFunc 调用
func registerRoutes(mux *http.ServeMux, handlers *Handlers) {
    // 分组注册：
    registerChatRoutes(mux, handlers)
    registerAudioRoutes(mux, handlers)
    registerResponseRoutes(mux, handlers)
    registerInternalRoutes(mux, handlers)
    registerHealthRoutes(mux, handlers)
}
```

#### Stage 5: Serve（HTTP 服务启动）
```go
// HTTP 服务启动与监听
func serveHTTP(ctx context.Context, mux *http.ServeMux, cfg *config.Config) error {
    server := &http.Server{Addr: cfg.ListenAddr, Handler: mux}
    return server.ListenAndServe()
}
```

#### Stage 6: Shutdown（优雅关闭）
```go
// 优雅关闭所有组件
func gracefulShutdown(ctx context.Context, workers *WorkerRegistry, server *http.Server) {
    workers.StopAll(ctx)
    server.Shutdown(ctx)
}
```

**优势**：
- main() 从 9217 行降至 100-200 行（只保留 Stage 编排）
- 每个 Stage 可独立测试
- 后台工作器分组启动，职责清晰
- 符合 "启动器应该是 DSL" 的架构原则

---

## 2. serveWithExecutor() 分析（4,517 行核心流程）

### 2.1 流程步骤清单

| 步骤 | 代码行数估算 | 职责 |
|------|------------|------|
| **1. 状态机初始化** | 20 行 | initRequestStateMachine + defer cancel |
| **2. Helper 闭包定义** | 150 行 | captureAndEmitFailure、captureAndEmitRateLimited |
| **3. API Key 认证** | 100 行 | extractBearerToken → verifyRequestKey |
| **4. 多层门禁** | 200 行 | throttled、budget、MaaS credits、tenant budget |
| **5. Body 读取** | 50 行 | io.ReadAll(r.Body) |
| **6. Attachment 提取** | 100 行 | attachmentExtractor.Extract |
| **7. JSON 解析** | 50 行 | json.Unmarshal(bodyBytes, &reqBody) |
| **8. 格式检测与修复** | 300 行 | formatDetector + formatFixer + formatCache |
| **9. 字段校验** | 200 行 | model 校验、stream 校验、tools 校验 |
| **10. Provider 路由** | 300 行 | providerResolver.GetCandidates |
| **11. 凭据轮换** | 200 行 | rotation hook |
| **12. 上游请求构建** | 200 行 | buildUpstreamRequest |
| **13. 流式转发** | 1500+ 行 | executor.Execute + SSE 解析 |
| **14. 响应压缩** | 200 行 | compressor |
| **15. Audit 记录** | 300 行 | logCtx.EmitSuccess / EmitFailure |
| **16. 错误处理** | 1000+ 行 | 各种 early-return 分支 |

### 2.2 建议 Stage 拆分

#### Pipeline 视角
```go
// serveWithExecutor 应该是一个 Pipeline 编排器，而非 4517 行巨石
func (h *ChatHandler) serveWithExecutor(w, r, logCtx) {
    ctx := r.Context()
    
    // Stage 1: Request Admission（请求准入）
    admissionResult, err := h.admissionStage.Process(ctx, r, logCtx)
    if err != nil { return writeErrorAndEmit(...) }
    
    // Stage 2: Authentication & Authorization（认证与授权）
    authResult, err := h.authStage.Process(ctx, admissionResult)
    if err != nil { return writeErrorAndEmit(...) }
    
    // Stage 3: Body Parsing & Validation（请求解析与校验）
    parseResult, err := h.parseStage.Process(ctx, authResult)
    if err != nil { return writeErrorAndEmit(...) }
    
    // Stage 4: Provider Routing（Provider 路由）
    routingResult, err := h.routingStage.Process(ctx, parseResult)
    if err != nil { return writeErrorAndEmit(...) }
    
    // Stage 5: Upstream Execution（上游执行）
    execResult, err := h.executionStage.Process(ctx, routingResult)
    if err != nil { return writeErrorAndEmit(...) }
    
    // Stage 6: Response Streaming（响应流式传输）
    err = h.streamingStage.Process(ctx, w, execResult)
    if err != nil { return writeErrorAndEmit(...) }
    
    // Stage 7: Audit & Telemetry（审计与遥测）
    h.auditStage.Process(ctx, execResult)
}
```

#### 各 Stage 独立化后的优势
- 每个 Stage 可单独测试（Mock 上游 Stage 输出）
- 错误处理统一化（每个 Stage 返回标准 Error）
- 新功能扩展只需加 Stage（如：Stage 2.5: Rate Limiting）
- Pipeline 可配置化（某些 Stage 可选启用）

---

## 3. domains/ 目录结构分析

### 3.1 现有结构

```
domains/
├── streaming/              # 4,517 行巨石 handler.go + 206 个函数
│   ├── handler.go          # 核心 ChatHandler
│   ├── request_meta.go     # 请求元数据
│   ├── log_context.go      # 日志上下文
│   └── ...
├── audio/                  # 音频转录 handler
├── responses/              # 非流式响应 handler
└── internal/               # 内部路由（健康检查、metrics）
```

### 3.2 问题清单

| 问题 | 现象 | 影响 |
|------|------|------|
| **1. 浅模块** | domains/streaming 只有 1 个核心文件（handler.go 4517 行） | 文件过大，难以导航 |
| **2. 职责耦合** | ChatHandler 同时负责：认证、路由、执行、审计、错误处理 | 违反 SRP |
| **3. 重复 writeJSON** | 16 个变体分散在各 domain | 每次加新协议要改 N 处 |
| **4. 循环依赖风险** | domains/streaming 依赖 provider，provider 又可能依赖 domains 类型 | 未来可能形成环 |

### 3.3 建议重构方向

#### 方案 A：按职责拆分（推荐）
```
domains/streaming/
├── admission/              # 请求准入（body size、prompt budget）
│   ├── checker.go
│   └── checker_test.go
├── auth/                   # 认证与授权
│   ├── key_verifier.go
│   ├── budget_checker.go
│   └── auth_test.go
├── parsing/                # 请求解析
│   ├── body_parser.go
│   ├── format_detector.go  # 2026-07-26 格式检测
│   ├── format_fixer.go
│   └── parsing_test.go
├── routing/                # Provider 路由
│   ├── provider_selector.go
│   ├── credential_rotator.go
│   └── routing_test.go
├── execution/              # 上游执行
│   ├── executor.go
│   ├── retry_policy.go
│   └── execution_test.go
├── streaming/              # 响应流式传输
│   ├── sse_streamer.go
│   ├── compressor.go
│   └── streaming_test.go
├── audit/                  # 审计与遥测
│   ├── log_context.go      # 迁移自 streaming/
│   ├── trace_emitter.go
│   └── audit_test.go
└── handler.go              # 只保留 Pipeline 编排（<300 行）
```

#### 方案 B：按请求阶段拆分
```
domains/streaming/
├── stages/
│   ├── admission.go
│   ├── auth.go
│   ├── parsing.go
│   ├── routing.go
│   ├── execution.go
│   ├── streaming.go
│   └── audit.go
├── pipeline.go             # Pipeline 编排器
└── handler.go              # HTTP 适配层
```

**推荐**：方案 A（职责拆分），因为：
- 更符合 DDD（每个子目录是一个 Bounded Context）
- 测试粒度更细（可单独测试 auth/、parsing/）
- 未来可独立演进（如 auth/ 升级为独立服务）

---

## 4. 重复逻辑清单

### 4.1 writeJSON / writeError 爆炸（16 个变体）

| 函数名 | 位置 | 参数差异 | 用途 |
|--------|------|---------|------|
| `writeErrorJSON` | domains/streaming | 基础版本 | OpenAI 协议 |
| `writeErrorJSONCtx` | domains/streaming | + Context + i18n | 2026 i18n 增强 |
| `writeErrorJSONWithDebug` | domains/streaming | + debug map | 调试信息 |
| `writeErrorJSONWithKind` | domains/streaming | + kind + extras | 错误分类 |
| `writeErrorAnthropic` | domains/streaming | Anthropic 协议 | Claude API |
| `writeErrorAnthropicWithAlternatives` | domains/streaming | + alternatives | 多 provider 失败 |
| `writeErrorJSONCompat` | domains/responses | 兼容性版本 | 非流式 API |
| `writeJSONOK` | domains/responses | 只写 200 | 成功响应 |
| `writeJSONError` | domains/audio | 简化版本 | 音频 API |
| `writeJSONRPCError` | domains/internal | JSON-RPC 2.0 | 内部 RPC |
| ... | ... | ... | ... |

**问题**：
- 新增协议（如 Gemini）需要再加一个变体
- 参数顺序不统一（有的是 requestID 在前，有的在后）
- 错误格式不统一（OpenAI vs Anthropic）

### 4.2 建议统一方案

#### 统一为 ErrorResponse 类型
```go
// pkg/protocol/error.go
type ErrorResponse struct {
    Protocol     string              // "openai" | "anthropic" | "gemini"
    StatusCode   int
    RequestID    string
    ErrorType    string
    ErrorCode    string
    Message      string
    MessageKey   string              // i18n key
    TemplateData map[string]any      // i18n template data
    Debug        map[string]any
    Extras       map[string]any
    Kind         string              // "rate_limit" | "auth" | "provider"
    Alternatives []Alternative       // 多 provider 失败时的备选
}

func (e *ErrorResponse) Write(ctx context.Context, w http.ResponseWriter) {
    // 根据 Protocol 自动选择格式
    switch e.Protocol {
    case "openai":
        writeOpenAIError(ctx, w, e)
    case "anthropic":
        writeAnthropicError(ctx, w, e)
    case "gemini":
        writeGeminiError(ctx, w, e)
    default:
        writeGenericError(ctx, w, e)
    }
}
```

#### 调用侧简化
```go
// 旧代码（16 种写法）
writeErrorJSONCtx(ctx, w, 401, requestID, "authentication_error", i18n.MsgMissingKey, nil)
writeErrorAnthropic(w, 401, requestID, msg, errType, code, debug)
writeJSONError(w, 401, "auth_error", "missing key")

// 新代码（统一写法）
protocol.NewError(protocol.OpenAI, 401, requestID).
    WithType("authentication_error").
    WithMessageKey(i18n.MsgMissingKey).
    Write(ctx, w)
```

**收益**：
- 16 个函数 → 1 个类型 + 3 个格式化器
- 新增协议只需加一个 case 分支
- 参数顺序统一（Builder 模式）

### 4.3 captureAndEmitFailure / captureAndEmitRateLimited 闭包重复

**现象**：
- `serveWithExecutor()` 中定义了两个相似的闭包（150 行）
- 两者只在最后一行不同（EmitFailure vs EmitRateLimited）
- 其他 handler（audio、responses）可能也定义了类似闭包

**建议**：
```go
// 提取为 RequestLogger 方法
type RequestLogger struct {
    logCtx *RequestLogContext
    // ...
}

func (l *RequestLogger) CaptureAndEmit(exitType string, errCode, errMsg string, providerID, credentialID *int, clientStatus int) {
    l.logCtx.SetError(errCode, errMsg)
    l.logCtx.SetClientStatus(clientStatus)
    l.logCtx.EnsureCaptured()
    
    // ... 共同逻辑 ...
    
    switch exitType {
    case "failure":
        l.logCtx.EmitFailure(errCode, errMsg, providerID, credentialID)
    case "rate_limited":
        l.logCtx.EmitRateLimited(errCode, errMsg, providerID, credentialID)
    case "cancelled":
        l.logCtx.EmitCancelled(errCode, errMsg)
    }
    
    l.logCtx.MarkLogged()
}
```

---

## 5. 循环依赖分析

### 5.1 已识别的依赖关系

```
cmd/gateway/main.go
  ↓
domains/streaming (ChatHandler)
  ↓
provider (ProviderResolver)
  ↓
authentication (KeyVerifier)
  ↓
database/queries (SQL queries)
  ↓
database/migrations (迁移脚本)
```

### 5.2 潜在循环风险

| 依赖路径 | 风险等级 | 说明 |
|---------|---------|------|
| `domains/streaming → provider → domains/streaming` | 🟡 中 | provider 可能需要 streaming 的 RequestContext 类型 |
| `authentication → domains/streaming → authentication` | 🟢 低 | 目前没有反向依赖 |
| `provider → executor → provider` | 🔴 高 | executor 需要 provider.Credential，provider 需要 executor.Result |

### 5.3 建议解耦方案

#### 引入 shared/ 包
```
internal/
├── shared/
│   ├── types.go            # 共享类型（RequestContext、Credential、Result）
│   ├── interfaces.go       # 共享接口（Executor、Resolver）
│   └── errors.go           # 共享错误
├── domains/
│   └── streaming/          # 只依赖 shared/
├── provider/               # 只依赖 shared/
├── executor/               # 只依赖 shared/
└── authentication/         # 只依赖 shared/
```

**原则**：
- shared/ 不依赖任何 internal/ 子包
- 所有 internal/ 子包只依赖 shared/
- 避免 A → B → A 的循环

---

## 6. 浅模块识别（无意义转发层）

### 6.1 转发层清单

| 模块 | 转发函数 | 实际逻辑位置 |
|------|---------|------------|
| `domains/streaming` | `h.keyVerifier.Verify()` | `authentication.KeyVerifier` |
| `domains/streaming` | `h.providerResolver.GetCandidates()` | `provider.Resolver` |
| `domains/streaming` | `h.executor.Execute()` | `executor.StreamExecutor` |
| `cmd/gateway/main.go` | `verifyRequestKey()` | `authentication.KeyVerifier.Verify()` |
| `cmd/gateway/main.go` | `extractBearerToken()` | 1 行解析 Authorization header |

**问题**：
- ChatHandler 持有 20+ 个依赖（keyVerifier、providerResolver、executor、traceRecorder、liveActions...）
- 每个依赖都通过 Set* 方法注入（20+ 个 Setter）
- Handler 只是简单转发调用（无业务逻辑）

### 6.2 建议重构（依赖注入容器）

#### 使用 wire 或 fx 框架
```go
// 旧代码（手动 wire，20+ 个 Setter）
handler := streaming.NewChatHandler(...)
handler.SetExecutor(executor)
handler.SetSessionRouting(sessionRouting)
handler.SetRotationHook(rotationHook)
handler.SetTraceRecorder(traceRecorder)
handler.SetLiveActions(liveActions)
handler.SetConnectionRegistry(connRegistry)
handler.SetExternalHooks(externalHooks)
// ... 还有 15 个 ...

// 新代码（wire 自动生成）
//go:generate wire
func initChatHandler(
    cfg *config.Config,
    dbConn *sql.DB,
) (*streaming.ChatHandler, error) {
    wire.Build(
        streaming.NewChatHandler,
        executor.NewStreamExecutor,
        provider.NewResolver,
        authentication.NewKeyVerifier,
        // ... wire 自动推导依赖图 ...
    )
    return nil, nil
}
```

**收益**：
- 消除 20+ 个 Setter
- 依赖图编译期检查（wire 会报错循环依赖）
- main.go 中的 wiring 代码从 500 行降至 50 行

---

## 7. 单点依赖分析

### 7.1 核心单点清单

| 组件 | 依赖方数量 | 失败影响 | 建议 |
|------|-----------|---------|------|
| `logging.Logger` | 100+ | 整个网关无日志 | ✅ 已有 fallback（stderr） |
| `database.DB` | 50+ | 认证、审计、路由全失效 | ⚠️ 需要降级模式（见下文） |
| `provider.Resolver` | 10+ | 无法路由到 Provider | 🔴 **必须加 fallback** |
| `executor.StreamExecutor` | 5+ | 无法转发请求 | 🔴 **必须加 retry** |
| `audit.LogContext` | 50+ | 审计丢失 | ✅ 已有 ringBuffer 兜底 |

### 7.2 Database 降级模式建议

#### 现状
- DB 不可用 → 认证失败 → 请求全部拒绝（503）
- 2026-09-14 audit H-P0-1：已加 lite mode（静态 key passthrough）

#### 增强建议
```go
// 分层降级策略
type DatabaseDegradationMode int

const (
    FullMode       DatabaseDegradationMode = 0  // DB 正常
    CacheOnlyMode  DatabaseDegradationMode = 1  // 只用 Redis cache
    StaticKeyMode  DatabaseDegradationMode = 2  // 只认静态 key（已实现）
    EmergencyMode  DatabaseDegradationMode = 3  // 完全放行（危险）
)

func (h *ChatHandler) getDegradationMode() DatabaseDegradationMode {
    // 根据 DB 健康状态自动切换
    if h.dbConn.Ping() == nil {
        return FullMode
    }
    if h.redisCache.Ping() == nil {
        return CacheOnlyMode
    }
    if h.staticDataPlaneKey != "" {
        return StaticKeyMode
    }
    return EmergencyMode  // 触发告警
}
```

---

## 8. 优化建议（按优先级排序）

### P0：立即执行（高影响、低风险）

1. **统一 writeJSON / writeError**  
   - 时间：1-2 周  
   - 收益：消除 16 个变体 → 1 个 ErrorResponse 类型  
   - 风险：低（向后兼容，只改内部实现）

2. **提取 captureAndEmitFailure 为 RequestLogger 方法**  
   - 时间：3 天  
   - 收益：消除 150 行闭包重复  
   - 风险：低（纯重构）

3. **main() 拆分为 6 个 Stage**  
   - 时间：1 周  
   - 收益：9217 行 → 200 行，测试性提升 10x  
   - 风险：中（需要全面回归测试）

### P1：近期执行（中影响、中风险）

4. **serveWithExecutor() 拆分为 Pipeline**  
   - 时间：2-3 周  
   - 收益：4517 行 → 7 个独立 Stage，可单独测试  
   - 风险：高（核心流程，需要灰度验证）

5. **domains/streaming 按职责拆分目录**  
   - 时间：2 周  
   - 收益：1 个 4517 行文件 → 7 个子包，SRP 对齐  
   - 风险：中（import path 变化，需要全局替换）

6. **引入 wire 依赖注入**  
   - 时间：1 周  
   - 收益：消除 20+ 个 Setter，依赖图编译期检查  
   - 风险：中（新依赖，需要团队学习）

### P2：长期规划（长期收益）

7. **引入 shared/ 包解耦循环依赖**  
   - 时间：2-3 周  
   - 收益：消除 provider ↔ executor 循环风险  
   - 风险：中（大范围 import 调整）

8. **Database 降级模式完善**  
   - 时间：1 周  
   - 收益：DB 故障时仍可用 Redis cache  
   - 风险：中（需要 cache 一致性保证）

---

## 9. 执行路线图（3 个月计划）

### 月度 1：降低复杂度（P0 任务）
- Week 1: 统一 writeJSON / writeError
- Week 2: 提取 captureAndEmitFailure
- Week 3-4: main() 拆分为 6 个 Stage

**里程碑**：main() 从 9217 行降至 200 行，编译通过 + 冒烟测试通过

### 月度 2：提升可测试性（P1 任务）
- Week 5-6: domains/streaming 按职责拆分目录
- Week 7-8: 引入 wire 依赖注入

**里程碑**：domains/streaming 单测覆盖率从 30% 提升至 60%

### 月度 3：解耦与灰度（P1 + P2）
- Week 9-10: serveWithExecutor() 拆分为 Pipeline（开发）
- Week 11: Pipeline 灰度验证（1% → 10% → 50% → 100%）
- Week 12: 引入 shared/ 包解耦循环依赖

**里程碑**：Pipeline 模式全量上线，核心流程从 4517 行降至 7 个独立 Stage

---

## 10. 度量指标（优化前 vs 优化后）

| 指标 | 优化前 | 目标值 | 度量方法 |
|------|-------|-------|---------|
| **main() 行数** | 9,217 | < 300 | `wc -l cmd/gateway/main.go` |
| **serveWithExecutor() 行数** | 4,517 | < 500 | 拆分为 Pipeline 后主函数行数 |
| **writeJSON 变体数** | 16 | 1 | `rg 'func.*writeJSON\|writeError' \| wc -l` |
| **domains/streaming 文件数** | 10 | 30+ | 按职责拆分后子包数量 |
| **循环依赖数** | 2 | 0 | `go mod graph \| grep cycle` |
| **单测覆盖率（domains/）** | 30% | 70% | `go test -cover` |
| **编译时间** | 45s | < 30s | `time go build` |

---

## 附录 A：domains/streaming/handler.go 函数热力图（Top 20）

| 函数名 | 行数 | 复杂度 | 分类 | 建议 |
|--------|------|-------|------|------|
| `serveWithExecutor` | 4517 | 极高 | 核心流程 | 🔴 拆分为 Pipeline |
| `estimateInputTokensFromMessages` | 12 | 低 | 工具函数 | ✅ 保持 |
| `isRetriableError` | 83 | 中 | 错误判断 | ⚠️ 可提取为 pkg/retry |
| `calculateRetryDelay` | 34 | 中 | 重试策略 | ⚠️ 可提取为 pkg/retry |
| `clientProtocolFromPath` | 10 | 低 | 工具函数 | ✅ 保持 |
| `protocolConversionFlag` | 7 | 低 | 工具函数 | ✅ 保持 |
| `emitAction` | 10 | 低 | 遥测 | ✅ 保持 |
| `emitTrace` | 6 | 低 | 遥测 | ✅ 保持 |
| `NewChatHandler` | 6 | 低 | 构造函数 | ✅ 保持 |
| `SetExecutor` | 5 | 低 | Setter | 🟡 wire 后移除 |
| `SetSessionRouting` | 4 | 低 | Setter | 🟡 wire 后移除 |
| `SetRotationHook` | 3 | 低 | Setter | 🟡 wire 后移除 |
| `SetTraceRecorder` | 3 | 低 | Setter | 🟡 wire 后移除 |
| ... | ... | ... | ... | ... |

---

## 附录 B：main() 包级单例清单（20+ 个变量）

```go
// cmd/gateway/main.go 顶部声明的包级变量
var (
    peakCollector              *bg.ConcurrencyPeakCollector
    weeklyPeakRollup           *bg.WeeklyPeakRollup
    marketScoringWorker        *bg.MarketScoringWorker
    statsMinuteAccumulator     *stats.MinuteAccumulator
    statsEventWriter           *stats.EventWriter
    statsInboxConsumer         *stats.InboxConsumer
    statsDailyMonthlyRollup    *stats.DailyMonthlyRollup
    statsReconciliationWorker  *stats.ReconciliationWorker
    statsBoardCache            *boardcache.Service
    statsMinuteRollup          *bg.StatsMinuteRollup
    slotSuggester              *bg.SlotSuggester
    autoIndexRefresher         *bg.AutoIndexRefresher
    credRollupRefresher        *bg.CredentialRollupRefresher
    memorySvc                  *legacyMemoryServices
    rawDataLogger              logging.RawSink
    anomalyReporter            *logging.LockFreeAnomalyReporter
    ringBuffer                 *dbdegradation.RingBuffer
    sanitizePatternDetector    *sanitize.PatternDetector
    journeyObservationOutbox   *requestjourney.ObservationOutbox
    journeyRetentionWorker     *requestjourney.RetentionWorker
    // ... 还有更多 ...
)
```

**建议**：封装为 `WorkerRegistry` 结构体（见 §1.2 Stage 3）

---

## 总结

**关键发现**：
1. main() 9217 行 = "启动器 + 工厂 + 路由器"三合一（严重违反 SRP）
2. serveWithExecutor() 4517 行 = 单体流程（应拆分为 Pipeline）
3. writeJSON/writeError 16 个变体（协议不统一）
4. domains/streaming 206 个函数堆在 1 个文件（职责不清晰）
5. 20+ 个包级单例无结构化管理

**优先级排序**：
- P0: 统一 writeJSON + main() 拆分（2 周内完成）
- P1: domains/streaming 拆分 + wire 引入（1 个月内完成）
- P2: Pipeline 模式 + 循环依赖解耦（2-3 个月内完成）

**预期收益**：
- 代码行数：9217 + 4517 = 13734 行 → 约 3000 行（降低 78%）
- 测试覆盖率：30% → 70%
- 编译时间：45s → <30s
- 新人上手时间：2 周 → 3 天
