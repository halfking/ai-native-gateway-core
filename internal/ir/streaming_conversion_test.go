// Package ir provides streaming conversion tests.
//
// 本文件测试流式响应的解析、序列化与错误处理（2026-12-28 新增）。
//
// 2026-12-28 第二轮审计重写：旧版只对测试内的字面量做 strings.Split /
// json.Unmarshal，从未调用任何 IR API（解析器或序列化器怎样坏都照样绿，
// 属空测假绿）。现改为直接调用 ParseOpenAIStreamChunk /
// ParseAnthropicStreamEvent / ParseGeminiStreamChunk 与 Serialize* 断言
// 真实 wire 行为，并覆盖序列化往返。
package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStreaming_OpenAI_ChunkParsing 测试 OpenAI 流式响应解析
func TestStreaming_OpenAI_ChunkParsing(t *testing.T) {
	t.Run("basic text chunk", func(t *testing.T) {
		raw := `data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"},"finish_reason":null}]}` + "\n\n"

		chunk, err := ParseOpenAIStreamChunk(raw)
		if err != nil {
			t.Fatalf("ParseOpenAIStreamChunk: %v", err)
		}
		if chunk == nil {
			t.Fatal("chunk is nil")
		}
		if chunk.Type != ChunkTypeDelta {
			t.Errorf("Type = %q, want %q", chunk.Type, ChunkTypeDelta)
		}
		if chunk.SourceProtocol != ProtocolOpenAIChat {
			t.Errorf("SourceProtocol = %q, want %q", chunk.SourceProtocol, ProtocolOpenAIChat)
		}
		if chunk.ID != "chatcmpl-123" || chunk.Model != "gpt-4" || chunk.Created != 1234567890 {
			t.Errorf("metadata = id=%q model=%q created=%d", chunk.ID, chunk.Model, chunk.Created)
		}
		if chunk.Delta == nil {
			t.Fatal("Delta is nil")
		}
		if chunk.Delta.Role != "assistant" {
			t.Errorf("Delta.Role = %q, want assistant", chunk.Delta.Role)
		}
		if chunk.Delta.Content != "Hello" {
			t.Errorf("Delta.Content = %q, want Hello", chunk.Delta.Content)
		}

		// 序列化回 OpenAI SSE，再解析一次确认内容不丢。
		wire := chunk.SerializeOpenAI("", "", 0)
		if !strings.HasPrefix(wire, "data: ") || !strings.HasSuffix(wire, "\n\n") {
			t.Fatalf("SerializeOpenAI wire = %q, want data: ... SSE frame", wire)
		}
		roundtrip, err := ParseOpenAIStreamChunk(wire)
		if err != nil {
			t.Fatalf("re-parse serialized chunk: %v", err)
		}
		if roundtrip.Delta == nil || roundtrip.Delta.Content != "Hello" {
			t.Errorf("roundtrip content = %#v, want Hello", roundtrip.Delta)
		}
	})

	t.Run("done sentinel", func(t *testing.T) {
		chunk, err := ParseOpenAIStreamChunk("data: [DONE]")
		if err != nil {
			t.Fatalf("ParseOpenAIStreamChunk([DONE]): %v", err)
		}
		if chunk.Type != ChunkTypeDone {
			t.Errorf("Type = %q, want %q", chunk.Type, ChunkTypeDone)
		}
		if got := chunk.SerializeOpenAI("chatcmpl-123", "gpt-4", 123); got != "data: [DONE]\n\n" {
			t.Errorf("SerializeOpenAI(done) = %q", got)
		}
	})
}

