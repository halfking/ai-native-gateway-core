package admin

import (
	"os"
	"strings"
	"testing"
)

// ─────────────────────────────────────────────────────────────────────────
// ★ 2026-12-09 12h 审计轮新增：★ P0 认证绕过 + P1 保留谓词误杀的回归钉测 ★
// ─────────────────────────────────────────────────────────────────────────

// TestLegacyAdminCredentialsMatch_EmptyPasswordCannotBypass 钉住 P0 认证绕过。
//
// ★ 缺陷原文 ★：★ getAdminPassword() 未配置时返回 ""，★ 而判定式是
//
//	subtle.ConstantTimeCompare([]byte(req.Password), []byte(getAdminPassword()))
//
// ★ ⇒ ConstantTimeCompare("", "") 返回 **1**（长度相同 0==0、异或和为 0）
//
//	⇒ ★ 提交 {"username":"admin","password":""} 可通过 legacy admin 校验 ★★。
//
// ★ 本测试把「空口令」与「未配置」两种情形分别钉住 ★。
func TestLegacyAdminCredentialsMatch_EmptyPasswordCannotBypass(t *testing.T) {
	orig, had := os.LookupEnv("LLM_GATEWAY_ADMIN_PASSWORD")
	defer func() {
		if had {
			os.Setenv("LLM_GATEWAY_ADMIN_PASSWORD", orig)
		} else {
			os.Unsetenv("LLM_GATEWAY_ADMIN_PASSWORD")
		}
	}()

	// 情形 1：未配置密码 ⇒ 任何口令都不得通过（含空口令）。
	os.Unsetenv("LLM_GATEWAY_ADMIN_PASSWORD")
	if legacyAdminCredentialsMatch("admin", "") {
		t.Error("SECURITY: empty password bypassed legacy admin auth while LLM_GATEWAY_ADMIN_PASSWORD was unset")
	}
	if legacyAdminCredentialsMatch("admin", "anything") {
		t.Error("SECURITY: any password accepted while LLM_GATEWAY_ADMIN_PASSWORD was unset")
	}

	// 情形 2：已配置密码 ⇒ 空口令仍不得通过。
	os.Setenv("LLM_GATEWAY_ADMIN_PASSWORD", "s3cret-pass")
	if legacyAdminCredentialsMatch("admin", "") {
		t.Error("SECURITY: empty password accepted even though a password is configured")
	}

	// 情形 3：已配置密码 + 正确口令 ⇒ 仍须通过（防止把门焊死）。
	if !legacyAdminCredentialsMatch("admin", "s3cret-pass") {
		t.Error("regression: correct legacy admin credentials were rejected")
	}

	// 情形 4：用户名不是 admin ⇒ 恒否。
	if legacyAdminCredentialsMatch("root", "s3cret-pass") {
		t.Error("SECURITY: non-admin username accepted on legacy path")
	}
}

// TestIsValidWhereClause_AcceptsRepositoryKeepPredicates 钉住 P1 误杀。
//
// ★ 缺陷原文 ★：★ 第一版用 strings.Contains 对整句做关键字子串匹配 ⇒
//
//	★ 「created_at」含 "CREATE"、「deleted_at」含 "DELETE" ⇒ ★ 误杀 ★★。
//
// ★ 同时字符集漏了单引号 ⇒ ★ 仓内两条真实保留谓词
//
//	（role = 'super_admin' …、code = 'default' …）被判非法 ★★。
//
// ★ 本测试直接用**仓内真实保留谓词**做判据 ★：★ 它们是常量，不是构造出来的 ★。
func TestIsValidWhereClause_AcceptsRepositoryKeepPredicates(t *testing.T) {
	cases := []struct {
		name  string
		where string
	}{
		{"api_keys keep", "is_system = true"},
		{"users keep", "role = 'super_admin' OR username = $1"},
		{"tenants keep", "code = 'default' OR code = $1"},
		{"created_at column (contains CREATE)", "created_at > now()"},
		{"deleted_at column (contains DELETE)", "deleted_at IS NULL"},
		{"updated_at column (contains UPDATE)", "updated_at <= now()"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !isValidWhereClause(tc.where) {
				t.Errorf("keep-predicate %q was wrongly rejected (would silently drop the table from the reset plan)", tc.where)
			}
		})
	}
}

// TestIsValidWhereClause_RejectsInjection 钉住 P1 的「拦得住」那一半。
func TestIsValidWhereClause_RejectsInjection(t *testing.T) {
	cases := []struct {
		name  string
		where string
	}{
		{"statement terminator", "1=1; DROP TABLE users"},
		{"line comment", "1=1 -- x"},
		{"block comment", "1=1 /* x */"},
		{"drop keyword", "true) OR (DROP TABLE users"},
		{"union keyword", "1=1 UNION SELECT 1"},
		{"empty", "   "},
		{"unbalanced quote", "role = 'super_admin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if isValidWhereClause(tc.where) {
				t.Errorf("injection-shaped clause %q was wrongly accepted", tc.where)
			}
		})
	}
}

// TestBuildDataInitPlan_FailsLoudlyOnInvalidKeepPredicate 钉住「保留谓词
// 校验不过 ⇒ 整份计划报错中止」，而不是静默把表从计划里剔除。
//
// ★ 静默剔除的后果 ★：★ 用户点了「重置 users 类别」，★ 计划里却没有 users
//
//	⇒ ★ 重置静默不完整、★ 且界面上看不到任何报错 ★★。
func TestBuildDataInitPlan_FailsLoudlyOnInvalidKeepPredicate(t *testing.T) {
	orig := dataInitCategories
	defer func() { dataInitCategories = orig }()

	// 注入一条**非法**保留谓词（模拟仓内常量被写坏）。
	for i := range dataInitCategories {
		for j := range dataInitCategories[i].Tables {
			if dataInitCategories[i].Tables[j].Name == "users" {
				dataInitCategories[i].Tables[j].Keep = func(dataInitActor) dataInitKeepSpec {
					return dataInitKeepSpec{Where: "1=1; DROP TABLE users"}
				}
			}
		}
	}

	p, err := buildDataInitPlan([]string{"users"}, dataInitTestActor())
	if err == nil {
		t.Fatalf("expected plan build to fail loudly, got plan with %d deletes", len(p.Deletes))
	}
	if !strings.Contains(err.Error(), "keep-predicate") {
		t.Errorf("error should name the offending keep-predicate, got: %v", err)
	}
}
