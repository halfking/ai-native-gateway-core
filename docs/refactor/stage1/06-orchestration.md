# Stage 1: Bootstrap 编排设计（总入口函数）

## 执行摘要

**核心目标**：设计 `Bootstrap()` 函数，编排 5 个模块的初始化顺序，提供统一的启动入口。

**关键决策**：
- **串行初始化**：Config → Logging → Signal → Version → Profiling
- **Context 链路**：signal context 作为根 context 贯穿全局
- **错误策略**：Config/Logging/Signal 失败立即 panic；Version/Profiling 失败降级

**产出**：
- 新文件：`cmd/gateway/bootstrap/bootstrap.go`
- 修改文件：`cmd/gateway/main.go`（精简约 50 行）

---

## 一、模块依赖分析

### 1.1 模块间依赖图

```
┌─────────────────────────────────────────────────────────────┐
│ Bootstrap() 编排顺序                                        │
└─────────────────────────────────────────────────────────────┘
         │
         ├─→ [01] Config & Flags ────────────────┐ (SERIAL, FATAL)
         │     ├─ 环境变量读取                   │
         │     ├─ YAML 叠加                       │
         │     └─ 配置校验                        │
         │                                         │
         ├─→ [02] Logging ──────────────────────┤ (SERIAL, FATAL)
         │     ├─ 依赖: Config.LogLevel          │ ← 依赖 [01]
         │     ├─ 依赖: Config.LogFile           │
         │     └─ slog.SetDefault()               │
         │                                         │
         ├─→ [04] Signal Handling ──────────────┤ (SERIAL, FATAL)
         │     ├─ signal.NotifyContext()         │
         │     └─ markShutdownPhase() defer      │
         │                                         │
         ├─→ [03] Version Info ─────────────────┤ (PARALLEL OK, WARN)
         │     ├─ 读取 version.json              │
         │     └─ 注入到日志 context             │
         │                                         │
         └─→ [05] Profiling ────────────────────┘ (PARALLEL OK, WARN)
               ├─ 依赖: Config.EnablePprof       ← 依赖 [01]
               └─ 启动 pprof HTTP server (可选)
```

### 1.2 依赖关系矩阵

| 模块 | 依赖模块 | 依赖原因 | 失败策略 |
|------|---------|---------|---------|
| **01 Config** | 无 | - | **FATAL** - panic |
| **02 Logging** | 01 Config | 需要 LogLevel, LogFile | **FATAL** - panic |
| **03 Version** | 02 Logging | 需要日志输出版本信息 | **WARN** - 降级 |
| **04 Signal** | 无 | - | **FATAL** - panic |
| **05 Profiling** | 01 Config | 需要 EnablePprof 标志 | **WARN** - 降级 |

---

## 二、Bootstrap() 函数设计

### 2.1 函数签名

```go
package bootstrap

import (
    "context"
    "log/slog"
    "github.com/kaixuan/llm-gateway-go/config"
)

// BootstrapResult 封装启动结果
type BootstrapResult struct {
    // Ctx 是带信号监听的主 context
    Ctx context.Context
    
    // StopSignal 用于手动停止信号监听（通常由 defer 调用）
    StopSignal context.CancelFunc
    
    // Config 是已加载并校验的配置对象
    Config *config.Config
    
    // Logger 是持久化日志器（用于 shutdown 日志）
    Logger *PersistentLogger
    
    // Version 是版本信息（nil 表示读取失败）
    Version *VersionInfo
    
    // PprofServer 是 pprof HTTP server（nil 表示未启用）
    PprofServer *http.Server
}

// Bootstrap 执行 Stage 1 的 5 个模块初始化
//
// 执行顺序（串行）：
//   1. 加载配置（环境变量 + YAML）
//   2. 初始化日志系统
//   3. 创建信号处理 context
//   4. 加载版本信息（非关键，失败降级）
//   5. 启动 profiling server（可选，失败降级）
//
// 失败处理：
//   - Config/Logging/Signal 失败 → 返回 error（调用者应 panic）
//   - Version/Profiling 失败 → 记录 WARN 日志，继续启动
//
// 返回值：
//   - result: 包含所有初始化结果的结构体
//   - error: 仅在关键模块失败时返回（Config/Logging/Signal）
func Bootstrap() (*BootstrapResult, error)
```

### 2.2 实现伪代码

