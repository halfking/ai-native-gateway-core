# Stage 1: 配置与命令行标志梳理

## 执行摘要

**关键发现**：`cmd/gateway/main.go` **没有使用 `flag` 包**。配置系统完全基于环境变量 + YAML 文件。

- **配置加载入口**：`config.Load()` (config/config.go:583)
- **配置重构文件**：`cmd/gateway/main_config.go` (P1 main.go split refactor)
- **全局变量**：10 个包级变量用于跨作用域依赖注入

---

## 一、配置加载架构

### 1.1 核心流程

```
main()
  → loadGatewayConfig()           // cmd/gateway/main_config.go:46
      → loadBaseConfig()           // :78  加载环境变量
          → config.Load()          // config/config.go:583
      → initGatewayLogging()       // main_config.go:112
      → applyConfigOverlay()       // :214  叠加 YAML 文件
          → cfg.LoadFile()         // 可选 YAML 覆盖
      → initStorageAndConfigStore() // :288
```

### 1.2 配置优先级

```
环境变量 > YAML 文件 > 代码默认值
```

**证据**：
- `config/config.go:583-732` - `Load()` 函数先读环境变量设默认值
- `main_config.go:214-277` - `applyConfigOverlay()` 在 Load 之后调用 `LoadFile()`

---

## 二、配置字段清单

### 2.1 核心字段（环境变量 → 结构体字段映射）

| 环境变量 | 结构体字段 | 类型 | 默认值 | 位置 |
|---------|-----------|------|--------|------|
| `LLM_GATEWAY_DATABASE_URL` / `DATABASE_URL` | `DatabaseURL` | string | "" | config.go:17,585 |
| `LLM_GATEWAY_SECRET_KEY` / `SECRET_KEY` | `SecretKey` | string | "" | :20,586 |
| `LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY` | `CredentialEncryptionKey` | string | "" | :21,587 |
| `CURSOR_HMAC_SECRET` | `CursorHMACSecret` | string | "" | :22,588 |
| `LLM_GATEWAY_REDIS_ADDR` | `RedisAddr` | string | "" | :25,589 |
| `LLM_GATEWAY_REDIS_PASSWORD` | `RedisPassword` | string | "" | :26,590 |
| `LLM_GATEWAY_REDIS_DB` | `RedisDB` | int | 2 | :27,696-704 |
| `LLM_GATEWAY_LISTEN` | `Listen` | string | ":8781" | :45,591 |
| `LLM_GATEWAY_LOG_LEVEL` | `LogLevel` | string | "info" | :46,592 |
| `LLM_GATEWAY_RUNTIME_ROLE` | `RuntimeRole` | string | "active" | :50,593 |
| `LLM_GATEWAY_API_KEY` | `APIKey` | string | "" | :51,594 |
| `LLM_GATEWAY_CORS_ORIGINS` | `CORSOrigins` | string | "" | :52,595 |
| `LLM_GATEWAY_STATIC_DIR` | `StaticDir` | string | (auto) | :53,596 |
| `LLM_GATEWAY_PYTHON_ENDPOINT` | `PythonEndpoint` | string | "" | :70,597 |
| `LLM_GATEWAY_ADMIN_API_KEY` | `AdminAPIKey` | string | "" | :71,598 |
| `LLM_GATEWAY_UPSTREAM` | `UpstreamURL` | string | "http://127.0.0.1:8780" | :72,599 |
| `LLM_GATEWAY_DEFAULT_PROVIDER` | `DefaultProvider` | int | 1 | :73,719-727 |
| `LLM_GATEWAY_DEFAULT_CREDENTIAL` | `DefaultCred` | int | 1 | :74,728-732 |
| `LLM_GATEWAY_SESSION_TTL_HOURS` | `SessionTTLHours` | int | 72 | :30,617,706 |
| `LLM_GATEWAY_PENDING_TTL_SECONDS` | `PendingTTLSeconds` | int | 300 | :31,618,707 |
| `LLM_GATEWAY_TRUSTED_PROXY_CIDRS` | `TrustedProxyCIDRs` | []string | loopback | :42,624 |

### 2.2 超时与流控（Timeouts & Stream Control）

