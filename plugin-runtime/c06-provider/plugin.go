// Package c06provider implements the C-06 provider pool plugin for load balancing
package c06provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
)

// Plugin implements the C-06 provider pool plugin
type Plugin struct {
	mu       sync.RWMutex
	config   *Config
	balancer LoadBalancer
	health   *HealthChecker
	enabled  bool

	// healthCancel 取消健康检查 goroutine。
	//
	// ★ 2026-12-12 12h 审计轮 D-17（异步处理异常 / goroutine 生命周期）：
	// ★ 原实现 `go health.Start(ctx)` 用的是 **Init / ReloadConfig 的入参 ctx**。
	// ★ Init 的 ctx 一般是插件启动 ctx（尚可），
	// ★ 但 ReloadConfig 的 ctx 是**单次调用**的 ctx ⇒ 调用一返回，
	// ★ 健康检查 goroutine 就随 ctx 取消而退出 ⇒ **热重载之后健康检查静默停摆**
	// ★ （表现＝熔断/摘除再也没人做，而 UI 仍显示"健康检查已开启"）。
	// ★ 现由插件自己持一份可取消的 ctx，生命周期跟 Shutdown 走。
	healthCancel context.CancelFunc

	// Metrics（原子计数）
	//
	// ★ D-18（并发锁控制 / data race）：原实现 Execute() 持的是 p.mu.**RLock**
	// ★ 却写 p.requestCount++ / p.errorCount++ ⇒ **读锁下写共享计数器**
	// ★ ⇒ 多请求并发时计数丢失且 -race 必红。
	// ★ 现改为 atomic.Uint64，与锁无关。
	requestCount atomic.Uint64
	errorCount   atomic.Uint64
}

// Config holds the plugin configuration
type Config struct {
	Strategy    string            `json:"strategy"` // round-robin, weighted, least-conn
	Upstreams   []Upstream        `json:"upstreams"`
	HealthCheck HealthCheckConfig `json:"health_check"`
}

// Upstream defines a single upstream provider
type Upstream struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Weight int    `json:"weight,omitempty"` // For weighted strategy
}

// HealthCheckConfig defines health check parameters
type HealthCheckConfig struct {
	Enabled       bool `json:"enabled"`
	IntervalSec   int  `json:"interval_sec"`
	TimeoutMs     int  `json:"timeout_ms"`
	FailThreshold int  `json:"fail_threshold"`
}

// New creates a new C-06 provider pool plugin
func New() *Plugin {
	return &Plugin{
		enabled: true,
	}
}

// Name returns the plugin name
func (p *Plugin) Name() string {
	return "c06-provider-pool"
}

// startHealthChecker 起一个健康检查 goroutine，返回它的取消函数。
//
// ★ 独立于调用方 ctx（D-17）⇒ 调用方 ctx 结束不会带走健康检查。
func startHealthChecker(upstreams []Upstream, cfg HealthCheckConfig) (*HealthChecker, context.CancelFunc) {
	health := NewHealthChecker(upstreams, cfg)
	if !cfg.Enabled {
		return health, func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go health.Start(ctx)
	return health, cancel
}

// Init initializes the plugin with configuration
func (p *Plugin) Init(ctx context.Context, cfg json.RawMessage) error {
	var config Config
	if err := json.Unmarshal(cfg, &config); err != nil {
		return fmt.Errorf("failed to parse config: %w", err)
	}

	if len(config.Upstreams) == 0 {
		return fmt.Errorf("no upstreams configured")
	}

	// Create balancer based on strategy
	var balancer LoadBalancer
	switch config.Strategy {
	case "round-robin":
		balancer = NewRoundRobinBalancer(config.Upstreams)
	case "weighted":
		balancer = NewWeightedBalancer(config.Upstreams)
	case "least-conn":
		balancer = NewLeastConnBalancer(config.Upstreams)
	default:
		return fmt.Errorf("unknown strategy: %s", config.Strategy)
	}

	// Initialize health checker
	health, cancel := startHealthChecker(config.Upstreams, config.HealthCheck)

	p.mu.Lock()
	oldHealth := p.health
	oldCancel := p.healthCancel
	p.config = &config
	p.balancer = balancer
	p.health = health
	p.healthCancel = cancel
	p.mu.Unlock()

	// 旧健康检查器停掉（Stop 幂等，D-9）。
	if oldHealth != nil {
		oldHealth.Stop()
	}
	if oldCancel != nil {
		oldCancel()
	}

	return nil
}

// Execute processes the request through the plugin
func (p *Plugin) Execute(ctx context.Context, req *Request) (*Request, error) {
	p.mu.RLock()
	enabled := p.enabled
	balancer := p.balancer
	health := p.health
	p.mu.RUnlock()

	if !enabled {
		return req, nil
	}
	if balancer == nil {
		p.errorCount.Add(1)
		return nil, fmt.Errorf("no upstream available")
	}

	// Select upstream
	upstream := balancer.Select()
	if upstream == nil {
		p.errorCount.Add(1)
		return nil, fmt.Errorf("no upstream available")
	}

	// Check health
	if health != nil && !health.IsHealthy(upstream.Name) {
		// Try next upstream
		upstream = balancer.Select()
		if upstream == nil || !health.IsHealthy(upstream.Name) {
			p.errorCount.Add(1)
			return nil, fmt.Errorf("no healthy upstream available")
		}
	}

	// Modify request
	if req.Metadata == nil {
		req.Metadata = make(map[string]string)
	}
	req.Metadata["c06_upstream"] = upstream.Name
	req.Metadata["c06_url"] = upstream.URL

	// Update ModelID with provider prefix
	originalModel := req.ModelID
	req.ModelID = fmt.Sprintf("%s/%s", upstream.Name, originalModel)
	req.Metadata["c06_original_model"] = originalModel

	p.requestCount.Add(1)
	return req, nil
}

// Shutdown gracefully shuts down the plugin
func (p *Plugin) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	p.enabled = false
	health := p.health
	cancel := p.healthCancel
	p.healthCancel = nil
	p.mu.Unlock()

	// ★ 停健康检查：cancel ctx（让 Start 的 select 退出）+ Stop（幂等关 stopChan）。
	if cancel != nil {
		cancel()
	}
	if health != nil {
		health.Stop()
	}

	return nil
}

