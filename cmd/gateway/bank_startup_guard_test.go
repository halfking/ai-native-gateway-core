package main

import (
	"errors"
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

// T-06 Q4-b 统一收口（2026-12-26）：Bank 画像下总闸开且 PI guard 装配失败 ⇒ 拒绝启动。
func TestBankPromptInjectionStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	guardErr := errors.New("detector init failed")

	cases := []struct {
		name        string
		vals        map[string]string
		enforceOn   bool
		guardErr    error
		wantErr     bool
		wantContain string
	}{
		{name: "default + enforce off + guard err → allowed", vals: map[string]string{}, enforceOn: false, guardErr: guardErr},
		{name: "default + enforce on + guard err → allowed (legacy ERROR log only)", vals: map[string]string{}, enforceOn: true, guardErr: guardErr},
		{name: "default + enforce on + guard ok → allowed", vals: map[string]string{}, enforceOn: true},
		{name: "bank explicit false + enforce on + guard err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, enforceOn: true, guardErr: guardErr},
		{name: "bank global + enforce off + guard err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, enforceOn: false, guardErr: guardErr},
		{name: "bank global + enforce on + guard ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, enforceOn: true},
		{name: "bank global + enforce on + guard err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, enforceOn: true, guardErr: guardErr, wantErr: true, wantContain: "refusing to start"},
		{name: "bank per-tenant + enforce on + guard err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, enforceOn: true, guardErr: guardErr, wantErr: true, wantContain: "refusing to start"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, enforceOn: true, guardErr: guardErr, wantErr: true, wantContain: "invalid bank security profile env"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankPromptInjectionStartupError(lookup(tc.vals), tc.enforceOn, tc.guardErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// T-07 Q4-b 统一收口（2026-12-26）：Bank 画像下签名门禁装配失败 ⇒ 拒绝启动；
// 单个插件验签失败维持逐插件拒载（不在本闸拒启）。
func TestBankPluginSignatureStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	scanErr := errors.New("read plugins dir: permission denied")

	cases := []struct {
		name        string
		vals        map[string]string
		scanErr     error
		candidates  int
		pubkey      string
		wantErr     bool
		wantContain string
	}{
		{name: "default + scan err → allowed", vals: map[string]string{}, scanErr: scanErr},
		{name: "default + candidates + no pubkey → allowed", vals: map[string]string{}, candidates: 2},
		{name: "bank explicit false + candidates + no pubkey → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, candidates: 2},
		{name: "bank + no candidates + no pubkey → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, candidates: 0},
		{name: "bank + no candidates + pubkey → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, candidates: 0, pubkey: "deadbeef"},
		{name: "bank + candidates + pubkey → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, candidates: 2, pubkey: "deadbeef"},
		{name: "bank + candidates + no pubkey → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, candidates: 2, wantErr: true, wantContain: "refusing to start"},
		{name: "bank + candidates + blank pubkey → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, candidates: 1, pubkey: "   ", wantErr: true, wantContain: "refusing to start"},
		{name: "bank per-tenant + candidates + no pubkey → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, candidates: 1, wantErr: true, wantContain: "refusing to start"},
		{name: "bank + scan err (even with pubkey) → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, scanErr: scanErr, candidates: 0, pubkey: "deadbeef", wantErr: true, wantContain: "plugins directory scan failed"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "nope"}, candidates: 1, wantErr: true, wantContain: "invalid bank security profile env"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankPluginSignatureStartupError(lookup(tc.vals), tc.scanErr, tc.candidates, tc.pubkey)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// 进程 env 路径默认环境（Bank 未开）下新收口闸恒 nil，既有启动行为零变更。
func TestBankQ4BUnifiedGuards_ProcessEnvDefaultOff(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	if err := bankPromptInjectionStartupError(os.LookupEnv, true, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block T-06 startup: %v", err)
	}
	if err := bankPluginSignatureStartupError(os.LookupEnv, errors.New("boom"), 3, ""); err != nil {
		t.Fatalf("default profile must not block T-07 startup: %v", err)
	}
	if err := bankSmartSaniGuardStartupError(os.LookupEnv, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block SmartSaniGuard startup: %v", err)
	}
	if err := bankOutputComplianceStartupError(os.LookupEnv, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block output compliance startup: %v", err)
	}
	if err := bankOutputComplianceBypassStartupError(os.LookupEnv, true, true); err != nil {
		t.Fatalf("default profile must not block cred-recovery-disabled startup: %v", err)
	}
	if err := bankHardBlockPolicyStartupError(os.LookupEnv, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block hard-block-policy startup: %v", err)
	}
	if err := bankV2PromptInjectionDetectorStartupError(os.LookupEnv, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block v2 prompt-injection detector startup: %v", err)
	}
	if err := bankSensitiveWordEngineStartupError(os.LookupEnv, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block sensitive word engine startup: %v", err)
	}
	if err := bankSecurityKernelStartupError(os.LookupEnv, errors.New("boom")); err != nil {
		t.Fatalf("default profile must not block security kernel startup: %v", err)
	}
	if err := bankSensitiveWordEngineEmptyStartupError(os.LookupEnv, 0); err != nil {
		t.Fatalf("default profile must not block empty sensitive word engine startup: %v", err)
	}
}

// SmartSaniGuard 装配降级/失败（Q4-b 统一收口 ⑥）：Bank 画像下拒启，default 零变更。
func TestBankSmartSaniGuardStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	guardErr := errors.New("smart_sani_guard restore interceptor init failed: boom")

	cases := []struct {
		name        string
		vals        map[string]string
		guardErr    error
		wantErr     bool
		wantContain string
	}{
		{name: "default + guard err → allowed (legacy WARN only)", vals: map[string]string{}, guardErr: guardErr},
		{name: "default + guard ok → allowed", vals: map[string]string{}},
		{name: "bank explicit false + guard err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, guardErr: guardErr},
		{name: "bank global + guard ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}},
		{name: "bank global + guard err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, guardErr: guardErr, wantErr: true, wantContain: "refusing to start"},
		{name: "bank per-tenant + guard err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, guardErr: guardErr, wantErr: true, wantContain: "refusing to start"},
		{name: "bank global + joined err → refuse and keep cause", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, guardErr: errors.Join(errors.New("sensitive pattern config unavailable"), errors.New("input middleware init failed")), wantErr: true, wantContain: "sensitive pattern config unavailable"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, guardErr: nil, wantErr: true, wantContain: "invalid bank security profile env"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankSmartSaniGuardStartupError(lookup(tc.vals), tc.guardErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 两个 installSmartSaniGuard 调用点（DB 分支 + lite 回退分支）都必须紧跟
// Bank 启动闸——漏一处即某部署形态下 Bank 仍静默降级。
func TestBankSmartSaniGuardGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "installSmartSaniGuard(chatHandler"); got != 2 {
		t.Fatalf("main.go installSmartSaniGuard call sites = %d, want 2 (DB branch + lite fallback)", got)
	}
	if got := strings.Count(text, "bankSmartSaniGuardStartupError(os.LookupEnv, smartSaniGuardErr)"); got != 2 {
		t.Fatalf("main.go bankSmartSaniGuardStartupError call sites = %d, want 2 (one after every installSmartSaniGuard call)", got)
	}
}

// 输出合规装配失败（Q4-b 统一收口 ⑦）：Bank 画像下拒启，default 零变更。
func TestBankOutputComplianceStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	guardErr := errors.New("output compliance interceptor init failed: boom")

	cases := []struct {
		name        string
		vals        map[string]string
		guardErr    error
		wantErr     bool
		wantContain string
	}{
		{name: "default + guard err → allowed (legacy WARN only)", vals: map[string]string{}, guardErr: guardErr},
		{name: "default + guard ok → allowed", vals: map[string]string{}},
		{name: "bank explicit false + guard err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, guardErr: guardErr},
		{name: "bank global + guard ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}},
		{name: "bank global + guard err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, guardErr: guardErr, wantErr: true, wantContain: "refusing to start"},
		{name: "bank per-tenant + guard err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, guardErr: guardErr, wantErr: true, wantContain: "refusing to start"},
		{name: "bank global + joined err → refuse and keep cause", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, guardErr: errors.Join(errors.New("output compliance interceptor init failed"), errors.New("db down")), wantErr: true, wantContain: "db down"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, guardErr: nil, wantErr: true, wantContain: "invalid bank security profile env"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankOutputComplianceStartupError(lookup(tc.vals), tc.guardErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 两处输出合规装配点（write-time 脱敏接线 + initGoalControl 响应侧
// 拦截器装配）都必须紧跟 Bank 启动闸——漏一处即该装配面失败时 Bank 仍静默
// 失去输出合规/脱敏。
func TestBankOutputComplianceGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "buildRedactBodyWithContextFn(dbConn.Stdlib())"); got != 1 {
		t.Fatalf("main.go buildRedactBodyWithContextFn call sites = %d, want 1", got)
	}
	if got := strings.Count(text, "initGoalControl(dbConn.Stdlib(), chatHandler)"); got != 1 {
		t.Fatalf("main.go initGoalControl call sites = %d, want 1", got)
	}
	if got := strings.Count(text, "bankOutputComplianceStartupError(os.LookupEnv,"); got != 2 {
		t.Fatalf("main.go bankOutputComplianceStartupError call sites = %d, want 2 (write-time redactor + initGoalControl)", got)
	}
}

// 输出合规链因 cred-recovery 开关被跳过（Q4-b ⑧，R-L495-1 收口）：Bank 画像下拒启，
// default 零变更；lite/no-DB 的 Bank 由 T-04 闸覆盖（本闸返回 nil 不重复）。
func TestBankOutputComplianceBypassStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	cases := []struct {
		name                 string
		vals                 map[string]string
		dbAvailable          bool
		credRecoveryDisabled bool
		wantErr              bool
		wantContain          string
	}{
		{name: "default + db + cred disabled → allowed", vals: map[string]string{}, dbAvailable: true, credRecoveryDisabled: true},
		{name: "bank global + db + cred enabled → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, dbAvailable: true, credRecoveryDisabled: false},
		{name: "bank global + no db + cred disabled → allowed (T-04 covers lite/no-DB)", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, dbAvailable: false, credRecoveryDisabled: true},
		{name: "bank explicit false + db + cred disabled → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, dbAvailable: true, credRecoveryDisabled: true},
		{name: "bank global + db + cred disabled → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, dbAvailable: true, credRecoveryDisabled: true, wantErr: true, wantContain: "refusing to start"},
		{name: "bank per-tenant + db + cred disabled → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, dbAvailable: true, credRecoveryDisabled: true, wantErr: true, wantContain: "LLM_GATEWAY_CRED_RECOVERY_DISABLED"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, dbAvailable: true, credRecoveryDisabled: false, wantErr: true, wantContain: "invalid bank security profile env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankOutputComplianceBypassStartupError(lookup(tc.vals), tc.dbAvailable, tc.credRecoveryDisabled)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 的 cred-recovery 跳过路径必须接 Bank 闸：位于 initGoalControl 所在块之前，
// 且参数取自同一 dbConn 判定与 config.IsCredRecoveryDisabled()。
func TestBankOutputComplianceBypassGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "bankOutputComplianceBypassStartupError(os.LookupEnv,"); got != 1 {
		t.Fatalf("main.go bankOutputComplianceBypassStartupError call sites = %d, want 1", got)
	}
	gateIdx := strings.Index(text, "bankOutputComplianceBypassStartupError(os.LookupEnv,")
	blockIdx := strings.Index(text, "if dbConn != nil && dbConn.Enabled() && !config.IsCredRecoveryDisabled() {")
	if gateIdx < 0 || blockIdx < 0 {
		t.Fatalf("anchors missing: gate=%d block=%d", gateIdx, blockIdx)
	}
	if gateIdx > blockIdx {
		t.Fatalf("bypass gate must precede the cred-recovery-gated block (gate=%d block=%d)", gateIdx, blockIdx)
	}
}

// Hard Block Policy 装配面（Q4-b ⑨）：Bank 画像下硬阻断清单 env 非法 ⇒ 拒启；
// default 画像零变更（仍仅 slog.Error＋默认 input:* 清单）。
func TestBankHardBlockPolicyStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	policyErr := errors.New(`hard block allow "egress:*": egress scope 不接受通配 "*"`)
	cases := []struct {
		name        string
		vals        map[string]string
		policyErr   error
		wantErr     bool
		wantContain string
	}{
		{name: "default + invalid env → allowed (legacy ERROR log + default list)", vals: map[string]string{}, policyErr: policyErr},
		{name: "default + ok → allowed", vals: map[string]string{}},
		{name: "bank explicit false + invalid env → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, policyErr: policyErr},
		{name: "bank global + ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}},
		{name: "bank global + invalid env → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, policyErr: policyErr, wantErr: true, wantContain: "refusing to start"},
		{name: "bank per-tenant + invalid env → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, policyErr: policyErr, wantErr: true, wantContain: "LLM_GATEWAY_HARD_BLOCK_RULES"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, policyErr: nil, wantErr: true, wantContain: "invalid bank security profile env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankHardBlockPolicyStartupError(lookup(tc.vals), tc.policyErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 必须在 loadHardBlockPolicy 之后立刻接 Bank 闸（同一错误值），调用点=1。
func TestBankHardBlockPolicyGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "bankHardBlockPolicyStartupError(os.LookupEnv, hardBlockPolicyErr)"); got != 1 {
		t.Fatalf("main.go bankHardBlockPolicyStartupError call sites = %d, want 1", got)
	}
	loadIdx := strings.Index(text, "hardBlockPolicyErr := loadHardBlockPolicy()")
	gateIdx := strings.Index(text, "bankHardBlockPolicyStartupError(os.LookupEnv, hardBlockPolicyErr)")
	if loadIdx < 0 || gateIdx < 0 {
		t.Fatalf("anchors missing: load=%d gate=%d", loadIdx, gateIdx)
	}
	if gateIdx < loadIdx {
		t.Fatalf("hard-block gate must follow loadHardBlockPolicy (load=%d gate=%d)", loadIdx, gateIdx)
	}
}

// v2 管线 PI 检测器初始化失败（Q4-b ⑩）：Bank 画像下拒启，default 零变更。
func TestBankV2PromptInjectionDetectorStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	detectorErr := errors.New("failed to load rules: database unavailable")
	cases := []struct {
		name        string
		vals        map[string]string
		detectorErr error
		wantErr     bool
		wantContain string
	}{
		{name: "default + init err → allowed (legacy WARN only)", vals: map[string]string{}, detectorErr: detectorErr},
		{name: "default + ok → allowed", vals: map[string]string{}},
		{name: "bank explicit false + init err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, detectorErr: detectorErr},
		{name: "bank global + ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}},
		{name: "bank global + init err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, detectorErr: detectorErr, wantErr: true, wantContain: "governance_prompt_injection"},
		{name: "bank per-tenant + init err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, detectorErr: detectorErr, wantErr: true, wantContain: "refusing to start"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, detectorErr: nil, wantErr: true, wantContain: "invalid bank security profile env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankV2PromptInjectionDetectorStartupError(lookup(tc.vals), tc.detectorErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 必须在 v2 PI 检测器初始化失败分支内接 Bank 闸（v2 启用且 DB 可用块内）。
func TestBankV2PromptInjectionDetectorGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "bankV2PromptInjectionDetectorStartupError(os.LookupEnv, derr)"); got != 1 {
		t.Fatalf("main.go bankV2PromptInjectionDetectorStartupError call sites = %d, want 1", got)
	}
	detectorIdx := strings.Index(text, "promptinjection.NewDetector(piSQLDB)")
	gateIdx := strings.Index(text, "bankV2PromptInjectionDetectorStartupError(os.LookupEnv, derr)")
	afterIdx := strings.Index(text, "SetV2DispatchAnalysisResources(v2Deps")
	if detectorIdx < 0 || gateIdx < 0 || afterIdx < 0 {
		t.Fatalf("anchors missing: detector=%d gate=%d after=%d", detectorIdx, gateIdx, afterIdx)
	}
	if gateIdx < detectorIdx || gateIdx > afterIdx {
		t.Fatalf("v2 PI detector gate must sit between NewDetector and SetV2DispatchAnalysisResources (detector=%d gate=%d after=%d)",
			detectorIdx, gateIdx, afterIdx)
	}
}

// 敏感词引擎初始化失败（Q4-b ⑪）：Bank 画像下拒启，default 零变更。
func TestBankSensitiveWordEngineStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	initErr := errors.New("read config failed: open configs/sensitive_words.json: no such file or directory")
	cases := []struct {
		name        string
		vals        map[string]string
		initErr     error
		wantErr     bool
		wantContain string
	}{
		{name: "default + init err → allowed (legacy WARN only)", vals: map[string]string{}, initErr: initErr},
		{name: "default + ok → allowed", vals: map[string]string{}},
		{name: "bank explicit false + init err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, initErr: initErr},
		{name: "bank global + ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}},
		{name: "bank global + init err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, initErr: initErr, wantErr: true, wantContain: "sensitive word filtering silently left empty"},
		{name: "bank per-tenant + init err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, initErr: initErr, wantErr: true, wantContain: "refusing to start"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, initErr: nil, wantErr: true, wantContain: "invalid bank security profile env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankSensitiveWordEngineStartupError(lookup(tc.vals), tc.initErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 必须在敏感词引擎 BuildFromFile 失败分支内接 Bank 闸（在 admin 接线之前）。
func TestBankSensitiveWordEngineGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "bankSensitiveWordEngineStartupError(os.LookupEnv, err)"); got != 1 {
		t.Fatalf("main.go bankSensitiveWordEngineStartupError call sites = %d, want 1", got)
	}
	buildIdx := strings.Index(text, "swEngine.BuildFromFile(swCfgPath)")
	gateIdx := strings.Index(text, "bankSensitiveWordEngineStartupError(os.LookupEnv, err)")
	adminIdx := strings.Index(text, "adminHandler.SetSensitiveWordEngine(swEngine)")
	if buildIdx < 0 || gateIdx < 0 || adminIdx < 0 {
		t.Fatalf("anchors missing: build=%d gate=%d admin=%d", buildIdx, gateIdx, adminIdx)
	}
	if gateIdx < buildIdx || gateIdx > adminIdx {
		t.Fatalf("sensitive word engine gate must sit after BuildFromFile and before admin wiring (build=%d gate=%d admin=%d)",
			buildIdx, gateIdx, adminIdx)
	}
}

// 安全内核配置 env 非法（Q4-b ⑫）：Bank 画像下拒启，default 零变更。
func TestBankSecurityKernelStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	configErr := errors.New("LLM_GATEWAY_SECURITY_KERNEL_MODE: invalid mode \"not-a-mode\" (want off|shadow|active)")
	cases := []struct {
		name        string
		vals        map[string]string
		configErr   error
		wantErr     bool
		wantContain string
	}{
		{name: "default + config err → allowed (legacy ERROR + off-mode fallback)", vals: map[string]string{}, configErr: configErr},
		{name: "default + ok → allowed", vals: map[string]string{}},
		{name: "bank explicit false + config err → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, configErr: configErr},
		{name: "bank global + ok → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}},
		{name: "bank global + config err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, configErr: configErr, wantErr: true, wantContain: "dual-track security kernel silently disabled"},
		{name: "bank per-tenant + config err → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, configErr: configErr, wantErr: true, wantContain: "refusing to start"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, configErr: nil, wantErr: true, wantContain: "invalid bank security profile env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankSecurityKernelStartupError(lookup(tc.vals), tc.configErr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 必须在 initSecurityKernelWithConfigError 之后、内核接线之前接 Bank 闸。
func TestBankSecurityKernelGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	if got := strings.Count(text, "bankSecurityKernelStartupError(os.LookupEnv, securityKernelConfigErr)"); got != 1 {
		t.Fatalf("main.go bankSecurityKernelStartupError call sites = %d, want 1", got)
	}
	initIdx := strings.Index(text, "initSecurityKernelWithConfigError()")
	gateIdx := strings.Index(text, "bankSecurityKernelStartupError(os.LookupEnv, securityKernelConfigErr)")
	afterIdx := strings.Index(text, "wireSecurityKernelEgressGate(securityKernel)")
	if initIdx < 0 || gateIdx < 0 || afterIdx < 0 {
		t.Fatalf("anchors missing: init=%d gate=%d after=%d", initIdx, gateIdx, afterIdx)
	}
	if gateIdx < initIdx || gateIdx > afterIdx {
		t.Fatalf("security kernel gate must sit between initSecurityKernelWithConfigError and wireSecurityKernelEgressGate (init=%d gate=%d after=%d)",
			initIdx, gateIdx, afterIdx)
	}
}

// 敏感词词表为空（Q4-b ⑪ 扩展）：Bank 画像下拒启，default 零变更。
func TestBankSensitiveWordEngineEmptyStartupError(t *testing.T) {
	lookup := func(vals map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vals[k]
			return v, ok
		}
	}
	cases := []struct {
		name        string
		vals        map[string]string
		wordCount   int
		wantErr     bool
		wantContain string
	}{
		{name: "default + 0 words → allowed (legacy INFO only)", vals: map[string]string{}, wordCount: 0},
		{name: "default + words present → allowed", vals: map[string]string{}, wordCount: 3},
		{name: "bank explicit false + 0 words → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "false"}, wordCount: 0},
		{name: "bank global + words present → allowed", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, wordCount: 3},
		{name: "bank global + 0 words → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, wordCount: 0, wantErr: true, wantContain: "loaded 0 sensitive words"},
		{name: "bank per-tenant + 0 words → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, wordCount: 0, wantErr: true, wantContain: "refusing to start"},
		{name: "malformed bank switch → refuse", vals: map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, wordCount: 3, wantErr: true, wantContain: "invalid bank security profile env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bankSensitiveWordEngineEmptyStartupError(lookup(tc.vals), tc.wordCount)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected startup error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// main.go 必须在敏感词引擎构建成功分支接 Bank 拒启闸（admin 接线之前）。
func TestBankSensitiveWordEngineEmptyGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	text := string(src)
	call := "bankSensitiveWordEngineEmptyStartupError(os.LookupEnv, swEngine.LoadedWordCount())"
	if got := strings.Count(text, call); got != 1 {
		t.Fatalf("main.go bankSensitiveWordEngineEmptyStartupError call sites = %d, want 1", got)
	}
	buildIdx := strings.Index(text, "swEngine.BuildFromFile(swCfgPath)")
	gateIdx := strings.Index(text, call)
	adminIdx := strings.Index(text, "adminHandler.SetSensitiveWordEngine(swEngine)")
	if buildIdx < 0 || gateIdx < 0 || adminIdx < 0 {
		t.Fatalf("anchors missing: build=%d gate=%d admin=%d", buildIdx, gateIdx, adminIdx)
	}
	if gateIdx < buildIdx || gateIdx > adminIdx {
		t.Fatalf("empty sensitive word engine gate must sit after BuildFromFile and before admin wiring (build=%d gate=%d admin=%d)",
			buildIdx, gateIdx, adminIdx)
	}
}
