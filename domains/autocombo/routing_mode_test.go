package autocombo

import (
	"context"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestRoutingModesBeforeTruncation(t *testing.T) {
	vf := NewVirtualFactoryWith(nil, nil)
	vf.loadCatalogFn = func(context.Context, string, *AutoComboSpec) ([]CatalogEntry, error) { return catalogFixtures(), nil }
	pool := []provider.Candidate{
		cand(1, "openrouter", "openai/gpt-3.5-turbo:free", "free", 300, 0, 1),
		cand(2, "groq", "llama-3.3-70b", "free", 100, 0, 0.1),
		cand(3, "blocked", "blocked-model", "free", 1, 0, 1),
	}
	spec := baseSpec(t)
	spec.TierFilter = []string{"free"}
	spec.MaxCandidates = 1
	if vf.RoutingMode() != "standard" {
		t.Fatal("unexpected default")
	}
	check := func(tenant string, want int) {
		t.Helper()
		got, err := vf.BuildFromCandidates(context.Background(), spec, pool, tenant)
		if err != nil || len(got) != 1 || got[0].CredentialID != want || (got[0].OmniFreeRank == 0) != (vf.RoutingMode() == "standard") {
			t.Fatalf("%s: expected credential %d, got %v err=%v", vf.RoutingMode(), want, got, err)
		}
	}
	check("a", 1)
	vf.SetRoutingMode("latency")
	check("a", 2)
	pool[1].P95LatencyMs = 0
	check("a", 1)
	pool[1].P95LatencyMs = 100
	vf.SetRoutingMode("round-robin")
	check("a", 1)
	check("b", 1)
	check("a", 2)
	check("a", 1)
	vf.SetRoutingMode("unknown")
	if vf.RoutingMode() != "standard" {
		t.Fatal("unknown must fall back to standard")
	}
	check("a", 1)
	vf.SetRoutingMode("quota")
	check("a", 1)
	vf.quotaTracker = &fakeQuotaTracker{}
	vf.SetQuotaFetcher(modeQuotaFetcher{})
	check("a", 2)
	vf.quotaTracker = nil
	if IsRoutingMode("unknown") {
		t.Fatal("unknown mode accepted")
	}
	var wg sync.WaitGroup
	for _, mode := range []string{"quota", "latency", "standard", "round-robin"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vf.SetRoutingMode(mode)
			_ = vf.RoutingMode()
			_, _ = vf.BuildFromCandidates(context.Background(), spec, pool, "a")
		}()
	}
	wg.Wait()
}

type modeQuotaFetcher struct{}

func (modeQuotaFetcher) FetchQuota(_ context.Context, _ string, id int64, _ int, _, _, _, _ string) (*fetchedQuota, error) {
	if id == 1 {
		return &fetchedQuota{Total: 100, PercentUsed: 0.9}, nil
	}
	return &fetchedQuota{Total: 100, PercentUsed: 0}, nil
}
