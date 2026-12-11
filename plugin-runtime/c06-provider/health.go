package c06provider

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

// HealthChecker monitors upstream health
type HealthChecker struct {
	upstreams    []Upstream
	config       HealthCheckConfig
	healthStatus map[string]*HealthStatus
	mu           sync.RWMutex
	stopChan     chan struct{}
	stopOnce     sync.Once
	client       *http.Client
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

// Stop stops health checking.
//
// ★ 2026-12-12 12h 审计轮 D-9（异常错误处理 / 二次关闭 panic）：
// ★ 原实现直接 `close(h.stopChan)` ⇒ **二次调用 panic**
// ★ （close of closed channel）⇒ Shutdown 与 ReloadConfig 叠加、
// ★ 或运维重复点「停用」时会把网关进程打挂。
// ★ 现用 sync.Once ⇒ 幂等。
func (h *HealthChecker) Stop() {
	h.stopOnce.Do(func() {
		close(h.stopChan)
	})
}

// checkAll checks all upstreams
func (h *HealthChecker) checkAll() {
	for _, upstream := range h.upstreams {
		h.checkUpstream(upstream)
	}
}

// checkUpstream checks a single upstream.
//
// ★ 2026-12-12 12h 审计轮 D-10（并发锁控制 / 锁内网络 I/O）：
// ★ 原实现**持着写锁**做 HTTP 请求（最长 TimeoutMs=5s）
// ★ ⇒ IsHealthy / GetHealthStatus 最多被阻塞 5s × 上游数
// ★ ⇒ 健康探针越慢，路由取健康状态的请求越慢（正反馈放大）。
// ★ 现把网络 I/O 挪到锁外，只在更新状态时持锁。
func (h *HealthChecker) checkUpstream(upstream Upstream) {
	// ── 锁外：网络 I/O ──
	healthURL := upstream.URL + "/health"
	resp, err := h.client.Get(healthURL)
	healthy := false
	if resp != nil {
		// ★ D-11（句柄泄漏 / 连接复用）：读干 body 再关，
		//   否则 keep-alive 连接无法复用 ⇒ 每次探针都新建一条 TCP 连接。
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		healthy = resp.StatusCode == http.StatusOK
	}
	checkedAt := time.Now()

	// ── 锁内：更新状态 ──
	h.mu.Lock()
	defer h.mu.Unlock()

	status, ok := h.healthStatus[upstream.Name]
	if !ok {
		status = &HealthStatus{Healthy: true, FailCount: 0}
		h.healthStatus[upstream.Name] = status
	}

	status.LastCheckTime = checkedAt

	if err != nil || !healthy {
		// Health check failed
		status.FailCount++
		if status.FailCount >= h.config.FailThreshold {
			status.Healthy = false
		}
	} else {
		// Health check succeeded（失败阈值内先记一次失败，恢复时清零）
		status.Healthy = true
		status.FailCount = 0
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