// Request represents a gateway request (simplified for demo)
type Request struct {
	RequestID string
	UserID    string
	ModelID   string
	Prompt    string
	Metadata  map[string]string
}

// ReloadConfig hot-reloads plugin configuration without restarting
func (p *Plugin) ReloadConfig(ctx context.Context, cfg json.RawMessage) error {
	var newConfig Config
	if err := json.Unmarshal(cfg, &newConfig); err != nil {
		return fmt.Errorf("failed to parse new config: %w", err)
	}

	if len(newConfig.Upstreams) == 0 {
		return fmt.Errorf("no upstreams in new config")
	}

	var newBalancer LoadBalancer
	switch newConfig.Strategy {
	case "round-robin":
		newBalancer = NewRoundRobinBalancer(newConfig.Upstreams)
	case "weighted":
		newBalancer = NewWeightedBalancer(newConfig.Upstreams)
	case "least-conn":
		newBalancer = NewLeastConnBalancer(newConfig.Upstreams)
	default:
		return fmt.Errorf("unknown strategy: %s", newConfig.Strategy)
	}

	newHealth, newCancel := startHealthChecker(newConfig.Upstreams, newConfig.HealthCheck)

	p.mu.Lock()
	oldHealth := p.health
	oldCancel := p.healthCancel
	p.config = &newConfig
	p.balancer = newBalancer
	p.health = newHealth
	p.healthCancel = newCancel
	p.mu.Unlock()

	if oldHealth != nil {
		oldHealth.Stop()
	}
	if oldCancel != nil {
		oldCancel()
	}

	return nil
}

// GetMetrics returns current plugin metrics
func (p *Plugin) GetMetrics() map[string]interface{} {
	p.mu.RLock()
	config := p.config
	health := p.health
	enabled := p.enabled
	p.mu.RUnlock()

	healthStatus := make(map[string]bool)
	if health != nil {
		healthStatus = health.GetHealthStatus()
	}

	totalRequests := p.requestCount.Load()
	totalErrors := p.errorCount.Load()
	successCount := totalRequests - totalErrors
	successRate := float64(0)
	if totalRequests > 0 {
		successRate = float64(successCount) / float64(totalRequests)
	}

	// ★ D-19（nil 解引用）：原实现直接 `p.config.Upstreams` / `p.config.Strategy`
	//   ⇒ Init 未调用或 Init 失败时 config 为 nil ⇒ **panic**。
	//   （GetMetrics 通常被监控/健康端点调用 ⇒ 网关进程直接挂。）
	upstreamNames := []string{}
	strategy := ""
	if config != nil {
		upstreamNames = make([]string, len(config.Upstreams))
		for i, u := range config.Upstreams {
			upstreamNames[i] = u.Name
		}
		strategy = config.Strategy
	}

	return map[string]interface{}{
		"total_requests":       totalRequests,
		"total_errors":         totalErrors,
		"success_count":        successCount,
		"success_rate":         successRate,
		"balancer_strategy":    strategy,
		"upstream_health":      healthStatus,
		"configured_upstreams": upstreamNames,
		"enabled":              enabled,
	}
}

// ReleaseConnection releases a connection for least-conn balancer
func (p *Plugin) ReleaseConnection(upstreamName string) {
	p.mu.RLock()
	balancer := p.balancer
	p.mu.RUnlock()

	if lc, ok := balancer.(*LeastConnBalancer); ok {
		lc.ReleaseConnection(upstreamName)
	}
}
