package executors

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/transformation"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/contextbudget"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/resolve"
)

func TestLocalInferenceResponsesRetryPinsWireModel(t *testing.T) {
	rec := &pathRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(upstreamChatUnsupportedBody))
			return
		}
		_, _ = w.Write([]byte(upstreamCodexResponsesBody))
	}))
	defer srv.Close()
	c := bridgeCandidate(srv.URL, "local-m")
	c.DirectLocal = true
	r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r = r.WithContext(provider.PinLocalInference(r.Context(), []provider.Candidate{c}))
	p := &ExecParams{R: r, W: httptest.NewRecorder(), ClientProtocol: "openai-responses", ClientModel: "client-alias",
		BodyBytes:          []byte(`{"model":"client-alias","messages":[{"role":"user","content":"private-sample"}]}`),
		ResponsesBodyBytes: []byte(`{"model":"client-alias","input":"private-sample"}`)}
	if _, err := newOverloadTestExecutor().executeOpenAI(p, c, 0, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	paths, bodies := rec.snapshot()
	if len(paths) != 2 || !strings.HasSuffix(paths[0], "/chat/completions") || !strings.HasSuffix(paths[1], "/responses") {
		t.Fatalf("expected chat then Responses, got %v", paths)
	}
	for i, body := range bodies {
		var wire struct{ Model string }
		if err := json.Unmarshal([]byte(body), &wire); err != nil || wire.Model != c.RawModel || !strings.Contains(body, "private-sample") {
			t.Errorf("wrong payload on %s, model %q", paths[i], wire.Model)
		}
	}
}

func TestLocalInferenceFinalPayload(t *testing.T) {
	c := bridgeCandidate("http://localhost", "local-m")
	c.DirectLocal = true
	r := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	p := &ExecParams{R: r.WithContext(provider.PinLocalInference(r.Context(), []provider.Candidate{c}))}
	e := &Executor{}
	body := []byte(`{"metadata":{"model":"preserve"},"model":"client","MODEL":"old","model":"alias"}`)
	for _, wire := range []string{"chat", "responses", "anthropic-messages", "ollama-native"} {
		got, err := e.prepareAttemptBody(p, c, wire, body)
		if err != nil || string(got) != `{"metadata":{"model":"preserve"},"model":"local-m"}` {
			t.Errorf("%s did not bind exactly one top-level model", wire)
		}
	}
	for _, bad := range []string{"null", "[]", "{"} {
		if got, err := e.prepareAttemptBody(p, c, "chat", []byte(bad)); err == nil || got != nil {
			t.Fatal("allowed malformed local payload")
		}
	}
	gemini := []byte(`{"contents":[]}`)
	if got, err := e.prepareAttemptBody(p, c, "gemini-native", gemini); err != nil || string(got) != string(gemini) {
		t.Fatal("Gemini model should remain in the path")
	}
	changed := c
	changed.RawModel = "other"
	if got, err := e.prepareAttemptBody(p, changed, "gemini-native", gemini); err == nil || got != nil {
		t.Fatal("allowed unpinned path model")
	}
	if got, err := e.prepareAttemptBody(&ExecParams{R: r}, c, "chat", body); err != nil || string(got) != string(body) {
		t.Fatal("protected request changed")
	}
}

func TestLocalInferenceTemplatePerCandidate(t *testing.T) {
	first := bridgeCandidate("http://localhost", "local-a")
	first.DirectLocal = true
	second := first
	second.RawModel, second.OfferRawModel, second.CredentialID = "local-b", "offer-b", first.CredentialID+1
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	canonical := first.RawModel
	p := &ExecParams{R: r.WithContext(provider.PinLocalInference(r.Context(), []provider.Candidate{first, second})),
		Transform: &transformation.TransformResult{}, Resolution: &resolve.Resolution{CanonicalName: &canonical}}
	for _, tc := range []struct {
		template string
		a, b     bool
	}{
		{"{offer.outbound_model_name}", true, true},
		{"{offer.raw_model_name}", true, false},
		{"{canon}", true, false},
		{"{offer.outbound_model_name}:cloud", false, false},
	} {
		p.Transform.OutboundModel = tc.template
		if p.allowsInferenceAttempt(first) != tc.a || p.allowsInferenceAttempt(second) != tc.b {
			t.Errorf("wrong scope for %q", tc.template)
		}
	}
}

