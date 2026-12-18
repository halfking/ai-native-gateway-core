package main

import (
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
