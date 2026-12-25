package admin

// 角色授予层级链（2026-12-02 用户综合信息轮，owner 诉求②）的判据测试。
//
// 需求原话：「检查用户的变更角色功能，原则上是受到当前角色的能力，它只能给
// 用户授与它之下的角色，如系统管理员->租户管理->组织主管->用户」。
//
// 平台角色闭集只有三档（super_admin / tenant_admin / user），判据钉两条：
//   ① 纯口径：ValidateRoleGrant 矩阵 —— 同级不可授、越级不可授、下级可授；
//   ② 写路径：tenant_admin 建号只能造 user（同级 tenant_admin 被拒）；
//     super_admin 建号不可再造 super_admin；
//     tenant_admin 变更他人角色只能授 user。
// 量具与 users_role_rules_test.go 同款：pgxmock 钉 SQL 与参数，绕过路径
// （少校/多校/写错列）都会让本文件红。

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

func TestValidateRoleGrant_Matrix(t *testing.T) {
	cases := []struct {
		name     string
		actor    string
		target   string
		wantErr  bool
		errParts string
	}{
		// super_admin：可授两级下级。
		{name: "super_admin 可授 tenant_admin", actor: RoleSuperAdmin, target: RoleTenantAdmin},
		{name: "super_admin 可授 user", actor: RoleSuperAdmin, target: RoleUser},
		// super_admin：同级不可授（横向扩权）。
		{name: "super_admin 不可授同级 super_admin", actor: RoleSuperAdmin, target: RoleSuperAdmin, wantErr: true, errParts: "at or above your own level"},
		// tenant_admin：只可授 user。
		{name: "tenant_admin 可授 user", actor: RoleTenantAdmin, target: RoleUser},
		{name: "tenant_admin 不可授同级 tenant_admin", actor: RoleTenantAdmin, target: RoleTenantAdmin, wantErr: true, errParts: "at or above your own level"},
		{name: "tenant_admin 不可授 super_admin", actor: RoleTenantAdmin, target: RoleSuperAdmin, wantErr: true, errParts: "at or above your own level"},
		// org_admin（2026-12-23 权限层级）：只可授 user；不可授同级/上级。
		{name: "org_admin 可授 user", actor: RoleOrgAdmin, target: RoleUser},
		{name: "org_admin 不可授同级 org_admin", actor: RoleOrgAdmin, target: RoleOrgAdmin, wantErr: true, errParts: "at or above your own level"},
		{name: "org_admin 不可授 tenant_admin", actor: RoleOrgAdmin, target: RoleTenantAdmin, wantErr: true, errParts: "at or above your own level"},
		// 普通用户：在链上但任何目标都 ≥ 自己 ⇒ 同样被层级闸拒绝
		//（user 建号/变更角色本来就被 requireUserManager 挡在门外，这里是双保险）。
		{name: "user 不可授任何角色", actor: RoleUser, target: RoleUser, wantErr: true, errParts: "at or above your own level"},
		{name: "actor 未知角色被拒", actor: "wizard", target: RoleUser, wantErr: true, errParts: "not on the grant chain"},
		{name: "target 闭集外被拒", actor: RoleSuperAdmin, target: "channel", wantErr: true, errParts: "role must be one of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRoleGrant(tc.actor, tc.target)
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

func TestGrantableRolesForActor(t *testing.T) {
	// T-04（2026-12-25）：super_admin 可授集新增 content_auditor / ops_readonly
	// （仅 super_admin 可授；tenant_admin/org_admin 的可授集不变）。
	if got := grantableRolesForActor(RoleSuperAdmin); len(got) != 5 ||
		got[0] != RoleTenantAdmin || got[1] != RoleOrgAdmin ||
		got[2] != RoleContentAuditor || got[3] != RoleOpsReadonly || got[4] != RoleUser {
		t.Fatalf("super_admin 可授集不对：%v", got)
	}
	if got := grantableRolesForActor(RoleTenantAdmin); len(got) != 2 || got[0] != RoleOrgAdmin || got[1] != RoleUser {
		t.Fatalf("tenant_admin 可授集不对：%v", got)
	}
	if got := grantableRolesForActor(RoleOrgAdmin); len(got) != 1 || got[0] != RoleUser {
		t.Fatalf("org_admin 可授集不对：%v", got)
	}
	if got := grantableRolesForActor(RoleUser); len(got) != 0 {
		t.Fatalf("user 不应有可授集：%v", got)
	}
}

// tenant_admin 建号造同级 tenant_admin ⇒ 403，且**不落库**。
func TestCreateUser_TenantAdminCannotGrantPeerTenantAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM tenants WHERE code = $1`)).
		WithArgs("chenb").
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))
	// ★ 没有任何 ExpectExec ⇒ 若代码真的写了库，pgxmock 会红。

	req := httptest.NewRequest(http.MethodPost, "/api/users",
		strings.NewReader(`{"username":"[REDACTED:account:1]","password":"Grant#Chain2026","tenant_id":"chenb","role":"tenant_admin"}`))
	req = SetAuthContext(req, &AuthContext{
		UserID: 7, TenantID: "chenb", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	rec := httptest.NewRecorder()

	h.createUser(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "at or above your own level") {
		t.Fatalf("错误文案不对：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足（说明多查了库）：%v", err)
	}
}

// super_admin 建号造同级 super_admin ⇒ 403（层级链收口；此前只挡租户不变量）。
func TestCreateUser_SuperAdminCannotGrantPeerSuperAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM tenants WHERE code = $1`)).
		WithArgs(DefaultTenantCode).
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"[REDACTED:account:2]","password":"Grant#Chain2026","tenant_id":"default","role":"super_admin"}`)
	rec := httptest.NewRecorder()

	h.createUser(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "at or above your own level") {
		t.Fatalf("错误文案不对：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// super_admin 建号造 user ⇒ 201（下级可授的正路必须仍通）。
func TestCreateUser_SuperAdminGrantsUser(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM tenants WHERE code = $1`)).
		WithArgs("chenb").
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))
	// 2026-12-16：建用户前按需确保默认组织存在（缺口 §8）。
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM organizations`)).
		WithArgs("chenb").
		WillReturnRows(mock.NewRows([]string{"id"}).AddRow(5))
	// 2026-12-16 复审修复（中-6）：已有默认组织时也无条件确保 org_credit_wallets 存在。
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO org_credit_wallets`)).
		WithArgs(5, "chenb").
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO users`)).
		WithArgs("chenb", "worker", pgxmock.AnyArg(), "", "", RoleUser, []string{RoleUser}).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "created_at",
		}).AddRow(90, "chenb", "worker", "", "", RoleUser, []string{RoleUser}, true, true, time.Now()))

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"worker","password":"Grant#Chain2026","tenant_id":"chenb","role":"user"}`)
	rec := httptest.NewRecorder()

	h.createUser(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("期望 201，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// tenant_admin 变更他人角色为同级 tenant_admin ⇒ 403（层级链在写路径生效）。
func TestUpdateUser_TenantAdminCannotSetPeerTenantAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(77).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow("chenb", RoleUser, []string{}))

	req := httptest.NewRequest(http.MethodPut, "/api/users/77", strings.NewReader(`{"role":"tenant_admin"}`))
	req = SetAuthContext(req, &AuthContext{
		UserID: 7, TenantID: "chenb", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	rec := httptest.NewRecorder()

	h.updateUser(rec, req, 77)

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

// super_admin 把 default 租户的 user 升为 tenant_admin ⇒ 200（正路）。
func TestUpdateUser_SuperAdminPromotesToTenantAdmin(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleUser, []string{}))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users SET role = $1, updated_at = now() WHERE id = $2 RETURNING`)).
		WithArgs(RoleTenantAdmin, 42).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "last_login_at", "created_at", "org_id",
		}).AddRow(42, DefaultTenantCode, "worker", "", "", RoleTenantAdmin, []string{RoleTenantAdmin}, true, false, nil, time.Now(), nil))

	req := superAdminRequest(http.MethodPut, "/api/users/42", `{"role":"tenant_admin"}`)
	rec := httptest.NewRecorder()

	h.updateUser(rec, req, 42)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}
