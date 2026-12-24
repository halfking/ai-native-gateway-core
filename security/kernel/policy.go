package kernel

import (
	"fmt"
	"slices"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

// secplugRegistration converts a kernel PluginRef into the shared secplug
// registration envelope used by the failure/eligibility arbitration.
func (r PluginRef) secplugRegistration() secplug.Registration {
	var egress []string
	if r.RequiresNetworkEgress {
		egress = []string{"declared"}
	}
	failurePolicy := r.FailurePolicy
	if failurePolicy == "" && !r.SecurityClass {
		// Preserve the historical default-profile behavior: non-security
		// observe-only plugins degrade to observe/allow instead of blocking.
		failurePolicy = secplug.FailureOpen
	}
	source := secplug.SourceExternal
	if r.Builtin {
		source = secplug.SourceBuiltin
	}
	return secplug.Registration{
		Manifest: secplug.SecurityManifest{
			SchemaVersion:                   1,
			PluginID:                        r.PluginID,
			CapabilityID:                    r.CapabilityID,
			SecurityClass:                   r.SecurityClass,
			DataAccess:                      r.DataAccess,
			TrustDomain:                     r.TrustDomain,
			NetworkEgress:                   egress,
			TimeoutMS:                       secplug.MinTimeoutMS,
			FailurePolicy:                   failurePolicy,
			Kind:                            r.Kind,
			OverridesBuiltin:                r.OverridesBuiltin,
			Points:                          slices.Clone(r.Points),
			DefaultProfileFallbackToBuiltin: !r.Builtin,
		},
		Source:            source,
		Enabled:           true,
		SignatureVerified: r.SignatureVerified,
		Healthy:           r.Healthy,
		Priority:          r.Priority,
	}
}

// ValidatePluginAccess enforces data-access and trust-domain isolation rules.
// It delegates enum validation and the plaintext/egress/trust-domain boundary
// invariants to sdk/secplug so the kernel and standalone plugins share one rule set.
func ValidatePluginAccess(ref PluginRef) error {
	if ref.PluginID == "" {
		return fmt.Errorf("plugin_id is required")
	}
	var egress []string
	if ref.RequiresNetworkEgress {
		egress = []string{"declared"}
	}
	if err := secplug.ValidateDataBoundary(ref.DataAccess, ref.TrustDomain, egress); err != nil {
		return fmt.Errorf("plugin %q: %w", ref.PluginID, err)
	}
	return nil
}

func secplugFailureOptions(opts FailureOptions) secplug.FailurePolicyOptions {
	return secplug.FailurePolicyOptions{
		RouteLocalOnFailure:          opts.AllowLocalFallback,
		AllowUnredactedLocalFallback: opts.AllowLocalFallback && opts.LocalApprovedModel != "",
		OutputGuardHealthy:           opts.OutputGuardHealthy,
	}
}

// HandleFailure decides how the kernel reacts when an active plugin errors or
// times out. The PEP-aware fail-closed rules live in sdk/secplug.DecideFailure;
// this wrapper only converts kernel types.
func HandleFailure(
	point EnforcementPoint,
	profile Profile,
	active PluginRef,
	builtin *PluginRef,
	opts FailureOptions,
) FailureDecision {
	activeReg := active.secplugRegistration()
	var builtinReg *secplug.Registration
	if builtin != nil {
		b := builtin.secplugRegistration()
		builtinReg = &b
	}
	out := secplug.DecideFailure(profile, point, activeReg, builtinReg, secplugFailureOptions(opts))
	dec := FailureDecision{
		Point:             point,
		Action:            Action(out.Action),
		FallbackToBuiltin: out.FallbackToBuiltin,
		ReasonCode:        out.Reason,
	}
	if dec.Action == ActionRouteLocal {
		dec.TargetModel = opts.LocalApprovedModel
	}
	return dec
}

// gateRouteLocalVerdict enforces the single route_local threshold on direct
// plugin verdicts: only P2-P5 with local fallback enabled, an approved local
// model configured, and a healthy P6 OutputGuard may return route_local.
// Anything else is downgraded to fail-closed ActionBlock.
func gateRouteLocalVerdict(v Verdict, point EnforcementPoint, cfg Config, outputGuardHealthy bool) Verdict {
	if v.Action != ActionRouteLocal {
		return v
	}
	opts := secplug.FailurePolicyOptions{
		RouteLocalOnFailure:          cfg.AllowLocalFallback,
		AllowUnredactedLocalFallback: cfg.AllowLocalFallback && cfg.LocalApprovedModel != "",
		OutputGuardHealthy:           outputGuardHealthy,
	}
	if !secplug.RouteLocalAllowed(point, opts) {
		v.Action = ActionBlock
		v.TargetModel = ""
		if v.Reason == "" {
			v.Reason = "route_local_preconditions_not_met"
		}
		return v
	}
	if v.TargetModel == "" {
		v.TargetModel = cfg.LocalApprovedModel
	}
	return v
}

// tierNeedsEgressRestriction reports whether a data tier requires a restricted
// residency (overseas/unknown) to be blocked or rerouted under Bank Profile.
//
// Fail-closed: only an explicitly non-sensitive label (public/internal) may
// reach a restricted residency. Sensitive, high_sensitive, and any empty or
// unrecognized tier (classification absent/unlabelled) are treated as
// requiring restriction — otherwise an unclassified prompt would bypass the
// gate simply because no label was set.
func tierNeedsEgressRestriction(tier DataTier) bool {
	switch tier {
	case DataTierPublic, DataTierInternal:
		return false
	default:
		return true
	}
}

// EvaluateEgress evaluates the P5 residency gate for a given profile, data tier,
// and target model residency.
//
// Unrecognized or empty residency values are normalized to ResidencyUnknown
// (restricted) so a mistyped catalog label fails closed instead of allowing.
func EvaluateEgress(profile Profile, tier DataTier, residency Residency, localApprovedModel string) Verdict {
	if profile != ProfileBank {
		return Verdict{
			Point:  P5EgressGate,
			Action: ActionAllow,
			Reason: "default_profile_egress_allow",
		}
	}

	sensitive := tierNeedsEgressRestriction(tier)
	normalized := NormalizeResidency(string(residency))
	restrictedResidency := normalized == ResidencyOverseas || normalized == ResidencyUnknown

	if sensitive && restrictedResidency {
		if localApprovedModel != "" {
			return Verdict{
				Point:       P5EgressGate,
				Action:      ActionRouteLocal,
				RuleIDs:     []string{"bank.egress.residency.route_local"},
				Severity:    "high",
				Reason:      "sensitive_data_restricted_residency_route_local",
				TargetModel: localApprovedModel,
			}
		}
		return Verdict{
			Point:    P5EgressGate,
			Action:   ActionBlock,
			RuleIDs:  []string{"bank.egress.residency.block"},
			Severity: "high",
			Reason:   "sensitive_data_restricted_residency_block",
		}
	}

	return Verdict{
		Point:  P5EgressGate,
		Action: ActionAllow,
		Reason: "bank_egress_residency_allowed",
	}
}
