package executors

import (
	"sort"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/routeeconomics"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func applyRecentPriority(candidates []provider.Candidate, snapshot *routeeconomics.Snapshot, includeCost bool) []provider.Candidate {
	if snapshot == nil || len(snapshot.Routes) == 0 || len(candidates) < 2 {
		return candidates
	}

	out := append([]provider.Candidate(nil), candidates...)
	var measured []float64
	for i, c := range out {
		key := routeeconomics.Key{ProviderID: c.ProviderID, CredentialID: c.CredentialID, Model: c.RawModel,
			BillingMode: strings.ToLower(strings.TrimSpace(c.BillingMode))}
		if key.BillingMode == "" {
			key.BillingMode = "per_token"
		}
		if priority, ok := snapshot.Routes[key].Priority(includeCost); ok {
			out[i].DynamicPriority = &priority
			measured = append(measured, priority)
		}
	}
	if len(measured) == 0 {
		return candidates
	}

	// Use the pool median as the cold-start prior. Unobserved routes retain
	// traffic and can build their own evidence.
	sort.Float64s(measured)
	middle := len(measured) / 2
	prior := (measured[middle] + measured[(len(measured)-1)/2]) / 2
	for i := range out {
		if out[i].DynamicPriority == nil {
			out[i].DynamicPriority = &prior
		}
	}
	return out
}

func (r *Router) attachRecentPriority(candidates []provider.Candidate) []provider.Candidate {
	if r.RecentHistory == nil {
		return candidates
	}
	return applyRecentPriority(candidates, r.RecentHistory(time.Now()), r.LoadScoreWeights.CostWeight > 0)
}
