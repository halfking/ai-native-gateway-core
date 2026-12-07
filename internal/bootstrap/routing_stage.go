package bootstrap

import "context"

type RoutingStage struct{}

func (s *RoutingStage) Name() string { return "Routing" }

func (s *RoutingStage) Initialize(ctx context.Context) error {
	// TODO: 从 main() 提取路由初始化逻辑
	return nil
}

func (s *RoutingStage) Cleanup(ctx context.Context) error { return nil }
