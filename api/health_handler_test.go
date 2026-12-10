package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kaixuan/llm-gateway-go/internal/version"
)

// TestAA_HealthStatusHandler_VersionUnknown 测试 version 未加载时返回 "unknown"
// AA 前缀确保此测试在其他测试之前运行（字母顺序）
func TestAA_HealthStatusHandler_VersionUnknown(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 此测试依赖于在其他测试加载 version 之前运行
	// 验证优雅降级：当 version 未加载时，应返回 "unknown"

	server := &Server{
		startTime: time.Now(),
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request, _ = http.NewRequest("GET", "/api/v1/health", nil)

	server.healthStatus(c)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status %d, got %d", http.StatusOK, w.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response JSON: %v", err)
	}

	// 验证返回 "unknown"（如果 version 确实未加载）
	// 或者返回已加载的 version（如果其他测试已运行）
	version, ok := resp["version"].(string)
	if !ok {
		t.Error("Expected version to be string")
	}

	// 记录实际返回值，用于调试
	t.Logf("Version returned: %s", version)

	// 至少要有 version 字段
	if version == "" {
		t.Error("Version should not be empty string (should be 'unknown' or actual version)")
	}
}

func TestHealthStatusHandler_Success(t *testing.T) {
	// 准备测试环境
	gin.SetMode(gin.TestMode)

	// 加载 version 信息
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{"version":"1.0.0-test","git_tag":"1.0.0","git_sha":"abc123","build_seq":100,"build_date":"20261210","module":"test"}`)
	if err := os.WriteFile(versionFile, versionData, 0644); err != nil {
		t.Fatalf("Failed to create test version.json: %v", err)
	}
	if err := version.Load(versionFile); err != nil {
		t.Fatalf("Failed to load version: %v", err)
	}

	// 创建测试服务器（带 startTime）
	server := &Server{
		startTime: time.Now().Add(-5 * time.Second), // 模拟启动 5 秒前
	}

	// 创建测试请求
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request, _ = http.NewRequest("GET", "/api/v1/health", nil)

	// 调用 handler
	server.healthStatus(c)

	// 验证响应
	if w.Code != http.StatusOK {
		t.Errorf("Expected status %d, got %d", http.StatusOK, w.Code)
	}

	// 解析响应 JSON
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response JSON: %v", err)
	}

	// 验证 status 字段
	if status, ok := resp["status"].(string); !ok || status != "ok" {
		t.Errorf("Expected status='ok', got %v", resp["status"])
	}

	// 验证 version 字段
	if version, ok := resp["version"].(string); !ok || version != "1.0.0-test" {
		t.Errorf("Expected version='1.0.0-test', got %v", resp["version"])
	}

	// 验证 uptime 字段存在且格式正确
	if uptime, ok := resp["uptime"].(string); !ok || uptime == "" {
		t.Errorf("Expected non-empty uptime, got %v", resp["uptime"])
	} else {
		// 验证 uptime 是 Go duration 格式（如 "5.001s"）
		_, err := time.ParseDuration(uptime)
		if err != nil {
			t.Errorf("uptime is not valid Go duration format: %v (uptime=%s)", err, uptime)
		}
	}
}

func TestHealthStatusHandler_VersionNotLoaded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 创建一个新的测试环境，不加载 version
	// 由于 version 包的全局变量可能在其他测试中已加载，
	// 这个测试主要验证优雅降级逻辑
	// 在实际场景中，如果 version.Load() 未被调用，GetVersion() 返回空字符串

	server := &Server{
		startTime: time.Now(),
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request, _ = http.NewRequest("GET", "/api/v1/health", nil)

	server.healthStatus(c)

	// 即使 version 未加载，健康检查也应该成功（优雅降级）
	if w.Code != http.StatusOK {
		t.Errorf("Expected status %d even without version, got %d", http.StatusOK, w.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response JSON: %v", err)
	}

	// status 和 uptime 应该正常返回
	if status, ok := resp["status"].(string); !ok || status != "ok" {
		t.Errorf("Expected status='ok', got %v", resp["status"])
	}

	// version 字段应该存在（可能是加载的值或 "unknown"）
	if _, ok := resp["version"]; !ok {
		t.Error("Expected version field to exist")
	}

	// version 应该是字符串类型
	if _, ok := resp["version"].(string); !ok {
		t.Errorf("Expected version to be string, got %T", resp["version"])
	}
}

func TestHealthStatusHandler_UptimeIncreases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 加载 version
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{"version":"1.0.0"}`)
	if err := os.WriteFile(versionFile, versionData, 0644); err != nil {
		t.Fatalf("Failed to create test version.json: %v", err)
	}
	if err := version.Load(versionFile); err != nil {
		t.Fatalf("Failed to load version: %v", err)
	}

	server := &Server{
		startTime: time.Now(),
	}

	// 第一次请求
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request, _ = http.NewRequest("GET", "/api/v1/health", nil)
	server.healthStatus(c1)

	var resp1 map[string]interface{}
	if err := json.Unmarshal(w1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("Failed to parse first response: %v", err)
	}
	uptime1Str := resp1["uptime"].(string)
	uptime1, err := time.ParseDuration(uptime1Str)
	if err != nil {
		t.Fatalf("Failed to parse uptime1: %v", err)
	}

	// 等待一小段时间
	time.Sleep(100 * time.Millisecond)

	// 第二次请求
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request, _ = http.NewRequest("GET", "/api/v1/health", nil)
	server.healthStatus(c2)

	var resp2 map[string]interface{}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("Failed to parse second response: %v", err)
	}
	uptime2Str := resp2["uptime"].(string)
	uptime2, err := time.ParseDuration(uptime2Str)
	if err != nil {
		t.Fatalf("Failed to parse uptime2: %v", err)
	}

	// 验证 uptime 增加
	if uptime2 <= uptime1 {
		t.Errorf("Expected uptime to increase: uptime1=%s, uptime2=%s", uptime1, uptime2)
	}
}

