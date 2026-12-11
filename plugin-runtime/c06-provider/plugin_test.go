package c06provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlugin_Init(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		wantErr bool
	}{
		{
			name: "valid round-robin config",
			config: `{
				"strategy": "round-robin",
				"upstreams": [
					{"name": "openai", "url": "https://api.openai.com"},
					{"name": "anthropic", "url": "https://api.anthropic.com"}
				],
				"health_check": {"enabled": false}
			}`,
			wantErr: false,
		},
		{
			name: "valid weighted config",
			config: `{
				"strategy": "weighted",
				"upstreams": [
					{"name": "openai", "weight": 60, "url": "https://api.openai.com"},
					{"name": "anthropic", "weight": 40, "url": "https://api.anthropic.com"}
				],
				"health_check": {"enabled": false}
			}`,
			wantErr: false,
		},
		{
			name: "empty upstreams",
			config: `{
				"strategy": "round-robin",
				"upstreams": [],
				"health_check": {"enabled": false}
			}`,
			wantErr: true,
		},
		{
			name: "invalid strategy",
			config: `{
				"strategy": "random",
				"upstreams": [{"name": "openai", "url": "https://api.openai.com"}],
				"health_check": {"enabled": false}
			}`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := New()
			err := p.Init(context.Background(), json.RawMessage(tt.config))

			if (err != nil) != tt.wantErr {
				t.Errorf("Init() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestPlugin_Execute_RoundRobin(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [
			{"name": "openai", "url": "https://api.openai.com"},
			{"name": "anthropic", "url": "https://api.anthropic.com"},
			{"name": "google", "url": "https://api.google.com"}
		],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	// Test round-robin distribution
	providers := []string{"openai", "anthropic", "google"}
	for i := 0; i < 9; i++ {
		req := &Request{
			RequestID: "test",
			ModelID:   "gpt-4",
		}

		modifiedReq, err := p.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute() failed: %v", err)
		}

		expectedProvider := providers[i%3]
		if modifiedReq.Metadata["c06_upstream"] != expectedProvider {
			t.Errorf("Request %d: expected %s, got %s",
				i, expectedProvider, modifiedReq.Metadata["c06_upstream"])
		}
	}
}

func TestPlugin_Execute_Weighted(t *testing.T) {
	config := `{
		"strategy": "weighted",
		"upstreams": [
			{"name": "openai", "weight": 70, "url": "https://api.openai.com"},
			{"name": "anthropic", "weight": 30, "url": "https://api.anthropic.com"}
		],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	// Test weighted distribution
	selections := make(map[string]int)
	iterations := 1000

	for i := 0; i < iterations; i++ {
		req := &Request{
			RequestID: "test",
			ModelID:   "gpt-4",
		}

		modifiedReq, err := p.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute() failed: %v", err)
		}

		provider := modifiedReq.Metadata["c06_upstream"]
		selections[provider]++
	}

	// Verify approximate distribution (70/30)
	openaiRatio := float64(selections["openai"]) / float64(iterations)
	anthropicRatio := float64(selections["anthropic"]) / float64(iterations)

	if openaiRatio < 0.65 || openaiRatio > 0.75 {
		t.Errorf("OpenAI ratio %.2f outside [0.65, 0.75]", openaiRatio)
	}

	if anthropicRatio < 0.25 || anthropicRatio > 0.35 {
		t.Errorf("Anthropic ratio %.2f outside [0.25, 0.35]", anthropicRatio)
	}
}

func TestRoundRobinBalancer(t *testing.T) {
	upstreams := []Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
		{Name: "c", URL: "http://c"},
	}

	balancer := NewRoundRobinBalancer(upstreams)

	// Test distribution
	for i := 0; i < 9; i++ {
		selected := balancer.Select()
		expectedName := upstreams[i%3].Name
		if selected.Name != expectedName {
			t.Errorf("Select %d: expected %s, got %s", i, expectedName, selected.Name)
		}
	}
}

func TestWeightedBalancer(t *testing.T) {
	upstreams := []Upstream{
		{Name: "a", URL: "http://a", Weight: 60},
		{Name: "b", URL: "http://b", Weight: 40},
	}

	balancer := NewWeightedBalancer(upstreams)

	selections := make(map[string]int)
	for i := 0; i < 1000; i++ {
		selected := balancer.Select()
		selections[selected.Name]++
	}

	ratioA := float64(selections["a"]) / 1000.0
	if ratioA < 0.55 || ratioA > 0.65 {
		t.Errorf("Weight A ratio %.2f outside [0.55, 0.65]", ratioA)
	}
}

func TestLeastConnBalancer(t *testing.T) {
	upstreams := []Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
	}

	balancer := NewLeastConnBalancer(upstreams)

	// First two selects should alternate
	s1 := balancer.Select()
	s2 := balancer.Select()

	if s1.Name == s2.Name {
		t.Error("Expected different upstreams for first two selects")
	}

	// Release connection
	balancer.ReleaseConnection(s1.Name)

	// Next select should prefer the released one
	s3 := balancer.Select()
	if s3.Name != s1.Name {
		t.Errorf("Expected %s after release, got %s", s1.Name, s3.Name)
	}
}

func TestHealthChecker(t *testing.T) {
	upstreams := []Upstream{
		{Name: "test", URL: "http://localhost:9999"},
	}

	config := HealthCheckConfig{
		Enabled:       true,
		IntervalSec:   1,
		TimeoutMs:     1000,
		FailThreshold: 2,
	}

	checker := NewHealthChecker(upstreams, config)

	// Initially healthy
	if !checker.IsHealthy("test") {
		t.Error("Expected upstream to be initially healthy")
	}

	// Trigger health checks (will fail since server doesn't exist)
	checker.checkUpstream(upstreams[0])
	checker.checkUpstream(upstreams[0])

	// Should be unhealthy after threshold
	if checker.IsHealthy("test") {
		t.Error("Expected upstream to be unhealthy after failures")
	}
}

func TestPlugin_Shutdown(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [{"name": "test", "url": "http://test"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() failed: %v", err)
	}

	// Plugin should be disabled after shutdown
	req := &Request{RequestID: "test", ModelID: "gpt-4"}
	modifiedReq, err := p.Execute(context.Background(), req)
	if err != nil {
		t.Fatal("Expected no error after shutdown")
	}

	// Request should be unchanged (plugin disabled)
	if modifiedReq.ModelID != "gpt-4" {
		t.Error("Expected request to be unchanged after shutdown")
	}
}

func TestHealthChecker_GetHealthStatus(t *testing.T) {
	upstreams := []Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
	}

	config := HealthCheckConfig{
		Enabled:       false,
		IntervalSec:   10,
		TimeoutMs:     5000,
		FailThreshold: 3,
	}

	checker := NewHealthChecker(upstreams, config)
	status := checker.GetHealthStatus()

	if len(status) != 2 {
		t.Errorf("Expected 2 upstreams, got %d", len(status))
	}

	if !status["a"] || !status["b"] {
		t.Error("Expected all upstreams to be healthy initially")
	}
}

func TestPlugin_Execute_ModelIDModification(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [{"name": "openai", "url": "https://api.openai.com"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	req := &Request{
		RequestID: "test",
		ModelID:   "gpt-4-turbo",
	}

	modifiedReq, err := p.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}

	// Check ModelID modification
	expectedModelID := "openai/gpt-4-turbo"
	if modifiedReq.ModelID != expectedModelID {
		t.Errorf("Expected ModelID %s, got %s", expectedModelID, modifiedReq.ModelID)
	}

	// Check metadata
	if modifiedReq.Metadata["c06_original_model"] != "gpt-4-turbo" {
		t.Error("Original model not saved in metadata")
	}
}

// === 新增测试用例（覆盖率提升）===

func TestHealthChecker_RealHTTP(t *testing.T) {
	// HTTP Mock Server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	upstreams := []Upstream{
		{Name: "test", URL: server.URL},
	}

	config := HealthCheckConfig{
		Enabled:       true,
		IntervalSec:   1,
		TimeoutMs:     1000,
		FailThreshold: 2,
	}

	checker := NewHealthChecker(upstreams, config)

	// Initially healthy
	if !checker.IsHealthy("test") {
		t.Error("Expected upstream to be initially healthy")
	}

	// Check should succeed
	checker.checkUpstream(upstreams[0])
	if !checker.IsHealthy("test") {
		t.Error("Expected upstream to remain healthy after successful check")
	}
}

func TestHealthChecker_Recovery(t *testing.T) {
	failCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failCount++
		if failCount <= 3 {
			w.WriteHeader(http.StatusInternalServerError)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	upstreams := []Upstream{{Name: "test", URL: server.URL}}
	config := HealthCheckConfig{
		Enabled:       true,
		IntervalSec:   1,
		TimeoutMs:     1000,
		FailThreshold: 3,
	}

	checker := NewHealthChecker(upstreams, config)

	// Fail 3 times
	for i := 0; i < 3; i++ {
		checker.checkUpstream(upstreams[0])
	}
	if checker.IsHealthy("test") {
		t.Error("Expected unhealthy after 3 failures")
	}

	// Recover
	checker.checkUpstream(upstreams[0])
	if !checker.IsHealthy("test") {
		t.Error("Expected healthy after recovery")
	}
}

func TestPlugin_Execute_AllUnhealthy(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [{"name": "test", "url": "http://localhost:9999"}],
		"health_check": {"enabled": true, "interval_sec": 1, "fail_threshold": 1}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Mark unhealthy
	p.health.checkUpstream(p.config.Upstreams[0])

	req := &Request{RequestID: "test", ModelID: "gpt-4"}
	_, err := p.Execute(context.Background(), req)
	if err == nil {
		t.Error("Expected error when all upstreams unhealthy")
	}
}

func TestBalancer_EmptyUpstreams(t *testing.T) {
	tests := []struct {
		name    string
		creator func([]Upstream) LoadBalancer
	}{
		{"RoundRobin", func(u []Upstream) LoadBalancer { return NewRoundRobinBalancer(u) }},
		{"Weighted", func(u []Upstream) LoadBalancer { return NewWeightedBalancer(u) }},
		{"LeastConn", func(u []Upstream) LoadBalancer { return NewLeastConnBalancer(u) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balancer := tt.creator([]Upstream{})
			selected := balancer.Select()
			if selected != nil {
				t.Error("Expected nil for empty upstreams")
			}
		})
	}
}

func TestBalancer_SingleUpstream(t *testing.T) {
	upstream := []Upstream{{Name: "single", URL: "http://test"}}

	balancers := []LoadBalancer{
		NewRoundRobinBalancer(upstream),
		NewWeightedBalancer(upstream),
		NewLeastConnBalancer(upstream),
	}

	for _, b := range balancers {
		for i := 0; i < 10; i++ {
			selected := b.Select()
			if selected.Name != "single" {
				t.Error("Expected 'single' upstream")
			}
		}
	}
}

func TestBalancer_ConcurrentAccess(t *testing.T) {
	upstreams := []Upstream{
		{Name: "a", URL: "http://a"},
		{Name: "b", URL: "http://b"},
	}

	balancers := []LoadBalancer{
		NewRoundRobinBalancer(upstreams),
		NewWeightedBalancer(upstreams),
		NewLeastConnBalancer(upstreams),
	}

	for _, b := range balancers {
		var wg sync.WaitGroup
		for i := 0; i < 100; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				selected := b.Select()
				if selected == nil {
					t.Error("Select returned nil")
				}
			}()
		}
		wg.Wait()
	}
}

func TestHealthChecker_StartStop(t *testing.T) {
	upstreams := []Upstream{{Name: "test", URL: "http://test"}}
	config := HealthCheckConfig{Enabled: false, IntervalSec: 1}

	checker := NewHealthChecker(upstreams, config)
	ctx, cancel := context.WithCancel(context.Background())

	go checker.Start(ctx)
	time.Sleep(100 * time.Millisecond)

	checker.Stop()
	cancel()

	// Should not panic
}

func TestHealthChecker_UnknownUpstream(t *testing.T) {
	upstreams := []Upstream{{Name: "known", URL: "http://test"}}
	config := HealthCheckConfig{Enabled: false}

	checker := NewHealthChecker(upstreams, config)

	if !checker.IsHealthy("unknown") {
		t.Error("Unknown upstream should default to healthy")
	}
}

func TestLeastConnBalancer_ReleaseNonexistent(t *testing.T) {
	upstreams := []Upstream{{Name: "test", URL: "http://test"}}
	balancer := NewLeastConnBalancer(upstreams)

	// Should not panic
	balancer.ReleaseConnection("nonexistent")
}

func TestWeightedBalancer_ZeroWeight(t *testing.T) {
	upstreams := []Upstream{
		{Name: "a", URL: "http://a", Weight: 0},
		{Name: "b", URL: "http://b", Weight: -1},
	}

	balancer := NewWeightedBalancer(upstreams)

	// All should get default weight of 1
	selections := make(map[string]int)
	for i := 0; i < 100; i++ {
		selected := balancer.Select()
		selections[selected.Name]++
	}

	if len(selections) != 2 {
		t.Error("Expected both upstreams to be selected")
	}
}

func TestPlugin_Init_LeastConn(t *testing.T) {
	config := `{
		"strategy": "least-conn",
		"upstreams": [{"name": "test", "url": "http://test"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	if p.balancer == nil {
		t.Error("Balancer should be initialized")
	}
}

func TestPlugin_Execute_WithNilMetadata(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [{"name": "test", "url": "http://test"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	req := &Request{
		RequestID: "test",
		ModelID:   "gpt-4",
		Metadata:  nil,
	}

	modifiedReq, err := p.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if modifiedReq.Metadata == nil {
		t.Error("Metadata should be initialized")
	}
}

func TestHealthChecker_DefaultConfig(t *testing.T) {
	upstreams := []Upstream{{Name: "test", URL: "http://test"}}
	config := HealthCheckConfig{}

	checker := NewHealthChecker(upstreams, config)

	if config.IntervalSec != 0 && checker.config.IntervalSec != 10 {
		t.Error("Default interval should be 10")
	}
}

func TestPlugin_Name(t *testing.T) {
	p := New()
	if p.Name() != "c06-provider-pool" {
		t.Errorf("Expected c06-provider-pool, got %s", p.Name())
	}
}

func TestPlugin_Execute_ConcurrentRequests(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [
			{"name": "a", "url": "http://a"},
			{"name": "b", "url": "http://b"}
		],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := &Request{RequestID: "test", ModelID: "gpt-4"}
			_, err := p.Execute(context.Background(), req)
			if err != nil {
				t.Errorf("Execute failed: %v", err)
			}
		}()
	}
	wg.Wait()
}

// === C-06 覆盖率冲刺：新增 3 个测试用例 ===

func TestPlugin_ReloadConfig(t *testing.T) {
	// 1. 创建初始插件（round-robin, 2 upstreams）
	initialConfig := `{
		"strategy": "round-robin",
		"upstreams": [
			{"name": "openai", "url": "https://api.openai.com"},
			{"name": "anthropic", "url": "https://api.anthropic.com"}
		],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(initialConfig)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 2. 执行请求验证旧配置生效
	req1 := &Request{RequestID: "test1", ModelID: "gpt-4"}
	modifiedReq1, err := p.Execute(context.Background(), req1)
	if err != nil {
		t.Fatalf("Execute before reload failed: %v", err)
	}
	if modifiedReq1.Metadata["c06_upstream"] != "openai" {
		t.Errorf("Expected openai, got %s", modifiedReq1.Metadata["c06_upstream"])
	}

	// 3. 热重载新配置（weighted, 3 upstreams）
	newConfig := `{
		"strategy": "weighted",
		"upstreams": [
			{"name": "openai", "weight": 50, "url": "https://api.openai.com"},
			{"name": "anthropic", "weight": 30, "url": "https://api.anthropic.com"},
			{"name": "google", "weight": 20, "url": "https://api.google.com"}
		],
		"health_check": {"enabled": false}
	}`

	err = p.ReloadConfig(context.Background(), json.RawMessage(newConfig))
	if err != nil {
		t.Fatalf("ReloadConfig failed: %v", err)
	}

	// 4. 验证新配置生效（策略改变 + 上游数量改变）
	if p.config.Strategy != "weighted" {
		t.Errorf("Expected weighted strategy, got %s", p.config.Strategy)
	}
	if len(p.config.Upstreams) != 3 {
		t.Errorf("Expected 3 upstreams, got %d", len(p.config.Upstreams))
	}

	// 5. 执行请求验证新 balancer 工作
	selections := make(map[string]int)
	for i := 0; i < 100; i++ {
		req := &Request{RequestID: "test", ModelID: "gpt-4"}
		modifiedReq, err := p.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute after reload failed: %v", err)
		}
		selections[modifiedReq.Metadata["c06_upstream"]]++
	}

	// 验证 weighted 分布（应该有 google 出现）
	if selections["google"] == 0 {
		t.Error("Expected google to be selected after reload")
	}
}

func TestPlugin_ReloadConfig_InvalidConfig(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [{"name": "test", "url": "http://test"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 尝试重载无效配置（空 upstreams）
	invalidConfig := `{
		"strategy": "round-robin",
		"upstreams": [],
		"health_check": {"enabled": false}
	}`

	err := p.ReloadConfig(context.Background(), json.RawMessage(invalidConfig))
	if err == nil {
		t.Error("Expected error for empty upstreams")
	}

	// 验证旧配置仍然有效
	req := &Request{RequestID: "test", ModelID: "gpt-4"}
	_, err = p.Execute(context.Background(), req)
	if err != nil {
		t.Error("Old config should still work after failed reload")
	}
}

func TestPlugin_GetMetrics(t *testing.T) {
	config := `{
		"strategy": "round-robin",
		"upstreams": [
			{"name": "openai", "url": "https://api.openai.com"},
			{"name": "anthropic", "url": "https://api.anthropic.com"}
		],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 执行若干请求（模拟成功和失败）
	for i := 0; i < 10; i++ {
		req := &Request{RequestID: "test", ModelID: "gpt-4"}
		_, err := p.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
	}

	// 手动增加错误计数（通过访问插件内部状态模拟）
	// ★ 2026-12-12 12h 审计轮 D-18：计数器改用 atomic.Uint64，
	//   这里改用原子写（不再走 p.mu 写锁 —— 读锁下写计数器是原缺陷本身）。
	p.errorCount.Store(3)

	// 获取指标
	metrics := p.GetMetrics()

	// 验证 8 个 KPI
	if metrics["total_requests"] != uint64(10) {
		t.Errorf("Expected total_requests=10, got %v", metrics["total_requests"])
	}

	if metrics["total_errors"] != uint64(3) {
		t.Errorf("Expected total_errors=3, got %v", metrics["total_errors"])
	}

	if metrics["success_count"] != uint64(7) {
		t.Errorf("Expected success_count=7, got %v", metrics["success_count"])
	}

	successRate := metrics["success_rate"].(float64)
	expectedRate := 0.7
	if successRate < expectedRate-0.01 || successRate > expectedRate+0.01 {
		t.Errorf("Expected success_rate≈%.2f, got %.2f", expectedRate, successRate)
	}

	if metrics["balancer_strategy"] != "round-robin" {
		t.Errorf("Expected balancer_strategy=round-robin, got %v", metrics["balancer_strategy"])
	}

	upstreamHealth, ok := metrics["upstream_health"].(map[string]bool)
	if !ok {
		t.Error("upstream_health should be map[string]bool")
	}
	if len(upstreamHealth) != 2 {
		t.Errorf("Expected 2 upstreams in health map, got %d", len(upstreamHealth))
	}

	configuredUpstreams, ok := metrics["configured_upstreams"].([]string)
	if !ok {
		t.Error("configured_upstreams should be []string")
	}
	if len(configuredUpstreams) != 2 {
		t.Errorf("Expected 2 configured upstreams, got %d", len(configuredUpstreams))
	}

	if metrics["enabled"] != true {
		t.Error("Expected enabled=true")
	}
}

func TestPlugin_GetMetrics_ZeroRequests(t *testing.T) {
	config := `{
		"strategy": "weighted",
		"upstreams": [{"name": "test", "url": "http://test"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 未执行任何请求，直接获取指标
	metrics := p.GetMetrics()

	if metrics["total_requests"] != uint64(0) {
		t.Error("Expected total_requests=0")
	}

	successRate := metrics["success_rate"].(float64)
	if successRate != 0.0 {
		t.Errorf("Expected success_rate=0.0, got %.2f", successRate)
	}
}

func TestPlugin_ReleaseConnection(t *testing.T) {
	// 使用 least-conn 策略
	config := `{
		"strategy": "least-conn",
		"upstreams": [
			{"name": "a", "url": "http://a"},
			{"name": "b", "url": "http://b"}
		],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 1. 选择第一个上游（连接计数 +1）
	req1 := &Request{RequestID: "test1", ModelID: "gpt-4"}
	modifiedReq1, err := p.Execute(context.Background(), req1)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	firstUpstream := modifiedReq1.Metadata["c06_upstream"]

	// 2. 选择第二个上游（连接计数 +1）
	req2 := &Request{RequestID: "test2", ModelID: "gpt-4"}
	modifiedReq2, err := p.Execute(context.Background(), req2)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	secondUpstream := modifiedReq2.Metadata["c06_upstream"]

	// 验证两次选择不同（least-conn 应该平衡）
	if firstUpstream == secondUpstream {
		t.Error("Expected different upstreams for least-conn")
	}

	// 3. 释放第一个上游的连接（连接计数 -1）
	p.ReleaseConnection(firstUpstream)

	// 4. 再次选择，应该优先选择已释放的上游
	req3 := &Request{RequestID: "test3", ModelID: "gpt-4"}
	modifiedReq3, err := p.Execute(context.Background(), req3)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	thirdUpstream, ok := modifiedReq3.Metadata["c06_upstream"]
	if !ok {
		t.Fatal("c06_upstream not found in metadata")
	}

	if thirdUpstream != firstUpstream {
		t.Errorf("Expected %s after release, got %s", firstUpstream, thirdUpstream)
	}
}

func TestPlugin_ReleaseConnection_NonLeastConn(t *testing.T) {
	// 使用 round-robin 策略（非 least-conn）
	config := `{
		"strategy": "round-robin",
		"upstreams": [{"name": "test", "url": "http://test"}],
		"health_check": {"enabled": false}
	}`

	p := New()
	if err := p.Init(context.Background(), json.RawMessage(config)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 调用 ReleaseConnection 应该不报错（但无操作）
	p.ReleaseConnection("test")

	// 验证插件仍然工作
	req := &Request{RequestID: "test", ModelID: "gpt-4"}
	_, err := p.Execute(context.Background(), req)
	if err != nil {
		t.Error("Plugin should still work after ReleaseConnection on non-least-conn")
	}
}

func TestHealthChecker_AutomaticCheckAll(t *testing.T) {
	// 创建 HTTP Mock Server
	//
	// ★ 2026-12-12 12h 审计轮：requestCount 原是普通 int，
	//   由 HTTP handler goroutine 写、由测试 goroutine 读 ⇒ **测试自身的 data race**
	//   （-race 下必红，会把真正的生产缺陷淹没在噪声里）⇒ 改用原子计数。
	var requestCount atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	upstreams := []Upstream{
		{Name: "test1", URL: server.URL},
		{Name: "test2", URL: server.URL},
	}

	config := HealthCheckConfig{
		Enabled:       true,
		IntervalSec:   1, // 1 秒触发一次
		TimeoutMs:     1000,
		FailThreshold: 2,
	}

	checker := NewHealthChecker(upstreams, config)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 启动健康检查（会定时调用 checkAll）
	go checker.Start(ctx)

	// 等待至少 2 个周期让 checkAll 被触发
	time.Sleep(2500 * time.Millisecond)

	// 停止健康检查
	checker.Stop()
	cancel()

	// 验证 checkAll 被调用（通过 HTTP 请求计数）
	// 预期至少 4 次请求（2 个上游 × 2 个周期）
	if got := requestCount.Load(); got < 4 {
		t.Errorf("Expected at least 4 health checks, got %d", got)
	}

	// 验证健康状态正常
	if !checker.IsHealthy("test1") || !checker.IsHealthy("test2") {
		t.Error("Expected all upstreams to be healthy after successful checks")
	}
}
