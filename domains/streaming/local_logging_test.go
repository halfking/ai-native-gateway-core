package streaming

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
)

func TestLocalFailureLogPreservesAccountingWithoutContent(t *testing.T) {
	h := NewChatHandler(nil, nil, nil, nil, nil, nil)
	for _, local := range []bool{false, true} {
		ctx := context.Background()
		if local {
			ctx = inferencepath.Pin(ctx, []inferencepath.Target{{ProviderID: 1, BaseURL: "http://localhost", Model: "m"}})
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Gw-Session-Id", "gw_private01")
		diag := &DiagnosticContext{}
		if (diag.ForRequest(ctx) != nil) == local || ClientHasSessionID(nil, &http.Response{Request: r}) == local {
			t.Fatal("stream diagnostics or replay capture on the wrong route")
		}
		c := h.NewRequestLogContext(r, "req-local", time.Now())
		c.Body = []byte(`{"model":"m","messages":[{"role":"user","content":"hello"}]}`)
		c.ResponseBody = []byte(`{"choices":[{"message":{"content":"hi"}}]}`)
		c.OutboundBody = c.Body
		entry := c.BuildFailureEntry("failure", "failed", nil, nil)
		if entry == nil || entry.RequestID != "req-local" || entry.Success {
			t.Fatal("lost local request metadata")
		}
		if local && (entry.RequestPreview != nil || entry.ResponsePreview != nil || entry.RequestBody != nil || entry.ResponseBody != nil || len(entry.OutboundBody) != 0) {
			t.Fatal("unmasked local content in failure log")
		}
		if !local && (entry.RequestBody == nil || entry.ResponseBody == nil || len(entry.OutboundBody) == 0) {
			t.Fatal("lost protected content for cloud request")
		}
	}
}
