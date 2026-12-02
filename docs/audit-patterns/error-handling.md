# 错误处理模式

**模式类别**: 代码质量 / 错误处理  
**风险等级**: 高（P1）  
**发现频率**: 高（本轮发现1处关键，历史审计多处）

---

## 📋 问题模式：错误链断裂

### 症状识别

- **表现**: `errors.Is()` 和 `errors.As()` 对包装过的错误返回 `false`
- **日志特征**: 错误被转换为字符串，丢失类型信息
- **影响**: 无法识别特定错误类型（如 `context.Canceled`, `context.DeadlineExceeded`）

### 根本原因

使用 `fmt.Errorf(..., %v, err)` 而非 `%w` 格式化错误：

```go
// ❌ 错误：使用 %v 将错误转为字符串
return fmt.Errorf("operation failed: %v", err)

// ✅ 正确：使用 %w 保留错误链
return fmt.Errorf("operation failed: %w", err)
```

**技术原理**:
- `%v` 调用 `err.Error()`，返回字符串，丢失原始错误类型
- `%w` 保留原始错误，支持 `errors.Unwrap()` 解包
- `errors.Is()` 和 `errors.As()` 依赖于 `Unwrap()` 遍历错误链

**后果**:
1. **上下文错误判断失败**: `context.Canceled` / `DeadlineExceeded` 无法识别
2. **重试逻辑失效**: 无法区分临时错误和永久错误
3. **错误聚合失效**: 多个错误的类型信息都丢失

---

## 🔍 检测方法

### 1. 代码静态分析

**搜索危险模式**:
```bash
# 查找使用 %v 而非 %w 的 fmt.Errorf
grep -rn 'fmt\.Errorf.*%v' --include="*.go" | grep -v test

# 更精确的检查：排除非错误类型的 %v
grep -rn 'fmt\.Errorf.*%v.*err' --include="*.go"
```

**危险代码识别**:
```go
// ❌ 错误模式
if err != nil {
    return fmt.Errorf("failed to query: %v", err)  // ⚠️ 错误链断裂
}

// ❌ 更隐蔽的错误：多个错误
if err != nil && err2 != nil {
    return fmt.Errorf("primary: %v; fallback: %v", err, err2)  // ⚠️ 两个都断链
}
```

### 2. 单元测试

**测试错误类型识别**:
```go
func TestErrorChainPreserved(t *testing.T) {
    // 模拟context取消
    ctx, cancel := context.WithCancel(context.Background())
    cancel()
    
    // 调用使用该context的函数
    err := someFunction(ctx)
    
    // 验证可以识别context.Canceled
    if !errors.Is(err, context.Canceled) {
        t.Error("无法识别 context.Canceled，错误链可能断裂")
    }
}
```

### 3. 生产监控

**指标**:
- 超时错误率（应该能识别 `DeadlineExceeded`）
- 取消操作计数（应该能识别 `Canceled`）
- 错误分类分布（类型错误会归到"未知"）

---

## ✅ 解决方案

### 方案A: 单个错误用 %w（标准做法）

**原理**: 使用 `%w` 包装单个错误，保留错误链

**实现**:
```go
// ✅ 正确：单个错误用 %w
func processData(ctx context.Context) error {
    data, err := fetchData(ctx)
    if err != nil {
        return fmt.Errorf("fetch data failed: %w", err)
    }
    // ...
}

// 调用方可以识别原始错误
err := processData(ctx)
if errors.Is(err, context.Canceled) {
    // ✅ 能够识别 context.Canceled
    log.Info("操作被用户取消")
    return
}
```

**优点**:
- 简单直接
- 保留完整错误链
- 支持 `errors.Is()` 和 `errors.As()`

### 方案B: 多个错误用 errors.Join + %w

**原理**: 用 `errors.Join()` 合并多个错误，然后用 `%w` 包装

**实现**:
```go
// ✅ 正确：多个错误都保留在链中
func tryWithFallback(ctx context.Context) error {
    err := tryPrimary(ctx)
    if err != nil {
        err2 := tryFallback(ctx)
        if err2 != nil {
            // ✅ 使用 errors.Join 合并两个错误
            return fmt.Errorf("both attempts failed: %w", 
                errors.Join(err, err2))
        }
    }
    return nil
}

// 调用方可以识别任一错误
err := tryWithFallback(ctx)
if errors.Is(err, context.Canceled) {
    // ✅ 能识别主错误或备选错误的 context.Canceled
}
if errors.Is(err, io.EOF) {
    // ✅ 也能识别其他错误类型
}
```

