package kernel

// T-04（2026-12-25）判据：按租户的 Bank 判定必须与 Config.ProfileForTenant 同源。
//
// 管理面「正文查看分权」按调用方租户判 Bank（llm-gateway-go/admin/content_access.go）。
// 若此处口径漂移（例如只看全局开关、或解析失败回落 default），按租户开启
// LLM_GATEWAY_BANK_SECURITY_TENANTS 的银行租户就会拿到 default 画像 ⇒ 正文
// 闸门 fail-open。本文件把三条钉死：
//
//	① 全局 true ⇒ 任意租户为 Bank；
//	② 按租户列表命中 ⇒ 只有该租户为 Bank，其余租户仍是 default；
//	③ 开关值非法 ⇒ 返回 error（调用方按 Bank fail-closed）。

import "testing"

func lookupFromEnv(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func TestBankProfileActiveForTenantLookup(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		tenant  string
		want    bool
		wantErr bool
	}{
		{
			name:   "未配置任何开关 ⇒ 所有租户 default",
			env:    map[string]string{},
			tenant: "default",
			want:   false,
		},
		{
			name:   "全局开关开 ⇒ 任意租户 Bank",
			env:    map[string]string{BankProfileEnvKey: "true"},
			tenant: "tenant-a",
			want:   true,
		},
		{
			name:   "全局开关显式关 + 按租户列表 ⇒ 命中租户 Bank",
			env:    map[string]string{BankProfileEnvKey: "false", BankProfileTenantsEnvKey: "bank-a, bank-b"},
			tenant: "bank-b",
			want:   true,
		},
		{
			name:   "全局开关显式关 + 按租户列表 ⇒ 未命中租户仍 default",
			env:    map[string]string{BankProfileEnvKey: "false", BankProfileTenantsEnvKey: "bank-a"},
			tenant: "tenant-other",
			want:   false,
		},
		{
			name:   "空 tenantID 不命中按租户列表",
			env:    map[string]string{BankProfileTenantsEnvKey: "bank-a"},
			tenant: "",
			want:   false,
		},
		{
			name:    "全局开关非法值 ⇒ 返回 error（调用方须 fail-closed）",
			env:     map[string]string{BankProfileEnvKey: "yes-please"},
			tenant:  "tenant-a",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := bankProfileActiveForTenantLookup(lookupFromEnv(tc.env), tc.tenant)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (got=%v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("bank active = %v, want %v (tenant=%q env=%v)", got, tc.want, tc.tenant, tc.env)
			}
		})
	}
}

// 与 Config.ProfileForTenant 同源：同一组 env 下两者结论必须一致。
func TestBankProfileActiveForTenantMatchesProfileForTenant(t *testing.T) {
	env := map[string]string{BankProfileTenantsEnvKey: "bank-a"}
	cfg, err := LoadConfigFromLookup(lookupFromEnv(env))
	if err != nil {
		t.Fatalf("LoadConfigFromLookup: %v", err)
	}
	for _, tenant := range []string{"bank-a", "tenant-other", ""} {
		got, err := bankProfileActiveForTenantLookup(lookupFromEnv(env), tenant)
		if err != nil {
			t.Fatalf("lookup(%q): %v", tenant, err)
		}
		want := cfg.ProfileForTenant(tenant) == ProfileBank
		if got != want {
			t.Fatalf("tenant=%q: fromEnv=%v, ProfileForTenant==bank %v — 口径漂移", tenant, got, want)
		}
	}
}

// BankProfileActiveFromLookup（T-04 Q4-b 启动闸的入口）必须与
// Config.BankProfileActive 同源：任一租户进入 Bank ⇒ active，非法值 ⇒ error。
func TestBankProfileActiveFromLookup(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		want    bool
		wantErr bool
	}{
		{"未配置", map[string]string{}, false, false},
		{"全局开", map[string]string{BankProfileEnvKey: "true"}, true, false},
		{"按租户开", map[string]string{BankProfileTenantsEnvKey: "bank-a"}, true, false},
		{"按租户空列表", map[string]string{BankProfileTenantsEnvKey: " , "}, false, false},
		{"非法值", map[string]string{BankProfileEnvKey: "nope"}, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BankProfileActiveFromLookup(lookupFromEnv(tc.env))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			cfg, cfgErr := LoadConfigFromLookup(lookupFromEnv(tc.env))
			if cfgErr != nil {
				t.Fatalf("LoadConfigFromLookup: %v", cfgErr)
			}
			if got != tc.want || got != cfg.BankProfileActive() {
				t.Fatalf("got=%v want=%v cfg.BankProfileActive()=%v", got, tc.want, cfg.BankProfileActive())
			}
		})
	}
}
