package main

import (
	"context"
	"testing"

	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

func bankEgressTestKernel(t *testing.T) *seckernel.Kernel {
	t.Helper()
	provider.SetCandidateEgressGate(nil)
	t.Cleanup(func() { provider.SetCandidateEgressGate(nil) })

	cfg := seckernel.DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = seckernel.ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[seckernel.EnforcementPoint]bool{seckernel.P5EgressGate: true}
	cfg.BankProfileTenants = map[string]bool{"bank-tenant": true}
	cfg.AllowLocalFallback = true
	cfg.LocalApprovedModel = "local-qwen-bank"
	cfg.PolicyVersion = "v1-test"
	return seckernel.New(cfg)
}

func TestCandidateEgressGate_DefaultTenantUnchanged(t *testing.T) {
	k := bankEgressTestKernel(t)
	gate := newCandidateEgressGate(k)
	for _, res := range []string{"overseas", "unknown", "local", ""} {
		dec := gate(context.Background(), "normal-tenant", provider.Candidate{RawModel: "m", Residency: res})
		if !dec.Allow || dec.RouteLocalModel != "" {
			t.Fatalf("default tenant residency=%q must be allowed, got %+v", res, dec)
		}
	}
	// nil kernel is a no-op gate.
	if dec := newCandidateEgressGate(nil)(context.Background(), "bank-tenant", provider.Candidate{Residency: "overseas"}); !dec.Allow {
		t.Fatalf("nil kernel gate must allow, got %+v", dec)
	}
}

func TestCandidateEgressGate_BankBlocksRestrictedResidency(t *testing.T) {
	k := bankEgressTestKernel(t)
	gate := newCandidateEgressGate(k)
	ctx := context.Background() // no tier attached ⇒ fail-closed high_sensitive

	for _, res := range []string{"overseas", "unknown", "", "bogus"} {
		dec := gate(ctx, "bank-tenant", provider.Candidate{RawModel: "gpt-4o", Residency: res})
		if dec.Allow {
			t.Fatalf("bank tenant residency=%q must be denied in candidate gate", res)
		}
		if dec.RouteLocalModel != "local-qwen-bank" {
			t.Fatalf("bank tenant residency=%q must request route_local to the approved local model, got %+v", res, dec)
		}
	}
	for _, res := range []string{"local", "domestic_cloud"} {
		dec := gate(ctx, "bank-tenant", provider.Candidate{RawModel: "qwen", Residency: res})
		if !dec.Allow {
			t.Fatalf("bank tenant residency=%q must be allowed, got %+v", res, dec)
		}
	}
}

func TestCandidateEgressGate_TierControlsRestriction(t *testing.T) {
	k := bankEgressTestKernel(t)
	gate := newCandidateEgressGate(k)

	publicCtx := seckernel.WithDataTier(context.Background(), seckernel.DataTierPublic)
	if dec := gate(publicCtx, "bank-tenant", provider.Candidate{Residency: "overseas"}); !dec.Allow {
		t.Fatalf("public-tier bank request to overseas must be allowed, got %+v", dec)
	}
	internalCtx := seckernel.WithDataTier(context.Background(), seckernel.DataTierInternal)
	if dec := gate(internalCtx, "bank-tenant", provider.Candidate{Residency: "overseas"}); !dec.Allow {
		t.Fatalf("internal-tier bank request to overseas must be allowed, got %+v", dec)
	}
	sensitiveCtx := seckernel.WithDataTier(context.Background(), seckernel.DataTierSensitive)
	if dec := gate(sensitiveCtx, "bank-tenant", provider.Candidate{Residency: "unknown"}); dec.Allow {
		t.Fatalf("sensitive-tier bank request to unknown residency must be denied, got %+v", dec)
	}
}

func TestCandidateEgressGate_RouteLocalPreconditions(t *testing.T) {
	k := bankEgressTestKernel(t)
	gate := newCandidateEgressGate(k)
	ctx := seckernel.WithDataTier(context.Background(), seckernel.DataTierHighSensitive)
	cand := provider.Candidate{RawModel: "gpt-4o", Residency: "overseas"}

	dec := gate(ctx, "bank-tenant", cand)
	if dec.Allow || dec.RouteLocalModel != "local-qwen-bank" {
		t.Fatalf("healthy P6 + fallback must route_local, got %+v", dec)
	}

	// Unhealthy P6 downgrades route_local to a plain block (no route target).
	k.SetOutputGuardHealthy(false)
	dec = gate(ctx, "bank-tenant", cand)
	if dec.Allow || dec.RouteLocalModel != "" {
		t.Fatalf("unhealthy P6 must downgrade route_local to block without a target, got %+v", dec)
	}

	// Disabling local fallback downgrades route_local to block even when P6 is healthy.
	k.SetOutputGuardHealthy(true)
	cfg := k.Config()
	cfg.AllowLocalFallback = false
	k.UpdateConfig(cfg)
	dec = gate(ctx, "bank-tenant", cand)
	if dec.Allow || dec.RouteLocalModel != "" {
		t.Fatalf("disabled local fallback must block restricted residency, got %+v", dec)
	}
}

func TestWireSecurityKernelEgressGate(t *testing.T) {
	k := bankEgressTestKernel(t)
	if !wireSecurityKernelEgressGate(k) {
		t.Fatal("wireSecurityKernelEgressGate must report success for a non-nil kernel")
	}
	// The installed global gate must deny a bank-tenant overseas candidate.
	gate := newCandidateEgressGate(k)
	dec := gate(context.Background(), "bank-tenant", provider.Candidate{Residency: "overseas"})
	if dec.Allow {
		t.Fatalf("wired gate must deny bank-tenant overseas candidate, got %+v", dec)
	}
	if wireSecurityKernelEgressGate(nil) {
		t.Fatal("nil kernel must not install a gate")
	}
}

func TestCandidateEgressGate_BankEnforcedWhenKernelModeOff(t *testing.T) {
	provider.SetCandidateEgressGate(nil)
	t.Cleanup(func() { provider.SetCandidateEgressGate(nil) })

	// Kernel master switch/mode is off, but the tenant is under Bank Profile.
	// The P5 egress gate keys off the profile, not the kernel mode: an operator
	// rolling back must clear the Bank profile, otherwise "Bank on + kernel off"
	// would silently let restricted-residency candidates through.
	cfg := seckernel.DefaultConfig()
	cfg.Enabled = false
	cfg.Mode = seckernel.ModeOff
	cfg.BankProfileTenants = map[string]bool{"bank-tenant": true}
	k := seckernel.New(cfg)
	gate := newCandidateEgressGate(k)

	if dec := gate(context.Background(), "bank-tenant", provider.Candidate{Residency: "overseas"}); dec.Allow {
		t.Fatalf("bank tenant overseas must stay denied while Bank profile is active, got %+v", dec)
	}
	if dec := gate(context.Background(), "bank-tenant", provider.Candidate{Residency: "unknown"}); dec.Allow {
		t.Fatalf("bank tenant unknown must stay denied while Bank profile is active, got %+v", dec)
	}
	if dec := gate(context.Background(), "normal-tenant", provider.Candidate{Residency: "overseas"}); !dec.Allow {
		t.Fatalf("default tenant must stay allowed regardless of kernel mode, got %+v", dec)
	}
}
