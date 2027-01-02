package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseGeminiResponse_CarriesThoughtSignatureOnToolCall(t *testing.T) {
	body := []byte(`{
		"candidates": [{
			"content": {"role": "model", "parts": [
				{"functionCall": {"name": "get_weather", "args": {"city": "Beijing"}}, "thoughtSignature": "SIG-ONE"},
				{"functionCall": {"name": "get_time", "args": {}}}
			]},
			"finishReason": "STOP"
		}],
		"modelVersion": "gemini-3-pro"
	}`)
	resp, err := ParseGeminiResponse(body)
	if err != nil {
		t.Fatalf("ParseGeminiResponse: %v", err)
	}
	if len(resp.Content) != 2 || len(resp.ToolCalls) != 2 {
		t.Fatalf("content=%d toolcalls=%d, want 2/2", len(resp.Content), len(resp.ToolCalls))
	}
	if resp.Content[0].ID != "gemini_call_get_weather_0" {
		t.Errorf("signed call ID = %q, want plain gemini_call_get_weather_0 (never fold signature into ID)", resp.Content[0].ID)
	}
	if resp.Content[0].ThoughtSignature != "SIG-ONE" {
		t.Errorf("Content[0].ThoughtSignature = %q, want SIG-ONE", resp.Content[0].ThoughtSignature)
	}
	if resp.ToolCalls[0].ThoughtSignature != "SIG-ONE" {
		t.Errorf("ToolCalls[0].ThoughtSignature = %q, want SIG-ONE", resp.ToolCalls[0].ThoughtSignature)
	}
	if resp.Content[1].ThoughtSignature != "" || resp.Content[1].ID != "gemini_call_get_time_1" {
		t.Errorf("unsigned call = (%q, %q), want (gemini_call_get_time_1, empty)", resp.Content[1].ID, resp.Content[1].ThoughtSignature)
	}

	raw, err := SerializeGeminiResponse(resp, "gemini-3-pro")
	if err != nil {
		t.Fatalf("SerializeGeminiResponse: %v", err)
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []map[string]any `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal gemini response: %v", err)
	}
	if len(out.Candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(out.Candidates))
	}
	seenSigned, seenUnsigned := false, false
	for _, p := range out.Candidates[0].Content.Parts {
		fc, ok := p["functionCall"].(map[string]any)
		if !ok {
			continue
		}
		switch fc["name"] {
		case "get_weather":
			seenSigned = true
			if fc["thoughtSignature"] != "SIG-ONE" {
				t.Errorf("get_weather thoughtSignature = %v, want SIG-ONE", fc["thoughtSignature"])
			}
		case "get_time":
			seenUnsigned = true
			if _, has := fc["thoughtSignature"]; has {
				t.Errorf("get_time must not carry thoughtSignature: %v", fc)
			}
		}
	}
	if !seenSigned || !seenUnsigned {
		t.Fatalf("functionCall parts missing: signed=%v unsigned=%v", seenSigned, seenUnsigned)
	}

	// The signature must NOT leak into OpenAI / Anthropic client serializers.
	for name, fn := range map[string]func(*InternalResponse, string) ([]byte, error){
		"openai":    SerializeOpenAIResponse,
		"anthropic": SerializeAnthropicResponse,
	} {
		outBytes, err := fn(resp, "gemini-3-pro")
		if err != nil {
			t.Fatalf("%s serialize: %v", name, err)
		}
		if strings.Contains(string(outBytes), "SIG-ONE") {
			t.Errorf("%s serializer leaked Gemini thoughtSignature: %s", name, outBytes)
		}
	}
}

// Large real-world Gemini signatures (several KB per Magpie #2411) must not
// bloat the tool call ID — the ID stays short and the signature lives only on
// the dedicated IR field.
func TestGeminiThoughtSignature_LargeSignatureKeepsIDShort(t *testing.T) {
	large := strings.Repeat("A", 3000)
	body := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{}},"thoughtSignature":"` + large + `"}]},"finishReason":"STOP"}],"modelVersion":"gemini-3-pro"}`)
	resp, err := ParseGeminiResponse(body)
	if err != nil {
		t.Fatalf("ParseGeminiResponse: %v", err)
	}
	if resp.Content[0].ID != "gemini_call_lookup_0" || len(resp.Content[0].ID) > 40 {
		t.Errorf("call ID = %q (len %d), want short gemini_call_lookup_0", resp.Content[0].ID, len(resp.Content[0].ID))
	}
	if resp.Content[0].ThoughtSignature != large {
		t.Errorf("large signature length = %d, want %d", len(resp.Content[0].ThoughtSignature), len(large))
	}
	raw, err := SerializeGeminiResponse(resp, "gemini-3-pro")
	if err != nil {
		t.Fatalf("SerializeGeminiResponse: %v", err)
	}
	if !strings.Contains(string(raw), `"thoughtSignature":"`+large+`"`) {
		t.Error("serialized Gemini response lost the large thoughtSignature")
	}
}

