package roles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssignableClosedSet(t *testing.T) {
	want := []string{SuperAdmin, TenantAdmin, OrgAdmin, User, OpsReadonly, ContentAuditor}
	set := AssignableSet()
	if len(set) != len(want) {
		t.Fatalf("闭集大小 = %d，期望 %d：%v", len(set), len(want), set)
	}
	for _, r := range want {
		if !set[r] || !Assignable(r) {
			t.Fatalf("角色 %q 应在闭集内（set=%v Assignable=%v）", r, set[r], Assignable(r))
		}
	}
	// 精确匹配，不做 trim / 大小写归一；admin_key 是机器凭据档不并入闭集。
	for _, bad := range []string{"", "admin_key", "admin", "Admin", " super_admin", "super_admin ", "channel", "unknown"} {
		if set[bad] || Assignable(bad) {
			t.Fatalf("闭集之外的 %q 不应被接受", bad)
		}
	}
}

func TestAssignableSetCopyIsolation(t *testing.T) {
	a := AssignableSet()
	a["hacked"] = true
	delete(a, User)
	b := AssignableSet()
	if b["hacked"] || !b[User] {
		t.Fatalf("修改返回值污染了后续调用：%v", b)
	}
}

func TestLevels(t *testing.T) {
	want := map[string]int{User: 1, OrgAdmin: 2, TenantAdmin: 3, SuperAdmin: 4}
	lv := Levels()
	if len(lv) != len(want) {
		t.Fatalf("层级链应恰含 %d 个角色，实际 %v", len(want), lv)
	}
	for r, l := range want {
		if lv[r] != l {
			t.Fatalf("角色 %q 层级 = %d，期望 %d", r, lv[r], l)
		}
	}
	// 非链上角色缺席 ⇒ 取值为 0（admin 侧多处 roleLevel[x]==0 判据依赖此语义）。
	for _, off := range []string{OpsReadonly, ContentAuditor, "admin_key", "unknown", ""} {
		if v, ok := lv[off]; ok || v != 0 {
			t.Fatalf("非链上角色 %q 不应出现在层级链（got %d, ok=%v）", off, v, ok)
		}
	}
	lv[User] = 99
	if Levels()[User] != 1 {
		t.Fatalf("修改返回值污染了层级链真源")
	}
}

func TestExemptFromGrantChain(t *testing.T) {
	for _, r := range []string{OpsReadonly, ContentAuditor} {
		if !ExemptFromGrantChain(r) {
			t.Fatalf("%q 应豁免授予链", r)
		}
	}
	for _, r := range []string{SuperAdmin, TenantAdmin, OrgAdmin, User, "admin_key", "", "unknown"} {
		if ExemptFromGrantChain(r) {
			t.Fatalf("%q 不应豁免授予链", r)
		}
	}
}

func TestOptionsForTenant(t *testing.T) {
	const defCode = "default"
	wantDef := []string{SuperAdmin, TenantAdmin, OrgAdmin, ContentAuditor, OpsReadonly, User}
	wantOther := []string{TenantAdmin, OrgAdmin, ContentAuditor, OpsReadonly, User}

	got := OptionsForTenant(defCode, defCode)
	if strings.Join(got, ",") != strings.Join(wantDef, ",") {
		t.Fatalf("default 租户选项的顺序/内容不对：%v", got)
	}
	for _, tenant := range []string{"chenb", "hansi", "acme", "kevin", "Default", "default2"} {
		o := OptionsForTenant(tenant, defCode)
		if strings.Join(o, ",") != strings.Join(wantOther, ",") {
			t.Fatalf("非 default 租户 %q 的选项不对：%v", tenant, o)
		}
	}
	// 返回值彼此独立，改一份不影响下一次调用。
	first := OptionsForTenant(defCode, defCode)
	first[0] = "hacked"
	if OptionsForTenant(defCode, defCode)[0] != SuperAdmin {
		t.Fatalf("OptionsForTenant 返回共享切片，修改会污染真源")
	}
}

func TestCasdoorAliases(t *testing.T) {
	want := map[string]string{
		"admin":           SuperAdmin,
		"super_admin":     SuperAdmin,
		"super-admin":     SuperAdmin,
		"tenant_admin":    TenantAdmin,
		"tenant-admin":    TenantAdmin,
		"org_admin":       OrgAdmin,
		"org-admin":       OrgAdmin,
		"content_auditor": ContentAuditor,
		"content-auditor": ContentAuditor,
		"ops_readonly":    OpsReadonly,
		"ops-readonly":    OpsReadonly,
	}
	got := CasdoorAliases()
	if len(got) != len(want) {
		t.Fatalf("别名表应恰含 %d 项，实际 %d：%v", len(want), len(got), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("别名 %q = %q，期望 %q", k, got[k], v)
		}
	}
	got["admin"] = "hacked"
	if CasdoorAliases()["admin"] != SuperAdmin {
		t.Fatalf("修改返回值污染了别名表真源")
	}
}

func TestCasdoorPriority(t *testing.T) {
	want := []string{SuperAdmin, TenantAdmin, OrgAdmin, ContentAuditor, OpsReadonly}
	got := CasdoorPriority()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("优先级 = %v，期望 %v", got, want)
	}
	got[0] = "hacked"
	if CasdoorPriority()[0] != SuperAdmin {
		t.Fatalf("修改返回值污染了优先级真源")
	}
}

