package main

import (
	"context"
	"strings"
	"testing"
	"time"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

func TestInitSecurityKernelDefaultOff(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")

	k := initSecurityKernel()
	if k == nil {
		t.Fatalf("expected non-nil kernel")
	}
	cfg := k.Config()
	if cfg.Enabled || cfg.Mode != seckernel.ModeOff || cfg.BankProfileEnabled {
		t.Fatalf("expected default off config, got %+v", cfg)
	}
}

func TestInitSecurityKernelShadowEnv(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "shadow")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_TENANTS", "tenant-staging")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_POINTS", "P3,P6")

	k := initSecurityKernel()
	cfg := k.Config()
	if !cfg.Enabled || cfg.Mode != seckernel.ModeShadow {
		t.Fatalf("expected shadow mode, got %+v", cfg)
	}
	if cfg.EffectiveMode("tenant-staging", seckernel.P3InputSanitize) != seckernel.ModeShadow {
		t.Fatalf("expected shadow for tenant-staging/P3")
	}
	if cfg.EffectiveMode("tenant-prod", seckernel.P3InputSanitize) != seckernel.ModeOff {
		t.Fatalf("expected off for tenant-prod/P3")
	}
}

// TestInitSecurityKernelInvalidConfigCarriesError —— 配置非法时内核降级为 off，
// 但错误必须留在配置里可观测（不能只打一条日志就消失）。
func TestInitSecurityKernelInvalidConfigCarriesError(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "not-a-mode")

	k := initSecurityKernel()
	if k == nil {
		t.Fatalf("expected non-nil kernel")
	}
	cfg := k.Config()
	if cfg.Enabled || cfg.Mode != seckernel.ModeOff {
		t.Fatalf("expected degraded off-mode config, got %+v", cfg)
	}
	if cfg.ConfigError == "" {
		t.Fatalf("expected the parse error to be carried in the config, got %+v", cfg)
	}
}

// TestInitSecurityKernelEvalTimeoutFromEnv —— 单次插件求值的上界必须可由环境覆盖。
func TestInitSecurityKernelEvalTimeoutFromEnv(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "shadow")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS", "1500")

	k := initSecurityKernel()
	cfg := k.Config()
	if cfg.EvalTimeout != 1500*time.Millisecond {
		t.Fatalf("expected EvalTimeout=1.5s, got %v", cfg.EvalTimeout)
	}

	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS", "0")
	k2 := initSecurityKernel()
	if k2.Config().ConfigError == "" {
		t.Fatalf("expected a config error for a non-positive timeout, got %+v", k2.Config())
	}
}

func TestInitSecurityKernelRegistersBuiltinDefaults(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "shadow")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_TENANTS", "*")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_POINTS", "P3,P4,P5,P6")

	k := initSecurityKernel()
	ids := map[string]bool{}
	for _, ref := range k.RegisteredPlugins() {
		ids[ref.PluginID] = true
	}
	for _, want := range []string{
		"builtin.sanitize.smart-sani-guard",
		"builtin.policy.mcp-allowlist",
		"builtin.tool.egress-guard",
		"builtin.output.compliance",
	} {
		if !ids[want] {
			t.Fatalf("builtin plugin %q not registered; got %v", want, ids)
		}
	}

	// Disabled kernel still registers builtins so a later config flip cannot
	// fall into bank_no_plugin_registered_fail_closed.
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "")
	off := initSecurityKernel()
	if got := len(off.RegisteredPlugins()); got < 4 {
		t.Fatalf("off kernel builtins = %d, want >= 4", got)
	}
}

func TestBankActiveBuiltinMirrorsLegacyInsteadOfBlanketBlock(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "active")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_TENANTS", "*")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_POINTS", "P3")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")

	k := initSecurityKernel()
	meta := seckernel.RequestMeta{RequestID: "req-bank-1", TenantID: "bank-t"}
	snap := k.PinRequest(meta)
	if snap.Profile != seckernel.ProfileBank {
		t.Fatalf("expected bank profile, got %s", snap.Profile)
	}
	mode, v := k.ObserveLegacy(context.Background(), snap, meta, seckernel.P3InputSanitize,
		seckernel.Verdict{Point: seckernel.P3InputSanitize, Action: seckernel.ActionAllow}, 0)
	if mode != seckernel.ModeActive || v.Action != seckernel.ActionAllow {
		t.Fatalf("bank active builtin should mirror legacy allow, got mode=%s verdict=%+v", mode, v)
	}
	if v.Reason == "bank_no_plugin_registered_fail_closed" {
		t.Fatalf("bank active should not fall into no_plugin_registered block")
	}
	_, v = k.ObserveLegacy(context.Background(), snap, meta, seckernel.P3InputSanitize,
		seckernel.Verdict{Point: seckernel.P3InputSanitize, Action: seckernel.ActionBlock}, 0)
	if v.Action != seckernel.ActionBlock {
		t.Fatalf("bank active builtin should mirror legacy block, got %+v", v)
	}
}

func TestBuiltinLegacyCompatMissingLegacyFailsClosedUnderBank(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "active")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_TENANTS", "*")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_POINTS", "P3")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")

	k := initSecurityKernel()
	v, _ := k.Evaluate(context.Background(), nil, seckernel.EvalRequest{
		Meta:  seckernel.RequestMeta{RequestID: "req-bank-2", TenantID: "bank-t"},
		Point: seckernel.P3InputSanitize,
	}, nil)
	if v.Action != seckernel.ActionBlock || v.Reason != "builtin_v1_compat_legacy_missing" {
		t.Fatalf("bank active builtin without legacy verdict must fail closed, got %+v", v)
	}
}

// Q4-b ⑫（L502／第 371 轮）：initSecurityKernelWithConfigError 必须把配置解析
// 错误交还调用方（供 Bank 拒启闸使用），同时保持既有 off-mode 回落不变。
func TestInitSecurityKernelWithConfigErrorSurfacesParseError(t *testing.T) {
	for _, key := range []string{
		"LLM_GATEWAY_SECURITY_KERNEL_ENABLED",
		"LLM_GATEWAY_SECURITY_KERNEL_MODE",
		"LLM_GATEWAY_SECURITY_KERNEL_TENANTS",
		"LLM_GATEWAY_SECURITY_KERNEL_POINTS",
		"LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK",
		"LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS",
		"LLM_GATEWAY_SECURITY_KERNEL_LOCAL_MODEL",
		"LLM_GATEWAY_SECURITY_KERNEL_POLICY_VERSION",
		"LLM_GATEWAY_BANK_SECURITY_PROFILE",
		"LLM_GATEWAY_BANK_SECURITY_TENANTS",
	} {
		t.Setenv(key, "")
	}
	k, err := initSecurityKernelWithConfigError()
	if err != nil || k == nil {
		t.Fatalf("clean env: expected non-nil kernel and nil error, got k=%v err=%v", k, err)
	}

	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "not-a-mode")
	k2, err2 := initSecurityKernelWithConfigError()
	if err2 == nil || !strings.Contains(err2.Error(), "LLM_GATEWAY_SECURITY_KERNEL_MODE") {
		t.Fatalf("invalid mode: expected parse error naming the env key, got %v", err2)
	}
	if k2 == nil || k2.Config().Enabled || k2.Config().Mode != seckernel.ModeOff || k2.Config().ConfigError == "" {
		t.Fatalf("invalid mode: expected legacy off-mode fallback with ConfigError carried, got %+v", k2.Config())
	}
}
