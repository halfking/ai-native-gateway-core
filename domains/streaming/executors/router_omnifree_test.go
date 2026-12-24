package executors

import (
	"context"
	"testing"

	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestOmniFreeTierOrder(t *testing.T) {
	r := &Router{}
	pool := []provider.Candidate{
		{Tier: 2, CredentialID: 11, Weight: 1, OmniFreeRank: 1},
		{Tier: 1, CredentialID: 12, Weight: 1000, OmniFreeRank: 3},
		{Tier: 1, CredentialID: 13, Weight: 1, OmniFreeRank: 2},
	}
	for range 10 {
		got := r.planByTier(context.Background(), pool, &provider.Policy{TierFallbackMax: 2}, StrategyInput{})
		if len(got) != 3 || got[0].CredentialID != 13 || got[1].CredentialID != 12 || got[2].CredentialID != 11 {
			t.Fatalf("expected 13,12,11, got %v", got)
		}
	}
}
