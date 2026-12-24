package secplug

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// EnforcementPoint identifies an unbypassable Policy Enforcement Point (PEP)
// inside the llm-gateway-go security kernel.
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

func (p EnforcementPoint) Valid() bool {
	switch p {
	case P0Auth, P1Profile, P2Classify, P3InputSanitize,
		P4PolicyDecide, P5EgressGate, P6OutputGuard, P7Restore:
		return true
	default:
		return false
	}
}

// PluginKind classifies a security plugin's role in the pipeline.
type PluginKind string

const (
	KindClassifier     PluginKind = "classifier"
	KindRedactor       PluginKind = "redactor"
	KindInputGuard     PluginKind = "input_guard"
	KindPolicyDecider  PluginKind = "policy_decider"
	KindEgressCatalog  PluginKind = "egress_catalog"
	KindToolGuard      PluginKind = "tool_guard"
	KindOutputGuard    PluginKind = "output_guard"
	KindRestorer       PluginKind = "restorer"
	KindAuditSink      PluginKind = "audit_sink"
	KindKeyProvider    PluginKind = "key_provider"
	KindSessionService PluginKind = "session_service"
)

func (k PluginKind) Valid() bool {
	switch k {
	case KindClassifier, KindRedactor, KindInputGuard, KindPolicyDecider,
		KindEgressCatalog, KindToolGuard, KindOutputGuard, KindRestorer,
		KindAuditSink, KindKeyProvider, KindSessionService:
		return true
	default:
		return false
	}
}

// DataAccess declares the maximum data visibility granted to a plugin.
type DataAccess string

const (
	DataAccessNone      DataAccess = "none"
	DataAccessMetadata  DataAccess = "metadata"
	DataAccessRedacted  DataAccess = "redacted"
	DataAccessPlaintext DataAccess = "plaintext"
)

func (d DataAccess) Valid() bool {
	switch d {
	case DataAccessNone, DataAccessMetadata, DataAccessRedacted, DataAccessPlaintext:
		return true
	default:
		return false
	}
}

// TrustDomain declares where the plugin executes relative to the gateway process.
type TrustDomain string

const (
	TrustDomainInProcess   TrustDomain = "in_process"
	TrustDomainSameHost    TrustDomain = "same_host"
	TrustDomainInternalNet TrustDomain = "internal_net"
	TrustDomainExternal    TrustDomain = "external"
)

func (t TrustDomain) Valid() bool {
	switch t {
	case TrustDomainInProcess, TrustDomainSameHost, TrustDomainInternalNet, TrustDomainExternal:
		return true
	default:
		return false
	}
}

// Action is the enforcement action returned in a structured Verdict.
type Action string

const (
	ActionAllow      Action = "allow"
	ActionRedact     Action = "redact"
	ActionBlock      Action = "block"
	ActionRouteLocal Action = "route_local"
	ActionAlertOnly  Action = "alert_only"
)

func (a Action) Valid() bool {
	switch a {
	case ActionAllow, ActionRedact, ActionBlock, ActionRouteLocal, ActionAlertOnly:
		return true
	default:
		return false
	}
}

// FailurePolicy specifies how the kernel handles plugin timeout or error.
type FailurePolicy string

const (
	FailureClosed          FailurePolicy = "fail_closed"
	FailureOpen            FailurePolicy = "fail_open"
	FailureFallbackBuiltin FailurePolicy = "fallback_builtin"
)

func (f FailurePolicy) Valid() bool {
	switch f {
	case FailureClosed, FailureOpen, FailureFallbackBuiltin:
		return true
	default:
		return false
	}
}

// Profile selects the active gateway security profile.
type Profile string

const (
	ProfileDefault Profile = "default"
	ProfileBank    Profile = "bank"
)

func (p Profile) Valid() bool {
	return p == ProfileDefault || p == ProfileBank
}

// Meta carries request metadata only — never raw prompt or completion bodies.
type Meta struct {
	TenantID  string
	UserID    string
	AgentID   string
	KeyID     string
	RequestID string
	SessionID string
	Protocol  string
	Model     string
	Origin    string
	Profile   Profile
}

