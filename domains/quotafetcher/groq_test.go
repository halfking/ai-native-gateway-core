package quotafetcher

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseGroqDuration(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want time.Duration
	}{
		{name: "composite decimal", in: "2m59.56s", want: 2*time.Minute + 59*time.Second + 560*time.Millisecond},
		{name: "fractional seconds", in: "7.66s", want: 7660 * time.Millisecond},
		{name: "milliseconds", in: "250ms", want: 250 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseGroqDuration(tt.in)
			if !ok {
				t.Fatalf("parseGroqDuration(%q) reported no match", tt.in)
			}
			if got != tt.want {
				t.Fatalf("parseGroqDuration(%q) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseGroqDurationRejectsMalformed(t *testing.T) {
	for _, input := range []string{"", "n/a", "2minutes", "-1s", "2m garbage"} {
		if got, ok := parseGroqDuration(input); ok || got != 0 {
			t.Fatalf("parseGroqDuration(%q) = (%s, %v), want (0, false)", input, got, ok)
		}
	}
}

func TestBuildGroqQuotaParsesRequestAndTokenWindows(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	headers := http.Header{
		"X-Ratelimit-Limit-Requests":     []string{"100"},
		"X-Ratelimit-Remaining-Requests": []string{"40"},
		"X-Ratelimit-Reset-Requests":     []string{"2m59.56s"},
		"X-Ratelimit-Limit-Tokens":       []string{"1000"},
		"X-Ratelimit-Remaining-Tokens":   []string{"250"},
		"X-Ratelimit-Reset-Tokens":       []string{"7.66s"},
	}

	qi, ok := buildGroqQuota(headers, now)
	if !ok || qi == nil {
		t.Fatalf("buildGroqQuota returned (%+v, %v), want quota", qi, ok)
	}

	requests, ok := qi.Windows["requests_per_day"]
	if !ok {
		t.Fatal("missing requests_per_day window")
	}
	if math.Abs(requests.PercentUsed-0.6) > 1e-9 {
		t.Fatalf("requests PercentUsed = %v, want 0.6", requests.PercentUsed)
	}
	if requests.Used != 60 || requests.Total != 100 || requests.LimitReached {
		t.Fatalf("requests window fields = %+v, want used=60 total=100 healthy", requests)
	}
	if got := requests.ResetAt.Sub(now); got != 2*time.Minute+59*time.Second+560*time.Millisecond {
		t.Fatalf("requests reset delta = %s, want 2m59.56s", got)
	}

	tokens, ok := qi.Windows["tokens_per_minute"]
	if !ok {
		t.Fatal("missing tokens_per_minute window")
	}
	if math.Abs(tokens.PercentUsed-0.75) > 1e-9 {
		t.Fatalf("tokens PercentUsed = %v, want 0.75", tokens.PercentUsed)
	}
	if tokens.Used != 750 || tokens.Total != 1000 || tokens.LimitReached {
		t.Fatalf("tokens window fields = %+v, want used=750 total=1000 healthy", tokens)
	}
	if got := tokens.ResetAt.Sub(now); got != 7660*time.Millisecond {
		t.Fatalf("tokens reset delta = %s, want 7.66s", got)
	}

	if qi.LimitReached {
		t.Fatal("positive remaining values must not mark quota exhausted")
	}
	if qi.Total != 100 || math.Abs(qi.PercentUsed-0.6) > 1e-9 {
		t.Fatalf("request window should remain primary: total=%v percent=%v", qi.Total, qi.PercentUsed)
	}
	if qi.Extra["quota_scope"] != "groq_org_project" {
		t.Fatalf("quota scope = %v, want groq_org_project", qi.Extra["quota_scope"])
	}
}

func TestBuildGroqQuotaMissingHeadersFailsOpen(t *testing.T) {
	cases := []http.Header{
		{},
		{"X-Ratelimit-Limit-Requests": []string{"100"}},
		{"X-Ratelimit-Remaining-Requests": []string{"0"}},
		{"X-Ratelimit-Limit-Tokens": []string{"1000"}},
	}
	for i, headers := range cases {
		if qi, ok := buildGroqQuota(headers, time.Now()); ok || qi != nil {
			t.Fatalf("case %d returned (%+v, %v), want unknown fail-open", i, qi, ok)
		}
	}
}

func TestBuildGroqQuotaKeepsTokenExhaustionSecondary(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	headers := http.Header{
		"X-Ratelimit-Limit-Requests":     []string{"100"},
		"X-Ratelimit-Remaining-Requests": []string{"90"},
		"X-Ratelimit-Reset-Requests":     []string{"1m"},
		"X-Ratelimit-Limit-Tokens":       []string{"1000"},
		"X-Ratelimit-Remaining-Tokens":   []string{"0"},
		"X-Ratelimit-Reset-Tokens":       []string{"5s"},
	}

	qi, ok := buildGroqQuota(headers, now)
	if !ok || qi == nil {
		t.Fatalf("buildGroqQuota returned (%+v, %v), want quota", qi, ok)
	}
	if qi.LimitReached {
		t.Fatalf("token exhaustion must not replace a healthy request window: %+v", qi)
	}
	if qi.Total != 100 || qi.PercentUsed != 0.1 {
		t.Fatalf("request window should remain primary: total=%v percent=%v", qi.Total, qi.PercentUsed)
	}
	if got := qi.Windows["tokens_per_minute"]; got.PercentUsed != 1 {
		t.Fatalf("token window should retain exhaustion: %+v", got)
	}
	if qi.ResetAt == nil || !qi.ResetAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("reset should follow request window, got %v", qi.ResetAt)
	}
}

func TestBuildGroqQuotaTokenOnlyLeavesRequestQuotaUnknown(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	headers := http.Header{
		"X-Ratelimit-Limit-Tokens":     []string{"1000"},
		"X-Ratelimit-Remaining-Tokens": []string{"250"},
		"X-Ratelimit-Reset-Tokens":     []string{"7.66s"},
	}

	qi, ok := buildGroqQuota(headers, now)
	if !ok || qi == nil {
		t.Fatalf("buildGroqQuota returned (%+v, %v), want token window sample", qi, ok)
	}
	if _, ok := qi.Windows["tokens_per_minute"]; !ok {
		t.Fatal("token-only response should retain tokens_per_minute")
	}
	if qi.Total != 0 || qi.Used != 0 || qi.PercentUsed != 0 || qi.ResetAt != nil || qi.LimitReached {
		t.Fatalf("token-only response must leave request quota unknown: %+v", qi)
	}
}

func TestGroqFetcherUsesModelsURLAndBearerAuth(t *testing.T) {
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("X-RateLimit-Limit-Requests", "100")
		w.Header().Set("X-RateLimit-Remaining-Requests", "99")
		w.Header().Set("X-RateLimit-Reset-Requests", "1m")
		w.Header().Set("X-RateLimit-Limit-Tokens", "1000")
		w.Header().Set("X-RateLimit-Remaining-Tokens", "900")
		w.Header().Set("X-RateLimit-Reset-Tokens", "2s")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()

	cache := newQuotaCache()
	defer cache.Stop()
	fetcher := newGroqFetcher(cache, &MinIntervalThrottle{minInterval: 0})
	qi, err := fetcher.Fetch(context.Background(), FetchRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		BaseURL:      server.URL + "/openai/v1",
		APIKey:       "gsk-test",
	})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if qi == nil {
		t.Fatal("Fetch returned nil quota despite complete headers")
	}
	if !qi.HealthyEvidence || !qi.Fresh {
		t.Fatalf("successful Groq sample metadata = %+v, want fresh healthy evidence", qi)
	}
	if gotPath != "/openai/v1/models" {
		t.Fatalf("request path = %q, want /openai/v1/models", gotPath)
	}
	if gotAuth != "Bearer gsk-test" {
		t.Fatalf("authorization = %q, want Bearer gsk-test", gotAuth)
	}
}

func TestGroqFetcherMissingHeadersFailsOpen(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()

	cache := newQuotaCache()
	defer cache.Stop()
	fetcher := newGroqFetcher(cache, &MinIntervalThrottle{minInterval: 0})
	qi, err := fetcher.Fetch(context.Background(), FetchRequest{
		CredentialID: 43,
		BaseURL:      server.URL,
		APIKey:       "gsk-test",
	})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if qi != nil {
		t.Fatalf("Fetch returned %+v for missing rate-limit sample, want nil", qi)
	}
}

func TestGroqFetcherUnauthorizedFailsOpen(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
	}))
	defer server.Close()

	cache := newQuotaCache()
	defer cache.Stop()
	fetcher := newGroqFetcher(cache, &MinIntervalThrottle{minInterval: 0})
	qi, err := fetcher.Fetch(context.Background(), FetchRequest{
		CredentialID: 44,
		BaseURL:      server.URL,
		APIKey:       "gsk-invalid",
	})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if qi != nil {
		t.Fatalf("Fetch returned %+v for 401, want nil", qi)
	}
}

func TestGroqFetcher429UsesHeaderSample(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit-Requests", "100")
		w.Header().Set("X-RateLimit-Remaining-Requests", "0")
		w.Header().Set("X-RateLimit-Reset-Requests", "2m")
		w.Header().Set("X-RateLimit-Limit-Tokens", "1000")
		w.Header().Set("X-RateLimit-Remaining-Tokens", "500")
		w.Header().Set("X-RateLimit-Reset-Tokens", "5s")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate_limit"}`))
	}))
	defer server.Close()

	cache := newQuotaCache()
	defer cache.Stop()
	fetcher := newGroqFetcher(cache, &MinIntervalThrottle{minInterval: 0})
	qi, err := fetcher.Fetch(context.Background(), FetchRequest{
		CredentialID: 45,
		BaseURL:      server.URL,
		APIKey:       "gsk-test",
	})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if qi == nil || !qi.LimitReached {
		t.Fatalf("Fetch returned %+v for 429 exhausted request window, want LimitReached", qi)
	}
	if qi.HealthyEvidence {
		t.Fatal("a Groq 429 header sample must not be treated as healthy evidence")
	}
}
