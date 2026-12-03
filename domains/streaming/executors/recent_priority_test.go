package executors

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/routeeconomics"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestRecentPriorityChangesFirstHopWithNewWindow(t *testing.T) {
	r := NewRouter(nil, nil)
	candidates := []provider.Candidate{
		{ProviderID: 1, CredentialID: 1, RawModel: "m", BillingMode: "api", Routable: true, Tier: 1, Weight: 100},
		{ProviderID: 2, CredentialID: 2, RawModel: "m", BillingMode: "api", Routable: true, Tier: 1, Weight: 100},
	}
	key1 := routeeconomics.Key{ProviderID: 1, CredentialID: 1, Model: "m", BillingMode: "api"}
	key2 := routeeconomics.Key{ProviderID: 2, CredentialID: 2, Model: "m", BillingMode: "api"}
	good := routeeconomics.Stats{Requests: 60, LatencySamples: 60, CostSamples: 60, TokenCostSamples: 60,
		SuccessRate: 1, P95LatencyMS: 100, AverageUSDPerMillion: 1, P95USDPerMillion: 2}
	poor := routeeconomics.Stats{Requests: 60, LatencySamples: 35, CostSamples: 35, TokenCostSamples: 35,
		SuccessRate: .6, P95LatencyMS: 5000, AverageUSDPerMillion: 20, P95USDPerMillion: 30}
	snapshot := &routeeconomics.Snapshot{Routes: map[routeeconomics.Key]routeeconomics.Stats{key1: good, key2: poor}}
	r.RecentHistory = func(time.Time) *routeeconomics.Snapshot { return snapshot }

	countFirst := func() map[int]int {
		t.Helper()
		counts := make(map[int]int)
		for i := 0; i < 400; i++ {
			plan := r.PlanCandidates(candidates, nil, provider.DefaultPolicy(), nil)
			if len(plan) != len(candidates) || plan[0].DynamicPriority == nil || plan[1].DynamicPriority == nil {
				t.Fatalf("unexpected routing plan: %+v", plan)
			}
			counts[plan[0].CredentialID]++
		}
		return counts
	}
	if counts := countFirst(); counts[1] <= counts[2]+60 || counts[2] == 0 {
		t.Fatalf("first window: %v", counts)
	}
	snapshot = &routeeconomics.Snapshot{Routes: map[routeeconomics.Key]routeeconomics.Stats{key1: poor, key2: good}}
	if counts := countFirst(); counts[2] <= counts[1]+60 || counts[1] == 0 {
		t.Fatalf("new window: %v", counts)
	}
	if candidates[0].DynamicPriority != nil || candidates[1].DynamicPriority != nil {
		t.Fatal("request-local score mutated cached candidates")
	}
	sticky := candidates[0].CredentialID
	if chosen := r.PlanCandidates(candidates, &sticky, provider.DefaultPolicy(), nil)[0]; chosen.CredentialID != sticky {
		t.Fatalf("sticky route moved to %d", chosen.CredentialID)
	}
	snapshot = nil
	if plan := r.PlanCandidates(candidates, nil, provider.DefaultPolicy(), nil); plan[0].DynamicPriority != nil {
		t.Fatal("missing snapshot must use existing routing")
	}
}

func TestRecentPriorityUsesPriceEvidenceSeparatelyFromZero(t *testing.T) {
	base := routeeconomics.Stats{Requests: 20, SuccessRate: 1, LatencySamples: 20, P95LatencyMS: 200}
	missing, _ := base.Priority(true)
	base.CostSamples = 20
	base.TokenCostSamples = 20
	free, _ := base.Priority(true)
	base.P95USDPerMillion = 90
	tail, _ := base.Priority(true)
	if !(free < tail && tail < missing) {
		t.Fatalf("free=%g tail=%g missing=%g", free, tail, missing)
	}
}
