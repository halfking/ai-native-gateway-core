package bootstrap

import "context"

type DatabaseStage struct{}

func (s *DatabaseStage) Name() string { return "Database" }

func (s *DatabaseStage) Initialize(ctx context.Context) error {
	// TODO: 从 main() 提取数据库初始化逻辑
	return nil
}

func (s *DatabaseStage) Cleanup(ctx context.Context) error { return nil }
