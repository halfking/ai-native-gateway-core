package bootstrap

import "context"

type ServerStage struct{}

func (s *ServerStage) Name() string { return "Server" }

func (s *ServerStage) Initialize(ctx context.Context) error {
	// TODO: 从 main() 提取 HTTP server 启动逻辑
	return nil
}

func (s *ServerStage) Cleanup(ctx context.Context) error { return nil }
