package tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kaixuan/llm-gateway-go/api"
	"github.com/kaixuan/llm-gateway-go/internal/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHealthIntegration_TC01_HTTP200Response 验证 HTTP 200 响应
func TestHealthIntegration_TC01_HTTP200Response(t *testing.T) {
	// 准备测试环境
	gin.SetMode(gin.TestMode)

	// 创建临时 version.json
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{
		"version": "1.0.0-test",
		"git_tag": "v1.0.0",
		"git_sha": "abc123",
		"build_seq": 1,
		"build_date": "2024-12-10",
		"module": "llm-gateway-go"
	}`)
	err := os.WriteFile(versionFile, versionData, 0644)
	require.NoError(t, err, "创建临时 version.json 失败")

	// 加载版本信息
	err = version.Load(versionFile)
	require.NoError(t, err, "加载 version.json 失败")

	// 创建 Server 实例并设置路由
	server := api.NewServer(nil)
	router := server.SetupRouter()

	// 创建测试请求
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/health", nil)

	// 执行请求
	router.ServeHTTP(w, req)

	// TC-01: 验证响应码
	assert.Equal(t, http.StatusOK, w.Code, "响应码应为 200")
}

// TestHealthIntegration_TC02_JSONFormat 验证 JSON 格式
func TestHealthIntegration_TC02_JSONFormat(t *testing.T) {
	// 准备测试环境
	gin.SetMode(gin.TestMode)

	// 创建临时 version.json
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{
		"version": "1.0.0-test",
		"git_tag": "v1.0.0",
		"git_sha": "abc123",
		"build_seq": 1,
		"build_date": "2024-12-10",
		"module": "llm-gateway-go"
	}`)
	err := os.WriteFile(versionFile, versionData, 0644)
	require.NoError(t, err)

	err = version.Load(versionFile)
	require.NoError(t, err)

	server := api.NewServer(nil)
	router := server.SetupRouter()

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/health", nil)
	router.ServeHTTP(w, req)

	// TC-02: 验证 JSON 格式
	var resp api.HealthResponse
	err = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err, "响应应为有效的 JSON 格式")
}

// TestHealthIntegration_TC03_StatusField 验证 status 字段
func TestHealthIntegration_TC03_StatusField(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{
		"version": "1.0.0-test",
		"git_tag": "v1.0.0",
		"git_sha": "abc123",
		"build_seq": 1,
		"build_date": "2024-12-10",
		"module": "llm-gateway-go"
	}`)
	err := os.WriteFile(versionFile, versionData, 0644)
	require.NoError(t, err)

	err = version.Load(versionFile)
	require.NoError(t, err)

	server := api.NewServer(nil)
	router := server.SetupRouter()

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/health", nil)
	router.ServeHTTP(w, req)

	var resp api.HealthResponse
	err = json.Unmarshal(w.Body.Bytes(), &resp)
	require.NoError(t, err)

	// TC-03: 验证 status 字段
	assert.Equal(t, "ok", resp.Status, "status 字段应为 'ok'")
}

// TestHealthIntegration_TC04_VersionField 验证 version 字段
func TestHealthIntegration_TC04_VersionField(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{
		"version": "1.0.0-test",
		"git_tag": "v1.0.0",
		"git_sha": "abc123",
		"build_seq": 1,
		"build_date": "2024-12-10",
		"module": "llm-gateway-go"
	}`)
	err := os.WriteFile(versionFile, versionData, 0644)
	require.NoError(t, err)

	err = version.Load(versionFile)
	require.NoError(t, err)

	server := api.NewServer(nil)
	router := server.SetupRouter()

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/health", nil)
	router.ServeHTTP(w, req)

	var resp api.HealthResponse
	err = json.Unmarshal(w.Body.Bytes(), &resp)
	require.NoError(t, err)

	// TC-04: 验证 version 字段
	assert.NotEmpty(t, resp.Version, "version 字段不应为空")
	assert.Equal(t, "1.0.0-test", resp.Version, "version 字段应为 '1.0.0-test'")
}

// TestHealthIntegration_TC05_UptimeFormat 验证 uptime 格式
func TestHealthIntegration_TC05_UptimeFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{
		"version": "1.0.0-test",
		"git_tag": "v1.0.0",
		"git_sha": "abc123",
		"build_seq": 1,
		"build_date": "2024-12-10",
		"module": "llm-gateway-go"
	}`)
	err := os.WriteFile(versionFile, versionData, 0644)
	require.NoError(t, err)

	err = version.Load(versionFile)
	require.NoError(t, err)

	server := api.NewServer(nil)
	router := server.SetupRouter()

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/health", nil)
	router.ServeHTTP(w, req)

	var resp api.HealthResponse
	err = json.Unmarshal(w.Body.Bytes(), &resp)
	require.NoError(t, err)

	// TC-05: 验证 uptime 格式（Go duration 格式）
	_, err = time.ParseDuration(resp.Uptime)
	assert.NoError(t, err, "uptime 应为有效的 Go duration 格式")
}

// TestHealthIntegration_TC06_UptimeIncreases 验证 uptime 随时间增长
func TestHealthIntegration_TC06_UptimeIncreases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")
	versionData := []byte(`{
		"version": "1.0.0-test",
		"git_tag": "v1.0.0",
		"git_sha": "abc123",
		"build_seq": 1,
		"build_date": "2024-12-10",
		"module": "llm-gateway-go"
	}`)
	err := os.WriteFile(versionFile, versionData, 0644)
	require.NoError(t, err)

	err = version.Load(versionFile)
	require.NoError(t, err)

	server := api.NewServer(nil)
	router := server.SetupRouter()

	// 第一次请求
	w1 := httptest.NewRecorder()
	req1, _ := http.NewRequest("GET", "/api/v1/health", nil)
	router.ServeHTTP(w1, req1)

	var resp1 api.HealthResponse
	err = json.Unmarshal(w1.Body.Bytes(), &resp1)
	require.NoError(t, err)

	uptime1, err := time.ParseDuration(resp1.Uptime)
	require.NoError(t, err)

	// 等待 10ms
	time.Sleep(10 * time.Millisecond)

	// 第二次请求
	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest("GET", "/api/v1/health", nil)
	router.ServeHTTP(w2, req2)

	var resp2 api.HealthResponse
	err = json.Unmarshal(w2.Body.Bytes(), &resp2)
	require.NoError(t, err)

	uptime2, err := time.ParseDuration(resp2.Uptime)
	require.NoError(t, err)

	// TC-06: 验证 uptime 增长
	assert.Greater(t, uptime2, uptime1, "第二次请求的 uptime 应大于第一次")
}
