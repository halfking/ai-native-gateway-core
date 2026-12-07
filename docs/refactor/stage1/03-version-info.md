# Stage 1 Bootstrap 重构 — 版本信息分析

## 1. 代码清单

### 1.1 版本信息定义（已独立）

**文件**：`cmd/gateway/version.go`

**代码块**：
```go
// 行 1-109：完整的版本信息模块
package main

// 版本信息 — 统一从 version.json 读取（SSOT）
var (
    versionOnce sync.Once
    vInfo       versionInfoStruct
)

type versionInfoStruct struct {
    Version   string `json:"version"`
    GitTag    string `json:"git_tag"`
    GitSHA    string `json:"git_sha"`
    BuildSeq  int    `json:"build_seq"`
    BuildDate string `json:"build_date"`
    Module    string `json:"module"`
}

func Version() string       // 行 73-76
func GitCommit() string     // 行 79-82
func BuildDate() string     // 行 85-88
func BuildNumber() string   // 行 91-94
func BuildSeqInt() int      // 行 97-100
func FullVersion() string   // 行 103-108
```

**状态**：✅ 已完全独立，无需提取

---

### 1.2 版本信息调用点（main.go）

#### 调用点 1：命令行参数处理

**位置**：`cmd/gateway/main.go:270-284`

```go
// 行 270-284
if len(os.Args) > 1 {
    switch os.Args[1] {
    case "--version", "-v", "version":
        fmt.Printf("llm-gateway-go %s (git %s, build %s, seq %s)\n",
            Version(), GitCommit(), BuildDate(), BuildNumber())
        os.Exit(0)
    }
}
```

**依赖**：
- `os.Args`
- `fmt.Printf()`
- `Version()`, `GitCommit()`, `BuildDate()`, `BuildNumber()`

**Bootstrap 职责**：✅ 属于启动参数处理，应保留在 bootstrap 包

---

#### 调用点 2：Capabilities Handler

**位置**：`cmd/gateway/main.go:6892`

```go
// 行 6892
mux.Handle("/api/v2/capabilities", NewCapabilitiesHandler(Version(), cfg.Listen))
```

**依赖**：
- `Version()` — 传递当前网关版本

**Bootstrap 职责**：❌ 属于 HTTP 路由注册，不属于 bootstrap

---

#### 调用点 3：Plugin Installer

**位置**：`cmd/gateway/main.go:7241`

```go
// 行 7235-7241
catalogClient := pluginruntime.NewMaintainCatalogClient(
    maintainURL, runtime.GOOS, runtime.GOARCH, Version(),
)
```

**依赖**：
- `Version()` — 传递当前网关版本用于插件目录查询

**Bootstrap 职责**：❌ 属于插件系统初始化，不属于 bootstrap

---

#### 调用点 4：根路径 JSON 响应

**位置**：`cmd/gateway/main.go:8030-8043`

```go
// 行 8030-8043
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
    if r.URL.Path == "/" {
        w.Header().Set("Content-Type", "application/json")
        w.WriteHeader(http.StatusOK)
        w.Write([]byte(fmt.Sprintf(
            `{"service":"llm-gateway-go","version":"%s","git_sha":"%s","build_seq":"%s"}`,
            Version(), GitCommit(), BuildNumber())))
        return
    }
    http.NotFound(w, r)
})
```

**依赖**：
- `Version()`, `GitCommit()`, `BuildNumber()`

**Bootstrap 职责**：❌ 属于 HTTP 路由注册，不属于 bootstrap

---

## 2. 提取方案

### 2.1 目标结构

**现状**：
```
cmd/gateway/
├── version.go          # ✅ 已独立，无需移动
└── main.go             # 包含版本信息打印逻辑
```

**目标**（Stage 1 后）：
```
cmd/gateway/
├── version.go          # 保持不变
├── bootstrap/
│   └── version.go      # 新增：PrintVersionInfo()
└── main.go             # 调用 bootstrap.PrintVersionInfo()
```

---

### 2.2 提取内容

#### 文件 1：`cmd/gateway/bootstrap/version.go`

**职责**：封装版本信息打印逻辑

```go
package bootstrap

import (
    "fmt"
    "os"
)

// PrintVersionInfo 打印版本信息并退出（响应 --version/-v/version 参数）。
//
// 格式：llm-gateway-go <version> (git <sha>, build <date>, seq <seq>)
//
// 示例：
//   llm-gateway-go 2.4.1 (git e0e9e1e2, build 20260714, seq 1001)
func PrintVersionInfo(version, gitCommit, buildDate, buildNumber string) {
    fmt.Printf("llm-gateway-go %s (git %s, build %s, seq %s)\n",
        version, gitCommit, buildDate, buildNumber)
    os.Exit(0)
}
```

**依赖**：
- 标准库：`fmt`, `os`
- 参数传入：不直接依赖 `cmd/gateway` 包的 Version() 函数

