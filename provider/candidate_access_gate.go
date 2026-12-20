package provider

import (
	"context"
	"sync"
)

// CandidateAccessGate is invoked at the end of candidate loading (after
// balance enrichment and half-open selection) to enforce tenant-scoped access
// packages and to apply package price overrides. It returns the filtered
// candidates; an empty result means every candidate was denied.
//
// It is a plain function type (instead of an interface in provider) so the
// access-package Checker can live in internal/accesspackage and import
// provider without an import cycle; wiring happens from main/admin via
// SetCandidateAccessGate.
type CandidateAccessGate func(ctx context.Context, tenantID string, cands []Candidate) []Candidate

var (
	candidateAccessGateMu sync.RWMutex
	candidateAccessGate   CandidateAccessGate
)

// SetCandidateAccessGate installs the global candidate access gate. Passing
// nil disables the gate (default; backward compatible).
func SetCandidateAccessGate(g CandidateAccessGate) {
	candidateAccessGateMu.Lock()
	candidateAccessGate = g
	candidateAccessGateMu.Unlock()
}

func currentCandidateAccessGate() CandidateAccessGate {
	candidateAccessGateMu.RLock()
	g := candidateAccessGate
	candidateAccessGateMu.RUnlock()
	return g
}
