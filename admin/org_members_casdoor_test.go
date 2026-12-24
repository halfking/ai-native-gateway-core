package admin

// org_members_casdoor_test.go —— 2026-12-24 审计（B）判据：
//
// 角色权威源是 Casdoor RBAC。组织成员管理（PATCH 设 org_admin / user、
// DELETE 移出时把 org_admin 降级 user）此前只写本地 users.role/roles，
// 目录同步（每 60s 按 Casdoor 角色覆盖本地 role/roles）会把组织管理员设置
// 回滚，且 Casdoor 登录角色取自 Casdoor ⇒ 失权。
//
// 口径（与 users 改角色双写一致）：
//   - 先写 Casdoor（UpdateUser{Role}），成功（或 ErrNotFound = 非 Casdoor 用户）
//     再写本地；
//   - Casdoor 失败 ⇒ 502 且本地不得写（fail-closed）；
//   - 未选中 casdoor user manager（registry nil / native）⇒ 行为与以前一致。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

func casdoorMemberFixture(t *testing.T, um *fakeProviderUserManager) (*Handler, pgxmock.PgxPoolIface) {
	t.Helper()
	h, mock, _ := newOrgsTestFixture(t)
	reg := authplugin.NewRegistry(&authplugin.PluginConfig{
		AuthProvider: "native",
		UserManager:  "casdoor",
	})
	if err := reg.RegisterUserManager(um); err != nil {
		t.Fatalf("RegisterUserManager: %v", err)
	}
	h.registry = reg
	return h, mock
}