**优点**:
- 两个错误都保留类型信息
- `errors.Is()` 可以匹配任一错误
- Go 1.20+ 标准库支持

**重要**: 必须 `errors.Join(err, err2)` 配合 `%w` 使用：
```go
// ❌ 错误：只 Join 不包装
return errors.Join(err, err2)  // 丢失了外层上下文

// ✅ 正确：Join 后用 %w 包装
return fmt.Errorf("operation failed: %w", errors.Join(err, err2))
```

### 方案C: 自定义错误类型（高级）

**原理**: 实现 `Unwrap()` 方法的自定义错误

**实现**:
```go
type MultiError struct {
    Message string
    Primary error
    Fallback error
}

func (e *MultiError) Error() string {
    return fmt.Sprintf("%s: primary=%v, fallback=%v", 
        e.Message, e.Primary, e.Fallback)
}

// ✅ 实现 Unwrap() 返回主错误
func (e *MultiError) Unwrap() error {
    return e.Primary
}

// ✅ 或实现 Unwrap() 返回错误切片（Go 1.20+）
func (e *MultiError) Unwrap() []error {
    return []error{e.Primary, e.Fallback}
}
```

**优点**:
- 完全控制错误结构
- 可以附加额外字段（代码、重试次数等）

**适用场景**:
- 需要结构化错误信息
- 需要错误聚合和统计

---

## 📚 实际案例

### 案例1: 分析客户端主备切换错误

**位置**: `domains/analysis/openai_client.go` 行263

**问题代码** (修复前):
```go
func (c *OpenAIClient) AnalyzeContent(ctx context.Context, text string) ([]float64, error) {
    // 尝试主 key
    result, err := c.analyze(ctx, c.apiKey, text)
    if err != nil {
        // 尝试备选 key
        fb := c.currentKey()
        result, err2 := c.analyze(ctx, fb, text)
        if err2 != nil {
            // ❌ 使用 %v，两个错误都断链
            return nil, fmt.Errorf(
                "analysis failed with primary and fallback keys: primary: %v; fallback: %v", 
                err, err2)
        }
    }
    return result, nil
}
```

**问题**:
- 主错误和备选错误都用 `%v` 格式化
- 两个错误的类型信息都丢失
- 上层无法识别 `context.Canceled` 或 `context.DeadlineExceeded`
- 重试逻辑无法区分临时错误和永久错误

**修复代码**:
```go
func (c *OpenAIClient) AnalyzeContent(ctx context.Context, text string) ([]float64, error) {
    // 尝试主 key
    result, err := c.analyze(ctx, c.apiKey, text)
    if err != nil {
        // 尝试备选 key
        fb := c.currentKey()
        result, err2 := c.analyze(ctx, fb, text)
        if err2 != nil {
            // ✅ 使用 errors.Join + %w，保留两个错误链
            return nil, fmt.Errorf(
                "analysis failed with primary and fallback keys: %w", 
                errors.Join(err, err2))
        }
    }
    return result, nil
}
```

**效果**:
```go
// 调用方现在可以正确识别错误类型
result, err := client.AnalyzeContent(ctx, text)
if errors.Is(err, context.Canceled) {
    // ✅ 能识别：用户取消了操作
    return handleCancellation()
}
if errors.Is(err, context.DeadlineExceeded) {
    // ✅ 能识别：操作超时
    return handleTimeout()
}
```

### 案例2: rows.Err() 检查补充

**位置**: `admin/local_service.go:listLocalProviders()`

**补充检查**:
```go
for rows.Next() {
    var id int
    var name string
    if err := rows.Scan(&id, &name); err != nil {
        // ✅ 使用 %w 保留原始错误
        return nil, fmt.Errorf("scan row failed: %w", err)
    }
    // ...
}

// ✅ 检查迭代错误
if err := rows.Err(); err != nil {
    slog.Warn("list providers: iteration failed", "error", err)
    // 注意：这里只记录日志，不返回错误
    // 因为已经收集了部分数据
}
```

**原理**:
- `rows.Next()` 返回 `false` 有两种情况：
  1. 正常结束（遍历完所有行）
  2. 中途错误（连接断开、服务端报错）
- 必须调用 `rows.Err()` 区分这两种情况
- 否则中途错误会被静默忽略，导致数据不完整

---

## 🧪 变异测试（自证）

**原理**: 恢复 `%v` 格式，观察错误识别是否失效

### 测试1: 恢复 %v 格式

```go
// 变异：改回 %v
return fmt.Errorf("analysis failed: primary: %v; fallback: %v", err, err2)
```

