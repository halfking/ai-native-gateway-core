package main

import (
	"testing"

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
