package c06provider

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// HealthChecker monitors upstream health
type HealthChecker struct {
	upstreams     []Upstream
	config        HealthCheckConfig
	healthStatus  map[string]*HealthStatus
	mu            sync.RWMutex
	stopChan      chan struct{}
	client        *http.Client
}

// HealthStatus tracks health for one upstream
type HealthStatus struct {
	Healthy       bool
	FailCount     int
	LastCheckTime time.Time
}

// NewHealthChecker creates a new health checker
func NewHealthChecker(upstreams []Upstream, config HealthCheckConfig) *HealthChecker {
	status := make(map[string]*HealthStatus)
	for _, u := range upstreams {
		status[u.Name] = &HealthStatus{
			Healthy:       true,
			FailCount:     0,
			LastCheckTime: time.Now(),
		}
	}

	// Set defaults
	if config.IntervalSec <= 0 {
		config.IntervalSec = 10
	}
	if config.TimeoutMs <= 0 {
		config.TimeoutMs = 5000
	}
	if config.FailThreshold <= 0 {
		config.FailThreshold = 3
	}

	return &HealthChecker{
		upstreams:    upstreams,
		config:       config,
		healthStatus: status,
		stopChan:     make(chan struct{}),
		client: &http.Client{
			Timeout: time.Duration(config.TimeoutMs) * time.Millisecond,
		},
	}
}

// Start begins health checking
func (h *HealthChecker) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(h.config.IntervalSec) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-h.stopChan:
			return
		case <-ticker.C:
			h.checkAll()
		}
	}
}

// Stop stops health checking
func (h *HealthChecker) Stop() {
	close(h.stopChan)
}

// checkAll checks all upstreams
func (h *HealthChecker) checkAll() {
	for _, upstream := range h.upstreams {
		h.checkUpstream(upstream)
	}
}

// checkUpstream checks a single upstream
func (h *HealthChecker) checkUpstream(upstream Upstream) {
	h.mu.Lock()
	defer h.mu.Unlock()

	status, ok := h.healthStatus[upstream.Name]
	if !ok {
		status = &HealthStatus{Healthy: true, FailCount: 0}
		h.healthStatus[upstream.Name] = status
	}

	// Perform health check
	healthURL := upstream.URL + "/health"
	resp, err := h.client.Get(healthURL)
	
	status.LastCheckTime = time.Now()

	if err != nil || resp.StatusCode != http.StatusOK {
		// Health check failed
		status.FailCount++
		if status.FailCount >= h.config.FailThreshold {
			status.Healthy = false
		}
	} else {
		// Health check succeeded
		if !status.Healthy {
			// Recovered
			status.Healthy = true
		}
		status.FailCount = 0
	}

	if resp != nil {
		resp.Body.Close()
	}
}

// IsHealthy returns whether an upstream is healthy
func (h *HealthChecker) IsHealthy(name string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	status, ok := h.healthStatus[name]
	if !ok {
		return true // Unknown upstreams are assumed healthy
	}

	return status.Healthy
}

// GetHealthStatus returns health status for all upstreams
func (h *HealthChecker) GetHealthStatus() map[string]bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	result := make(map[string]bool)
	for name, status := range h.healthStatus {
		result[name] = status.Healthy
	}

	return result
}
