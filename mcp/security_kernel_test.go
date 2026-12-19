package mcp

import (
	"context"
	"testing"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

func mcpKernel(mode seckernel.Mode, bank bool, points ...seckernel.EnforcementPoint) *seckernel.Kernel {
	cfg := seckernel.DefaultConfig()
	cfg.Enabled = mode != seckernel.ModeOff
	cfg.Mode = mode
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[seckernel.EnforcementPoint]bool{}
	for _, p := range points {
		cfg.EnabledPoints[p] = true
	}
	cfg.BankProfileEnabled = bank
	return seckernel.New(cfg)
}

func TestMCPKernelNilOffShadowKeepLegacy(t *testing.T) {
	defer SetSecurityKernel(nil)
	denied := &Key{ID: "k", TenantID: "t", DeniedTools: []string{"danger"}}
	open := &Key{ID: "k2", TenantID: "t"}

	SetSecurityKernel(nil)
	if keyAllowsToolWithKernel(context.Background(), denied, "danger") || !keyAllowsToolWithKernel(context.Background(), open, "x") {
		t.Fatal("nil kernel must equal legacy")
	}
	SetSecurityKernel(mcpKernel(seckernel.ModeOff, false, seckernel.P4PolicyDecide))
	if keyAllowsToolWithKernel(context.Background(), denied, "danger") || !keyAllowsToolWithKernel(context.Background(), open, "x") {
		t.Fatal("off kernel must equal legacy")
	}
	sh := mcpKernel(seckernel.ModeShadow, true, seckernel.P4PolicyDecide)
	SetSecurityKernel(sh)
	if !keyAllowsToolWithKernel(context.Background(), open, "x") {
		t.Fatal("shadow must keep legacy allow even in bank profile")
	}
	if sh.Metrics().ShadowEvaluations != 1 {
		t.Fatalf("shadow evaluation not recorded: %+v", sh.Metrics())
	}
}

func TestMCPKernelActiveBankFailClosed(t *testing.T) {
	defer SetSecurityKernel(nil)
	open := &Key{ID: "k2", TenantID: "t"}
	SetSecurityKernel(mcpKernel(seckernel.ModeActive, true, seckernel.P4PolicyDecide))
	if keyAllowsToolWithKernel(context.Background(), open, "x") {
		t.Fatal("bank active with no plugin must fail closed at P4")
	}
	SetSecurityKernel(mcpKernel(seckernel.ModeActive, true, seckernel.P6OutputGuard))
	if !keyAllowsToolWithKernel(context.Background(), open, "x") {
		t.Fatal("P4 disabled must keep legacy allow")
	}
	SetSecurityKernel(mcpKernel(seckernel.ModeActive, false, seckernel.P4PolicyDecide))
	if !keyAllowsToolWithKernel(context.Background(), open, "x") {
		t.Fatal("default profile active with no plugin keeps legacy allow")
	}
}
