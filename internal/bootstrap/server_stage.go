package bootstrap

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

type ServerStage struct {
	configResult  *ConfigResult
	routingResult *RoutingResult
	server        *http.Server
	listener      net.Listener
}

func NewServerStage(configResult *ConfigResult, routingStage *RoutingStage) *ServerStage {
	return &ServerStage{
		configResult:  configResult,
		routingResult: routingStage.Result(),
	}
}

func (s *ServerStage) Name() string { return "Server" }

func (s *ServerStage) Initialize(ctx context.Context) error {
	// Phase 2.5: HTTP server 启动逻辑（从 main_http_server.go 迁移）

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

	// Setup HTTP server with production-ready timeouts and h2c support
	// (from cmd/gateway/main_http_server.go:setupHTTPServer)
	s.server = &http.Server{
		Addr:    cfg.Listen,
		Handler: s.wrapH2C(handler),
		// ReadHeaderTimeout: headers only
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout 300s: LLM reasoning models may exceed 2 minutes
		ReadTimeout: 300 * time.Second,
		// WriteTimeout: 0 (no limit for SSE streaming)
		WriteTimeout: 0,
		// IdleTimeout 300s: matches ReadTimeout
		IdleTimeout:    300 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}

	// Create TCP listener (synchronous binding)
	// This allows probe runner to start after bind but before Serve
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		slog.Error("server stage: listen failed", "error", err, "listen", cfg.Listen)
		return err
	}
	s.listener = ln

	// Start serving in background goroutine
	go func() {
		slog.Info("gateway listening", "listen", cfg.Listen)
		if err := s.server.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("gateway serve failed", "error", err)
		}
	}()

	slog.Info("server stage: HTTP server started", "listen", cfg.Listen)

	return nil
}

func (s *ServerStage) Cleanup(ctx context.Context) error {
	if s.server != nil {
		slog.Info("server stage: shutting down HTTP server")
		return s.server.Shutdown(ctx)
	}
	return nil
}

// wrapH2C wraps handler with h2c for HTTP/2 cleartext support.
// Allows nginx HTTP/2 → gateway HTTP/2 without TLS termination.
func (s *ServerStage) wrapH2C(handler http.Handler) http.Handler {
	return h2c.NewHandler(handler, &http2.Server{
		MaxConcurrentStreams: 250,
		MaxReadFrameSize:     1 << 20,
		// IdleTimeout 300s: matches http.Server.IdleTimeout
		IdleTimeout: 300 * time.Second,
	})
}

// Server returns the HTTP server instance.
func (s *ServerStage) Server() *http.Server {
	return s.server
}

// Listener returns the TCP listener.
func (s *ServerStage) Listener() net.Listener {
	return s.listener
}