**优点**：
1. ✅ 可测试（通过参数注入，不依赖全局状态）
2. ✅ 职责单一（只负责格式化输出）
3. ✅ 可复用（其他 cmd 也可以用）

---

#### 修改：`cmd/gateway/main.go`

**修改前**（行 270-284）：
```go
if len(os.Args) > 1 {
    switch os.Args[1] {
    case "--version", "-v", "version":
        fmt.Printf("llm-gateway-go %s (git %s, build %s, seq %s)\n",
            Version(), GitCommit(), BuildDate(), BuildNumber())
        os.Exit(0)
    }
}
```

**修改后**：
```go
if len(os.Args) > 1 {
    switch os.Args[1] {
    case "--version", "-v", "version":
        bootstrap.PrintVersionInfo(
            Version(), GitCommit(), BuildDate(), BuildNumber(),
        )
    }
}
```

**变更点**：
1. 移除 `fmt.Printf()` 和 `os.Exit(0)`
2. 调用 `bootstrap.PrintVersionInfo()`
3. 参数从 `cmd/gateway` 包的函数获取

---

## 3. 函数签名

### 3.1 新增函数

```go
// PrintVersionInfo 打印版本信息并退出。
//
// 参数：
//   version     - 语义化版本号（如 "2.4.1"）
//   gitCommit   - Git 短 SHA（如 "e0e9e1e2"）
//   buildDate   - 构建日期 YYYYMMDD（如 "20260714"）
//   buildNumber - 构建序号（如 "1001"）
//
// 输出格式：
//   llm-gateway-go <version> (git <sha>, build <date>, seq <seq>)
//
// 副作用：
//   调用 os.Exit(0) 退出程序
func PrintVersionInfo(version, gitCommit, buildDate, buildNumber string)
```

---

### 3.2 现有函数（保持不变）

```go
// cmd/gateway/version.go
func Version() string       // 返回版本号（如 "2.4.1"）
func GitCommit() string     // 返回 Git 短 SHA（如 "e0e9e1e2"）
func BuildDate() string     // 返回构建日期 YYYYMMDD（如 "20260714"）
func BuildNumber() string   // 返回构建序号字符串（如 "1001"）
func BuildSeqInt() int      // 返回构建序号整数（如 1001）
func FullVersion() string   // 返回完整版本字符串（如 "2.4.1-e0e9e1e2-20260714-1001"）
```

---

## 4. 单测方案

### 4.1 文件：`cmd/gateway/bootstrap/version_test.go`

```go
package bootstrap

import (
    "os"
    "os/exec"
    "strings"
    "testing"
)

// TestPrintVersionInfo_Output 测试版本信息输出格式。
//
// 由于 PrintVersionInfo() 调用 os.Exit(0)，无法在同一进程内测试，
// 需要用子进程模式测试。
func TestPrintVersionInfo_Output(t *testing.T) {
    // 子进程模式：设置环境变量标记
    if os.Getenv("TEST_PRINT_VERSION") == "1" {
        PrintVersionInfo("2.4.1", "e0e9e1e2", "20260714", "1001")
        return
    }

    // 父进程：启动子进程并捕获输出
    cmd := exec.Command(os.Args[0], "-test.run=TestPrintVersionInfo_Output")
    cmd.Env = append(os.Environ(), "TEST_PRINT_VERSION=1")
    
    output, err := cmd.CombinedOutput()
    if err != nil {
        // os.Exit(0) 会导致子进程返回 exit code 0，不应报错
        if exitErr, ok := err.(*exec.ExitError); ok {
            if exitErr.ExitCode() != 0 {
                t.Fatalf("unexpected exit code: %d", exitErr.ExitCode())
            }
        }
    }

    got := strings.TrimSpace(string(output))
    want := "llm-gateway-go 2.4.1 (git e0e9e1e2, build 20260714, seq 1001)"
    
    if got != want {
        t.Errorf("output mismatch\ngot:  %q\nwant: %q", got, want)
    }
}

// TestPrintVersionInfo_ExitCode 测试 PrintVersionInfo() 正确退出。
func TestPrintVersionInfo_ExitCode(t *testing.T) {
    if os.Getenv("TEST_EXIT_CODE") == "1" {
        PrintVersionInfo("dev", "unknown", "unknown", "0")
        return
    }

    cmd := exec.Command(os.Args[0], "-test.run=TestPrintVersionInfo_ExitCode")
    cmd.Env = append(os.Environ(), "TEST_EXIT_CODE=1")
    
    err := cmd.Run()
    if err != nil {
        if exitErr, ok := err.(*exec.ExitError); ok {
            if exitErr.ExitCode() != 0 {
                t.Errorf("expected exit code 0, got %d", exitErr.ExitCode())
            }
        } else {
            t.Fatalf("unexpected error: %v", err)
        }
    }
}
```

---

### 4.2 测试策略

由于 `PrintVersionInfo()` 调用 `os.Exit(0)`，无法在同一进程内测试，采用**子进程测试模式**：

