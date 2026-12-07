package bootstrap

import (
	"context"
	"net/http"
)

type RoutingStage struct {
	configResult *ConfigResult
	dbResult     *DatabaseResult
	workersStage *WorkersStage
	handler      http.Handler
}

func NewRoutingStage(configResult *ConfigResult, dbStage *DatabaseStage, workersStage *WorkersStage) *RoutingStage {
	return &RoutingStage{
		configResult: configResult,
		dbResult:     dbStage.Result(),
		workersStage: workersStage,
	}
}

func (s *RoutingStage) Name() string { return "Routing" }

func (s *RoutingStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.4 - 从 main() 提取路由初始化逻辑
	return nil
}

func (s *RoutingStage) Cleanup(ctx context.Context) error { return nil }

// Handler returns the initialized HTTP handler.
func (s *RoutingStage) Handler() http.Handler {
	return s.handler
}
