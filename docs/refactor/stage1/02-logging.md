# Stage 1 Bootstrap 重构 — 日志初始化提取方案

**生成时间**: 2026-01-23  
**分析对象**: `cmd/gateway/main.go` + `cmd/gateway/main_config.go`  
**目标**: 提取所有日志初始化逻辑到独立模块

---

## 1. 代码清单

### 1.1 早期日志初始化（main.go）

**位置**: `cmd/gateway/main.go:301-310`

```go
// rule 71：规范层必须装在**任何日志产生之前**。
//
// 配置加载过程本身就会打日志——下一步的 loadHardBlockPolicy() 就打
// "hard block allowlist loaded"。若等 logging.Init（在 config.Load() 之后）
// 才装规范层，那几行会是旧格式（纯文本、缺 service/version/env/instance_id），
// 同一进程出现两种格式 ⇒ AI 侧要么写两套解析分支，要么把早期行判为不合规。
//
// 这里只装规范层（输出到 stderr）；后面的 logging.Init 会用文件管线
// （落盘 + Bleve fanout + 规范层）整体替换它。
logging.InstallEarly(gatewayEarlyLogLevel())
```

**位置**: `cmd/gateway/main.go:9495-9510`

```go
// gatewayEarlyLogLevel 从环境变量取早期日志级别。
//
// 早期窗口（配置加载过程）只有几行日志，级别取不准无所谓——
// 但**默认值必须是 info**：用 debug 会让早期窗口静默，
// 用 trace 则会先装一个比最终级别更宽的 handler。
func gatewayEarlyLogLevel() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LLM_GATEWAY_LOG_LEVEL"))) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
```

### 1.2 主日志初始化（main_config.go）

**位置**: `cmd/gateway/main_config.go:104-202`

```go
// initGatewayLogging installs the final logging pipeline (file rotation +
// rule-71 canonical layer) and the persistent logger for critical events.
//
// Moved verbatim from main() (log-level switch through
// InitPersistentLogger) as part of the P1 main.go split refactor.
// The panic-recovery defer that used to follow this block stays in main():
// a defer only covers its own function, and that one must guard the whole
// startup, including the config-validation panics that follow.
func initGatewayLogging(cfg *config.Config) *logger.PersistentLogger {
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}

	// File-based rotation. When LLM_GATEWAY_LOG_FILE is set, slog's
	// default handler is replaced with one that writes JSON to the
	// rotated log file (and mirrors to stderr for safety). When the
	// env var is empty, logging.Init is a no-op and slog stays on
	// stderr. See internal/logging for the rotation policy and
	// config/config.go for the operator-spec defaults.
	logging.SetLevel(level)
	logCfg := logging.DefaultConfig()
	logCfg.File = cfg.LogFile
	logCfg.MaxSizeMB = cfg.LogMaxSizeMB
	logCfg.MaxBackups = cfg.LogMaxBackups
	logCfg.MaxAgeDays = cfg.LogMaxAgeDays
	logCfg.Compress = cfg.LogCompress
	if _, err := logging.Init(logCfg, level); err != nil {
		// Fall back to stderr so the service still starts and the
		// operator sees the misconfiguration in the log.
		fmt.Fprintf(os.Stderr, "logging: file rotation disabled: %v\n", err)
		// 2026-11-10 审计 C1：降级路径同样过 rule 71 规范层（必填字段 +
		// 脱敏）。此前裸 JSONHandler 会把早装规范层顶掉 ⇒ 降级窗口的行
		// 既缺 service/version/env 必填字段也不过脱敏。
		slog.SetDefault(logging.NewServiceStderrLogger(level))
	}

	// ── Initialize Persistent Logger ──────────────────────────────────────
	// 2026-09-04: Initialize persistent logger early so critical startup
	// errors and abnormal exits are captured to dedicated log files that
	// survive restarts. Log directory defaults to ./logs or can be overridden
	// via LLM_GATEWAY_PERSISTENT_LOG_DIR.
	persistentLogDir := os.Getenv("LLM_GATEWAY_PERSISTENT_LOG_DIR")
	if persistentLogDir == "" {
		persistentLogDir = "./logs"
	}
	// rule 71：instance_id 必须是**进程级常量**（能升为 Loki 标签的前提）。
	//
	// 取自 internal/logging 的进程级缓存，而不是自己再算一份——
	// 规范层（早装/全装/热加载）写入的 instance_id 与这里必须是同一个值，
	// 否则主日志与持久化日志的 instance_id 对不上，
	// 「按 instance_id 聚合一个实例的全部日志」就失效了。
	instanceID := logging.InstanceID()

	persistentLoggerCfg := logger.PersistentLoggerConfig{
		LogDir:     persistentLogDir,
		MaxSize:    100, // 100MB per file
		MaxBackups: 10,
		MaxAge:     30, // 30 days
		Compress:   true,
		InstanceID: instanceID,
		// rule 71：持久化日志（critical/error/panic/shutdown/audit）
		// 与主日志同一套规范字段——事故复盘时读这些文件的正是人和 AI。
		//
		// 工厂在**这里**构造而不是 pkg/logger 直接 import internal/logging：
		// internal/logging → metrics → pkg/logger ⇒ 反向 import 会成环。
		HandlerFactory: func(w io.Writer, level slog.Level) slog.Handler {
			h, err := logging.NewStandardHandler(w, logging.StandardOptions{
				Service: logging.ServiceName(),
				Version: logging.ServiceVersion(),
				Env:     logging.ServiceEnv(),
				Level:   level,
				// 与主日志同一个 instance_id：保留名优先，
				// 规范层注入的值会覆盖业务侧传的同名属性。
				InstanceID: instanceID,
			})
			if err != nil {
				// 规范层起不来不能拖垮持久化日志——退回裸 JSON handler。
				fmt.Fprintf(os.Stderr, "logging: standard layer init failed for persistent log: %v\n", err)
				return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})
			}
			return h
		},
	}

	persistentLogger, err := logger.InitPersistentLogger(persistentLoggerCfg)
	if err != nil {
		slog.Error("failed to initialize persistent logger", "error", err)
		// Non-fatal: continue without persistent logging
	} else {
		slog.Info("persistent logger initialized", "log_dir", persistentLogDir)
	}
	return persistentLogger
}
```

