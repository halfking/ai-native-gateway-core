package bootstrap

import "context"

type WorkersStage struct{}

func (s *WorkersStage) Name() string { return "Workers" }

func (s *WorkersStage) Initialize(ctx context.Context) error {
	// TODO: 从 main() 提取 workers 初始化逻辑
	return nil
}

func (s *WorkersStage) Cleanup(ctx context.Context) error { return nil }
