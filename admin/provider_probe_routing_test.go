package admin

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestProbeSuccessEnrollsDiscoveredModels(t *testing.T) {
	tests := []struct {
		name   string
		source string
		models []string
		want   bool
	}{
		{name: "live API models", source: "api", models: []string{"tplink-chat"}, want: true},
		{name: "live API plus manifest", source: "api+manifest", models: []string{"tplink-chat"}, want: true},
		{name: "manifest fallback", source: "manifest_only", models: []string{"tplink-chat"}, want: true},
		{name: "probe failed", source: "none", models: []string{"tplink-chat"}, want: false},
		{name: "no models", source: "api", models: nil, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := probeModelsEligibleForRouting(tt.source, tt.models); got != tt.want {
				t.Fatalf("probeModelsEligibleForRouting(%q, %v) = %v, want %v", tt.source, tt.models, got, tt.want)
			}
		})
	}
}

func TestRegisteredFreeProbeCompletion(t *testing.T) {
	for _, tc := range []struct {
		field, body string
		want        bool
	}{
		{"choices", `{"choices":[{"message":{"content":"ok"}}]}`, true},
		{"content", `{"content":[{"type":"text","text":"ok"}]}`, true},
		{"output", `{"output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`, true},
		{"output", `{"output":[{"type":"message"}]}`, false},
		{"output", `{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`, false},
		{"content", `{"content":[{"type":"text"}]}`, false},
		{"output", `{"content":[{"type":"text"}]}`, false},
		{"output", `{"status":"failed","output":[{"type":"message"}]}`, false},
		{"choices", `{"choices":[]}`, false},
		{"choices", `{"choices":[{"message":{"role":"assistant"}}]}`, false},
		{"output", `{"status":"cancelled","output":[{"type":"message"}]}`, false},
		{"output", `{"status":"in_progress","output":[{"type":"message"}]}`, false},
		{"content", `{"content":[{"type":"text"}],"error":{}}`, false},
		{"content", `{"content":[{"type":"text"}]}` + strings.Repeat(" ", 1<<20), false},
	} {
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))}
		if readModelProbe(resp, tc.field).validCompletion != tc.want {
			t.Errorf("%s %.100s want %t", tc.field, tc.body, tc.want)
		}
	}
}
