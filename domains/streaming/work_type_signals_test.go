package streaming

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestSessionUtilitiesDoNotSupplyWorkTypeLearningEvidence(t *testing.T) {
	for _, purpose := range []string{"session_title", "session_summary"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("X-Gw-Request-Purpose", purpose)
		ctx := &RequestLogContext{WorkType: "code_review"}
		ctx.captureSpecifiedWorkType(&autoroute.Decider{}, req, func() string {
			t.Fatal("utility attempted to classify copied user text")
			return ""
		})
		if ctx.WorkType != "" {
			t.Fatalf("%s preserved the foreground work type %q", purpose, ctx.WorkType)
		}
	}
}

func TestExtractSignalsForResponsesUsesLatestUserText(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{"string", `"请评审代码"`, "请评审代码"},
		{"latest text", `[
			{"role":"user","content":"生成代码"},
			{"role":"assistant","content":"整理测试"},
			{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/code"}, {"type":"input_text","text":"请评审代码"}]},
			{"type":"function_call_output","output":"代码生成"}
		]`, "请评审代码"},
		{"no carryover from previous message", `[
			{"role":"user","content":"生成代码"},
			{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/code"}]}
		]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &responsesRequestBody{Input: json.RawMessage(tc.input)}
			if got := extractSignalsForResponses(body, nil).LastUserPrompt; got != tc.want {
				t.Fatalf("last user prompt = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWorkTypeRecordsUpstreamFailureAcrossProtocols(t *testing.T) {
	const model = "work-type-telemetry-test"
	const workType = "code_review"
	for _, tc := range largeProtocolCases() {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded","message":"supplier limit"}}`)
			}))
			defer upstream.Close()
			resolver := routedModelTestResolver{candidates: map[string]provider.Candidate{model: {
				ProviderID: 11, CredentialID: 101, BaseURL: upstream.URL, APIKey: "supplier-test",
				Protocol: "openai-completions", RawModel: model, StandardizedName: model,
				Tier: 1, Weight: 100, BillingMode: "token_plan", Routable: true,
				LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed",
			}}}
			limiter := credential.NewLimiter()
			defer limiter.Stop()
			executor := executors.NewExecutor(executors.NewRouter(executors.NewStickyCache(), limiter),
				credential.NewManager(), limiter, pool.NewPoolManager(nil), nil, nil, nil, nil)
			executor.Provider = resolver
			pipeline := executor.NewDispatchPipeline(nil)
			pipeline.Start()
			defer pipeline.Stop()
			executor.SetDispatchPipeline(pipeline)
			handler := NewChatHandler(nil, nil, nil, nil, nil, nil)
			handler.SetExecutor(executor, resolver, nil)
			handler.setRequestKeyVerifierForTest(durableEndpointVerifier{key: &authentication.KeyInfo{ID: 42, TenantID: "tenant-1"}})
			var logged *telemetry.RequestLogEntry
			handler.SetRequestLogHook(func(entry *telemetry.RequestLogEntry) {
				if !entry.Success {
					logged = entry
				}
			})
			input := fmt.Sprintf(`{"model":%q,"max_tokens":32,"messages":[{"role":"user","content":"请做代码审查"}]}`, model)
			if tc.name == "responses" {
				input = fmt.Sprintf(`{"model":%q,"max_output_tokens":32,"input":"请做代码审查"}`, model)
			}
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(input))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer gateway-test")
			req.Header.Set(autoWorkTypeHeader, workType)
			rec := httptest.NewRecorder()
			tc.handler(handler).ServeHTTP(rec, req)
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("expected upstream rate limit, got HTTP %d: %s", rec.Code, rec.Body)
			}
			if logged == nil {
				t.Fatal("missing terminal failure log")
			}
			if logged.UpstreamStatusCode == nil || *logged.UpstreamStatusCode != http.StatusTooManyRequests {
				t.Fatal("terminal failure did not retain the upstream HTTP 429")
			}
			if gotType, gotModel := strValueOrEmpty(logged.WorkType), strValueOrEmpty(logged.ClientModel); gotType != workType || gotModel != model {
				t.Fatalf("failure evidence work type = %q, requested model = %q", gotType, gotModel)
			}
		})
	}
}