func TestLocalInferenceBudgetUsesBoundModel(t *testing.T) {
	c := bridgeCandidate("http://localhost", "local-long-name")
	c.DirectLocal = true
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	source := contextBudgetBody(strings.Repeat("x", 90))
	ctx := contextbudget.WithSpec(r.Context(), contextbudget.Spec{MaxJSONBytes: len(source)})
	p := &ExecParams{R: r.WithContext(provider.PinLocalInference(ctx, []provider.Candidate{c}))}
	called := false
	e := &Executor{FitContext: func(body []byte, limit int) ([]byte, error) {
		called = true
		if !strings.Contains(string(body), c.RawModel) {
			t.Fatal("context fit ran before model binding")
		}
		return contextBudgetBody("short"), nil
	}}
	body, err := e.prepareAttemptBody(p, c, "chat", source)
	if err != nil || !called || !strings.Contains(string(body), c.RawModel) || len(body) > len(source) {
		t.Fatalf("final payload was not fitted and rebound, called=%v len=%d err=%v", called, len(body), err)
	}
}

func TestLocalInferenceFailureOmitsEcho(t *testing.T) {
	const marker = "test-private-echo"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"test-private-echo"}}`))
	}))
	defer srv.Close()
	db := &capturingDB{}
	limiter := newLimiterForTest()
	defer limiter.Stop()
	e := newOverloadTestExecutor()
	e.Circuit, e.Limiter, e.FailureLogger = newCircuitManagerForTest(), limiter, NewCandidateFailureWriter(db)
	for i, local := range []bool{true, false} {
		c := provider.Candidate{ProviderID: 4, CredentialID: 5 + i, BaseURL: srv.URL, Protocol: "openai", RawModel: "m",
			DirectLocal: local, APIKey: "fixture", Routable: true, LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed"}
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r = r.WithContext(provider.PinLocalInference(r.Context(), []provider.Candidate{c}))
		p := &ExecParams{R: r, W: httptest.NewRecorder(), ClientProtocol: "openai", ClientModel: "m",
			RequestID: "local-error", BodyBytes: []byte(`{"model":"m","messages":[{"role":"user","content":"test-private-echo"}]}`)}
		d := &dispatchCtx{params: p, candidates: []provider.Candidate{c}, tTotal: time.Now()}
		if out := e.forwardForDispatch(d, c, "attempt", func() {}, nil, context.Background()); out.Err == nil {
			t.Fatal("expected upstream failure")
		}
		for _, table := range []string{"candidate_failure_logs_hot", "supplier_errors_hot"} {
			rows := db.callsFor(table)
			if len(rows) != i+1 {
				t.Fatalf("missing %s entry", table)
			}
			args := rows[i].Args
			encoded, err := json.Marshal(args)
			if err != nil || strings.Contains(string(encoded), marker) == local || !strings.Contains(string(encoded), "400") {
				t.Errorf("wrong error content or missing status for local=%t in %s", local, table)
			}
		}
	}
}

func TestLocalInferencePinsRenderedModel(t *testing.T) {
	wire := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		wire <- body.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer server.Close()
	c := provider.Candidate{ProviderID: 4, CredentialID: 5, BaseURL: server.URL, Protocol: "openai",
		RawModel: "local-m", OfferRawModel: "local-m", DirectLocal: true, APIKey: "fixture",
		Routable: true, LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed"}
	for _, tc := range []struct {
		name, transform, override, want string
		protected                       bool
	}{
		{"transform", "other:cloud", "", "", false},
		{"legacy override", "", "other", "", false},
		{"unchanged", "local-m", "", "local-m", false},
		{"current offer template", "{offer.outbound_model_name}", "", "local-m", false},
		{"protected keeps admin mapping", "other:cloud", "", "other:cloud", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limiter := newLimiterForTest()
			defer limiter.Stop()
			e := newOverloadTestExecutor()
			e.Circuit, e.Limiter = newCircuitManagerForTest(), limiter
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			if !tc.protected {
				r = r.WithContext(provider.PinLocalInference(r.Context(), []provider.Candidate{c}))
			}
			p := &ExecParams{R: r, W: httptest.NewRecorder(), ClientProtocol: "openai", ClientModel: "alias",
				RequestID: "local-model-scope", BodyBytes: []byte(`{"model":"alias","messages":[{"role":"user","content":"sample"}]}`),
				Transform: &transformation.TransformResult{OutboundModel: tc.transform}, OutboundModel: tc.override}
			d := &dispatchCtx{params: p, candidates: []provider.Candidate{c}, tTotal: time.Now()}
			out := e.forwardForDispatch(d, c, "attempt", func() {}, nil, context.Background())
			got := ""
			select {
			case got = <-wire:
			default:
			}
			if got != tc.want || tc.want == "" && (out.Err == nil || out.HTTPStatus != http.StatusServiceUnavailable) || tc.want != "" && out.Err != nil {
				t.Fatalf("wire model %q, expected %q; HTTP %d err %v", got, tc.want, out.HTTPStatus, out.Err)
			}
		})
	}
}

// A native streaming adapter can panic with upstream text. Redact the
// recovered value before it becomes either a log attribute or a retry error.
func TestLocalInferenceDispatchPanicDiagnostic(t *testing.T) {
	for _, suffix := range []string{"", " timeout"} {
		t.Run("panic"+suffix, func(t *testing.T) { checkDispatchPanicDiagnostic(t, "fixture-native-stream-711"+suffix) })
	}
}

func checkDispatchPanicDiagnostic(t *testing.T, value string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	var expectedKind string
	var expectedStatus int
	for _, local := range []bool{false, true} {
		e := newOverloadTestExecutor()
		limiter := newLimiterForTest()
		e.Limiter = limiter
		defer limiter.Stop()
		e.Circuit = newCircuitManagerForTest()
		e.NativeResponsesStream = func(_ context.Context, _ http.ResponseWriter, resp *http.Response, _ string, _ *audit.StreamCapture, _ *atomic.Bool) StreamOutcome {
			defer resp.Body.Close()
			panic(value)
		}
		c := provider.Candidate{ProviderID: 44, CredentialID: 33, Protocol: "openai-responses", CatalogCode: "openai", APIKey: "fixture", RawModel: "m",
			BaseURL: srv.URL, DirectLocal: local, SupportsNativeResponsesStream: true, Routable: true, LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed"}
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req = req.WithContext(provider.PinLocalInference(req.Context(), []provider.Candidate{c}))
		params := &ExecParams{R: req, W: httptest.NewRecorder(), IsStream: true, ClientModel: "m", OutboundModel: "m", ClientProtocol: c.Protocol, RequestID: "panic-fixture",
			BodyBytes: []byte(`{"model":"m","messages":[]}`), ResponsesBodyBytes: []byte(`{"model":"m","input":"test"}`)}
		d := &dispatchCtx{params: params, candidates: []provider.Candidate{c}, tTotal: time.Now()}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		result := e.forwardForDispatch(d, c, "test", nil, nil, context.Background())
		slog.SetDefault(prev)
		if result.Err == nil || !strings.Contains(result.Err.Error(), "dispatch forward panic") || !strings.Contains(logs.String(), "dispatch forward panic recovered") {
			t.Fatal("expected both panic outcome and diagnostic event")
		}
		if !local {
			expectedKind, expectedStatus = result.ErrorKind, result.HTTPStatus
			if strings.HasSuffix(value, " timeout") && expectedKind != string(errorsx.KindTimeout) {
				t.Fatalf("timeout control misclassified as %q", expectedKind)
			}
		} else if result.ErrorKind == "" || result.ErrorKind != expectedKind || result.HTTPStatus != expectedStatus {
			t.Errorf("local recovery changed failure classification: got %s/%d, want %s/%d", result.ErrorKind, result.HTTPStatus, expectedKind, expectedStatus)
		}
		echoErr, echoLog := strings.Contains(result.Err.Error(), value), strings.Contains(logs.String(), value)
		if local == echoErr || local == echoLog {
			t.Errorf("local=%t error marker=%t log marker=%t", local, echoErr, echoLog)
		}
	}
}
