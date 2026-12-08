package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
)

// RoutingResult holds the HTTP handler and routing metadata.
type RoutingResult struct {
	Handler http.Handler // Main HTTP handler (typically *http.ServeMux)

	// Routing components for shutdown/cleanup
	MCPGateway           interface{} // MCP gateway instance
	ContextAgent         interface{} // Context agent instance
	AdminHandler         interface{} // Admin handler instance
	ChatHandler          interface{} // Chat handler instance
	SensitiveWordEngine  interface{} // Sensitive word engine
	SanitizeDetector     interface{} // Sanitize pattern detector
}

type RoutingStage struct {
	configResult *ConfigResult
	dbResult     *DatabaseResult
	workersResult *WorkersResult
	result       *RoutingResult
}

func NewRoutingStage(configResult *ConfigResult, dbStage *DatabaseStage, workersStage *WorkersStage) *RoutingStage {
	return &RoutingStage{
		configResult: configResult,
		dbResult:     dbStage.Result(),
		workersResult: workersStage.Result(),
		result:       &RoutingResult{},
	}
}

func (s *RoutingStage) Name() string { return "Routing" }

func (s *RoutingStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.4 - 从 main() 提取路由初始化逻辑
	// 包括但不限于：
	// - http.NewServeMux() 创建
	// - Health endpoints: /healthz, /readyz, /version
	// - Sensitive word engine 初始化
	// - Feishubot plugin late-binding
	// - Quota webhook handler
	// - Admin API routes (~30 routes)
	// - Chat API routes (OpenAI compatible)
	// - Images/Videos generation routes
	// - MCP gateway routes
	// - Context agent routes
	// - Metrics endpoint with admin auth
	// - Agent Registry API routes
	// - Approval API routes
	// - Plugin config routes
	// - 总计 107 个路由注册

	slog.Info("routing stage: initializing HTTP routes (placeholder)")

	cfg := s.configResult.Config
	if cfg == nil {
		slog.Warn("routing stage: config not loaded, skipping route initialization")
		return nil
	}

	// Placeholder: Create a basic mux for now
	mux := http.NewServeMux()

	// Register minimal health check for testing
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})

	s.result.Handler = mux

	slog.Info("routing stage: routes initialization placeholder",
		"listen", cfg.Listen,
		"routes_registered", 1) // Only health check for now

	return nil
}

func (s *RoutingStage) Cleanup(ctx context.Context) error {
	// TODO: Cleanup routing resources if needed
	return nil
}

// Result returns the routing result.
func (s *RoutingStage) Result() *RoutingResult {
	return s.result
}

// Handler returns the initialized HTTP handler (deprecated, use Result()).
func (s *RoutingStage) Handler() http.Handler {
	return s.result.Handler
}
