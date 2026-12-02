# 并发安全模式

**模式类别**: 代码质量 / 并发安全  
**风险等级**: 高（P1）  
**发现频率**: 高（本轮发现2处，历史审计多处）

---

## 📋 问题模式：持锁I/O

### 症状识别

- **表现**: 系统在高并发下响应变慢，甚至出现请求排队
- **日志特征**: 大量请求等待获取同一个锁
- **性能影响**: 锁持有时间与I/O延迟同量级（秒级）

### 根本原因

在持有互斥锁（`sync.Mutex` / `sync.RWMutex`）期间执行阻塞式I/O操作：

- **数据库查询**: `db.Query()`, `db.QueryRow()`, `db.Exec()` (可能5秒超时)
- **HTTP调用**: `http.Do()`, `http.Get()`, `http.Post()` (可能10秒超时)
- **文件I/O**: 读写大文件
- **长时间计算**: 复杂的数据处理

这导致：
1. **串行化**: 所有需要该锁的并发请求都被序列化
2. **延迟放大**: 每个请求都要等待前面所有请求的I/O完成
3. **资源浪费**: CPU空闲，goroutine阻塞在锁上

### 技术原理

```
并发请求流:
Request 1: Lock → DB Query (5s) → Unlock
Request 2: Wait for Lock → Lock → DB Query (5s) → Unlock
Request 3: Wait for Lock → Wait for Lock → Lock → DB Query (5s) → Unlock

总耗时: 15秒（串行）而非 5秒（并行）
```

---

## 🔍 检测方法

### 1. 代码静态分析

**搜索持锁代码**:
```bash
# 查找所有使用Mutex的文件
find . -name "*.go" -not -path "*/vendor/*" -not -name "*_test.go" \
  -exec grep -l "sync.Mutex\|sync.RWMutex" {} \;

# 对每个文件，检查Lock()到Unlock()之间的代码
grep -A 20 "\.Lock()" filename.go | grep -E "db\.|http\.|Query|Do|Exec"
```

**危险模式识别**:
```go
// ❌ 危险：持锁期间执行DB查询
func (c *Client) getData() string {
    c.mu.Lock()
    defer c.mu.Unlock()
    
    // 这里可能执行5秒的DB查询！
    result := c.provider.Query(ctx)  // ⚠️ I/O在锁内
    c.cache = result
    return result
}
```

### 2. 性能测试

**并发压测**:
```go
func TestConcurrentAccess(t *testing.T) {
    client := NewClient()
    
    start := time.Now()
    var wg sync.WaitGroup
    
    // 100个并发请求
    for i := 0; i < 100; i++ {
        wg.Add(1)
        go func() {
            defer wg.Done()
            client.getData()
        }()
    }
    wg.Wait()
    
    elapsed := time.Since(start)
    
    // 如果串行化，100 * 5s = 500s
    // 如果并行，应该接近 5s
    if elapsed > 50*time.Second {
        t.Errorf("可能存在持锁I/O: %v", elapsed)
    }
}
```

### 3. 生产监控

**指标监控**:
- 锁争用时间 (`sync.Mutex` profile)
- P99延迟突然上升
- 并发请求数上升时延迟线性增长

**pprof分析**:
```bash
# 采集mutex profile
go tool pprof http://localhost:6060/debug/pprof/mutex

# 查看top锁争用
(pprof) top
```

---

## ✅ 解决方案

### 方案A: 锁外查询（推荐）

**原理**: 先在锁外执行I/O，再加锁更新状态

**实现**:
```go
// ✅ 安全：I/O在锁外
func (c *Client) getData() string {
    // 1. 锁外执行I/O（可能5秒）
    result := c.provider.Query(ctx)  // ✅ I/O在锁外
    
    // 2. 加锁只用于快速更新状态
    c.mu.Lock()
    c.cache = result
    c.mu.Unlock()
    
    return result
}
```

**优点**: 
- 简单直接
- I/O并发执行
- 锁持有时间最短