| 环境变量 | 字段 | 默认值 | 位置 |
|---------|------|--------|------|
| `LLM_GATEWAY_UPSTREAM_TIMEOUT` | `UpstreamTimeout` | 150 | :77,602,708 |
| `LLM_GATEWAY_STREAM_TIMEOUT` | `StreamTimeout` | 900 | :78,603,709 |
| `LLM_GATEWAY_STREAM_CHUNK_TIMEOUT` | `StreamChunkTimeout` | 600 | :79,604,710 |
| `LLM_GATEWAY_FIRST_BYTE_TIMEOUT` | `FirstByteTimeout` | 180 | :80,611,712 |
| `LLM_GATEWAY_KEEPALIVE_INTERVAL` | `KeepaliveInterval` | 15 | :81,612,718 |
| `LLM_GATEWAY_SSE_MAX_LINE_BYTES` | `SSEMaxLineBytes` | 16MB | :85,605,711 |
| `LLM_GATEWAY_STREAM_RETRY_THRESHOLD` | `StreamRetryThreshold` | 50 | :88,625,713 |

### 2.3 日志轮转（Log Rotation）

| 环境变量 | 字段 | 默认值 | 位置 |
|---------|------|--------|------|
| `LLM_GATEWAY_LOG_FILE` | `LogFile` | "" | :63,681 |
| `LLM_GATEWAY_LOG_MAX_SIZE_MB` | `LogMaxSizeMB` | 100 | :64,682 |
| `LLM_GATEWAY_LOG_MAX_BACKUPS` | `LogMaxBackups` | 10 | :65,683 |
| `LLM_GATEWAY_LOG_MAX_AGE_DAYS` | `LogMaxAgeDays` | 7 | :66,684 |
| `LLM_GATEWAY_LOG_COMPRESS` | `LogCompress` | true | :67,685 |

### 2.4 请求存活（Request Survival，docs/修订0811/18）

| 环境变量 | 字段 | 默认值 | 位置 |
|---------|------|--------|------|
| `LLM_GATEWAY_REQUEST_SURVIVAL_ENABLED` | `RequestSurvivalEnabled` | false | :124,638 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_DURABLE_ENABLED` | `RequestSurvivalDurableEnabled` | false | :129,639 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_INTERACTIVE_DEADLINE_SECONDS` | `RequestSurvivalInteractiveDeadlineSeconds` | 240 | :135,640 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_RETRY_INTERVAL_SECONDS` | `RequestSurvivalRetryIntervalSeconds` | 30 | :139,641 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_NIGHT_MAX_ATTEMPTS` | `RequestSurvivalNightMaxAttempts` | 600 | :142,642 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_NIGHT_START_HOUR` | `RequestSurvivalNightStartHour` | 20 | :143,643 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_DURABLE_DEADLINE_SECONDS` | `RequestSurvivalDurableDeadlineSeconds` | 86400 | :147,644 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_STATUS_INTERVAL_SECONDS` | `RequestSurvivalStatusIntervalSeconds` | 60 | :151,645 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_MAX_ATTEMPTS` | `RequestSurvivalMaxAttempts` | 100 | :169,650 |
| `LLM_GATEWAY_REQUEST_SURVIVAL_MAX_ACTIVE_TASKS_PER_TENANT` | `RequestSurvivalMaxActiveTasksPerTenant` | 100 | :173,651 |

### 2.5 流重试（Stream Retry，2026-08-12）

| 环境变量 | 字段 | 默认值 | 位置 |
|---------|------|--------|------|
| `LLM_GATEWAY_STREAM_RETRY_ENABLED` | `StreamRetryEnabled` | false | :99,630 |
| `LLM_GATEWAY_STREAM_RETRY_MAX_RETRIES` | `StreamRetryMaxRetries` | 3 | :103,631 |
| `LLM_GATEWAY_STREAM_RETRY_BASE_DELAY_MS` | `StreamRetryBaseDelayMs` | 200 | :107,632 |
| `LLM_GATEWAY_STREAM_RETRY_MAX_DELAY_MS` | `StreamRetryMaxDelayMs` | 5000 | :111,633 |
| `LLM_GATEWAY_STREAM_RETRY_KEEPALIVE_SECS` | `StreamRetryKeepaliveSecs` | 10 | :116,634 |