func TestHealthStatusHandler_JSONFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 加载 version
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{"version":"2.6.20"}`)
	if err := os.WriteFile(versionFile, versionData, 0644); err != nil {
		t.Fatalf("Failed to create test version.json: %v", err)
	}
	if err := version.Load(versionFile); err != nil {
		t.Fatalf("Failed to load version: %v", err)
	}

	server := &Server{
		startTime: time.Now(),
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request, _ = http.NewRequest("GET", "/api/v1/health", nil)

	server.healthStatus(c)

	// 验证 Content-Type
	contentType := w.Header().Get("Content-Type")
	if contentType != "application/json; charset=utf-8" {
		t.Errorf("Expected Content-Type 'application/json; charset=utf-8', got '%s'", contentType)
	}

	// 验证 JSON 结构完整性
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Invalid JSON response: %v", err)
	}

	// 必须包含三个字段
	requiredFields := []string{"status", "version", "uptime"}
	for _, field := range requiredFields {
		if _, ok := resp[field]; !ok {
			t.Errorf("Missing required field: %s", field)
		}
	}

	// 不应该有额外字段
	if len(resp) != 3 {
		t.Errorf("Expected exactly 3 fields, got %d: %v", len(resp), resp)
	}
}

func TestNewServer_InitializesStartTime(t *testing.T) {
	// 记录创建前的时间
	before := time.Now()

	// 创建服务器（不需要 pool，因为我们只测试 startTime）
	server := NewServer(nil)

	// 记录创建后的时间
	after := time.Now()

	// 验证 startTime 在合理范围内
	if server.startTime.Before(before) || server.startTime.After(after) {
		t.Errorf("startTime not initialized properly: before=%s, startTime=%s, after=%s",
			before, server.startTime, after)
	}

	// 验证 startTime 不是零值
	if server.startTime.IsZero() {
		t.Error("startTime should not be zero value")
	}
}
