package kernel

import (
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
)

// Mode controls dual-track kernel execution.
type Mode string

const (
	ModeOff    Mode = "off"
	ModeShadow Mode = "shadow"
	ModeActive Mode = "active"
)

// Valid reports whether m is a recognized dual-track mode.
func (m Mode) Valid() bool {
	switch m {
	case ModeOff, ModeShadow, ModeActive:
		return true
	default:
		return false
	}
}

// Config holds the dual-track security kernel switches.
// Zero value and DefaultConfig() both keep every switch OFF.
type Config struct {
	// Enabled is the global master switch (LLM_GATEWAY_SECURITY_KERNEL_ENABLED).
	// Default: false.
	Enabled bool

	// Mode selects off | shadow | active (LLM_GATEWAY_SECURITY_KERNEL_MODE).
	// Default: ModeOff.
	Mode Mode

	// Tenants is the tenant allowlist (LLM_GATEWAY_SECURITY_KERNEL_TENANTS).
	// Empty means no tenant is enabled; "*" explicitly enables all tenants.
	Tenants map[string]bool

	// EnabledPoints enables individual enforcement points P0-P7.
	// Empty means no enforcement point is enabled.
	EnabledPoints map[EnforcementPoint]bool

	// BankProfileEnabled enables Bank Security Profile globally
	// (LLM_GATEWAY_BANK_SECURITY_PROFILE). Default: false.
	// When true, tenants cannot relax it back to default.
	BankProfileEnabled bool

	// BankProfileTenants enables Bank Security Profile for specific tenants
	// even when global BankProfileEnabled is false.
	BankProfileTenants map[string]bool

	// AllowLocalFallback permits P2-P5 failures in Bank Profile to route to
	// LocalApprovedModel when P6 OutputGuard is healthy. Default: false.
	AllowLocalFallback bool

	// LocalApprovedModel is the same-trust-zone model ID used for ActionRouteLocal.
	LocalApprovedModel string

	// RouteLocalUsePlaintext controls whether locally rerouted requests keep
	// redacted text (false, default — least exposure) or restore plaintext.
	RouteLocalUsePlaintext bool

	// PolicyVersion labels the active policy snapshot pinned at P1.
	PolicyVersion string
}

// DefaultConfig returns a strictly disabled configuration (zero impact on v1).
func DefaultConfig() Config {
	return Config{
		Enabled:                false,
		Mode:                   ModeOff,
		Tenants:                map[string]bool{},
		EnabledPoints:          map[EnforcementPoint]bool{},
		BankProfileEnabled:     false,
		BankProfileTenants:     map[string]bool{},
		AllowLocalFallback:     false,
		LocalApprovedModel:     "",
		RouteLocalUsePlaintext: false,
		PolicyVersion:          "v1-default",
	}
}

// Clone returns a deep copy of Config safe for concurrent reads/writes.
func (c Config) Clone() Config {
	out := c
	out.Tenants = maps.Clone(c.Tenants)
	if out.Tenants == nil {
		out.Tenants = map[string]bool{}
	}
	out.EnabledPoints = maps.Clone(c.EnabledPoints)
	if out.EnabledPoints == nil {
		out.EnabledPoints = map[EnforcementPoint]bool{}
	}
	out.BankProfileTenants = maps.Clone(c.BankProfileTenants)
	if out.BankProfileTenants == nil {
		out.BankProfileTenants = map[string]bool{}
	}
	return out
}

// EffectiveMode resolves the active execution mode for a (tenant, point) pair.
// Evaluation order: global Enabled -> global Mode -> tenant allowlist -> point switch.
// Failing any layer returns ModeOff (legacy v1 passthrough).
func (c Config) EffectiveMode(tenantID string, point EnforcementPoint) Mode {
	if !c.Enabled || c.Mode == ModeOff || !c.Mode.Valid() {
		return ModeOff
	}
	if !c.tenantEnabled(tenantID) {
		return ModeOff
	}
	if !c.EnabledPoints[point] {
		return ModeOff
	}
	return c.Mode
}