```go
func Bootstrap() (*BootstrapResult, error) {
    result := &BootstrapResult{}
    
    // ════════════════════════════════════════════════════════════
    // Phase 1: 配置加载（FATAL）
    // ════════════════════════════════════════════════════════════
    cfg, err := loadConfig()
    if err != nil {
        return nil, fmt.Errorf("config load failed: %w", err)
    }
    result.Config = cfg
    
    // ════════════════════════════════════════════════════════════
    // Phase 2: 日志初始化（FATAL）
    // ════════════════════════════════════════════════════════════
    logger, err := initLogging(cfg)
    if err != nil {
        return nil, fmt.Errorf("logging init failed: %w", err)
    }
    result.Logger = logger
    slog.Info("bootstrap: logging initialized", 
        "level", cfg.LogLevel, 
        "file", cfg.LogFile)
    
    // ════════════════════════════════════════════════════════════
    // Phase 3: 信号处理（FATAL）
    // ════════════════════════════════════════════════════════════
    ctx, stop, err := setupSignalHandling()
    if err != nil {
        return nil, fmt.Errorf("signal setup failed: %w", err)
    }
    result.Ctx = ctx
    result.StopSignal = stop
    slog.Info("bootstrap: signal handling initialized")
    
    // ════════════════════════════════════════════════════════════
    // Phase 4: 版本信息（WARN - 非关键）
    // ════════════════════════════════════════════════════════════
    version, err := loadVersionInfo()
    if err != nil {
        slog.Warn("bootstrap: version info load failed (degraded)", 
            "error", err)
        // 降级：使用占位符版本
        version = &VersionInfo{
            Version: "unknown",
            BuildNumber: 0,
            GitCommit: "unknown",
        }
    }
    result.Version = version
    slog.Info("bootstrap: version loaded", 
        "version", version.Version, 
        "build", version.BuildNumber)
    
    // ════════════════════════════════════════════════════════════
    // Phase 5: Profiling（WARN - 可选）
    // ════════════════════════════════════════════════════════════
    if cfg.EnablePprof {
        pprofSrv, err := startProfiling(cfg.PprofAddr)
        if err != nil {
            slog.Warn("bootstrap: pprof server start failed (degraded)", 
                "error", err, 
                "addr", cfg.PprofAddr)
        } else {
            result.PprofServer = pprofSrv
            slog.Info("bootstrap: pprof server started", 
                "addr", cfg.PprofAddr)
        }
    }
    
    slog.Info("bootstrap: all phases completed", 
        "duration_ms", time.Since(start).Milliseconds())
    return result, nil
}
```

---

## 三、调用顺序设计

### 3.1 串行 vs 并行决策

**原则**：优先保证正确性，性能非瓶颈（启动只执行一次）

| 模块 | 执行方式 | 理由 |
|------|---------|------|
| Config | **串行** | 所有模块的前置依赖 |
| Logging | **串行** | 依赖 Config，且后续模块需要日志 |
| Signal | **串行** | Context 是全局依赖 |
| Version | **串行**（可并行） | 读文件快（<10ms），并行收益低 |
| Profiling | **串行**（可并行） | 启动 HTTP server 快（<50ms） |

**决策**：**全部串行**，代码简单，启动时间 <100ms，无需优化。

**未来优化**：如果 Version/Profiling 变慢，可改为 goroutine + WaitGroup。

### 3.2 错误处理策略

```go
// 错误分类
const (
    ErrorClassFatal   = "fatal"    // Config, Logging, Signal
    ErrorClassWarning = "warning"  // Version, Profiling
)

// 处理策略
func handleBootstrapError(phase string, err error, class string) error {
    if class == ErrorClassFatal {
        // 致命错误：立即返回，调用者 panic
        return fmt.Errorf("%s failed: %w", phase, err)
    }
    
    // 警告错误：记录日志，降级启动
    slog.Warn("bootstrap phase failed (degraded)", 
        "phase", phase, 
        "error", err)
    return nil
}
```

---

## 四、Context 传递链路

### 4.1 Context 层次结构

```
context.Background()
  │
  └─→ signal.NotifyContext(background, SIGINT, SIGTERM)
        │
        ├─→ [主 context] ─────────────────────────────┐
        │     ├─ 传递给 HTTP server                   │
        │     ├─ 传递给所有 worker                    │
        │     ├─ 传递给 registration.Start()          │
        │     └─ <-ctx.Done() 触发优雅关闭           │
        │                                              │
        └─→ [probe context] ──────────────────────────┘
              └─ context.WithCancel(主 context)
                 └─ 关闭时先 cancel probe，再关闭主服务
```

