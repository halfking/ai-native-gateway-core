package streaming

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
)

type routedModelTestResolver struct {
	resolverBase
	candidates map[string]provider.Candidate
}

type routedModelTestRecommender struct{ model string }

func (r routedModelTestRecommender) RecommendModelAlternatives(context.Context, autoroute.ModelAlternativeRequest) ([]string, error) {
	return []string{r.model}, nil
}

func (r routedModelTestResolver) GetCandidates(ctx context.Context, model, profile, tenant string) ([]provider.Candidate, *provider.Policy, error) {
	return r.GetCandidatesByModality(ctx, model, profile, tenant, "")
}

func (r routedModelTestResolver) GetCandidatesByModality(_ context.Context, model, _, _, _ string) ([]provider.Candidate, *provider.Policy, error) {
	if candidate, ok := r.candidates[model]; ok {
		return []provider.Candidate{candidate}, &provider.Policy{}, nil
	}
	return nil, nil, nil
}

func TestAutoRoutedModelReportsSuccessfulFallback(t *testing.T) {
	enableAutoOnAllProtocols(t)
	t.Setenv("LLM_GATEWAY_ENABLE_PRE_STREAM_KEEPALIVE", "true")
	for _, tc := range largeProtocolCases() {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				verifyAutoRoutedModelFallback(t, tc, stream, true)
			})
		}
	}
}

func TestAutoRoutedModelStreamingPreviewWithoutKeepalive(t *testing.T) {
	enableAutoOnAllProtocols(t)
	t.Setenv("LLM_GATEWAY_ENABLE_PRE_STREAM_KEEPALIVE", "false")
	for _, tc := range largeProtocolCases() {
		for _, governed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/governed=%t", tc.name, governed), func(t *testing.T) {
				verifyAutoRoutedModelFallback(t, tc, true, governed)
			})
		}
	}
}

func TestAutoRoutedModelPreviewWaitsForForwardedContent(t *testing.T) {
	rec := httptest.NewRecorder()
	writer := newInterceptingStreamWriter(rec, nil, t.Context(), response.StreamMeta{})
	var preview autoRoutedStreamModel
	reportCandidate := preview.onFirstSemantic(&RequestLogContext{IsAutoRequest: true}, nil, writer, ProtocolOpenAIChat)
	if reportCandidate == nil {
		t.Fatal("Auto stream did not register a candidate callback")
	}
	reportCandidate("model-b")
	_, _ = fmt.Fprint(writer, "data: {\"vendor_metadata\":true}\n\n")
	if strings.Contains(rec.Body.String(), "gw-routed-model-preview") {
		t.Fatalf("preview preceded accepted content: %s", rec.Body)
	}
	_, _ = fmt.Fprint(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"real content\"}}]}\n\n")
	if got := rec.Body.String(); !strings.Contains(got, "real content\"}}]}\n\n: gw-routed-model-preview: \"model-b\"") {
		t.Fatalf("preview did not follow accepted content: %s", got)
	}
}

func TestAutoRoutedModelPreviewForUnnamedNativeResponsesContent(t *testing.T) {
	rec := httptest.NewRecorder()
	writer := newInterceptingStreamWriter(rec, nil, t.Context(), response.StreamMeta{})
	var preview autoRoutedStreamModel
	preview.onFirstSemantic(&RequestLogContext{IsAutoRequest: true}, nil, writer, ProtocolOpenAIResponses)("model-b")
	const content = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"real content\"}\n\n"
	_, _ = fmt.Fprint(writer, content)
	if got := rec.Body.String(); got != content+": gw-routed-model-preview: \"model-b\"\n\n" {
		t.Fatalf("native wire=%q", got)
	}
}

