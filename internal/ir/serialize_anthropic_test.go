package ir

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestSerializeAnthropic_SimpleMessage(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hello"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	if result["model"] != "claude-sonnet-4-20250514" {
		t.Errorf("model = %q, want %q", result["model"], "claude-sonnet-4-20250514")
	}
	if result["max_tokens"] != float64(1024) {
		t.Errorf("max_tokens = %v, want 1024", result["max_tokens"])
	}

	msgs, ok := result["messages"].([]any)
	if !ok {
		t.Fatal("messages is not array")
	}
	if len(msgs) != 1 {
		t.Fatalf("len(messages) = %d, want 1", len(msgs))
	}
	msg := msgs[0].(map[string]any)
	if msg["role"] != "user" {
		t.Errorf("role = %q, want %q", msg["role"], "user")
	}
	if msg["content"] != "hello" {
		t.Errorf("content = %q, want %q", msg["content"], "hello")
	}
}

func TestSerializeAnthropic_AllSamplingFields(t *testing.T) {
	ir := &InternalRequest{
		Model:       "claude-sonnet-4-20250514",
		MaxTokens:   1024,
		Temperature: floatPtr(0.7),
		TopP:        floatPtr(0.9),
		TopK:        intPtr(100),
		Stream:      true,
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	if result["temperature"] != 0.7 {
		t.Errorf("temperature = %v, want 0.7", result["temperature"])
	}
	if result["top_p"] != 0.9 {
		t.Errorf("top_p = %v, want 0.9", result["top_p"])
	}
	if result["top_k"] != float64(100) {
		t.Errorf("top_k = %v, want 100", result["top_k"])
	}
	if result["stream"] != true {
		t.Error("stream != true")
	}
}

func TestSerializeAnthropic_StopSequences(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Stop:      []string{"END", "STOP"},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	stops, ok := result["stop_sequences"].([]any)
	if !ok {
		t.Fatal("stop_sequences is not array")
	}
	if len(stops) != 2 {
		t.Fatalf("len(stop_sequences) = %d, want 2", len(stops))
	}
	if stops[0] != "END" || stops[1] != "STOP" {
		t.Errorf("stop_sequences = %v, want [END, STOP]", stops)
	}
}

func TestSerializeAnthropic_SystemPrompt(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		System:    &SystemPrompt{Content: "You are a helpful assistant."},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	if result["system"] != "You are a helpful assistant." {
		t.Errorf("system = %q, want %q", result["system"], "You are a helpful assistant.")
	}
}

func TestSerializeAnthropic_SystemPromptWithBlocks(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		System: &SystemPrompt{
			Parts: []ContentBlock{
				{Type: "text", Text: "You are a helpful assistant."},
				{Type: "text", Text: "Be concise."},
			},
		},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	system, ok := result["system"].([]any)
	if !ok {
		t.Fatal("system is not array")
	}
	if len(system) != 2 {
		t.Fatalf("len(system) = %d, want 2", len(system))
	}
}

func TestSerializeAnthropic_Tools(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Tools: []ToolDefinition{
			{
				Name:        "get_weather",
				Description: "Get weather for a location",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"location":{"type":"string"}}}`),
			},
		},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "weather"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	tools, ok := result["tools"].([]any)
	if !ok {
		t.Fatal("tools is not array")
	}
	if len(tools) != 1 {
		t.Fatalf("len(tools) = %d, want 1", len(tools))
	}
	tool := tools[0].(map[string]any)
	if tool["name"] != "get_weather" {
		t.Errorf("tool name = %q, want %q", tool["name"], "get_weather")
	}
	if tool["description"] != "Get weather for a location" {
		t.Errorf("description = %q, want %q", tool["description"], "Get weather for a location")
	}
}

func TestSerializeAnthropic_ToolChoice(t *testing.T) {
	tests := []struct {
		name string
		tc   *ToolChoice
		want any
	}{
		// Anthropic 只接受对象形态；裸字符串会被上游 400 拒绝（供应商 36 生产实测）。
		{"auto", &ToolChoice{Type: "auto"}, map[string]any{"type": "auto"}},
		{"none", &ToolChoice{Type: "none"}, map[string]any{"type": "none"}},
		{"any", &ToolChoice{Type: "any"}, map[string]any{"type": "any"}},
		{"openai required", &ToolChoice{Type: "required"}, map[string]any{"type": "any"}},
		{"openai function", &ToolChoice{Type: "function", Name: "get_weather"}, map[string]any{"type": "tool", "name": "get_weather"}},
		{"unknown omitted", &ToolChoice{Type: ""}, nil},
		{"tool with name", &ToolChoice{Type: "tool", Name: "get_weather"}, map[string]any{"type": "tool", "name": "get_weather"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ir := &InternalRequest{
				Model:      "claude-sonnet-4-20250514",
				MaxTokens:  1024,
				ToolChoice: tt.tc,
				Messages: []Message{
					{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
				},
			}

			body, err := SerializeAnthropic(ir)
			if err != nil {
				t.Fatal(err)
			}

			var result map[string]any
			if err := json.Unmarshal(body, &result); err != nil {
				t.Fatal(err)
			}

			tc, present := result["tool_choice"]
			switch want := tt.want.(type) {
			case nil:
				if present {
					t.Errorf("tool_choice = %v, want key omitted", tc)
				}
			case map[string]any:
				tcMap, isObj := tc.(map[string]any)
				if !isObj {
					t.Fatalf("tool_choice = %#v, want JSON object (Anthropic rejects bare strings)", tc)
				}
				if tcMap["type"] != want["type"] {
					t.Errorf("tool_choice.type = %v, want %v", tcMap["type"], want["type"])
				}
				if tcMap["name"] != want["name"] {
					t.Errorf("tool_choice.name = %v, want %v", tcMap["name"], want["name"])
				}
			}
		})
	}
}

func TestSerializeAnthropic_ToolUseBlocks(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "weather"}}},
			{
				Role: "assistant",
				Content: []ContentBlock{
					{Type: "text", Text: "I'll check that for you."},
					{Type: "tool_use", ToolUse: &ToolUse{ID: "toolu_123", Name: "get_weather", Input: json.RawMessage(`{"location":"Tokyo"}`)}},
				},
			},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	msgs := result["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("len(messages) = %d, want 2", len(msgs))
	}

	asstMsg := msgs[1].(map[string]any)
	content := asstMsg["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("len(content) = %d, want 2", len(content))
	}

	toolUse := content[1].(map[string]any)
	if toolUse["type"] != "tool_use" {
		t.Errorf("type = %q, want %q", toolUse["type"], "tool_use")
	}
	if toolUse["id"] != "toolu_123" {
		t.Errorf("id = %q, want %q", toolUse["id"], "toolu_123")
	}
	if toolUse["name"] != "get_weather" {
		t.Errorf("name = %q, want %q", toolUse["name"], "get_weather")
	}
}

func TestSerializeAnthropic_ToolResultBlocks(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Messages: []Message{
			{
				Role: "user",
				Content: []ContentBlock{
					{Type: "tool_result", ToolResult: &ToolResult{
						ToolUseID: "toolu_123",
						Content:   []ContentBlock{{Type: "text", Text: "72 degrees and sunny"}},
						IsError:   false,
					}},
				},
			},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	msgs := result["messages"].([]any)
	msg := msgs[0].(map[string]any)
	content := msg["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("len(content) = %d, want 1", len(content))
	}

	tr := content[0].(map[string]any)
	if tr["type"] != "tool_result" {
		t.Errorf("type = %q, want %q", tr["type"], "tool_result")
	}
	if tr["tool_use_id"] != "toolu_123" {
		t.Errorf("tool_use_id = %q, want %q", tr["tool_use_id"], "toolu_123")
	}
}

func TestSerializeAnthropic_ToolRoleNestedToolResultID(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		outerID  string
		idField  string
		wantID   string
		wantText string
	}{
		{name: "standard nested fallback", idField: "tool_use_id", wantID: "toolu_inner", wantText: "outer\ninner"},
		{name: "minimax nested fallback", provider: "minimax", idField: "tool_call_id", wantID: "toolu_inner", wantText: "outer\ninner"},
		{name: "outer ID takes precedence", outerID: "toolu_outer", idField: "tool_use_id", wantID: "toolu_outer", wantText: "outer\ninner"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := Message{
				Role:       "tool",
				ToolCallID: tt.outerID,
				Content: []ContentBlock{
					{Type: "text", Text: "outer"},
					{Type: "tool_result", ToolResult: &ToolResult{
						ToolUseID: "toolu_inner",
						Content:   []ContentBlock{{Type: "text", Text: "inner"}},
					}},
				},
			}

			out := serializeAnthropicMessage(msg, tt.provider, "", "unknown")
			content := out["content"].([]map[string]any)
			result := content[0]
			if got := result[tt.idField]; got != tt.wantID {
				t.Fatalf("%s = %q, want %q", tt.idField, got, tt.wantID)
			}
			if got := result["content"]; got != tt.wantText {
				t.Fatalf("content = %q, want %q", got, tt.wantText)
			}
		})
	}
}

func TestSerializeAnthropic_Metadata(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		User:      "user123",
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	meta, ok := result["metadata"].(map[string]any)
	if !ok {
		t.Fatal("metadata is not map")
	}
	if meta["user_id"] != "user123" {
		t.Errorf("user_id = %q, want %q", meta["user_id"], "user123")
	}
}

func TestSerializeAnthropic_Thinking(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: 10000},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "what's 2+2"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	thinking := result["thinking"].(map[string]any)
	if thinking["type"] != "enabled" {
		t.Errorf("thinking.type = %q, want %q", thinking["type"], "enabled")
	}
	if thinking["budget_tokens"] != float64(10000) {
		t.Errorf("budget_tokens = %v, want 10000", thinking["budget_tokens"])
	}
}

func TestSerializeAnthropic_ThinkingBlock(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Messages: []Message{
			{
				Role: "assistant",
				Content: []ContentBlock{
					{Type: "thinking", Thinking: &ThinkingBlock{Thinking: "Let me calculate..."}},
					{Type: "text", Text: "The answer is 4."},
				},
			},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	msgs := result["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].([]any)

	thinkingBlock := content[0].(map[string]any)
	if thinkingBlock["type"] != "thinking" {
		t.Errorf("type = %q, want %q", thinkingBlock["type"], "thinking")
	}
	if thinkingBlock["thinking"] != "Let me calculate..." {
		t.Errorf("thinking = %q, want %q", thinkingBlock["thinking"], "Let me calculate...")
	}
}

func TestSerializeAnthropic_CacheControl(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		CacheControl: []CacheControl{
			{Type: "ephemeral"},
		},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	cc := result["cache_control"].(map[string]any)
	if cc["type"] != "ephemeral" {
		t.Errorf("cache_control.type = %q, want %q", cc["type"], "ephemeral")
	}
}

func TestSerializeAnthropic_ImageBlock(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Messages: []Message{
			{
				Role: "user",
				Content: []ContentBlock{
					{Type: "image", Image: &ImageSource{Type: "url", MediaType: "image/png", URL: "https://example.com/image.png"}},
				},
			},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	msgs := result["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].([]any)

	imgBlock := content[0].(map[string]any)
	if imgBlock["type"] != "image" {
		t.Errorf("type = %q, want %q", imgBlock["type"], "image")
	}
	source := imgBlock["source"].(map[string]any)
	if source["url"] != "https://example.com/image.png" {
		t.Errorf("url = %q, want %q", source["url"], "https://example.com/image.png")
	}
}

func TestSerializeAnthropic_Documents(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-sonnet-4-20250514",
		MaxTokens: 1024,
		Documents: []Document{
			{
				Type:   "document",
				Source: DocumentSource{Type: "text", Data: "This is a document."},
				Title:  "Test Doc",
			},
		},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "summarize"}}},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	docs := result["documents"].([]any)
	if len(docs) != 1 {
		t.Fatalf("len(documents) = %d, want 1", len(docs))
	}
	doc := docs[0].(map[string]any)
	if doc["title"] != "Test Doc" {
		t.Errorf("title = %q, want %q", doc["title"], "Test Doc")
	}
}

func TestSerializeAnthropic_NilRequest(t *testing.T) {
	_, err := SerializeAnthropic(nil)
	if err == nil {
		t.Error("expected error for nil request")
	}
}

func TestSerializeAnthropic_RoundTrip(t *testing.T) {
	ir := &InternalRequest{
		Model:       "claude-sonnet-4-20250514",
		MaxTokens:   1024,
		Temperature: floatPtr(0.7),
		TopP:        floatPtr(0.9),
		TopK:        intPtr(100),
		Stream:      false,
		Stop:        []string{"END"},
		System:      &SystemPrompt{Content: "You are a helpful assistant."},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "What's the weather?"}}},
			{
				Role: "assistant",
				Content: []ContentBlock{
					{Type: "thinking", Thinking: &ThinkingBlock{Thinking: "Let me check..."}},
					{Type: "text", Text: "I'll check that for you."},
					{Type: "tool_use", ToolUse: &ToolUse{ID: "toolu_123", Name: "get_weather", Input: json.RawMessage(`{"location":"Tokyo"}`)}},
				},
			},
		},
		Tools: []ToolDefinition{
			{Name: "get_weather", Description: "Get weather", Parameters: json.RawMessage(`{"type":"object"}`)},
		},
		ToolChoice: &ToolChoice{Type: "auto"},
		User:       "user123",
		Thinking:   &ThinkingConfig{Type: "enabled", BudgetTokens: 10000},
		CacheControl: []CacheControl{
			{Type: "ephemeral"},
		},
	}

	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}

	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}

	// Verify key fields
	if result["model"] != "claude-sonnet-4-20250514" {
		t.Errorf("model = %q", result["model"])
	}
	if result["max_tokens"] != float64(1024) {
		t.Errorf("max_tokens = %v", result["max_tokens"])
	}
	if result["system"] != "You are a helpful assistant." {
		t.Errorf("system = %q", result["system"])
	}
	if result["thinking"] == nil {
		t.Error("thinking is nil")
	}
	if result["cache_control"] == nil {
		t.Error("cache_control is nil")
	}
	if len(result["messages"].([]any)) != 2 {
		t.Errorf("len(messages) = %d", len(result["messages"].([]any)))
	}
}

func BenchmarkSerializeAnthropic(b *testing.B) {
	ir := &InternalRequest{
		Model:       "claude-sonnet-4-20250514",
		MaxTokens:   1024,
		Temperature: floatPtr(0.7),
		TopP:        floatPtr(0.9),
		TopK:        intPtr(100),
		Stream:      false,
		Stop:        []string{"END"},
		System:      &SystemPrompt{Content: "You are a helpful assistant."},
		Thinking:    &ThinkingConfig{Type: "enabled", BudgetTokens: 10000},
		CacheControl: []CacheControl{
			{Type: "ephemeral"},
		},
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "What's the weather?"}}},
			{
				Role: "assistant",
				Content: []ContentBlock{
					{Type: "thinking", Thinking: &ThinkingBlock{Thinking: "Let me check..."}},
					{Type: "text", Text: "I'll check that for you."},
					{Type: "tool_use", ToolUse: &ToolUse{ID: "toolu_123", Name: "get_weather", Input: json.RawMessage(`{"location":"Tokyo"}`)}},
				},
			},
			{
				Role: "user",
				Content: []ContentBlock{
					{Type: "tool_result", ToolResult: &ToolResult{
						ToolUseID: "toolu_123",
						Content:   []ContentBlock{{Type: "text", Text: "72 degrees"}},
					}},
				},
			},
		},
		Tools: []ToolDefinition{
			{Name: "get_weather", Description: "Get weather", Parameters: json.RawMessage(`{"type":"object"}`)},
		},
		ToolChoice: &ToolChoice{Type: "auto"},
		User:       "user123",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := SerializeAnthropic(ir)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// Helper
func intPtr(i int) *int {
	return &i
}

// TestSerializeAnthropic_OmittedMaxTokensClampsEffortBudget 钉住 2026-10-01
// 审计反例：OpenAI Chat 形 {"reasoning_effort":"xhigh"} 且省略 max_tokens →
// ParseOpenAI（ParseOpenAI 收顶层 reasoning_effort 字段，映射为
// Reasoning.Effort）→ SerializeAnthropic。序列化默认 max_tokens=4096（DefaultAnthropicMaxTokens
// 只在序列化期生效、不写回 req.MaxTokens），而 effort=xhigh 经 effort 预算表
// 兜出 budget=8192；修复前 wire 对 {max_tokens:4096, budget_tokens:8192}
// 触发 Anthropic `budget_tokens >= max_tokens` 硬 400（ClampRestoredReasoningForAnthropic
// 的 `req.MaxTokens > 0 &&` 守卫令钳制在省略 max_tokens 时永不触发，且本路径
// 不经过该函数）。修复后 budget 必须被钳进界内（4095），与 legacy
// renderAnthropic 同款语义。
func TestSerializeAnthropic_OmittedMaxTokensClampsEffortBudget(t *testing.T) {
	body := []byte(`{"model":"claude-x","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"xhigh"}`)
	req, err := ParseOpenAI(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.MaxTokens > 0 {
		t.Fatalf("fixture sanity: max_tokens must be omitted, got %d", req.MaxTokens)
	}
	out, err := SerializeAnthropic(req)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	mt, ok := result["max_tokens"].(float64)
	if !ok || mt != float64(DefaultAnthropicMaxTokens) {
		t.Fatalf("max_tokens = %v, want serialization default %d", result["max_tokens"], DefaultAnthropicMaxTokens)
	}
	thinking, ok := result["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("thinking block missing, got %v", result["thinking"])
	}
	budget, ok := thinking["budget_tokens"].(float64)
	if !ok {
		t.Fatalf("budget_tokens missing, got %v", thinking)
	}
	if budget >= mt {
		t.Fatalf("budget_tokens(%v) >= max_tokens(%v): invalid wire pair, Anthropic hard 400", budget, mt)
	}
	if budget != float64(DefaultAnthropicMaxTokens-1) {
		t.Fatalf("budget_tokens = %v, want clamped to %d", budget, DefaultAnthropicMaxTokens-1)
	}
}

// TestSerializeAnthropic_ExplicitMaxTokensValidPairUnchanged 钉住修复的第二
// 半约束：显式 max_tokens 且 budget 本就在界内时，钳制必须是 no-op——
// effort 派生 budget（xhigh→8192）与显式 max_tokens=20000 的合法组合逐字不变。
func TestSerializeAnthropic_ExplicitMaxTokensValidPairUnchanged(t *testing.T) {
	ir := &InternalRequest{
		Model:     "claude-x",
		MaxTokens: 20000,
		Reasoning: &ReasoningConfig{Effort: "xhigh"},
		Messages:  []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
	}
	out, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	if result["max_tokens"] != float64(20000) {
		t.Fatalf("max_tokens = %v, want 20000", result["max_tokens"])
	}
	thinking := result["thinking"].(map[string]any)
	if thinking["budget_tokens"] != float64(8192) {
		t.Fatalf("budget_tokens = %v, want untouched 8192", thinking["budget_tokens"])
	}
}

// TestSerializeAnthropic_ToolChoiceRejectsUnsupported —— 12h 审计轮：
// 未知但**非空**的 tool_choice 类型 ⇒ **本地报错**，不得静默省略键。
//
// ★ 为什么这条要存在：省略键 ⇒ 上游收到「无 tool_choice」⇒ 客户端要的约束
//
//	被**静默放宽**（OpenAI 的 tool_choice:{"type":"custom","allowed_tools":[…]}
//	在 Anthropic 出口上完全失效）⇒ 比响亮失败危险得多。
//
// ★ 空类型（""）仍然省略（本来就没有约束可丢）⇒ 与旧行为一致。
func TestSerializeAnthropic_ToolChoiceRejectsUnsupported(t *testing.T) {
	cases := []struct {
		name string
		tc   *ToolChoice
	}{
		{"未知非空类型", &ToolChoice{Type: "custom"}},
		{"命名工具缺名字", &ToolChoice{Type: "tool"}},
		{"OpenAI 命名工具缺名字", &ToolChoice{Type: "function"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ir := &InternalRequest{
				Model:      "claude-sonnet-4-20250514",
				MaxTokens:  1024,
				ToolChoice: tt.tc,
				Messages:   []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
			}
			if _, err := SerializeAnthropic(ir); err == nil {
				t.Fatal("未知/不完整的 tool_choice 必须本地报错（不得静默放宽约束）")
			} else if !errors.Is(err, ErrUnsupportedToolChoice) {
				t.Fatalf("错误必须是 ErrUnsupportedToolChoice（调用方据此判客户端问题），实际：%v", err)
			}
		})
	}
}

// TestSerializeAnthropic_EmptyToolChoiceOmitsKey —— 空类型仍省略键。
func TestSerializeAnthropic_EmptyToolChoiceOmitsKey(t *testing.T) {
	ir := &InternalRequest{
		Model:      "claude-sonnet-4-20250514",
		MaxTokens:  1024,
		ToolChoice: &ToolChoice{Type: ""},
		Messages:   []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
	}
	body, err := SerializeAnthropic(ir)
	if err != nil {
		t.Fatalf("空 tool_choice 不得报错：%v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if _, present := out["tool_choice"]; present {
		t.Errorf("空 tool_choice 应省略该键（写 null 会被上游 400），实际：%v", out["tool_choice"])
	}
}
