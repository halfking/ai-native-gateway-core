// Package ir provides vendor-specific rule compliance tests.
//
// 本文件实现各厂商协议规则的显式验证测试（2026-12-28 新增，P0 修正版）。
package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestVendor_OpenAI_MandatoryFields 验证 OpenAI 协议的必填字段
func TestVendor_OpenAI_MandatoryFields(t *testing.T) {
	t.Run("model field preserved in serialization", func(t *testing.T) {
		body := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "hello"}
			]
		}`
		req, err := ParseOpenAI([]byte(body))
		if err != nil {
			t.Fatal(err)
		}

		wire, err := SerializeOpenAI(req)
		if err != nil {
			t.Fatal(err)
		}

		var out map[string]interface{}
		if err := json.Unmarshal(wire, &out); err != nil {
			t.Fatal(err)
		}
		if _, ok := out["model"]; !ok {
			t.Error("serialized OpenAI request must include model")
		}
	})
}

// TestVendor_OpenAI_ToolCallIntegrity 验证工具调用的完整性
func TestVendor_OpenAI_ToolCallIntegrity(t *testing.T) {
	t.Run("tool_calls parsing", func(t *testing.T) {
		body := `{
			"model": "gpt-4",
			"messages": [
				{
					"role": "assistant",
					"content": null,
					"tool_calls": [
						{
							"id": "call_123",
							"type": "function",
							"function": {
								"name": "get_weather",
								"arguments": "{\"city\":\"SF\"}"
							}
						}
					]
				}
			]
		}`
		req, err := ParseOpenAI([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Messages) == 0 {
			t.Fatal("messages should not be empty")
		}

		msg := req.Messages[0]
		if len(msg.ToolCalls) == 0 {
			t.Fatal("tool_calls should be parsed")
		}

		tc := msg.ToolCalls[0]
		if tc.ID == "" {
			t.Error("tool call ID must not be empty")
		}
		if tc.Function.Name == "" {
			t.Error("function name must not be empty")
		}
	})
}

// TestVendor_Anthropic_MandatoryFields 验证 Anthropic 协议的必填字段
func TestVendor_Anthropic_MandatoryFields(t *testing.T) {
	t.Run("max_tokens in serialization", func(t *testing.T) {
		body := `{
			"model": "claude-3-opus",
			"max_tokens": 100,
			"messages": [
				{"role": "user", "content": "hello"}
			]
		}`
		req, err := ParseAnthropic([]byte(body))
		if err != nil {
			t.Fatal(err)
		}

		wire, err := SerializeAnthropic(req)
		if err != nil {
			t.Fatal(err)
		}

		var out map[string]interface{}
		if err := json.Unmarshal(wire, &out); err != nil {
			t.Fatal(err)
		}
		if _, ok := out["max_tokens"]; !ok {
			t.Error("Anthropic request must include max_tokens")
		}
	})
}

// TestVendor_DataIntegrity_SystemMessage 验证 system 消息的保留
func TestVendor_DataIntegrity_SystemMessage(t *testing.T) {
	t.Run("openai system message", func(t *testing.T) {
		body := `{
			"model": "gpt-4",
			"messages": [
				{"role": "system", "content": "You are helpful"},
				{"role": "user", "content": "hi"}
			]
		}`
		req, err := ParseOpenAI([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		// System 是 *SystemPrompt 类型
		if req.System == nil {
			t.Error("system message should be preserved")
		} else if req.System.Content != "You are helpful" {
			t.Errorf("got system %q, want 'You are helpful'", req.System.Content)
		}
	})

	t.Run("anthropic system field", func(t *testing.T) {
		body := `{
			"model": "claude-3",
			"max_tokens": 100,
			"system": "You are helpful",
			"messages": [
				{"role": "user", "content": "hi"}
			]
		}`
		req, err := ParseAnthropic([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if req.System == nil {
			t.Fatal("system should not be nil")
		}
		if req.System.Content != "You are helpful" {
			t.Errorf("got system %q, want 'You are helpful'", req.System.Content)
		}
	})
}

// TestVendor_ErrorHandling_MalformedJSON 验证错误处理
func TestVendor_ErrorHandling_MalformedJSON(t *testing.T) {
	body := `{"model": "gpt-4", "messages": [}`
	_, err := ParseOpenAI([]byte(body))
	if err == nil {
		t.Error("malformed JSON should be rejected")
	}
}

// TestVendor_Boundary_EmptyContent 验证边界值
func TestVendor_Boundary_EmptyContent(t *testing.T) {
	body := `{
		"model": "gpt-4",
		"messages": [
			{"role": "user", "content": ""}
		]
	}`
	req, err := ParseOpenAI([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) == 0 {
		t.Fatal("messages should not be empty")
	}
	// 验证空内容被正确处理
	if len(req.Messages[0].Content) > 0 {
		if req.Messages[0].Content[0].Text != "" {
			t.Errorf("got content %q, want empty string", req.Messages[0].Content[0].Text)
		}
	}
}

// TestVendor_Boundary_LongContent 验证长文本
func TestVendor_Boundary_LongContent(t *testing.T) {
	longText := strings.Repeat("a", 10000)
	body := `{
		"model": "gpt-4",
		"messages": [
			{"role": "user", "content": "` + longText + `"}
		]
	}`
	req, err := ParseOpenAI([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) == 0 {
		t.Fatal("messages should not be empty")
	}
	if len(req.Messages[0].Content) == 0 {
		t.Fatal("content should not be empty")
	}
	if req.Messages[0].Content[0].Text != longText {
		t.Error("long text not preserved correctly")
	}
}

// TestVendor_Roundtrip_OpenAIToAnthropic 验证双向转换（简化版）
func TestVendor_Roundtrip_OpenAIToAnthropic(t *testing.T) {
	t.Run("basic message conversion", func(t *testing.T) {
		openaiBody := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "Hello"}
			]
		}`

		// 步骤 1：解析 OpenAI 格式
		ir, err := ParseOpenAI([]byte(openaiBody))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		// 步骤 2：转换为 Anthropic 格式
		anthropicWire, err := SerializeAnthropic(ir)
		if err != nil {
			t.Fatalf("SerializeAnthropic failed: %v", err)
		}

		// 步骤 3：验证 Anthropic 格式包含必要字段
		var anthropicOut map[string]interface{}
		if err := json.Unmarshal(anthropicWire, &anthropicOut); err != nil {
			t.Fatal(err)
		}

		if _, ok := anthropicOut["messages"]; !ok {
			t.Error("Anthropic output should have messages field")
		}

		if _, ok := anthropicOut["max_tokens"]; !ok {
			t.Error("Anthropic output should have max_tokens field")
		}
	})
}

