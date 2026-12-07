# serveWithExecutor() 重构方案：7-Stage Pipeline

**生成时间**: 2026-12-07  
**目标函数**: `domains/streaming/handler.go::serveWithExecutor()`  
**现状**: 4,517 行，圈复杂度 1,191  
**目标**: 拆分为 7 个独立 Pipeline Stage，每个 Stage 复杂度 < 120  
**风险等级**: 🔴 高（涉及核心流式响应逻辑）

---

## 1. Executive Summary

### 1.1 拆分动机

`serveWithExecutor()` 是 llm-gateway-go 的**核心请求处理函数**，承载了从 API Key 认证到流式响应的完整生命周期。当前存在以下问题：

| 问题 | 现象 | 影响 |
|------|------|------|
| **单体巨石** | 4,517 行单函数 | 新人理解成本 2 周+，修改风险极高 |
| **复杂度爆炸** | 圈复杂度 1,191 | 分支覆盖几乎不可能（16 个步骤，每步多分支） |
| **职责耦合** | 16 个步骤耦合在一起 | 认证失败要改 4517 行文件，流式响应 bug 也要改同一文件 |
| **测试困难** | 无法单独测试各步骤 | 单测需要 mock 全部 16 步的前置条件 |
| **流式逻辑混杂** | SSE 解析与业务逻辑混在一起 | 流式响应 bug 定位困难（1500+ 行 for-loop） |

### 1.2 预期收益

| 指标 | 重构前 | 重构后 | 提升幅度 |
|------|-------|-------|---------|
| **主函数行数** | 4,517 行 | < 300 行（Pipeline 编排） | -93% |
| **圈复杂度** | 1,191 | 每个 Stage < 120 | -90% |
| **单测覆盖率** | 30%（估算） | 85%+ | +183% |
| **新人上手时间** | 2 周+ | 3 天（Pipeline 结构清晰） | -77% |
| **Bug 定位时间** | 1-2 天（找 bug 位置） | < 2 小时（Stage 隔离） | -90% |
| **新增 Stage 成本** | 修改 4517 行文件 | 新建 1 个 Stage 文件 | 风险降低 10x |

### 1.3 风险等级

**🔴 高风险** — 因为涉及以下核心逻辑：
- 流式响应（SSE 解析、分块传输）
- API Key 认证（影响所有请求）
- Provider 路由（影响多 Provider 场景）

**缓解措施**：
- **灰度发布**：1% → 10% → 50% → 100%，分 4 周逐步放量
- **双轨运行**：旧路径保留 4 周作为应急回退
- **实时监控**：Prometheus + Grafana 监控关键指标（TTFB、错误率、流式中断率）
- **自动回滚**：错误率 > 1% 自动切回旧路径

### 1.4 工作量估算

| 阶段 | 时间 | 人力 | 关键里程碑 |
|------|------|------|-----------|
| **Phase 1: 接口定义 + Pipeline 框架** | 1 周 | 1 人 | Pipeline 执行器可运行 |
| **Phase 2: 逐 Stage 迁移** | 2 周 | 1-2 人 | 7 个 Stage 全部实现 |
| **Phase 3: 流式响应灰度** | 4 周 | 1 人 | 100% 流量切换完成 |
| **Phase 4: 清理** | 3 天 | 1 人 | 旧代码删除，文档更新 |
| **总计** | **8 周** | **1-2 人** | 新 Pipeline 全量上线 |

---

## 2. 七个 Pipeline Stage 设计

### 总览：Pipeline 执行流程

```
┌──────────────────────────────────────────────────────────────┐
│                     HTTP Request 进入                         │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 1: Admission Control（准入控制）                        │
│ - 流量控制（Rate Limiting）                                   │
│ - 熔断（Circuit Breaker）                                     │
│ - 限流（Throttling）                                          │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 2: Authentication & Authorization（认证与授权）         │
│ - API Key 验证                                                │
│ - Budget 检查（Prompt Budget、MaaS Credits）                  │
│ - Tenant Budget 检查                                          │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 3: Request Parsing（请求解析）                          │
│ - Body 读取                                                   │
│ - Attachment 提取                                             │
│ - JSON 解析                                                   │
│ - 格式检测与修复（2026-07-26 Format Detector）                │
│ - 字段校验（model、stream、tools）                            │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 4: Provider Routing（Provider 路由）                    │
│ - Provider 候选列表生成（OpenAI、Claude、本地模型）           │
│ - 凭据轮换（Credential Rotation）                             │
│ - Fallback 策略（主 Provider 失败时的备选）                   │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 5: Execution（上游执行）                                │
│ - 上游请求构建（buildUpstreamRequest）                        │
│ - HTTP Client 调用                                            │
│ - Retry 策略（3 次重试，指数退避）                            │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 6: Streaming（流式响应）                                │
│ - SSE 流式解析（data: {...}\n\n）                            │
│ - 分块传输（Chunked Transfer）                                │
│ - 响应压缩（Gzip、Brotli）                                    │
│ - 流式中断处理（客户端断连、超时）                             │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│ Stage 7: Audit & Logging（审计与日志）                        │
│ - 请求日志记录（logCtx.EmitSuccess / EmitFailure）           │
│ - 计费记录（Token 计数、成本计算）                            │
│ - Trace 记录（OpenTelemetry）                                 │
│ - Metrics 上报（Prometheus）                                  │
└──────────────────────────────────────────────────────────────┘
                              ↓
┌──────────────────────────────────────────────────────────────┐
│                     HTTP Response 返回                        │
└──────────────────────────────────────────────────────────────┘
```

---

### Stage 1: Admission Control（准入控制）

**职责**：在请求进入核心处理逻辑之前，进行流量控制和熔断保护。

**预估代码量**：~200 行

**输入**：HTTP Request

**输出**：AdmissionResult（包含限流决策、熔断状态）

#### 接口设计

```go
// pkg/pipeline/admission/stage.go
package admission

import (
    "context"
    "net/http"
)

// AdmissionStage 准入控制阶段
type AdmissionStage struct {
    rateLimiter    RateLimiter
    circuitBreaker CircuitBreaker
    throttler      Throttler
}

// AdmissionResult 准入结果
type AdmissionResult struct {
    Allowed       bool
    RequestID     string
    ClientIP      string
    UserAgent     string
    RateLimitHit  bool
    CircuitOpen   bool
    ThrottleDelay time.Duration
}

// Process 执行准入控制
func (s *AdmissionStage) Process(ctx context.Context, r *http.Request) (*AdmissionResult, error) {
    result := &AdmissionResult{
        RequestID: extractRequestID(r),
        ClientIP:  extractClientIP(r),
        UserAgent: r.UserAgent(),
    }
    
    // 1. 检查熔断器状态
    if s.circuitBreaker.IsOpen(ctx) {
        result.CircuitOpen = true
        result.Allowed = false
        return result, ErrCircuitOpen
    }
    
    // 2. 检查速率限制（按 IP + API Key）
    if !s.rateLimiter.Allow(ctx, result.ClientIP) {
        result.RateLimitHit = true
        result.Allowed = false
        return result, ErrRateLimitExceeded
    }
    
    // 3. 检查全局流控（Throttling）
    delay, ok := s.throttler.CheckThrottle(ctx)
    if !ok {
        result.ThrottleDelay = delay
        result.Allowed = false
        return result, ErrThrottled
    }
    
    result.Allowed = true
    return result, nil
}

// RateLimiter 接口（可替换实现：Redis、内存）
type RateLimiter interface {
    Allow(ctx context.Context, key string) bool
}

// CircuitBreaker 接口
type CircuitBreaker interface {
    IsOpen(ctx context.Context) bool
    RecordSuccess(ctx context.Context)
    RecordFailure(ctx context.Context)
}

// Throttler 接口
type Throttler interface {
    CheckThrottle(ctx context.Context) (delay time.Duration, ok bool)
}
```