---

## 三、全局变量依赖

### 3.1 包级全局变量（cmd/gateway/main.go:184-256）

```go
// main.go:184-196
var (
    gAuditBus    *eventbus.MemoryBus
    gLarkCh      *notification.LarkBotChannel
    gApprovalMgr *sessionaudit.ApprovalManager
    gRestrictedMode bool
    gOmniFreeTracker *freeresource.QuotaTracker
)

// main.go:239-256
var (
    piErrorCollectorGlobal *promptinjection.ErrorCollector
    piErrorAnalyzerGlobal  *promptinjection.ErrorAnalyzer
    piSQLDBGlobal          *sql.DB
    analysisFallbackKeyProviderShared *analysisFallbackKeyProvider
    piDetectionChainWired bool
)
```

### 3.2 全局变量用途

| 变量名 | 类型 | 用途 | 初始化位置 | 消费位置 |
|--------|------|------|-----------|---------|
| `gAuditBus` | `*eventbus.MemoryBus` | 审计事件总线 | main() | 路由注册阶段 |
| `gLarkCh` | `*notification.LarkBotChannel` | 飞书机器人通知通道 | main() | 审批流 |
| `gApprovalMgr` | `*sessionaudit.ApprovalManager` | 会话审批管理器 | main() | 中间件 |
| `gRestrictedMode` | `bool` | license 失败标记 | license 校验 | 路由注册 |
| `gOmniFreeTracker` | `*freeresource.QuotaTracker` | OmniFree 配额跟踪 | OMNIFREE_ENABLED 分支 | SSE hub |
| `piErrorCollectorGlobal` | `*promptinjection.ErrorCollector` | PI 错误采集器 | PI 组件装配 | 管理面路由 |
| `piErrorAnalyzerGlobal` | `*promptinjection.ErrorAnalyzer` | PI 错误分析器 | PI 组件装配 | 管理面路由 |
| `piSQLDBGlobal` | `*sql.DB` | PI 组件专用 DB | PI 组件装配 | PI 分析链 |
| `analysisFallbackKeyProviderShared` | `*analysisFallbackKeyProvider` | 分析 key 回退 provider | main() | session summary 链 |
| `piDetectionChainWired` | `bool` | PI 检测链接线标记 | 检测器构造时 | 管理面状态 |

**设计模式**：Late-binding 包级单例（嵌套作用域跨越用局部变量无法实现）

---

## 四、提取方案

### 4.1 目标结构

```
internal/
  config/
    loader.go          // 配置加载器（从 config 包迁移）
    validator.go       // 配置校验逻辑
    overlay.go         // YAML 叠加逻辑
    loader_test.go
    validator_test.go
    overlay_test.go
  
cmd/gateway/
  config_wiring.go     // 配置到运行时对象的装配
  config_wiring_test.go
```

### 4.2 重构步骤

#### Step 1: 提取配置加载逻辑

**源文件**：`config/config.go:583-732` (`Load()` 函数)

**目标**：`internal/config/loader.go`

```go
package config

// NewLoader 创建配置加载器
func NewLoader(envReader EnvReader) *Loader {
    return &Loader{env: envReader}
}

type EnvReader interface {
    Get(key string) string
    GetAll() map[string]string
}

type Loader struct {
    env EnvReader
}

// Load 加载配置（环境变量 → Config 结构体）
func (l *Loader) Load() (*Config, error) {
    cfg := &Config{
        DatabaseURL: firstNonEmpty(
            l.env.Get("LLM_GATEWAY_DATABASE_URL"),
            l.env.Get("DATABASE_URL"),
        ),
        // ... 其他字段
    }
    return cfg, l.validate(cfg)
}
```