func (c Config) tenantEnabled(tenantID string) bool {
	if len(c.Tenants) == 0 {
		return false
	}
	if c.Tenants["*"] {
		return true
	}
	return tenantID != "" && c.Tenants[tenantID]
}

// ProfileForTenant resolves the effective security profile for tenantID.
// A tenant can tighten from default to bank, but can never relax a global bank profile.
func (c Config) ProfileForTenant(tenantID string) Profile {
	if c.BankProfileEnabled {
		return ProfileBank
	}
	if tenantID != "" && c.BankProfileTenants[tenantID] {
		return ProfileBank
	}
	return ProfileDefault
}

// LoadConfigFromEnv loads Config from process environment variables.
// When no variables are set, it returns DefaultConfig() with nil error.
func LoadConfigFromEnv() (Config, error) {
	return LoadConfigFromLookup(os.LookupEnv)
}

// LoadConfigFromLookup parses Config using a custom env lookup function.
func LoadConfigFromLookup(lookup func(string) (string, bool)) (Config, error) {
	cfg := DefaultConfig()

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_ENABLED"); ok && strings.TrimSpace(raw) != "" {
		v, err := parseBoolStrict(raw)
		if err != nil {
			return cfg, fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_ENABLED: %w", err)
		}
		cfg.Enabled = v
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_MODE"); ok && strings.TrimSpace(raw) != "" {
		m := Mode(strings.ToLower(strings.TrimSpace(raw)))
		if !m.Valid() {
			return cfg, fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_MODE: invalid mode %q (want off|shadow|active)", raw)
		}
		cfg.Mode = m
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_TENANTS"); ok && strings.TrimSpace(raw) != "" {
		for _, item := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(item); t != "" {
				cfg.Tenants[t] = true
			}
		}
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_POINTS"); ok && strings.TrimSpace(raw) != "" {
		for _, item := range strings.Split(raw, ",") {
			tok := strings.TrimSpace(item)
			if tok == "" {
				continue
			}
			if tok == "*" {
				for _, p := range AllEnforcementPoints() {
					cfg.EnabledPoints[p] = true
				}
				continue
			}
			p, err := ParseEnforcementPoint(tok)
			if err != nil {
				return cfg, fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_POINTS: %w", err)
			}
			cfg.EnabledPoints[p] = true
		}
	}

	for _, p := range AllEnforcementPoints() {
		envKey := "LLM_GATEWAY_SECURITY_KERNEL_POINT_" + string(p)
		if raw, ok := lookup(envKey); ok && strings.TrimSpace(raw) != "" {
			v, err := parseBoolStrict(raw)
			if err != nil {
				return cfg, fmt.Errorf("%s: %w", envKey, err)
			}
			cfg.EnabledPoints[p] = v
		}
	}

	if raw, ok := lookup("LLM_GATEWAY_BANK_SECURITY_PROFILE"); ok && strings.TrimSpace(raw) != "" {
		v, err := parseBoolStrict(raw)
		if err != nil {
			return cfg, fmt.Errorf("LLM_GATEWAY_BANK_SECURITY_PROFILE: %w", err)
		}
		cfg.BankProfileEnabled = v
	}

	if raw, ok := lookup("LLM_GATEWAY_BANK_SECURITY_TENANTS"); ok && strings.TrimSpace(raw) != "" {
		for _, item := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(item); t != "" {
				cfg.BankProfileTenants[t] = true
			}
		}
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK"); ok && strings.TrimSpace(raw) != "" {
		v, err := parseBoolStrict(raw)
		if err != nil {
			return cfg, fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK: %w", err)
		}
		cfg.AllowLocalFallback = v
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_LOCAL_MODEL"); ok {
		cfg.LocalApprovedModel = strings.TrimSpace(raw)
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_POLICY_VERSION"); ok && strings.TrimSpace(raw) != "" {
		cfg.PolicyVersion = strings.TrimSpace(raw)
	}

	return cfg, nil
}

func parseBoolStrict(raw string) (bool, error) {
	return strconv.ParseBool(strings.TrimSpace(raw))
}
