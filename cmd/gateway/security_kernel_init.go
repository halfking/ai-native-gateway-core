package main

import (
	"context"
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

// securityKernelBuiltinPlugins lists the built-in default plugins registered at
// startup for the v1-wired enforcement points. They wrap the legacy v1 checks:
// through ObserveLegacy the evaluator mirrors the legacy verdict already
// produced by that path, so default active mode matches v1 behavior instead of
// returning bank_no_plugin_registered_fail_closed at every point.
func securityKernelBuiltinPlugins() []struct {
	Point seckernel.EnforcementPoint
	Ref   seckernel.PluginRef
} {
	return []struct {
		Point seckernel.EnforcementPoint
		Ref   seckernel.PluginRef
	}{
		{
			Point: seckernel.P3InputSanitize,
			Ref: seckernel.PluginRef{
				PluginID: "builtin.sanitize.smart-sani-guard", CapabilityID: "sec.redactor.default", Version: "v1",
				SecurityClass: true, DataAccess: seckernel.DataAccessPlaintext, TrustDomain: seckernel.TrustDomainInProcess,
				Healthy: true, SignatureVerified: true, Priority: 100,
			},
		},
		{
			Point: seckernel.P4PolicyDecide,
			Ref: seckernel.PluginRef{
				PluginID: "builtin.policy.mcp-allowlist", CapabilityID: "sec.policy.decider", Version: "v1",
				SecurityClass: true, DataAccess: seckernel.DataAccessMetadata, TrustDomain: seckernel.TrustDomainInProcess,
				Healthy: true, SignatureVerified: true, Priority: 100,
			},
		},
		{
			Point: seckernel.P5EgressGate,
			Ref: seckernel.PluginRef{
				PluginID: "builtin.tool.egress-guard", CapabilityID: "sec.tool_guard.egress", Version: "v1",
				SecurityClass: true, DataAccess: seckernel.DataAccessMetadata, TrustDomain: seckernel.TrustDomainInProcess,
				Healthy: true, SignatureVerified: true, Priority: 100,
			},
		},
		{
			Point: seckernel.P6OutputGuard,
			Ref: seckernel.PluginRef{
				PluginID: "builtin.output.compliance", CapabilityID: "sec.output_guard.compliance", Version: "v1",
				SecurityClass: true, DataAccess: seckernel.DataAccessPlaintext, TrustDomain: seckernel.TrustDomainInProcess,
				Healthy: true, SignatureVerified: true, Priority: 100,
			},
		},
	}
}

// legacyCompatBuiltin mirrors the legacy verdict observed at a point (or
// allows when called through an adapter that has not produced a legacy verdict
// yet); the v1 handler still runs its own checks afterwards. Under the bank
// profile a missing legacy verdict fails closed instead of silently allowing.
func legacyCompatBuiltin(point seckernel.EnforcementPoint) seckernel.Evaluator {
	return func(_ context.Context, snap *seckernel.RequestSnapshot, req seckernel.EvalRequest) (seckernel.Verdict, error) {
		if req.Legacy != nil {
			v := *req.Legacy
			if v.Point == "" {
				v.Point = req.Point
			}
			if v.PolicyVersion == "" && req.PolicyVersion != "" {
				v.PolicyVersion = req.PolicyVersion
			}
			return v, nil
		}
		if snap != nil && snap.Profile == seckernel.ProfileBank {
			return seckernel.Verdict{
				Point:  req.Point,
				Action: seckernel.ActionBlock,
				Reason: "builtin_v1_compat_legacy_missing",
			}, nil
		}
		return seckernel.Verdict{
			Point:  req.Point,
			Action: seckernel.ActionAllow,
			Reason: "builtin_v1_compat_allow",
		}, nil
	}
}

// registerSecurityKernelBuiltins registers the built-in default plugins and
// returns the registered plugin IDs. Registration errors are logged (and the
// point stays unregistered, which is fail-closed under bank active).
func registerSecurityKernelBuiltins(k *seckernel.Kernel) []string {
	if k == nil {
		return nil
	}
	ids := make([]string, 0, 4)
	for _, b := range securityKernelBuiltinPlugins() {
		if err := k.RegisterBuiltin(b.Point, b.Ref, legacyCompatBuiltin(b.Point)); err != nil {
			slog.Error("security_kernel: builtin plugin registration failed",
				"point", string(b.Point), "plugin_id", b.Ref.PluginID, "error", err)
			continue
		}
		ids = append(ids, b.Ref.PluginID)
	}
	sort.Strings(ids)
	return ids
}

// logSecurityKernelConfig emits the effective kernel configuration on every
// startup path (off, invalid-config fallback, shadow/active) so operators can
// see the real enabled/mode/bank_profile/tenants/points values in the logs.
func logSecurityKernelConfig(cfg seckernel.Config, builtinIDs []string) {
	points := make([]string, 0, len(cfg.EnabledPoints))
	for p, on := range cfg.EnabledPoints {
		if on {
			points = append(points, string(p))
		}
	}
	sort.Strings(points)

	tenants := make([]string, 0, len(cfg.Tenants))
	for tenant, on := range cfg.Tenants {
		if on {
			tenants = append(tenants, tenant)
		}
	}
	sort.Strings(tenants)

	banks := make([]string, 0, len(cfg.BankProfileTenants))
	for tenant, on := range cfg.BankProfileTenants {
		if on {
			banks = append(banks, tenant)
		}
	}
	sort.Strings(banks)

	attrs := []any{
		"enabled", cfg.Enabled,
		"mode", string(cfg.Mode),
		"bank_profile", cfg.BankProfileEnabled,
		"bank_tenants", banks,
		"tenants", tenants,
		"tenant_allowlist_size", len(cfg.Tenants),
		"enabled_points", points,
		"allow_local_fallback", cfg.AllowLocalFallback,
		"local_model_configured", cfg.LocalApprovedModel != "",
		"policy_version", cfg.PolicyVersion,
		"eval_timeout_ms", cfg.EvalTimeout.Milliseconds(),
		"builtin_plugins", builtinIDs,
	}
	if cfg.ConfigError != "" {
		attrs = append(attrs, "config_error", cfg.ConfigError)
	}
	slog.Info("security_kernel: initialized", attrs...)
}

// wiredSecurityKernelPoints 是**真正接了请求路径**的执行点。
//
// ★ P0/P1/P2/P7 尚未接线：请求路径不会在这些点上发起内核评估。
//
//	若把它们留在 EnabledPoints 里，一旦运维写了 POINTS=*（或逐点打开），
//	这些点会在评估期「找不到插件」⇒ Bank 画像下直接落
//	bank_no_plugin_registered_fail_closed ⇒ 请求被凭空拒掉，而现场根本
//	看不到「这个点根本没接线」这一事实。
//
// ⇒ 处置：**显式关掉 + 启动告警**（而不是注册一个空插件把事实糊过去）。
var wiredSecurityKernelPoints = []seckernel.EnforcementPoint{
	seckernel.P3InputSanitize,
	seckernel.P4PolicyDecide,
	seckernel.P5EgressGate,
	seckernel.P6OutputGuard,
}

// disableUnwiredSecurityKernelPoints 把「已开启但没有接线」的执行点从配置里
// 显式移除，并返回被移除的点（供启动告警与可观测端点使用）。
//
// ★ 为什么是「移除」而不是「保留但让内核容忍」：内核的 EffectiveMode 只认
//
//	EnabledPoints ⇒ 移除即等价于该点回到 v1 旧路径（零行为变更），
//	而保留会让 Bank 画像下的请求被一个**根本不存在的检查**拒掉。
func disableUnwiredSecurityKernelPoints(cfg *seckernel.Config) []seckernel.EnforcementPoint {
	if cfg == nil {
		return nil
	}
	wired := make(map[seckernel.EnforcementPoint]bool, len(wiredSecurityKernelPoints))
	for _, p := range wiredSecurityKernelPoints {
		wired[p] = true
	}
	disabled := make([]seckernel.EnforcementPoint, 0, 4)
	for _, p := range seckernel.AllEnforcementPoints() {
		if !cfg.EnabledPoints[p] {
			continue
		}
		if wired[p] {
			continue
		}
		disabled = append(disabled, p)
	}
	for _, p := range disabled {
		delete(cfg.EnabledPoints, p)
	}
	return disabled
}

// warnUnwiredSecurityKernelPoints 对被显式关掉的执行点发出启动告警。
//
// ★ 告警里必须写清楚「这个点没有接线」，否则运维只会看到 POINTS=* 没有生效，
//
//	却不知道为什么——「沉默地不生效」和「明确地关掉并告警」是两回事。
func warnUnwiredSecurityKernelPoints(disabled []seckernel.EnforcementPoint) {
	if len(disabled) == 0 {
		return
	}
	names := make([]string, 0, len(disabled))
	for _, p := range disabled {
		names = append(names, string(p))
	}
	sort.Strings(names)
	slog.Warn("security_kernel: enforcement points disabled because they are not wired to any request path",
		"points", names,
		"wired_points", wiredSecurityKernelPointNames(),
		"hint", "these points have no v1 request-path hook yet; enabling them would fail closed under bank profile without any check actually running")
}

func wiredSecurityKernelPointNames() []string {
	names := make([]string, 0, len(wiredSecurityKernelPoints))
	for _, p := range wiredSecurityKernelPoints {
		names = append(names, string(p))
	}
	sort.Strings(names)
	return names
}

// initSecurityKernel initializes the dual-track security kernel from env.
// By default (LLM_GATEWAY_SECURITY_KERNEL_ENABLED unset/false), it returns an
// off-mode kernel and performs zero modifications to existing v1 handlers.
//
// Any config parse error is logged at ERROR and carried in Config().ConfigError
// (off-mode fallback). main.go calls initSecurityKernelWithConfigError so the
// Bank profile can turn that fallback into a startup refusal (Q4-b ⑫).
func initSecurityKernel() *seckernel.Kernel {
	k, _ := initSecurityKernelWithConfigError()
	return k
}

// initSecurityKernelWithConfigError is initSecurityKernel with the config
// parse error surfaced to the caller (nil when the env parsed cleanly).
//
// Q4-b ⑫（L502／第 371 轮）：Bank 画像下配置解析失败必须由调用方拒启——
// 此处仍保持既有 off-mode 回落与 ERROR 日志（default 画像零行为变更）。
func initSecurityKernelWithConfigError() (*seckernel.Kernel, error) {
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
		k := seckernel.New(fallback)
		logSecurityKernelConfig(fallback, registerSecurityKernelBuiltins(k))
		return k, err
	}
	// 未接线的执行点显式关闭（见 disableUnwiredSecurityKernelPoints 的说明）。
	disabled := disableUnwiredSecurityKernelPoints(&cfg)
	warnUnwiredSecurityKernelPoints(disabled)
	if !cfg.Enabled || cfg.Mode == seckernel.ModeOff {
		k := seckernel.New(cfg)
		logSecurityKernelConfig(cfg, registerSecurityKernelBuiltins(k))
		return k, nil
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

	builtinIDs := registerSecurityKernelBuiltins(k)
	logSecurityKernelConfig(cfg, builtinIDs)
	return k, nil
}