**单测**：
```go
// loader_test.go
func TestLoader_Load_DefaultValues(t *testing.T) {
    env := &mockEnvReader{data: map[string]string{}}
    loader := NewLoader(env)
    cfg, err := loader.Load()
    
    require.NoError(t, err)
    assert.Equal(t, ":8781", cfg.Listen)
    assert.Equal(t, "info", cfg.LogLevel)
    assert.Equal(t, 72, cfg.SessionTTLHours)
}

func TestLoader_Load_EnvOverride(t *testing.T) {
    env := &mockEnvReader{data: map[string]string{
        "LLM_GATEWAY_LISTEN": ":9000",
        "LLM_GATEWAY_LOG_LEVEL": "debug",
    }}
    loader := NewLoader(env)
    cfg, err := loader.Load()
    
    require.NoError(t, err)
    assert.Equal(t, ":9000", cfg.Listen)
    assert.Equal(t, "debug", cfg.LogLevel)
}
```

#### Step 2: 提取配置校验逻辑

**源文件**：
- `config/config.go:ValidateRuntimeRole()` (config 包方法)
- `config/config.go:ValidateAuthSecrets()` (config 包方法)
- `main_config.go:214-277` (applyConfigOverlay 中的校验)

**目标**：`internal/config/validator.go`

```go
package config

type Validator struct {
    isProduction bool
}

func NewValidator(isProduction bool) *Validator {
    return &Validator{isProduction: isProduction}
}

// ValidateRuntimeRole 校验运行时角色
func (v *Validator) ValidateRuntimeRole(role string) error {
    validRoles := []string{"active", "passive", "worker-only"}
    for _, r := range validRoles {
        if role == r {
            return nil
        }
    }
    return fmt.Errorf("invalid runtime_role: %s (valid: %v)", role, validRoles)
}

// ValidateAuthSecrets 校验认证密钥（生产环境 fail-closed）
func (v *Validator) ValidateAuthSecrets(cfg *Config) error {
    if !v.isProduction {
        return nil // 非生产环境 fail-open
    }
    
    required := map[string]string{
        "LLM_GATEWAY_SECRET_KEY": cfg.SecretKey,
        "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY": cfg.CredentialEncryptionKey,
        "CURSOR_HMAC_SECRET": cfg.CursorHMACSecret,
    }
    
    for key, value := range required {
        if strings.TrimSpace(value) == "" {
            return fmt.Errorf("missing required secret: %s", key)
        }
    }
    return nil
}

// ValidateSecretKeyDistinct 校验 SK != CEK（防 09-28 §7.1 全网 503）
func (v *Validator) ValidateSecretKeyDistinct(cfg *Config) error {
    if cfg.SecretKey != "" && cfg.SecretKey == cfg.CredentialEncryptionKey {
        return fmt.Errorf("LLM_GATEWAY_SECRET_KEY and CREDENTIAL_ENCRYPTION_KEY must be distinct")
    }
    return nil
}
```

**单测**：
```go
// validator_test.go
func TestValidator_ValidateAuthSecrets_Production(t *testing.T) {
    v := NewValidator(true) // 生产模式
    
    // 缺失密钥应报错
    cfg := &Config{
        SecretKey: "sk123",
        CredentialEncryptionKey: "", // 缺失
    }
    err := v.ValidateAuthSecrets(cfg)
    assert.Error(t, err)
    assert.Contains(t, err.Error(), "CREDENTIAL_ENCRYPTION_KEY")
    
    // 完整密钥应通过
    cfg.CredentialEncryptionKey = "cek456"
    cfg.CursorHMACSecret = "hmac789"
    err = v.ValidateAuthSecrets(cfg)
    assert.NoError(t, err)
}

func TestValidator_ValidateSecretKeyDistinct(t *testing.T) {
    v := NewValidator(false)
    
    // SK == CEK 应报错
    cfg := &Config{
        SecretKey: "same-key",
        CredentialEncryptionKey: "same-key",
    }
    err := v.ValidateSecretKeyDistinct(cfg)
    assert.Error(t, err)
    
    // SK != CEK 应通过
    cfg.CredentialEncryptionKey = "different-key"
    err = v.ValidateSecretKeyDistinct(cfg)
    assert.NoError(t, err)
}
```

#### Step 3: 提取 YAML 叠加逻辑

**源文件**：`main_config.go:214-277` (applyConfigOverlay)

**目标**：`internal/config/overlay.go`

