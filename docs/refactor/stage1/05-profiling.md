# Stage 1 Bootstrap 重构 - 性能分析 (Profiling)

## 状态：✅ 已完成

## 摘要

性能分析（pprof）相关代码**已在 Phase 5 micro-extraction Round 3 完成提取**，当前实现为 **HTTP pprof 服务器**，通过环境变量 `LLM_GATEWAY_PPROF_LISTEN` 可选启用。

## 1. 代码清单

### 1.1 已提取文件

| 文件 | 行数 | 职责 |
|------|------|------|
| `cmd/gateway/main_pprof_server.go` | 62 | setupPprofServer 入口函数 |
| `cmd/gateway/pprof_server.go` | 38 | newPprofServer 实现 + loopback 校验 |

### 1.2 main.go 调用点

```go
// cmd/gateway/main.go:8862
pprofSrv := setupPprofServer(resourceMonitor, persistentLogger)

// cmd/gateway/main.go:9033-9035 (shutdown 序列)
if pprofSrv != nil {
    if err := pprofSrv.Shutdown(shutdownCtx); err != nil {
        slog.Error("pprof diagnostic server shutdown error", "error", err)
    }
}
```

## 2. 现有实现架构

### 2.1 函数签名

```go
// main_pprof_server.go:34-37
func setupPprofServer(
    resourceMonitor *monitor.ResourceMonitor,
    persistentLogger *logger.PersistentLogger,
) *http.Server

// pprof_server.go:14
func newPprofServer(addr string) (*http.Server, bool)

// pprof_server.go:30
func isLoopbackListenAddr(addr string) bool
```

### 2.2 配置来源

- **环境变量**：`LLM_GATEWAY_PPROF_LISTEN`（可选）
- **安全约束**：**必须**是 loopback 地址（`localhost` / `127.0.0.1` / `::1`），否则 fail-fast `os.Exit(2)`

### 2.3 暴露的 endpoints

```go
// pprof_server.go:19-26
/debug/pprof/           - pprof.Index
/debug/pprof/cmdline    - pprof.Cmdline
/debug/pprof/profile    - pprof.Profile (CPU profiling)
/debug/pprof/symbol     - pprof.Symbol
/debug/pprof/trace      - pprof.Trace
/debug/pprof/allocs
/debug/pprof/block
/debug/pprof/goroutine
/debug/pprof/heap
/debug/pprof/mutex
/debug/pprof/threadcreate
```

## 3. 缺失功能分析

### 3.1 文件级 Profiling（未实现）

当前实现**仅提供 HTTP 端点**，不支持自动写入 profile 文件到磁盘：

| 功能 | 状态 | 说明 |
|------|------|------|
| CPU profiling (cpu.profile) | ❌ 未实现 | 需手动 `curl http://localhost:6060/debug/pprof/profile?seconds=30 > cpu.profile` |
| Memory profiling (mem.profile) | ❌ 未实现 | 需手动 `curl http://localhost:6060/debug/pprof/heap > mem.profile` |
| `runtime.SetBlockProfileRate` | ❌ 未设置 | block profile 默认关闭，需显式启用 |
| `runtime.SetMutexProfileFraction` | ❌ 未设置 | mutex profile 默认关闭，需显式启用 |

### 3.2 自动化场景缺失

```go
// 以下场景当前不支持（需手动触发）：
// 1. 启动时自动记录 30s CPU profile
// 2. 定时采样 heap profile（如每小时）
// 3. 收到 SIGUSR1 信号时 dump profile
// 4. 资源告警时自动触发 profiling
```

## 4. 重构结论

### 4.1 当前状态

✅ **pprof HTTP 服务器提取已完成**：
- 代码已模块化（2 个独立文件）
- 安全性已保障（loopback-only + fail-fast）
- 生命周期已对接（启动 + graceful shutdown）

### 4.2 无需进一步提取

**理由**：
1. 代码已从 `main()` 提取到独立文件
2. 职责单一（setupPprofServer 只负责可选启用 HTTP pprof 服务器）
3. 依赖注入清晰（resourceMonitor + persistentLogger 用于 fail-fast）

