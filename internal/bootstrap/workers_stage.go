package bootstrap

import "context"

type WorkersStage struct {
	configResult *ConfigResult
	dbResult     *DatabaseResult
}

func NewWorkersStage(configResult *ConfigResult, dbStage *DatabaseStage) *WorkersStage {
	return &WorkersStage{
		configResult: configResult,
		dbResult:     dbStage.Result(),
	}
}

func (s *WorkersStage) Name() string { return "Workers" }

func (s *WorkersStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.3 - 从 main() 提取 workers 初始化逻辑
	return nil
}

func (s *WorkersStage) Cleanup(ctx context.Context) error { return nil }