**关键决策**：
- **限流维度**：按 `ClientIP + APIKey` 双维度限流（防止单 Key 滥用）
- **熔断策略**：连续 10 次失败 → 熔断 30 秒（可配置）
- **流控策略**：全局并发 > 1000 QPS 时触发（可配置）

---

### Stage 2: Authentication & Authorization（认证与授权）

**职责**：验证 API Key，检查用户 Budget（Prompt Budget、MaaS Credits、Tenant Budget）。

**预估代码量**：~250 行

**输入**：AdmissionResult + HTTP Request

**输出**：AuthResult（包含用户身份、剩余 Budget）

#### 接口设计

```go
// pkg/pipeline/auth/stage.go
package auth

import (
    "context"
    "net/http"
)

// AuthStage 认证与授权阶段
type AuthStage struct {
    keyVerifier    KeyVerifier
    budgetChecker  BudgetChecker
}

// AuthResult 认证结果
type AuthResult struct {
    Authenticated      bool
    UserID             int
    TenantID           int
    APIKey             string
    PromptBudget       *BudgetInfo
    MaaSCredits        *BudgetInfo
    TenantBudget       *BudgetInfo
    PermittedModels    []string  // 用户允许使用的模型列表
}

// BudgetInfo Budget 信息
type BudgetInfo struct {
    Remaining int64   // 剩余额度
    Total     int64   // 总额度
    Unit      string  // 单位（tokens、credits、requests）
}

// Process 执行认证与授权
func (s *AuthStage) Process(ctx context.Context, r *http.Request, admissionResult *admission.AdmissionResult) (*AuthResult, error) {
    // 1. 提取 Bearer Token
    bearerToken, err := extractBearerToken(r)
    if err != nil {
        return nil, ErrMissingAPIKey
    }
    
    // 2. 验证 API Key
    keyInfo, err := s.keyVerifier.Verify(ctx, bearerToken)
    if err != nil {
        return nil, ErrInvalidAPIKey
    }
    
    result := &AuthResult{
        Authenticated:   true,
        UserID:          keyInfo.UserID,
        TenantID:        keyInfo.TenantID,
        APIKey:          bearerToken,
        PermittedModels: keyInfo.PermittedModels,
    }
    
    // 3. 检查 Prompt Budget
    promptBudget, err := s.budgetChecker.CheckPromptBudget(ctx, keyInfo.UserID)
    if err != nil {
        return nil, err
    }
    if promptBudget.Remaining <= 0 {
        return nil, ErrPromptBudgetExceeded
    }
    result.PromptBudget = promptBudget
    
    // 4. 检查 MaaS Credits（如果启用）
    if keyInfo.MaaSEnabled {
        maasCredits, err := s.budgetChecker.CheckMaaSCredits(ctx, keyInfo.UserID)
        if err != nil {
            return nil, err
        }
        if maasCredits.Remaining <= 0 {
            return nil, ErrMaaSCreditsExceeded
        }
        result.MaaSCredits = maasCredits
    }
    
    // 5. 检查 Tenant Budget（多租户场景）
    if keyInfo.TenantID > 0 {
        tenantBudget, err := s.budgetChecker.CheckTenantBudget(ctx, keyInfo.TenantID)
        if err != nil {
            return nil, err
        }
        if tenantBudget.Remaining <= 0 {
            return nil, ErrTenantBudgetExceeded
        }
        result.TenantBudget = tenantBudget
    }
    
    return result, nil
}

// KeyVerifier 接口
type KeyVerifier interface {
    Verify(ctx context.Context, apiKey string) (*KeyInfo, error)
}

// KeyInfo API Key 信息
type KeyInfo struct {
    UserID          int
    TenantID        int
    PermittedModels []string
    MaaSEnabled     bool
}

// BudgetChecker 接口
type BudgetChecker interface {
    CheckPromptBudget(ctx context.Context, userID int) (*BudgetInfo, error)
    CheckMaaSCredits(ctx context.Context, userID int) (*BudgetInfo, error)
    CheckTenantBudget(ctx context.Context, tenantID int) (*BudgetInfo, error)
}
```

**关键决策**：
- **多层 Budget 检查**：Prompt Budget → MaaS Credits → Tenant Budget（三层门禁）
- **Cache 策略**：API Key 验证结果缓存 5 分钟（Redis）
- **降级模式**：DB 不可用时，使用 Static Key Passthrough（已实现，见 layer-2-backend-scan.md §7.2）

---

### Stage 3: Request Parsing（请求解析）

**职责**：读取请求 Body，提取 Attachment，解析 JSON，检测并修复格式错误，校验字段。

**预估代码量**：~300 行

**输入**：AuthResult + HTTP Request

**输出**：ParseResult（包含解析后的请求体）

#### 接口设计

