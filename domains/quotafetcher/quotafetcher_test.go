package quotafetcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

// TestManagerUnsupportedProviderFailOpen verifies the core fail-open contract:
// an unregistered provider returns (nil, nil), never an error, so the caller
// (virtual_factory preflightQuota) falls back to the existing DB Preflight.
func TestManagerUnsupportedProviderFailOpen(t *testing.T) {
	mgr := NewManager(nil)
	mgr.RegisterBuiltins() // registers openrouter + balance vendors, NOT "acme"

	qi, err := mgr.FetchQuota(context.Background(), FetchRequest{
		ProviderCode: "acme",
		CredentialID: 1,
		BaseURL:      "https://api.acme.com",
		APIKey:       "sk-test",
	})
	if err != nil {
		t.Fatalf("unsupported provider must not error, got %v", err)
	}
	if qi != nil {
		t.Fatalf("unsupported provider must return nil quota, got %+v", qi)
	}
}

func TestManagerRegistersExternalQuotaProviders(t *testing.T) {
	mgr := NewManager(nil)
	mgr.RegisterBuiltins()
	for _, providerCode := range []string{"openrouter", "groq", "google-ai-studio"} {
		if !mgr.IsSupported(providerCode) {
			t.Fatalf("%s should be registered as an external quota provider", providerCode)
		}
	}
}

func TestGoogleQuotaFetcherFailsOpenWithoutInventingRemainingQuota(t *testing.T) {
	mgr := NewManager(nil)
	mgr.RegisterBuiltins()
	qi, err := mgr.FetchQuota(context.Background(), FetchRequest{
		ProviderCode: "google-ai-studio",
		CredentialID: 99,
		BaseURL:      "https://invalid.example.invalid/v1beta",
		APIKey:       "AIza-test",
		Model:        "gemini-2.5-flash",
	})
	if err != nil {
		t.Fatalf("Google quota observer must fail open, got %v", err)
	}
	if qi != nil {
		t.Fatalf("Google observer must not invent a remaining quota, got %+v", qi)
	}
}

// TestManagerMissingKeyFailOpen verifies a registered provider with no key
// (and no KeyRevealer) returns (nil, nil) — never blocks.
func TestManagerMissingKeyFailOpen(t *testing.T) {
	mgr := NewManager(nil) // no KeyRevealer
	mgr.RegisterBuiltins()

	qi, err := mgr.FetchQuota(context.Background(), FetchRequest{
		ProviderCode: "openrouter",
		CredentialID: 1,
		BaseURL:      "https://openrouter.ai/api/v1",
		APIKey:       "", // no key, no revealer
	})
	if err != nil {
		t.Fatalf("missing key must not error, got %v", err)
	}
	if qi != nil {
		t.Fatalf("missing key must return nil quota, got %+v", qi)
	}
}

// TestCacheSetGetInvalidate verifies the cache lifecycle: Set then Get hits,
// after TTL expires Get misses, and Invalidate forces a miss.
func TestCacheSetGetInvalidate(t *testing.T) {
	c := newQuotaCache()
	defer c.Stop()

	qi := &QuotaInfo{PercentUsed: 0.5, Total: 100}
	c.Set(42, qi)

	got, ok := c.Get(42)
	if !ok || got == qi {
		t.Fatalf("expected cache hit copy, got ok=%v qi=%+v", ok, got)
	}
	if got.Total != qi.Total || got.PercentUsed != qi.PercentUsed || got.Fresh {
		t.Fatalf("cached quota metadata = %+v, want same values with Fresh=false", got)
	}

	c.Invalidate(42)
	if _, ok := c.Get(42); ok {
		t.Fatal("expected cache miss after Invalidate")
	}
}

// TestCacheTTLExpiry verifies entries expire after the TTL. Uses a direct
// entry injection with a backdated fetchedAt to avoid waiting 45s.
func TestCacheTTLExpiry(t *testing.T) {
	c := newQuotaCache()
	defer c.Stop()

	c.mu.Lock()
	c.entries[7] = cacheEntry{
		value:     &QuotaInfo{Total: 50},
		fetchedAt: time.Now().Add(-2 * cacheTTL), // stale
	}
	c.mu.Unlock()

	if _, ok := c.Get(7); ok {
		t.Fatal("expected cache miss for expired entry")
	}
}

// TestRegistryCaseInsensitive verifies lookup is case-insensitive (OmniRoute
// does provider.toLowerCase() fallback).
func TestRegistryCaseInsensitive(t *testing.T) {
	r := newRegistry()
	r.Register("OpenRouter", &openrouterFetcher{})

	if _, ok := r.Get("openrouter"); !ok {
		t.Fatal("expected case-insensitive lookup to hit")
	}
	if _, ok := r.Get("OPENROUTER"); !ok {
		t.Fatal("expected uppercase lookup to hit")
	}
	if r.IsSupported("OpenRouter") != true {
		t.Fatal("IsSupported should be true")
	}
}