func TestCasdoorRoleForLocal(t *testing.T) {
	cases := map[string]string{
		SuperAdmin:     "admin",
		TenantAdmin:    "tenant_admin",
		OrgAdmin:       "org_admin",
		ContentAuditor: "content_auditor",
		OpsReadonly:    "ops_readonly",
		User:           "",
		"admin_key":    "",
		"admin":        "",
		"":             "",
		"unknown":      "",
	}
	for in, want := range cases {
		if got := CasdoorRoleForLocal(in); got != want {
			t.Fatalf("CasdoorRoleForLocal(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestCasdoorManagedRoles(t *testing.T) {
	// 逐项快照：与原 user_manager.go 字面量一致（顺序也是写路径语义的一部分）。
	want := []string{"admin", "tenant_admin", "org_admin", "content_auditor", "ops_readonly"}
	got := CasdoorManagedRoles()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("受管角色 = %v，期望 %v", got, want)
	}
	// 与优先级经反向映射自洽：优先级逐项映射即受管角色（测试断言，不驱动生产实现）。
	mapped := make([]string, 0, len(CasdoorPriority()))
	for _, r := range CasdoorPriority() {
		mapped = append(mapped, CasdoorRoleForLocal(r))
	}
	if strings.Join(mapped, ",") != strings.Join(want, ",") {
		t.Fatalf("优先级映射 %v 与受管角色 %v 不一致", mapped, want)
	}
	// 受管角色 → 别名表 → 本地闭集 → 反向映射 往返闭合。
	aliases := CasdoorAliases()
	for _, m := range got {
		local, ok := aliases[m]
		if !ok {
			t.Fatalf("受管角色 %q 不在别名表内（目录同步读不回）", m)
		}
		if !Assignable(local) {
			t.Fatalf("受管角色 %q 映射到闭集外角色 %q", m, local)
		}
		if back := CasdoorRoleForLocal(local); back != m {
			t.Fatalf("受管角色往返不闭合：%q → %q → %q", m, local, back)
		}
	}
	// 闭集内每个在 Casdoor 侧有角色的成员都必须被受管列表覆盖（user 除外）。
	for r := range AssignableSet() {
		if r == User {
			if CasdoorRoleForLocal(r) != "" {
				t.Fatalf("user 不应有受管 Casdoor 角色")
			}
			continue
		}
		if CasdoorRoleForLocal(r) == "" {
			t.Fatalf("闭集角色 %q 缺少 Casdoor 反向映射（同步会静默清空成员）", r)
		}
	}
}

// ── 源码合同门：四处使用方必须真的委托 pkg/roles ─────────────────────

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", rel, err)
	}
	return string(b)
}

func TestConsumersDelegateToRolesPackage(t *testing.T) {
	checks := []struct {
		file     string
		mustHave []string
		mustNot  []string
	}{
		{
			file: "admin/users.go",
			mustHave: []string{
				`rolepkg "github.com/kaixuan/llm-gateway-go/pkg/roles"`,
				"RoleSuperAdmin  = rolepkg.SuperAdmin",
				"RoleOpsReadonly    = rolepkg.OpsReadonly",
				"var assignableRoles = rolepkg.AssignableSet()",
				"var roleLevel = rolepkg.Levels()",
				"return rolepkg.ExemptFromGrantChain(role)",
				"return rolepkg.OptionsForTenant(tenantID, DefaultTenantCode)",
			},
			mustNot: []string{
				`RoleSuperAdmin  = "super_admin"`,
				"var assignableRoles = map[string]bool{",
				"var roleLevel = map[string]int{",
			},
		},
		{
			file: "pkg/authplugin/casdoor/directory_sync.go",
			mustHave: []string{
				`rolepkg "github.com/kaixuan/llm-gateway-go/pkg/roles"`,
				"var casdoorRoleAliases = rolepkg.CasdoorAliases()",
				"var casdoorLocalRolePriority = rolepkg.CasdoorPriority()",
			},
			mustNot: []string{
				`"super-admin":     "super_admin"`,
				`"super_admin", "tenant_admin", "org_admin"`,
			},
		},
		{
			file: "pkg/authplugin/casdoor/user_manager.go",
			mustHave: []string{
				`rolepkg "github.com/kaixuan/llm-gateway-go/pkg/roles"`,
				"var casdoorManagedRoles = rolepkg.CasdoorManagedRoles()",
				"return rolepkg.CasdoorRoleForLocal(role)",
			},
			mustNot: []string{
				`var casdoorManagedRoles = []string{"admin"`,
				`case "super_admin":`,
			},
		},
		{
			file: "pkg/identity/verifier.go",
			mustHave: []string{
				`rolepkg "github.com/kaixuan/llm-gateway-go/pkg/roles"`,
				"return rolepkg.Assignable(role)",
			},
			mustNot: []string{
				`case "user", "org_admin", "tenant_admin", "super_admin", "ops_readonly", "content_auditor":`,
			},
		},
	}
	for _, c := range checks {
		src := readRepoFile(t, c.file)
		for _, s := range c.mustHave {
			if !strings.Contains(src, s) {
				t.Errorf("%s 缺少委托片段: %s", c.file, s)
			}
		}
		for _, s := range c.mustNot {
			if strings.Contains(src, s) {
				t.Errorf("%s 仍保留旧字面量（应已委托 pkg/roles）: %s", c.file, s)
			}
		}
	}
}
