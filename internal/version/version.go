package version

import (
	"encoding/json"
	"os"
	"sync"
)

// VersionInfo 表示版本信息
type VersionInfo struct {
	Version   string `json:"version"`
	GitTag    string `json:"git_tag"`
	GitSha    string `json:"git_sha"`
	BuildSeq  int    `json:"build_seq"`
	BuildDate string `json:"build_date"`
	Module    string `json:"module"`
}

var (
	// versionInfo 缓存已加载的版本信息
	versionInfo *VersionInfo
	// mu 保护 versionInfo 的并发访问
	mu sync.RWMutex
)

// Load 从指定路径加载 version.json 文件
// 加载成功后，版本信息会被缓存在内存中
func Load(path string) error {
	// 读取文件
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	// 解析 JSON
	var info VersionInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return err
	}

	// 缓存到内存
	mu.Lock()
	versionInfo = &info
	mu.Unlock()

	return nil
}

// Get 返回已加载的版本信息
// 如果尚未调用 Load，返回 nil
func Get() *VersionInfo {
	mu.RLock()
	defer mu.RUnlock()
	return versionInfo
}

// GetVersion 返回版本字符串
// 如果尚未调用 Load，返回空字符串
func GetVersion() string {
	mu.RLock()
	defer mu.RUnlock()

	if versionInfo == nil {
		return ""
	}
	return versionInfo.Version
}

// reset 重置缓存的版本信息（仅用于测试）
func reset() {
	mu.Lock()
	versionInfo = nil
	mu.Unlock()
}