### 4.2 Context 注入点（main.go 改动）

**当前代码**（main.go:8873-8892）：
```go
// 行 8873-8879：信号上下文创建
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
defer stop()
defer markShutdownPhase()

// 行 8888-8892：Probe 专用上下文
var probeRunner *mockprobe.Runner
probeCtx, probeCancel := context.WithCancel(ctx)
defer probeCancel()
```

**重构后代码**：
```go
// Bootstrap 返回带信号的 context
result, err := bootstrap.Bootstrap()
if err != nil {
    panic(fmt.Sprintf("bootstrap failed: %v", err))
}
defer result.StopSignal()
defer markShutdownPhase()

ctx := result.Ctx
cfg := result.Config

// Probe context 派生（逻辑不变）
var probeRunner *mockprobe.Runner
probeCtx, probeCancel := context.WithCancel(ctx)
defer probeCancel()
```

---

## 五、main.go 改动清单

### 5.1 精确行号改动

| 操作 | 原行号 | 新行号 | 说明 |
|------|-------|--------|------|
| **删除** | 301-315 | - | 删除 `logging.InstallEarly()` 调用（移入 Bootstrap） |
| **替换** | 8873-8879 | 8873-8880 | 用 `bootstrap.Bootstrap()` 替换 `signal.NotifyContext()` |
| **修改** | ~400-500 | ~400-480 | 删除 `loadGatewayConfig()` 调用（已在 Bootstrap 中） |
| **新增** | 15 | 16 | `import "github.com/kaixuan/llm-gateway-go/cmd/gateway/bootstrap"` |

### 5.2 Before → After 对比

#### Before（当前 main.go）
```go
// Line ~301-315
// rule 71：规范层必须装在**任何日志产生之前**
// ...
logging.InstallEarly()

// Line ~400-500（loadGatewayConfig 调用）
cfg, sessionTTL, configFile, storageRt, persistentLogger, cfgStore, persistentLogDir := loadGatewayConfig()

// Line 8873-8879
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
defer stop()
defer markShutdownPhase()
```

#### After（重构后 main.go）
```go
// Line ~301：移除 logging.InstallEarly()（已在 Bootstrap 中）

// Line ~400：简化配置加载
result, err := bootstrap.Bootstrap()
if err != nil {
    // 关键模块失败，无法启动
    panic(fmt.Sprintf("bootstrap failed: %v", err))
}
defer result.StopSignal()
defer markShutdownPhase()

// 解包结果
ctx := result.Ctx
cfg := result.Config
persistentLogger := result.Logger
// storageRt, cfgStore 仍需 loadGatewayConfig() 中的其他逻辑
// (这部分暂不重构，Stage 1 只聚焦 5 个模块)

// Line 8888：probe context 创建（逻辑不变）
probeCtx, probeCancel := context.WithCancel(ctx)
defer probeCancel()
```

### 5.3 新增 import

```go
import (
    // ... 现有 import
    "github.com/kaixuan/llm-gateway-go/cmd/gateway/bootstrap"
)
```

---

## 六、单测方案

### 6.1 测试文件：`cmd/gateway/bootstrap/bootstrap_test.go`

#### Test Case 1: 正常启动流程
```go
func TestBootstrap_Success(t *testing.T) {
    // 设置测试环境变量
    os.Setenv("LLM_GATEWAY_DATABASE_URL", "postgres://test")
    os.Setenv("LLM_GATEWAY_SECRET_KEY", "test-secret")
    defer os.Clearenv()
    
    result, err := Bootstrap()
    require.NoError(t, err)
    require.NotNil(t, result)
    
    // 验证关键字段
    assert.NotNil(t, result.Ctx)
    assert.NotNil(t, result.StopSignal)
    assert.NotNil(t, result.Config)
    assert.NotNil(t, result.Logger)
    
    // 清理
    result.StopSignal()
    if result.PprofServer != nil {
        result.PprofServer.Close()
    }
}
```

#### Test Case 2: Config 加载失败
```go
func TestBootstrap_ConfigLoadFailure(t *testing.T) {
    // 清空必需的环境变量
    os.Clearenv()
    // （如果配置校验要求必填字段）
    
    result, err := Bootstrap()
    
    // 应该返回错误
    assert.Error(t, err)
    assert.Nil(t, result)
    assert.Contains(t, err.Error(), "config")
}
```

