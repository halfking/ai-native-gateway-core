package bootstrap

import "context"

type ShutdownStage struct{}

func (s *ShutdownStage) Name() string { return "Shutdown" }

func (s *ShutdownStage) Initialize(ctx context.Context) error {
	// TODO: 从 main() 提取优雅关闭逻辑
	return nil
}

func (s *ShutdownStage) Cleanup(ctx context.Context) error { return nil }
