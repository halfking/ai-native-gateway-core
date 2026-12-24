package secplug

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// PluginSource distinguishes llm-gateway-go built-in defaults from standalone plugins.
type PluginSource string

const (
	SourceBuiltin  PluginSource = "builtin"
	SourceExternal PluginSource = "external"
)

// Registration holds runtime registration state for one plugin bound to a capability slot.
type Registration struct {
	Manifest          SecurityManifest
	Source            PluginSource
	Enabled           bool
	SignatureVerified bool
	Healthy           bool
	Priority          int // Lower value wins among same-tier external plugins.
}

// Resolution describes the active plugin selected for a capability slot.
type Resolution struct {
	Active          Registration
	OverrodeBuiltin bool
	FallbackBuiltin *Registration
}

// FailurePolicyOptions controls whether a bank-profile failure at eligible
// pre-egress PEPs (P2-P5) may fail closed by routing to an approved local model.
// The zero value is strictly fail-closed (ActionBlock).
type FailurePolicyOptions struct {
	// RouteLocalOnFailure enables routing to a local approved model when a
	// P2-P5 security plugin fails under ProfileBank.
	RouteLocalOnFailure bool
	// AllowUnredactedLocalFallback indicates the target local model is explicitly
	// authorized to receive unredacted/unclassified prompts in the isolated zone.
	AllowUnredactedLocalFallback bool
	// OutputGuardHealthy reports whether P6 output guard is currently healthy.
	// Local fallback is forbidden when P6 is unhealthy.
	OutputGuardHealthy bool
}

// FailureOutcome describes what the kernel PEP must do when the active plugin fails/times out.
type FailureOutcome struct {
	FallbackToBuiltin bool
	FallbackPluginID  string
	Action            Action
	Reason            string
}

// Resolver arbitrates built-in default standard plugins vs standalone overriding plugins.
type Resolver struct {
	mu           sync.RWMutex
	byCapability map[string][]Registration
}

func NewResolver() *Resolver {
	return &Resolver{
		byCapability: make(map[string][]Registration),
	}
}

// Register adds a built-in or external plugin registration.
func (r *Resolver) Register(reg Registration) error {
	if reg.Source != SourceBuiltin && reg.Source != SourceExternal {
		return fmt.Errorf("invalid plugin source: %q", reg.Source)
	}
	if err := reg.Manifest.Validate(ProfileDefault); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	capID := reg.Manifest.CapabilityID
	list := r.byCapability[capID]
	for i := range list {
		if list[i].Manifest.PluginID == reg.Manifest.PluginID {
			list[i] = reg
			r.byCapability[capID] = list
			return nil
		}
	}
	r.byCapability[capID] = append(list, reg)
	return nil
}

// Resolve selects the active implementation for capabilityID under profile.
func (r *Resolver) Resolve(profile Profile, capabilityID string) (Resolution, error) {
	if !profile.Valid() {
		return Resolution{}, fmt.Errorf("unknown profile: %q", profile)
	}
	r.mu.RLock()
	candidates := append([]Registration(nil), r.byCapability[capabilityID]...)
	r.mu.RUnlock()

	var builtin *Registration
	var externals []Registration

	for i := range candidates {
		c := candidates[i]
		if !c.Enabled {
			continue
		}
		if c.Source == SourceBuiltin {
			if err := c.Manifest.Validate(profile); err != nil {
				continue
			}
			cp := c
			builtin = &cp
			continue
		}
		externals = append(externals, c)
	}

	sort.Slice(externals, func(i, j int) bool {
		if externals[i].Priority != externals[j].Priority {
			return externals[i].Priority < externals[j].Priority
		}
		return externals[i].Manifest.PluginID < externals[j].Manifest.PluginID
	})

	for _, ext := range externals {
		if !ext.Manifest.OverridesBuiltin && builtin != nil {
			continue
		}
		if err := ext.Manifest.Validate(profile); err != nil {
			if profile == ProfileBank && ext.Manifest.SecurityClass {
				return Resolution{}, err
			}
			continue
		}
		if err := RegistrationEligible(profile, ext); err != nil {
			if errors.Is(err, ErrUnverifiedSignature) {
				return Resolution{}, err
			}
			if !ext.Healthy {
				if profile == ProfileDefault && ext.Manifest.DefaultProfileFallbackToBuiltin && builtin != nil && builtin.Healthy {
					return Resolution{Active: *builtin, OverrodeBuiltin: false, FallbackBuiltin: builtin}, nil
				}
				if profile == ProfileBank && ext.Manifest.SecurityClass {
					return Resolution{}, fmt.Errorf("security plugin %s is unhealthy under bank profile (fail-closed)", ext.Manifest.PluginID)
				}
				continue
			}
			if profile == ProfileBank && ext.Manifest.SecurityClass {
				return Resolution{}, err
			}
			continue
		}
		return Resolution{
			Active:          ext,
			OverrodeBuiltin: builtin != nil,
			FallbackBuiltin: builtin,
		}, nil
	}

	if builtin != nil && builtin.Healthy {
		return Resolution{Active: *builtin, OverrodeBuiltin: false, FallbackBuiltin: builtin}, nil
	}

	return Resolution{}, fmt.Errorf("%w: %s", ErrCapabilityNotFound, capabilityID)
}

