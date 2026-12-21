package freediscovery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/safehttpclient"
)

// testTemplate builds a test template.
func testTemplate() *ProviderTemplate {
	return &ProviderTemplate{
		ID: 1, ProviderCode: "groq", DisplayName: "Groq",
		BaseURL: "https://api.groq.test/openai/v1",
		APIType: APITypeOpenAICompletions, ModelsEndpoint: "/models",
	}
}

// scannerForTest returns a SafeHTTPClient wrapper (allowlist includes the httptest
// server's host) for local unit tests. The production path (NewHTTPScanner(nil))
// still goes through the default strict SSRF blocking.
func scannerForTest(t *testing.T, baseURL string) *HTTPScanner {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse baseURL: %v", err)
	}
	safe := safehttpclient.NewWithAllowlist(30*time.Second, []string{u.Hostname()})
	return &HTTPScanner{doer: safe.Do}
}

func TestHTTPScanner_ScanModels_OpenAIEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openai/v1/models" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("missing bearer auth: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"id": "llama-3.1-8b-instant", "display_name": "Llama 3.1 8B Instant", "context_window": 131072, "max_output_tokens": 8192},
				{"id": "compound-beta", "display_name": "Compound Beta", "context_window": 128000, "max_output_tokens": 8192}
			]
		}`))
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.BaseURL = srv.URL + "/openai/v1"

	// Obtain the Groq preset via the engine's scannerFor (FreeOf=all models) — the real path.
	engine := NewDiscoveryEngine(nil, nil)
	// Replace the default safehttpclient with the test client (127.0.0.1 allowlist).
	preset := engine.scannerFor(tpl).(*HTTPScanner)
	preset.doer = scannerForTest(t, tpl.BaseURL).doer
	models, err := preset.ScanModels(context.Background(), tpl, "sk-test")
	if err != nil {
		t.Fatalf("ScanModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("want 2 models, got %d", len(models))
	}
	if models[0].ModelID != "llama-3.1-8b-instant" || models[0].DisplayName != "Llama 3.1 8B Instant" {
		t.Fatalf("fields lost: %+v", models[0])
	}
	if models[0].ContextWindow != 131072 || models[0].MaxTokens != 8192 {
		t.Fatalf("window/tokens lost: %+v", models[0])
	}
	if models[0].RawMetadata == nil {
		t.Fatal("raw metadata must be preserved")
	}
	// Groq preset hook: all models are eligible for the free tier + daily quota estimation.
	if models[0].DailyTokens != 14400 {
		t.Fatalf("groq quota hook missing: %+v", models[0])
	}
}

func TestHTTPScanner_ScanModels_OpenRouterFreeOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data": [
			{"id": "google/gemma-4-31b-it:free", "name": "Gemma 4 31B (free)", "context_length": 131072,
			 "pricing_prompt": "0", "pricing_completion": "0"},
			{"id": "openai/gpt-5", "name": "GPT-5", "context_length": 1048576,
			 "pricing_prompt": "0.001", "pricing_completion": "0.002"},
			{"id": "meta-llama/broken", "name": "malformed-no-pricing", "context_length": 4096}
		]}`))
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.ProviderCode = "openrouter"
	tpl.BaseURL = srv.URL

	s := scannerForTest(t, srv.URL)
	models, err := s.ScanModels(context.Background(), tpl, "sk-or")
	if err != nil {
		t.Fatalf("ScanModels: %v", err)
	}
	// Default rule: HasSuffix(":free") OR (pricing_prompt != "" AND zero pricing).
	// gpt-5 has non-zero pricing -> excluded; broken has no pricing field -> pricing is empty
	// -> zero-pricing check is true but :free suffix is missing -> also excluded.
	if len(models) != 1 || models[0].ModelID != "google/gemma-4-31b-it:free" {
		t.Fatalf("want only the :free model, got %+v", models)
	}
}

func TestHTTPScanner_ScanModels_KeylessOmitsAuthHeader(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data": []}`))
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.BaseURL = srv.URL

	s := scannerForTest(t, srv.URL)
	if _, err := s.ScanModels(context.Background(), tpl, ""); err != nil {
		t.Fatalf("keyless scan: %v", err)
	}
	if sawAuth != "" {
		t.Fatalf("keyless template must not send auth header, got %q", sawAuth)
	}
}

