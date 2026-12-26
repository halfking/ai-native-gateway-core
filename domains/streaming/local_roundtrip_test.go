package streaming

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/internal/largebody"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
)

// Exercise both HTTP legs, including the detached dispatch pipeline. An echo
// reaches the client intact on both paths, but only a local runtime may see it.
func TestInferenceHTTPRoundTrip(t *testing.T) {
	for _, local := range []bool{true, false} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("local=%t/stream=%t", local, stream), func(t *testing.T) {
				const text = "call 13800138000"
				wire := make(chan string, 4)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var req struct{ Messages []struct{ Content string } }
					if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
						t.Error("missing prompt at upstream")
						w.WriteHeader(400)
						return
					}
					sent := req.Messages[len(req.Messages)-1].Content
					wire <- sent
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: {\"id\":\"r\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":null}]}\n\n", sent)
						fmt.Fprint(w, "data: {\"id\":\"r\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: {\"id\":\"r\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":6,\"total_tokens\":14}}\n\ndata: [DONE]\n\n")
						return
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":"r","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, sent)
				}))
				defer srv.Close()
				h := upstreamBytesHandler(t, provider.Candidate{
					ProviderID: 11, CredentialID: 22, BaseURL: srv.URL, Protocol: "openai-completions", DirectLocal: local,
					CatalogCode: "openai", RawModel: "m", OfferRawModel: "m", APIKey: "fixture", Tier: 1, Weight: 100, BillingMode: "token_plan", Routable: true,
					LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed",
				}, "chat").(*ChatHandler)
				s, err := sanitize.NewSanitizer(sanitize.NewPatternDetector())
				if err != nil {
					t.Fatal(err)
				}
				mw, err := sanitize.NewSanitizeInputMiddleware(s, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				restore, err := sanitize.NewSanitizeRestoreInterceptor(s, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				h.SetSanitizeInputMiddleware(mw.Wrap)
				h.SetResponseInterceptor(response.NewInterceptorChain(restore))
				tc := telemetry.NewClient()
				tc.SetRequestLogSink(nativeOutputAuditSink{})
				defer tc.Stop()
				h.SetTelemetry(tc)
				var success bool
				h.SetRequestLogHook(func(entry *telemetry.RequestLogEntry) {
					success = success || entry.Success
					if local && (entry.RequestBody != nil || entry.ResponseBody != nil || entry.OutboundBody != nil || entry.RequestPreview != nil || entry.ResponsePreview != nil) {
						t.Error("local content persisted to request log")
					}
				})
				store, err := largebody.NewStore(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":"m","stream":%t,"messages":[{"role":"user","content":%q}]}`, stream, text)))
				r.Header.Set("Authorization", "Bearer fixture")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				NewLargeIngress(h, store, LargeIngressConfig{}).Wrap(h).ServeHTTP(w, r)
				if len(wire) != 1 || w.Code != 200 || !success {
					t.Fatalf("calls=%d status=%d success=%t body=%q", len(wire), w.Code, success, w.Body.String())
				}
				sent := <-wire
				if (sent == text) != local || !strings.HasPrefix(sent, "call ") || !strings.Contains(w.Body.String(), text) || stream && strings.Count(w.Body.String(), "[DONE]") != 1 {
					t.Fatalf("unexpected boundary: upstream=%q response=%q", sent, w.Body.String())
				}
			})
		}
	}
}