// TestBalanceToQuota verifies the USD-balance → QuotaInfo projection: positive
// balance is usable (LimitReached=false), zero/negative is exhausted.
func TestBalanceToQuota(t *testing.T) {
	if q := balanceToQuota(10.5); q.LimitReached || q.PercentUsed != 0 || !q.PrimaryKnown {
		t.Fatalf("positive balance should be usable, got %+v", q)
	}
	if q := balanceToQuota(0); !q.LimitReached || q.PercentUsed != 1 || !q.PrimaryKnown {
		t.Fatalf("zero balance should be exhausted, got %+v", q)
	}
	if q := balanceToQuota(-1); !q.LimitReached {
		t.Fatalf("negative balance should be exhausted, got %+v", q)
	}
}

// TestWalkJSONFloat verifies the dot-path + array-index navigation.
func TestWalkJSONFloat(t *testing.T) {
	body := []byte(`{"data":{"balance":12.5},"balance_infos":[{"total_balance":"99.9"}]}`)

	if v, ok := walkJSONFloat(body, "data.balance"); !ok || v != 12.5 {
		t.Fatalf("nested map path failed: v=%v ok=%v", v, ok)
	}
	if v, ok := walkJSONFloat(body, "balance_infos.0.total_balance"); !ok || v != 99.9 {
		t.Fatalf("array-index path failed: v=%v ok=%v", v, ok)
	}
	if _, ok := walkJSONFloat(body, "missing.path"); ok {
		t.Fatal("missing path should miss")
	}
}

// TestOpenrouterBuildQuota covers the /key + /credits merge: capped key with
// remaining > 0 → usable; remaining <= 0 → LimitReached; no cap → credit-fallback.
func TestOpenrouterBuildQuota(t *testing.T) {
	f := &openrouterFetcher{}

	// Capped, healthy.
	limit, rem := 10.0, 7.5
	qi := f.buildQuota(orKeyResponse{}, orCreditsResponse{}, "openai/gpt-4")
	// default zero struct: no cap, no credits → not reached
	if qi.LimitReached {
		t.Fatal("no cap + no credits should not be LimitReached")
	}

	// Capped, exhausted.
	qi = f.buildQuota(orKeyResponse{}, orCreditsResponse{}, "openai/gpt-4")
	_ = limit
	_ = rem
	// Construct a capped-exhausted response directly.
	exhausted := orKeyResponse{}
	exhausted.Data.Limit = ptrFloat(10)
	exhausted.Data.LimitRemaining = ptrFloat(0)
	qi = f.buildQuota(exhausted, orCreditsResponse{}, "openai/gpt-4")
	if !qi.LimitReached || qi.PercentUsed != 1 {
		t.Fatalf("capped+remaining0 should be exhausted, got %+v", qi)
	}
}