1. **父进程**：启动子进程，设置环境变量标记
2. **子进程**：检测环境变量，调用 `PrintVersionInfo()`
3. **父进程**：捕获子进程输出，验证格式和退出码

**优点**：
- ✅ 真实测试 `os.Exit(0)` 行为
- ✅ 验证输出格式
- ✅ 验证退出码

**局限**：
- ⚠️ 测试速度较慢（启动子进程）
- ⚠️ 覆盖率工具可能无法统计子进程代码

---

### 4.3 替代方案：依赖注入

如果不希望测试依赖子进程，可以将 `os.Exit()` 抽象为可注入的依赖：

```go
// 生产代码
var exitFunc = os.Exit

func PrintVersionInfo(version, gitCommit, buildDate, buildNumber string) {
    fmt.Printf("llm-gateway-go %s (git %s, build %s, seq %s)\n",
        version, gitCommit, buildDate, buildNumber)
    exitFunc(0)
}

// 测试代码
func TestPrintVersionInfo(t *testing.T) {
    // 替换 exitFunc 为 mock
    exitCalled := false
    exitFunc = func(code int) {
        exitCalled = true
        if code != 0 {
            t.Errorf("expected exit code 0, got %d", code)
        }
    }
    defer func() { exitFunc = os.Exit }() // 恢复

    // 捕获标准输出
    // ... 测试代码 ...
}
```

**推荐**：先用子进程模式实现，如果测试速度成为瓶颈，再考虑依赖注入。

---

## 5. Stage 1 执行计划

### 5.1 步骤

1. ✅ **分析完成**（本文档）
2. ⏳ **创建 bootstrap 包**：`mkdir -p cmd/gateway/bootstrap`
3. ⏳ **写入 version.go**：`cmd/gateway/bootstrap/version.go`
4. ⏳ **写入 version_test.go**：`cmd/gateway/bootstrap/version_test.go`
5. ⏳ **修改 main.go**：替换版本信息打印逻辑
6. ⏳ **运行单测**：`go test ./cmd/gateway/bootstrap/...`
7. ⏳ **验证功能**：`go run ./cmd/gateway --version`

---

### 5.2 验证标准

#### 功能验证

```bash
# 1. 编译通过
go build ./cmd/gateway

# 2. --version 输出正确
./cmd/gateway/gateway --version
# 预期输出：llm-gateway-go 2.4.1 (git e0e9e1e2, build 20260714, seq 1001)

# 3. -v 输出正确
./cmd/gateway/gateway -v
# 预期输出：同上

# 4. version 输出正确
./cmd/gateway/gateway version
# 预期输出：同上
```

#### 单测验证

```bash
# 1. 单测通过
go test ./cmd/gateway/bootstrap/... -v

# 2. 覆盖率 > 80%
go test ./cmd/gateway/bootstrap/... -cover
# 预期输出：coverage: 100.0% of statements
```

---

## 6. 风险与依赖

### 6.1 风险

| 风险 | 影响 | 缓解措施 |
|------|------|----------|
| `os.Exit(0)` 导致单测难写 | 测试覆盖率可能不达标 | 使用子进程测试模式 |
| `bootstrap` 包路径变化 | import 路径需要更新 | 仅在 main.go 中 import，影响范围小 |
| 版本信息格式变化 | 下游依赖可能受影响 | 保持现有格式不变，仅封装逻辑 |

### 6.2 依赖

| 依赖项 | 状态 | 说明 |
|--------|------|------|
| `cmd/gateway/version.go` | ✅ 已存在 | 无需修改，直接复用 |
| `cmd/gateway/bootstrap/` 目录 | ❌ 不存在 | 需要创建 |
| Go 标准库 `fmt`, `os` | ✅ 可用 | 无额外依赖 |

---

## 7. 总结

### 7.1 核心发现

1. ✅ **版本信息模块已独立**：`cmd/gateway/version.go` 已经是独立模块，无需提取
2. ⏳ **命令行参数处理可提取**：`--version` 参数处理逻辑可封装为 `PrintVersionInfo()`
3. ✅ **调用点清晰**：main.go 中 4 个调用点，只有 1 个属于 bootstrap 职责

### 7.2 提取价值

| 维度 | 价值 |
|------|------|
| **可测试性** | ⭐⭐⭐⭐ 通过参数注入，PrintVersionInfo() 可测试 |
| **可复用性** | ⭐⭐⭐ 其他 cmd（如 cmd/cli）可复用 |
| **职责分离** | ⭐⭐⭐⭐ 版本信息打印逻辑与 main.go 解耦 |
| **代码量** | ⭐⭐ 提取代码量较小（约 10 行） |

### 7.3 下一步

1. 执行 Stage 1 计划（见 5.1）
2. 完成后进入 Stage 2（配置加载提取）

---

**文档版本**：v1.0  
**生成时间**：2026-12-08  
**生成者**：龙王（Orca Bot Agent）  
**状态**：✅ 分析完成，等待执行
