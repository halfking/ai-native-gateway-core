# C-06 Provider Pool Plugin - 使用示例

本文档提供 C-06 插件的完整使用示例，涵盖从快速开始到高级配置的各种场景。

## 目录

1. [快速开始](#1-快速开始)
2. [三种负载均衡策略](#2-三种负载均衡策略)
3. [健康检查配置](#3-健康检查配置)
4. [配置热重载](#4-配置热重载)
5. [监控指标获取](#5-监控指标获取)
6. [完整集成示例](#6-完整集成示例)
7. [最佳实践](#7-最佳实践)
8. [常见问题 FAQ](#8-常见问题-faq)

---

## 1. 快速开始

最简单的使用方式：创建插件实例，配置上游，处理请求。

```go
package main

import (
    "context"
    "encoding/json"
    "fmt"
    "log"

    "github.com/kaixuan/llm-gateway-go/plugin-runtime/c06-provider"
)

func main() {
    ctx := context.Background()

    // 1. 定义配置（JSON 格式）
    configJSON := `{
        "strategy": "round-robin",
        "upstreams": [
            {"name": "openai", "url": "https://api.openai.com"},
            {"name": "anthropic", "url": "https://api.anthropic.com"}
        ],
        "health_check": {
            "enabled": false
        }
    }`

    // 2. 创建插件实例
    plugin := c06provider.New()

    // 3. 初始化插件
    if err := plugin.Init(ctx, json.RawMessage(configJSON)); err != nil {
        log.Fatalf("Failed to init plugin: %v", err)
    }
    defer plugin.Shutdown(ctx)

    // 4. 处理请求
    req := &c06provider.Request{
        RequestID: "req-001",
        UserID:    "user-123",
        ModelID:   "gpt-4",
        Prompt:    "Hello, world!",
    }

    // 执行请求，插件会自动选择上游
    modifiedReq, err := plugin.Execute(ctx, req)
    if err != nil {
        log.Fatalf("Failed to execute: %v", err)
    }

    // 5. 查看修改后的请求
    fmt.Printf("Selected upstream: %s\n", modifiedReq.Metadata["c06_upstream"])
    fmt.Printf("Upstream URL: %s\n", modifiedReq.Metadata["c06_url"])
    fmt.Printf("Modified ModelID: %s\n", modifiedReq.ModelID)
}
```

**输出示例**：
```
Selected upstream: openai
Upstream URL: https://api.openai.com
Modified ModelID: openai/gpt-4
```

---

## 2. 三种负载均衡策略

### 2.1 Round-Robin（轮询）

最简单的策略，依次选择每个上游。

```go
package main

import (
    "context"
    "encoding/json"
    "fmt"

    "github.com/kaixuan/llm-gateway-go/plugin-runtime/c06-provider"
)

func roundRobinExample() {
    ctx := context.Background()

    // 配置：三个上游，轮询策略
    configJSON := `{
        "strategy": "round-robin",
        "upstreams": [
            {"name": "provider-a", "url": "https://api-a.example.com"},
            {"name": "provider-b", "url": "https://api-b.example.com"},
            {"name": "provider-c", "url": "https://api-c.example.com"}
        ],
        "health_check": {"enabled": false}
    }`

    plugin := c06provider.New()
    plugin.Init(ctx, json.RawMessage(configJSON))
    defer plugin.Shutdown(ctx)

    // 发送 5 个请求，观察轮询效果
    for i := 0; i < 5; i++ {
        req := &c06provider.Request{
            RequestID: fmt.Sprintf("req-%03d", i),
            ModelID:   "test-model",
        }

        modifiedReq, _ := plugin.Execute(ctx, req)
        fmt.Printf("Request %d → %s\n", i, modifiedReq.Metadata["c06_upstream"])
    }
}
```

**输出**：
```
Request 0 → provider-a
Request 1 → provider-b
Request 2 → provider-c
Request 3 → provider-a
Request 4 → provider-b
```

---

### 2.2 Weighted（加权轮询）

根据权重分配流量，权重越高的上游接收更多请求。

```go
func weightedExample() {
    ctx := context.Background()

    // 配置：权重分别为 3:2:1
    // provider-a 接收 50% 流量 (3/6)
    // provider-b 接收 33% 流量 (2/6)
    // provider-c 接收 17% 流量 (1/6)
    configJSON := `{
        "strategy": "weighted",
        "upstreams": [
            {"name": "provider-a", "url": "https://api-a.com", "weight": 3},
            {"name": "provider-b", "url": "https://api-b.com", "weight": 2},
            {"name": "provider-c", "url": "https://api-c.com", "weight": 1}
        ],
        "health_check": {"enabled": false}
    }`

    plugin := c06provider.New()
    plugin.Init(ctx, json.RawMessage(configJSON))
    defer plugin.Shutdown(ctx)

    // 统计 100 个请求的分布
    counts := make(map[string]int)
    for i := 0; i < 100; i++ {
        req := &c06provider.Request{
            RequestID: fmt.Sprintf("req-%03d", i),
            ModelID:   "test-model",
        }

        modifiedReq, _ := plugin.Execute(ctx, req)
        upstream := modifiedReq.Metadata["c06_upstream"]
        counts[upstream]++
    }

    // 打印统计结果
    for name, count := range counts {
        fmt.Printf("%s: %d requests (%.1f%%)\n", name, count, float64(count))
    }
}
```

**输出示例**：
```
provider-a: 50 requests (50.0%)
provider-b: 33 requests (33.0%)
provider-c: 17 requests (17.0%)
```

---

### 2.3 Least-Connection（最少连接）

选择当前连接数最少的上游，适合长连接场景。

```go
func leastConnExample() {
    ctx := context.Background()

    configJSON := `{
        "strategy": "least-conn",
        "upstreams": [
            {"name": "server-1", "url": "https://server-1.com"},
            {"name": "server-2", "url": "https://server-2.com"},
            {"name": "server-3", "url": "https://server-3.com"}
        ],
        "health_check": {"enabled": false}
    }`

    plugin := c06provider.New()
    plugin.Init(ctx, json.RawMessage(configJSON))
    defer plugin.Shutdown(ctx)

    // 模拟并发请求
    for i := 0; i < 10; i++ {
        req := &c06provider.Request{
            RequestID: fmt.Sprintf("req-%03d", i),
            ModelID:   "test-model",
        }

        modifiedReq, _ := plugin.Execute(ctx, req)
        upstream := modifiedReq.Metadata["c06_upstream"]
        
        fmt.Printf("Request %d → %s\n", i, upstream)

        // 模拟部分请求完成，释放连接
        if i%3 == 0 {
            plugin.ReleaseConnection(upstream)
            fmt.Printf("  ↳ Released connection to %s\n", upstream)
        }
    }
}
```

**关键点**：
- `Execute()` 自动增加连接计数
- 调用 `ReleaseConnection()` 释放连接
- 选择逻辑：总是选择当前连接数最少的上游

---

## 3. 健康检查配置

启用健康检查，自动屏蔽不健康的上游。

```go
func healthCheckExample() {
    ctx := context.Background()

    // 配置健康检查
    configJSON := `{
        "strategy": "round-robin",
        "upstreams": [
            {"name": "primary", "url": "https://api-primary.com"},
            {"name": "backup", "url": "https://api-backup.com"}
        ],
        "health_check": {
            "enabled": true,
            "interval_sec": 10,
            "timeout_ms": 5000,
            "fail_threshold": 3
        }
    }`

    plugin := c06provider.New()
    plugin.Init(ctx, json.RawMessage(configJSON))
    defer plugin.Shutdown(ctx)

    // 健康检查会在后台自动运行
    // 插件会自动跳过不健康的上游

    // 等待一段时间，让健康检查运行
    // time.Sleep(15 * time.Second)

    // 获取健康状态
    metrics := plugin.GetMetrics()
    healthStatus := metrics["upstream_health"].(map[string]bool)

    fmt.Println("Health Status:")
    for name, healthy := range healthStatus {
        status := "✗ Unhealthy"
        if healthy {
            status = "✓ Healthy"
        }
        fmt.Printf("  %s: %s\n", name, status)
    }
}
```

**健康检查参数说明**：
- `enabled`: 是否启用健康检查
- `interval_sec`: 检查间隔（秒）
- `timeout_ms`: 单次检查超时（毫秒）
- `fail_threshold`: 连续失败多少次后标记为不健康

---

## 4. 配置热重载

无需重启，动态更新配置。

```go
func reloadConfigExample() {
    ctx := context.Background()

    // 初始配置：2 个上游
    initialConfig := `{
        "strategy": "round-robin",
        "upstreams": [
            {"name": "provider-1", "url": "https://api-1.com"},
            {"name": "provider-2", "url": "https://api-2.com"}
        ],
        "health_check": {"enabled": false}
    }`

    plugin := c06provider.New()
    plugin.Init(ctx, json.RawMessage(initialConfig))
    defer plugin.Shutdown(ctx)

    fmt.Println("=== Initial Config ===")
    printMetrics(plugin)

    // 发送几个请求
    for i := 0; i < 3; i++ {
        req := &c06provider.Request{RequestID: fmt.Sprintf("req-%d", i), ModelID: "test"}
        modifiedReq, _ := plugin.Execute(ctx, req)
        fmt.Printf("Request %d → %s\n", i, modifiedReq.Metadata["c06_upstream"])
    }

    // 热重载：增加第 3 个上游，切换到加权策略
    newConfig := `{
        "strategy": "weighted",
        "upstreams": [
            {"name": "provider-1", "url": "https://api-1.com", "weight": 2},
            {"name": "provider-2", "url": "https://api-2.com", "weight": 1},
            {"name": "provider-3", "url": "https://api-3.com", "weight": 1}
        ],
        "health_check": {"enabled": true, "interval_sec": 30}
    }`

    fmt.Println("\n=== Reloading Config ===")
    if err := plugin.ReloadConfig(ctx, json.RawMessage(newConfig)); err != nil {
        fmt.Printf("Failed to reload: %v\n", err)
        return
    }

    fmt.Println("\n=== New Config ===")
    printMetrics(plugin)

    // 再发送几个请求
    for i := 3; i < 6; i++ {
        req := &c06provider.Request{RequestID: fmt.Sprintf("req-%d", i), ModelID: "test"}
        modifiedReq, _ := plugin.Execute(ctx, req)
        fmt.Printf("Request %d → %s\n", i, modifiedReq.Metadata["c06_upstream"])
    }
}

func printMetrics(plugin *c06provider.Plugin) {
    metrics := plugin.GetMetrics()
    fmt.Printf("Strategy: %s\n", metrics["balancer_strategy"])
    fmt.Printf("Upstreams: %v\n", metrics["configured_upstreams"])
}
```

**输出示例**：
```
=== Initial Config ===
Strategy: round-robin
Upstreams: [provider-1 provider-2]
Request 0 → provider-1
Request 1 → provider-2
Request 2 → provider-1

=== Reloading Config ===

=== New Config ===
Strategy: weighted
Upstreams: [provider-1 provider-2 provider-3]
Request 3 → provider-1
Request 4 → provider-1
Request 5 → provider-2
```

---

## 5. 监控指标获取

实时获取插件运行指标，用于监控和告警。

```go
func metricsExample() {
    ctx := context.Background()

    configJSON := `{
        "strategy": "weighted",
        "upstreams": [
            {"name": "openai", "url": "https://api.openai.com", "weight": 2},
            {"name": "anthropic", "url": "https://api.anthropic.com", "weight": 1}
        ],
        "health_check": {
            "enabled": true,
            "interval_sec": 10
        }
    }`

    plugin := c06provider.New()
    plugin.Init(ctx, json.RawMessage(configJSON))
    defer plugin.Shutdown(ctx)

    // 模拟一些请求
    for i := 0; i < 20; i++ {
        req := &c06provider.Request{
            RequestID: fmt.Sprintf("req-%03d", i),
            ModelID:   "gpt-4",
        }
        plugin.Execute(ctx, req)
    }

    // 获取指标
    metrics := plugin.GetMetrics()

    // 打印所有指标
    fmt.Println("=== Plugin Metrics ===")
    fmt.Printf("Total Requests:    %v\n", metrics["total_requests"])
    fmt.Printf("Total Errors:      %v\n", metrics["total_errors"])
    fmt.Printf("Success Count:     %v\n", metrics["success_count"])
    fmt.Printf("Success Rate:      %.2f%%\n", metrics["success_rate"].(float64)*100)
    fmt.Printf("Strategy:          %v\n", metrics["balancer_strategy"])
    fmt.Printf("Plugin Enabled:    %v\n", metrics["enabled"])
    
    fmt.Println("\nConfigured Upstreams:")
    upstreams := metrics["configured_upstreams"].([]string)
    for _, name := range upstreams {
        fmt.Printf("  - %s\n", name)
    }

    fmt.Println("\nUpstream Health:")
    healthStatus := metrics["upstream_health"].(map[string]bool)
    for name, healthy := range healthStatus {
        status := "✗"
        if healthy {
            status = "✓"
        }
        fmt.Printf("  %s %s\n", status, name)
    }
}
```

**输出示例**：
```
=== Plugin Metrics ===
Total Requests:    20
Total Errors:      0
Success Count:     20
Success Rate:      100.00%
Strategy:          weighted
Plugin Enabled:    true

Configured Upstreams:
  - openai
  - anthropic

Upstream Health:
  ✓ openai
  ✓ anthropic
```

**可用指标**：
- `total_requests`: 总请求数
- `total_errors`: 总错误数
- `success_count`: 成功请求数
- `success_rate`: 成功率（0.0-1.0）
- `balancer_strategy`: 当前负载均衡策略
- `upstream_health`: 各上游健康状态
- `configured_upstreams`: 配置的上游列表
- `enabled`: 插件是否启用

---

## 6. 完整集成示例

完整的 llm-gateway-go 集成代码。

```go
package main

import (
    "context"
    "encoding/json"
    "fmt"
    "log"
    "time"

    "github.com/kaixuan/llm-gateway-go/plugin-runtime/c06-provider"
)

func main() {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    // ========== 1. 初始化插件 ==========
    config := map[string]interface{}{
        "strategy": "weighted",
        "upstreams": []map[string]interface{}{
            {
                "name":   "openai",
                "url":    "https://api.openai.com/v1",
                "weight": 3,
            },
            {
                "name":   "anthropic",
                "url":    "https://api.anthropic.com/v1",
                "weight": 2,
            },
            {
                "name":   "backup",
                "url":    "https://api-backup.example.com",
                "weight": 1,
            },
        },
        "health_check": map[string]interface{}{
            "enabled":        true,
            "interval_sec":   30,
            "timeout_ms":     5000,
            "fail_threshold": 3,
        },
    }

    configJSON, _ := json.Marshal(config)
    plugin := c06provider.New()

    if err := plugin.Init(ctx, configJSON); err != nil {
        log.Fatalf("Plugin init failed: %v", err)
    }
    defer plugin.Shutdown(ctx)

    log.Println("✓ Plugin initialized successfully")
    log.Printf("✓ Plugin name: %s", plugin.Name())

    // ========== 2. 启动监控 Goroutine ==========
    go monitorMetrics(plugin)

    // ========== 3. 模拟处理请求 ==========
    log.Println("\n=== Processing Requests ===")
    
    for i := 0; i < 10; i++ {
        req := &c06provider.Request{
            RequestID: fmt.Sprintf("req-%03d", i),
            UserID:    "user-123",
            ModelID:   "gpt-4",
            Prompt:    fmt.Sprintf("Request #%d", i),
        }

        // 执行请求
        modifiedReq, err := plugin.Execute(ctx, req)
        if err != nil {
            log.Printf("✗ Request %d failed: %v", i, err)
            continue
        }

        // 打印结果
        log.Printf("✓ Request %d → %s (URL: %s, Model: %s)",
            i,
            modifiedReq.Metadata["c06_upstream"],
            modifiedReq.Metadata["c06_url"],
            modifiedReq.ModelID,
        )

        // 模拟请求完成后释放连接（仅 least-conn 需要）
        if config["strategy"] == "least-conn" {
            plugin.ReleaseConnection(modifiedReq.Metadata["c06_upstream"])
        }

        time.Sleep(500 * time.Millisecond)
    }

    // ========== 4. 热重载配置 ==========
    log.Println("\n=== Hot Reload Config ===")
    
    newConfig := map[string]interface{}{
        "strategy": "round-robin",
        "upstreams": []map[string]interface{}{
            {"name": "openai", "url": "https://api.openai.com/v1"},
            {"name": "anthropic", "url": "https://api.anthropic.com/v1"},
        },
        "health_check": map[string]interface{}{
            "enabled":      false,
        },
    }

    newConfigJSON, _ := json.Marshal(newConfig)
    if err := plugin.ReloadConfig(ctx, newConfigJSON); err != nil {
        log.Printf("✗ Reload failed: %v", err)
    } else {
        log.Println("✓ Config reloaded successfully")
    }

    // ========== 5. 再处理几个请求 ==========
    log.Println("\n=== After Reload ===")
    for i := 10; i < 15; i++ {
        req := &c06provider.Request{
            RequestID: fmt.Sprintf("req-%03d", i),
            ModelID:   "claude-3",
        }

        modifiedReq, _ := plugin.Execute(ctx, req)
        log.Printf("✓ Request %d → %s", i, modifiedReq.Metadata["c06_upstream"])
        time.Sleep(300 * time.Millisecond)
    }

    // ========== 6. 最终指标 ==========
    log.Println("\n=== Final Metrics ===")
    printDetailedMetrics(plugin)
}

// 监控指标 Goroutine
func monitorMetrics(plugin *c06provider.Plugin) {
    ticker := time.NewTicker(10 * time.Second)
    defer ticker.Stop()

    for range ticker.C {
        metrics := plugin.GetMetrics()
        log.Printf("[Monitor] Requests: %v, Success Rate: %.2f%%",
            metrics["total_requests"],
            metrics["success_rate"].(float64)*100,
        )
    }
}

// 打印详细指标
func printDetailedMetrics(plugin *c06provider.Plugin) {
    metrics := plugin.GetMetrics()

    log.Println("┌─────────────────────────────────────")
    log.Printf("│ Total Requests:    %v", metrics["total_requests"])
    log.Printf("│ Total Errors:      %v", metrics["total_errors"])
    log.Printf("│ Success Count:     %v", metrics["success_count"])
    log.Printf("│ Success Rate:      %.2f%%", metrics["success_rate"].(float64)*100)
    log.Printf("│ Strategy:          %v", metrics["balancer_strategy"])
    log.Printf("│ Enabled:           %v", metrics["enabled"])
    
    upstreams := metrics["configured_upstreams"].([]string)
    log.Println("│")
    log.Println("│ Configured Upstreams:")
    for _, name := range upstreams {
        log.Printf("│   - %s", name)
    }

    if healthMap, ok := metrics["upstream_health"].(map[string]bool); ok && len(healthMap) > 0 {
        log.Println("│")
        log.Println("│ Health Status:")
        for name, healthy := range healthMap {
            status := "✗ Unhealthy"
            if healthy {
                status = "✓ Healthy"
            }
            log.Printf("│   %s: %s", name, status)
        }
    }
    
    log.Println("└─────────────────────────────────────")
}
```

---

## 7. 最佳实践

### 7.1 选择合适的负载均衡策略

| 策略 | 适用场景 | 优点 | 缺点 |
|------|---------|------|------|
| **round-robin** | 上游性能相近，请求耗时相近 | 简单、公平 | 不考虑负载差异 |
| **weighted** | 上游性能不同，需要按容量分配 | 灵活、可调整 | 需要手动配置权重 |
| **least-conn** | 长连接场景，请求耗时差异大 | 自动平衡负载 | 需要手动释放连接 |

### 7.2 健康检查配置建议

```go
// 生产环境推荐配置
"health_check": {
    "enabled": true,
    "interval_sec": 30,      // 30 秒检查一次
    "timeout_ms": 5000,      // 5 秒超时
    "fail_threshold": 3      // 连续失败 3 次才标记为不健康
}

// 开发环境可以禁用
"health_check": {
    "enabled": false
}
```

### 7.3 权重配置原则

```go
// ✓ 好的配置：权重反映实际容量
"upstreams": [
    {"name": "high-perf-cluster", "weight": 5},  // 高性能集群
    {"name": "standard-cluster", "weight": 3},   // 标准集群
    {"name": "backup-cluster", "weight": 1}      // 备份集群
]

// ✗ 避免：权重差异过大
"upstreams": [
    {"name": "main", "weight": 100},
    {"name": "backup", "weight": 1}  // 备份几乎不会被选中
]
```

### 7.4 错误处理

```go
// 总是检查 Execute 返回的错误
modifiedReq, err := plugin.Execute(ctx, req)
if err != nil {
    // 记录日志
    log.Printf("Plugin execution failed: %v", err)
    
    // 降级处理：使用默认上游或返回错误
    return handlePluginFailure(req, err)
}

// 检查健康状态
metrics := plugin.GetMetrics()
healthStatus := metrics["upstream_health"].(map[string]bool)
if allUnhealthy(healthStatus) {
    // 触发告警
    alertAllUpstreamsDown()
}
```

### 7.5 监控和告警

```go
// 定期采集指标
func collectMetrics(plugin *c06provider.Plugin) {
    ticker := time.NewTicker(1 * time.Minute)
    defer ticker.Stop()

    for range ticker.C {
        metrics := plugin.GetMetrics()
        
        // 推送到监控系统（Prometheus/Grafana）
        prometheus.Set("c06_total_requests", metrics["total_requests"])
        prometheus.Set("c06_success_rate", metrics["success_rate"])
        
        // 检查成功率
        successRate := metrics["success_rate"].(float64)
        if successRate < 0.95 {
            alert("C06 plugin success rate below 95%: %.2f%%", successRate*100)
        }
        
        // 检查健康状态
        healthStatus := metrics["upstream_health"].(map[string]bool)
        for name, healthy := range healthStatus {
            if !healthy {
                alert("Upstream %s is unhealthy", name)
            }
        }
    }
}
```

---

## 8. 常见问题 FAQ

### Q1: 如何确保 least-conn 策略正确释放连接？

**A**: 在请求完成后必须调用 `ReleaseConnection()`：

```go
// 获取上游名称
upstream := modifiedReq.Metadata["c06_upstream"]

// 执行实际请求
response, err := sendRequest(modifiedReq)

// 无论成功或失败，都要释放连接
defer plugin.ReleaseConnection(upstream)
```

### Q2: 健康检查失败后多久恢复？

**A**: 健康检查每 `interval_sec` 秒运行一次。一旦上游恢复正常，下次检查时会自动标记为健康。

```go
// 如果 interval_sec = 30，最多 30 秒后恢复
"health_check": {
    "interval_sec": 30
}
```

### Q3: 如何在运行时查看当前配置？

**A**: 通过 `GetMetrics()` 获取：

```go
metrics := plugin.GetMetrics()
fmt.Printf("Current strategy: %s\n", metrics["balancer_strategy"])
fmt.Printf("Upstreams: %v\n", metrics["configured_upstreams"])
```

### Q4: 热重载会丢失正在处理的请求吗？

**A**: 不会。`ReloadConfig()` 是线程安全的，正在执行的请求会继续使用旧配置，新请求使用新配置。

### Q5: 如何禁用插件？

**A**: 调用 `Shutdown()`：

```go
// 优雅关闭插件
plugin.Shutdown(ctx)

// 之后调用 Execute() 会返回原始请求（不做修改）
```

### Q6: 权重为 0 会怎样？

**A**: 权重 ≤ 0 会被自动设置为 1：

```go
// 配置中 weight: 0 或不设置 weight
{"name": "provider-a", "weight": 0}

// 实际运行时会变成
{"name": "provider-a", "weight": 1}
```

### Q7: 如何测试插件？

**A**: 参考 `plugin_test.go`：

```bash
cd plugin-runtime/c06-provider
go test -v
go test -race -v  # 检查并发安全
```

### Q8: 支持动态添加/删除上游吗？

**A**: 是的，使用 `ReloadConfig()`：

```go
// 添加新上游
newConfig := getCurrentConfig()
newConfig.Upstreams = append(newConfig.Upstreams, Upstream{
    Name:   "new-provider",
    URL:    "https://new-api.com",
    Weight: 2,
})

configJSON, _ := json.Marshal(newConfig)
plugin.ReloadConfig(ctx, configJSON)
```

---

## 附录：配置 Schema

```json
{
  "strategy": "round-robin | weighted | least-conn",
  "upstreams": [
    {
      "name": "string (required)",
      "url": "string (required)",
      "weight": "int (optional, weighted 策略使用)"
    }
  ],
  "health_check": {
    "enabled": "bool (required)",
    "interval_sec": "int (optional, 默认 30)",
    "timeout_ms": "int (optional, 默认 5000)",
    "fail_threshold": "int (optional, 默认 3)"
  }
}
```

---

**更新日期**: 2026-12-11  
**文档版本**: v1.0  
**维护者**: LLM Gateway Team
