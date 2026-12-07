# main() 函数重构方案

**目标文件**: `cmd/gateway/main.go`  
**当前状态**: 9,217 行代码，认知复杂度 2,458，预估 132 个 Bug  
**目标状态**: 拆分为 7 个模块，每个模块 < 300 行，总认知复杂度 < 120  
**生成时间**: 2026-12-07

> ★★★★ **★ 入库核验警告（★ 2026-12-07 入 `main` 时实测 ★）：★ 本方案的【★ 行段索引已失准 ★】、★ 勿按行号直接动手 ★** ★★★★
>
> ★ **事实**：★ 本方案撰写时的 `main.go` 为 **9,217 行**；★ 入 `main` 时实测为 **9,726 行**
> ★（★ +509 行 ★）⇒ ★ **§1.1 职责清单里那套「★ 行范围 → 职责 ★」的映射、
> ★ 以及后续按行号定位的拆分步骤、★ **整体平移、已不再指向真实代码 ★**。
>
> ★ **实测证据**（★ 在 `main` 工作树执行 ★）：
> ★ · `wc -l cmd/gateway/main.go` ⇒ **9,726**
> ★ · `sed -n '258,262p' cmd/gateway/main.go` ⇒ **仍是 `func main() {` 起点（★ 此段仍准 ★）**
> ★ · `sed -n '381,386p' cmd/gateway/main.go` ⇒ **不是「配置加载」**（★ 实为全局 worker 声明 ★）
> ★ · `sed -n '651,656p' cmd/gateway/main.go` ⇒ **不是「数据库连接」**（★ 实为 handler wiring ★）
>
> ★ ⇒ ★ **本方案的【★ 拆分架构、模块划分、接口设计 ★】仍然有效**
> ★（★ 那部分不依赖行号 ★）；★ 但【★ §1.1 的行段表与按行号定位的实现步骤 ★】
> ★ **必须重新定位后才能执行** ★。
>
> ★ **正确的用法**：★ 先按**符号名**（★ `func main`、★ `initGlobals`、
> ★ `registerRoutes` 等 ★）重新锚定各段边界，★ 再据此校正行号。

---

## 1. 当前代码职责分析

### 1.1 职责清单（按代码段）

根据代码分析，`main()` 函数承担了以下职责：

