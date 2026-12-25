package kernel

import (
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"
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

	// EvalTimeout bounds a single plugin evaluation (one enforcement point, one
	// request). Exceeding it is treated as a plugin failure:
	//   - shadow mode: records a kernel_timeout diff event and still returns the
	//     exact legacy result (the shadow track never changes the response);
	//   - active mode: routes the failure through PEP-aware HandleFailure, i.e.
	//     fail-closed for Bank Profile.
	// Without this bound a slow or hanging plugin would add its latency (or its
	// hang) to the live request path.
	// Default: 3s (DefaultEvalTimeout). Zero or negative disables the bound.
	EvalTimeout time.Duration

	// ConfigError records the configuration parse error, if any. It is surfaced
	// through Config() and the startup log so that a silently degraded
	// (off-mode) kernel is visible to operators instead of being a guess.
	ConfigError string
}

// DefaultEvalTimeout is the default upper bound of a single plugin evaluation.
const DefaultEvalTimeout = 3 * time.Second

// maxEvalTimeout caps the operator-provided evaluation bound.
const maxEvalTimeout = 60 * time.Second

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
		EvalTimeout:            DefaultEvalTimeout,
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

// Bank 安全档案的环境变量名（**唯一事实源**）。
//
// ★ 为什么把它们抽成常量并只留一个解析器：Bank 判定被三处消费——
// ① 内核 profile 解析（Config.ProfileForTenant）；
// ② plugin-runtime 的 manifest 强制验签门禁（缺公钥 ⇒ 拒载）；
// ③ 启动日志 / 可观测端点。
// 三处若各自解析这两个 key，任何一处漂移就会出现
// 「内核以为是 default、运行时却按 bank 拒载」这类**互相打架的语义**。
const (
	// BankProfileEnvKey 全局开启 Bank Security Profile。
	BankProfileEnvKey = "LLM_GATEWAY_BANK_SECURITY_PROFILE"
	// BankProfileTenantsEnvKey 按租户开启 Bank Security Profile。
	BankProfileTenantsEnvKey = "LLM_GATEWAY_BANK_SECURITY_TENANTS"
)

// LoadConfigFromEnv loads Config from process environment variables.
// When no variables are set, it returns DefaultConfig() with nil error.
func LoadConfigFromEnv() (Config, error) {
	return LoadConfigFromLookup(os.LookupEnv)
}

// BankProfileActive reports whether the Bank Security Profile is in force for
// at least one tenant: either globally (BankProfileEnvKey=true) or for one or
// more specific tenants (BankProfileTenantsEnvKey non-empty).
//
// 这是「本进程是否处于 Bank 部署口径」的**唯一判定入口**：plugin-runtime 的
// manifest 验签门禁必须用同一个函数，否则会出现两套漂移的 Bank 语义。
func (c Config) BankProfileActive() bool {
	return c.BankProfileEnabled || len(c.BankProfileTenants) > 0
}

// BankProfileActiveFromEnv reports whether the Bank Security Profile is in
// force for at least one tenant, using the same env keys and the same parser
// as LoadConfigFromLookup.
//
// An invalid value is an error: the caller must NOT silently treat a
// malformed Bank switch as "not a bank deployment" — that would turn a
// fail-closed gate into a fail-open one.
func BankProfileActiveFromEnv() (bool, error) {
	return BankProfileActiveFromLookup(os.LookupEnv)
}

// BankProfileActiveFromLookup is BankProfileActiveFromEnv with an injectable
// lookup (used by startup guards and tests). Same parser, same error contract:
// a malformed switch value is an error, never a silent "not Bank".
func BankProfileActiveFromLookup(lookup func(string) (string, bool)) (bool, error) {
	enabled, tenants, err := parseBankProfileEnv(lookup)
	if err != nil {
		return false, err
	}
	return enabled || len(tenants) > 0, nil
}