```go
// pkg/pipeline/parsing/stage.go
package parsing

import (
    "context"
    "encoding/json"
    "io"
    "net/http"
)

// ParsingStage 请求解析阶段
type ParsingStage struct {
    attachmentExtractor AttachmentExtractor
    formatDetector      FormatDetector
    formatFixer         FormatFixer
    validator           RequestValidator
}

// ParseResult 解析结果
type ParseResult struct {
    RawBody      []byte
    RequestBody  *OpenAIRequest  // 解析后的请求体
    Attachments  []Attachment
    FormatIssues []FormatIssue   // 检测到的格式问题
    Fixed        bool            // 是否进行了格式修复
}

// OpenAIRequest OpenAI 协议请求体（简化版）
type OpenAIRequest struct {
    Model       string         `json:"model"`
    Messages    []Message      `json:"messages"`
    Stream      *bool          `json:"stream"`
    Tools       []Tool         `json:"tools,omitempty"`
    Temperature *float64       `json:"temperature,omitempty"`
    MaxTokens   *int           `json:"max_tokens,omitempty"`
}

// Attachment 附件（图片、文件）
type Attachment struct {
    Type     string  // "image" | "file"
    Data     []byte
    MimeType string
    URL      string
}

// FormatIssue 格式问题
type FormatIssue struct {
    Field       string
    Issue       string  // "missing_quotes" | "trailing_comma" | "invalid_escape"
    Severity    string  // "error" | "warning"
    Fixed       bool
}

// Process 执行请求解析
func (s *ParsingStage) Process(ctx context.Context, r *http.Request, authResult *auth.AuthResult) (*ParseResult, error) {
    result := &ParseResult{}
    
    // 1. 读取 Body
    bodyBytes, err := io.ReadAll(r.Body)
    if err != nil {
        return nil, ErrBodyReadFailed
    }
    result.RawBody = bodyBytes
    
    // 2. 提取 Attachment（如果存在）
    attachments, err := s.attachmentExtractor.Extract(ctx, bodyBytes)
    if err != nil {
        return nil, err
    }
    result.Attachments = attachments
    
    // 3. JSON 解析（第一次尝试）
    var reqBody OpenAIRequest
    if err := json.Unmarshal(bodyBytes, &reqBody); err == nil {
        result.RequestBody = &reqBody
        return result, nil  // 解析成功，直接返回
    }
    
    // 4. 格式检测（如果解析失败）
    issues := s.formatDetector.Detect(ctx, bodyBytes)
    result.FormatIssues = issues
    
    // 5. 格式修复（如果检测到问题）
    if len(issues) > 0 {
        fixedBytes, err := s.formatFixer.Fix(ctx, bodyBytes, issues)
        if err != nil {
            return nil, ErrFormatFixFailed
        }
        
        // 6. 重新解析
        if err := json.Unmarshal(fixedBytes, &reqBody); err != nil {
            return nil, ErrJSONParseFailed
        }
        result.RequestBody = &reqBody
        result.Fixed = true
    } else {
        return nil, ErrJSONParseFailed
    }
    
    // 7. 字段校验
    if err := s.validator.Validate(ctx, &reqBody, authResult); err != nil {
        return nil, err
    }
    
    return result, nil
}

// AttachmentExtractor 接口
type AttachmentExtractor interface {
    Extract(ctx context.Context, body []byte) ([]Attachment, error)
}

// FormatDetector 接口（2026-07-26 格式检测）
type FormatDetector interface {
    Detect(ctx context.Context, body []byte) []FormatIssue
}

// FormatFixer 接口
type FormatFixer interface {
    Fix(ctx context.Context, body []byte, issues []FormatIssue) ([]byte, error)
}

// RequestValidator 接口
type RequestValidator interface {
    Validate(ctx context.Context, req *OpenAIRequest, authResult *auth.AuthResult) error
}
```

**关键决策**：
- **两阶段解析**：先尝试直接解析 JSON，失败后再进行格式检测与修复（避免不必要的修复开销）
- **格式缓存**：常见格式问题的修复结果缓存（Bloom Filter + LRU Cache）
- **Attachment 提取**：支持 `data:` URI 和 URL 两种形式

---

### Stage 4: Provider Routing（Provider 路由）

**职责**：根据用户请求的 model，选择合适的 Provider（OpenAI、Claude、本地模型），并进行凭据轮换。

**预估代码量**：~400 行

**输入**：ParseResult + AuthResult

**输出**：RoutingResult（包含 Provider 候选列表、选中的凭据）

#### 接口设计

```go
// pkg/pipeline/routing/stage.go
package routing

import (
    "context"
)

// RoutingStage Provider 路由阶段
type RoutingStage struct {
    providerResolver  ProviderResolver
    credentialRotator CredentialRotator
    fallbackPolicy    FallbackPolicy
}

// RoutingResult 路由结果
type RoutingResult struct {
    PrimaryProvider   *ProviderCandidate
    FallbackProviders []*ProviderCandidate
    Credential        *Credential
    RotationApplied   bool
}

// ProviderCandidate Provider 候选
type ProviderCandidate struct {
    ProviderID   int
    ProviderName string  // "openai" | "anthropic" | "local"
    Endpoint     string
    Model        string  // 映射后的模型名（如 gpt-4 → gpt-4-0613）
    Priority     int     // 优先级（越小越高）
}

// Credential 凭据
type Credential struct {
    ID           int
    ProviderID   int
    APIKey       string
    Endpoint     string
    Weight       int     // 权重（用于负载均衡）
    LastUsedAt   time.Time
}

// Process 执行 Provider 路由
func (s *RoutingStage) Process(ctx context.Context, parseResult *parsing.ParseResult, authResult *auth.AuthResult) (*RoutingResult, error) {
    model := parseResult.RequestBody.Model
    
    // 1. 获取 Provider 候选列表
    candidates, err := s.providerResolver.GetCandidates(ctx, model, authResult.UserID)
    if err != nil {
        return nil, err
    }
    if len(candidates) == 0 {
        return nil, ErrNoProviderAvailable
    }
    
    result := &RoutingResult{
        PrimaryProvider:   candidates[0],  // 第一个候选为主 Provider
        FallbackProviders: candidates[1:], // 其余为备选
    }
    
    // 2. 凭据轮换（Credential Rotation）
    credential, rotated, err := s.credentialRotator.Rotate(ctx, result.PrimaryProvider.ProviderID)
    if err != nil {
        return nil, err
    }
    result.Credential = credential
    result.RotationApplied = rotated
    
    // 3. 应用 Fallback 策略（如果主 Provider 不可用）
    if !result.PrimaryProvider.Available() {
        fallback, err := s.fallbackPolicy.SelectFallback(ctx, result.FallbackProviders)
        if err != nil {
            return nil, err
        }
        result.PrimaryProvider = fallback
    }
    
    return result, nil
}

// ProviderResolver 接口
type ProviderResolver interface {
    GetCandidates(ctx context.Context, model string, userID int) ([]*ProviderCandidate, error)
}

// CredentialRotator 接口
type CredentialRotator interface {
    Rotate(ctx context.Context, providerID int) (*Credential, bool, error)
}

// FallbackPolicy 接口
type FallbackPolicy interface {
    SelectFallback(ctx context.Context, candidates []*ProviderCandidate) (*ProviderCandidate, error)
}
```

**关键决策**：
- **多 Provider 候选**：主 Provider + N 个备选（Fallback Chain）
- **凭据轮换策略**：按权重随机选择（Weight-Based Random）
- **Fallback 策略**：主 Provider 失败后，自动切换到备选（3 次重试后切换）

---

### Stage 5: Execution（上游执行）

**职责**：构建上游请求，调用 Provider API，处理重试逻辑。

**预估代码量**：~600 行

**输入**：RoutingResult + ParseResult

**输出**：ExecutionResult（包含上游响应、重试次数）

#### 接口设计

```go
// pkg/pipeline/execution/stage.go
package execution

import (
    "context"
    "net/http"
)

// ExecutionStage 上游执行阶段
type ExecutionStage struct {
    httpClient   *http.Client
    retryPolicy  RetryPolicy
    requestBuilder RequestBuilder
}

// ExecutionResult 执行结果
type ExecutionResult struct {
    Response        *http.Response
    BodyReader      io.ReadCloser
    Retries         int
    Provider        *routing.ProviderCandidate
    Credential      *routing.Credential
    RequestDuration time.Duration
}

// Process 执行上游请求
func (s *ExecutionStage) Process(ctx context.Context, routingResult *routing.RoutingResult, parseResult *parsing.ParseResult) (*ExecutionResult, error) {
    result := &ExecutionResult{
        Provider:   routingResult.PrimaryProvider,
        Credential: routingResult.Credential,
    }
    
    // 1. 构建上游请求
    upstreamReq, err := s.requestBuilder.Build(ctx, routingResult, parseResult)
    if err != nil {
        return nil, err
    }
    
    // 2. 执行请求（带重试）
    startTime := time.Now()
    var resp *http.Response
    err = s.retryPolicy.Do(ctx, func() error {
        result.Retries++
        resp, err = s.httpClient.Do(upstreamReq)
        return err
    })
    result.RequestDuration = time.Since(startTime)
    
    if err != nil {
        return nil, err
    }
    
    result.Response = resp
    result.BodyReader = resp.Body
    
    return result, nil
}

// RequestBuilder 接口
type RequestBuilder interface {
    Build(ctx context.Context, routingResult *routing.RoutingResult, parseResult *parsing.ParseResult) (*http.Request, error)
}

// RetryPolicy 接口
type RetryPolicy interface {
    Do(ctx context.Context, fn func() error) error
}
```