func orgMemberOrgLookup(mock pgxmock.PgxPoolIface, orgID int, tenant string, isDefault bool) {
	mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
		WithArgs(orgID).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow(tenant))
	mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\) FROM organizations WHERE id = \$1`).
		WithArgs(orgID).WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "is_default"}).AddRow(tenant, isDefault))
}

func TestOrgMemberRole_SetOrgAdminSyncsCasdoorFirst(t *testing.T) {
	um := &fakeProviderUserManager{}
	h, mock := casdoorMemberFixture(t, um)
	orgMemberOrgLookup(mock, 7, "acme", false)
	mock.ExpectQuery(`SELECT tenant_id, role, org_id FROM users WHERE id = \$1`).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, int32(7)))
	mock.ExpectExec(`UPDATE users SET role = \$1, roles = \$2, updated_at = now\(\) WHERE id = \$3`).
		WithArgs(RoleOrgAdmin, pgxmock.AnyArg(), 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))

	req := SetAuthContext(httptest.NewRequest(http.MethodPatch, "/api/admin/orgs/7/members/42", strings.NewReader(`{"role":"org_admin"}`)), &AuthContext{
		UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	w := httptest.NewRecorder()
	h.handleOrgs(w, req)

	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"role":"org_admin"`) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(um.updateCalls) != 1 {
		t.Fatalf("Casdoor UpdateUser 调用次数 = %d，期望 1", len(um.updateCalls))
	}
	call := um.updateCalls[0]
	if call.id != 42 {
		t.Fatalf("UpdateUser userID = %d，期望 42（本地 users.id）", call.id)
	}
	if call.req == nil || call.req.Role == nil || *call.req.Role != RoleOrgAdmin {
		t.Fatalf("UpdateUser 必须带 Role=org_admin，实际 %+v", call.req)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestOrgMemberRole_SetOrgAdminCasdoorFailureReturns502WithoutLocalWrite(t *testing.T) {
	um := &fakeProviderUserManager{
		updateFn: func(context.Context, int, *authplugin.UpdateUserRequest) (*authplugin.User, error) {
			return nil, errors.New("casdoor internal detail")
		},
	}
	h, mock := casdoorMemberFixture(t, um)
	orgMemberOrgLookup(mock, 7, "acme", false)
	mock.ExpectQuery(`SELECT tenant_id, role, org_id FROM users WHERE id = \$1`).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, int32(7)))
	// 不设任何 UPDATE users 期望：若代码在 Casdoor 失败后仍写本地，pgxmock 会报未预期 Exec。

	req := SetAuthContext(httptest.NewRequest(http.MethodPatch, "/api/admin/orgs/7/members/42", strings.NewReader(`{"role":"org_admin"}`)), &AuthContext{
		UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	w := httptest.NewRecorder()
	h.handleOrgs(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s，期望 502", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "casdoor internal detail") {
		t.Fatalf("响应不得回显 provider 内部错误：%s", w.Body.String())
	}
	if len(um.updateCalls) != 1 {
		t.Fatalf("Casdoor UpdateUser 调用次数 = %d，期望 1", len(um.updateCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestOrgMemberRole_NonCasdoorUserSkipsProviderAndWritesLocal(t *testing.T) {
	um := &fakeProviderUserManager{
		updateFn: func(context.Context, int, *authplugin.UpdateUserRequest) (*authplugin.User, error) {
			return nil, authplugin.ErrNotFound
		},
	}
	h, mock := casdoorMemberFixture(t, um)
	orgMemberOrgLookup(mock, 7, "acme", false)
	mock.ExpectQuery(`SELECT tenant_id, role, org_id FROM users WHERE id = \$1`).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, int32(7)))
	mock.ExpectExec(`UPDATE users SET role = \$1, roles = \$2, updated_at = now\(\) WHERE id = \$3`).
		WithArgs(RoleOrgAdmin, pgxmock.AnyArg(), 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))

	req := SetAuthContext(httptest.NewRequest(http.MethodPatch, "/api/admin/orgs/7/members/42", strings.NewReader(`{"role":"org_admin"}`)), &AuthContext{
		UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	w := httptest.NewRecorder()
	h.handleOrgs(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s，期望 200（ErrNotFound = 本地遗留用户，跳过外部）", w.Code, w.Body.String())
	}
	if len(um.updateCalls) != 1 {
		t.Fatalf("Casdoor UpdateUser 调用次数 = %d，期望 1", len(um.updateCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestOrgMemberRemove_DemoteOrgAdminSyncsCasdoor(t *testing.T) {
	um := &fakeProviderUserManager{}
	h, mock := casdoorMemberFixture(t, um)
	orgMemberOrgLookup(mock, 7, "acme", false)
	mock.ExpectQuery(`SELECT tenant_id, role, org_id FROM users WHERE id = \$1`).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleOrgAdmin, int32(7)))
	// ensureDefaultOrganization
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("acme").WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(1, "acme").WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectExec(`UPDATE users SET org_id = \$1, role = \$2, roles = \$3, updated_at = now\(\) WHERE id = \$4`).
		WithArgs(1, RoleUser, pgxmock.AnyArg(), 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))

	req := SetAuthContext(httptest.NewRequest(http.MethodDelete, "/api/admin/orgs/7/members/42", nil), &AuthContext{
		UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	w := httptest.NewRecorder()
	h.handleOrgs(w, req)

	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"moved_to_org_id":1`) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(um.updateCalls) != 1 {
		t.Fatalf("Casdoor UpdateUser 调用次数 = %d，期望 1", len(um.updateCalls))
	}
	if um.updateCalls[0].req == nil || um.updateCalls[0].req.Role == nil || *um.updateCalls[0].req.Role != RoleUser {
		t.Fatalf("移出 org_admin 必须把 Casdoor 角色降回 user，实际 %+v", um.updateCalls[0].req)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestOrgMemberRemove_DemoteOrgAdminCasdoorFailureReturns502WithoutLocalWrite(t *testing.T) {
	um := &fakeProviderUserManager{
		updateFn: func(context.Context, int, *authplugin.UpdateUserRequest) (*authplugin.User, error) {
			return nil, errors.New("casdoor unavailable")
		},
	}
	h, mock := casdoorMemberFixture(t, um)
	orgMemberOrgLookup(mock, 7, "acme", false)
	mock.ExpectQuery(`SELECT tenant_id, role, org_id FROM users WHERE id = \$1`).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleOrgAdmin, int32(7)))
	// 无后续更新期望：Casdoor 失败 ⇒ 本地不得移出/降级

	req := SetAuthContext(httptest.NewRequest(http.MethodDelete, "/api/admin/orgs/7/members/42", nil), &AuthContext{
		UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	w := httptest.NewRecorder()
	h.handleOrgs(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s，期望 502", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestOrgMemberRemove_PlainUserSkipsCasdoorRoleSync(t *testing.T) {
	um := &fakeProviderUserManager{}
	h, mock := casdoorMemberFixture(t, um)
	orgMemberOrgLookup(mock, 7, "acme", false)
	mock.ExpectQuery(`SELECT tenant_id, role, org_id FROM users WHERE id = \$1`).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, int32(7)))
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("acme").WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(1, "acme").WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectExec(`UPDATE users SET org_id = \$1, updated_at = now\(\) WHERE id = \$2`).
		WithArgs(1, 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))

	req := SetAuthContext(httptest.NewRequest(http.MethodDelete, "/api/admin/orgs/7/members/42", nil), &AuthContext{
		UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
	w := httptest.NewRecorder()
	h.handleOrgs(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(um.updateCalls) != 0 {
		t.Fatalf("普通用户移出不涉及角色变更，不应调用 Casdoor UpdateUser；实际 %d 次", len(um.updateCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}
