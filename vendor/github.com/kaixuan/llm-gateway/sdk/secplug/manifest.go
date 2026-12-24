package secplug

import (
	"fmt"
	"strings"
)

const (
	MinTimeoutMS = 1
	MaxTimeoutMS = 120000
)

// SecurityManifest is the companion security declaration file (security.json)
// placed alongside plugin-manifest.json so manifest v3 strict decoding stays intact.
type SecurityManifest struct {
	SchemaVersion                   int                `json:"schema_version"`
	PluginID                        string             `json:"plugin_id"`
	CapabilityID                    string             `json:"capability_id"`
	OverridesBuiltin                bool               `json:"overrides_builtin"`
	SecurityClass                   bool               `json:"security_class"`
	Kind                            PluginKind         `json:"kind"`
	Points                          []EnforcementPoint `json:"points,omitempty"`
	DataAccess                      DataAccess         `json:"data_access"`
	TrustDomain                     TrustDomain        `json:"trust_domain"`
	NetworkEgress                   []string           `json:"network_egress,omitempty"`
	TimeoutMS                       int                `json:"timeout_ms"`
	FailurePolicy                   FailurePolicy      `json:"failure_policy,omitempty"`
	BankProfileFailurePolicy        FailurePolicy      `json:"bank_profile_failure_policy,omitempty"`
	DefaultProfileFallbackToBuiltin bool               `json:"default_profile_fallback_to_builtin"`
	SBOM                            string             `json:"sbom,omitempty"`
	Signature                       string             `json:"signature,omitempty"`
}

// ValidateDataBoundary enforces the shared data-visibility invariants:
//   - data_access and trust_domain must be known enum values;
//   - a plugin that declares network egress can never receive plaintext;
//   - plaintext requires an in_process or same_host trust domain.
//
// It is the single source for both SecurityManifest.Validate and the gateway
// security kernel's PluginRef access check.
func ValidateDataBoundary(dataAccess DataAccess, trustDomain TrustDomain, networkEgress []string) error {
	if !dataAccess.Valid() {
		return fmt.Errorf("%w: invalid data_access %q", ErrInvalidManifest, dataAccess)
	}
	if !trustDomain.Valid() {
		return fmt.Errorf("%w: invalid trust_domain %q", ErrInvalidManifest, trustDomain)
	}
	hasEgress := false
	for _, dest := range networkEgress {
		if strings.TrimSpace(dest) != "" {
			hasEgress = true
			break
		}
	}
	if hasEgress && dataAccess == DataAccessPlaintext {
		return ErrPlaintextWithEgress
	}
	if dataAccess == DataAccessPlaintext &&
		trustDomain != TrustDomainInProcess &&
		trustDomain != TrustDomainSameHost {
		return ErrPlaintextUntrusted
	}
	return nil
}

// Validate enforces structural and security-boundary invariants for the target profile.
func (m SecurityManifest) Validate(profile Profile) error {
	if !profile.Valid() {
		return fmt.Errorf("%w: unknown profile %q", ErrInvalidManifest, profile)
	}
	if m.SchemaVersion <= 0 {
		return fmt.Errorf("%w: schema_version must be positive", ErrInvalidManifest)
	}
	if strings.TrimSpace(m.PluginID) == "" {
		return fmt.Errorf("%w: plugin_id is required", ErrInvalidManifest)
	}
	if strings.TrimSpace(m.CapabilityID) == "" {
		return fmt.Errorf("%w: capability_id is required", ErrInvalidManifest)
	}
	if !m.Kind.Valid() {
		return fmt.Errorf("%w: invalid kind %q", ErrInvalidManifest, m.Kind)
	}
	if err := ValidateDataBoundary(m.DataAccess, m.TrustDomain, m.NetworkEgress); err != nil {
		return err
	}
	if m.TimeoutMS < MinTimeoutMS || m.TimeoutMS > MaxTimeoutMS {
		return fmt.Errorf("%w: timeout_ms %d out of range [%d,%d]", ErrInvalidManifest, m.TimeoutMS, MinTimeoutMS, MaxTimeoutMS)
	}
	for _, p := range m.Points {
		if !p.Valid() {
			return fmt.Errorf("%w: invalid enforcement point %q", ErrInvalidManifest, p)
		}
	}
	if m.Kind != KindAuditSink && m.Kind != KindKeyProvider && m.Kind != KindSessionService && len(m.Points) == 0 {
		return fmt.Errorf("%w: inline plugin kind %q must declare at least one enforcement point", ErrInvalidManifest, m.Kind)
	}

	// Validate failure policy enums when specified.
	if m.FailurePolicy != "" && !m.FailurePolicy.Valid() {
		return fmt.Errorf("%w: invalid failure_policy %q", ErrInvalidManifest, m.FailurePolicy)
	}
	if m.BankProfileFailurePolicy != "" && !m.BankProfileFailurePolicy.Valid() {
		return fmt.Errorf("%w: invalid bank_profile_failure_policy %q", ErrInvalidManifest, m.BankProfileFailurePolicy)
	}

	// Hard invariant 3: Bank Security Profile forbids fail_open on security_class plugins.
	if profile == ProfileBank && m.SecurityClass {
		if m.FailurePolicy == FailureOpen || m.BankProfileFailurePolicy == FailureOpen {
			return ErrBankFailOpen
		}
	}

	return nil
}
