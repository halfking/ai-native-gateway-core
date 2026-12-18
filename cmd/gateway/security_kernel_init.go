package main

import (
	"log/slog"
	"sort"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// securityKernel is the process-wide dual-track security kernel instance.
//
// It is initialized once at startup and RETAINED here on purpose: dropping the
// value (as an earlier revision did) made the kernel unreachable, so no
// request path could ever evaluate against it and the switch silently did
// nothing. Keeping the instance reachable is what makes the wiring phase
// (Phase 2.3) possible without re-parsing the environment.
var securityKernel *seckernel.Kernel

// SecurityKernel returns the process-wide security kernel instance.
// It is nil until initSecurityKernel has run at startup.
func SecurityKernel() *seckernel.Kernel {
	return securityKernel
}

// initSecurityKernel initializes the dual-track security kernel from env.
// By default (LLM_GATEWAY_SECURITY_KERNEL_ENABLED unset/false), it returns an
// off-mode kernel and performs zero modifications to existing v1 handlers.
func initSecurityKernel() *seckernel.Kernel {
	cfg, err := seckernel.LoadConfigFromEnv()
	if err != nil {
		// A configuration error degrades the kernel to off-mode. That is a
		// fail-open outcome, so it is logged at ERROR level (not WARN) and the
		// error is carried inside the config so operators can observe it
		// instead of guessing why the kernel had no effect.
		fallback := seckernel.DefaultConfig()
		fallback.ConfigError = err.Error()
		slog.Error("security_kernel: invalid env config, kernel disabled (off-mode fallback)",
			"error", err,
			"hint", "fix the env value; while the kernel is off the security decisions stay on the v1 path")
		return seckernel.New(fallback)
	}
	if !cfg.Enabled || cfg.Mode == seckernel.ModeOff {
		return seckernel.New(seckernel.DefaultConfig())
	}

	k := seckernel.New(cfg, seckernel.WithDiffObserver(func(ev seckernel.ShadowDiffEvent) {
		// Metadata-only structured log: never logs prompt, output, or PII.
		slog.Info("security_kernel: shadow_diff",
			"request_id", ev.RequestID,
			"tenant_id", ev.TenantID,
			"point", string(ev.Point),
			"policy_version", ev.PolicyVersion,
			"legacy_action", string(ev.LegacyAction),
			"kernel_action", string(ev.KernelAction),
			"legacy_modified", ev.LegacyModified,
			"kernel_modified", ev.KernelModified,
			"rule_ids", ev.RuleIDs,
			"legacy_latency_ms", ev.LegacyLatencyMs,
			"kernel_latency_ms", ev.KernelLatencyMs,
			"kernel_err_code", ev.KernelErrCode)
	}))

	points := make([]string, 0, len(cfg.EnabledPoints))
	for p, on := range cfg.EnabledPoints {
		if on {
			points = append(points, string(p))
		}
	}
	sort.Strings(points)

	slog.Info("security_kernel: initialized",
		"mode", string(cfg.Mode),
		"bank_profile", cfg.BankProfileEnabled,
		"tenant_allowlist_size", len(cfg.Tenants),
		"enabled_points", points,
		"policy_version", cfg.PolicyVersion,
		"eval_timeout_ms", cfg.EvalTimeout.Milliseconds())

	// The kernel is initialized, but no v1 request path calls Execute yet
	// (Phase 2.3 wiring is pending). Say so out loud: an operator who flips
	// the switch must not believe that requests are being judged.
	slog.Warn("security_kernel: enabled but not wired to any request path",
		"mode", string(cfg.Mode),
		"hint", "no v1 handler evaluates the kernel yet, so evaluations stay 0 and the switch changes no request behaviour")
	return k
}