### 4.3 建议补充（可选，非 Stage 1 范畴）

如需文件级 profiling，建议 **Stage 2** 新增 `cmd/gateway/bootstrap/profiling.go`：

```go
package bootstrap

import (
    "os"
    "runtime"
    "runtime/pprof"
)

// SetupProfiling enables runtime profiling and optionally writes profile files.
//
// Environment variables:
//   - LLM_GATEWAY_CPU_PROFILE: path to cpu.profile (empty = disabled)
//   - LLM_GATEWAY_MEM_PROFILE: path to mem.profile (empty = disabled)
//   - LLM_GATEWAY_BLOCK_PROFILE_RATE: block profile rate (default 0 = disabled)
//   - LLM_GATEWAY_MUTEX_PROFILE_FRACTION: mutex profile fraction (default 0 = disabled)
//
// Returns:
//   - cleanup function (must defer at main exit)
//   - error on failure
func SetupProfiling() (func(), error) {
    // 1. SetBlockProfileRate
    if rate := os.Getenv("LLM_GATEWAY_BLOCK_PROFILE_RATE"); rate != "" {
        // parse and runtime.SetBlockProfileRate(...)
    }

    // 2. SetMutexProfileFraction
    if frac := os.Getenv("LLM_GATEWAY_MUTEX_PROFILE_FRACTION"); frac != "" {
        // parse and runtime.SetMutexProfileFraction(...)
    }

    // 3. CPU profiling
    var cpuFile *os.File
    if path := os.Getenv("LLM_GATEWAY_CPU_PROFILE"); path != "" {
        // pprof.StartCPUProfile(cpuFile)
    }

    // 4. Return cleanup function
    return func() {
        if cpuFile != nil {
            pprof.StopCPUProfile()
            cpuFile.Close()
        }
        if memPath := os.Getenv("LLM_GATEWAY_MEM_PROFILE"); memPath != "" {
            // write heap profile
        }
    }, nil
}
```

## 5. 单测方案（已存在）

当前文件 **未提供单测**，但可补充：

```go
// cmd/gateway/pprof_server_test.go
package main

import "testing"

func TestIsLoopbackListenAddr(t *testing.T) {
    tests := []struct {
        addr string
        want bool
    }{
        {"localhost:6060", true},
        {"127.0.0.1:6060", true},
        {"[::1]:6060", true},
        {"0.0.0.0:6060", false},
        {"192.168.1.1:6060", false},
        {"invalid", false},
    }
    for _, tt := range tests {
        t.Run(tt.addr, func(t *testing.T) {
            if got := isLoopbackListenAddr(tt.addr); got != tt.want {
                t.Errorf("isLoopbackListenAddr(%q) = %v, want %v", tt.addr, got, tt.want)
            }
        })
    }
}

func TestNewPprofServer(t *testing.T) {
    // Test loopback addresses succeed
    srv, ok := newPprofServer("localhost:6060")
    if !ok || srv == nil {
        t.Error("expected loopback address to succeed")
    }

    // Test non-loopback addresses fail
    srv, ok = newPprofServer("0.0.0.0:6060")
    if ok || srv != nil {
        t.Error("expected non-loopback address to fail")
    }
}
```

## 6. 迁移检查清单

- [x] pprof HTTP 服务器提取完成
- [x] loopback 校验实现
- [x] fail-fast 机制实现
- [x] graceful shutdown 对接
- [ ] 文件级 profiling（可选，Stage 2）
- [ ] runtime profile rate 设置（可选，Stage 2）
- [ ] 单元测试覆盖（建议补充）

## 7. 参考资料

- **已完成的提取**：Phase 5 micro-extraction Round 3
- **现有文件**：
  - `cmd/gateway/main_pprof_server.go`
  - `cmd/gateway/pprof_server.go`
- **Go 官方文档**：https://pkg.go.dev/net/http/pprof
- **profiling 最佳实践**：https://go.dev/blog/pprof

---

**结论**：pprof 相关代码**无需进一步提取**，Stage 1 重构中该部分**已完成**。
