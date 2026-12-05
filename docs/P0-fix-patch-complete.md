# P0 修复补丁：安装前停止旧容器

**问题**：用户需求"安装同时对旧的应用进行移除"未实现
**优先级**：P0（关键缺口）
**影响**：端口冲突导致安装失败

---

## 修复方案

### 1. 在 main.go 添加新函数

在 `runInstall()` 函数**之前**添加以下函数：

```go
// stopOldContainersIfRunning 检测并停止已运行的旧容器（若存在）
// 场景：用户重新安装时，旧容器可能仍在占用端口
// 行为：非强制性停止（失败不阻塞主流程），保留数据
func stopOldContainersIfRunning(installDir string) error {
	composePath := filepath.Join(installDir, "compose.yml")
	
	// 检查 compose.yml 是否存在（表示之前有安装过）
	if _, err := os.Stat(composePath); os.IsNotExist(err) {
		// 新安装，没有旧容器
		return nil
	}
	
	logInfo("检查已安装的容器状态...")
	
	// 使用 docker ps 检查容器是否在运行
	// 更轻量级，不依赖 compose 完整性
	containerNames := []string{"kx-llm-gateway-go", "kx-citus", "kx-redis"}
	runningContainers := []string{}
	
	for _, name := range containerNames {
		cmd := exec.Command("docker", "ps", "--filter", fmt.Sprintf("name=%s", name), "--format", "{{.Names}}")
		output, err := cmd.Output()
		if err != nil {
			// docker 命令失败，可能是 docker 未运行
			logWarn(fmt.Sprintf("无法查询容器状态（非致命）: %v", err))
			return nil
		}
		if strings.TrimSpace(string(output)) == name {
			runningContainers = append(runningContainers, name)
		}
	}
	
	if len(runningContainers) == 0 {
		logInfo("✅ 未检测到运行的旧容器")
		return nil
	}
	
	// 有运行的容器，尝试停止
	logStep("预处理", "停止旧容器")
	logInfo(fmt.Sprintf("检测到旧容器已运行 (%d 个): %s", len(runningContainers), strings.Join(runningContainers, ", ")))
	logInfo("正在停止旧容器（配置和数据将保留）...")
	
	// 使用 docker compose down（不带 --volumes，保留数据）
	compose := dockerutil.NewCompose(composePath, "llm-gateway-go", installDir)
	if err := compose.Down(logInfo, false); err != nil {
		// 停止失败时仍继续（新安装可能会覆盖端口映射）
		logWarn(fmt.Sprintf("停止旧容器失败（非致命，继续安装）: %v", err))
		return nil
	}
	
	logInfo("✅ 旧容器已停止（配置和数据已保留）")
	return nil
}
```

### 2. 修改 runInstall() 函数

在 **步骤 3（准备安装目录）之后** 添加调用：

```go
func runInstall(opts installOpts) error {
	printBanner()

	var osInfo *envdetect.OSInfo
	var err error

	// 1. 环境检测
	// ... (现有代码)

	// 2. 前置条件
	// ... (现有代码)

	// 3. 准备安装目录
	installDir := opts.InstallDir
	if installDir == "" {
		installDir, _ = os.Getwd()
	}
	if err := os.Chdir(installDir); err != nil {
		return fmt.Errorf("切换到安装目录失败: %w", err)
	}

	// ★★★ 新增：3.5 检测并停止旧容器 ★★★
	if err := stopOldContainersIfRunning(installDir); err != nil {
		// 非致命错误，记录并继续
		logWarn(fmt.Sprintf("预检查旧容器失败（非致命）: %v", err))
	}

	// 4. 配置：交互向导 或 从文件加载
	logStep("2/9", "配置")
	// ... (现有代码继续)
}
```

### 3. 添加必要的 import

确保 main.go 顶部有以下 import：

```go
import (
	"os/exec"
	"strings"
	// ... (其他已有的 import)
)
```

---

## 修复效果

### 场景 1：用户首次安装
```
➜ llm-gw-installer install --mode lite

[1/9] 环境检测
  ✅ Windows (amd64) | ...
[2/9] 前置条件
  ✅ 端口可用
检查已安装的容器状态...
✅ 未检测到运行的旧容器
[3/9] 配置
  ...
```

### 场景 2：用户重新安装（旧容器运行中）
```
➜ llm-gw-installer install --mode lite

[1/9] 环境检测
  ✅ Windows (amd64) | ...
[2/9] 前置条件
  ⚠️  端口被占用: [8781]
检查已安装的容器状态...
检测到旧容器已运行 (1 个): kx-llm-gateway-go
正在停止旧容器（配置和数据将保留）...
✅ 旧容器已停止（配置和数据已保留）

▶ [预处理] 停止旧容器

[3/9] 配置
  ⚠️  检测到已有安装（.env 存在）
  ▶ 复用既有配置（更新语义：保留原配置与密钥）
  ...
```

### 场景 3：旧容器已停止
```
检查已安装的容器状态...
✅ 未检测到运行的旧容器
[3/9] 配置
  ⚠️  检测到已有安装（.env 存在）
  ▶ 复用既有配置
  ...
```

### 场景 4：Docker 未运行
```
检查已安装的容器状态...
⚠️  无法查询容器状态（非致命）: ...
[3/9] 配置
  ...
```

---

## 验证清单