```go
package config

type Overlay struct {
    validator *Validator
}

func NewOverlay(validator *Validator) *Overlay {
    return &Overlay{validator: validator}
}

// Apply 叠加 YAML 配置文件到已加载的 Config
func (o *Overlay) Apply(cfg *Config, yamlPath string) error {
    if yamlPath == "" {
        // 尝试默认位置
        if _, err := os.Stat("./config.yml"); err == nil {
            yamlPath = "./config.yml"
        } else {
            return nil // 无 YAML 文件，使用纯环境变量配置
        }
    }
    
    if err := cfg.LoadFile(yamlPath); err != nil {
        return fmt.Errorf("load YAML file %s: %w", yamlPath, err)
    }
    
    // 重新应用存活不变式（YAML 可能覆盖了环境变量）
    cfg.NormalizeRequestSurvival()
    
    // 互斥性检查
    if cfg.RequestSurvivalEnabled && cfg.StreamRetryEnabled {
        slog.Warn("request_survival and stream_retry both enabled; disabling stream_retry")
        cfg.StreamRetryEnabled = false
    }
    
    // 运行时角色校验
    if err := o.validator.ValidateRuntimeRole(cfg.RuntimeRole); err != nil {
        return err
    }
    
    return nil
}
```

**单测**：
```go
// overlay_test.go
func TestOverlay_Apply_MutualExclusion(t *testing.T) {
    validator := NewValidator(false)
    overlay := NewOverlay(validator)
    
    cfg := &Config{
        RequestSurvivalEnabled: true,
        StreamRetryEnabled: true, // 冲突
    }
    
    err := overlay.Apply(cfg, "")
    require.NoError(t, err)
    
    // stream_retry 应被自动禁用
    assert.True(t, cfg.RequestSurvivalEnabled)
    assert.False(t, cfg.StreamRetryEnabled)
}
```

#### Step 4: 重构 main_config.go

**目标**：使用新的 internal/config 包，简化 main_config.go

```go
// main_config.go (重构后)
package main

import (
    "github.com/kaixuan/llm-gateway-go/internal/config"
)

func loadGatewayConfig() (...) {
    // 1. 加载基础配置
    loader := config.NewLoader(config.OsEnvReader{})
    cfg, err := loader.Load()
    if err != nil {
        panic(fmt.Sprintf("config load failed: %v", err))
    }
    
    // 2. 初始化日志
    persistentLogger := initGatewayLogging(cfg)
    defer recoverPanic(persistentLogger)
    
    // 3. 叠加 YAML 配置
    validator := config.NewValidator(cfg.IsProduction())
    overlay := config.NewOverlay(validator)
    configFile := os.Getenv("LLM_GATEWAY_CONFIG_FILE")
    if err := overlay.Apply(cfg, configFile); err != nil {
        panic(fmt.Sprintf("config overlay failed: %v", err))
    }
    
    // 4. 认证密钥校验（生产 fail-closed）
    if err := validator.ValidateAuthSecrets(cfg); err != nil {
        panic(fmt.Sprintf("auth fail-closed: %v", err))
    }
    if err := validator.ValidateSecretKeyDistinct(cfg); err != nil {
        panic(fmt.Sprintf("auth fail-closed: %v", err))
    }
    
    // 5. 存储模式初始化
    storageRt, cfgStore := initStorageAndConfigStore(cfg, configFile)
    
    return cfg, sessionTTL, configFile, storageRt, persistentLogger, cfgStore, persistentLogDir
}
```

---

## 五、依赖关系图

