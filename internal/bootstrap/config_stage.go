package bootstrap

import "context"

type ConfigStage struct{}

func (s *ConfigStage) Name() string { return "Config" }

func (s *ConfigStage) Initialize(ctx context.Context) error {
	// TODO: 从 main() 提取配置加载逻辑
	return nil
}

func (s *ConfigStage) Cleanup(ctx context.Context) error { return nil }
