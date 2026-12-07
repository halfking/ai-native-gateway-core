package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
)

type ServerStage struct {
	configResult  *ConfigResult
	routingResult *RoutingResult
	server        *http.Server
}

func NewServerStage(configResult *ConfigResult, routingStage *RoutingStage) *ServerStage {
	return &ServerStage{
		configResult:  configResult,
		routingResult: routingStage.Result(),
	}
}

func (s *ServerStage) Name() string { return "Server" }

func (s *ServerStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.5 - 从 main() 提取 HTTP server 启动逻辑

	cfg := s.configResult.Config
	if cfg == nil {
		slog.Warn("server stage: config not loaded, skipping server initialization")
		return nil
	}

	handler := s.routingResult.Handler
	if handler == nil {
		slog.Warn("server stage: no HTTP handler available, skipping server initialization")
		return nil
	}

	// Placeholder: Create HTTP server but don't start listening yet
	s.server = &http.Server{
		Addr:    cfg.Listen,
		Handler: handler,
	}

	slog.Info("server stage: HTTP server initialized (placeholder, not listening yet)",
		"listen", cfg.Listen)

	return nil
}

func (s *ServerStage) Cleanup(ctx context.Context) error {
	if s.server != nil {
		slog.Info("server stage: shutting down HTTP server")
		return s.server.Shutdown(ctx)
	}
	return nil
}

// Server returns the HTTP server instance.
func (s *ServerStage) Server() *http.Server {
	return s.server
}
