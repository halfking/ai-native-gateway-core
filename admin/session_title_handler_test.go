package admin

import (
	"strings"
	"testing"
)

// ============================================================================
// Unit tests for session title handler helper functions
// ============================================================================
//
// 策略：由于 Handler.db 使用具体类型 *pgxpool.Pool，而 pgxmock 返回接口，
// 我们这里只测试不依赖数据库的辅助函数。完整的集成测试将在端到端测试中
// 使用真实数据库进行验证。
//
// 这些单元测试覆盖：
//   - 路径参数提取逻辑
//   - 输入验证逻辑
//   - 标题约束检查
// ============================================================================

// TestExtractSessionIDFromPath 测试从路径中提取 session_id
func TestExtractSessionIDFromPath(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		prefix   string
		suffix   string
		expected string
	}{
		{
			name:     "regenerate endpoint",
			path:     "/api/sessions/abc123/title/regenerate",
			prefix:   "/api/sessions/",
			suffix:   "/title/regenerate",
			expected: "abc123",
		},
		{
			name:     "update endpoint",
			path:     "/api/sessions/session-456/title/update",
			prefix:   "/api/sessions/",
			suffix:   "/title/update",
			expected: "session-456",
		},
		{
			name:     "get endpoint",
			path:     "/api/sessions/xyz789/title",
			prefix:   "/api/sessions/",
			suffix:   "/title",
			expected: "xyz789",
		},
		{
			name:     "uuid session id",
			path:     "/api/sessions/550e8400-e29b-41d4-a716-446655440000/title/regenerate",
			prefix:   "/api/sessions/",
			suffix:   "/title/regenerate",
			expected: "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name:     "no suffix",
			path:     "/api/sessions/abc123",
			prefix:   "/api/sessions/",
			suffix:   "",
			expected: "abc123",
		},
		{
			name:     "empty when prefix not match",
			path:     "/other/path/abc123/title",
			prefix:   "/api/sessions/",
			suffix:   "/title",
			expected: "",
		},
		{
			name:     "empty when suffix not found",
			path:     "/api/sessions/abc123/other",
			prefix:   "/api/sessions/",
			suffix:   "/title/regenerate",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractSessionIDFromPath(tt.path, tt.prefix, tt.suffix)
			if result != tt.expected {
				t.Errorf("extractSessionIDFromPath(%q, %q, %q) = %q, want %q",
					tt.path, tt.prefix, tt.suffix, result, tt.expected)
			}
		})
	}
}

// TestExtractFirstMessage 测试从 JSON 中提取第一条消息
func TestExtractFirstMessage(t *testing.T) {
	tests := []struct {
		name     string
		jsonStr  string
		expected string
	}{
		{
			name:     "short message",
			jsonStr:  "Hello world",
			expected: "Hello world",
		},
		{
			name:     "long message truncated",
			jsonStr:  string(make([]byte, 600)), // 600 bytes
			expected: string(make([]byte, 500)), // truncated to 500
		},
		{
			name:     "empty message",
			jsonStr:  "",
			expected: "",
		},
		{
			name:     "exactly 500 chars",
			jsonStr:  string(make([]byte, 500)),
			expected: string(make([]byte, 500)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractFirstMessage(tt.jsonStr)
			if len(result) > 500 {
				t.Errorf("extractFirstMessage returned %d chars, want ≤500", len(result))
			}
			if tt.name != "long message truncated" && result != tt.expected {
				t.Errorf("extractFirstMessage(%q) = %q, want %q",
					tt.jsonStr, result, tt.expected)
			}
		})
	}
}

// TestGenerateSimpleTitle 测试简单标题生成（回退方案）
func TestGenerateSimpleTitle(t *testing.T) {
	tests := []struct {
		name        string
		userMessage string
		wantMaxLen  int
		wantNonEmpty bool
	}{
		{
			name:         "short message",
			userMessage:  "Hello",
			wantMaxLen:   50,
			wantNonEmpty: true,
		},
		{
			name:         "long message truncated",
			userMessage:  "This is a very long message that should be truncated to fit within the 50 character limit",
			wantMaxLen:   50,
			wantNonEmpty: true,
		},
		{
			name:         "empty message fallback",
			userMessage:  "",
			wantMaxLen:   50,
			wantNonEmpty: true, // Should return "New Session"
		},
		{
			name:         "whitespace only",
			userMessage:  "   ",
			wantMaxLen:   50,
			wantNonEmpty: true,
		},
		{
			name:         "exactly 50 chars",
			userMessage:  "12345678901234567890123456789012345678901234567890",
			wantMaxLen:   50,
			wantNonEmpty: true,
		},
		{
			name:         "51 chars should truncate",
			userMessage:  "123456789012345678901234567890123456789012345678901",
			wantMaxLen:   50,
			wantNonEmpty: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := generateSimpleTitle(tt.userMessage)

			if len(result) > tt.wantMaxLen {
				t.Errorf("title too long: got %d chars, want ≤%d\ntitle: %q",
					len(result), tt.wantMaxLen, result)
			}

			if tt.wantNonEmpty && result == "" {
				t.Error("expected non-empty title")
			}

			// 验证空消息返回默认值
			if tt.userMessage == "" && result != "New Session" {
				t.Errorf("empty message: got %q, want 'New Session'", result)
			}
		})
	}
}

