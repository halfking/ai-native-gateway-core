package main

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/sessionaudit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
)

// TestSessionAuditTimeoutActionFor locks the Q4-b ⑮ contract.
//
// ★ 2026-12-27（12 小时内修订审计 F3-3）★：Bank 画像下「超时自动批准」等于
// **绕过人工审批闸** ⇒ 必须 fail-closed；且执法点必须落在**消费点**
// （timeout_action 是 HotReload 项 ⇒ 启动期取值盖不住运行期改值）。
func TestSessionAuditTimeoutActionFor(t *testing.T) {
	cases := []struct {
		name          string
		vals          map[string]string
		configured    string
		wantAction    sessionaudit.TimeoutAction
		wantEffective string
		wantBankErr   bool
	}{
		{
			name:          "default profile, auto_approve → approve",
			vals:          map[string]string{},
			configured:    "auto_approve",
			wantAction:    sessionaudit.TimeoutActionApprove,
			wantEffective: "auto_approve",
		},
		{
			name:          "bank global, auto_approve → reject (fail-closed)",
			vals:          map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"},
			configured:    "auto_approve",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "bank_forced_reject",
		},
		{
			name:          "bank per-tenant, auto_approve → reject (fail-closed)",
			vals:          map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"},
			configured:    "auto_approve",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "bank_forced_reject",
		},
		{
			name:          "malformed bank switch, auto_approve → reject + bank error",
			vals:          map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"},
			configured:    "auto_approve",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "bank_profile_invalid",
			wantBankErr:   true,
		},
		{
			name:          "deny → reject",
			vals:          map[string]string{},
			configured:    "deny",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "deny",
		},
		{
			name:          "escalate → reject (not implemented, fail-safe)",
			vals:          map[string]string{},
			configured:    "escalate",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "escalate",
		},
		{
			name:          "empty → reject",
			vals:          map[string]string{},
			configured:    "",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "",
		},
		{
			name:          "unknown value → reject fail-safe",
			vals:          map[string]string{},
			configured:    "whatever",
			wantAction:    sessionaudit.TimeoutActionReject,
			wantEffective: "unknown:whatever",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			action, effective, bankErr := sessionAuditTimeoutActionFor(c.configured, bankGuardLookup(c.vals))
			if action != c.wantAction {
				t.Errorf("action=%v, want %v", action, c.wantAction)
			}
			if effective != c.wantEffective {
				t.Errorf("effective=%q, want %q", effective, c.wantEffective)
			}
			if c.wantBankErr && bankErr == nil {
				t.Error("expected a bank profile parse error, got nil")
			}
			if !c.wantBankErr && bankErr != nil {
				t.Errorf("unexpected bank profile parse error: %v", bankErr)
			}
		})
	}
}
