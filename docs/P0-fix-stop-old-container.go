// P0 修复：安装前停止旧容器
// 位置：installer/cmd/llm-gw-installer/main.go
// 功能：在启动新容器前，检测并停止已运行的旧容器
// 这实现了用户需求："安装同时对旧的应用进行移除"
//
// 本文件是文档性质的代码孤本（真身在 installer/cmd/llm-gw-installer/main.go，
// 其依赖的 logInfo/logWarn/logStep/dockerutil 均定义在 installer 包内）。
// docs/ 是文档目录，孤本不应参与 Go 编译 —— 与同目录
// deployment-integration-example.go 的 //go:build ignore 同款口径。
//go:build ignore
// +build ignore

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// stopOldContainerIfExists 检测并停止已运行的旧容器（若存在）
// 场景：用户重新安装时，旧容器可能仍在占用端口
// 行为：非强制性停止（失败不阻塞主流程），保留容器定义供后续检查
func stopOldContainerIfExists(installDir string) error {
	composePath := filepath.Join(installDir, "compose.yml")
	
	// 检查 compose.yml 是否存在（表示之前有安装过）
	if _, err := os.Stat(composePath); os.IsNotExist(err) {
		// 新安装，没有旧容器
		return nil
	}
	
	// 检查容器是否在运行
	logInfo("检查已安装的容器状态...")
	compose := dockerutil.NewCompose(composePath, "llm-gateway-go", installDir)
	
	// 查询容器状态
	status, err := compose.Status()
	if err != nil {
		// 容器查询失败通常表示 docker 未运行或容器不存在，非致命错误
		logWarn(fmt.Sprintf("无法查询容器状态（非致命）: %v", err))
		return nil
	}
	
	// 检查是否有运行的容器
	if status.IsRunning {
		logStep("预处理", "停止旧容器")
		logInfo(fmt.Sprintf("检测到旧容器已运行 (%d 个), 正在停止...", len(status.RunningContainers)))
		
		// 停止旧容器，但保留数据
		// 参数：logFunc, purge=false（保留数据）
		if err := compose.Down(logInfo, false); err != nil {
			// 停止失败时仍继续（新安装可能会覆盖端口映射）
			logWarn(fmt.Sprintf("停止旧容器失败（非致命，继续安装）: %v", err))
			return nil
		}
		
		logInfo("✅ 旧容器已停止（配置和数据已保留）")
	} else {
		logInfo("✅ 未检测到运行的容器")
	}
	
	return nil
}

// ============ 集成点 ============
// 在 runInstall() 函数中的调用位置：
//
// func runInstall(opts installOpts) error {
//     printBanner()
//     
//     // ★ 新增：在环境检测和配置生成之前停止旧容器
//     if err := stopOldContainerIfExists(installDir); err != nil {
//         logWarn(fmt.Sprintf("预检查失败（非致命）: %v", err))
//         // 继续安装，不阻塞主流程
//     }
//     
//     // 后续的正常安装流程...
//     // 检测环境 → 生成配置 → 拉取镜像 → 启动容器
// }

// ============ 修复效果 ============
// 场景 1：用户首次安装
//   旧容器不存在 → 跳过此步 → 继续安装
//
// 场景 2：用户重新安装（旧容器仍在运行）
//   旧容器存在 → 停止容器（保留数据） → 释放端口 → 继续安装
//   结果：✅ 安装成功（端口不冲突）
//
// 场景 3：旧容器已停止但配置存在
//   旧容器不运行 → 跳过停止步骤 → 检测到 .env 存在 → 复用配置
//   结果：✅ 保留配置重新安装
//
// 场景 4：docker 未运行
//   docker 查询失败 → logWarn 记录 → 继续安装
//   结果：⚠️ 非致命错误（用户可手动处理）

// ============ 修复的不变量 ============
// ✅ 配置保留：compose.Down(false) 仅停止容器，不删除配置
// ✅ 数据保留：db/data, attachments 等数据目录完全保留
// ✅ 安全性：非强制性操作，失败不阻塞主流程
// ✅ 用户体验：自动处理，无需手动干预
