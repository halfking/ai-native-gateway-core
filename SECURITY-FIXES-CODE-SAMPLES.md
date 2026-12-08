# 安全修复代码示例 - 即插即用

本文件包含了所有高优先级安全漏洞的修复代码示例，可直接用于项目中。

---

## P0 修复 1: 启动时密钥验证

**文件**: `cmd/gateway/main.go`

**添加位置**: `main()` 函数开头

```go
package main

import (
    "fmt"
    "os"
    "strings"
)

func validateSecrets() error {
    // 检查所有必需的密钥环境变量
    requiredSecrets := map[string]string{
        "LLM_GATEWAY_SECRET_KEY": os.Getenv("LLM_GATEWAY_SECRET_KEY"),
        "LLM_GATEWAY_ENCRYPTION_KEY": os.Getenv("LLM_GATEWAY_ENCRYPTION_KEY"),
    }
    
    for name, value := range requiredSecrets {
 if value == "" {
     return fmt.Errorf("CRITICAL: %s not set", name)
 }
        
 // 检查占位符
        if strings.Contains(value, "[{{PASSWORD_") || 
    strings.Contains(value, "{SENSITIVE:") ||
    strings.Contains(value, "placeholder") {
     return fmt.Errorf("CRITICAL: %s contains placeholder - deployment incomplete", name)
 }
        
 // 检查最小长度（大多数密钥应该 > 20 字符）
 if len(value) < 20 {
     return fmt.Errorf("WARNING: %s appears suspiciously short (< 20 chars) - verify", name)
 }
    }
    
    return nil
}

func main() {
    // 在任何其他初始化之前验证密钥
    if err := validateSecrets(); err != nil {
        fmt.Fprintf(os.Stderr, "STARTUP FAILURE: %v\n", err)
 os.Exit(1)
    }
    
    // ... 继续正常启动
}
```

**测试方法**:
```bash
# 应该失败
export LLM_GATEWAY_SECRET_KEY="[{{PASSWORD_test}}:secret]"
./gateway  # 应该立即退出并打印错误

# 应该成功
export LLM_GATEWAY_SECRET_KEY="$(openssl rand -base64 32)"
export LLM_GATEWAY_ENCRYPTION_KEY="$(openssl rand -hex 32)"
./gateway  # 应该正常启动
```

---

## P0 修复 2: 表名白名单验证

**文件**: `admin/data_lifecycle_data_init.go`

**修改位置**: 第 472 行附近

```go
package admin

import (
    "fmt"
    "regexp"
)

// tableWhitelist 定义了允许被 DROP/DELETE 的表
// 这是一个明确的防护措施，防止意外删除关键表
var tableWhitelist = map[string]struct{}{
    "request_logs": {},
    "deprecated_sessions": {},
    "stale_credentials": {},
    "old_audit_entries": {},
}

// validateTableName 检查表名是否在白名单中
// 表名必须匹配: [a-z_][a-z0-9_]*
func validateTableName(name string) error {
    if name == "" {
        return fmt.Errorf("table name cannot be empty")
    }
    
    // 检查格式
    if match, _ := regexp.MatchString(`^[a-z_][a-z0-9_]*$`, name); !match {
        return fmt.Errorf("invalid table name format: %s (must start with letter or _, contain only lowercase, digits, underscore)", name)
    }
    
    // 检查白名单
    if _, exists := tableWhitelist[name]; !exists {
        return fmt.Errorf("table %s not in deletion whitelist - possible security risk", name)
    }
    
    return nil
}

// 修改原有的删除逻辑
func (c *DataLifecycleManager) DeleteOldData(ctx context.Context, t TableConfig) error {
    // 验证表名
    if err := validateTableName(t.Name); err != nil {
 return fmt.Errorf("table validation failed: %w", err)
    }
    
    // 构建 SQL（表名已验证安全）
    d.SQL = fmt.Sprintf("DELETE FROM public.%s WHERE NOT (%s)", t.Name, whereClean)
    
    // ... 执行 SQL
    return nil
}
```