// BankProfileActiveForTenantFromEnv reports whether the Bank Security Profile
// is in force for tenantID, using the same env keys and parser as
// Config.ProfileForTenant (global switch on ⇒ every tenant is Bank; per-tenant
// switch on for tenantID ⇒ that tenant is Bank).
//
// ★ 消费面（T-04，2026-12-25）：管理面「正文查看分权」需按租户判 Bank，不能
//
//	只看全局开关 —— 按租户开启时（LLM_GATEWAY_BANK_SECURITY_TENANTS=bank-a）
//	只有 bank-a 进入正文禁止口径，其余租户保持 default 画像零行为变更。
//
// 解析失败返回 error：调用方必须 fail-closed（按 Bank 处理），不得把格式
// 错误的开关静默读成「非 Bank」——那会把 fail-closed 闸门变成 fail-open。
func BankProfileActiveForTenantFromEnv(tenantID string) (bool, error) {
	return bankProfileActiveForTenantLookup(os.LookupEnv, tenantID)
}

func bankProfileActiveForTenantLookup(lookup func(string) (string, bool), tenantID string) (bool, error) {
	enabled, tenants, err := parseBankProfileEnv(lookup)
	if err != nil {
		return false, err
	}
	if enabled {
		return true, nil
	}
	return tenantID != "" && tenants[tenantID], nil
}

// parseBankProfileEnv parses the two Bank switches. It is the only parser for
// these keys; every consumer (kernel config, runtime signature gate, startup
// log) goes through it so the semantics cannot drift apart.
func parseBankProfileEnv(lookup func(string) (string, bool)) (bool, map[string]bool, error) {
	enabled := false
	tenants := map[string]bool{}

	if raw, ok := lookup(BankProfileEnvKey); ok && strings.TrimSpace(raw) != "" {
		v, err := parseBoolStrict(raw)
		if err != nil {
			return false, nil, fmt.Errorf("%s: %w", BankProfileEnvKey, err)
		}
		enabled = v
	}

	if raw, ok := lookup(BankProfileTenantsEnvKey); ok && strings.TrimSpace(raw) != "" {
		for _, item := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(item); t != "" {
				tenants[t] = true
			}
		}
	}

	return enabled, tenants, nil
}

// LoadConfigFromLookup parses Config using a custom env lookup function.
func LoadConfigFromLookup(lookup func(string) (string, bool)) (Config, error) {
	cfg := DefaultConfig()

	// fail records the parse error on the config so that a degraded (off-mode)
	// kernel stays visible to operators instead of failing silently.
	fail := func(err error) (Config, error) {
		cfg.ConfigError = err.Error()
		return cfg, err
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_ENABLED"); ok && strings.TrimSpace(raw) != "" {
		v, err := parseBoolStrict(raw)
		if err != nil {
			return fail(fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_ENABLED: %w", err))
		}
		cfg.Enabled = v
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_MODE"); ok && strings.TrimSpace(raw) != "" {
		m := Mode(strings.ToLower(strings.TrimSpace(raw)))
		if !m.Valid() {
			return fail(fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_MODE: invalid mode %q (want off|shadow|active)", raw))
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
				return fail(fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_POINTS: %w", err))
			}
			cfg.EnabledPoints[p] = true
		}
	}

	for _, p := range AllEnforcementPoints() {
		envKey := "LLM_GATEWAY_SECURITY_KERNEL_POINT_" + string(p)
		if raw, ok := lookup(envKey); ok && strings.TrimSpace(raw) != "" {
			v, err := parseBoolStrict(raw)
			if err != nil {
				return fail(fmt.Errorf("%s: %w", envKey, err))
			}
			cfg.EnabledPoints[p] = v
		}
	}

	// Bank 开关走唯一解析器（与 BankProfileActiveFromEnv 同源）。
	bankEnabled, bankTenants, err := parseBankProfileEnv(lookup)
	if err != nil {
		return fail(err)
	}
	cfg.BankProfileEnabled = bankEnabled
	cfg.BankProfileTenants = bankTenants

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK"); ok && strings.TrimSpace(raw) != "" {
		v, err := parseBoolStrict(raw)
		if err != nil {
			return fail(fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK: %w", err))
		}
		cfg.AllowLocalFallback = v
	}

	if raw, ok := lookup("LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS"); ok && strings.TrimSpace(raw) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n <= 0 {
			return fail(fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS: invalid value %q (want a positive integer of milliseconds)", raw))
		}
		d := time.Duration(n) * time.Millisecond
		if d > maxEvalTimeout {
			return fail(fmt.Errorf("LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS: %d ms exceeds the %d ms cap", n, maxEvalTimeout.Milliseconds()))
		}
		cfg.EvalTimeout = d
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
