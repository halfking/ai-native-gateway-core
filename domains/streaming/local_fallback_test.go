package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/domains/transformation"
	"github.com/kaixuan/llm-gateway-go/internal/largebody"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/upstream"
)

type localFallbackResolver struct {
	writePolicyResolver
	addCloud bool
	calls    atomic.Int32
}

func (r *localFallbackResolver) GetCandidates(context.Context, string, string, string) ([]provider.Candidate, *provider.Policy, error) {
	pool := r.candidates
	if r.calls.Add(1) == 1 && r.addCloud {
		pool = pool[:1]
	}
	return slices.Clone(pool), provider.DefaultPolicy(), nil
}

func (r *localFallbackResolver) GetCandidatesByModality(ctx context.Context, model, profile, tenant, _ string) ([]provider.Candidate, *provider.Policy, error) {
	return r.GetCandidates(ctx, model, profile, tenant)
}

// Exercise the real router, dispatch pipeline, protocol encoder and HTTP clients.
// A second server on loopback represents a cloud offer by provider attributes.
func TestLocalInferenceHTTPFallback(t *testing.T) {
	const marker = "13800138000"
	store, err := largebody.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, clientProtocol := range []string{
		"chat", "chatBlock", "messages", "messagesRole", "responses", "responsesFold",
		"responsesType", "responsesExtension", "responsesContent", "responsesTool", "gemini", "stream", "archive",
	} {
		for _, mode := range []string{"local", "mixed", "cloud after refresh"} {
			t.Run(clientProtocol+"/"+mode, func(t *testing.T) {
				var mu sync.Mutex
				var hops []int
				candidate := func(id int, local bool) provider.Candidate {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						body, err := io.ReadAll(r.Body)
						if err != nil || !strings.Contains(string(body), "call") || strings.Contains(string(body), marker) != (mode != "mixed") {
							t.Errorf("unexpected protection at hop %d, err=%v", id, err)
						}
						if clientProtocol == "responsesFold" && (!strings.Contains(string(body), "reply") ||
							strings.Contains(string(body), "13912345678") != (mode != "mixed")) {
							t.Errorf("unexpected instructions at hop %d", id)
						}
						mu.Lock()
						hops = append(hops, id)
						mu.Unlock()
						w.Header().Set("Content-Type", "application/json")
						if id == 1 {
							w.WriteHeader(http.StatusServiceUnavailable)
							_, _ = io.WriteString(w, `{"error":{"message":"try another provider"}}`)
							return
						}
						if clientProtocol == "stream" {
							w.Header().Set("Content-Type", "text/event-stream")
							_, _ = io.WriteString(w, "data: "+`{"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
							return
						}
						_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
					}))
					t.Cleanup(srv.Close)
					return provider.Candidate{ProviderID: id, CredentialID: id, Tier: id, Weight: 100,
						Protocol: "openai-completions", RawModel: "m", OfferRawModel: "m", APIKey: "fixture",
						Routable: true, DirectLocal: local, BaseURL: srv.URL, BillingMode: "token_plan",
						LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed"}
				}
				resolver := &localFallbackResolver{addCloud: mode == "cloud after refresh"}
				resolver.candidates = []provider.Candidate{candidate(1, true), candidate(2, mode == "local")}
				limiter := credential.NewLimiter()
				defer limiter.Stop()
				cache := executors.NewStickyCache()
				defer cache.Close()
				pools := pool.NewPoolManager(nil)
				defer pools.Stop()
				client := upstream.NewWithRetries(0)
				defer client.Stop()
				norm := NewNormalizer()
				e := executors.NewExecutor(executors.NewRouter(cache, limiter), credential.NewManager(), limiter, pools, client, norm.NormalizeChunk,
					func(ctx context.Context, w http.ResponseWriter, resp *http.Response, cm, om, _ string, _ executors.NormalizerFunc, capture *audit.StreamCapture, _ bool) executors.StreamOutcome {
						return StreamChatWithCapture(ctx, w, resp, cm, om, norm, capture)
					}, nil)
				e.AnthropicToOpenAI = ConvertAnthropicBodyToOpenAI
				e.ResponsesToChat = ConvertResponsesBodyToChat
				if clientProtocol != "chat" {
					e.IR = transformation.NewTransportIRConverter(&upstreamBytesIR{})
				}
				pipeline := e.NewDispatchPipeline(nil)
				pipeline.Start()
				defer pipeline.Stop()
				e.SetDispatchPipeline(pipeline)
				h := NewChatHandler(nil, nil, nil, nil, nil, nil)
				h.provider, h.executor = resolver, e
				h.setRequestKeyVerifierForTest(durableEndpointVerifier{key: &authentication.KeyInfo{ID: 42, TenantID: "default", ApplicationID: 7}})
				detector := sanitize.NewPatternDetector()
				h.SetHistoryGuardFactory(detector.HistoryGuard)
				s, err := sanitize.NewSanitizer(detector)
				if err != nil {
					t.Fatal(err)
				}
				mw, err := sanitize.NewSanitizeInputMiddleware(s, nil, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				h.SetSanitizeInputMiddleware(mw.Wrap)
				var entry http.Handler = h
				path, body := "/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"call 13800138000"}]}`
				switch clientProtocol {
				case "chatBlock":
					body = `{"model":"m","messages":[{"role":"user","content":[{"type":" TEXT ","text":"call 13800138000"}]}]}`
				case "messages":
					entry, path = NewMessagesHandler(h), "/v1/messages"
					body = `{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"call 13800138000"}]}`
				case "messagesRole":
					entry, path = NewMessagesHandler(h), "/v1/messages"
					body = `{"model":"m","max_tokens":32,"messages":[{"role":"model","content":"call 13800138000"}]}`
				case "responses":
					entry, path = NewResponsesHandler(h), "/v1/responses"
					body = `{"model":"m","input":"call 13800138000"}`
				case "responsesFold":
					entry, path = NewResponsesHandler(h), "/v1/responses"
					body = `{"model":"m","Input":"call 13800138000","Instructions":"reply 13912345678"}`
				case "responsesType":
					entry, path = NewResponsesHandler(h), "/v1/responses"
					body = `{"model":"m","input":[{"type":"Message","role":"user","content":"call 13800138000"}]}`
				case "responsesExtension":
					entry, path = NewResponsesHandler(h), "/v1/responses"
					body = `{"model":"m","input":[{"type":"custom_message","role":"user","content":[{"type":"custom_text","text":"call 13800138000"}]}]}`
				case "responsesContent":
					entry, path = NewResponsesHandler(h), "/v1/responses"
					body = `{"model":"m","input":[{"type":"input_text","role":"user","content":"call 13800138000"}]}`
				case "responsesTool":
					entry, path = NewResponsesHandler(h), "/v1/responses"
					body = `{"model":"m","input":[{"type":"function_call","call_id":"a","name":"echo","arguments":"{}"},{"type":"function_call_output","call_id":"a","content":"call 13800138000"}]}`
				case "gemini":
					entry, path = NewGeminiHandler(h), "/v1beta/models/m:generateContent"
					body = `{"contents":[{"role":"user","parts":[{"text":"call 13800138000"}]}]}`
				case "stream":
					body = `{"model":"m","stream":true,"messages":[{"role":"user","content":"call 13800138000"}]}`
				case "archive":
					history := strings.Repeat(`{"role":"user","content":"old request"},{"role":"assistant","content":"old answer"},`, 3300)
					body = `{"messages":[` + history + `{"role":"user","content":"call 13800138000"}],"model":"m"}`
				}
				if clientProtocol != "chat" {
					entry = NewLargeIngress(h, store, LargeIngressConfig{ContextBytes: 16384}).Wrap(entry)
				}
				req := httptest.NewRequest("POST", path, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer fixture")
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				entry.ServeHTTP(rec, req)
				mu.Lock()
				defer mu.Unlock()
				if resolver.addCloud {
					failed := rec.Code >= 400
					if clientProtocol == "stream" && rec.Code == http.StatusOK {
						// A prewarmed SSE response reports failure in its terminal frame.
						failed = strings.Contains(rec.Body.String(), `"error"`) && strings.Contains(rec.Body.String(), "[DONE]")
					}
					if resolver.calls.Load() < 2 || !failed || !slices.Equal(hops, []int{1, 1}) {
						t.Fatalf("refresh widened local scope, status=%d calls=%d hops=%v", rec.Code, resolver.calls.Load(), hops)
					}
				} else if rec.Code != 200 || !slices.Equal(hops, []int{1, 1, 2}) {
					t.Fatalf("expected ordered failover, status=%d hops=%v", rec.Code, hops)
				}
			})
		}
	}
}
