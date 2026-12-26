package main

import (
	"errors"
	"strings"
	"testing"
)

// bankGuardLookup 构造一个只认给定 env 集合的 lookup（与既有各闸测试同款）。
func bankGuardLookup(vals map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vals[k]
		return v, ok
	}
}

// Q4-b ⑬（12 小时内修订审计 F3-1）：Bank 画像下 P0 审计原始数据落盘被显式关闭
// ⇒ 拒绝启动（fail-closed）；default 画像零变更。
func TestBankRawAuditLogStartupError(t *testing.T) {
	cases := []struct {
		name     string
		vals     map[string]string
		disabled bool
		wantErr  bool
	}{
		{"default profile, log disabled → start allowed", map[string]string{}, true, false},
		{"default profile, log enabled → start allowed", map[string]string{}, false, false},
		{"bank global, log enabled → start allowed", map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, false, false},
		{"bank global, log disabled → refuse start", map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, true, true},
		{"bank per-tenant, log disabled → refuse start", map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, true, true},
		{"malformed bank switch → refuse start", map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := bankRawAuditLogStartupError(bankGuardLookup(c.vals), c.disabled)
			if c.wantErr {
				if err == nil {
					t.Fatal("expected a startup refusal, got nil")
				}
				// 两种合法拒绝口径：能力缺席 ⇒ "refusing to start"；
				// 画像判定失败 ⇒ "invalid bank security profile env"（与既有各闸同款）。
				if !strings.Contains(err.Error(), "refusing to start") &&
					!strings.Contains(err.Error(), "invalid bank security profile env") {
					t.Fatalf("error text %q does not state the refusal", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("expected start allowed, got %v", err)
			}
		})
	}
}

// Q4-b ⑭（12 小时内修订审计 F3-2）：Bank 画像下插件注册表装配失败
// ⇒ 拒绝启动（fail-closed）；default 画像零变更（仍走 legacy 回落）。
func TestBankPluginRegistryStartupError(t *testing.T) {
	registryErr := errors.New("redis dial failed")
	cases := []struct {
		name    string
		vals    map[string]string
		err     error
		wantErr bool
	}{
		{"default profile, registry failed → start allowed", map[string]string{}, registryErr, false},
		{"default profile, registry ok → start allowed", map[string]string{}, nil, false},
		{"bank global, registry ok → start allowed", map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, nil, false},
		{"bank global, registry failed → refuse start", map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "true"}, registryErr, true},
		{"bank per-tenant, registry failed → refuse start", map[string]string{"LLM_GATEWAY_BANK_SECURITY_TENANTS": "bank-a"}, registryErr, true},
		{"malformed bank switch → refuse start", map[string]string{"LLM_GATEWAY_BANK_SECURITY_PROFILE": "not-a-bool"}, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := bankPluginRegistryStartupError(bankGuardLookup(c.vals), c.err)
			if c.wantErr {
				if err == nil {
					t.Fatal("expected a startup refusal, got nil")
				}
				// 两种合法拒绝口径：能力缺席 ⇒ "refusing to start"；
				// 画像判定失败 ⇒ "invalid bank security profile env"（与既有各闸同款）。
				if !strings.Contains(err.Error(), "refusing to start") &&
					!strings.Contains(err.Error(), "invalid bank security profile env") {
					t.Fatalf("error text %q does not state the refusal", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("expected start allowed, got %v", err)
			}
		})
	}
}