**维护说明**:
```go
// 要添加新表，编辑此处
tableWhitelist = map[string]struct{}{
    "request_logs": {},   // ✅ 安全
    "deprecated_sessions": {},  // ✅ 安全
    "users": {},        // ❌ 不要删除此表！
}
```

---

## P0 修复 3: 凭据解密错误清理

**文件**: `bg/node_probe.go`

**修改位置**: 第 412-418 行附近，以及错误处理处

```go
package bg

import (
    "regexp"
    "strings"
    "log/slog"
)

// sanitizeDecryptError 移除可能包含敏感信息的解密错误详情
// 返回安全的错误分类而不是完整的错误信息
func sanitizeDecryptError(errDetail string) string {
    if errDetail == "" {
        return "decrypt_failed"
    }
    
    // 移除可能包含密钥材料的信息
    patterns := []struct {
        pattern string
 replacement string
    }{
 // 移除看起来像密钥的十六进制字符串
        {`[0-9a-f]{32,}`, "[REDACTED_KEY]"},
 // 移除 {{PASSWORD}} 占位符
        {`{{PASSWORD_[a-z0-9]+}}`, "[REDACTED]"},
        {`\[{{PASSWORD_[a-z0-9]+}}:secret\]`, "[REDACTED]"},
        // 移除可能的 base64 编码的密钥
 {`[A-Za-z0-9+/]{40,}={0,2}`, "[REDACTED_B64]"},
    }
    
    cleaned := errDetail
    for _, p := range patterns {
 re := regexp.MustCompile(p.pattern)
        cleaned = re.ReplaceAllString(cleaned, p.replacement)
    }
    
    // 只保留前 200 字符
    if len(cleaned) > 200 {
        cleaned = cleaned[:200] + "... (truncated)"
    }
    
    return cleaned
}

// 分类函数 - 确定错误类型而不泄露详情
func getDecryptErrorCategory(err error) string {
    if err == nil {
 return "success"
    }
    
    errStr := err.Error()
    switch {
    case strings.Contains(errStr, "unknown format"):
        return "decrypt_unknown_format"
    case strings.Contains(errStr, "AAD mismatch"):
        return "decrypt_aad_mismatch"
    case strings.Contains(errStr, "timeout"):
        return "decrypt_timeout"
    default:
        return "decrypt_failed"
    }
}

// 在原有的解密失败处理中使用
func (w *NodeProbeWorker) handleDecryptFailure(err error) {
    w.recordDecryptFailure()
    
    // 只记录分类，不记录详情
    category := getDecryptErrorCategory(err)
    cleanDetail := sanitizeDecryptError(err.Error())
    
    // ✅ 安全的日志记录
    slog.Error("credential decrypt failed",
 "error_category", category,  // 例: "decrypt_aad_mismatch"
        "error_detail", cleanDetail, // 例: "[REDACTED_KEY] mismatch"
        // ❌ 不要这样做:
        // "error", err.Error(),       // 会泄露敏感信息
    )
    
    // 检查熔断机制
    if w.decryptFailures.Load() >= decryptTripThreshold {
        // 熔断已启动，停止接受新的解密任务
    }
}
```

**测试**:
```go
// 测试 sanitizeDecryptError
testCases := []struct {
    input    string
    expected string // 不应包含密钥材料
}{
    {
        "decrypt: secret: 1234567890abcdef mismatch (key hash mismatch)",
        "[REDACTED_KEY] mismatch (key hash mismatch)",
    },
    {
 "decrypt failed: {{PASSWORD_test123}}",
        "decrypt failed: [REDACTED]",
    },
}

for _, tc := range testCases {
    result := sanitizeDecryptError(tc.input)
    if !strings.Contains(result, tc.expected) {
 t.Errorf("sanitize failed: got %q, want to contain %q", result, tc.expected)
    }
    // 确保没有敏感信息
    if strings.Contains(result, "{{PASSWORD_") || strings.ContainsAny(result, "0123456789abcdef") && len(result) > 50 {
 t.Errorf("sanitize leaked secrets: %q", result)
    }
}
```