// TestStreaming_Anthropic_EventParsing 测试 Anthropic 事件流解析
func TestStreaming_Anthropic_EventParsing(t *testing.T) {
	t.Run("message_start event", func(t *testing.T) {
		data := []byte(`{"type":"message_start","message":{"id":"msg_123","model":"claude-3-5-sonnet","usage":{"input_tokens":10,"output_tokens":0}}}`)

		chunk, err := ParseAnthropicStreamEvent("message_start", data)
		if err != nil {
			t.Fatalf("ParseAnthropicStreamEvent: %v", err)
		}
		if chunk.Type != ChunkTypeUsage {
			t.Errorf("Type = %q, want %q", chunk.Type, ChunkTypeUsage)
		}
		if chunk.SourceProtocol != ProtocolAnthropicMessages {
			t.Errorf("SourceProtocol = %q, want %q", chunk.SourceProtocol, ProtocolAnthropicMessages)
		}
		if chunk.ID != "msg_123" || chunk.Model != "claude-3-5-sonnet" {
			t.Errorf("metadata = id=%q model=%q", chunk.ID, chunk.Model)
		}
		if chunk.Usage == nil || chunk.Usage.PromptTokens != 10 {
			t.Errorf("Usage = %#v, want PromptTokens=10", chunk.Usage)
		}
	})

	t.Run("content_block_delta event", func(t *testing.T) {
		data := []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`)

		chunk, err := ParseAnthropicStreamEvent("content_block_delta", data)
		if err != nil {
			t.Fatalf("ParseAnthropicStreamEvent: %v", err)
		}
		if chunk.Type != ChunkTypeDelta {
			t.Errorf("Type = %q, want %q", chunk.Type, ChunkTypeDelta)
		}
		if chunk.Delta == nil || chunk.Delta.Content != "Hi" {
			t.Fatalf("Delta = %#v, want Content=Hi", chunk.Delta)
		}

		// 跨协议序列化：Anthropic delta → OpenAI SSE 应保留文本。
		wire := chunk.SerializeOpenAI("chatcmpl-123", "gpt-4", 123)
		if !strings.Contains(wire, `"content":"Hi"`) {
			t.Errorf("SerializeOpenAI output missing content: %q", wire)
		}
	})

	t.Run("message_stop event", func(t *testing.T) {
		chunk, err := ParseAnthropicStreamEvent("message_stop", []byte(`{"type":"message_stop"}`))
		if err != nil {
			t.Fatalf("ParseAnthropicStreamEvent: %v", err)
		}
		if chunk.Type != ChunkTypeDone {
			t.Errorf("Type = %q, want %q", chunk.Type, ChunkTypeDone)
		}
		if wire := chunk.SerializeAnthropic("msg_123", "claude-3-5-sonnet"); !strings.Contains(wire, "event: message_stop") {
			t.Errorf("SerializeAnthropic(done) = %q, want message_stop event", wire)
		}
	})
}

// TestStreaming_Gemini_NDJSONParsing 测试 Gemini NDJSON 格式
func TestStreaming_Gemini_NDJSONParsing(t *testing.T) {
	t.Run("basic chunk", func(t *testing.T) {
		line := `data: {"candidates":[{"content":{"parts":[{"text":"Hello"}],"role":"model"},"index":0}],"modelVersion":"gemini-2.5-pro"}`

		chunk, err := ParseGeminiStreamChunk(line)
		if err != nil {
			t.Fatalf("ParseGeminiStreamChunk: %v", err)
		}
		if chunk.Type != ChunkTypeDelta {
			t.Errorf("Type = %q, want %q", chunk.Type, ChunkTypeDelta)
		}
		if chunk.SourceProtocol != ProtocolGeminiGenerate {
			t.Errorf("SourceProtocol = %q, want %q", chunk.SourceProtocol, ProtocolGeminiGenerate)
		}
		if chunk.Model != "gemini-2.5-pro" {
			t.Errorf("Model = %q, want gemini-2.5-pro", chunk.Model)
		}
		if chunk.Delta == nil || chunk.Delta.Content != "Hello" {
			t.Fatalf("Delta = %#v, want Content=Hello", chunk.Delta)
		}

		// 序列化回 Gemini wire，应仍是合法 data: 帧且含文本。
		wire := chunk.SerializeGemini()
		if !strings.HasPrefix(wire, "data: ") {
			t.Fatalf("SerializeGemini wire = %q, want data: prefix", wire)
		}
		payload := strings.TrimSpace(strings.TrimPrefix(wire, "data: "))
		var out map[string]any
		if err := json.Unmarshal([]byte(payload), &out); err != nil {
			t.Fatalf("SerializeGemini payload not JSON: %v (%q)", err, payload)
		}
		if !strings.Contains(payload, `"text":"Hello"`) {
			t.Errorf("SerializeGemini payload missing text: %s", payload)
		}
	})
}

// TestStreaming_ErrorHandling 测试流式错误处理
func TestStreaming_ErrorHandling(t *testing.T) {
	t.Run("malformed chunk", func(t *testing.T) {
		if _, err := ParseOpenAIStreamChunk("data: {invalid json}"); err == nil {
			t.Error("ParseOpenAIStreamChunk should reject malformed JSON")
		}
		if _, err := ParseAnthropicStreamEvent("content_block_delta", []byte("{invalid json")); err == nil {
			t.Error("ParseAnthropicStreamEvent should reject malformed JSON")
		}
		if _, err := ParseGeminiStreamChunk("data: {invalid json"); err == nil {
			t.Error("ParseGeminiStreamChunk should reject malformed JSON")
		}
	})

	t.Run("unknown anthropic event", func(t *testing.T) {
		if _, err := ParseAnthropicStreamEvent("mystery_event", []byte(`{"type":"mystery_event"}`)); err == nil {
			t.Error("ParseAnthropicStreamEvent should reject unknown event type")
		}
	})

	t.Run("openai in-band error frame", func(t *testing.T) {
		chunk, err := ParseOpenAIStreamChunk(`data: {"error":{"message":"upstream boom","type":"server_error"}}`)
		if err != nil {
			t.Fatalf("ParseOpenAIStreamChunk: %v", err)
		}
		if chunk.Type != ChunkTypeError {
			t.Fatalf("Type = %q, want %q", chunk.Type, ChunkTypeError)
		}
		if chunk.Error == nil || chunk.Error.Message != "upstream boom" {
			t.Fatalf("Error = %#v, want message=upstream boom", chunk.Error)
		}
		// 错误帧转换成 Anthropic 事件应是 error 事件。
		wire := chunk.SerializeAnthropic("msg_123", "claude-3-5-sonnet")
		if !strings.Contains(wire, "event: error") || !strings.Contains(wire, "upstream boom") {
			t.Errorf("SerializeAnthropic(error) = %q, want error event with message", wire)
		}
	})
}