### 1.3 日志关闭（main.go）

**位置**: `cmd/gateway/main.go:9469-9471`

```go
// Flush + close the rotated log file last so the final
// "gateway stopped" record (and any deferred background-task
// shutdown logs above) make it to disk.
if err := logging.Shutdown(); err != nil {
	fmt.Fprintf(os.Stderr, "logging: shutdown error: %v\n", err)
}
```

### 1.4 Raw Data Logger 初始化（main.go）

**位置**: `cmd/gateway/main.go:1723-1733`

```go
rawSink, err := logging.NewRawSink(logDir, maxSize, true, os.Getenv("LLM_GATEWAY_RAW_LOG_SINK"))
if err != nil {
	slog.Error("raw log sink creation failed", "error", err)
	return nil, nil, err
}
slog.Info("raw log sink created",
	"dir", logDir,
	"sink", logging.RawSinkModeName(os.Getenv("LLM_GATEWAY_RAW_LOG_SINK")),
)
if buffered, ok := rawSink.(*logging.BufferedRawSink); ok {
	// (buffered sink flush logic follows...)
}
```

**位置**: `cmd/gateway/main.go:1755`

```go
anomalyReporter = logging.NewLockFreeAnomalyReporterWithRawLogLocator(endpoint, true, 1000, locator)
```

### 1.5 日志配置热更新（main.go）

**位置**: `cmd/gateway/main.go:6122`

```go
if lc := logging.ActiveConfig(); lc.File != "" {
	// (hot reload logic)
}
```

---

## 2. 依赖的全局变量与包

### 2.1 环境变量

| 环境变量 | 用途 | 默认值 |
|---------|------|--------|
| `LLM_GATEWAY_LOG_LEVEL` | 早期日志级别 | `info` |
| `LLM_GATEWAY_PERSISTENT_LOG_DIR` | 持久化日志目录 | `./logs` |
| `LLM_GATEWAY_RAW_LOG_SINK` | Raw 日志 Sink 模式 | - |

### 2.2 Config 字段

来自 `config.Config` 结构体：