**适用场景**: 
- I/O结果不依赖当前锁保护的状态
- 或可以先快照状态再I/O

### 方案B: 状态快照 + 锁外查询

**原理**: 加锁快照必要状态到局部变量，解锁后使用快照值调用I/O

**实现**:
```go
// ✅ 安全：快照状态，I/O在锁外
func (c *Client) currentKey() string {
    // 1. 加锁快照状态（微秒级）
    c.mu.Lock()
    sticky := c.useFallback
    provider := c.provider
    c.mu.Unlock()
    
    // 2. 使用快照值在锁外执行I/O（可能5秒）
    if sticky && provider != nil {
        return provider.FallbackKey()  // ✅ I/O在锁外
    }
    
    return c.primaryKey
}
```

**优点**:
- I/O并发执行
- 状态读取是原子的
- 语义清晰

**适用场景**:
- I/O需要依赖锁保护的状态
- 状态可以安全快照（指针、基础类型）

### 方案C: 读写锁降级

**原理**: 使用`sync.RWMutex`，读操作不互斥

**实现**:
```go
type Client struct {
    mu    sync.RWMutex  // 改用读写锁
    cache string
}

// 读操作：只需读锁
func (c *Client) getData() string {
    c.mu.RLock()
    defer c.mu.RUnlock()
    return c.cache
}

// 写操作：需要写锁
func (c *Client) updateData(val string) {
    c.mu.Lock()
    defer c.mu.Unlock()
    c.cache = val
}
```

**优点**:
- 读操作可以并发
- 适合读多写少场景

**局限**:
- 仍然不能在持锁期间I/O
- 只是减少了锁争用

### 方案D: 通道 (channel) 模式

**原理**: 用通道串行化状态更新，I/O在外部并发执行

**实现**:
```go
type Client struct {
    updateCh chan string
    cache    string
}

// 后台goroutine处理更新
func (c *Client) run() {
    for val := range c.updateCh {
        c.cache = val  // 无锁更新
    }
}

// I/O在调用侧并发
func (c *Client) updateAsync(val string) {
    c.updateCh <- val  // 非阻塞（如果通道有缓冲）
}
```

**优点**:
- 完全无锁
- 天然串行化更新

**适用场景**:
- 异步更新可接受
- 需要更复杂的并发控制

---

## 📚 实际案例

### 案例1: PI分析备选Key查询

**位置**: `cmd/gateway/pi_analysis_fallback_key.go:queryKey()`

**问题代码** (修复前):
```go
func (p *analysisFallbackKeyProvider) queryKey() string {
    p.mu.Lock()
    defer p.mu.Unlock()
    
    // ❌ 持锁执行DB查询（可能5秒）
    rows, err := p.db.Query(ctx, `SELECT ...`)
    // ... 迭代和解密
}
```

**修复代码**:
```go
func (p *analysisFallbackKeyProvider) queryKey() string {
    // ✅ 步骤1: 加锁快照consumed集合（微秒级）
    p.mu.Lock()
    consumed := make(map[string]bool, len(p.consumed))
    for k, v := range p.consumed {
        consumed[k] = v
    }
    p.mu.Unlock()
    
    // ✅ 步骤2: 锁外执行DB查询（可能5秒）
    rows, err := p.db.Query(ctx, `SELECT ... LIMIT 8`)
    
    // ✅ 步骤3: 使用快照检查consumed
    for rows.Next() {
        // ...
        if consumed[k] {  // 使用局部快照，无需锁
            continue
        }
        return k
    }
}
```

**效果**:
- 修复前: 并发请求串行，每个等5秒
- 修复后: 并发请求并行，总耗时5秒
- 锁持有时间: 从5秒降到微秒级

### 案例2: 分析客户端当前Key

**位置**: `domains/analysis/openai_client.go:currentKey()`