#### Test Case 3: Version 加载失败降级
```go
func TestBootstrap_VersionLoadFailure_Degraded(t *testing.T) {
    // 设置正常环境
    setupTestEnv(t)
    defer os.Clearenv()
    
    // 删除 version.json（模拟失败）
    os.Remove("version.json")
    
    result, err := Bootstrap()
    
    // 不应该返回错误（降级启动）
    require.NoError(t, err)
    require.NotNil(t, result)
    
    // Version 应该是降级的占位符
    assert.Equal(t, "unknown", result.Version.Version)
    assert.Equal(t, 0, result.Version.BuildNumber)
    
    result.StopSignal()
}
```

#### Test Case 4: Signal Context 正常工作
```go
func TestBootstrap_SignalContextWorks(t *testing.T) {
    setupTestEnv(t)
    defer os.Clearenv()
    
    result, err := Bootstrap()
    require.NoError(t, err)
    defer result.StopSignal()
    
    // Context 初始不应该 Done
    select {
    case <-result.Ctx.Done():
        t.Fatal("context should not be done immediately")
    default:
        // OK
    }
    
    // 手动调用 stop
    result.StopSignal()
    
    // Context 应该被取消
    select {
    case <-result.Ctx.Done():
        // OK
    case <-time.After(100 * time.Millisecond):
        t.Fatal("context was not cancelled by StopSignal()")
    }
}
```

#### Test Case 5: Profiling 可选启动
```go
func TestBootstrap_ProfilingOptional(t *testing.T) {
    setupTestEnv(t)
    defer os.Clearenv()
    
    // Case 1: Profiling 未启用
    os.Setenv("LLM_GATEWAY_ENABLE_PPROF", "false")
    result1, err := Bootstrap()
    require.NoError(t, err)
    assert.Nil(t, result1.PprofServer)
    result1.StopSignal()
    
    // Case 2: Profiling 启用
    os.Setenv("LLM_GATEWAY_ENABLE_PPROF", "true")
    os.Setenv("LLM_GATEWAY_PPROF_ADDR", ":16060")
    result2, err := Bootstrap()
    require.NoError(t, err)
    assert.NotNil(t, result2.PprofServer)
    result2.PprofServer.Close()
    result2.StopSignal()
}
```

### 6.2 表驱动测试

```go
func TestBootstrap_ErrorScenarios(t *testing.T) {
    tests := []struct {
        name          string
        setupEnv      func()
        expectError   bool
        errorContains string
    }{
        {
            name: "missing_database_url",
            setupEnv: func() {
                os.Clearenv()
                os.Setenv("LLM_GATEWAY_SECRET_KEY", "test")
            },
            expectError:   true,
            errorContains: "database",
        },
        {
            name: "missing_secret_key",
            setupEnv: func() {
                os.Clearenv()
                os.Setenv("LLM_GATEWAY_DATABASE_URL", "postgres://test")
            },
            expectError:   true,
            errorContains: "secret",
        },
        {
            name: "all_required_present",
            setupEnv: func() {
                os.Setenv("LLM_GATEWAY_DATABASE_URL", "postgres://test")
                os.Setenv("LLM_GATEWAY_SECRET_KEY", "test-secret")
                os.Setenv("LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY", "test-cek")
                os.Setenv("CURSOR_HMAC_SECRET", "test-hmac")
            },
            expectError: false,
        },
    }
    
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            tt.setupEnv()
            defer os.Clearenv()
            
            result, err := Bootstrap()
            
            if tt.expectError {
                assert.Error(t, err)
                if tt.errorContains != "" {
                    assert.Contains(t, err.Error(), tt.errorContains)
                }
            } else {
                assert.NoError(t, err)
                assert.NotNil(t, result)
                result.StopSignal()
            }
        })
    }
}
```

---

## 七、验证清单（6 步）

### ✅ Step 1: 配置加载优先级正确

**验证方法**：
```bash
# 1. 仅环境变量
export LLM_GATEWAY_LISTEN=:9000
go run ./cmd/gateway &
# 检查：监听 :9000

# 2. 环境变量 + YAML（YAML 应覆盖）
echo "listen: :9001" > config.yml
go run ./cmd/gateway &
# 检查：监听 :9001（YAML 优先）

# 3. 验证默认值
unset LLM_GATEWAY_LISTEN
rm config.yml
go run ./cmd/gateway &
# 检查：监听 :8781（默认值）
```

### ✅ Step 2: 日志级别生效