- `LogLevel` (string)
- `LogFile` (string)
- `LogMaxSizeMB` (int)
- `LogMaxBackups` (int)
- `LogMaxAgeDays` (int)
- `LogCompress` (bool)

### 2.3 依赖包

| 包路径 | 用途 |
|--------|------|
| `log/slog` | 标准库日志接口 |
| `github.com/kaixuan/llm-gateway-go/internal/logging` | 日志核心逻辑 |
| `github.com/kaixuan/llm-gateway-go/pkg/logger` | 持久化日志 |

### 2.4 logging 包 API

- `logging.InstallEarly(level slog.Level)` - 早期日志规范层
- `logging.SetLevel(level slog.Level)` - 设置日志级别
- `logging.DefaultConfig() *Config` - 获取默认配置
- `logging.Init(cfg *Config, level slog.Level) (io.Closer, error)` - 初始化主日志
- `logging.Shutdown() error` - 关闭日志系统
- `logging.InstanceID() string` - 获取实例 ID
- `logging.ServiceName() string` - 获取服务名
- `logging.ServiceVersion() string` - 获取服务版本
- `logging.ServiceEnv() string` - 获取服务环境
- `logging.NewServiceStderrLogger(level slog.Level) *slog.Logger` - 创建 stderr logger
- `logging.NewStandardHandler(w io.Writer, opts StandardOptions) (slog.Handler, error)` - 创建标准 handler
- `logging.NewRawSink(dir string, maxSize int64, compress bool, mode string) (RawSink, error)` - 创建 Raw Sink
- `logging.NewLockFreeAnomalyReporterWithRawLogLocator(...)` - 创建异常报告器
- `logging.ActiveConfig() *Config` - 获取当前配置
- `logging.RawSinkModeName(mode string) string` - 获取 Sink 模式名

---

## 3. 提取方案

### 3.1 目标文件

新建文件：**`cmd/gateway/bootstrap/logging.go`**

### 3.2 函数签名

```go
package bootstrap

import (
	"log/slog"
	
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/pkg/logger"
)

// InitLogging 初始化完整的日志系统（早期 + 主日志 + 持久化日志）
//
// 分两阶段：
// 1. 早期阶段：InstallEarly 装载规范层（stderr only）
// 2. 主阶段：Init 装载文件轮转 + 持久化日志
//
// 返回持久化日志实例（用于关键事件记录）和 cleanup 函数。
// cleanup 函数必须在进程退出前调用，确保日志完整落盘。
func InitLogging(cfg *config.Config) (*logger.PersistentLogger, func() error, error)

// earlyLogLevel 从环境变量读取早期日志级别（内部辅助函数）
func earlyLogLevel() slog.Level
```

### 3.3 核心逻辑

```go
func InitLogging(cfg *config.Config) (*logger.PersistentLogger, func() error, error) {
	// 阶段 1：早期日志规范层（rule 71）
	logging.InstallEarly(earlyLogLevel())
	
	// 阶段 2：主日志初始化
	persistentLogger := initMainLogging(cfg)
	
	// 返回 cleanup 函数
	cleanup := func() error {
		return logging.Shutdown()
	}
	
	return persistentLogger, cleanup, nil
}

func earlyLogLevel() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LLM_GATEWAY_LOG_LEVEL"))) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// initMainLogging 是 initGatewayLogging 的直接迁移
func initMainLogging(cfg *config.Config) *logger.PersistentLogger {
	// (完整迁移 main_config.go:112-202 的逻辑)
	// ...
}
```

### 3.4 迁移步骤

1. **创建 `bootstrap/logging.go`**
   - 复制 `gatewayEarlyLogLevel()` → `earlyLogLevel()`
   - 复制 `initGatewayLogging()` → `initMainLogging()`
   - 新增封装函数 `InitLogging()`

2. **修改 `main.go`**
   - 删除 `gatewayEarlyLogLevel()` 函数定义（L9495-9510）
   - 删除 L310 的 `logging.InstallEarly()` 调用
   - 在配置加载后调用 `bootstrap.InitLogging(cfg)`
   - 保存返回的 `persistentLogger` 和 `cleanup` 函数
   - 在退出前调用 `cleanup()` 替换 L9469 的 `logging.Shutdown()`

