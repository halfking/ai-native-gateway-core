// Package kernel implements the dual-track security kernel and v1 passthrough
// adapters for llm-gateway-go (Phase 2.2 / S-W1).
//
// Design invariants:
//   - All switches default to OFF; when OFF, existing v1 handlers and
//     middlewares execute with zero behavioral change.
//   - DevOps / ops never touch business content: metrics, shadow diff events,
//     and verdicts carry only rule IDs, policy versions, severities, and
//     structured reason codes—never raw prompts, responses, or PII snippets.
//   - Bank Security Profile is fail-closed: security failures at P0/P1/P6/P7
//     always block; P2-P5 may route to a local approved model only when
//     explicitly enabled and P6 OutputGuard is healthy.
//
// The shared vocabulary (enforcement points, profiles, actions, data access,
// trust domains, failure policy) is defined once in sdk/secplug and aliased
// here so the kernel and standalone plugins cannot drift.
package kernel

import (
	"fmt"
	"strings"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

// EnforcementPoint identifies an unbypassable kernel Policy Enforcement Point (P0-P7).
type EnforcementPoint = secplug.EnforcementPoint

const (
	P0Auth          = secplug.P0Auth
	P1Profile       = secplug.P1Profile
	P2Classify      = secplug.P2Classify
	P3InputSanitize = secplug.P3InputSanitize
	P4PolicyDecide  = secplug.P4PolicyDecide
	P5EgressGate    = secplug.P5EgressGate
	P6OutputGuard   = secplug.P6OutputGuard
	P7Restore       = secplug.P7Restore
)

// AllEnforcementPoints returns all 8 kernel enforcement points in pipeline order.
func AllEnforcementPoints() []EnforcementPoint {
	return []EnforcementPoint{
		P0Auth,
		P1Profile,
		P2Classify,
		P3InputSanitize,
		P4PolicyDecide,
		P5EgressGate,
		P6OutputGuard,
		P7Restore,
	}
}

// ParseEnforcementPoint parses a case-insensitive point name (e.g. "P3", "p6").
func ParseEnforcementPoint(raw string) (EnforcementPoint, error) {
	p := EnforcementPoint(strings.ToUpper(strings.TrimSpace(raw)))
	if !p.Valid() {
		return "", fmt.Errorf("unknown enforcement point: %q", raw)
	}
	return p, nil
}

// Profile selects the security enforcement profile.
type Profile = secplug.Profile

const (
	ProfileDefault = secplug.ProfileDefault
	ProfileBank    = secplug.ProfileBank
)

// Action is the normalized verdict action produced by a security evaluation.
type Action = secplug.Action

const (
	ActionAllow      = secplug.ActionAllow
	ActionRedact     = secplug.ActionRedact
	ActionBlock      = secplug.ActionBlock
	ActionRouteLocal = secplug.ActionRouteLocal
	ActionAlertOnly  = secplug.ActionAlertOnly
)

// DataAccess declares the highest level of content visibility a plugin requires.
type DataAccess = secplug.DataAccess

const (
	DataAccessNone      = secplug.DataAccessNone
	DataAccessMetadata  = secplug.DataAccessMetadata
	DataAccessRedacted  = secplug.DataAccessRedacted
	DataAccessPlaintext = secplug.DataAccessPlaintext
)

// TrustDomain declares the execution trust boundary of a plugin.
type TrustDomain = secplug.TrustDomain

const (
	TrustDomainInProcess   = secplug.TrustDomainInProcess
	TrustDomainSameHost    = secplug.TrustDomainSameHost
	TrustDomainInternalNet = secplug.TrustDomainInternalNet
	TrustDomainExternal    = secplug.TrustDomainExternal
)

// Residency describes the jurisdictional/deployment residency of an upstream model.
type Residency string

const (
	ResidencyLocal         Residency = "local"
	ResidencyDomesticCloud Residency = "domestic_cloud"
	ResidencyOverseas      Residency = "overseas"
	ResidencyUnknown       Residency = "unknown"
)

// DataTier describes the classification level of a request payload.
type DataTier string

const (
	DataTierPublic        DataTier = "public"
	DataTierInternal      DataTier = "internal"
	DataTierSensitive     DataTier = "sensitive"
	DataTierHighSensitive DataTier = "high_sensitive"
)

// PluginRef identifies a concrete plugin binding registered at an enforcement point.
// Priority follows secplug semantics: lower value wins. Healthy and
// SignatureVerified feed the shared secplug eligibility gates.
//
// The Kind / OverridesBuiltin / Points fields carry the security.json
// declaration of an external plugin into the kernel binding (see
// PluginRefFromSecurityManifest) so the manifest and the kernel cannot
// describe different plugins.
type PluginRef struct {
	PluginID              string
	CapabilityID          string
	Version               string
	SecurityClass         bool
	Builtin               bool
	DataAccess            DataAccess
	TrustDomain           TrustDomain
	RequiresNetworkEgress bool
	Priority              int
	SignatureVerified     bool
	Healthy               bool
	FailurePolicy         secplug.FailurePolicy

	// Kind is the plugin role declared by security.json (classifier,
	// redactor, session_service, …). Empty for synthetic built-in refs.
	Kind secplug.PluginKind

	// OverridesBuiltin records whether the plugin declared that it may take
	// over a built-in default plugin at the same enforcement point.
	OverridesBuiltin bool

	// Points are the enforcement points the plugin declared (external only).
	Points []EnforcementPoint
}

// Verdict is the structured decision returned by a kernel or legacy security check.
// Reason and MetadataOnly MUST contain only rule codes/explanations and non-sensitive
// operational metadata—never raw prompts, model outputs, or PII snippets.
type Verdict struct {
	Point         EnforcementPoint
	Action        Action
	RuleIDs       []string
	Severity      string
	PolicyVersion string
	Reason        string
	TargetModel   string
	Modified      bool
	MetadataOnly  map[string]string
}

// FailureOptions supplies runtime context to PEP-aware failure handling.
type FailureOptions struct {
	AllowLocalFallback bool
	LocalApprovedModel string
	OutputGuardHealthy bool
	Err                error
}

// FailureDecision is the kernel's fail-closed or fallback decision when a plugin errors or times out.
type FailureDecision struct {
	Point             EnforcementPoint
	Action            Action
	FallbackToBuiltin bool
	ReasonCode        string
	TargetModel       string
}

// RequestMeta carries non-content metadata about an in-flight request.
type RequestMeta struct {
	RequestID         string
	TenantID          string
	ActorID           string
	TargetModel       string
	TargetResidency   Residency
	DataTier          DataTier
	Stream            bool
	RestoreAuthorized bool
}

// EvalRequest is passed to a PointEvaluator. Payload is opaque and MUST NOT be
// serialized into logs, metrics, or shadow diff events.
type EvalRequest struct {
	Meta          RequestMeta
	Point         EnforcementPoint
	PolicyVersion string
	Payload       any
	// Legacy carries the v1 verdict already produced by the request path when
	// the kernel is invoked via ObserveLegacy. It contains metadata only and
	// lets built-in default evaluators mirror the legacy decision.
	Legacy *Verdict
}