**关键决策**：
- **重试策略**：3 次重试，指数退避（1s、2s、4s）
- **超时设置**：单次请求超时 30s，总超时 90s
- **可重试错误**：5xx、429、网络超时

---

### Stage 6: Streaming（流式响应）

**职责**：解析 SSE 流式响应，分块传输给客户端，处理压缩和流式中断。

**预估代码量**：~500 行

**输入**：ExecutionResult + http.ResponseWriter

**输出**：StreamingResult（包含传输字节数、流式中断信息）

#### 接口设计

```go
// pkg/pipeline/streaming/stage.go
package streaming

import (
    "context"
    "io"
    "net/http"
)

// StreamingStage 流式响应阶段
type StreamingStage struct {
    sseParser   SSEParser
    compressor  Compressor
    chunkWriter ChunkWriter
}

// StreamingResult 流式传输结果
type StreamingResult struct {
    BytesWritten   int64
    ChunksWritten  int
    Interrupted    bool
    InterruptError error
}

// Process 执行流式传输
func (s *StreamingStage) Process(ctx context.Context, w http.ResponseWriter, execResult *execution.ExecutionResult) (*StreamingResult, error) {
    result := &StreamingResult{}
    
    // 1. 设置 SSE 响应头
    w.Header().Set("Content-Type", "text/event-stream")
    w.Header().Set("Cache-Control", "no-cache")
    w.Header().Set("Connection", "keep-alive")
    
    // 2. 创建压缩器（如果客户端支持）
    writer, err := s.compressor.Wrap(w)
    if err != nil {
        return nil, err
    }
    defer writer.Close()
    
    // 3. 流式解析 + 转发
    reader := execResult.BodyReader
    for {
        select {
        case <-ctx.Done():
            result.Interrupted = true
            result.InterruptError = ctx.Err()
            return result, nil
        default:
        }
        
        // 解析 SSE 事件
        event, err := s.sseParser.Parse(reader)
        if err == io.EOF {
            break  // 流结束
        }
        if err != nil {
            result.Interrupted = true
            result.InterruptError = err
            return result, err
        }
        
        // 写入客户端
        n, err := s.chunkWriter.Write(ctx, writer, event)
        if err != nil {
            result.Interrupted = true
            result.InterruptError = err
            return result, err
        }
        
        result.BytesWritten += int64(n)
        result.ChunksWritten++
    }
    
    return result, nil
}

// SSEParser 接口
type SSEParser interface {
    Parse(r io.Reader) (*SSEEvent, error)
}

// SSEEvent SSE 事件
type SSEEvent struct {
    Data  []byte
    Event string
    ID    string
}

// Compressor 接口
type Compressor interface {
    Wrap(w io.Writer) (io.WriteCloser, error)
}

// ChunkWriter 接口
type ChunkWriter interface {
    Write(ctx context.Context, w io.Writer, event *SSEEvent) (int, error)
}
```

**关键决策**：
- **分块大小**：每 1KB 刷新一次（平衡延迟与吞吐）
- **压缩策略**：Gzip（优先）、Brotli（备选）
- **流式中断处理**：客户端断连时立即停止传输，记录中断原因

---

### Stage 7: Audit & Logging（审计与日志）

**职责**：记录请求日志、计费、Trace、Metrics。

**预估代码量**：~200 行

**输入**：所有前置 Stage 的结果

**输出**：AuditResult（记录成功/失败）

#### 接口设计

```go
// pkg/pipeline/audit/stage.go
package audit

import (
    "context"
)

// AuditStage 审计与日志阶段
type AuditStage struct {
    logContext    LogContext
    billingWriter BillingWriter
    traceRecorder TraceRecorder
    metricsEmitter MetricsEmitter
}

// AuditResult 审计结果
type AuditResult struct {
    Logged  bool
    Billed  bool
    Traced  bool
}

// Process 执行审计与日志
func (s *AuditStage) Process(ctx context.Context, execResult *execution.ExecutionResult, streamResult *streaming.StreamingResult) (*AuditResult, error) {
    result := &AuditResult{}
    
    // 1. 记录请求日志
    if err := s.logContext.EmitSuccess(ctx, execResult, streamResult); err == nil {
        result.Logged = true
    }
    
    // 2. 计费记录
    if err := s.billingWriter.Write(ctx, execResult, streamResult); err == nil {
        result.Billed = true
    }
    
    // 3. Trace 记录
    if err := s.traceRecorder.Record(ctx, execResult); err == nil {
        result.Traced = true
    }
    
    // 4. Metrics 上报
    s.metricsEmitter.Emit(ctx, execResult, streamResult)
    
    return result, nil
}

// LogContext 接口
type LogContext interface {
    EmitSuccess(ctx context.Context, execResult *execution.ExecutionResult, streamResult *streaming.StreamingResult) error
    EmitFailure(ctx context.Context, err error) error
}

// BillingWriter 接口
type BillingWriter interface {
    Write(ctx context.Context, execResult *execution.ExecutionResult, streamResult *streaming.StreamingResult) error
}

// TraceRecorder 接口
type TraceRecorder interface {
    Record(ctx context.Context, execResult *execution.ExecutionResult) error
}

// MetricsEmitter 接口
type MetricsEmitter interface {
    Emit(ctx context.Context, execResult *execution.ExecutionResult, streamResult *streaming.StreamingResult)
}
```

**关键决策**：
- **异步记录**：日志、计费、Trace 异步写入（不阻塞响应）
- **失败重试**：记录失败时重试 3 次，最终失败则写入 RingBuffer
- **Metrics 实时**：Prometheus Metrics 实时上报（不重试）

---

## 3. 迁移路径（4 个 Phase）

### Phase 1：接口定义 + Pipeline 框架（1 周）

#### 目标
- 定义 7 个 Stage 接口
- 实现 Pipeline 执行器（串联 Stage）
- 编写单元测试骨架

#### 任务清单
1. 创建 `pkg/pipeline/` 目录结构
2. 定义 7 个 Stage 接口（见 §2）
3. 实现 Pipeline 执行器：