3. **修改 `main_config.go`**
   - 删除 `initGatewayLogging()` 函数（L104-202）
   - `loadGatewayConfig()` 不再调用 `initGatewayLogging()`
   - 由 `main()` 直接调用 `bootstrap.InitLogging()`

4. **Raw Logger 单独处理**
   - Raw Logger 初始化依赖运行时配置（logDir, maxSize 等）
   - **暂不迁移**到 bootstrap，保留在原位
   - 未来 Stage 2 可考虑抽取为独立函数

---

## 4. 单测方案

### 4.1 测试文件

新建文件：**`cmd/gateway/bootstrap/logging_test.go`**

### 4.2 测试用例

```go
package bootstrap

import (
	"os"
	"testing"
	
	"log/slog"
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEarlyLogLevel_Default 测试默认日志级别
func TestEarlyLogLevel_Default(t *testing.T) {
	os.Unsetenv("LLM_GATEWAY_LOG_LEVEL")
	level := earlyLogLevel()
	assert.Equal(t, slog.LevelInfo, level)
}

// TestEarlyLogLevel_Debug 测试 debug 级别
func TestEarlyLogLevel_Debug(t *testing.T) {
	os.Setenv("LLM_GATEWAY_LOG_LEVEL", "debug")
	defer os.Unsetenv("LLM_GATEWAY_LOG_LEVEL")
	level := earlyLogLevel()
	assert.Equal(t, slog.LevelDebug, level)
}

// TestEarlyLogLevel_Warn 测试 warn 级别
func TestEarlyLogLevel_Warn(t *testing.T) {
	os.Setenv("LLM_GATEWAY_LOG_LEVEL", "warn")
	defer os.Unsetenv("LLM_GATEWAY_LOG_LEVEL")
	level := earlyLogLevel()
	assert.Equal(t, slog.LevelWarn, level)
}

// TestEarlyLogLevel_Error 测试 error 级别
func TestEarlyLogLevel_Error(t *testing.T) {
	os.Setenv("LLM_GATEWAY_LOG_LEVEL", "error")
	defer os.Unsetenv("LLM_GATEWAY_LOG_LEVEL")
	level := earlyLogLevel()
	assert.Equal(t, slog.LevelError, level)
}

// TestEarlyLogLevel_CaseInsensitive 测试大小写不敏感
func TestEarlyLogLevel_CaseInsensitive(t *testing.T) {
	os.Setenv("LLM_GATEWAY_LOG_LEVEL", "DEBUG")
	defer os.Unsetenv("LLM_GATEWAY_LOG_LEVEL")
	level := earlyLogLevel()
	assert.Equal(t, slog.LevelDebug, level)
}

// TestInitLogging_Success 测试成功初始化
func TestInitLogging_Success(t *testing.T) {
	cfg := &config.Config{
		LogLevel:      "info",
		LogFile:       "",  // stderr only
		LogMaxSizeMB:  100,
		LogMaxBackups: 3,
		LogMaxAgeDays: 7,
		LogCompress:   true,
	}
	
	persistentLogger, cleanup, err := InitLogging(cfg)
	require.NoError(t, err)
	require.NotNil(t, cleanup)
	
	// 清理
	if persistentLogger != nil {
		_ = persistentLogger.Close()
	}
	_ = cleanup()
}

// TestInitLogging_FileRotation 测试文件轮转配置
func TestInitLogging_FileRotation(t *testing.T) {
	tmpDir := t.TempDir()
	logFile := tmpDir + "/test.log"
	
	cfg := &config.Config{
		LogLevel:      "debug",
		LogFile:       logFile,
		LogMaxSizeMB:  50,
		LogMaxBackups: 5,
		LogMaxAgeDays: 30,
		LogCompress:   false,
	}
	
	persistentLogger, cleanup, err := InitLogging(cfg)
	require.NoError(t, err)
	require.NotNil(t, cleanup)
	
	// 验证日志文件创建
	_, statErr := os.Stat(logFile)
	assert.NoError(t, statErr, "log file should be created")
	
	// 清理
	if persistentLogger != nil {
		_ = persistentLogger.Close()
	}
	_ = cleanup()
}

// TestInitLogging_CleanupFunction 测试 cleanup 函数
func TestInitLogging_CleanupFunction(t *testing.T) {
	cfg := &config.Config{
		LogLevel: "info",
		LogFile:  "",
	}
	
	_, cleanup, err := InitLogging(cfg)
	require.NoError(t, err)
	require.NotNil(t, cleanup)
	
	// cleanup 应该可以多次调用（幂等性）
	err = cleanup()
	assert.NoError(t, err)
	
	err = cleanup()
	assert.NoError(t, err)
}
```