func TestHTTPScanner_ScanModels_OllamaPreset(t *testing.T) {
	t.Setenv("LLM_GATEWAY_FD_PRIVATE_ALLOWLIST", "127.0.0.1")
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		sawAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"llama3.2:3b","name":"Llama 3.2 3B"},
			{"id":"qwen3:8b","name":"Qwen3 8B"},
			{"id":"gemma4:cloud","name":"Gemma 4 Cloud"}
		]}`))
	}))
	defer srv.Close()

	tpl := &ProviderTemplate{
		ProviderCode:   "ollama",
		BaseURL:        srv.URL + "/v1",
		APIType:        APITypeOpenAICompletions,
		ModelsEndpoint: "/models",
	}
	engine := NewDiscoveryEngine(nil, nil)
	scanner, ok := engine.scannerFor(tpl).(*HTTPScanner)
	if !ok {
		t.Fatal("ollama preset must use the OpenAI-compatible HTTP scanner")
	}
	scanner.doer = scannerForTest(t, tpl.BaseURL).doer
	models, err := scanner.ScanModels(context.Background(), tpl, "")
	if err != nil {
		t.Fatalf("ScanModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("want 2 local models, got %d", len(models))
	}
	if sawAuth != "" {
		t.Fatalf("keyless Ollama scan sent auth header %q", sawAuth)
	}
	if models[0].FreeType != string(FreeTypeRecurringUncapped) {
		t.Fatalf("free type = %q, want recurring-uncapped", models[0].FreeType)
	}
	if models[0].PoolKey != "ollama-local-pool" {
		t.Fatalf("pool key = %q, want ollama-local-pool", models[0].PoolKey)
	}
}

func TestHTTPScanner_ScanModels_OllamaRejectsCloudEndpoint(t *testing.T) {
	s := &HTTPScanner{doer: func(*http.Request) (*http.Response, error) {
		t.Fatal("cloud Ollama endpoint must be rejected before making a request")
		return nil, nil
	}}
	tpl := &ProviderTemplate{
		ProviderCode:   "ollama",
		BaseURL:        "https://ollama.com/v1",
		APIType:        APITypeOpenAICompletions,
		ModelsEndpoint: "/models",
	}
	_, err := s.ScanModels(context.Background(), tpl, "")
	if err == nil || !strings.Contains(err.Error(), "local") {
		t.Fatalf("cloud Ollama endpoint must fail with local-only error, got %v", err)
	}
}

func TestHTTPScanner_ScanModels_OllamaRejectsAPIKey(t *testing.T) {
	t.Setenv("LLM_GATEWAY_FD_PRIVATE_ALLOWLIST", "localhost")
	s := &HTTPScanner{doer: func(*http.Request) (*http.Response, error) {
		t.Fatal("keyed Ollama scan must be rejected before making a request")
		return nil, nil
	}}
	tpl := &ProviderTemplate{
		ProviderCode:   "ollama",
		BaseURL:        "http://localhost:11434/v1",
		APIType:        APITypeOpenAICompletions,
		ModelsEndpoint: "/models",
	}
	_, err := s.ScanModels(context.Background(), tpl, "unexpected-key")
	if err == nil || !strings.Contains(err.Error(), "keyless") {
		t.Fatalf("keyed Ollama scan must fail with keyless error, got %v", err)
	}
}

func TestHTTPScanner_ScanModels_UpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error": "invalid api key"}`))
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.BaseURL = srv.URL

	s := scannerForTest(t, srv.URL)
	_, err := s.ScanModels(context.Background(), tpl, "bad-key")
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("upstream 401 must fail loudly, got %v", err)
	}
}

func TestHTTPScanner_ScanModels_MalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html>not json</html>`))
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.BaseURL = srv.URL

	s := scannerForTest(t, srv.URL)
	_, err := s.ScanModels(context.Background(), tpl, "k")
	if err == nil || !strings.Contains(err.Error(), "parse") {
		t.Fatalf("malformed response must fail, got %v", err)
	}
}

func TestHTTPScanner_ScanModels_BareArray(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id": "m-1:free", "pricing_prompt": "0", "pricing_completion": "0"}]`))
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.BaseURL = srv.URL

	s := scannerForTest(t, srv.URL)
	models, err := s.ScanModels(context.Background(), tpl, "k")
	if err != nil {
		t.Fatalf("bare array must parse: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("want 1, got %d", len(models))
	}
}

func TestHTTPScanner_ScanModels_ContextDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()

	tpl := testTemplate()
	tpl.BaseURL = srv.URL

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	s := scannerForTest(t, srv.URL)
	if _, err := s.ScanModels(ctx, tpl, "k"); err == nil {
		t.Fatal("deadline must produce error")
	}
}

func TestHTTPScanner_CustomHooks(t *testing.T) {
	s := scannerForTest(t, "http://placeholder.invalid")
	s.poolKeyOf = func(m modelEntry) string { return "custom-pool" }
	s.quotaEstimator = func(m modelEntry) (int64, int64) { return 100, 50 }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data": [{"id": "x:free", "pricing_prompt": "0", "pricing_completion": "0"}]}`))
	}))
	defer srv.Close()

	s.doer = scannerForTest(t, srv.URL).doer

	tpl := testTemplate()
	tpl.BaseURL = srv.URL

	models, err := s.ScanModels(context.Background(), tpl, "k")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if models[0].PoolKey != "custom-pool" || models[0].MonthlyTokens != 100 || models[0].DailyTokens != 50 {
		t.Fatalf("hooks not applied: %+v", models[0])
	}
}

func TestJoinURL(t *testing.T) {
	cases := []struct{ base, ep, want string }{
		{"https://a.com/v1", "/models", "https://a.com/v1/models"},
		{"https://a.com/v1/", "models", "https://a.com/v1/models"},
		{"https://a.com", "/models", "https://a.com/models"},
	}
	for _, c := range cases {
		got, err := joinURL(c.base, c.ep)
		if err != nil || got != c.want {
			t.Errorf("joinURL(%q,%q) = %q, %v; want %q", c.base, c.ep, got, err, c.want)
		}
	}
}

func TestParseModelsResponse_EmptyData(t *testing.T) {
	entries, err := parseModelsResponse([]byte(`{"data": []}`))
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty data: %v, %d", err, len(entries))
	}
}
