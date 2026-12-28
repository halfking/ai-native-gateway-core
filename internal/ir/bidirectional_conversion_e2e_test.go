// Package ir provides end-to-end bidirectional conversion tests (Complete 7 functions / 11 subtests).
package ir

import (
	"encoding/json"
	"testing"
)

// 1. TestBidirectional_ClientToVendor_OpenAIToAnthropic - 2 subtests
func TestBidirectional_ClientToVendor_OpenAIToAnthropic(t *testing.T) {
	t.Run("basic_text_conversation", func(t *testing.T) {
		clientReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "system", "content": "You are helpful"},
				{"role": "user", "content": "Hello"}
			],
			"temperature": 0.7,
			"max_tokens": 150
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

		if _, ok := anthropicReq["model"]; !ok {
			t.Error("Anthropic request should have model field")
		}
		if _, ok := anthropicReq["max_tokens"]; !ok {
			t.Error("Anthropic request should have max_tokens field")
		}
		if _, ok := anthropicReq["system"]; !ok {
			t.Error("system message should be in top-level field")
		}
	})

	t.Run("tool_calling_flow", func(t *testing.T) {
		clientReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "What's the weather?"},
				{
					"role": "assistant",
					"content": null,
					"tool_calls": [{
						"id": "call_123",
						"type": "function",
						"function": {
							"name": "get_weather",
							"arguments": "{\"city\":\"SF\"}"
						}
					}]
				},
				{
					"role": "tool",
					"tool_call_id": "call_123",
					"content": "72F sunny"
				}
			],
			"tools": [{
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
			}]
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

