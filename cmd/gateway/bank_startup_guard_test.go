package main

import (
	"os"
	"strings"
	"testing"
)

// T-04 Q4-b：Bank 画像下正文访问闸装配失败 ⇒ 拒绝启动（fail-closed）。
func TestBankContentAccessStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}

	cases := []struct {
		name     string
		vals     map[string]string
		dbOK     bool
		wantErr  bool
		wantText string
	}{
		{
			name: "default profile, no db → start allowed",
			vals: map[string]string{},
			dbOK: false,
		},
		{
			name: "default profile, db present → start allowed",
			vals: map[string]string{},
			dbOK: true,
		},
		{
			name: "bank global + db present → start allowed",
			vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"},
			dbOK: true,
		},
		{
			name: "bank global + no db → refuse start",
			vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"},
			dbOK: false, wantErr: true, wantText: "refusing to start",
		},
		{
			name: "bank per-tenant + no db → refuse start",
			vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"},
			dbOK: false, wantErr: true, wantText: "refusing to start",
		},
		{
			name: "malformed bank switch → refuse start even with db",
			vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"},
			dbOK: true, wantErr: true, wantText: "invalid bank security profile env",
		},
		{
			name: "bank explicitly false + no db → start allowed",
			vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"},
			dbOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankContentAccessStartupError(lookup(tc.vals), tc.dbOK)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantText)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// 进程 env 路径（os.LookupEnv）与注入 lookup 同源：默认环境（Bank 未开）恒 nil。
func TestBankContentAccessStartupError_ProcessEnvDefaultOff(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	if err := bankContentAccessStartupError(os.LookupEnv, false); err != nil {
		t.Fatalf("default profile must not block startup: %v", err)
	}
}
