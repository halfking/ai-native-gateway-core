package settings

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
)

// 自动模型故障转移配置
//
// 功能：当指定模型的所有节点不可用时，自动切换到其他可用模型；
// 原模型恢复后自动切回，确保会话任务不中断。
//
// 配置项：
//   AUTO_MODEL_FAILOVER_ENABLED - 总开关，默认启用
//   AUTO_MODEL_FAILOVER_CHECK_INTERVAL - 原模型恢复检查间隔（秒），默认10秒

const (
	// KeyAutoModelFailoverEnabled 自动模型故障转移总开关
	KeyAutoModelFailoverEnabled = "auto_model_failover_enabled"

	// KeyAutoModelFailoverCheckInterval 原模型恢复检查间隔（秒）
	KeyAutoModelFailoverCheckInterval = "auto_model_failover_check_interval"
)

const (
	// DefaultAutoModelFailoverEnabled 默认启用自动故障转移
	DefaultAutoModelFailoverEnabled = true

	// DefaultFailoverCheckInterval 默认每10秒检查一次原模型是否恢复
	DefaultFailoverCheckInterval = 10
)

var (
	autoModelFailoverOnce  sync.Once
	autoModelFailoverCache = struct {
		enabled       bool
		checkInterval int
	}{}
)

// IsAutoModelFailoverEnabled 返回自动模型故障转移是否启用
func IsAutoModelFailoverEnabled() bool {
	autoModelFailoverOnce.Do(func() {
		autoModelFailoverCache.enabled = readBoolEnv(
			"AUTO_MODEL_FAILOVER_ENABLED",
			DefaultAutoModelFailoverEnabled,
		)
		autoModelFailoverCache.checkInterval = readIntEnv(
			"AUTO_MODEL_FAILOVER_CHECK_INTERVAL",
			DefaultFailoverCheckInterval,
		)

		slog.Info("auto_model_failover_config",
			"enabled", autoModelFailoverCache.enabled,
			"check_interval_sec", autoModelFailoverCache.checkInterval,
		)
	})
	return autoModelFailoverCache.enabled
}

// GetFailoverCheckInterval 返回原模型恢复检查间隔（秒）
func GetFailoverCheckInterval() int {
	IsAutoModelFailoverEnabled() // 确保初始化
	return autoModelFailoverCache.checkInterval
}

func readBoolEnv(key string, defaultVal bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return defaultVal
	}
	// "true", "1", "yes", "on" → true
	// "false", "0", "no", "off" → false
	switch strings.ToLower(v) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	default:
		return defaultVal
	}
}

func readIntEnv(key string, defaultVal int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return defaultVal
	}
	var result int
	if _, err := fmt.Sscanf(v, "%d", &result); err != nil {
		return defaultVal
	}
	if result <= 0 {
		return defaultVal
	}
	return result
}