```go
// pkg/pipeline/executor.go
type PipelineExecutor struct {
    admission  *admission.AdmissionStage
    auth       *auth.AuthStage
    parsing    *parsing.ParsingStage
    routing    *routing.RoutingStage
    execution  *execution.ExecutionStage
    streaming  *streaming.StreamingStage
    audit      *audit.AuditStage
}

func (e *PipelineExecutor) Execute(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
    // Stage 1: Admission
    admissionResult, err := e.admission.Process(ctx, r)
    if err != nil {
        return err
    }
    
    // Stage 2: Auth
    authResult, err := e.auth.Process(ctx, r, admissionResult)
    if err != nil {
        return err
    }
    
    // Stage 3: Parsing
    parseResult, err := e.parsing.Process(ctx, r, authResult)
    if err != nil {
        return err
    }
    
    // Stage 4: Routing
    routingResult, err := e.routing.Process(ctx, parseResult, authResult)
    if err != nil {
        return err
    }
    
    // Stage 5: Execution
    execResult, err := e.execution.Process(ctx, routingResult, parseResult)
    if err != nil {
        return err
    }
    
    // Stage 6: Streaming
    streamResult, err := e.streaming.Process(ctx, w, execResult)
    if err != nil {
        return err
    }
    
    // Stage 7: Audit
    _, err = e.audit.Process(ctx, execResult, streamResult)
    return err
}
```

4. 编写单元测试骨架（Mock 各 Stage）

#### 验收标准
- [ ] 7 个 Stage 接口定义完成
- [ ] Pipeline 执行器可编译
- [ ] 单元测试骨架可运行（Mock 实现）

---

### Phase 2：逐 Stage 迁移（2 周）

#### 目标
- **先迁移非流式 Stage**（1-4, 7）
- **最后迁移 Stage 5-6**（流式响应）
- 每个 Stage 完成后运行回归测试

#### 迁移顺序（由易到难）

**Week 1: 非流式 Stage**
1. **Day 1-2: Stage 1 (Admission)** — 迁移限流、熔断逻辑
2. **Day 3-4: Stage 2 (Auth)** — 迁移 API Key 认证、Budget 检查
3. **Day 5: Stage 7 (Audit)** — 迁移日志、计费逻辑

**Week 2: 解析与流式 Stage**
4. **Day 1-2: Stage 3 (Parsing)** — 迁移 Body 读取、JSON 解析、格式修复
5. **Day 3-4: Stage 4 (Routing)** — 迁移 Provider 路由、凭据轮换
6. **Day 5: Stage 5-6 (Execution + Streaming)** — **关键**，迁移流式响应逻辑

#### 迁移策略：双轨运行

```go
// domains/streaming/handler.go
func (h *ChatHandler) serveWithExecutor(w, r, logCtx) {
    // Feature Flag 控制
    if h.usePipeline {
        // 新路径：Pipeline
        return h.pipelineExecutor.Execute(ctx, w, r)
    } else {
        // 旧路径：原 4517 行逻辑
        return h.serveWithExecutorOld(w, r, logCtx)
    }
}
```

#### 回归测试（每个 Stage 完成后）

```bash
# 1. 单元测试
go test ./pkg/pipeline/admission/... -v
go test ./pkg/pipeline/auth/... -v
# ...

# 2. 集成测试（端到端）
go test ./tests/integration/... -run TestChatCompletion

# 3. 性能测试（TTFB 对比）
bash scripts/benchmark.sh --old-path --new-path
```

#### 验收标准
- [ ] 7 个 Stage 全部实现
- [ ] 单元测试覆盖率 ≥ 85%
- [ ] 集成测试全部通过
- [ ] TTFB 不劣化超过 5%

---

### Phase 3：流式响应灰度（4 周）

#### 目标
- **灰度验证**：1% → 10% → 50% → 100%
- **实时监控**：TTFB、错误率、流式中断率
- **自动回滚**：错误率 > 1% 自动切回旧路径

#### 灰度策略（详见 §6）

**Week 1: 1% 流量**
- 对象：内部测试账号（10 个 API Key）
- 监控指标：错误率、TTFB、吞吐量
- 回滚条件：任意指标劣化 > 10%

**Week 2: 10% 流量**
- 对象：Beta 用户（100 个 API Key）
- 新增监控：流式中断率
- 回滚条件：流式中断率 > 0.5%

**Week 3: 50% 流量**
- 对象：随机 50% 用户
- 新增监控：内存占用、CPU 使用率
- 回滚条件：资源占用 > 旧路径 20%

**Week 4: 100% 流量**
- 全量切换
- 保留旧路径 1 周作为应急回退

#### 监控仪表板

```
Grafana Dashboard: Pipeline vs Old Path
┌─────────────────────────────────────────────────┐
│ TTFB (P50 / P95 / P99)                          │
│ Old: 150ms / 300ms / 500ms                      │
│ New: 155ms / 310ms / 520ms  (+3% / +3% / +4%)  │
├─────────────────────────────────────────────────┤
│ Error Rate                                      │
│ Old: 0.5%                                       │
│ New: 0.6%  (+0.1%)                              │
├─────────────────────────────────────────────────┤
│ Streaming Interrupt Rate                        │
│ Old: 0.3%                                       │
│ New: 0.4%  (+0.1%)                              │
├─────────────────────────────────────────────────┤
│ Memory Usage                                    │
│ Old: 2.5GB                                      │
│ New: 2.6GB  (+4%)                               │
└─────────────────────────────────────────────────┘
```

#### 自动回滚脚本

```bash
#!/bin/bash
# scripts/auto-rollback.sh

# 检查错误率
error_rate=$(curl -s 'http://localhost:9090/api/v1/query?query=rate(http_requests_total{status=~"5.."}[5m])' | jq -r '.data.result[0].value[1]')

if (( $(echo "$error_rate > 0.01" | bc -l) )); then
    echo "Error rate > 1%, rolling back..."
    kubectl set env deployment/gateway USE_PIPELINE=false
    exit 1
fi
```

#### 验收标准
- [ ] 100% 流量切换完成
- [ ] 错误率 ≤ 旧路径
- [ ] TTFB 劣化 < 5%
- [ ] 流式中断率 ≤ 旧路径

---

### Phase 4：清理（3 天）

#### 目标
- 删除旧 `serveWithExecutor()` 代码
- 更新文档
- 提交 PR

#### 任务清单
1. 删除 `domains/streaming/handler.go::serveWithExecutorOld()`
2. 删除 Feature Flag `USE_PIPELINE`
3. 更新 README.md、DESIGN.md
4. 提交 PR，标题：`refactor(streaming): migrate serveWithExecutor to 7-stage pipeline`

#### 验收标准
- [ ] 旧代码已删除
- [ ] 文档已更新
- [ ] PR 已提交

---

## 4. 测试策略

### 4.1 单元测试

**目标覆盖率**：85%+（流式响应部分要求更高，≥90%）

#### 各 Stage 测试重点

| Stage | 测试重点 | Mock 对象 |
|-------|---------|----------|
| **Stage 1: Admission** | 限流、熔断、流控 | RateLimiter、CircuitBreaker |
| **Stage 2: Auth** | API Key 验证、Budget 检查 | KeyVerifier、BudgetChecker |
| **Stage 3: Parsing** | JSON 解析、格式修复 | FormatDetector、FormatFixer |
| **Stage 4: Routing** | Provider 选择、凭据轮换 | ProviderResolver、CredentialRotator |
| **Stage 5: Execution** | 重试策略、超时处理 | HTTP Client |
| **Stage 6: Streaming** | SSE 解析、流式中断 | SSEParser、ChunkWriter |
| **Stage 7: Audit** | 日志记录、计费 | LogContext、BillingWriter |

#### 测试示例

