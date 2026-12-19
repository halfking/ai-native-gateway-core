package kernel

import "fmt"

// ValidatePluginAccess enforces data-access and trust-domain isolation rules.
// Hard rule: any plugin that requires network egress or runs as an external
// sidecar MUST NOT receive original plaintext.
func ValidatePluginAccess(ref PluginRef) error {
	if ref.PluginID == "" {
		return fmt.Errorf("plugin_id is required")
	}
	if ref.RequiresNetworkEgress && ref.DataAccess == DataAccessOriginalText {
		return fmt.Errorf("plugin %q requires network egress and must not declare data_access=%s", ref.PluginID, DataAccessOriginalText)
	}
	if ref.TrustDomain == TrustDomainExternalSidecar && ref.DataAccess == DataAccessOriginalText {
		return fmt.Errorf("plugin %q runs in %s and must not declare data_access=%s", ref.PluginID, TrustDomainExternalSidecar, DataAccessOriginalText)
	}
	return nil
}

// HandleFailure decides how the kernel reacts when an active plugin errors or
// times out at a specific enforcement point (PEP-aware fail-closed arbitration).
//
// Bank Security Profile rules:
//   - P0Auth, P1Profile, P6OutputGuard, P7Restore: ALWAYS ActionBlock (never
//     route_local and never fallback to builtin).
//   - P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate: never fallback
//     to builtin for security-class plugins; may return ActionRouteLocal ONLY
//     when opts.AllowLocalFallback && opts.LocalApprovedModel != "" &&
//     opts.OutputGuardHealthy; otherwise ActionBlock.
//   - Never bypasses to an external model.
//
// Default Profile rules:
//   - External plugins with an available builtin safely fall back to builtin.
//   - Builtin security-class plugins fail closed (ActionBlock).
//   - Non-security observe-only plugins degrade to ActionObserve.
func HandleFailure(
	point EnforcementPoint,
	profile Profile,
	active PluginRef,
	builtin *PluginRef,
	opts FailureOptions,
) FailureDecision {
	if profile == ProfileBank {
		switch point {
		case P0Auth, P1Profile, P6OutputGuard, P7Restore:
			return FailureDecision{
				Point:             point,
				Action:            ActionBlock,
				FallbackToBuiltin: false,
				ReasonCode:        fmt.Sprintf("bank_fail_closed_%s_mandatory_block", string(point)),
			}
		case P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate:
			if opts.AllowLocalFallback && opts.LocalApprovedModel != "" && opts.OutputGuardHealthy {
				return FailureDecision{
					Point:             point,
					Action:            ActionRouteLocal,
					FallbackToBuiltin: false,
					ReasonCode:        fmt.Sprintf("bank_fail_closed_%s_route_local", string(point)),
					TargetModel:       opts.LocalApprovedModel,
				}
			}
			return FailureDecision{
				Point:             point,
				Action:            ActionBlock,
				FallbackToBuiltin: false,
				ReasonCode:        fmt.Sprintf("bank_fail_closed_%s_block", string(point)),
			}
		default:
			return FailureDecision{
				Point:             point,
				Action:            ActionBlock,
				FallbackToBuiltin: false,
				ReasonCode:        "bank_fail_closed_unknown_point",
			}
		}
	}

	// Default profile: preserve smooth operability with safe builtin fallback.
	if !active.Builtin && builtin != nil {
		return FailureDecision{
			Point:             point,
			Action:            ActionObserve,
			FallbackToBuiltin: true,
			ReasonCode:        "default_fallback_builtin",
		}
	}
	if active.SecurityClass {
		return FailureDecision{
			Point:             point,
			Action:            ActionBlock,
			FallbackToBuiltin: false,
			ReasonCode:        "default_security_builtin_fail_closed",
		}
	}
	return FailureDecision{
		Point:             point,
		Action:            ActionObserve,
		FallbackToBuiltin: false,
		ReasonCode:        "default_non_security_observe",
	}
}

// EvaluateEgress evaluates the P5 residency gate for a given profile, data tier,
// and target model residency.
func EvaluateEgress(profile Profile, tier DataTier, residency Residency, localApprovedModel string) Verdict {
	if profile != ProfileBank {
		return Verdict{
			Point:  P5EgressGate,
			Action: ActionAllow,
			Reason: "default_profile_egress_allow",
		}
	}

	sensitive := tier == DataTierSensitive || tier == DataTierHighSensitive
	restrictedResidency := residency == ResidencyOverseas || residency == ResidencyUnknown || residency == ""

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
