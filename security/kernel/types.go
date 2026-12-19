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
package kernel

import (
	"fmt"
	"strings"
)

// EnforcementPoint identifies an unbypassable kernel Policy Enforcement Point (P0-P7).
type EnforcementPoint string

const (
	P0Auth          EnforcementPoint = "P0"
	P1Profile       EnforcementPoint = "P1"
	P2Classify      EnforcementPoint = "P2"
	P3InputSanitize EnforcementPoint = "P3"
	P4PolicyDecide  EnforcementPoint = "P4"
	P5EgressGate    EnforcementPoint = "P5"
	P6OutputGuard   EnforcementPoint = "P6"
	P7Restore       EnforcementPoint = "P7"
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

// Valid reports whether p is a known enforcement point.
func (p EnforcementPoint) Valid() bool {
	switch p {
	case P0Auth, P1Profile, P2Classify, P3InputSanitize,
		P4PolicyDecide, P5EgressGate, P6OutputGuard, P7Restore:
		return true
	default:
		return false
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
type Profile string

const (
	ProfileDefault Profile = "default"
	ProfileBank    Profile = "bank"
)

// Action is the normalized verdict action produced by a security evaluation.
type Action string

const (
	ActionAllow      Action = "allow"
	ActionModify     Action = "modify"
	ActionBlock      Action = "block"
	ActionRouteLocal Action = "route_local"
	ActionObserve    Action = "observe"
)

// DataAccess declares the highest level of content visibility a plugin requires.
type DataAccess string

const (
	DataAccessNone         DataAccess = "none"
	DataAccessMetadataOnly DataAccess = "metadata_only"
	DataAccessRedactedText DataAccess = "redacted_text"
	DataAccessOriginalText DataAccess = "original_text"
)

// TrustDomain declares the execution trust boundary of a plugin.
type TrustDomain string

const (
	TrustDomainInProcess       TrustDomain = "in_process"
	TrustDomainSameTrustZone   TrustDomain = "same_trust_zone"
	TrustDomainExternalSidecar TrustDomain = "external_sidecar"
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
type PluginRef struct {
	PluginID              string
	CapabilityID          string
	Version               string
	SecurityClass         bool
	Builtin               bool
	DataAccess            DataAccess
	TrustDomain           TrustDomain
	RequiresNetworkEgress bool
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
}
