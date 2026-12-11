// Package c06provider implements the C-06 provider pool plugin for load balancing
package c06provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Plugin implements the C-06 provider pool plugin
type Plugin struct {
	mu        sync.RWMutex
	config    *Config
	balancer  LoadBalancer
	health    *HealthChecker
	enabled   bool
	
	// Metrics
	requestCount uint64
	errorCount   uint64
}

// Config holds the plugin configuration
type Config struct {
	Strategy   string     `json:"strategy"`   // round-robin, weighted, least-conn
	Upstreams  []Upstream `json:"upstreams"`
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
	Enabled       bool   `json:"enabled"`
	IntervalSec   int    `json:"interval_sec"`
	TimeoutMs     int    `json:"timeout_ms"`
	FailThreshold int    `json:"fail_threshold"`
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

// Init initializes the plugin with configuration
func (p *Plugin) Init(ctx context.Context, cfg json.RawMessage) error {
	p.mu.Lock()
	defer p.mu.Unlock()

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
	health := NewHealthChecker(config.Upstreams, config.HealthCheck)
	if config.HealthCheck.Enabled {
		go health.Start(ctx)
	}

	p.config = &config
	p.balancer = balancer
	p.health = health

	return nil
}

// Execute processes the request through the plugin
func (p *Plugin) Execute(ctx context.Context, req *Request) (*Request, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.enabled {
		return req, nil
	}

	// Select upstream
	upstream := p.balancer.Select()
	if upstream == nil {
		p.errorCount++
		return nil, fmt.Errorf("no upstream available")
	}

	// Check health
	if p.health != nil && !p.health.IsHealthy(upstream.Name) {
		// Try next upstream
		upstream = p.balancer.Select()
		if upstream == nil || !p.health.IsHealthy(upstream.Name) {
			p.errorCount++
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

	p.requestCount++
	return req, nil
}

// Shutdown gracefully shuts down the plugin
func (p *Plugin) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.enabled = false
	if p.health != nil {
		p.health.Stop()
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

	newHealth := NewHealthChecker(newConfig.Upstreams, newConfig.HealthCheck)
	if newConfig.HealthCheck.Enabled {
		go newHealth.Start(ctx)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	oldHealth := p.health
	p.config = &newConfig
	p.balancer = newBalancer
	p.health = newHealth

	if oldHealth != nil {
		oldHealth.Stop()
	}

	return nil
}

// GetMetrics returns current plugin metrics
func (p *Plugin) GetMetrics() map[string]interface{} {
	p.mu.RLock()
	defer p.mu.RUnlock()

	healthStatus := make(map[string]bool)
	if p.health != nil {
		healthStatus = p.health.GetHealthStatus()
	}

	successCount := p.requestCount - p.errorCount
	successRate := float64(0)
	if p.requestCount > 0 {
		successRate = float64(successCount) / float64(p.requestCount)
	}

	upstreamNames := make([]string, len(p.config.Upstreams))
	for i, u := range p.config.Upstreams {
		upstreamNames[i] = u.Name
	}

	return map[string]interface{}{
		"total_requests":       p.requestCount,
		"total_errors":         p.errorCount,
		"success_count":        successCount,
		"success_rate":         successRate,
		"balancer_strategy":    p.config.Strategy,
		"upstream_health":      healthStatus,
		"configured_upstreams": upstreamNames,
		"enabled":              p.enabled,
	}
}

// ReleaseConnection releases a connection for least-conn balancer
func (p *Plugin) ReleaseConnection(upstreamName string) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if lc, ok := p.balancer.(*LeastConnBalancer); ok {
		lc.ReleaseConnection(upstreamName)
	}
}