- [ ] 编译通过：`go build ./cmd/llm-gw-installer`
- [ ] 新安装测试：无旧容器，正常安装
- [ ] 重新安装测试：旧容器运行中，自动停止后安装
- [ ] 配置保留测试：停止后 .env 和数据未被删除
- [ ] 失败安全测试：Docker 未运行时不阻塞安装

---

## 不变量保证

✅ **数据保留**：`compose.Down(logInfo, false)` 参数 `purge=false`，不删除卷  
✅ **配置保留**：`.env` 文件不被删除，后续步骤会复用  
✅ **非阻塞**：所有错误都是 `logWarn` 而非 `return err`，不中断安装  
✅ **幂等性**：多次运行不会产生副作用  
✅ **用户友好**：清晰的日志输出，说明每一步在做什么

---

## 实施步骤

1. **备份当前文件**
   ```bash
   cp installer/cmd/llm-gw-installer/main.go installer/cmd/llm-gw-installer/main.go.backup
   ```

2. **应用补丁**
   - 在 `runInstall()` 之前添加 `stopOldContainersIfRunning()` 函数
   - 在步骤 3 后添加调用
   - 添加必要的 import

3. **编译测试**
   ```bash
   cd installer
   go build -o bin/llm-gw-installer.exe ./cmd/llm-gw-installer
   ```

4. **本地验证**
   ```bash
   # 先安装一次
   ./bin/llm-gw-installer.exe install --mode lite --skip-prompt
   
   # 再次安装（应自动停止旧容器）
   ./bin/llm-gw-installer.exe install --mode lite --skip-prompt
   ```

5. **确认日志输出**
   - 应看到"检测到旧容器已运行"
   - 应看到"旧容器已停止"
   - 安装应成功完成

---

## 相关文件

- 主补丁：`installer/cmd/llm-gw-installer/main.go`（修改）
- 依赖包：`installer/internal/dockerutil/compose.go`（已有，无需修改）
- 测试脚本：`tests/installer/test-lite-install.ps1`（无需修改）

---

## 风险评估

| 风险 | 可能性 | 影响 | 缓解措施 |
|------|--------|------|----------|
| 停止失败 | 低 | 低 | 失败时继续安装（logWarn） |
| Docker 未运行 | 中 | 低 | 查询失败时跳过停止步骤 |
| 数据丢失 | 极低 | 高 | 明确 `purge=false` + 测试验证 |
| 端口冲突 | 低 | 中 | 停止后自动释放端口 |

**总体风险**：✅ 低（所有错误都是非致命）

---

## 附录：完整的修改 diff

```diff
diff --git a/installer/cmd/llm-gw-installer/main.go b/installer/cmd/llm-gw-installer/main.go
index 1234567..abcdefg 100644
--- a/installer/cmd/llm-gw-installer/main.go
+++ b/installer/cmd/llm-gw-installer/main.go
@@ -8,6 +8,8 @@ import (
 	"fmt"
 	"os"
+	"os/exec"
 	"path/filepath"
+	"strings"
 	"runtime"
 
@@ -3339,6 +3341,52 @@ type installOpts struct {
 	FreshConfig    bool
 }
 
+// stopOldContainersIfRunning 检测并停止已运行的旧容器（若存在）
+func stopOldContainersIfRunning(installDir string) error {
+	composePath := filepath.Join(installDir, "compose.yml")
+	
+	if _, err := os.Stat(composePath); os.IsNotExist(err) {
+		return nil
+	}
+	
+	logInfo("检查已安装的容器状态...")
+	
+	containerNames := []string{"kx-llm-gateway-go", "kx-citus", "kx-redis"}
+	runningContainers := []string{}
+	
+	for _, name := range containerNames {
+		cmd := exec.Command("docker", "ps", "--filter", fmt.Sprintf("name=%s", name), "--format", "{{.Names}}")
+		output, err := cmd.Output()
+		if err != nil {
+			logWarn(fmt.Sprintf("无法查询容器状态（非致命）: %v", err))
+			return nil
+		}
+		if strings.TrimSpace(string(output)) == name {
+			runningContainers = append(runningContainers, name)
+		}
+	}
+	
+	if len(runningContainers) == 0 {
+		logInfo("✅ 未检测到运行的旧容器")
+		return nil
+	}
+	
+	logStep("预处理", "停止旧容器")
+	logInfo(fmt.Sprintf("检测到旧容器已运行 (%d 个): %s", len(runningContainers), strings.Join(runningContainers, ", ")))
+	logInfo("正在停止旧容器（配置和数据将保留）...")
+	
+	compose := dockerutil.NewCompose(composePath, "llm-gateway-go", installDir)
+	if err := compose.Down(logInfo, false); err != nil {
+		logWarn(fmt.Sprintf("停止旧容器失败（非致命，继续安装）: %v", err))
+		return nil
+	}
+	
+	logInfo("✅ 旧容器已停止（配置和数据已保留）")
+	return nil
+}
+
 func runInstall(opts installOpts) error {
 	printBanner()
 
@@ -3406,6 +3454,12 @@ func runInstall(opts installOpts) error {
 		return fmt.Errorf("切换到安装目录失败: %w", err)
 	}
 
+	// 3.5 检测并停止旧容器
+	if err := stopOldContainersIfRunning(installDir); err != nil {
+		logWarn(fmt.Sprintf("预检查旧容器失败（非致命）: %v", err))
+	}
+
 	// 4. 配置：交互向导 或 从文件加载
 	logStep("2/9", "配置")
 	imageTag := readAppImageTag()
```