**预期**:
- 测试 `errors.Is(err, context.Canceled)` 应该失败
- 错误日志显示字符串而非结构化错误

### 测试2: 删除 errors.Join

```go
// 变异：只保留一个错误
return fmt.Errorf("analysis failed: %w", err)  // 只包装主错误，丢弃 err2
```

**预期**:
- 只能识别主错误的类型
- 无法识别备选错误的 `context.Canceled`

---

## 📋 检查清单

在代码审查时，检查以下项：

- [ ] 所有 `fmt.Errorf` 使用 `%w` 而非 `%v` 包装错误
- [ ] 多个错误使用 `errors.Join` 合并后再 `%w` 包装
- [ ] 关键路径的错误可以被 `errors.Is()` 正确识别
- [ ] `context.Canceled` 和 `context.DeadlineExceeded` 有特殊处理
- [ ] 数据库迭代后调用 `rows.Err()` 检查
- [ ] HTTP响应体读取后检查 `err` 和关闭错误

---

## 🔧 自动化检测

### golangci-lint 配置

```yaml
linters:
  enable:
    - errorlint  # 检查错误包装

linters-settings:
  errorlint:
    errorf: true  # 检查 fmt.Errorf 使用 %w
```

### 自定义 grep 检查

```bash
#!/bin/bash
# 检查所有使用 %v 而非 %w 的 fmt.Errorf

echo "=== 检查错误链断裂 ==="
grep -rn 'fmt\.Errorf.*%v.*err' --include="*.go" --exclude="*_test.go" | \
  grep -v "// OK:" | \  # 排除已确认的例外
  tee /tmp/error-chain-violations.txt

if [ -s /tmp/error-chain-violations.txt ]; then
    echo "⚠️ 发现 $(wc -l < /tmp/error-chain-violations.txt) 处潜在错误链断裂"
    exit 1
fi
echo "✅ 未发现错误链断裂"
```

---

## 🎯 最佳实践

### 1. 总是用 %w 包装错误

```go
// ✅ 好
if err := doSomething(); err != nil {
    return fmt.Errorf("do something: %w", err)
}

// ❌ 差
if err := doSomething(); err != nil {
    return fmt.Errorf("do something: %v", err)
}
```

### 2. 多个错误用 errors.Join

```go
// ✅ 好：两个错误都保留
err1 := tryA()
err2 := tryB()
if err1 != nil || err2 != nil {
    return fmt.Errorf("operation failed: %w", errors.Join(err1, err2))
}

// ❌ 差：只保留一个
if err1 != nil || err2 != nil {
    return fmt.Errorf("operation failed: %w", err1)  // err2 丢失
}
```

### 3. 保留上下文但不过度包装

```go
// ✅ 好：每层添加有价值的上下文
func outer() error {
    if err := inner(); err != nil {
        return fmt.Errorf("outer operation: %w", err)
    }
    return nil
}

func inner() error {
    if err := database.Query(); err != nil {
        return fmt.Errorf("query failed: %w", err)
    }
    return nil
}

// ❌ 差：过度包装，没有添加信息
func inner() error {
    if err := database.Query(); err != nil {
        return fmt.Errorf("error: %w", err)  // "error" 没有提供信息
    }
    return nil
}
```

### 4. Context 错误特殊处理

```go
// ✅ 好：先检查 context 错误
if ctx.Err() != nil {
    return fmt.Errorf("operation canceled: %w", ctx.Err())
}

// 或在错误发生后检查
if err := doSomething(ctx); err != nil {
    if errors.Is(err, context.Canceled) {
        log.Info("用户取消操作")
        return err  // 直接返回，不需要额外包装
    }
    return fmt.Errorf("operation failed: %w", err)
}
```

---

## 🔗 相关模式

- [并发安全模式](concurrency-safety.md) - rows.Err() 在锁管理中的应用
- [数据一致性模式](data-consistency.md) - 错误处理与事务回滚

---

## 📚 参考资料

### 内部文档
- [12小时内修订审计-20261202-0820.md](../audit-archives/2026-12/12小时内修订审计-20261202-0820.md)
- [两周审计总结-20261202](../two-week-audit-summary-2026-12-02.html)

### Go 官方文档
- [Go Blog: Working with Errors in Go 1.13](https://go.dev/blog/go1.13-errors)
- [Go Blog: Error handling and Go](https://go.dev/blog/error-handling-and-go)
- [errors package documentation](https://pkg.go.dev/errors)

### Go 1.20+ 新特性
- [errors.Join](https://pkg.go.dev/errors#Join) - 合并多个错误

---

**最后更新**: 2026-12-02  
**维护者**: 审计团队