### 4.3 集成测试

```go
// TestInitLogging_Integration 集成测试：验证日志真实输出
func TestInitLogging_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	
	tmpDir := t.TempDir()
	logFile := tmpDir + "/integration.log"
	
	cfg := &config.Config{
		LogLevel:      "info",
		LogFile:       logFile,
		LogMaxSizeMB:  10,
		LogMaxBackups: 2,
		LogMaxAgeDays: 1,
		LogCompress:   false,
	}
	
	persistentLogger, cleanup, err := InitLogging(cfg)
	require.NoError(t, err)
	defer func() {
		if persistentLogger != nil {
			_ = persistentLogger.Close()
		}
		_ = cleanup()
	}()
	
	// 写入测试日志
	slog.Info("integration test log message", "test_id", "12345")
	
	// 强制 flush
	err = cleanup()
	require.NoError(t, err)
	
	// 验证日志内容
	content, readErr := os.ReadFile(logFile)
	require.NoError(t, readErr)
	assert.Contains(t, string(content), "integration test log message")
	assert.Contains(t, string(content), "test_id")
}
```

---

## 5. 风险与注意事项

### 5.1 执行顺序依赖

⚠️ **关键约束**：早期日志必须在**任何日志产生之前**初始化

- `logging.InstallEarly()` 必须在 `loadHardBlockPolicy()` 之前
- `logging.Init()` 必须在配置加载完成之后
- 顺序错误会导致日志格式不一致（rule 71 违反）

### 5.2 Panic Recovery

持久化日志的 panic-recovery defer 必须保留在 `main()` 中：

```go
defer func() {
	if panicMsg := recover(); panicMsg != nil {
		if persistentLogger != nil {
			persistentLogger.LogPanic("panic during startup", stackTrace, "panic", panicMsg)
			_ = persistentLogger.Close()
		}
	}
}()
```

**原因**：defer 只覆盖当前函数，而 panic 可能发生在配置验证等后续步骤。

### 5.3 循环依赖

持久化日志的 HandlerFactory 必须在 `main()` / `bootstrap` 层构造：

```
internal/logging → metrics → pkg/logger
```

如果 `pkg/logger` 直接 import `internal/logging` 会形成循环依赖。

### 5.4 Raw Logger 分离

Raw Logger 初始化依赖：
- `logDir` (运行时动态配置)
- `maxSize` (运行时动态配置)
- `LLM_GATEWAY_RAW_LOG_SINK` (环境变量)

建议 Stage 1 暂不迁移，保持在 main.go 原位。

---

## 6. 验证清单

提取完成后，必须验证：

- [ ] `go build ./cmd/gateway` 编译通过
- [ ] 单测全部通过：`go test ./cmd/gateway/bootstrap -v`
- [ ] 早期日志正常输出（带 rule 71 规范字段）
- [ ] 主日志文件正常创建与轮转
- [ ] 持久化日志正常记录 critical 事件
- [ ] 进程退出时日志完整落盘
- [ ] 日志格式前后一致（无格式漂移）
- [ ] `instance_id` 在早期日志、主日志、持久化日志中保持一致

---

## 7. 后续优化

Stage 2 可考虑：

1. **Raw Logger 提取**
   - 创建 `InitRawLogger(logDir, maxSize string) (logging.RawSink, error)`
   - 统一日志初始化接口

2. **日志配置热更新**
   - 提取 `ReloadLoggingConfig()` 函数
   - 支持运行时动态调整日志级别

3. **日志 Sink 插件化**
   - 支持多 Sink 注册（file, stdout, remote）
   - 统一管理生命周期

---

**文档版本**: v1.0  
**审核状态**: ✅ 待审核  
**预计工作量**: 2-3 小时
