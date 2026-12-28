// Package ir provides tests for missing protocols (Responses API, Ollama).
//
// 本文件测试 Responses API 和 Ollama 协议的转换（2026-12-28 新增，已修正）。
package ir

import (
	"encoding/json"
	"testing"
)

// TestProtocol_ResponsesAPI_Parsing 测试 Responses API 解析
func TestProtocol_ResponsesAPI_Parsing(t *testing.T) {
	t.Run("basic responses request", func(t *testing.T) {
		// Responses API 使用 "input" 字段，而非 "messages"
		body := `{
			"model": "gpt-4",
			"input": [
				{"role": "user", "content": "Hello"}
			],
			"response_format": {
				"type": "json_object"
			}
		}`
		
		req, err := ParseResponses([]byte(body))
		if err != nil {
			t.Fatalf("ParseResponses failed: %v", err)
		}
		
		if req.Model == "" {
			t.Error("Model should be parsed")
		}
		
		// Responses API 的 input 字段会被解析到 Messages
		if len(req.Messages) == 0 {
			t.Error("Messages should be parsed from input field")
		}
	})

	t.Run("responses with previous_response_id", func(t *testing.T) {
		body := `{
			"model": "gpt-4",
			"input": [
				{"role": "user", "content": "Continue"}
			],
			"previous_response_id": "resp_123"
		}`
		
		req, err := ParseResponses([]byte(body))
		if err != nil {
			t.Fatalf("ParseResponses failed: %v", err)
		}
		
		if req.Model == "" {
			t.Error("Model should be parsed")
		}
		
		if req.PreviousResponseID == "" {
			t.Error("PreviousResponseID should be parsed")
		}
	})
}

// TestProtocol_ResponsesAPI_Serialization 测试 Responses API 序列化
func TestProtocol_ResponsesAPI_Serialization(t *testing.T) {
	t.Run("serialize to responses format", func(t *testing.T) {
		// 先解析一个基本请求
		body := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "Hello"}
			]
		}`
		
		req, err := ParseOpenAI([]byte(body))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}
		
		// 序列化为 Responses 格式
		wire, err := SerializeResponsesRequest(req)
		if err != nil {
			t.Fatalf("SerializeResponsesRequest failed: %v", err)
		}
		
		var out map[string]interface{}
		if err := json.Unmarshal(wire, &out); err != nil {
			t.Fatal(err)
		}
		
		if _, ok := out["model"]; !ok {
			t.Error("Responses request should have model field")
		}
		
		// Responses API 使用 "input" 字段，而非 "messages"
		if _, ok := out["input"]; !ok {
			t.Error("Responses request should have input field (not messages)")
		}
	})
}

// TestProtocol_Ollama_Parsing 测试 Ollama 协议解析
func TestProtocol_Ollama_Parsing(t *testing.T) {
	t.Run("ollama response parsing", func(t *testing.T) {
		body := `{
			"model": "llama2",
			"created_at": "2023-08-04T19:22:45.499127Z",
			"message": {
				"role": "assistant",
				"content": "Hello! How can I help?"
			},
			"done": true,
			"total_duration": 5589157167,
			"prompt_eval_count": 26,
			"eval_count": 298
		}`
		
		resp, err := ParseOllamaResponse([]byte(body))
		if err != nil {
			t.Fatalf("ParseOllamaResponse failed: %v", err)
		}
		
		if resp == nil {
			t.Fatal("Response should not be nil")
		}
		
		// 验证内容被解析
		if len(resp.Content) == 0 {
			t.Error("Response content should not be empty")
		}
	})
}

// TestProtocol_Ollama_Serialization 测试 Ollama 序列化
func TestProtocol_Ollama_Serialization(t *testing.T) {
	t.Run("serialize to ollama format", func(t *testing.T) {
		body := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "Hello"}
			]
		}`
		
		req, err := ParseOpenAI([]byte(body))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}
		
		wire, err := SerializeOllama(req)
		if err != nil {
			t.Fatalf("SerializeOllama failed: %v", err)
		}
		
		var out map[string]interface{}
		if err := json.Unmarshal(wire, &out); err != nil {
			t.Fatal(err)
		}
		
		if _, ok := out["model"]; !ok {
			t.Error("Ollama request should have model field")
		}
		
		if _, ok := out["messages"]; !ok {
			t.Error("Ollama request should have messages field")
		}
	})
}

// TestProtocol_CrossConversion 测试跨协议转换
func TestProtocol_CrossConversion(t *testing.T) {
	t.Run("OpenAI to Responses to OpenAI", func(t *testing.T) {
		original := `{
			"model": "gpt-4",
			"messages": [
				{"role": "user", "content": "Test"}
			]
		}`
		
		// OpenAI -> IR
		ir1, err := ParseOpenAI([]byte(original))
		if err != nil {
			t.Fatalf("ParseOpenAI failed: %v", err)
		}
		
		// IR -> Responses
		responsesWire, err := SerializeResponsesRequest(ir1)
		if err != nil {
			t.Fatalf("SerializeResponsesRequest failed: %v", err)
		}
		
		// 验证 Responses 格式使用 "input" 字段
		var responsesReq map[string]interface{}
		if err := json.Unmarshal(responsesWire, &responsesReq); err != nil {
			t.Fatal(err)
		}
		
		if _, ok := responsesReq["input"]; !ok {
			t.Error("Responses format should use 'input' field")
		}
		
		// Responses -> IR
		ir2, err := ParseResponses(responsesWire)
		if err != nil {
			t.Fatalf("ParseResponses failed: %v", err)
		}
		
		// IR -> OpenAI
		openaiWire, err := SerializeOpenAI(ir2)
		if err != nil {
			t.Fatalf("SerializeOpenAI failed: %v", err)
		}
		
		// 验证往返后数据完整性
		var finalReq map[string]interface{}
		if err := json.Unmarshal(openaiWire, &finalReq); err != nil {
			t.Fatal(err)
		}
		
		if _, ok := finalReq["model"]; !ok {
			t.Error("Model should be preserved after roundtrip")
		}
		
		if _, ok := finalReq["messages"]; !ok {
			t.Error("Messages should be preserved after roundtrip")
		}
	})
}
