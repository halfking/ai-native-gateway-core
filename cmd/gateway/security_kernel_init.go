package main

import (
	"log/slog"
	"sort"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// initSecurityKernel initializes the dual-track security kernel from env.
// By default (LLM_GATEWAY_SECURITY_KERNEL_ENABLED unset/false), it returns an
// off-mode kernel and performs zero modifications to existing v1 handlers.
func initSecurityKernel() *seckernel.Kernel {
	cfg, err := seckernel.LoadConfigFromEnv()
	if err != nil {
		slog.Warn("security_kernel: invalid env config, falling back to default off",
			"error", err)
		return seckernel.New(seckernel.DefaultConfig())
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
		"policy_version", cfg.PolicyVersion)
	return k
}