| 行范围 | 职责 | 复杂度估算 |
|--------|------|------------|
| 258-280 | **子命令处理**（migrate, --version） | 低 |
| 281-320 | **日志规范层初始化** | 低 |
| 321-380 | **全局 Metrics 注册** | 低 |
| 381-450 | **配置加载**（config.Load + 环境变量） | 中 |
| 451-550 | **Logging 初始化**（文件管线 + Bleve fanout） | 中 |
| 551-650 | **持久化日志器** + Panic Recovery | 高 |
| 651-800 | **数据库连接**（带重试逻辑） | 高 |
| 801-1200 | **后台任务声明**（60+ var 声明） | 低 |
| 1201-1800 | **数据库迁移检查** + 表结构初始化 | 高 |
| 1801-2400 | **业务 Service 初始化**（memora, stats, session等） | 高 |
| 2401-3000 | **中间件构造**（CORS, 限流, 认证等） | 高 |
| 3001-4500 | **路由注册**（/v1/*, /admin/*, /internal/*） | 极高 |
| 4501-5500 | **流式处理 Executor 构造** | 极高 |
| 5501-6500 | **后台任务启动**（60+ goroutine） | 高 |
| 6501-7500 | **HTTP Server 配置与启动** | 中 |
| 7501-8500 | **信号监听与优雅关闭** | 高 |
| 8501-9217 | **资源清理**（数据库关闭、日志刷新等） | 高 |

### 1.2 关键依赖关系

```
配置加载
  ↓
日志初始化
  ↓
数据库连接 ──→ 迁移检查
  ↓              ↓
Service 初始化 ←─┘
  ↓
中间件构造
  ↓
路由注册
  ↓
后台任务启动
  ↓
HTTP Server 启动
  ↓
信号监听
  ↓
优雅关闭
  ↓
资源清理
```

### 1.3 初始化顺序约束

**硬约束**（必须严格遵守）：
1. 日志规范层 **必须在** config.Load() **之前**
2. Metrics 全局注册 **必须在** 任何 goroutine **之前**
3. 数据库连接 **必须在** Service 初始化 **之前**
4. 中间件构造 **必须在** 路由注册 **之前**
5. 路由注册 **必须在** Server 启动 **之前**
6. 后台任务启动 **必须在** Server 启动 **之后**（依赖 dbConn）

**软约束**（推荐但可调整）：
1. 配置验证 **应该在** Service 初始化 **之前**
2. 健康检查端点 **应该最先** 注册（启动探活）
3. Panic Recovery **应该尽早** 注册（覆盖更多代码）

---

## 2. 重构方案：拆分为 7 个模块

### 架构概览

```
main()
  ↓
ConfigLoader.Load()           // 1. 配置加载
  ↓
AppBootstrapper.Bootstrap()   // 2. 应用初始化
  ↓
RouteRegistry.Register()      // 3. 路由注册
  ↓
MiddlewareChain.Build()       // 4. 中间件链（已在 2 中构造，这里组装）
  ↓
ServerLifecycle.Start()       // 5. 启动 HTTP Server
  ↓
GracefulShutdown.Wait()       // 6. 等待信号 + 优雅关闭
  ↓
ResourceCleaner.Cleanup()     // 7. 资源清理
```

---

## 2.1 模块 1: ConfigLoader

### 职责
- 加载环境变量和 YAML 配置
- 配置验证和合并
- Fail-closed 检查（必需配置缺失则退出）

### 接口设计

```go
// config/loader.go
package config

type Loader struct {
    logger *slog.Logger
}

type GatewayConfig struct {
    // 保持原有 config.Config 结构
    *config.Config
    
    // 新增派生字段（原 main 中的局部变量）
    InstanceID       string
    PersistentLogDir string
}

func NewLoader(logger *slog.Logger) *Loader

func (l *Loader) Load(ctx context.Context) (*GatewayConfig, error) {
    // 1. 加载环境变量 + YAML
    // 2. 配置验证（必需字段检查）
    // 3. 派生字段计算（instanceID 等）
    // 4. Fail-closed 检查（FreeLLM 地址等）
    // 5. 返回合并后的配置
}

// 配置热重载（原 /admin/config/reload）
func (l *Loader) Reload(ctx context.Context) error
```

### 实现要点
- 保留原有的 `config.Load()` 逻辑
- 提取 fail-closed 检查为独立函数
- instanceID 生成逻辑提取为独立函数
- 配置验证规则集中管理

### 预估代码行数
- `config/loader.go`: ~200 行
- `config/validator.go`: ~100 行
- 认知复杂度: < 15

---

## 2.2 模块 2: AppBootstrapper

### 职责
- 日志系统初始化
- Metrics 系统初始化
- Tracing 系统初始化
- 数据库连接（带重试）
- 数据库迁移检查
- 所有 Service 初始化
- 中间件构造（但不组装，由 MiddlewareChain 组装）
- Panic Recovery 安装

### 接口设计

```go
// app/bootstrap.go
package app

type Dependencies struct {
    // 数据库
    DB *sql.DB
    
    // Service 层
    MemoraSvc       *legacyMemoryServices
    StatsSvc        *stats.Service
    SessionSvc      *session.Service
    // ... 60+ services
    
    // 中间件（已构造，但未组装）
    CORSMiddleware     http.Handler
    AuthMiddleware     http.Handler
    RateLimitMiddleware http.Handler
    // ... 其他中间件
    
    // 后台任务（已声明，但未启动）
    BackgroundWorkers []BackgroundWorker
    
    // 资源清理函数
    CleanupFuncs []func(context.Context) error
}

type BackgroundWorker interface {
    Start(ctx context.Context) error
    Stop(ctx context.Context) error
    Name() string
}

type Bootstrapper struct {
    cfg    *config.GatewayConfig
    logger *slog.Logger
}

func NewBootstrapper(cfg *config.GatewayConfig, logger *slog.Logger) *Bootstrapper

func (b *Bootstrapper) Bootstrap(ctx context.Context) (*Dependencies, error) {
    // 1. 初始化 Logging（文件管线）
    // 2. 初始化 Metrics（prometheus 注册）
    // 3. 初始化 Tracing（OpenTelemetry）
    // 4. 连接数据库（带重试逻辑）
    // 5. 运行数据库迁移检查
    // 6. 初始化所有 Service
    // 7. 构造所有中间件
    // 8. 声明所有后台任务（但不启动）
    // 9. 安装 Panic Recovery
    // 10. 返回 Dependencies
}

// 数据库连接带重试
func (b *Bootstrapper) connectDB(ctx context.Context) (*sql.DB, error)

// Service 初始化（按依赖顺序）
func (b *Bootstrapper) initServices(db *sql.DB) (*serviceContainer, error)

// 中间件构造
func (b *Bootstrapper) buildMiddlewares(deps *serviceContainer) (*middlewareContainer, error)

// 后台任务声明
func (b *Bootstrapper) declareBackgroundWorkers(deps *serviceContainer) []BackgroundWorker
```

### 实现要点
- 保持原有初始化顺序（硬约束不变）
- Service 初始化失败要有清晰的错误信息
- 数据库重试逻辑独立为 `connectDB()`
- Panic Recovery defer 在 Bootstrap 入口处注册
- 所有 Service 通过 DI 容器管理依赖

### 预估代码行数
- `app/bootstrap.go`: ~300 行（主流程）
- `app/services.go`: ~500 行（Service 初始化）
- `app/middlewares.go`: ~200 行（中间件构造）
- `app/background.go`: ~300 行（后台任务声明）
- `app/database.go`: ~150 行（数据库连接）
- 总计: ~1450 行
- 认知复杂度: < 30（按子模块分）

---

## 2.3 模块 3: RouteRegistry

### 职责
- 注册所有 HTTP 路由
- 路由分组（/v1/*, /admin/*, /internal/*）
- 健康检查端点
- 静态文件服务

### 接口设计

```go
// routes/registry.go
package routes

type Registry struct {
    deps   *app.Dependencies
    mux    *http.ServeMux
    logger *slog.Logger
}

func NewRegistry(deps *app.Dependencies, logger *slog.Logger) *Registry

func (r *Registry) Register() http.Handler {
    // 1. 注册健康检查端点（/health, /readiness）
    // 2. 注册 /v1/* 路由（Chat, Completion, Embeddings 等）
    // 3. 注册 /admin/* 路由（配置管理、监控等）
    // 4. 注册 /internal/* 路由（telemetry, debug）
    // 5. 注册静态文件服务
    // 6. 返回根 handler
}

// 分组注册
func (r *Registry) registerV1Routes(mux *http.ServeMux)
func (r *Registry) registerAdminRoutes(mux *http.ServeMux)
func (r *Registry) registerInternalRoutes(mux *http.ServeMux)
func (r *Registry) registerHealthRoutes(mux *http.ServeMux)
```

### 实现要点
- 路由按功能分组，每组独立函数
- 健康检查端点最先注册
- 路由冲突检测（同一路径重复注册）
- 路由表生成（用于文档和审计）

### 预估代码行数
- `routes/registry.go`: ~200 行（主流程）
- `routes/v1.go`: ~300 行（v1 路由）
- `routes/admin.go`: ~200 行（admin 路由）
- `routes/internal.go`: ~150 行（internal 路由）
- `routes/health.go`: ~50 行（健康检查）
- 总计: ~900 行
- 认知复杂度: < 20

---

## 2.4 模块 4: MiddlewareChain

### 职责
- 组装中间件链（顺序很关键）
- 应用全局中间件（Metrics, Logging, Recovery）
- 路由级中间件（Auth, RateLimit, CORS）

### 接口设计

```go
// middleware/chain.go
package middleware

type Chain struct {
    middlewares []http.Handler
    logger      *slog.Logger
}

func NewChain(logger *slog.Logger) *Chain

func (c *Chain) Use(middleware http.Handler) *Chain

func (c *Chain) Build(handler http.Handler) http.Handler {
    // 从后往前组装中间件链
    // 最后一个中间件包裹原始 handler
    // 倒数第二个包裹上一个结果
    // ...
    // 第一个中间件作为最外层
}

// 全局中间件构造（按优先级排序）
func BuildGlobalChain(deps *app.Dependencies) *Chain {
    chain := NewChain(deps.Logger)
    
    // 顺序很重要！
    chain.Use(deps.PanicRecoveryMiddleware)  // 1. Panic Recovery（最外层）
    chain.Use(deps.MetricsMiddleware)        // 2. Metrics（记录所有请求）
    chain.Use(deps.LoggingMiddleware)        // 3. Logging
    chain.Use(deps.TracingMiddleware)        // 4. Tracing
    chain.Use(deps.CORSMiddleware)           // 5. CORS
    chain.Use(deps.SecurityMiddleware)       // 6. 安全检查
    
    return chain
}
```

### 实现要点
- 中间件顺序由 BuildGlobalChain 控制
- 每个中间件可以独立开关（通过配置）
- 中间件执行时间监控
- 中间件短路能力（提前返回）

### 预估代码行数
- `middleware/chain.go`: ~100 行
- 认知复杂度: < 10

---

## 2.5 模块 5: ServerLifecycle

### 职责
- HTTP Server 配置
- Server 启动
- 后台任务启动
- 监听端口占用检测

### 接口设计

```go
// app/server.go
package app

type ServerLifecycle struct {
    cfg    *config.GatewayConfig
    deps   *Dependencies
    server *http.Server
    logger *slog.Logger
}

func NewServerLifecycle(cfg *config.GatewayConfig, deps *Dependencies, logger *slog.Logger) *ServerLifecycle

func (s *ServerLifecycle) Start(ctx context.Context, handler http.Handler) error {
    // 1. 配置 HTTP Server（超时、TLS 等）
    // 2. 检查端口占用
    // 3. 启动所有后台任务
    // 4. 启动 HTTP Server（非阻塞）
    // 5. 记录启动成功日志
    // 6. 返回（不等待关闭）
}

// 启动后台任务
func (s *ServerLifecycle) startBackgroundWorkers(ctx context.Context) error

// HTTP Server 配置
func (s *ServerLifecycle) configureServer(handler http.Handler) *http.Server
```

### 实现要点
- Server 启动失败要快速失败（fail-fast）
- 后台任务启动失败不阻塞 Server（但记录警告）
- 启动完成后发送 readiness 信号
- 支持 TLS 配置（HTTPS）

### 预估代码行数
- `app/server.go`: ~200 行
- 认知复杂度: < 15

---

## 2.6 模块 6: GracefulShutdown

### 职责
- 监听 OS 信号（SIGINT, SIGTERM）
- 触发优雅关闭流程
- 等待进行中的请求完成
- 停止后台任务
- 超时强制退出

### 接口设计

```go
// app/shutdown.go
package app

type GracefulShutdown struct {
    server    *http.Server
    deps      *Dependencies
    logger    *slog.Logger
    timeout   time.Duration
}

func NewGracefulShutdown(server *http.Server, deps *Dependencies, timeout time.Duration, logger *slog.Logger) *GracefulShutdown

func (g *GracefulShutdown) Wait() error {
    // 1. 监听信号（SIGINT, SIGTERM）
    // 2. 收到信号后：
    //    a. 停止接受新请求
    //    b. 等待进行中的请求（带超时）
    //    c. 停止后台任务（并行停止）
    //    d. 返回（触发资源清理）
}

// 停止后台任务
func (g *GracefulShutdown) stopBackgroundWorkers(ctx context.Context) error

// HTTP Server 优雅关闭
func (g *GracefulShutdown) shutdownServer(ctx context.Context) error
```

### 实现要点
- 超时时间可配置（默认 30 秒）
- 超时后强制退出（避免僵死）
- 后台任务并行停止（提高速度）
- 停止顺序与启动顺序相反
- 记录详细的关闭日志（用于诊断）

### 预估代码行数
- `app/shutdown.go`: ~150 行
- 认知复杂度: < 15

---

## 2.7 模块 7: ResourceCleaner

### 职责
- 数据库连接关闭
- 日志刷新落盘
- Metrics 最终快照
- Tracing span 刷新
- 临时文件清理

### 接口设计

```go
// app/cleanup.go
package app

type ResourceCleaner struct {
    deps   *Dependencies
    logger *slog.Logger
}

func NewResourceCleaner(deps *Dependencies, logger *slog.Logger) *ResourceCleaner

func (c *ResourceCleaner) Cleanup(ctx context.Context) error {
    // 1. 刷新 Tracing span
    // 2. 刷新持久化日志
    // 3. 刷新 Metrics
    // 4. 关闭数据库连接
    // 5. 清理临时文件
    // 6. 执行所有注册的 CleanupFunc
    // 7. 记录最终退出日志
}

// 执行清理函数（有序、带错误收集）
func (c *ResourceCleaner) executeCleanupFuncs(ctx context.Context) []error
```

### 实现要点
- 清理顺序与初始化顺序相反
- 单个清理失败不阻塞后续清理
- 收集所有清理错误并汇总
- 清理操作带超时（避免卡死）
- 记录每个步骤的耗时

### 预估代码行数
- `app/cleanup.go`: ~150 行
- 认知复杂度: < 10

---

## 3. 重构后的 main() 函数

```go
// cmd/gateway/main.go
package main

import (
    "context"
    "fmt"
    "os"
    "time"
    
    "github.com/kaixuan/llm-gateway-go/app"
    "github.com/kaixuan/llm-gateway-go/config"
    "github.com/kaixuan/llm-gateway-go/middleware"
    "github.com/kaixuan/llm-gateway-go/routes"
)

func main() {
    // 子命令处理（migrate, --version）
    if handled := handleSubcommands(); handled {
        return
    }
    
    ctx := context.Background()
    
    // 1. 加载配置
    configLoader := config.NewLoader(nil) // 传 nil，内部会初始化 stderr logger
    cfg, err := configLoader.Load(ctx)
    if err != nil {
        fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
        os.Exit(1)
    }
    
    // 2. 应用初始化
    bootstrapper := app.NewBootstrapper(cfg, nil) // 传 nil，内部会初始化 logger
    deps, err := bootstrapper.Bootstrap(ctx)
    if err != nil {
        fmt.Fprintf(os.Stderr, "failed to bootstrap: %v\n", err)
        os.Exit(1)
    }
    
    // 3. 注册路由
    registry := routes.NewRegistry(deps, deps.Logger)
    handler := registry.Register()
    
    // 4. 组装中间件链
    chain := middleware.BuildGlobalChain(deps)
    finalHandler := chain.Build(handler)
    
    // 5. 启动 Server
    lifecycle := app.NewServerLifecycle(cfg, deps, deps.Logger)
    if err := lifecycle.Start(ctx, finalHandler); err != nil {
        fmt.Fprintf(os.Stderr, "failed to start server: %v\n", err)
        os.Exit(1)
    }
    
    // 6. 等待优雅关闭
    shutdown := app.NewGracefulShutdown(lifecycle.Server(), deps, 30*time.Second, deps.Logger)
    if err := shutdown.Wait(); err != nil {
        deps.Logger.Error("shutdown error", "error", err)
    }
    
    // 7. 资源清理
    cleaner := app.NewResourceCleaner(deps, deps.Logger)
    if err := cleaner.Cleanup(ctx); err != nil {
        fmt.Fprintf(os.Stderr, "cleanup error: %v\n", err)
        os.Exit(1)
    }
}

func handleSubcommands() bool {
    if len(os.Args) > 1 {
        switch os.Args[1] {
        case "migrate":
            os.Exit(runMigrate())
            return true
        case "--version", "-v", "version":
            fmt.Println(version())
            return true
        }
    }
    return false
}
```

**重构后 main() 统计**:
- 代码行数: **~80 行** (原 9,217 行)
- 认知复杂度: **~8** (原 2,458)
- 函数数: **1 个 main + 1 个辅助** (原 1 个超级函数)

---

## 4. 迁移策略

### 4.1 分阶段迁移

**Phase 1: 准备工作（1 天）**
1. 创建新的目录结构：
   ```
   app/
     bootstrap.go
     services.go
     middlewares.go
     background.go
     database.go
     server.go
     shutdown.go
     cleanup.go
   config/
     loader.go
     validator.go
   routes/
     registry.go
     v1.go
     admin.go
     internal.go
     health.go
   middleware/
     chain.go
   ```
2. 创建接口定义和类型声明
3. 编写单元测试框架

**Phase 2: 逐模块迁移（3 天）**

| 模块 | 迁移顺序 | 预估工时 | 风险等级 |
|------|----------|----------|----------|
| ConfigLoader | 1 | 4h | 低 |
| ResourceCleaner | 2 | 3h | 低 |
| MiddlewareChain | 3 | 3h | 低 |
| RouteRegistry | 4 | 6h | 中 |
| ServerLifecycle | 5 | 4h | 中 |
| GracefulShutdown | 6 | 4h | 中 |
| AppBootstrapper | 7 | 8h | 高 |

每个模块迁移步骤：
1. 从 main() 提取代码到新模块
2. 编写单元测试
3. 在 main() 中调用新模块（保留原代码注释）
4. 运行集成测试
5. 删除原代码

**Phase 3: 集成测试（1 天）**
1. 端到端测试（所有路由）
2. 性能基准测试（无退化）
3. 压力测试（稳定性）
4. 灰度验证（1% 流量）

### 4.2 蓝绿部署方案

```
┌─────────────┐
│ 旧版 main() │ ← 100% 流量
│ (9217 行)   │
└─────────────┘

迁移后：

┌─────────────┐     ┌─────────────┐
│ 旧版 main() │ ←── │ 新版 main() │
│ (9217 行)   │ 90% │ (80 行)     │ 10%
└─────────────┘     └─────────────┘

验证 24h 后：

                    ┌─────────────┐
                    │ 新版 main() │ ← 100% 流量
                    │ (80 行)     │
                    └─────────────┘
```

**部署步骤**：
1. 新版本部署到灰度环境（1% 流量）
2. 监控关键指标（延迟、错误率、内存）
3. 24h 无异常后扩展到 10%
4. 再 24h 无异常后扩展到 50%
5. 最后 24h 无异常后全量切换

### 4.3 回滚策略

**触发回滚条件**：
- 错误率 > 基线 + 5%
- P99 延迟 > 基线 * 1.2
- 内存增长 > 20%
- 任何 Panic

**回滚步骤**：
1. 立即切换流量回旧版（< 30 秒）
2. 保留新版实例用于问题诊断
3. 收集日志和 pprof 数据
4. 修复后重新部署

---

## 5. 测试策略

### 5.1 行为基线测试

**目标**: 确保重构后行为完全一致

```go
// tests/baseline_test.go
package tests

func TestStartupBehaviorBaseline(t *testing.T) {
    tests := []struct {
        name string
        env  map[string]string
        want StartupResult
    }{
        {
            name: "normal startup",
            env:  map[string]string{"LLM_GATEWAY_LISTEN": ":8781"},
            want: StartupResult{ExitCode: 0, ListenAddr: ":8781"},
        },
        {
            name: "missing required config",
            env:  map[string]string{},
            want: StartupResult{ExitCode: 1, Error: "missing LLM_GATEWAY_LISTEN"},
        },
        {
            name: "migrate subcommand",
            env:  map[string]string{},
            args: []string{"migrate"},
            want: StartupResult{ExitCode: 0, Migrated: true},
        },
    }
    
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            got := runGateway(tt.env, tt.args)
            assert.Equal(t, tt.want, got)
        })
    }
}
```

### 5.2 单元测试清单

| 模块 | 测试重点 | 覆盖率目标 |
|------|----------|------------|
| ConfigLoader | 配置加载、验证、fail-closed | 90% |
| AppBootstrapper | Service 初始化、依赖注入 | 85% |
| RouteRegistry | 路由注册、冲突检测 | 95% |
| MiddlewareChain | 中间件顺序、组装 | 95% |
| ServerLifecycle | Server 启动、后台任务 | 85% |
| GracefulShutdown | 信号处理、超时 | 90% |
| ResourceCleaner | 清理顺序、错误收集 | 90% |

### 5.3 集成测试方案

```go
// tests/integration_test.go
package tests

func TestFullLifecycle(t *testing.T) {
    // 1. 启动 Gateway
    gw := startGateway(t)
    defer gw.Stop()
    
    // 2. 等待 readiness
    waitForReady(t, gw, 10*time.Second)
    
    // 3. 发送测试请求
    resp := sendChatRequest(t, gw, testPayload)
    assert.Equal(t, 200, resp.StatusCode)
    
    // 4. 验证 Metrics
    metrics := fetchMetrics(t, gw)
    assert.Contains(t, metrics, "llm_gateway_requests_total")
    
    // 5. 触发优雅关闭
    gw.Shutdown()
    
    // 6. 验证清理完成
    assert.True(t, gw.CleanupDone())
}
```

---

## 6. 风险评估与缓解

### 6.1 高风险点

| 风险 | 影响 | 概率 | 缓解措施 |
|------|------|------|----------|
| **初始化顺序错误** | 启动失败 | 中 | 保持硬约束顺序 + 集成测试 |
| **依赖注入错误** | 运行时 Panic | 中 | 单元测试 + 类型检查 |
| **性能退化** | 延迟增加 | 低 | 基准测试 + 灰度验证 |
| **内存泄漏** | OOM | 低 | 压力测试 + 资源监控 |
| **并发 Bug** | 数据竞争 | 低 | Race detector + 并发测试 |
| **配置丢失** | 功能缺失 | 中 | 配置对比 + E2E 测试 |

### 6.2 缓解措施

**初始化顺序**:
- 在 `AppBootstrapper` 中明确注释顺序约束
- 编写 `TestInitializationOrder` 单元测试
- 使用 `go vet` 静态检查

**依赖注入**:
- 使用 Go struct embedding 保证编译期检查
- 所有依赖在 `Bootstrap()` 中初始化
- 未初始化的依赖在使用时返回错误

**性能**:
- 重构前后运行相同的基准测试
- 对比 P50/P90/P99 延迟
- 灰度期间监控 CPU/Memory

**并发**:
- 所有测试使用 `go test -race`
- 压力测试 1000 并发请求
- 监控 goroutine 泄漏

**配置**:
- 生成配置清单（重构前 vs 重构后）
- 自动对比所有环境变量使用
- E2E 测试覆盖所有功能

---

## 7. 成功指标

### 7.1 代码质量指标

| 指标 | 重构前 | 重构后目标 | 实际值 |
|------|--------|------------|--------|
| main() 行数 | 9,217 | < 100 | - |
| 认知复杂度 | 2,458 | < 15 | - |
| 圈复杂度 | 1,148 | < 10 | - |
| 可维护性指数 | 0 | > 60 | - |
| 单元测试覆盖率 | 0% | > 85% | - |
| 最大函数行数 | 9,217 | < 300 | - |

### 7.2 运行时指标

| 指标 | 基线 | 允许范围 | 实际值 |
|------|------|----------|--------|
| 启动时间 | X ms | ± 10% | - |
| P99 延迟 | X ms | < 基线 * 1.05 | - |
| 内存使用 | X MB | < 基线 * 1.1 | - |
| CPU 使用 | X% | < 基线 * 1.1 | - |
| 错误率 | X% | < 基线 + 1% | - |

### 7.3 验收标准

✅ **必须满足**:
- [ ] 所有单元测试通过（覆盖率 > 85%）
- [ ] 所有集成测试通过
- [ ] Race detector 无警告
- [ ] 性能无退化（P99 延迟 < 基线 * 1.05）
- [ ] 灰度验证 7 天无异常

✅ **推荐满足**:
- [ ] 代码行数减少 90%+
- [ ] 认知复杂度减少 95%+
- [ ] 单元测试覆盖率 > 90%
- [ ] 启动时间无明显变化（± 5%）

---

## 8. 时间线

| 阶段 | 任务 | 负责人 | 预计工时 | 开始日期 | 完成日期 |
|------|------|--------|----------|----------|----------|
| Phase 1 | 准备工作 | Worker-1 | 1 天 | - | - |
| Phase 2.1 | ConfigLoader | Worker-1 | 4h | - | - |
| Phase 2.2 | ResourceCleaner | Worker-1 | 3h | - | - |
| Phase 2.3 | MiddlewareChain | Worker-2 | 3h | - | - |
| Phase 2.4 | RouteRegistry | Worker-2 | 6h | - | - |
| Phase 2.5 | ServerLifecycle | Worker-2 | 4h | - | - |
| Phase 2.6 | GracefulShutdown | Worker-2 | 4h | - | - |
| Phase 2.7 | AppBootstrapper | Worker-1 | 8h | - | - |
| Phase 3 | 集成测试 | 全员 | 1 天 | - | - |
| Phase 4 | 灰度部署 | 全员 | 7 天 | - | - |

**总预计时间**: 10 个工作日（包含 7 天灰度验证）

---

**下一步**: 生成 `serveWithExecutor()` 重构方案 (04-streaming-refactor-plan.md)