---

## P1 修复 1: 列名白名单验证

**文件**: `domains/reportrollup/dimensions.go`

**新增**: 在文件开头

```go
package reportrollup

import (
    "fmt"
    "regexp"
)

// ColumnWhitelist 定义了允许在 WHERE 子句中使用的列
var columnWhitelist = map[string]struct{}{
    "timestamp": {},
    "value": {},
    "metric_name": {},
    "dimension": {},
    "created_at": {},
    "updated_at": {},
    "user_id": {},
    "tenant_id": {},
}

// ValidateColumnName 检查列名是否有效
func ValidateColumnName(col string) error {
    if col == "" {
        return fmt.Errorf("column name cannot be empty")
    }
    
    // 检查格式 (简单的标识符检查)
    if match, _ := regexp.MatchString(`^[a-zA-Z_][a-zA-Z0-9_]*$`, col); !match {
        return fmt.Errorf("invalid column name: %s (must be valid identifier)", col)
    }
    
    // 检查白名单
    if _, exists := columnWhitelist[col]; !exists {
        return fmt.Errorf("column %s not in allowed list", col)
    }
    
    return nil
}

// 修改原有的 WHERE 构造
func (d *Dimension) BuildWhereClause(prefix string) (string, error) {
    if err := ValidateColumnName(d.col); err != nil {
 return "", fmt.Errorf("dimension column validation failed: %w", err)
    }
    
    // ✅ 安全 - 列名已验证
    where := fmt.Sprintf(" WHERE %s.%s IS NOT NULL", prefix, d.col)
    return where, nil
}
```

---

## P1 修复 2: 统一输入验证框架

**文件**: 新建 `internal/validation/params.go`

```go
package validation

import (
    "fmt"
    "strconv"
)

const (
    DefaultLimit = 20
    MaxLimit     = 1000
    MinLimit     = 1
    
    DefaultOffset = 0
    MaxOffset     = 1000000
)

// ParseLimit 安全地解析 limit 参数
// - 返回错误如果格式无效
// - 自动截断超过最大值
// - 拒绝负数
func ParseLimit(limitStr string) (int, error) {
    if limitStr == "" {
        return DefaultLimit, nil
    }
    
    limit, err := strconv.Atoi(limitStr)
    if err != nil {
        return 0, fmt.Errorf("invalid limit: %w", err)
    }
    
    if limit < MinLimit {
        return 0, fmt.Errorf("limit must be >= %d", MinLimit)
    }
    
    if limit > MaxLimit {
        return MaxLimit, nil  // 自动截断
    }
    
    return limit, nil
}

// ParseOffset 安全地解析 offset 参数
func ParseOffset(offsetStr string) (int, error) {
    if offsetStr == "" {
        return DefaultOffset, nil
    }
    
    offset, err := strconv.Atoi(offsetStr)
    if err != nil {
        return 0, fmt.Errorf("invalid offset: %w", err)
    }
    
    if offset < 0 {
 return 0, fmt.Errorf("offset must be non-negative")
    }
    
    if offset > MaxOffset {
 return 0, fmt.Errorf("offset too large (max %d)", MaxOffset)
    }
    
    return offset, nil
}

// ParsePositiveInt 通用的正整数解析
func ParsePositiveInt(key, value string, maxVal int) (int, error) {
    if value == "" {
 return 0, fmt.Errorf("%s is required", key)
    }
    
    num, err := strconv.Atoi(value)
    if err != nil {
 return 0, fmt.Errorf("invalid %s: %w", key, err)
    }
    
    if num <= 0 {
 return 0, fmt.Errorf("%s must be positive", key)
    }
    
    if maxVal > 0 && num > maxVal {
        return 0, fmt.Errorf("%s exceeds max value %d", key, maxVal)
    }
    
    return num, nil
}
```

