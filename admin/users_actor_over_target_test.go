package admin

// 操作对象层级闸（ValidateActorOverTarget，2026-12-04 审计轮）的判据测试。
//
// 审计实锤的漏洞（修复前可复现）：
//   tenant_admin（default 租户）对同租户的 super_admin 账号发
//   PUT /api/users/{id} {"role":"user"} ⇒ 修复前**放行**（授予闸只判
//   新角色 user < tenant_admin，没人看「目标账号当前是上级」）⇒
//   tenant_admin 降级了上级。同族越权面还有：禁用/重置密码/删除。
//
// 量具：矩阵钉闸本身 + 三条写路径（updateUser/deleteUser/resetUserPassword）
// 的 pgxmock 逐条钉「SQL 形状 + 403 文案 + 不落库」。

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

func TestValidateActorOverTarget_Matrix(t *testing.T) {
	cases := []struct {
		name     string
		actor    string
		target   string
		wantErr  bool
		errParts string
	}{
		{name: "super_admin 可操作任何账号", actor: RoleSuperAdmin, target: RoleSuperAdmin},
		{name: "super_admin 可操作 user", actor: RoleSuperAdmin, target: RoleUser},
		{name: "tenant_admin 可操作 user", actor: RoleTenantAdmin, target: RoleUser},
		// 修复前的漏洞面：同/上级账号一律不可操作。
		{name: "tenant_admin 不可操作同级 tenant_admin", actor: RoleTenantAdmin, target: RoleTenantAdmin, wantErr: true, errParts: "at or above your own level"},
		{name: "tenant_admin 不可操作上级 super_admin（降级上级=越权）", actor: RoleTenantAdmin, target: RoleSuperAdmin, wantErr: true, errParts: "at or above your own level"},
		{name: "actor 未知角色被拒", actor: "wizard", target: RoleUser, wantErr: true, errParts: "not on the grant chain"},
		// super_admin 分支先行短路（不受限）⇒ target 形态校验只对非 super actor 生效。
		{name: "tenant_admin 对未知 target 角色被拒", actor: RoleTenantAdmin, target: "channel", wantErr: true, errParts: "not on the grant chain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateActorOverTarget(tc.actor, tc.target)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际 nil（actor=%s target=%s）", tc.actor, tc.target)
				}
				if !strings.Contains(err.Error(), tc.errParts) {
					t.Fatalf("错误文案不含 %q，实际 %q", tc.errParts, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("期望通过，实际报错：%v", err)
			}
		})
	}
}

func tenantAdminRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = SetAuthContext(req, &AuthContext{
		UserID: 7, TenantID: DefaultTenantCode, Username: "[REDACTED:account]", Role: RoleTenantAdmin, IsJWT: true,
	})
	return req
}

// 修复前漏洞的回归判据：tenant_admin 降级同租户 super_admin ⇒ 403，不落库。
func TestUpdateUser_TenantAdminCannotDemoteSuperAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(49).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleSuperAdmin, []string{}))
	// ★ 没有任何 ExpectExec ⇒ 若代码真的写了库，pgxmock 会红。

	req := tenantAdminRequest(http.MethodPut, "/api/users/49", `{"role":"user"}`)
	rec := httptest.NewRecorder()

	h.updateUser(rec, req, 49)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "at or above your own level") {
		t.Fatalf("错误文案不对：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足（说明多写了库）：%v", err)
	}
}

// 同级面：tenant_admin 禁用另一个 tenant_admin ⇒ 403（不落库）。
func TestUpdateUser_TenantAdminCannotDisablePeer(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(50).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleTenantAdmin, []string{}))

	req := tenantAdminRequest(http.MethodPut, "/api/users/50", `{"enabled":false}`)
	rec := httptest.NewRecorder()

	h.updateUser(rec, req, 50)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// 删除面：tenant_admin 删同租户 super_admin ⇒ 403。
func TestDeleteUser_TenantAdminCannotDeleteSuperAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(49).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleSuperAdmin, []string{}))

	req := tenantAdminRequest(http.MethodDelete, "/api/users/49", "")
	rec := httptest.NewRecorder()

	h.deleteUser(rec, req, 49)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足（说明多写了库）：%v", err)
	}
}

// 密码面：tenant_admin 重置同租户 super_admin 密码 ⇒ 403。
func TestResetUserPassword_TenantAdminCannotResetSuperAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(49).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleSuperAdmin, []string{}))

	req := tenantAdminRequest(http.MethodPut, "/api/users/49/password", `{"password":"[REDACTED:secret]"}`)
	rec := httptest.NewRecorder()

	h.resetUserPassword(rec, req, 49)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// 正路：tenant_admin 操作自己租户的 user 仍然通（闸不误伤下级操作）。
func TestUpdateUser_TenantAdminCanStillManageUser(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(60).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow("chenb", RoleUser, []string{}))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users SET enabled = $1, updated_at = now() WHERE id = $2 RETURNING`)).
		WithArgs(false, 60).
		WillReturnRows(pgxmock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "last_login_at", "created_at", "org_id",
		}).AddRow(60, "chenb", "worker", "", "", RoleUser, []string{RoleUser}, false, false, nil, time.Now(), nil))

	req := httptest.NewRequest(http.MethodPut, "/api/users/60", strings.NewReader(`{"enabled":false}`))
	req = SetAuthContext(req, &AuthContext{
		UserID: 7, TenantID: "chenb", Username: "[REDACTED:account]", Role: RoleTenantAdmin, IsJWT: true,
	})
	rec := httptest.NewRecorder()

	h.updateUser(rec, req, 60)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}
