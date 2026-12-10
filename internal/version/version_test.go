package version

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestLoad_Success 测试正常加载 version.json
func TestLoad_Success(t *testing.T) {
	// 创建临时测试文件
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")

	testData := VersionInfo{
		Version:   "1.0.0-abc123-20261210-100",
		GitTag:    "1.0.0",
		GitSha:    "abc123",
		BuildSeq:  100,
		BuildDate: "20261210",
		Module:    "test-module",
	}

	data, err := json.Marshal(testData)
	if err != nil {
		t.Fatalf("Failed to marshal test data: %v", err)
	}

	if err := os.WriteFile(versionFile, data, 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	// 测试加载
	err = Load(versionFile)
	if err != nil {
		t.Errorf("Load() error = %v, want nil", err)
	}

	// 验证加载的数据
	info := Get()
	if info == nil {
		t.Fatal("Get() returned nil after successful Load()")
	}

	if info.Version != testData.Version {
		t.Errorf("Version = %q, want %q", info.Version, testData.Version)
	}
	if info.GitTag != testData.GitTag {
		t.Errorf("GitTag = %q, want %q", info.GitTag, testData.GitTag)
	}
	if info.GitSha != testData.GitSha {
		t.Errorf("GitSha = %q, want %q", info.GitSha, testData.GitSha)
	}
	if info.BuildSeq != testData.BuildSeq {
		t.Errorf("BuildSeq = %d, want %d", info.BuildSeq, testData.BuildSeq)
	}
}

// TestLoad_FileNotFound 测试文件不存在的情况
func TestLoad_FileNotFound(t *testing.T) {
	err := Load("/nonexistent/path/version.json")
	if err == nil {
		t.Error("Load() with nonexistent file should return error")
	}
}

// TestLoad_InvalidJSON 测试 JSON 格式错误
func TestLoad_InvalidJSON(t *testing.T) {
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")

	// 写入无效的 JSON
	invalidJSON := []byte("{invalid json content")
	if err := os.WriteFile(versionFile, invalidJSON, 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	err := Load(versionFile)
	if err == nil {
		t.Error("Load() with invalid JSON should return error")
	}
}

// TestGet_BeforeLoad 测试在 Load 之前调用 Get
func TestGet_BeforeLoad(t *testing.T) {
	// 重置状态（避免其他测试的影响）
	reset()

	info := Get()
	if info != nil {
		t.Error("Get() before Load() should return nil")
	}
}

// TestGetVersion 测试获取版本字符串
func TestGetVersion(t *testing.T) {
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")

	testData := VersionInfo{
		Version: "2.6.20-e145dbc9-20261208-3250",
	}

	data, err := json.Marshal(testData)
	if err != nil {
		t.Fatalf("Failed to marshal test data: %v", err)
	}

	if err := os.WriteFile(versionFile, data, 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	if err := Load(versionFile); err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	version := GetVersion()
	if version != testData.Version {
		t.Errorf("GetVersion() = %q, want %q", version, testData.Version)
	}
}

// TestGetVersion_BeforeLoad 测试在 Load 之前调用 GetVersion
func TestGetVersion_BeforeLoad(t *testing.T) {
	reset()

	version := GetVersion()
	if version != "" {
		t.Errorf("GetVersion() before Load() = %q, want empty string", version)
	}
}

// TestLoad_MultipleCallsCache 测试多次调用 Load，验证缓存行为
func TestLoad_MultipleCallsCache(t *testing.T) {
	tmpDir := t.TempDir()
	versionFile := filepath.Join(tmpDir, "version.json")

	testData := VersionInfo{
		Version: "1.0.0",
	}

	data, err := json.Marshal(testData)
	if err != nil {
		t.Fatalf("Failed to marshal test data: %v", err)
	}

	if err := os.WriteFile(versionFile, data, 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	// 第一次加载
	if err := Load(versionFile); err != nil {
		t.Fatalf("First Load() failed: %v", err)
	}

	firstInfo := Get()
	if firstInfo == nil {
		t.Fatal("Get() returned nil after Load()")
	}

	// 第二次加载相同文件（应该成功）
	if err := Load(versionFile); err != nil {
		t.Fatalf("Second Load() failed: %v", err)
	}

	secondInfo := Get()
	if secondInfo == nil {
		t.Fatal("Get() returned nil after second Load()")
	}

	// 验证数据一致
	if secondInfo.Version != firstInfo.Version {
		t.Errorf("Version changed after second Load(): got %q, want %q",
			secondInfo.Version, firstInfo.Version)
	}
}