func TestSerializeGeminiResponse_ToolCallsFallbackEmitsThoughtSignature(t *testing.T) {
	resp := &InternalResponse{
		Role:  "assistant",
		Model: "gemini-3-pro",
		ToolCalls: []ResponseToolCall{{
			ID:               "call_1",
			Name:             "lookup",
			Arguments:        `{"q":"x"}`,
			ThoughtSignature: "SIG-FALLBACK",
		}},
	}
	raw, err := SerializeGeminiResponse(resp, "gemini-3-pro")
	if err != nil {
		t.Fatalf("SerializeGeminiResponse: %v", err)
	}
	if !strings.Contains(string(raw), `"thoughtSignature":"SIG-FALLBACK"`) {
		t.Errorf("fallback ToolCalls path lost thoughtSignature: %s", raw)
	}
}

func TestSerializeGeminiRequest_EmitsThoughtSignatureFromToolUseField(t *testing.T) {
	req := &InternalRequest{
		Model: "gemini-3-pro",
		Messages: []Message{
			{Role: "assistant", Content: []ContentBlock{{
				Type: "tool_use",
				ToolUse: &ToolUse{
					ID:               "gemini_call_get_weather_0",
					Name:             "get_weather",
					Input:            json.RawMessage(`{"city":"Beijing"}`),
					ThoughtSignature: "SIG-CLIENT",
				},
			}}},
			{Role: "tool", Content: []ContentBlock{{
				Type:       "tool_result",
				ToolResult: &ToolResult{ToolUseID: "gemini_call_get_weather_0", Content: []ContentBlock{{Type: "text", Text: "sunny"}}},
			}}},
		},
	}
	raw, err := SerializeGemini(req)
	if err != nil {
		t.Fatalf("SerializeGemini: %v", err)
	}
	var out struct {
		Contents []struct {
			Role  string           `json:"role"`
			Parts []map[string]any `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal gemini request: %v", err)
	}
	if len(out.Contents) != 2 {
		t.Fatalf("contents = %d, want 2: %s", len(out.Contents), raw)
	}
	var fc map[string]any
	for _, p := range out.Contents[0].Parts {
		if cand, ok := p["functionCall"].(map[string]any); ok {
			fc = cand
		}
	}
	if fc == nil {
		t.Fatalf("assistant content has no functionCall part: %s", raw)
	}
	if fc["name"] != "get_weather" {
		t.Errorf("functionCall.name = %v, want get_weather", fc["name"])
	}
	if fc["thoughtSignature"] != "SIG-CLIENT" {
		t.Errorf("functionCall.thoughtSignature = %v, want SIG-CLIENT", fc["thoughtSignature"])
	}
	var frName any
	for _, p := range out.Contents[1].Parts {
		if fr, ok := p["functionResponse"].(map[string]any); ok {
			frName = fr["name"]
		}
	}
	if frName != "get_weather" {
		t.Errorf("functionResponse.name = %v, want get_weather", frName)
	}
}

// Cross-protocol (OpenAI-style) history carries no Gemini signature: the
// functionCall part must stay plain, no invented thoughtSignature.
func TestSerializeGeminiRequest_UnsignedToolCallEmitsNoThoughtSignature(t *testing.T) {
	tc := ToolCall{ID: "call_abc123", Type: "function"}
	tc.Function.Name = "get_weather"
	tc.Function.Arguments = `{"city":"Beijing"}`
	req := &InternalRequest{
		Model: "gemini-3-pro",
		Messages: []Message{
			{Role: "assistant", ToolCalls: []ToolCall{tc}},
			{Role: "tool", ToolCallID: "call_abc123", Content: []ContentBlock{{Type: "text", Text: "sunny"}}},
		},
	}
	raw, err := SerializeGemini(req)
	if err != nil {
		t.Fatalf("SerializeGemini: %v", err)
	}
	if strings.Contains(string(raw), "thoughtSignature") {
		t.Errorf("unsigned history must not invent thoughtSignature: %s", raw)
	}
	if strings.Contains(string(raw), "call_abc123") {
		t.Errorf("gemini functionCall part must not emit the OpenAI call id: %s", raw)
	}
}

func TestParseGeminiRequest_ThoughtSignaturePreservedToUpstream(t *testing.T) {
	body := []byte(`{"contents":[
		{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Beijing"}},"thoughtSignature":"SIG-CLIENT"}]},
		{"role":"user","parts":[{"functionResponse":{"name":"get_weather","response":{"result":"sunny"}}}]}
	]}`)
	parsed, err := ParseGemini(body)
	if err != nil {
		t.Fatalf("ParseGemini: %v", err)
	}
	found := false
	for _, m := range parsed.Messages {
		for _, b := range m.Content {
			if b.Type == "tool_use" && b.ToolUse != nil && b.ToolUse.Name == "get_weather" {
				found = true
				if b.ToolUse.ThoughtSignature != "SIG-CLIENT" {
					t.Errorf("ToolUse.ThoughtSignature = %q, want SIG-CLIENT", b.ToolUse.ThoughtSignature)
				}
			}
		}
	}
	if !found {
		t.Fatalf("tool_use block not found in parsed request: %+v", parsed.Messages)
	}
	raw, err := SerializeGemini(parsed)
	if err != nil {
		t.Fatalf("SerializeGemini: %v", err)
	}
	if !strings.Contains(string(raw), `"thoughtSignature":"SIG-CLIENT"`) {
		t.Errorf("serialized gemini request lost thoughtSignature: %s", raw)
	}
}

func TestGeminiStream_ThoughtSignatureCarriedAndSerialized(t *testing.T) {
	line := `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Beijing"}},"thoughtSignature":"SIG-STREAM"}]}}]}`
	chunk, err := ParseGeminiStreamChunk(line)
	if err != nil {
		t.Fatalf("ParseGeminiStreamChunk: %v", err)
	}
	if chunk.Delta == nil || len(chunk.Delta.ToolCalls) != 1 {
		t.Fatalf("delta tool calls = %+v, want 1", chunk.Delta)
	}
	tc := chunk.Delta.ToolCalls[0]
	if tc.ID != "gemini_call_get_weather_0" {
		t.Errorf("stream tool call ID = %q, want plain gemini_call_get_weather_0", tc.ID)
	}
	if tc.ThoughtSignature != "SIG-STREAM" {
		t.Errorf("stream ThoughtSignature = %q, want SIG-STREAM", tc.ThoughtSignature)
	}
	out := chunk.SerializeGemini()
	if !strings.Contains(out, `"thoughtSignature":"SIG-STREAM"`) {
		t.Errorf("serialized gemini stream chunk lost thoughtSignature: %s", out)
	}
}
