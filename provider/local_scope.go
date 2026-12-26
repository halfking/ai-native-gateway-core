package provider

import (
	"context"

	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
)

func (c Candidate) inferenceTarget(baseURL string) inferencepath.Target {
	return inferencepath.Target{ProviderID: c.ProviderID, CredentialID: c.CredentialID, Model: c.RawModel, BaseURL: baseURL}
}

// PinLocalInference is the only production issuer of an unmasked request scope.
func PinLocalInference(ctx context.Context, pool []Candidate) context.Context {
	if !AllLocalInference(pool) {
		return ctx
	}
	targets := make([]inferencepath.Target, 0, len(pool))
	for _, c := range pool {
		targets = append(targets, c.inferenceTarget(c.BaseURL))
		for _, ep := range c.NativeEndpoints {
			targets = append(targets, c.inferenceTarget(ep.BaseURL))
		}
	}
	return inferencepath.Pin(ctx, targets)
}

func (c Candidate) AllowedForInference(ctx context.Context) bool {
	return !inferencepath.Local(ctx) || c.IsLocalInference() && inferencepath.Allowed(ctx, c.inferenceTarget(c.BaseURL))
}

// RestrictInference applies the original scope after a refresh or fallback.
// Never edit the shared candidate cache.
func RestrictInference(ctx context.Context, pool []Candidate) []Candidate {
	if !inferencepath.Local(ctx) {
		return pool
	}
	out := make([]Candidate, 0, len(pool))
	for _, c := range pool {
		if c.AllowedForInference(ctx) {
			out = append(out, c)
		}
	}
	return out
}
