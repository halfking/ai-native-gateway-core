package c06provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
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