```go
// pkg/pipeline/admission/stage_test.go
func TestAdmissionStage_RateLimitExceeded(t *testing.T) {
    // Arrange
    mockRateLimiter := &MockRateLimiter{
        AllowFunc: func(ctx context.Context, key string) bool {
            return false  // 模拟限流
        },
    }
    stage := &AdmissionStage{
        rateLimiter: mockRateLimiter,
    }
    
    req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
    
    // Act
    result, err := stage.Process(context.Background(), req)
    
    // Assert
    assert.Error(t, err)
    assert.Equal(t, ErrRateLimitExceeded, err)
    assert.False(t, result.Allowed)
    assert.True(t, result.RateLimitHit)
}
```

---

### 4.2 集成测试

**目标**：完整 Pipeline 端到端测试

#### 测试场景

1. **正常流程**：从请求到流式响应
2. **认证失败**：API Key 无效
3. **限流触发**：超过 Rate Limit
4. **Provider 失败**：主 Provider 失败，Fallback 生效
5. **流式中断**：客户端断连

#### 测试代码

```go
// tests/integration/pipeline_test.go
func TestPipeline_EndToEnd(t *testing.T) {
    // Arrange
    db := setupTestDB(t)
    defer db.Close()
    
    executor := setupPipelineExecutor(db)
    
    req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{
        "model": "gpt-4",
        "messages": [{"role": "user", "content": "Hello"}],
        "stream": true
    }`))
    req.Header.Set("Authorization", "Bearer test-key")
    
    w := httptest.NewRecorder()
    
    // Act
    err := executor.Execute(context.Background(), w, req)
    
    // Assert
    assert.NoError(t, err)
    assert.Equal(t, 200, w.Code)
    assert.Contains(t, w.Body.String(), "data: ")
}
```

---

### 4.3 性能测试

**目标**：确保新 Pipeline 不劣化性能

#### 测试指标

| 指标 | 旧路径 | 新路径目标 | 测试工具 |
|------|-------|-----------|---------|
| **TTFB (P50)** | 150ms | ≤ 158ms (+5%) | k6 |
| **TTFB (P99)** | 500ms | ≤ 525ms (+5%) | k6 |
| **吞吐量** | 1000 QPS | ≥ 1000 QPS | k6 |
| **并发请求** | 1000 | ≥ 1000 | k6 |

#### 测试脚本

```javascript
// k6-scripts/pipeline-benchmark.js
import http from 'k6/http';
import { check } from 'k6';

export let options = {
  vus: 100,
  duration: '5m',
};