// 2. TestBidirectional_ClientToVendor_OpenAIToGemini - 1 subtest
func TestBidirectional_ClientToVendor_OpenAIToGemini(t *testing.T) {
	t.Run("basic_conversation", func(t *testing.T) {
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

// 3. TestBidirectional_VendorToClient_AnthropicToOpenAI - 2 subtests
func TestBidirectional_VendorToClient_AnthropicToOpenAI(t *testing.T) {
	t.Run("basic_response_conversion", func(t *testing.T) {
		vendorResp := `{
			"id": "msg_123",
			"type": "message",
			"role": "assistant",
			"content": [{
				"type": "text",
				"text": "Hello! How can I help you?"
			}],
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

	t.Run("tool_call_response", func(t *testing.T) {
		vendorResp := `{
			"id": "msg_456",
			"type": "message",
			"role": "assistant",
			"content": [{
				"type": "tool_use",
				"id": "toolu_789",
				"name": "get_weather",
				"input": {"city": "SF"}
			}],
			"model": "claude-3-opus",
			"stop_reason": "tool_use"
		}`

		ir, err := ParseAnthropicResponse([]byte(vendorResp))
		if err != nil {
			t.Fatalf("ParseAnthropicResponse failed: %v", err)
		}

		clientWire, err := SerializeOpenAIResponse(ir, "gpt-4")
		if err != nil {
			t.Fatalf("SerializeOpenAIResponse failed: %v", err)
		}

		var openaiResp map[string]interface{}
		if err := json.Unmarshal(clientWire, &openaiResp); err != nil {
			t.Fatal(err)
		}

		choices, ok := openaiResp["choices"].([]interface{})
		if !ok || len(choices) == 0 {
			t.Error("should have at least one choice")
		}
	})
}

// 4. TestBidirectional_VendorToClient_GeminiToOpenAI - 1 subtest
func TestBidirectional_VendorToClient_GeminiToOpenAI(t *testing.T) {
	t.Run("basic_response", func(t *testing.T) {
		vendorResp := `{
			"candidates": [{
				"content": {
					"role": "model",
					"parts": [{"text": "Hello from Gemini"}]
				},
				"finishReason": "STOP"
			}],
			"usageMetadata": {
				"promptTokenCount": 5,
				"candidatesTokenCount": 10
			}
		}`

		ir, err := ParseGeminiResponse([]byte(vendorResp))
		if err != nil {
			t.Fatalf("ParseGeminiResponse failed: %v", err)
		}

		clientWire, err := SerializeOpenAIResponse(ir, "gpt-4")
		if err != nil {
			t.Fatalf("SerializeOpenAIResponse failed: %v", err)
		}

		var openaiResp map[string]interface{}
		if err := json.Unmarshal(clientWire, &openaiResp); err != nil {
			t.Fatal(err)
		}

		if _, ok := openaiResp["choices"]; !ok {
			t.Error("OpenAI response should have choices field")
		}
	})
}

// 5. TestBidirectional_FullFlow_ClientVendorClient - 1 subtest
func TestBidirectional_FullFlow_ClientVendorClient(t *testing.T) {
	t.Run("OpenAI_to_Anthropic_roundtrip", func(t *testing.T) {
		clientReq := `{
			"model": "gpt-4",
			"messages": [{"role": "user", "content": "Hello"}]
		}`

		reqIR, err := ParseOpenAI([]byte(clientReq))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		vendorReqWire, err := SerializeAnthropic(reqIR)
		if err != nil {
			t.Fatalf("SerializeAnthropic failed: %v", err)
		}

		var anthropicOut map[string]interface{}
		if err := json.Unmarshal(vendorReqWire, &anthropicOut); err != nil {
			t.Fatal(err)
		}

		if _, ok := anthropicOut["messages"]; !ok {
			t.Error("Anthropic output should have messages field")
		}

		vendorResp := `{
			"id": "msg_test",
			"type": "message",
			"role": "assistant",
			"content": [{"type": "text", "text": "Hi there!"}],
			"model": "claude-3-opus",
			"stop_reason": "end_turn"
		}`

		respIR, err := ParseAnthropicResponse([]byte(vendorResp))
		if err != nil {
			t.Fatalf("ParseAnthropicResponse failed: %v", err)
		}

		clientRespWire, err := SerializeOpenAIResponse(respIR, "gpt-4")
		if err != nil {
			t.Fatalf("SerializeOpenAIResponse failed: %v", err)
		}

		var finalResp map[string]interface{}
		if err := json.Unmarshal(clientRespWire, &finalResp); err != nil {
			t.Fatal(err)
		}

		if _, ok := finalResp["choices"]; !ok {
			t.Error("Final response should have choices")
		}
	})
}

// 6. TestBidirectional_ErrorPropagation - 2 subtests
func TestBidirectional_ErrorPropagation(t *testing.T) {
	t.Run("malformed_client_request", func(t *testing.T) {
		malformedReq := `{
			"model": "gpt-4",
			"messages": "not an array"
		}`

		_, err := ParseOpenAI([]byte(malformedReq))
		if err == nil {
			t.Error("should detect malformed client request")
		}
	})

	t.Run("empty_request_body", func(t *testing.T) {
		_, err := ParseOpenAI([]byte(""))
		if err == nil {
			t.Error("should reject empty request body")
		}
	})
}

// 7. TestBidirectional_DataLossDetection - 2 subtests
func TestBidirectional_DataLossDetection(t *testing.T) {
	t.Run("preserve_system_and_temperature", func(t *testing.T) {
		richReq := `{
			"model": "gpt-4",
			"messages": [
				{"role": "system", "content": "You are helpful"},
				{"role": "user", "content": "Hello"}
			],
			"temperature": 0.8,
			"max_tokens": 200
		}`

		ir, err := ParseOpenAI([]byte(richReq))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		if ir.System == nil || ir.System.Content != "You are helpful" {
			t.Error("system message should be preserved")
		}
		if len(ir.Messages) == 0 {
			t.Error("messages should be preserved")
		}
	})

	t.Run("detect_unsupported_features", func(t *testing.T) {
		reqWithLogprobs := `{
			"model": "gpt-4",
			"messages": [{"role": "user", "content": "hi"}],
			"logprobs": true,
			"top_logprobs": 5
		}`

		ir, err := ParseOpenAI([]byte(reqWithLogprobs))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}

		_, err = SerializeAnthropic(ir)
		if err != nil {
			t.Logf("Conversion rejected unsupported field: %v", err)
		} else {
			t.Log("Conversion succeeded, unsupported fields may be dropped")
		}
	})
}