**验证方法**：
```bash
# Debug 级别
export LLM_GATEWAY_LOG_LEVEL=debug
go run ./cmd/gateway 2>&1 | grep "bootstrap:"
# 应该看到 DEBUG 级别日志

# Info 级别（默认）
export LLM_GATEWAY_LOG_LEVEL=info
go run ./cmd/gateway 2>&1 | grep "bootstrap:"
# 应该看到 INFO，不应该有 DEBUG
```

### ✅ Step 3: 信号捕获工作

**验证方法**：
```bash
# 启动服务
go run ./cmd/gateway &
PID=$!

# 发送 SIGTERM
kill -TERM $PID

# 检查日志
# 应该看到：
# - "gateway shutting down"
# - "graceful shutdown" 相关日志
# - 进程在 36s 内正常退出
```

### ✅ Step 4: 版本信息加载

**验证方法**：
```bash
# 1. 有 version.json
echo '{"version":"v1.2.3","build_number":42}' > version.json
go run ./cmd/gateway 2>&1 | grep "version loaded"
# 应该看到：version=v1.2.3, build=42

# 2. 无 version.json（降级）
rm version.json
go run ./cmd/gateway 2>&1 | grep "version"
# 应该看到：version=unknown, build=0
# 应该看到 WARN 日志："version info load failed (degraded)"
```

### ✅ Step 5: Profiling 可选启动

**验证方法**：
```bash
# 1. Profiling 关闭（默认）
go run ./cmd/gateway &
curl http://localhost:6060/debug/pprof/
# 应该连接失败（端口未监听）

# 2. Profiling 开启
export LLM_GATEWAY_ENABLE_PPROF=true
export LLM_GATEWAY_PPROF_ADDR=:6060
go run ./cmd/gateway &
curl http://localhost:6060/debug/pprof/
# 应该返回 pprof index 页面
```

### ✅ Step 6: Bootstrap 性能

**验证方法**：
```bash
# 记录启动时间
time go run ./cmd/gateway 2>&1 | head -20

# 应该看到 Bootstrap 完成时间
# "bootstrap: all phases completed, duration_ms=XXX"
# 预期：< 100ms（正常情况）
```

**性能基准**：
- Config 加载：< 10ms
- Logging 初始化：< 20ms
- Signal 设置：< 1ms
- Version 加载：< 10ms
- Profiling 启动：< 50ms
- **总计**：< 100ms

---

## 八、相关文档

| 文档 | 路径 | 关系 |
|------|------|------|
| 配置与标志 | `01-config-flags.md` | Bootstrap Phase 1 输入 |
| 日志初始化 | `02-logging.md` | Bootstrap Phase 2（待补） |
| 版本信息 | `03-version-info.md` | Bootstrap Phase 4（待补） |
| 信号处理 | `04-signal-shutdown.md` | Bootstrap Phase 3 输入 |
| 性能分析 | `05-profiling.md` | Bootstrap Phase 5（待补） |
| Shutdown 预算 | `shutdown_budget.go` | Bootstrap 返回 context 的生命周期 |
| Panic 阶段标记 | `panic_phase.go` | 配合 Bootstrap 的 shutdown 标记 |

---

## 九、实现路线图

### Phase A: 准备工作（1-2 天）
- [ ] 完成 02-logging.md 分析文档
- [ ] 完成 03-version-info.md 分析文档
- [ ] 完成 05-profiling.md 分析文档

### Phase B: 实现 Bootstrap（2-3 天）
- [ ] 创建 `cmd/gateway/bootstrap/bootstrap.go`
- [ ] 实现 `Bootstrap()` 函数
- [ ] 实现 5 个辅助函数（loadConfig, initLogging, setupSignalHandling, loadVersionInfo, startProfiling）
- [ ] 编写单测 `bootstrap_test.go`

### Phase C: 重构 main.go（1 天）
- [ ] 修改 main.go 使用 `Bootstrap()`
- [ ] 删除重复代码
- [ ] 验证编译通过
- [ ] 运行集成测试

### Phase D: 验证与文档（1 天）
- [ ] 执行 6 步验证清单
- [ ] 更新 README
- [ ] 提交 PR

**总计**：5-7 天

---

## 十、风险与缓解

### 10.1 风险矩阵