export default function () {
  let res = http.post('http://localhost:8080/v1/chat/completions', JSON.stringify({
    model: 'gpt-4',
    messages: [{ role: 'user', content: 'Hello' }],
    stream: true,
  }), {
    headers: {
      'Authorization': 'Bearer test-key',
      'Content-Type': 'application/json',
    },
  });
  
  check(res, {
    'status is 200': (r) => r.status === 200,
    'TTFB < 200ms': (r) => r.timings.waiting < 200,
  });
}
```

---

### 4.4 流式响应专项测试

**重点**：流式中断、大模型长输出、客户端断连

#### 测试场景

1. **大模型长输出**（10K tokens）
2. **流式中断恢复**（模拟网络抖动）
3. **客户端断连处理**（客户端提前关闭连接）
4. **分块传输正确性**（SSE 格式校验）

#### 测试代码

```go
// tests/integration/streaming_test.go
func TestStreaming_LargeOutput(t *testing.T) {
    // 模拟 10K tokens 的流式响应
    mockProvider := &MockProvider{
        StreamFunc: func() io.Reader {
            // 生成 10K tokens 的 SSE 流
            return generateSSEStream(10000)
        },
    }
    
    executor := setupPipelineExecutor(mockProvider)
    req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{
        "model": "gpt-4",
        "stream": true
    }`))
    req.Header.Set("Authorization", "Bearer test-key")
    
    w := httptest.NewRecorder()
    
    // Act
    err := executor.Execute(context.Background(), w, req)
    
    // Assert
    assert.NoError(t, err)
    assert.Greater(t, w.Body.Len(), 10000)  // 至少 10K 字符
}
```

---

## 5. 风险评估

### 5.1 高风险点

| 风险 | 现象 | 影响 | 概率 | 严重度 |
|------|------|------|------|-------|
| **流式响应中断** | SSE 解析错误、分块传输失败 | 用户体验受损，请求失败 | 中 | 高 |
| **Stage 间状态传递错误** | 上游 Stage 输出与下游 Stage 输入不匹配 | 数据不一致、panic | 低 | 高 |
| **性能劣化** | Pipeline 增加额外开销 | 延迟增加、吞吐量下降 | 中 | 中 |
| **认证绕过** | Stage 2 认证逻辑 bug | 安全漏洞 | 低 | 极高 |
| **计费错误** | Stage 7 审计逻辑 bug | 收入损失、用户投诉 | 低 | 高 |

### 5.2 缓解措施

#### 流式响应中断（Risk #1）

**缓解措施**：
1. **单元测试**：SSE 解析 100% 覆盖（所有边界情况）
2. **集成测试**：10K tokens 长输出测试
3. **灰度验证**：流式中断率 < 0.5% 才继续放量
4. **监控告警**：流式中断率 > 0.5% 触发告警
5. **回滚预案**：自动回滚脚本（见 §3.3）

#### Stage 间状态传递错误（Risk #2）

**缓解措施**：
1. **接口契约测试**：每个 Stage 的输入/输出类型强制校验
2. **集成测试**：完整 Pipeline 端到端测试
3. **Code Review**：重点审查 Stage 间数据传递

#### 性能劣化（Risk #3）

**缓解措施**：
1. **性能测试**：TTFB 不劣化 > 5%（见 §4.3）
2. **灰度监控**：实时对比旧路径 vs 新路径（见 §6.2）
3. **优化空间**：Stage 并行化（如 Stage 3 解析 + Stage 4 路由）

#### 认证绕过（Risk #4）

**缓解措施**：
1. **安全审计**：Stage 2 认证逻辑 100% Code Review
2. **渗透测试**：模拟攻击场景（无效 Key、过期 Key）
3. **集成测试**：覆盖所有认证失败场景

#### 计费错误（Risk #5）

**缓解措施**：
1. **对账测试**：灰度期间双轨计费，对比差异
2. **数据校验**：Stage 7 审计数据与旧路径对比
3. **回滚预案**：发现计费错误立即回滚

---

## 6. 灰度策略（4 周详细计划）

### Week 1: 1% 流量（内部测试）

**时间**：第 3 周 Week 1（Phase 3 开始）

**对象**：
- 内部测试账号（10 个 API Key）
- 团队成员日常使用的 Key

**Feature Flag 配置**：
```yaml
# config.yaml
pipeline:
  enabled: true
  rollout_percentage: 1  # 1% 流量
  whitelist:
    - "sk-test-internal-*"  # 内部测试 Key
```

**监控指标**：

| 指标 | 旧路径 | 新路径 | 阈值 | 告警 |
|------|-------|-------|------|------|
| **错误率** | 0.5% | ≤ 0.6% | +0.1% | 钉钉群 |
| **TTFB (P50)** | 150ms | ≤ 158ms | +5% | 钉钉群 |
| **TTFB (P99)** | 500ms | ≤ 525ms | +5% | 钉钉群 |
| **吞吐量** | 100 QPS | ≥ 100 QPS | 0 | 钉钉群 |

**回滚条件**：
- ✅ 任意指标劣化 > 10%
- ✅ 出现 1 次 panic
- ✅ 流式中断率 > 1%

**验收标准**：
- [ ] 连续 7 天无告警
- [ ] 错误率 ≤ 旧路径
- [ ] TTFB 劣化 < 5%

---

### Week 2: 10% 流量（Beta 用户）

**时间**：第 3 周 Week 2

**对象**：
- Beta 用户（100 个 API Key）
- 明确选择加入测试的用户

**Feature Flag 配置**：
```yaml
pipeline:
  enabled: true
  rollout_percentage: 10  # 10% 流量
  whitelist:
    - "sk-beta-*"  # Beta 用户 Key
```

**新增监控指标**：

| 指标 | 旧路径 | 新路径 | 阈值 | 告警 |
|------|-------|-------|------|------|
| **流式中断率** | 0.3% | ≤ 0.4% | +0.1% | 钉钉群 |
| **平均响应时间** | 2.5s | ≤ 2.6s | +4% | 钉钉群 |

**用户反馈收集**：
- 钉钉群 `#beta-testing` 收集用户反馈
- 每天同步 1 次用户反馈到团队

**回滚条件**：
- ✅ 流式中断率 > 0.5%
- ✅ 收到 ≥ 3 个用户投诉
- ✅ Week 1 的回滚条件仍然生效

**验收标准**：
- [ ] 连续 7 天无告警
- [ ] 流式中断率 ≤ 旧路径
- [ ] 用户投诉 = 0

---

### Week 3: 50% 流量（随机灰度）

**时间**：第 3 周 Week 3

**对象**：
- 随机 50% 用户（基于 UserID 哈希）

**Feature Flag 配置**：
```yaml
pipeline:
  enabled: true
  rollout_percentage: 50  # 50% 流量
  strategy: hash  # 基于 UserID 哈希
```

**新增监控指标**：

| 指标 | 旧路径 | 新路径 | 阈值 | 告警 |
|------|-------|-------|------|------|
| **内存占用** | 2.5GB | ≤ 3.0GB | +20% | 钉钉群 |
| **CPU 使用率** | 60% | ≤ 72% | +20% | 钉钉群 |
| **GC 停顿时间** | 10ms | ≤ 12ms | +20% | 钉钉群 |

**容量规划**：
- 50% 流量 = 500 QPS（估算）
- 预留 20% 容量余量（600 QPS）

**回滚条件**：
- ✅ 资源占用 > 旧路径 20%
- ✅ GC 停顿时间 > 15ms
- ✅ Week 1-2 的回滚条件仍然生效

**验收标准**：
- [ ] 连续 7 天无告警
- [ ] 资源占用 ≤ 旧路径 + 20%
- [ ] 无用户投诉

---

### Week 4: 100% 流量（全量切换）

**时间**：第 3 周 Week 4

**对象**：
- 所有用户

**Feature Flag 配置**：
```yaml
pipeline:
  enabled: true
  rollout_percentage: 100  # 100% 流量
```

**监控策略**：
- **实时监控**：Grafana Dashboard 24/7 监控
- **告警升级**：任意指标劣化 > 5% 立即告警
- **人工 On-Call**：安排 1 人 24 小时 On-Call

**回滚条件**：
- ✅ Week 1-3 的所有回滚条件仍然生效
- ✅ 出现 ≥ 5 个用户投诉

**应急预案**：
- **旧路径保留 7 天**：Feature Flag 一键回滚
- **回滚脚本**：`kubectl set env deployment/gateway USE_PIPELINE=false`
- **回滚通知**：钉钉群 + 邮件通知全员

**验收标准**：
- [ ] 连续 7 天无告警
- [ ] 错误率 ≤ 旧路径
- [ ] TTFB 劣化 < 5%
- [ ] 用户投诉 = 0

---

### 灰度监控仪表板

**Grafana Dashboard 配置**：

```yaml
# grafana/dashboards/pipeline-rollout.json
{
  "title": "Pipeline Rollout Dashboard",
  "panels": [
    {
      "title": "Error Rate (Old vs New)",
      "targets": [
        { "expr": "rate(http_requests_total{path=\"old\",status=~\"5..\"}[5m])" },
        { "expr": "rate(http_requests_total{path=\"new\",status=~\"5..\"}[5m])" }
      ]
    },
    {
      "title": "TTFB (P50 / P99)",
      "targets": [
        { "expr": "histogram_quantile(0.5, http_request_duration_seconds{path=\"old\"})" },
        { "expr": "histogram_quantile(0.5, http_request_duration_seconds{path=\"new\"})" },
        { "expr": "histogram_quantile(0.99, http_request_duration_seconds{path=\"old\"})" },
        { "expr": "histogram_quantile(0.99, http_request_duration_seconds{path=\"new\"})" }
      ]
    },
    {
      "title": "Streaming Interrupt Rate",
      "targets": [
        { "expr": "rate(streaming_interrupted_total{path=\"old\"}[5m])" },
        { "expr": "rate(streaming_interrupted_total{path=\"new\"}[5m])" }
      ]
    },
    {
      "title": "Memory Usage",
      "targets": [
        { "expr": "process_resident_memory_bytes{path=\"old\"}" },
        { "expr": "process_resident_memory_bytes{path=\"new\"}" }
      ]
    }
  ]
}
```

---

## 7. 验收标准

### 7.1 功能验收

- [ ] 新 Pipeline 每个 Stage 复杂度 < 120
- [ ] 7 个 Stage 接口定义完成
- [ ] Pipeline 执行器可运行
- [ ] 单元测试覆盖率 ≥ 85%
- [ ] 集成测试全部通过
- [ ] 流式响应测试全部通过

### 7.2 性能验收

- [ ] TTFB (P50) 不劣化超过 5%
- [ ] TTFB (P99) 不劣化超过 5%
- [ ] 吞吐量 ≥ 旧路径
- [ ] 流式中断率 ≤ 旧路径
- [ ] 内存占用 ≤ 旧路径 + 20%

### 7.3 灰度验收

- [ ] Week 1 (1% 流量) 验收通过
- [ ] Week 2 (10% 流量) 验收通过
- [ ] Week 3 (50% 流量) 验收通过
- [ ] Week 4 (100% 流量) 验收通过
- [ ] 连续 7 天无告警
- [ ] 用户投诉 = 0

### 7.4 代码质量验收

- [ ] 旧 `serveWithExecutor()` 代码已删除
- [ ] Feature Flag 已清理
- [ ] 文档已更新（README.md、DESIGN.md）
- [ ] PR 已提交并合并
- [ ] Code Review 通过（≥ 2 人 Approve）

---

## 8. 附录：关键代码片段

### 附录 A：Pipeline 执行器完整实现

```go
// pkg/pipeline/executor.go
package pipeline

import (
    "context"
    "net/http"
    "time"
    
    "llm-gateway-go/pkg/pipeline/admission"
    "llm-gateway-go/pkg/pipeline/auth"
    "llm-gateway-go/pkg/pipeline/parsing"
    "llm-gateway-go/pkg/pipeline/routing"
    "llm-gateway-go/pkg/pipeline/execution"
    "llm-gateway-go/pkg/pipeline/streaming"
    "llm-gateway-go/pkg/pipeline/audit"
)

type PipelineExecutor struct {
    admission  *admission.AdmissionStage
    auth       *auth.AuthStage
    parsing    *parsing.ParsingStage
    routing    *routing.RoutingStage
    execution  *execution.ExecutionStage
    streaming  *streaming.StreamingStage
    audit      *audit.AuditStage
    
    logger     Logger
    metrics    MetricsRecorder
}

func (e *PipelineExecutor) Execute(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
    startTime := time.Now()
    
    // Stage 1: Admission Control
    admissionResult, err := e.admission.Process(ctx, r)
    if err != nil {
        e.handleError(ctx, w, "admission", err)
        return err
    }
    e.metrics.RecordStage("admission", time.Since(startTime))
    
    // Stage 2: Authentication & Authorization
    authResult, err := e.auth.Process(ctx, r, admissionResult)
    if err != nil {
        e.handleError(ctx, w, "auth", err)
        return err
    }
    e.metrics.RecordStage("auth", time.Since(startTime))
    
    // Stage 3: Request Parsing
    parseResult, err := e.parsing.Process(ctx, r, authResult)
    if err != nil {
        e.handleError(ctx, w, "parsing", err)
        return err
    }
    e.metrics.RecordStage("parsing", time.Since(startTime))
    
    // Stage 4: Provider Routing
    routingResult, err := e.routing.Process(ctx, parseResult, authResult)
    if err != nil {
        e.handleError(ctx, w, "routing", err)
        return err
    }
    e.metrics.RecordStage("routing", time.Since(startTime))
    
    // Stage 5: Upstream Execution
    execResult, err := e.execution.Process(ctx, routingResult, parseResult)
    if err != nil {
        e.handleError(ctx, w, "execution", err)
        return err
    }
    e.metrics.RecordStage("execution", time.Since(startTime))
    
    // Stage 6: Streaming
    streamResult, err := e.streaming.Process(ctx, w, execResult)
    if err != nil {
        e.handleError(ctx, w, "streaming", err)
        return err
    }
    e.metrics.RecordStage("streaming", time.Since(startTime))
    
    // Stage 7: Audit & Logging
    _, err = e.audit.Process(ctx, execResult, streamResult)
    if err != nil {
        e.logger.Error("audit failed", err)
        // Audit 失败不影响请求成功
    }
    e.metrics.RecordStage("audit", time.Since(startTime))
    
    e.metrics.RecordTotal(time.Since(startTime))
    return nil
}

func (e *PipelineExecutor) handleError(ctx context.Context, w http.ResponseWriter, stage string, err error) {
    e.logger.Error("pipeline stage failed", "stage", stage, "error", err)
    e.metrics.RecordError(stage)
    
    // 写入错误响应
    protocol.NewError(protocol.OpenAI, 500, extractRequestID(ctx)).
        WithType("internal_error").
        WithMessage("Pipeline stage failed: " + stage).
        Write(ctx, w)
}
```

---

### 附录 B：Feature Flag 配置示例

```yaml
# config.yaml
pipeline:
  enabled: true
  rollout_percentage: 100
  strategy: hash  # hash | random | whitelist
  whitelist:
    - "sk-test-*"
    - "sk-beta-*"
  
  stages:
    admission:
      enabled: true
      rate_limit: 1000  # QPS per IP
      circuit_breaker:
        threshold: 10  # 连续 10 次失败触发
        timeout: 30s   # 熔断 30 秒
    
    auth:
      enabled: true
      cache_ttl: 5m  # API Key 缓存 5 分钟
      degradation_mode: static_key  # DB 不可用时的降级模式
    
    parsing:
      enabled: true
      format_detector: true  # 启用格式检测
      format_cache_size: 10000  # 格式缓存大小
    
    routing:
      enabled: true
      fallback_enabled: true  # 启用 Fallback
    
    execution:
      enabled: true
      retry_max: 3
      retry_delay: 1s
      timeout: 30s
    
    streaming:
      enabled: true
      chunk_size: 1024  # 1KB 分块
      compression: gzip  # gzip | brotli | none
    
    audit:
      enabled: true
      async: true  # 异步记录
      ring_buffer_size: 10000  # RingBuffer 大小
```

---

### 附录 C：监控 Metrics 定义

```go
// pkg/pipeline/metrics.go
package pipeline

import (
    "github.com/prometheus/client_golang/prometheus"
)

var (
    // Stage 执行时间
    stageExecutionTime = prometheus.NewHistogramVec(
        prometheus.HistogramOpts{
            Name: "pipeline_stage_execution_seconds",
            Help: "Pipeline stage execution time in seconds",
            Buckets: prometheus.DefBuckets,
        },
        []string{"stage", "path"},  // path = "old" | "new"
    )
    
    // Stage 错误数
    stageErrors = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "pipeline_stage_errors_total",
            Help: "Total number of pipeline stage errors",
        },
        []string{"stage", "error_type", "path"},
    )
    
    // 流式中断数
    streamingInterrupts = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "streaming_interrupted_total",
            Help: "Total number of streaming interrupts",
        },
        []string{"reason", "path"},  // reason = "client_disconnect" | "timeout" | "error"
    )
    
    // Pipeline 总执行时间
    pipelineTotalTime = prometheus.NewHistogramVec(
        prometheus.HistogramOpts{
            Name: "pipeline_total_execution_seconds",
            Help: "Pipeline total execution time in seconds",
            Buckets: prometheus.DefBuckets,
        },
        []string{"path"},
    )
)

func init() {
    prometheus.MustRegister(stageExecutionTime)
    prometheus.MustRegister(stageErrors)
    prometheus.MustRegister(streamingInterrupts)
    prometheus.MustRegister(pipelineTotalTime)
}
```

---

## 总结

本重构方案旨在将 `serveWithExecutor()` 从 **4,517 行单体巨石** 拆分为 **7 个独立 Pipeline Stage**，实现以下目标：

| 目标 | 重构前 | 重构后 | 提升幅度 |
|------|-------|-------|---------|
| **主函数行数** | 4,517 行 | < 300 行 | -93% |
| **圈复杂度** | 1,191 | 每个 Stage < 120 | -90% |
| **单测覆盖率** | 30% | 85%+ | +183% |
| **新人上手时间** | 2 周+ | 3 天 | -77% |

**关键成功要素**：
1. **分阶段迁移**：非流式 Stage 先行，流式 Stage 最后（降低风险）
2. **灰度验证**：1% → 10% → 50% → 100%，分 4 周逐步放量
3. **实时监控**：Grafana Dashboard 24/7 监控关键指标
4. **自动回滚**：错误率 > 1% 自动切回旧路径
5. **双轨运行**：旧路径保留 4 周作为应急回退

**时间线**：
- Phase 1（接口定义）：1 周
- Phase 2（逐 Stage 迁移）：2 周
- Phase 3（灰度验证）：4 周
- Phase 4（清理）：3 天
- **总计**：**8 周**

**下一步行动**：
1. 技术评审本方案（2 天）
2. 组建 1-2 人小组执行
3. 创建 GitHub Project Board 跟踪进度
4. 开始 Phase 1（接口定义）