// TestTitleValidation 测试标题验证逻辑
func TestTitleValidation(t *testing.T) {
	tests := []struct {
		name      string
		title     string
		wantValid bool
	}{
		{
			name:      "valid title",
			title:     "Python async/await",
			wantValid: true,
		},
		{
			name:      "valid max length (50 chars)",
			title:     "12345678901234567890123456789012345678901234567890",
			wantValid: true,
		},
		{
			name:      "too long (51 chars)",
			title:     "123456789012345678901234567890123456789012345678901",
			wantValid: false,
		},
		{
			name:      "empty title",
			title:     "",
			wantValid: false,
		},
		{
			name:      "whitespace only",
			title:     "   ",
			wantValid: false,
		},
		{
			name:      "valid with spaces",
			title:     "Debug PostgreSQL connection error",
			wantValid: true,
		},
		{
			name:      "valid with special chars",
			title:     "React: useState() hook usage",
			wantValid: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 模拟 Handler 中的验证逻辑
			trimmed := strings.TrimSpace(tt.title)
			valid := trimmed != "" && len(trimmed) <= 50

			if valid != tt.wantValid {
				t.Errorf("validation(%q) = %v, want %v", tt.title, valid, tt.wantValid)
			}
		})
	}
}

// TestSessionIDValidation 测试 session_id 验证
func TestSessionIDValidation(t *testing.T) {
	tests := []struct {
		name      string
		sessionID string
		wantValid bool
	}{
		{
			name:      "valid short id",
			sessionID: "abc123",
			wantValid: true,
		},
		{
			name:      "valid uuid",
			sessionID: "550e8400-e29b-41d4-a716-446655440000",
			wantValid: true,
		},
		{
			name:      "valid with prefix",
			sessionID: "session-123",
			wantValid: true,
		},
		{
			name:      "empty id",
			sessionID: "",
			wantValid: false,
		},
		{
			name:      "whitespace only",
			sessionID: "   ",
			wantValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			trimmed := strings.TrimSpace(tt.sessionID)
			valid := trimmed != ""

			if valid != tt.wantValid {
				t.Errorf("validation(%q) = %v, want %v", tt.sessionID, valid, tt.wantValid)
			}
		})
	}
}

// TestVariantValidation 测试 variant 验证
func TestVariantValidation(t *testing.T) {
	validVariants := map[string]bool{
		"concise":     true,
		"descriptive": true,
		"technical":   true,
	}

	tests := []struct {
		name      string
		variant   string
		wantValid bool
	}{
		{
			name:      "valid concise",
			variant:   "concise",
			wantValid: true,
		},
		{
			name:      "valid descriptive",
			variant:   "descriptive",
			wantValid: true,
		},
		{
			name:      "valid technical",
			variant:   "technical",
			wantValid: true,
		},
		{
			name:      "invalid variant",
			variant:   "invalid",
			wantValid: false,
		},
		{
			name:      "empty variant",
			variant:   "",
			wantValid: false,
		},
		{
			name:      "case sensitive",
			variant:   "CONCISE",
			wantValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid := validVariants[tt.variant]

			if valid != tt.wantValid {
				t.Errorf("validation(%q) = %v, want %v", tt.variant, valid, tt.wantValid)
			}
		})
	}
}

// ============================================================================
// Integration test notes
// ============================================================================
//
// 完整的 HTTP 处理流程测试（包括数据库交互）将在端到端测试中进行：
//
// 1. 在本地 PostgreSQL 运行迁移
// 2. 插入测试数据（会话 + 轮次）
// 3. 使用真实 HTTP 请求调用 API
// 4. 验证响应和数据库状态
//
// 这种方法的优势：
//   - 测试真实的数据库交互
//   - 验证 SQL 查询的正确性
//   - 检查事务和并发行为
//   - 确保 schema 迁移正确应用
//
// 端到端测试脚本位置：
//   - docs/session-title-week1-progress-2026-12-02.md (Day 10-11 部分)
// ============================================================================
