package provider

import (
	"context"
	"log/slog"
	"sync"
)

// CandidateEgressDecision is the P5 egress verdict for a single routing
// candidate. The gate is a pure policy consultation: the catalog row carries
// the residency fact (Candidate.Residency) and the security kernel decides.
//
//   - Allow=true keeps the candidate;
//   - Allow=false drops it; a non-empty RouteLocalModel asks the resolver to
//     retry candidate resolution against that approved local model (once);
//   - dropping without RouteLocalModel is a straight block (fail-closed).
type CandidateEgressDecision struct {
	Allow           bool
	RouteLocalModel string
	Action          string
	Reason          string
}

// CandidateEgressGate is consulted for every candidate after the candidate
// cache is read. Returning Allow=true for everything is the default/no-op
// behavior (no gate installed ⇒ v1 routing is untouched).
type CandidateEgressGate func(ctx context.Context, tenantID string, cand Candidate) CandidateEgressDecision

var (
	candidateEgressGateMu sync.RWMutex
	candidateEgressGate   CandidateEgressGate
)

// SetCandidateEgressGate installs the global P5 candidate egress gate.
// Passing nil removes it (default: v1 routing unchanged).
func SetCandidateEgressGate(g CandidateEgressGate) {
	candidateEgressGateMu.Lock()
	candidateEgressGate = g
	candidateEgressGateMu.Unlock()
}

func currentCandidateEgressGate() CandidateEgressGate {
	candidateEgressGateMu.RLock()
	g := candidateEgressGate
	candidateEgressGateMu.RUnlock()
	return g
}

// applyCandidateEgressGate filters candidates through the installed P5 gate.
//
// It deliberately runs after getCandidates (i.e. after the candidate cache
// lookup): the cached value is the unfiltered catalog facts, so a security
// profile or kernel config change takes effect on the very next request
// instead of waiting for the candidate cache TTL.
func (c *Client) applyCandidateEgressGate(ctx context.Context, model, profile, tenantID, modality string, cands []Candidate) []Candidate {
	gate := currentCandidateEgressGate()
	if gate == nil || len(cands) == 0 {
		return cands
	}
	resolve := func(ctx context.Context, targetModel, targetProfile, targetTenant, targetModality string) ([]Candidate, error) {
		local, _, err := c.getCandidates(ctx, targetModel, targetProfile, targetTenant, targetModality)
		return local, err
	}
	return filterCandidatesByEgress(ctx, gate, model, profile, tenantID, modality, cands, resolve, 0)
}

// candidateEgressResolver resolves a different model's candidates for a
// route_local retry. In production it is backed by Client.getCandidates
// (cache + DB); tests inject a fake.
type candidateEgressResolver func(ctx context.Context, model, profile, tenantID, modality string) ([]Candidate, error)

// filterCandidatesByEgress is the testable core of the gate. depth bounds the
// route_local retry to exactly one hop so a mislabelled local model can never
// trigger an unbounded recursion.
func filterCandidatesByEgress(
	ctx context.Context,
	gate CandidateEgressGate,
	model, profile, tenantID, modality string,
	cands []Candidate,
	resolve candidateEgressResolver,
	depth int,
) []Candidate {
	kept := make([]Candidate, 0, len(cands))
	routeLocalModel := ""
	filtered := 0
	for _, cand := range cands {
		dec := gate(ctx, tenantID, cand)
		if dec.Allow {
			kept = append(kept, cand)
			continue
		}
		filtered++
		if routeLocalModel == "" && dec.RouteLocalModel != "" {
			routeLocalModel = dec.RouteLocalModel
		}
	}
	if filtered == 0 {
		return cands
	}
	if len(kept) > 0 {
		// Mixed pools are unexpected (residency is a canonical-model fact),
		// but if any candidate is allowed we keep only those.
		slog.Info("security_kernel: P5 egress gate filtered part of the candidate pool",
			"tenant_id", tenantID,
			"model", model,
			"kept", len(kept),
			"filtered", filtered)
		return kept
	}

	// Every candidate was denied. Try the approved local destination once.
	if routeLocalModel != "" && depth == 0 && resolve != nil {
		localCands, err := resolve(ctx, routeLocalModel, profile, tenantID, modality)
		if err != nil || len(localCands) == 0 {
			slog.Warn("security_kernel: P5 egress route_local has no usable local candidates; failing closed",
				"tenant_id", tenantID,
				"requested_model", model,
				"local_model", routeLocalModel,
				"error", errString(err))
			return nil
		}
		localKept := filterCandidatesByEgress(ctx, gate, routeLocalModel, profile, tenantID, modality, localCands, resolve, 1)
		if len(localKept) == 0 {
			slog.Warn("security_kernel: P5 egress local destination was also denied; failing closed",
				"tenant_id", tenantID,
				"requested_model", model,
				"local_model", routeLocalModel)
			return nil
		}
		slog.Info("security_kernel: P5 egress rerouted to approved local model",
			"tenant_id", tenantID,
			"requested_model", model,
			"local_model", routeLocalModel,
			"candidates", len(localKept))
		return localKept
	}

	slog.Warn("security_kernel: P5 egress gate denied all candidates; failing closed",
		"tenant_id", tenantID,
		"model", model,
		"candidates", filtered)
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