// RegistrationEligible applies the profile-level eligibility gates shared by
// Resolver and the gateway security kernel: under ProfileBank every external
// plugin must carry a verified signature, and an unhealthy registration is not
// eligible to serve. Callers decide whether an ineligible plugin falls back to
// a builtin or fails closed.
func RegistrationEligible(profile Profile, reg Registration) error {
	if !profile.Valid() {
		return fmt.Errorf("unknown profile: %q", profile)
	}
	if profile == ProfileBank && reg.Source == SourceExternal && !reg.SignatureVerified {
		return fmt.Errorf("%w: plugin %s", ErrUnverifiedSignature, reg.Manifest.PluginID)
	}
	if !reg.Healthy {
		return fmt.Errorf("security plugin %s is unhealthy under %s profile", reg.Manifest.PluginID, profile)
	}
	return nil
}

// RouteLocalAllowed reports whether a local-model reroute is permitted at point
// under the given failure-policy options. It is the single threshold shared by
// failure arbitration and direct plugin verdicts.
func RouteLocalAllowed(point EnforcementPoint, opts FailurePolicyOptions) bool {
	switch point {
	case P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate:
		return opts.RouteLocalOnFailure && opts.AllowUnredactedLocalFallback && opts.OutputGuardHealthy
	default:
		return false
	}
}

// DecideFailure is the package-level failure arbitration shared by Resolver and
// the gateway security kernel. See Resolver.HandleFailure for the full rules.
func DecideFailure(
	profile Profile,
	point EnforcementPoint,
	active Registration,
	builtin *Registration,
	opts FailurePolicyOptions,
) FailureOutcome {
	if profile == ProfileBank && active.Manifest.SecurityClass {
		switch point {
		case P0Auth, P6OutputGuard, P7Restore:
			return FailureOutcome{
				FallbackToBuiltin: false,
				Action:            ActionBlock,
				Reason:            fmt.Sprintf("bank profile fail-closed: %s failure must block (local fallback forbidden)", point),
			}
		case P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate:
			if RouteLocalAllowed(point, opts) {
				return FailureOutcome{
					FallbackToBuiltin: false,
					Action:            ActionRouteLocal,
					Reason:            fmt.Sprintf("bank profile fail-closed at %s: route to approved local model", point),
				}
			}
			return FailureOutcome{
				FallbackToBuiltin: false,
				Action:            ActionBlock,
				Reason:            fmt.Sprintf("bank profile fail-closed at %s: security plugin unavailable and local fallback preconditions not met", point),
			}
		default:
			return FailureOutcome{
				FallbackToBuiltin: false,
				Action:            ActionBlock,
				Reason:            fmt.Sprintf("bank profile fail-closed: non-routable enforcement point %q must block", point),
			}
		}
	}

	if profile == ProfileDefault &&
		active.Source == SourceExternal &&
		active.Manifest.DefaultProfileFallbackToBuiltin &&
		builtin != nil && builtin.Enabled && builtin.Healthy {
		return FailureOutcome{
			FallbackToBuiltin: true,
			FallbackPluginID:  builtin.Manifest.PluginID,
			Action:            ActionAlertOnly,
			Reason:            "default profile fallback to builtin standard plugin",
		}
	}

	if active.Manifest.FailurePolicy == FailureOpen && profile == ProfileDefault {
		return FailureOutcome{
			FallbackToBuiltin: false,
			Action:            ActionAlertOnly,
			Reason:            "default profile fail_open passthrough",
		}
	}

	return FailureOutcome{
		FallbackToBuiltin: false,
		Action:            ActionBlock,
		Reason:            "fail-closed: plugin failed with no fallback",
	}
}

// HandleFailure decides kernel behavior when an active plugin times out or errors at runtime.
//
// Under ProfileBank for security_class plugins:
//   - P0Auth, P6OutputGuard, P7Restore (and any non-P2..P5/unknown point) MUST strictly return ActionBlock.
//   - P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate may return ActionRouteLocal ONLY when
//     RouteLocalOnFailure, AllowUnredactedLocalFallback, and OutputGuardHealthy are all true;
//     otherwise they strictly return ActionBlock.
//
// Under ProfileDefault, built-in fallback and fail_open semantics remain unchanged.
func (r *Resolver) HandleFailure(
	profile Profile,
	point EnforcementPoint,
	active Registration,
	builtin *Registration,
	opts FailurePolicyOptions,
) FailureOutcome {
	return DecideFailure(profile, point, active, builtin, opts)
}
