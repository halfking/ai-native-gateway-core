package kernel

import (
	"context"
	"testing"
)

func TestNormalizeResidency(t *testing.T) {
	cases := map[string]Residency{
		"local":           ResidencyLocal,
		" LOCAL ":         ResidencyLocal,
		"domestic_cloud":  ResidencyDomesticCloud,
		"Domestic_Cloud ": ResidencyDomesticCloud,
		"overseas":        ResidencyOverseas,
		"unknown":         ResidencyUnknown,
		"":                ResidencyUnknown,
		"  ":              ResidencyUnknown,
		"mars":            ResidencyUnknown,
	}
	for raw, want := range cases {
		if got := NormalizeResidency(raw); got != want {
			t.Errorf("NormalizeResidency(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestEvaluateEgressFailClosedMatrix(t *testing.T) {
	const localModel = "local-qwen-bank"

	// Default profile is untouched for every residency/tier combination.
	for _, tier := range []DataTier{DataTierPublic, DataTierInternal, DataTierSensitive, DataTierHighSensitive, ""} {
		for _, res := range []Residency{ResidencyLocal, ResidencyDomesticCloud, ResidencyOverseas, ResidencyUnknown, ""} {
			v := EvaluateEgress(ProfileDefault, tier, res, localModel)
			if v.Action != ActionAllow {
				t.Errorf("default profile tier=%q residency=%q must allow, got %+v", tier, res, v)
			}
		}
	}

	// Bank profile: restricted residency only receives explicitly non-sensitive data.
	for _, tier := range []DataTier{DataTierPublic, DataTierInternal} {
		for _, res := range []Residency{ResidencyOverseas, ResidencyUnknown, "", "bogus"} {
			v := EvaluateEgress(ProfileBank, tier, res, localModel)
			if v.Action != ActionAllow {
				t.Errorf("bank tier=%q residency=%q must allow, got %+v", tier, res, v)
			}
		}
	}

	// Sensitive, high_sensitive, empty and unrecognized tiers all require restriction.
	for _, tier := range []DataTier{DataTierSensitive, DataTierHighSensitive, "", "unlabelled"} {
		for _, res := range []Residency{ResidencyOverseas, ResidencyUnknown, "", "bogus"} {
			vRoute := EvaluateEgress(ProfileBank, tier, res, localModel)
			if vRoute.Action != ActionRouteLocal || vRoute.TargetModel != localModel {
				t.Errorf("bank tier=%q residency=%q with local model must route_local, got %+v", tier, res, vRoute)
			}
			vBlock := EvaluateEgress(ProfileBank, tier, res, "")
			if vBlock.Action != ActionBlock {
				t.Errorf("bank tier=%q residency=%q without local model must block, got %+v", tier, res, vBlock)
			}
		}
	}

	// Local and domestic_cloud remain reachable for sensitive data under bank.
	for _, res := range []Residency{ResidencyLocal, ResidencyDomesticCloud} {
		v := EvaluateEgress(ProfileBank, DataTierHighSensitive, res, "")
		if v.Action != ActionAllow {
			t.Errorf("bank high_sensitive residency=%q must allow, got %+v", res, v)
		}
	}
}

func TestEgressVerdictForTenant(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BankProfileTenants = map[string]bool{"bank-tenant": true}
	cfg.LocalApprovedModel = "local-qwen-bank"
	cfg.AllowLocalFallback = true
	cfg.PolicyVersion = "v1-test"
	k := New(cfg)

	// Default tenant: always allow, regardless of residency/tier.
	if v := k.EgressVerdictForTenant("normal-tenant", DataTierHighSensitive, ResidencyOverseas); v.Action != ActionAllow {
		t.Fatalf("default tenant must allow, got %+v", v)
	}

	// Bank tenant: unclassified (default high_sensitive) overseas → route_local.
	v := k.EgressVerdictForTenant("bank-tenant", "", ResidencyOverseas)
	if v.Action != ActionRouteLocal || v.TargetModel != "local-qwen-bank" {
		t.Fatalf("bank tenant unclassified overseas must route_local, got %+v", v)
	}
	if v.PolicyVersion != "v1-test" {
		t.Fatalf("policy version = %q, want v1-test", v.PolicyVersion)
	}

	// Explicit public tier passes through the gate.
	if v := k.EgressVerdictForTenant("bank-tenant", DataTierPublic, ResidencyOverseas); v.Action != ActionAllow {
		t.Fatalf("bank tenant public overseas must allow, got %+v", v)
	}

	// Unknown/mistyped residency is restricted and blocks when no local model.
	cfgNoLocal := DefaultConfig()
	cfgNoLocal.BankProfileEnabled = true
	kBlock := New(cfgNoLocal)
	if v := kBlock.EgressVerdictForTenant("any", DataTierHighSensitive, Residency("mars")); v.Action != ActionBlock {
		t.Fatalf("invalid residency must block under bank, got %+v", v)
	}

	// Route_local preconditions: without AllowLocalFallback the verdict is a block.
	cfgNoFallback := DefaultConfig()
	cfgNoFallback.BankProfileEnabled = true
	cfgNoFallback.LocalApprovedModel = "local-qwen-bank"
	kNoFallback := New(cfgNoFallback)
	if v := kNoFallback.EgressVerdictForTenant("any", DataTierHighSensitive, ResidencyOverseas); v.Action != ActionBlock {
		t.Fatalf("route_local must be downgraded to block when AllowLocalFallback is off, got %+v", v)
	}

	// Route_local preconditions: unhealthy P6 OutputGuard downgrades to block.
	k.SetOutputGuardHealthy(false)
	if v := k.EgressVerdictForTenant("bank-tenant", DataTierHighSensitive, ResidencyOverseas); v.Action != ActionBlock {
		t.Fatalf("route_local must be downgraded to block when OutputGuard is unhealthy, got %+v", v)
	}
	k.SetOutputGuardHealthy(true)
	if v := k.EgressVerdictForTenant("bank-tenant", DataTierHighSensitive, ResidencyOverseas); v.Action != ActionRouteLocal {
		t.Fatalf("route_local must be restored when OutputGuard is healthy, got %+v", v)
	}
}

func TestProfileForTenantAndDataTierContext(t *testing.T) {
	if got := (*Kernel)(nil).ProfileForTenant("x"); got != ProfileDefault {
		t.Fatalf("nil kernel profile = %q, want default", got)
	}
	cfg := DefaultConfig()
	cfg.BankProfileEnabled = true
	k := New(cfg)
	if got := k.ProfileForTenant("any"); got != ProfileBank {
		t.Fatalf("profile = %q, want bank", got)
	}

	// Unlabelled context resolves to the fail-closed default tier.
	if got := EgressTierFromContext(context.Background()); got != DefaultBankDataTier {
		t.Fatalf("unlabelled tier = %q, want %q", got, DefaultBankDataTier)
	}
	ctx := WithDataTier(context.Background(), DataTierPublic)
	if got := DataTierFromContext(ctx); got != DataTierPublic {
		t.Fatalf("tier = %q, want public", got)
	}
	if got := EgressTierFromContext(ctx); got != DataTierPublic {
		t.Fatalf("effective tier = %q, want public", got)
	}
}