// TestVendor_Roundtrip_AnthropicToOpenAI 验证反向转换
func TestVendor_Roundtrip_AnthropicToOpenAI(t *testing.T) {
	t.Run("basic message conversion", func(t *testing.T) {
		anthropicBody := `{
			"model": "claude-3-opus",
			"max_tokens": 100,
			"messages": [
				{"role": "user", "content": "Hello"}
			]
		}`

		// 步骤 1：解析 Anthropic 格式
		ir, err := ParseAnthropic([]byte(anthropicBody))
		if err != nil {
			t.Fatalf("ParseAnthropic failed: %v", err)
		}

		// 步骤 2：转换为 OpenAI 格式
		openaiWire, err := SerializeOpenAI(ir)
		if err != nil {
			t.Fatalf("SerializeOpenAI failed: %v", err)
		}

		// 步骤 3：验证 OpenAI 格式包含必要字段
		var openaiOut map[string]interface{}
		if err := json.Unmarshal(openaiWire, &openaiOut); err != nil {
			t.Fatal(err)
		}

		if _, ok := openaiOut["messages"]; !ok {
			t.Error("OpenAI output should have messages field")
		}

		if _, ok := openaiOut["model"]; !ok {
			t.Error("OpenAI output should have model field")
		}
	})
}

// TestNegativeControl_ShouldFail 负控测试：非法输入必须被拒绝（返回 error）。
//
// 2026-12-28 第二轮审计修正：旧版无条件 t.Skip 后接一个"故意错误"的断言，
// 永远不会执行，等于没有负控；commit 641ba6fdcc 却称其"验证失败检测能力"。
// 现改为会真实执行的负控：畸形/字段类型错误的请求体必须让解析器报错，
// 防止解析器对非法输入静默成功（吞错）。
func TestNegativeControl_ShouldFail(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "malformed json",
			body: `{"model":"gpt-4","messages":[{"role":"user","content":"hi"}`,
		},
		{
			name: "messages wrong type",
			body: `{"model":"gpt-4","messages":"not-an-array"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseOpenAI([]byte(tc.body)); err == nil {
				t.Errorf("ParseOpenAI(%s) succeeded, want error", tc.name)
			}
		})
	}
}