**问题代码** (修复前):
```go
func (c *OpenAIClient) currentKey() string {
    c.fallbackMu.Lock()
    defer c.fallbackMu.Unlock()
    
    if c.useFallback && c.fallbackProvider != nil {
        // ❌ 持锁调用provider（可能5秒DB查询）
        return c.fallbackProvider.FallbackAnalysisKey()
    }
    return c.apiKey
}
```

**修复代码**:
```go
func (c *OpenAIClient) currentKey() string {
    // ✅ 步骤1: 加锁快照状态（微秒级）
    c.fallbackMu.Lock()
    sticky := c.useFallback
    provider := c.fallbackProvider
    c.fallbackMu.Unlock()
    
    // ✅ 步骤2: 使用快照值在锁外调用provider（可能5秒）
    if sticky && provider != nil {
        if fb := provider.FallbackAnalysisKey(); fb != "" {
            return fb
        }
    }
    return c.apiKey
}
```

**效果**:
- eventbus并发派发handler不再互相阻塞
- summarizer并行摘要不再串行
- 与参照实现 `domains/promptinjection` 保持一致

### 案例3: 本地供应商列表查询

**位置**: `admin/local_service.go:listLocalProviders()`

**补充修复**: 虽然没有持锁I/O问题，但补充了 `rows.Err()` 检查防止静默截断

```go
for rows.Next() {
    // ... scan
}

// ✅ 补充: 检查迭代错误
if err := rows.Err(); err != nil {
    slog.Warn("admin: list local providers iteration failed", "error", err)
}
```

**原理**: 
- `rows.Next()` 返回 `false` 不代表没有错误
- 可能是中途连接断开
- 必须调用 `rows.Err()` 检查

---

## 🧪 变异测试（自证）

**原理**: 删除修复代码，观察问题是否重现

### 测试1: 删除锁外查询

```go
// 变异：改回持锁查询
func (p *analysisFallbackKeyProvider) queryKey() string {
    p.mu.Lock()
    defer p.mu.Unlock()
    // 变异：DB查询重新放回锁内
    rows, err := p.db.Query(...)
}
```

**预期**: 并发测试变慢，从5秒退化到100秒+

### 测试2: 删除状态快照

```go
// 变异：直接在锁内调用provider
func (c *OpenAIClient) currentKey() string {
    c.fallbackMu.Lock()
    defer c.fallbackMu.Unlock()
    // 变异：直接调用，无快照
    if c.useFallback && c.fallbackProvider != nil {
        return c.fallbackProvider.FallbackAnalysisKey()
    }
    return c.apiKey
}
```

**预期**: 
- 并发测试变慢
- mutex profile显示高争用
- P99延迟上升

---

## 📋 检查清单

在代码审查时，检查以下项：

- [ ] 所有 `sync.Mutex` / `sync.RWMutex` 使用都已识别
- [ ] Lock() 到 Unlock() 之间没有 `db.Query/Exec`
- [ ] Lock() 到 Unlock() 之间没有 `http.Do/Get/Post`
- [ ] Lock() 到 Unlock() 之间没有 `time.Sleep` (长时间)
- [ ] Lock() 到 Unlock() 之间没有文件I/O
- [ ] 有并发测试覆盖关键路径
- [ ] mutex profile中没有高争用点

---

## 🔗 相关模式

- [错误处理模式](error-handling.md) - rows.Err() 检查
- [数据一致性模式](data-consistency.md) - 快照一致性

---

## 📚 参考资料

### 内部文档
- [12小时内修订审计-20261202-0820.md](../audit-archives/2026-12/12小时内修订审计-20261202-0820.md) - P2-1案例
- [两周审计总结-20261202](../two-week-audit-summary-2026-12-02.html)

### 外部资源
- [Go并发模式: Timing out, moving on](https://go.dev/blog/concurrency-timeouts)
- [Effective Go: Concurrency](https://go.dev/doc/effective_go#concurrency)
- [Go Wiki: Mutex Or Channel](https://github.com/golang/go/wiki/MutexOrChannel)

---

**最后更新**: 2026-12-02  
**维护者**: 审计团队
