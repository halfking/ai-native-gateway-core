package bootstrap

import (
	"context"
	"time"

	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/pkg/logger"
)

// ConfigResult holds all configuration artifacts loaded during ConfigStage.
type ConfigResult struct {
	Config           *config.Config
	SessionTTL       time.Duration
	ConfigFile       string
	StorageRuntime   interface{} // *storageRuntime from cmd/gateway
	PersistentLogger *logger.PersistentLogger
	ConfigStore      *config.Store
	PersistentLogDir string
}

type ConfigStage struct {
	result *ConfigResult
}

func NewConfigStage() *ConfigStage {
	return &ConfigStage{
		result: &ConfigResult{},
	}
}

func (s *ConfigStage) Name() string { return "Config" }

func (s *ConfigStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.1 - 从 cmd/gateway/main_config.go 迁移配置加载逻辑
	// 当前保持空实现，等待实际迁移
	return nil
}

func (s *ConfigStage) Cleanup(ctx context.Context) error { return nil }

// Result returns the loaded configuration artifacts.
func (s *ConfigStage) Result() *ConfigResult {
	return s.result
}
