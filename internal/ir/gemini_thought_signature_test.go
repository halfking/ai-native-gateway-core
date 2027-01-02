package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGeminiSignCallIDRoundTrip(t *testing.T) {
	const sig = "CiQBv+opaque/sig=="
	signed := geminiSignCallID("call_abc", sig)
	if signed == "call_abc" || !strings.Contains(signed, geminiSignatureMarker) {
		t.Fatalf("signed ID = %q, want marker %q", signed, geminiSignatureMarker)
	}
	id, got, ok := geminiUnsignCallID(signed)
	if !ok || id != "call_abc" || got != sig {
		t.Fatalf("unsign = (%q, %q, %v), want (call_abc, %q, true)", id, got, ok, sig)
	}

	if geminiSignCallID("call_abc", "") != "call_abc" || geminiSignCallID("", sig) != "" {
		t.Fatal("empty id/signature must be a no-op")
	}

	// An original ID that itself contains the marker still round-trips: the
	// decoder skips the invalid first occurrence and accepts the real suffix.
	if id, got, ok := geminiUnsignCallID(geminiSignCallID("call__ts9__x", sig)); !ok || id != "call__ts9__x" || got != sig {
		t.Fatalf("marker in original id: unsigned = (%q, %q, %v)", id, got, ok)
	}

	// Truncated suffix (client clipped the ID) must be rejected, never decoded
	// into a bogus signature.
	if _, _, ok := geminiUnsignCallID(signed[:len(signed)-2]); ok {
		t.Fatal("truncated signed ID must not decode")
	}
	if _, _, ok := geminiUnsignCallID("call_no_sig"); ok {
		t.Fatal("unsigned ID must not decode")
	}
	if _, _, ok := geminiUnsignCallID("call_x__ts2__AAAA"); ok {
		t.Fatal("length-mismatched suffix must not decode")
	}
	if _, _, ok := geminiUnsignCallID("call_x__ts3__!!!"); ok {
		t.Fatal("invalid base64 payload must not decode")
	}
}

func TestParseGeminiResponse_CarriesThoughtSignatureInToolCallID(t *testing.T) {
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
	id, sig, ok := geminiUnsignCallID(resp.Content[0].ID)
	if !ok || sig != "SIG-ONE" || id != "gemini_call_get_weather_0" {
		t.Fatalf("tool_use id decode = (%q, %q, %v), want (gemini_call_get_weather_0, SIG-ONE, true)", id, sig, ok)
	}
	if resp.ToolCalls[0].ID != resp.Content[0].ID {
		t.Errorf("ToolCalls[0].ID = %q, want same signed carrier as Content[0].ID %q", resp.ToolCalls[0].ID, resp.Content[0].ID)
	}
	if _, _, ok := geminiUnsignCallID(resp.Content[1].ID); ok {
		t.Errorf("unsigned functionCall must not carry a suffix: %q", resp.Content[1].ID)
	}
	if resp.Content[1].ID != "gemini_call_get_time_1" {
		t.Errorf("unsigned id = %q, want gemini_call_get_time_1", resp.Content[1].ID)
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
}

func TestSerializeGeminiRequest_RestoresThoughtSignatureFromSignedCallID(t *testing.T) {
	signed := geminiSignCallID("call_abc123", "SIG-CLIENT")
	tc := ToolCall{ID: signed, Type: "function"}
	tc.Function.Name = "get_weather"
	tc.Function.Arguments = `{"city":"Beijing"}`
	req := &InternalRequest{
		Model: "gemini-3-pro",
		Messages: []Message{
			{Role: "assistant", ToolCalls: []ToolCall{tc}},
			{Role: "tool", ToolCallID: signed, Content: []ContentBlock{{Type: "text", Text: "sunny"}}},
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
	id, sig, ok := geminiUnsignCallID(chunk.Delta.ToolCalls[0].ID)
	if !ok || sig != "SIG-STREAM" || id != "gemini_call_get_weather_0" {
		t.Fatalf("stream id decode = (%q, %q, %v), want (gemini_call_get_weather_0, SIG-STREAM, true)", id, sig, ok)
	}
	out := chunk.SerializeGemini()
	if !strings.Contains(out, `"thoughtSignature":"SIG-STREAM"`) {
		t.Errorf("serialized gemini stream chunk lost thoughtSignature: %s", out)
	}
}
