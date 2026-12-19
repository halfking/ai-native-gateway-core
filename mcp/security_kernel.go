package mcp

import (
	"context"
	"sync/atomic"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// mcpSecurityKernel is the optional dual-track security kernel for the MCP
// per-key tool allowlist (P4 PolicyDecide in the types.go mapping). nil (default) keeps the
// pure v1 decision.
var mcpSecurityKernel atomic.Pointer[seckernel.Kernel]

// SetSecurityKernel attaches (or with nil detaches) the security kernel used
// by the MCP tool allowlist decision.
func SetSecurityKernel(k *seckernel.Kernel) {
	mcpSecurityKernel.Store(k)
}

// keyAllowsToolWithKernel evaluates keyAllowsTool and, when the kernel is
// engaged for the key tenant at P4, compares (shadow) or enforces (active)
// the kernel verdict. The legacy boolean is returned unchanged unless active
// mode yields a denial.
func keyAllowsToolWithKernel(ctx context.Context, k *Key, toolName string) bool {
	allowed := keyAllowsTool(k, toolName)
	kernel := mcpSecurityKernel.Load()
	if kernel == nil || !kernel.Engaged() {
		return allowed
	}
	meta := seckernel.RequestMeta{}
	if k != nil {
		meta.TenantID = k.TenantID
	}
	lv := seckernel.Verdict{Point: seckernel.P4PolicyDecide, Action: seckernel.ActionAllow, Reason: "legacy_mcp_allow"}
	if !allowed {
		lv.Action = seckernel.ActionBlock
		lv.Reason = "legacy_mcp_deny"
	}
	mode, v := kernel.ObserveLegacy(ctx, nil, meta, seckernel.P4PolicyDecide, lv, 0)
	if mode != seckernel.ModeActive {
		return allowed
	}
	if v.Action == seckernel.ActionBlock {
		return false
	}
	return allowed
}