// Verdict is the structured decision returned by security plugins.
// Reason must describe the matched rule only and never embed raw business text.
type Verdict struct {
	Action       Action            `json:"action"`
	RuleIDs      []string          `json:"rule_ids,omitempty"`
	Severity     int               `json:"severity"`
	Reason       string            `json:"reason,omitempty"`
	CapabilityID string            `json:"capability_id,omitempty"`
	PluginID     string            `json:"plugin_id,omitempty"`
	LatencyMS    int64             `json:"latency_ms,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

func (v Verdict) Validate() error {
	if !v.Action.Valid() {
		return fmt.Errorf("invalid verdict action: %q", v.Action)
	}
	if v.Severity < 0 || v.Severity > 3 {
		return fmt.Errorf("verdict severity out of range [0,3]: %d", v.Severity)
	}
	return nil
}

// AuditEvent is emitted to AuditSink plugins; it intentionally omits any body field.
type AuditEvent struct {
	EventID       string            `json:"event_id"`
	Timestamp     time.Time         `json:"timestamp"`
	TenantID      string            `json:"tenant_id"`
	RequestID     string            `json:"request_id"`
	SessionID     string            `json:"session_id,omitempty"`
	Point         EnforcementPoint  `json:"point"`
	CapabilityID  string            `json:"capability_id"`
	PluginID      string            `json:"plugin_id"`
	Action        Action            `json:"action"`
	RuleIDs       []string          `json:"rule_ids,omitempty"`
	PolicyVersion string            `json:"policy_version,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// TextView wraps a bounded text payload passed to plugins authorized to see it.
type TextView struct {
	Data     []byte
	Redacted bool
}

// Plugin is the base lifecycle interface implemented by built-in and external adapters.
type Plugin interface {
	ID() string
	Kind() PluginKind
	CapabilityID() string
	Init(ctx context.Context, cfg json.RawMessage) error
	Close(ctx context.Context) error
}

// Classifier assigns a data sensitivity level and labels.
type Classifier interface {
	Plugin
	Classify(ctx context.Context, m Meta, t TextView) (level string, labels []string, err error)
}

// Redactor performs masking or reversible pseudonymization.
type Redactor interface {
	Plugin
	Redact(ctx context.Context, m Meta, t TextView) (out []byte, mapRef string, reversible bool, err error)
}

// InputGuard inspects inbound prompts (e.g. prompt injection).
type InputGuard interface {
	Plugin
	Inspect(ctx context.Context, m Meta, t TextView) (Verdict, error)
}

// OutputGuard inspects model output chunks or final payloads.
type OutputGuard interface {
	Plugin
	InspectOutput(ctx context.Context, m Meta, t TextView) (Verdict, error)
}

// ToolGuard inspects tool invocations for data exfiltration or policy violations.
type ToolGuard interface {
	Plugin
	InspectTool(ctx context.Context, m Meta, toolName string, argKeys []string) (Verdict, error)
}

// EgressCatalog resolves whether an outbound destination/model is allowed for a data tier.
type EgressCatalog interface {
	Plugin
	EgressAllowed(ctx context.Context, m Meta, destination, tier string) (Verdict, error)
}

// Restorer reverses placeholder redaction for authorized in-process consumers.
type Restorer interface {
	Plugin
	Restore(ctx context.Context, m Meta, t TextView) ([]byte, error)
}

// PolicyDecider evaluates metadata-only policy decisions (e.g. built-in or OPA).
type PolicyDecider interface {
	Plugin
	Decide(ctx context.Context, m Meta, level string, labels []string) (Verdict, error)
}

// AuditSink exports metadata-only audit events (e.g. PG or SIEM).
type AuditSink interface {
	Plugin
	Emit(ctx context.Context, ev AuditEvent) error
}

// KeyProvider abstracts credential encryption/decryption (env keyring or KMS/HSM).
type KeyProvider interface {
	Plugin
	Encrypt(ctx context.Context, kid string, plaintext, aad []byte) ([]byte, error)
	Decrypt(ctx context.Context, kid string, ciphertext, aad []byte) ([]byte, error)
	CurrentKID(ctx context.Context) (string, error)
}

var (
	ErrInvalidManifest     = errors.New("invalid security manifest")
	ErrPlaintextWithEgress = errors.New("plaintext data_access is forbidden when network_egress is declared")
	ErrPlaintextUntrusted  = errors.New("plaintext data_access requires in_process or same_host trust_domain")
	ErrBankFailOpen        = errors.New("fail_open is forbidden for security_class plugins under bank profile")
	ErrUnverifiedSignature = errors.New("external plugin signature verification required under bank profile")
	ErrCapabilityNotFound  = errors.New("no eligible plugin registered for capability")
)