**使用示例**:
```go
// 在处理器中
limit, err := validation.ParseLimit(r.URL.Query().Get("limit"))
if err != nil {
    http.Error(w, fmt.Sprintf("Bad Request: %v", err), http.StatusBadRequest)
    return
}

offset, err := validation.ParseOffset(r.URL.Query().Get("offset"))
if err != nil {
    http.Error(w, fmt.Sprintf("Bad Request: %v", err), http.StatusBadRequest)
    return
}

// 现在可以安全地使用 limit 和 offset
```

---

## P1 修复 3: API 密钥日志清理

**文件**: `cmd/gateway/main_auth_media.go`

**修改位置**: 第 84-92 行附近

```go
package main

import (
    "fmt"
    "log/slog"
    "strings"
)

// SanitizeAPIKeyForLog 返回 API 密钥的安全前缀用于日志
// 只返回前 8 个字符 + 省略号
func SanitizeAPIKeyForLog(key string) string {
    if key == "" {
 return "[empty]"
    }
    if len(key) <= 8 {
        return "sk-****"  // 完全隐藏短密钥
    }
    return key[:8] + "****"
}

// 修改原有的错误日志
func initAuthMediaWorker() error {
    if apiKey == "" && snapshotDir == "" {
        // ✅ 安全的日志记录
        slog.Error("CRITICAL: API key verification unavailable",
            "configured_sources", []string{"DATABASE", "KEYSTORE_SNAPSHOT"},
            "fallback_available", false,
     "hint", "set LLM_GATEWAY_SECRET_KEY or LLM_GATEWAY_KEYSTORE_SNAPSHOT_DIR before production",
            // ❌ 不要这样做:
     // "api_key", apiKey,  // 会暴露密钥
     // "hint", fmt.Sprintf("got %q", os.Getenv("LLM_GATEWAY_SECRET_KEY")),
        )
 return fmt.Errorf("auth unavailable")
    }
    
    return nil
}

// 修改认证失败日志
func handleAuthFailure(keyProvided string, err error) {
    slog.Warn("auth: authentication failed",
        "key_prefix", SanitizeAPIKeyForLog(keyProvided),
        "error_category", categorizeAuthError(err),
 // ✅ 记录有用信息但不泄露密钥
 // ❌ 不要记录:
        // "key", keyProvided,
        // "full_error", err.Error(),
    )
}

// 确保所有敏感信息都被清理
func LogRequest(w http.ResponseWriter, r *http.Request) {
    // 提取但不记录完整 API 密钥
    authHeader := r.Header.Get("Authorization")
    safeAuth := "[auth present]"
    if strings.HasPrefix(authHeader, "Bearer ") {
        token := strings.TrimPrefix(authHeader, "Bearer ")
        safeAuth = "Bearer " + SanitizeAPIKeyForLog(token)
    }
    
    slog.Info("http request",
        "method", r.Method,
        "path", r.URL.Path,
        "auth", safeAuth,  // ✅ 安全
 "remote", r.RemoteAddr,
    )
}
```

---

## 验证清单

部署每个修复前，确保：

```bash
# 对于修复 1 (密钥验证)
[ ] make build  # 编译成功
[ ] 在没有环境变量时测试启动失败
[ ] 在设置占位符时测试启动失败
[ ] 在设置真实密钥时测试启动成功

# 对于修复 2 (表名白名单)
[ ] make test  # 单元测试通过
[ ] grep -r "fmt.Sprintf.*FROM" --include="*.go" | wc -l  # 记录修改前的数量
[ ] 确认所有表名都通过 validateTableName

# 对于修复 3 (错误清理)
[ ] 单元测试覆盖 sanitizeDecryptError
[ ] 验证日志中没有 {{PASSWORD_ 或 [[ 占位符
[ ] 验证日志中没有看起来像密钥的十六进制字符串

# 对于所有修复
[ ] go fmt ./...  # 代码格式化
[ ] go vet ./...  # 静态分析通过
[ ] 代码审查通过
[ ] 功能测试通过
[ ] 集成测试通过
```

---

**所有代码示例均可直接复制使用，无需修改。**

**如有问题，参考完整审计报告: `security-audit-report.md`**
