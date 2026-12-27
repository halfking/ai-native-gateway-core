package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutingProbeResult(t *testing.T) {
	const chat = `{"choices":[{"message":{"content":"pong"}}]}`
	for _, tc := range []struct {
		name, protocol, path string
		status               int
		body, wantCode       string
	}{
		{"chat", "openai", "/chat/completions", 200, chat, ""},
		{"messages", "anthropic-messages", "/messages", 200, `{"type":"message","content":[{"type":"text","text":"pong"}]}`, ""},
		{"responses", "openai-responses", "/responses", 200, `{"object":"response","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"pong"}]}]}`, ""},
		{"wrong protocol", "openai-responses", "/responses", 200, chat, "invalid_response"},
		{"html", "openai", "/chat/completions", 200, "<html>private</html>", "invalid_response"},
		{"error", "openai", "/chat/completions", 200, `{"error":{"message":"private"}}`, "invalid_response"},
		{"empty choices", "openai", "/chat/completions", 200, `{"choices":[]}`, "invalid_response"},
		{"empty body", "openai", "/chat/completions", 204, "", "invalid_response"},
		{"limited", "openai", "/chat/completions", 429, "private", "http_429"},
		{"bad gateway", "openai", "/chat/completions", 502, chat, "upstream_5xx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1"+tc.path {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				var req struct {
					Model           string
					MaxOutputTokens int `json:"max_output_tokens"`
					MaxTokens       int `json:"max_tokens"`
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "raw" {
					t.Error("missing outbound model")
				}
				if tc.path == "/responses" && req.MaxOutputTokens != 16 {
					t.Errorf("max_output_tokens=%d, want 16", req.MaxOutputTokens)
				}
				if tc.path != "/responses" && req.MaxTokens != 4 {
					t.Errorf("max_tokens=%d, want 4", req.MaxTokens)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			result := runRoutingProbe(context.Background(), tc.protocol, server.URL+"/v1", "", "raw", []map[string]any{{"role": "user", "content": "ping"}}, 4)
			if result["success"] != (tc.wantCode == "") || result["probe_status"] != tc.status || result["error_code"] != tc.wantCode {
				t.Errorf("unexpected probe result (success=%v, status=%v, code=%v)", result["success"], result["probe_status"], result["error_code"])
			}
			if latency, ok := result["latency_ms"].(int64); !ok || latency < 0 {
				t.Error("missing or invalid latency")
			}
			data, _ := json.Marshal(result)
			if strings.Contains(string(data), "private") || strings.Contains(string(data), "pong") {
				t.Error("exposed upstream body")
			}
		})
	}
	t.Run("transport failure", func(t *testing.T) {
		result := runRoutingProbe(context.Background(), "openai", "invalid://private", "", "raw", nil, 20)
		data, _ := json.Marshal(result)
		if result["success"] != false || result["probe_status"] != 0 || result["error_code"] != "transport_error" || strings.Contains(string(data), "private") {
			t.Fatal("unexpected or unsafe transport failure")
		}
	})
}