| 风险 | 严重性 | 可能性 | 缓解措施 |
|------|-------|--------|---------|
| **Config 加载失败导致无法启动** | 🔴 高 | 低 | 完整单测 + 生产环境 fail-closed |
| **Logging 初始化失败丢失日志** | 🔴 高 | 低 | 降级到 stderr 输出 |
| **Signal 处理失败无法优雅关闭** | 🟡 中 | 低 | 单测覆盖信号捕获 |
| **Version 信息缺失** | 🟢 低 | 中 | 降级到 "unknown"，不影响核心功能 |
| **Profiling 启动失败** | 🟢 低 | 中 | 可选功能，失败仅记录 WARN |
| **Context 传递错误导致服务无法关闭** | 🔴 高 | 低 | 单测验证 context 链路 + 人工测试信号 |

### 10.2 回滚计划

如果 Bootstrap 重构导致问题：

```bash
# 1. 立即回滚到 main 分支
git revert <bootstrap-commit-hash>

# 2. 或使用 feature flag 禁用
export LLM_GATEWAY_USE_OLD_BOOTSTRAP=true

# 3. 重新部署
./scripts/deploy.sh
```

---

## 十一、附录

### A. Bootstrap() 完整签名

```go
// Bootstrap 执行 Stage 1 的 5 个模块初始化。
//
// 职责：
//   1. 加载配置（环境变量 + YAML，校验必填字段）
//   2. 初始化日志系统（slog + 文件轮转）
//   3. 创建信号处理 context（SIGINT/SIGTERM）
//   4. 加载版本信息（非关键，失败降级）
//   5. 启动 profiling server（可选）
//
// 执行顺序：串行（Config → Logging → Signal → Version → Profiling）
//
// 错误策略：
//   - Config/Logging/Signal 失败 → 返回 error（调用者应 panic）
//   - Version/Profiling 失败 → 记录 WARN，降级启动
//
// 性能：
//   - 正常情况：< 100ms
//   - 最坏情况：< 500ms（包含 YAML 文件解析）
//
// 返回值：
//   - result: 包含 Ctx, Config, Logger, Version, PprofServer
//   - error: 仅在关键模块失败时返回
//
// 使用示例：
//   result, err := bootstrap.Bootstrap()
//   if err != nil {
//       panic(fmt.Sprintf("bootstrap failed: %v", err))
//   }
//   defer result.StopSignal()
//   defer markShutdownPhase()
//
//   ctx := result.Ctx
//   cfg := result.Config
//   // ... 使用 ctx 和 cfg
func Bootstrap() (*BootstrapResult, error)
```

### B. BootstrapResult 完整定义

```go
// BootstrapResult 封装 Bootstrap() 的所有输出。
type BootstrapResult struct {
    // Ctx 是带信号监听的主 context。
    // 当收到 SIGINT/SIGTERM 时，Ctx.Done() 会被触发。
    Ctx context.Context
    
    // StopSignal 用于手动停止信号监听（通常由 defer 调用）。
    // 调用后 Ctx.Done() 会立即触发。
    StopSignal context.CancelFunc
    
    // Config 是已加载并校验的配置对象。
    // 包含所有环境变量和 YAML 配置的合并结果。
    Config *config.Config
    
    // Logger 是持久化日志器，用于记录 shutdown 事件。
    // 普通日志应使用 slog.Default()。
    Logger *PersistentLogger
    
    // Version 是版本信息（git commit, build number 等）。
    // 如果读取失败，会降级为占位符版本（Version="unknown", BuildNumber=0）。
    Version *VersionInfo
    
    // PprofServer 是 pprof HTTP server（如果启用）。
    // nil 表示 profiling 未启用或启动失败。
    // 关闭时需要调用 PprofServer.Close() 或 PprofServer.Shutdown(ctx)。
    PprofServer *http.Server
}
```

### C. 错误码定义

```go
// Bootstrap 错误码（用于日志和监控）
const (
    ErrCodeConfigLoad       = "bootstrap.config.load"
    ErrCodeConfigValidate   = "bootstrap.config.validate"
    ErrCodeLoggingInit      = "bootstrap.logging.init"
    ErrCodeSignalSetup      = "bootstrap.signal.setup"
    ErrCodeVersionLoad      = "bootstrap.version.load"      // 非关键
    ErrCodeProfilingStart   = "bootstrap.profiling.start"   // 非关键
)
```

---

**文档版本**：v1.0  
**生成时间**：2026-12-08  
**作者**：龙王 AI Agent  
**审查状态**：待审查  
**下次更新**：补充 02/03/05 模块文档后更新依赖细节
