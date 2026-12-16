package casdoor

import (
	"testing"
	"time"
)

// ── 判据①：★ 角色映射必须落在网关的平台角色闭集内 ★ ────────────────────
//
// ★ 背景（2026-12-16 Casdoor 分支审计轮）：★ 原实现把 Casdoor 的 IsAdmin
// ★ 映射成 role="admin" ⇒ ⇒ 但网关闭集是 {super_admin, tenant_admin, user}
// ★ （admin/users.go:95 `assignableRoles`）⇒ ⇒ "admin" 不在闭集内 ⇒ ⇒
// ★ 管理员态被静默降级。
// ⇒ ⇒ 本门钉住「★ 闭集内 ★」＋「★ 绝不产出 super_admin ★」。
func TestMapUserRoleStaysInGatewayClosedSet(t *testing.T) {
	closedSet := map[string]bool{
		"super_admin":  true,
		"tenant_admin": true,
		"user":         true,
	}

	cases := []struct {
		name   string
		user   User
		expect string
	}{
		{
			name:   "普通用户 ⇒ user",
			user:   User{Owner: "built-in", Name: "alice", IsAdmin: false},
			expect: RoleUser,
		},
		{
			name:   "组织管理员 ⇒ tenant_admin（不是 admin、不是 super_admin）",
			user:   User{Owner: "built-in", Name: "admin", IsAdmin: true},
			expect: RoleTenantAdmin,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MapUserToUserFields(tc.user, "built-in").Role
			if got != tc.expect {
				t.Fatalf("role = %q，期望 %q", got, tc.expect)
			}
			if !closedSet[got] {
				t.Fatalf("★ role %q 不在网关角色闭集内 ⇒ ⇒ 门红（闭集 = super_admin/tenant_admin/user）", got)
			}
		})
	}
}

// ── 判据②：★ 绝不产出 super_admin ★ ─────────────────────────────────
//
// ★ super_admin 是**平台级**身份、且只允许落在 default 租户
// （admin/users.go:116 `roleAllowedInTenant`）⇒ ⇒ 由 Casdoor 的组织管理员位
// 直接派生 super_admin 会**突破租户边界**。
func TestMapUserNeverProducesSuperAdmin(t *testing.T) {
	for _, org := range []string{"built-in", "default", "acme"} {
		u := User{Owner: org, Name: "root", IsAdmin: true}
		got := MapUserToUserFields(u, org).Role
		if got == "super_admin" {
			t.Fatalf("★ Casdoor 组织管理员被映射成 super_admin（org=%s）⇒ ⇒ 突破租户边界 ⇒ ⇒ 门红", org)
		}
	}
}

// ── 判据③：★ 禁用用户的状态必须落 forbidden ★ ─────────────────────────
func TestMapUserForbiddenStatus(t *testing.T) {
	u := User{Owner: "built-in", Name: "bob", IsForbidden: true}
	got := MapUserToUserFields(u, "built-in").Status
	if got != "forbidden" {
		t.Fatalf("★ status = %q，期望 forbidden", got)
	}
}

// ── 判据④：★ 组织 → 租户映射的基本口径 ★ ────────────────────────────
func TestMapOrganizationToTenantFields(t *testing.T) {
	org := Organization{
		Owner:       "admin",
		Name:        "acme",
		DisplayName: "Acme Corp",
		CreatedTime: "2026-12-01T02:03:04Z",
		Tags:        []string{"tag-one", "tag-two"},
	}
	got := MapOrganizationToTenantFields(org)

	if got.TenantID != "acme" {
		t.Errorf("TenantID = %q，期望 acme", got.TenantID)
	}
	if got.DisplayName != "Acme Corp" {
		t.Errorf("DisplayName = %q，期望 Acme Corp", got.DisplayName)
	}
	if got.Description != "tag-one" {
		t.Errorf("Description = %q，期望 tag-one（取首个 tag）", got.Description)
	}
	if got.Status != "active" {
		t.Errorf("Status = %q，期望 active", got.Status)
	}
	if got.CreatedAt.IsZero() {
		t.Errorf("CreatedAt 解析失败（CreatedTime=%q）", org.CreatedTime)
	}
}

// ── 判据⑤：★ DisplayName 缺省时回落组织名 ★ ─────────────────────────
func TestMapOrganizationDisplayNameFallback(t *testing.T) {
	got := MapOrganizationToTenantFields(Organization{Name: "acme"})
	if got.DisplayName != "acme" {
		t.Fatalf("★ DisplayName = %q，期望回落成 acme", got.DisplayName)
	}
}

// ── 判据⑥：★ 时间解析：三种格式都要认，坏格式落零值而不是 panic ★ ────
func TestParseTime(t *testing.T) {
	want := time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC)

	for _, s := range []string{
		"2026-12-01T02:03:04Z",
		"2026-12-01T02:03:04+00:00",
		"2026-12-01T02:03:04",
	} {
		got := ParseTime(s)
		if got.IsZero() {
			t.Errorf("★ ParseTime(%q) 解析失败", s)
			continue
		}
		if !got.Equal(want) {
			t.Errorf("ParseTime(%q) = %v，期望 %v", s, got.UTC(), want)
		}
	}

	if got := ParseTime(""); !got.IsZero() {
		t.Errorf("★ ParseTime(\"\") = %v，期望零值", got)
	}
	if got := ParseTime("not-a-time"); !got.IsZero() {
		t.Errorf("★ ParseTime(\"not-a-time\") = %v，期望零值（不是 panic、不是杂值）", got)
	}
}