```
main()
  ├─ config.Load()                       [config/config.go:583]
  │   └─ os.Getenv() × 50+ 次
  │
  ├─ main_config.loadGatewayConfig()     [cmd/gateway/main_config.go:46]
  │   ├─ loadBaseConfig()
  │   │   └─ config.Load()
  │   ├─ initGatewayLogging()
  │   ├─ applyConfigOverlay()
  │   │   ├─ cfg.LoadFile()
  │   │   ├─ cfg.NormalizeRequestSurvival()
  │   │   ├─ cfg.ValidateRuntimeRole()
  │   │   └─ cfg.ValidateAuthSecrets()
  │   └─ initStorageAndConfigStore()
  │       ├─ loadStorageConfig()
  │       └─ initStorageMode()
  │
  └─ 全局变量初始化
      ├─ gAuditBus (line 185)
      ├─ gLarkCh (line 186)
      ├─ gApprovalMgr (line 187)
      ├─ gRestrictedMode (line 190)
      ├─ gOmniFreeTracker (line 195)
      ├─ piErrorCollectorGlobal (line 240)
      ├─ piErrorAnalyzerGlobal (line 241)
      ├─ piSQLDBGlobal (line 242)
      ├─ analysisFallbackKeyProviderShared (line 247)
      └─ piDetectionChainWired (line 255)
```

---

## 六、风险与注意事项

### 6.1 配置加载顺序依赖

**风险**：规范层（logging.InstallEarly）必须在配置加载之前装载

**证据**：`main.go:301-315` 注释
```go
// rule 71：规范层必须装在**任何日志产生之前**。
// 配置加载过程本身就会打日志——下一步的 loadHardBlockPolicy() 就打
// "hard block allowlist loaded"。若等 logging.Init（在 config.Load() 之后）
// 才装规范层，那几行会是旧格式（纯文本、缺 service/version/env/instance_id）
```

**缓解**：保持现有顺序，在重构中不改变执行顺序

### 6.2 全局变量的 Late-Binding 模式

**风险**：全局变量跨嵌套作用域依赖，局部变量无法实现

**示例**：`gOmniFreeTracker` (main.go:191-195)
```go
// gOmniFreeTracker 在 OMNIFREE_ENABLED=true 的装配分支里写入，在 SSE hub
// 装配阶段（不同的嵌套作用域）读取以注入 QuotaEventSink。两个分支处在
// main() 的不同 if 嵌套中，无法用局部变量跨越，故沿用本文件既有的
// 包级 late-binding 模式（与 gAuditBus 等一致）。
```

**建议**：引入依赖注入容器（如 `wire` 或 `fx`），替代全局变量

### 6.3 配置热加载兼容性

**现状**：支持通过 `POST /admin/config/reload` 热加载 YAML 配置

**证据**：`main.go:11` 注释
```go
// Hot-reload: POST /admin/config/reload to reload YAML config at runtime.
// Only YAML-sourced values are reloaded; env vars keep their process-level values.
```

**要求**：重构后必须保持热加载能力

### 6.4 环境变量命名冲突

**现状**：多个备选环境变量映射到同一字段

**示例**：
- `DatabaseURL`: `LLM_GATEWAY_DATABASE_URL` 或 `DATABASE_URL`
- `SecretKey`: `LLM_GATEWAY_SECRET_KEY` 或 `SECRET_KEY`
- `DeployEnv`: `LLM_GATEWAY_ENV` 或 `GO_ENV` 或 `APP_ENV`

**风险**：优先级规则不明确时可能误读配置

**缓解**：在文档中明确标注优先级（已在 §2.1 表格中体现）

---

## 七、验证清单

- [ ] 所有环境变量映射到 Config 字段（50+ 个）
- [ ] 默认值与代码一致
- [ ] 配置加载顺序正确（环境变量 → YAML 叠加）
- [ ] 生产环境认证 fail-closed 逻辑完整
- [ ] 全局变量初始化位置明确
- [ ] 重构后单测覆盖率 ≥ 80%
- [ ] 热加载功能保持不变
- [ ] 日志规范层装载顺序不变

---

## 八、下一步

1. **优先级 P0**：编写 `internal/config` 包单测（loader + validator + overlay）
2. **优先级 P1**：重构 `main_config.go` 使用新包
3. **优先级 P2**：引入依赖注入容器替代全局变量
4. **优先级 P3**：生成配置文档（供运维参考）

---

**文档版本**：v1.0  
**生成时间**：2026-12-07  
**审查人**：待指定  
**关联文档**：
- `docs/refactor-plans/main-go-split.md` (P1 main.go split refactor)
- `docs/修订0811/18` (Request survival 设计)
- `config/config.go` (配置结构定义)
- `cmd/gateway/main_config.go` (配置加载实现)
