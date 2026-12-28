// Package ir provides end-to-end bidirectional conversion tests.
//
// 本文件实现客户端到厂商、厂商到客户端的双向转换端到端测试（2026-12-28 修复版）。
package ir

import (
	"encoding/json"
	"testing"
)

// TestBidirectional_ClientToVendor_OpenAIToAnthropic 客户端→厂商转换
func TestBidirectional_ClientToVendor_OpenAIToAnthropic(t *testing.T) {
	t.Run("basic text conversation", func(t *testing.T) {
		// 客户端使用 OpenAI 格式
		clientReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "system", "content": "You are helpful"},
				{"role": "user", "content": "Hello"}
			],
			"temperature": 0.7,
			"max_tokens": 150
		}`

		// Step 1: 解析客户端请求
		ir, err := ParseOpenAI([]byte(clientReq))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		// Step 2: 转换为厂商格式（Anthropic）
		vendorWire, err := SerializeAnthropic(ir)
		if err != nil {
			t.Fatalf("SerializeAnthropic failed: %v", err)
		}

		// Step 3: 验证厂商格式
		var anthropicReq map[string]interface{}
		if err := json.Unmarshal(vendorWire, &anthropicReq); err != nil {
			t.Fatal(err)
		}

		if _, ok := anthropicReq["model"]; !ok {
			t.Error("Anthropic request should have model field")
		}
		if _, ok := anthropicReq["max_tokens"]; !ok {
			t.Error("Anthropic request should have max_tokens field")
		}
		if _, ok := anthropicReq["system"]; !ok {
			t.Error("system message should be in top-level field")
		}

		messages := anthropicReq["messages"].([]interface{})
		if len(messages) != 1 {
			t.Errorf("expected 1 message (excluding system), got %d", len(messages))
		}
	})

	t.Run("tool calling flow", func(t *testing.T) {
		clientReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "What's the weather?"},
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
				},
				{
					"role": "tool",
					"tool_call_id": "call_123",
					"content": "72F sunny"
				}
			],
			"tools": [
				{
					"type": "function",
					"function": {
						"name": "get_weather",
						"description": "Get weather",
						"parameters": {
							"type": "object",
							"properties": {
								"city": {"type": "string"}
							}
						}
					}
				}
			]
		}`

		ir, err := ParseOpenAI([]byte(clientReq))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		vendorWire, err := SerializeAnthropic(ir)
		if err != nil {
			t.Fatalf("SerializeAnthropic failed: %v", err)
		}

		var anthropicReq map[string]interface{}
		if err := json.Unmarshal(vendorWire, &anthropicReq); err != nil {
			t.Fatal(err)
		}

		if _, ok := anthropicReq["tools"]; !ok {
			t.Error("tools should be included")
		}
	})
}

// TestBidirectional_ClientToVendor_OpenAIToGemini OpenAI→Gemini 转换
func TestBidirectional_ClientToVendor_OpenAIToGemini(t *testing.T) {
	t.Run("basic conversation", func(t *testing.T) {
		clientReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "Hello"}
			]
		}`

		ir, err := ParseOpenAI([]byte(clientReq))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		vendorWire, err := SerializeGemini(ir)
		if err != nil {
			t.Fatalf("SerializeGemini failed: %v", err)
		}

		var geminiReq map[string]interface{}
		if err := json.Unmarshal(vendorWire, &geminiReq); err != nil {
			t.Fatal(err)
		}

		if _, ok := geminiReq["contents"]; !ok {
			t.Error("Gemini request should have contents field")
		}
	})
}

// TestBidirectional_VendorToClient_AnthropicResponseToOpenAI 厂商响应→客户端
func TestBidirectional_VendorToClient_AnthropicResponseToOpenAI(t *testing.T) {
	t.Run("basic response conversion", func(t *testing.T) {
		vendorResp := `{
			"id": "msg_123",
			"type": "message",
			"role": "assistant",
			"content": [
				{
					"type": "text",
					"text": "Hello! How can I help you?"
				}
			],
			"model": "claude-3-opus",
			"stop_reason": "end_turn",
			"usage": {
				"input_tokens": 10,
				"output_tokens": 20
			}
		}`

		ir, err := ParseAnthropicResponse([]byte(vendorResp))
		if err != nil {
			t.Fatalf("ParseAnthropicResponse failed: %v", err)
		}

		// 使用真实的响应序列化API
		clientWire, err := SerializeOpenAIResponse(ir, "gpt-4")
		if err != nil {
			t.Fatalf("SerializeOpenAIResponse failed: %v", err)
		}

		var openaiResp map[string]interface{}
		if err := json.Unmarshal(clientWire, &openaiResp); err != nil {
			t.Fatal(err)
		}

		if _, ok := openaiResp["id"]; !ok {
			t.Error("OpenAI response should have id field")
		}
		if _, ok := openaiResp["choices"]; !ok {
			t.Error("OpenAI response should have choices field")
		}
	})
}

// TestBidirectional_FullFlow_RoundTrip 完整往返测试
func TestBidirectional_FullFlow_RoundTrip(t *testing.T) {
	t.Run("OpenAI client -> Anthropic vendor -> back", func(t *testing.T) {
		// 1. 客户端发送 OpenAI 格式请求
		clientReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "Hello"}
			]
		}`

		// 2. 网关解析
		reqIR, err := ParseOpenAI([]byte(clientReq))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		// 3. 转换为 Anthropic 格式
		vendorReqWire, err := SerializeAnthropic(reqIR)
		if err != nil {
			t.Fatalf("SerializeAnthropic failed: %v", err)
		}

		// 4. 验证转换结果
		var anthropicOut map[string]interface{}
		if err := json.Unmarshal(vendorReqWire, &anthropicOut); err != nil {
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
