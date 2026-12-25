package admin

// ★ 2026-12-24 12h 修订审计 FIX-1 的回归测试（★ P0 授权绕过 ★）。
//
// ★ 被钉住的不变量 ★：
//
//	① 授权判定的 actor 角色恒取「有效角色集里的最高层级角色」
//	   （AuthContext.EffectiveTopRole）⇒ 多角色账号（主角色 user ＋ 次角色
//	   org_admin/tenant_admin）不再让 actorGrantRole 返回 ""；
//	② 用户级写路径的准入闸 fail-closed：不在授予链上的身份一律 403，
//	   绝不「靠 actorRole 为空跳过作用域闸」；
//	③ 多角色账号在 deleteUser / resetUserPassword 上**不得**跨租户生效。
//
// ★ 负控价值 ★：①③ 两条在修复前会红 —— 修复前 actorGrantRole 取主角色 ⇒
// 返回 "" ⇒ 作用域闸整段被跳过 ⇒ deleteUser 直接对任意租户任意 id 执行
// DELETE（测试里没有 DELETE 期望 ⇒ pgxmock 报错 ⇒ 响应变 500 而非 403）。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

// TestEffectiveTopRole：有效角色集 → 最高层级角色的唯一真源。
func TestEffectiveTopRole(t *testing.T) {
	cases := []struct {
		name string
		auth *AuthContext
		want string
	}{
		{name: "nil 身份", auth: nil, want: ""},
		{name: "legacy 单值 super_admin", auth: &AuthContext{Role: RoleSuperAdmin}, want: RoleSuperAdmin},
		{name: "legacy 单值 tenant_admin", auth: &AuthContext{Role: RoleTenantAdmin}, want: RoleTenantAdmin},
		{name: "legacy 单值 user", auth: &AuthContext{Role: RoleUser}, want: RoleUser},
		{
			name: "多角色 主角色 user ＋ 次角色 org_admin ⇒ 取 org_admin",
			auth: &AuthContext{Role: RoleUser, Roles: []string{RoleUser, RoleOrgAdmin}},
			want: RoleOrgAdmin,
		},
		{
			name: "多角色 主角色 user ＋ 次角色 tenant_admin ⇒ 取 tenant_admin",
			auth: &AuthContext{Role: RoleUser, Roles: []string{RoleUser, RoleTenantAdmin}},
			want: RoleTenantAdmin,
		},
		{
			name: "多角色 含 super_admin ⇒ 取 super_admin",
			auth: &AuthContext{Role: RoleUser, Roles: []string{RoleUser, RoleSuperAdmin}},
			want: RoleSuperAdmin,
		},
		{
			name: "非授予链角色（channel）不参与层级",
			auth: &AuthContext{Role: RoleUser, Roles: []string{RoleUser, "channel"}},
			want: RoleUser,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.auth.EffectiveTopRole(); got != tc.want {
				t.Fatalf("EffectiveTopRole() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestActorGrantRoleUsesEffectiveRoleSet：actorGrantRole 恒按有效角色集判。
func TestActorGrantRoleUsesEffectiveRoleSet(t *testing.T) {
	multi := httptest.NewRequest(http.MethodDelete, "/api/admin/users/1", nil)
	multi = multi.WithContext(context.WithValue(multi.Context(), authContextKey{}, &AuthContext{
		Username: "multi", TenantID: "tenant-a", Role: RoleUser, Roles: []string{RoleUser, RoleOrgAdmin},
	}))
	if got := actorGrantRole(multi); got != RoleOrgAdmin {
		t.Fatalf("actorGrantRole(multi-role org_admin) = %q, want %q", got, RoleOrgAdmin)
	}

	plain := httptest.NewRequest(http.MethodDelete, "/api/admin/users/1", nil)
	plain = plain.WithContext(context.WithValue(plain.Context(), authContextKey{}, &AuthContext{
		Username: "plain", TenantID: "tenant-a", Role: RoleUser, Roles: []string{RoleUser},
	}))
	if got := actorGrantRole(plain); got != "" {
		t.Fatalf("actorGrantRole(plain user) = %q, want %q", got, "")
	}
}

// TestRequireUserScopeRoleFailsClosed：准入闸 fail-closed。
func TestRequireUserScopeRoleFailsClosed(t *testing.T) {
	// 不在授予链上的身份（主角色 user ＋ channel）⇒ 403。
	plain := httptest.NewRequest(http.MethodDelete, "/api/admin/users/1", nil)
	plain = plain.WithContext(context.WithValue(plain.Context(), authContextKey{}, &AuthContext{
		Username: "plain", TenantID: "tenant-a", Role: RoleUser, Roles: []string{RoleUser, "channel"},
	}))
	w := httptest.NewRecorder()
	if requireUserScopeRole(w, plain, actorGrantRole(plain)) {
		t.Fatal("requireUserScopeRole must deny a principal that is not on the grant chain")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}

	// 多角色账号（有效角色 org_admin）⇒ 放行给后续作用域校验。
	multi := httptest.NewRequest(http.MethodDelete, "/api/admin/users/1", nil)
	multi = multi.WithContext(context.WithValue(multi.Context(), authContextKey{}, &AuthContext{
		Username: "multi", TenantID: "tenant-a", Role: RoleUser, Roles: []string{RoleUser, RoleOrgAdmin},
	}))
	w2 := httptest.NewRecorder()
	if !requireUserScopeRole(w2, multi, actorGrantRole(multi)) {
		t.Fatalf("requireUserScopeRole must admit an effective org_admin, body=%s", w2.Body.String())
	}
}

// TestDeleteUserMultiRoleActorCannotCrossTenant：P0 回归 —— 多角色账号
// 跨租户删号必须 403，且**不得**发出 DELETE。
func TestDeleteUserMultiRoleActorCannotCrossTenant(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	h := &Handler{}
	h.usersDB = mock

	// 作用域闸先查目标账号的租户与角色（修复后走到这里）。
	mock.ExpectQuery("SELECT tenant_id, role, roles FROM users WHERE id = \\$1").
		WithArgs(9).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow("tenant-b", RoleUser, []string{}))
	// ★ 刻意不给 DELETE 期望：若作用域闸被跳过而真的发出 DELETE ⇒ pgxmock 报错。

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/users/9", nil)
	req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
		UserID: 42, Username: "multi", TenantID: "tenant-a", Role: RoleUser,
		Roles: []string{RoleUser, RoleOrgAdmin},
	}))
	w := httptest.NewRecorder()

	h.deleteUser(w, req, 9)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s, want 403 (cross-tenant delete must be blocked)", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestResetUserPasswordMultiRoleActorCannotCrossTenant：P0 回归 —— 多角色账号
// 跨租户重置口令（⇒ 接管）必须 403。
func TestResetUserPasswordMultiRoleActorCannotCrossTenant(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	h := &Handler{}
	h.usersDB = mock

	mock.ExpectQuery("SELECT tenant_id, role, roles FROM users WHERE id = \\$1").
		WithArgs(9).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow("tenant-b", RoleUser, []string{}))

	req := httptest.NewRequest(http.MethodPost, "/api/admin/users/9/reset-password", nil)
	req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
		UserID: 42, Username: "multi", TenantID: "tenant-a", Role: RoleUser,
		Roles: []string{RoleUser, RoleOrgAdmin},
	}))
	w := httptest.NewRecorder()

	h.resetUserPassword(w, req, 9)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s, want 403 (cross-tenant password reset must be blocked)", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}
