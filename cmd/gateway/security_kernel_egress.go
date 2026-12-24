package main

import (
	"context"
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// newCandidateEgressGate bridges the model catalog residency fact
// (provider.Candidate.Residency) to the P5 egress enforcement in the security
// kernel.
//
// It is deliberately a pure consultation over the kernel's live config: no
// content ever crosses this boundary (only tenant id, data tier, residency,
// model action/reason metadata).
//
// Behavior:
//   - default-profile tenants: always allow (v1 routing unchanged);
//   - bank-profile tenants: P5 EvaluateEgress with fail-closed unlabelled
//     tier = high_sensitive; restricted residency (overseas/unknown/invalid)
//     either routes to the approved local model (only when the kernel's
//     route_local preconditions hold) or is denied.
func newCandidateEgressGate(k *seckernel.Kernel) provider.CandidateEgressGate {
	return func(ctx context.Context, tenantID string, cand provider.Candidate) provider.CandidateEgressDecision {
		if k == nil || k.ProfileForTenant(tenantID) != seckernel.ProfileBank {
			return provider.CandidateEgressDecision{Allow: true, Action: string(seckernel.ActionAllow)}
		}
		tier := seckernel.EgressTierFromContext(ctx)
		residency := seckernel.NormalizeResidency(cand.Residency)
		v := k.EgressVerdictForTenant(tenantID, tier, residency)
		dec := provider.CandidateEgressDecision{
			Allow:  v.Action == seckernel.ActionAllow,
			Action: string(v.Action),
			Reason: v.Reason,
		}
		if v.Action == seckernel.ActionRouteLocal {
			dec.RouteLocalModel = v.TargetModel
		}
		return dec
	}
}

// wireSecurityKernelEgressGate installs the P5 candidate egress gate on the
// routing candidate resolver. Always installed for a non-nil kernel so a
// runtime profile/config change takes effect without a restart; default-profile
// tenants hit the always-allow fast path.
func wireSecurityKernelEgressGate(k *seckernel.Kernel) bool {
	if k == nil {
		return false
	}
	provider.SetCandidateEgressGate(newCandidateEgressGate(k))
	cfg := k.Config()
	slog.Info("security_kernel: P5 egress gate wired to candidate resolution",
		"bank_profile", cfg.BankProfileEnabled,
		"bank_tenants", len(cfg.BankProfileTenants),
		"allow_local_fallback", cfg.AllowLocalFallback,
		"local_model_configured", cfg.LocalApprovedModel != "")
	return true
}
