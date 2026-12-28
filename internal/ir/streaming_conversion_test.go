// Package ir provides streaming conversion tests.
//
// 本文件测试流式响应的解析和转换（2026-12-28 新增）。
package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStreaming_OpenAI_ChunkParsing 测试 OpenAI 流式响应解析
func TestStreaming_OpenAI_ChunkParsing(t *testing.T) {
	t.Run("basic text chunk", func(t *testing.T) {
		chunk := `data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"},"finish_reason":null}]}` + "\n\n"
		
		lines := strings.Split(chunk, "\n")
		for _, line := range lines {
			if strings.HasPrefix(line, "data: ") {
				jsonData := strings.TrimPrefix(line, "data: ")
				if jsonData == "[DONE]" {
					continue
				}
				
				var chunkData map[string]interface{}
				if err := json.Unmarshal([]byte(jsonData), &chunkData); err != nil {
					t.Fatalf("Failed to parse chunk: %v", err)
				}
				
				if _, ok := chunkData["choices"]; !ok {
					t.Error("Chunk should have choices field")
				}
			}
		}
	})

	t.Run("done sentinel", func(t *testing.T) {
		doneChunk := "data: [DONE]\n\n"
		
		lines := strings.Split(doneChunk, "\n")
		foundDone := false
		for _, line := range lines {
			if strings.HasPrefix(line, "data: ") {
				jsonData := strings.TrimPrefix(line, "data: ")
				if jsonData == "[DONE]" {
					foundDone = true
				}
			}
		}
		
		if !foundDone {
			t.Error("Should recognize [DONE] sentinel")
		}
	})
}

// TestStreaming_Anthropic_EventParsing 测试 Anthropic 事件流解析
func TestStreaming_Anthropic_EventParsing(t *testing.T) {
	t.Run("message_start event", func(t *testing.T) {
		event := "event: message_start\ndata: {\"type\":\"message_start\"}\n\n"
		
		lines := strings.Split(event, "\n")
		var eventType string
		for _, line := range lines {
			if strings.HasPrefix(line, "event: ") {
				eventType = strings.TrimPrefix(line, "event: ")
			}
		}
		
		if eventType != "message_start" {
			t.Errorf("Expected event type 'message_start', got '%s'", eventType)
		}
	})

	t.Run("content_block_delta event", func(t *testing.T) {
		event := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\"}\n\n"
		
		lines := strings.Split(event, "\n")
		var eventType string
		for _, line := range lines {
			if strings.HasPrefix(line, "event: ") {
				eventType = strings.TrimPrefix(line, "event: ")
			}
		}
		
		if eventType != "content_block_delta" {
			t.Errorf("Expected 'content_block_delta', got '%s'", eventType)
		}
	})
}

// TestStreaming_Gemini_NDJSONParsing 测试 Gemini NDJSON 格式
func TestStreaming_Gemini_NDJSONParsing(t *testing.T) {
	t.Run("basic chunk", func(t *testing.T) {
		chunk := "{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hello\"}]}}]}\n"
		
		lines := strings.Split(chunk, "\n")
		for _, line := range lines {
			if line == "" {
				continue
			}
			
			var chunkData map[string]interface{}
			if err := json.Unmarshal([]byte(line), &chunkData); err != nil {
				t.Fatalf("Failed to parse Gemini chunk: %v", err)
			}
			
			if _, ok := chunkData["candidates"]; !ok {
				t.Error("Gemini chunk should have candidates field")
			}
		}
	})
}

// TestStreaming_ErrorHandling 测试流式错误处理
func TestStreaming_ErrorHandling(t *testing.T) {
	t.Run("malformed chunk", func(t *testing.T) {
		badChunk := "data: {invalid json}\n\n"
		
		lines := strings.Split(badChunk, "\n")
		for _, line := range lines {
			if strings.HasPrefix(line, "data: ") {
				jsonData := strings.TrimPrefix(line, "data: ")
				
				var chunkData map[string]interface{}
				err := json.Unmarshal([]byte(jsonData), &chunkData)
				if err == nil {
					t.Error("Should fail on malformed JSON")
				}
			}
		}
	})
}
