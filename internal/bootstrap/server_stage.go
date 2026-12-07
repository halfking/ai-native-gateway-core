package bootstrap

import (
	"context"
	"net/http"
)

type ServerStage struct {
	configResult *ConfigResult
	routingStage *RoutingStage
	server       *http.Server
}

func NewServerStage(configResult *ConfigResult, routingStage *RoutingStage) *ServerStage {
	return &ServerStage{
		configResult: configResult,
		routingStage: routingStage,
	}
}

func (s *ServerStage) Name() string { return "Server" }

func (s *ServerStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.5 - 从 main() 提取 HTTP server 启动逻辑
	return nil
}

func (s *ServerStage) Cleanup(ctx context.Context) error {
	if s.server != nil {
		return s.server.Shutdown(ctx)
	}
	return nil
}

// Server returns the HTTP server instance.
func (s *ServerStage) Server() *http.Server {
	return s.server
}
