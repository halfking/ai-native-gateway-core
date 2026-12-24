package kernel

import (
	"context"
	"strings"
)

// NormalizeResidency maps raw catalog values onto the closed residency set.
// Empty or unrecognized values become ResidencyUnknown, which the P5 egress
// gate treats as a restricted destination under Bank Profile (fail-closed:
// a model whose residency was never labelled must not be treated as local).
func NormalizeResidency(raw string) Residency {
	switch Residency(strings.ToLower(strings.TrimSpace(raw))) {
	case ResidencyLocal:
		return ResidencyLocal
	case ResidencyDomesticCloud:
		return ResidencyDomesticCloud
	case ResidencyOverseas:
		return ResidencyOverseas
	default:
		return ResidencyUnknown
	}
}

// DefaultBankDataTier is the classification assumed under Bank Profile when a
// request carries no explicit tier. P2 classification is not wired to the v1
// request path yet, so assuming the strictest tier is the only fail-closed
// default: an unclassified prompt must not reach an overseas/unknown-residency
// target just because no classifier labelled it.
const DefaultBankDataTier = DataTierHighSensitive

type dataTierCtxKey struct{}

// WithDataTier attaches a request data classification to ctx for the P5
// egress gate. Callers that classify a request (future P2) use this seam;
// unlabelled requests fall back to DefaultBankDataTier under Bank Profile.
func WithDataTier(ctx context.Context, tier DataTier) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, dataTierCtxKey{}, tier)
}

// DataTierFromContext returns the data tier carried by ctx, or "" when none
// was attached.
func DataTierFromContext(ctx context.Context) DataTier {
	if ctx == nil {
		return ""
	}
	tier, _ := ctx.Value(dataTierCtxKey{}).(DataTier)
	return tier
}

// EgressTierFromContext resolves the effective classification used by the P5
// gate: an explicit tier on ctx wins, otherwise DefaultBankDataTier.
func EgressTierFromContext(ctx context.Context) DataTier {
	if tier := DataTierFromContext(ctx); tier != "" {
		return tier
	}
	return DefaultBankDataTier
}

// ProfileForTenant resolves the security profile for tenantID without cloning
// the configuration maps (candidate resolution consults it per request).
func (k *Kernel) ProfileForTenant(tenantID string) Profile {
	if k == nil {
		return ProfileDefault
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.cfg.ProfileForTenant(tenantID)
}

// EgressVerdictForTenant evaluates the P5 residency gate for tenantID against
// the kernel's live configuration. It is the enforcement hook used by the
// routing candidate gate (model catalog residency fact → P5 verdict).
//
//   - default-profile tenants always allow: v1 routing behavior is unchanged;
//   - bank-profile tenants get EvaluateEgress with the same route_local
//     preconditions as kernel.Evaluate (gateRouteLocalVerdict). A route_local
//     that cannot be honoured (no local approved model, local fallback
//     disabled, or P6 OutputGuard unhealthy) is downgraded to ActionBlock —
//     never a silent bypass to the original restricted upstream.
func (k *Kernel) EgressVerdictForTenant(tenantID string, tier DataTier, residency Residency) Verdict {
	if k == nil {
		return Verdict{Point: P5EgressGate, Action: ActionAllow, Reason: "default_profile_egress_allow"}
	}
	k.mu.RLock()
	cfg := k.cfg
	outputGuardHealthy := k.outputGuardHealthy
	k.mu.RUnlock()

	profile := cfg.ProfileForTenant(tenantID)
	if profile != ProfileBank {
		return Verdict{
			Point:         P5EgressGate,
			Action:        ActionAllow,
			Reason:        "default_profile_egress_allow",
			PolicyVersion: cfg.PolicyVersion,
		}
	}
	if tier == "" {
		tier = DefaultBankDataTier
	}
	v := EvaluateEgress(profile, tier, NormalizeResidency(string(residency)), cfg.LocalApprovedModel)
	if v.Action == ActionRouteLocal {
		v = gateRouteLocalVerdict(v, P5EgressGate, cfg, outputGuardHealthy)
	}
	v.PolicyVersion = cfg.PolicyVersion
	return v
}