func verifyAutoRoutedModelFallback(t *testing.T, tc largeProtocolCase, stream, governed bool) {
	t.Helper()
	const planned, routed = "route-test-plan", "route-test-winner"
	const planRaw, routedRaw = "vendor/plan-deployment", "vendor/winner-deployment"
	const marker = `: gw-routed-model: "route-test-winner"`
	calls := make(chan string, 20)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		calls <- req.Model
		w.Header().Set("Content-Type", "application/json")
		if req.Model != routedRaw {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"code":"invalid_api_key","message":"invalid upstream key"}}`)
			return
		}
		w.Header().Set("X-Gw-Routed-Model", "upstream-claimed-model")
		if !stream {
			fmt.Fprint(w, `{"id":"chat_test","object":"chat.completion","model":"upstream-echo","choices":[{"message":{"role":"assistant","content":"fallback text"},"finish_reason":"stop"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": gw-routed-model: \"upstream-claimed-model\"\n\n")
		fmt.Fprint(w, "data: {\"id\":\"chat_test\",\"object\":\"chat.completion.chunk\",\"model\":\"upstream-echo\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"fallback text\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"chat_test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		fmt.Fprint(w, ": gw-routed-model-preview: \"upstream-claimed-model\"\n\n")
	}))
	t.Cleanup(upstream.Close)

	candidate := func(id int, canonical, raw string) provider.Candidate {
		return provider.Candidate{
			ProviderID: 11, CredentialID: id, BaseURL: upstream.URL, APIKey: "upstream-test",
			CatalogCode: "route-test", Protocol: "openai-completions", RawModel: raw, StandardizedName: canonical,
			Tier: 1, Weight: 100, BillingMode: "token_plan", Routable: true,
			LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed",
		}
	}
	resolver := routedModelTestResolver{candidates: map[string]provider.Candidate{
		planned: candidate(101, planned, planRaw), routed: candidate(102, routed, routedRaw),
	}}
	limiter := credential.NewLimiter()
	t.Cleanup(limiter.Stop)
	norm := NewNormalizer()
	exec := executors.NewExecutor(executors.NewRouter(executors.NewStickyCache(), limiter),
		credential.NewManager(), limiter, pool.NewPoolManager(nil), nil, norm.NormalizeChunk,
		func(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outbound, _ string, _ executors.NormalizerFunc, cap *audit.StreamCapture, toolsRequested bool) executors.StreamOutcome {
			return StreamChatWithCaptureAndToolFallback(ctx, w, resp, clientModel, outbound, norm, cap, toolsRequested, nil)
		}, nil)
	exec.Provider = resolver
	exec.SetDispatchModelRecommender(routedModelTestRecommender{model: routed})
	exec.OpenAIToAnthropicStream = func(ctx context.Context, w http.ResponseWriter, resp *http.Response, model, outbound, id string, cap *audit.StreamCapture, _ any, _ int, _ bool) executors.StreamOutcome {
		return StreamOpenAIToAnthropicSSE(ctx, w, resp, model, outbound, id, cap, nil)
	}
	exec.OpenAIToResponsesStream = func(ctx context.Context, w http.ResponseWriter, resp *http.Response, model, outbound, id string, cap *audit.StreamCapture, _ any, _ bool) executors.StreamOutcome {
		return StreamOpenAIToResponsesSSE(ctx, w, resp, model, outbound, id, cap, nil)
	}
	pipeline := exec.NewDispatchPipeline(nil)
	pipeline.Start()
	t.Cleanup(pipeline.Stop)
	exec.SetDispatchPipeline(pipeline)
	h := NewChatHandler(nil, nil, nil, nil, nil, nil)
	h.SetExecutor(exec, resolver, nil)
	if stream && governed {
		h.SetResponseInterceptor(response.NewInterceptorChain())
	}
	h.setRequestKeyVerifierForTest(durableEndpointVerifier{key: &authentication.KeyInfo{ID: 42, TenantID: "tenant-1"}})
	h.SetAutoRoute(autoroute.NewDecider(
		&e2eStubClassifier{out: &autoroute.Classification{Primary: autoroute.TaskCode, Confidence: .95, Classifier: "heuristic"}}, nil,
		&e2eStubIndex{cands: []autoroute.ScoredCandidate{
			{Candidate: autoroute.Candidate{CanonicalName: planned, RawModel: planRaw, CredentialID: 101}},
			{Candidate: autoroute.Candidate{CanonicalName: routed, RawModel: routedRaw, CredentialID: 102}},
		}}, nil,
	))

	body := fmt.Sprintf(`{"model":"auto","stream":%t,"max_tokens":32,"messages":[{"role":"user","content":"test"}]}`, stream)
	if tc.name == "responses" {
		body = fmt.Sprintf(`{"model":"auto","stream":%t,"max_output_tokens":32,"input":"test"}`, stream)
	}
	req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer gateway-test")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	tc.handler(h).ServeHTTP(rec, req)
	close(calls)
	var visited []string
	for model := range calls {
		visited = append(visited, model)
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fallback text") {
		t.Fatalf("expected successful fallback, status=%d tried=%v body=%s", rec.Code, visited, rec.Body)
	}
	if len(visited) < 2 || visited[0] != planRaw || visited[len(visited)-1] != routedRaw {
		t.Fatalf("expected planned provider then fallback provider, visited %v", visited)
	}
	result := rec.Result()
	if plan := result.Header.Get("X-Gw-Auto-Decision"); !strings.Contains(plan, `"chosen_model":"`+planned+`"`) {
		t.Fatalf("initial selection was lost: %s", plan)
	}
	if stream {
		wire := rec.Body.String()
		if strings.Count(wire, marker) != 1 || strings.Contains(wire, "upstream-claimed-model") {
			t.Fatalf("expected one gateway-owned canonical routing comment, body=%s", rec.Body)
		}
		terminalMarker := map[string]string{"chat": "data: [DONE]", "messages": "event: message_stop", "responses": "event: response.completed"}[tc.name]
		preview, done := strings.Index(wire, `: gw-routed-model-preview: "route-test-winner"`), strings.Index(wire, terminalMarker)
		if preview <= strings.Index(wire, "fallback text") || done <= preview || strings.Index(wire, marker) <= done {
			t.Fatalf("expected accepted content, preview, terminal, then final model: %s", wire)
		}
	} else if model := result.Header.Values("X-Gw-Routed-Model"); len(model) != 1 || model[0] != routed {
		t.Fatalf("expected only the canonical served model header, got %v", model)
	}
}