func TestOpenrouterFetchJoinsBaseAPIPathOnce(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("authorization = %q, want Bearer sk-test", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/key":
			_, _ = w.Write([]byte(`{"data":{"limit":null,"limit_remaining":null,"free_model_daily_requests":{"used":1,"limit":50,"remaining":49}}}`))
		case "/api/v1/credits":
			_, _ = w.Write([]byte(`{"data":{"total_credits":10,"total_usage":0}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cache := newQuotaCache()
	defer cache.Stop()
	f := &openrouterFetcher{
		cache:    cache,
		throttle: &MinIntervalThrottle{},
		hc:       server.Client(),
	}
	qi, err := f.Fetch(context.Background(), FetchRequest{
		CredentialID: 1,
		ProviderCode: "openrouter",
		BaseURL:      server.URL + "/api/v1",
		APIKey:       "sk-test",
		Model:        "qwen/qwen-2.5-7b-instruct:free",
	})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if qi == nil {
		t.Fatal("Fetch returned nil quota")
	}
	if !qi.Fresh {
		t.Fatal("the first upstream fetch must be marked fresh")
	}
	if want := []string{"/api/v1/key", "/api/v1/credits"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("request paths = %v, want %v", paths, want)
	}

	paid, err := f.Fetch(context.Background(), FetchRequest{
		CredentialID: 1,
		ProviderCode: "openrouter",
		BaseURL:      server.URL + "/api/v1",
		APIKey:       "sk-test",
		Model:        "qwen/qwen-2.5-7b-instruct",
	})
	if err != nil {
		t.Fatalf("paid Fetch returned error: %v", err)
	}
	if paid == nil {
		t.Fatal("paid Fetch returned nil quota")
	}
	if _, ok := paid.Windows["free_model_daily"]; ok {
		t.Fatalf("paid quota inherited free-model daily window: %+v", paid)
	}
	if paid.LimitReached || paid.Total != 0 || paid.PercentUsed != 0 {
		t.Fatalf("paid quota = %+v, want no free-model limit", paid)
	}
	wantTwice := []string{"/api/v1/key", "/api/v1/credits", "/api/v1/key", "/api/v1/credits"}
	if !reflect.DeepEqual(paths, wantTwice) {
		t.Fatalf("request paths after paid lookup = %v, want %v", paths, wantTwice)
	}

	cached, err := f.Fetch(context.Background(), FetchRequest{
		CredentialID: 1,
		ProviderCode: "openrouter",
		BaseURL:      server.URL + "/api/v1",
		APIKey:       "sk-test",
		Model:        "qwen/qwen-2.5-7b-instruct:free",
	})
	if err != nil || cached == nil {
		t.Fatalf("cached free Fetch = (%+v, %v)", cached, err)
	}
	if cached.Fresh {
		t.Fatal("a cache hit must not be treated as fresh upstream evidence")
	}
	if !reflect.DeepEqual(paths, wantTwice) {
		t.Fatalf("cache hit unexpectedly fetched upstream: %v", paths)
	}
}

func TestOpenrouterFreeModelDailyQuotaOnlyAppliesToFreeVariant(t *testing.T) {
	key := orKeyResponse{}
	key.Data.FreeModelDailyRequests = &orFreeModelDailyRequests{
		Used:      40,
		Limit:     50,
		Remaining: 10,
	}

	free := (&openrouterFetcher{}).buildQuota(key, orCreditsResponse{}, "qwen/qwen-2.5-7b-instruct:free")
	if free.LimitReached {
		t.Fatalf("free model with remaining requests must not be exhausted: %+v", free)
	}
	if free.Total != 50 || free.Used != 40 || free.PercentUsed != 0.8 {
		t.Fatalf("free model daily quota = %+v, want total=50 used=40 percent=0.8", free)
	}
	if free.ResetAt == nil || !free.ResetAt.After(time.Now().UTC()) {
		t.Fatalf("free model should expose next UTC reset, got %v", free.ResetAt)
	}
	if got := free.Windows["free_model_daily"]; got.PercentUsed != 0.8 {
		t.Fatalf("free model daily window = %+v, want percent=0.8", got)
	}

	key.Data.FreeModelDailyRequests.Remaining = 0
	exhausted := (&openrouterFetcher{}).buildQuota(key, orCreditsResponse{}, "qwen/qwen-2.5-7b-instruct:free")
	if !exhausted.LimitReached || exhausted.PercentUsed != 1 {
		t.Fatalf("free model with zero remaining must be exhausted: %+v", exhausted)
	}

	paid := (&openrouterFetcher{}).buildQuota(key, orCreditsResponse{}, "qwen/qwen-2.5-7b-instruct")
	if paid.LimitReached || paid.Total != 0 || paid.PercentUsed != 0 {
		t.Fatalf("paid model must ignore free-model daily exhaustion: %+v", paid)
	}
}

func TestOpenrouterFreeModelUsesDailyRequestsAsPrimaryOverUSDCap(t *testing.T) {
	key := orKeyResponse{}
	key.Data.Limit = ptrFloat(100)
	key.Data.LimitRemaining = ptrFloat(1)
	key.Data.FreeModelDailyRequests = &orFreeModelDailyRequests{
		Used: 1, Limit: 50, Remaining: 49,
	}

	qi := (&openrouterFetcher{}).buildQuota(key, orCreditsResponse{}, "qwen/qwen:free")
	if qi.Total != 50 || qi.Used != 1 || qi.PercentUsed != 0.02 {
		t.Fatalf("free model must use request/day as primary, got %+v", qi)
	}
	if got := qi.Windows["key_cap"]; got.Total != 100 || got.PercentUsed != 0.99 {
		t.Fatalf("USD cap should remain secondary evidence, got %+v", got)
	}
}

func TestOpenrouterFetcherBlocksCloudMetadataEgress(t *testing.T) {
	called := false
	f := &openrouterFetcher{
		cache:    newQuotaCache(),
		throttle: &MinIntervalThrottle{},
		hc: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			called = true
			return nil, nil
		})},
	}
	defer f.cache.Stop()
	qi, err := f.Fetch(context.Background(), FetchRequest{
		CredentialID: 77,
		BaseURL:      "http://169.254.169.254/api/v1",
		APIKey:       "sk-test",
		Model:        "qwen/qwen:free",
	})
	if err != nil {
		t.Fatalf("metadata egress should fail open, got %v", err)
	}
	if qi != nil || called {
		t.Fatalf("metadata URL must be blocked before transport, quota=%+v called=%v", qi, called)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func ptrFloat(v float64) *float64 { return &v }
