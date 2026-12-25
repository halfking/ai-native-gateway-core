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
//
// ★★★ 2026-12-26（quota 特性并流）★ 本文件的**脚手架**已随实现迁移 ★★★
//
//	原因：quota 分支把组织成员写入改成了**事务化**实现
//	（`changeOrgMember`：`BEGIN` ＋ `verifyDirectoryActor` ＋ 组织行 `FOR SHARE`
//	 ＋ 用户行 `FOR UPDATE` ＋ 角色层级校验 ＋ `COMMIT`），
//	而本文件原先钉的是 main 侧**非事务**实现的 SQL 形状
//	⇒ 两者对同一段代码给出了**互斥**的形状 ⇒ 合并必须二择一。
//
//	取舍：**保留 quota 的事务化实现**（★ 角色层级校验与行锁是 quota 特性的
//	核心，丢掉＝功能落空 ★），并把本文件的 **pgxmock 期望**迁到新形状；
//	★ **行为断言一条不减、一条不改**（★ 6 条用例的断言原文保留 ★）：
//	「Casdoor 先写」「Casdoor 失败 ⇒ 502 且响应不回显 provider 内部错误」
//	「Casdoor 失败 ⇒ 本地不得写（不设任何 UPDATE 期望 ⇒ pgxmock 见到未预期
//	  Exec 即失败 ⇒ 这条断言**仍然有牙**）」「非 Casdoor 用户跳过外部写」
//	「移出时把 org_admin 降级为 user 且同步 Casdoor」「普通用户移出不触发 Casdoor」。
//
//	★ 另：实现侧已把 **Casdoor 优先同步放回**事务化流程（PATCH 前、DELETE 降级前）★
//	⇒ 「先写 Casdoor 再写本地」的口径在合并后**依然成立**。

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

// casdoorMemberFlow 设好**事务化成员写入流**的公共前半段期望：
//
//	① BEGIN（changeOrgMember 的事务起点）
//	② verifyDirectoryActor（JWT 写操作 ⇒ 先复读本地授权位，带 FOR SHARE）
//	③ 组织行 `FOR SHARE`（tenant / is_default / enabled）
//	④ 目标用户行 `FOR UPDATE`（id / tenant / role / roles / org_id）
//
// ★ 参数含义与旧版 orgMemberOrgLookup 一一对应（orgID/tenant/isDefault/
//
//	uid/userRole/isMemberOrgID）★，只是多了事务与行锁两层。
func casdoorMemberFlow(mock pgxmock.PgxPoolIface, orgID int, tenant string, isDefault bool, uid int, userRole string, memberOrgID int32) {
	// ⓪ handleOrgs 的**组织租户预检**（池上、事务外；main 侧 orgs.go 的统一入口）
	mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
		WithArgs(orgID).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow(tenant))
	mock.ExpectBegin()
	// ② verifyDirectoryActor：JWT 调用者的**本地授权位**复读（签名角色只是上界）。
	mock.ExpectQuery(`SELECT role,COALESCE\(roles,'\{\}'\) FROM users`).
		WithArgs(9, "ta", tenant).
		WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleTenantAdmin, []string{RoleTenantAdmin}))
	// ③ 组织行
	mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\), enabled FROM organizations WHERE id = \$1 FOR SHARE`).
		WithArgs(orgID).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "is_default", "enabled"}).AddRow(tenant, isDefault, true))
	// ④ 目标用户行（FOR UPDATE ⇒ 并发改角色互斥）
	mock.ExpectQuery(`SELECT id, tenant_id, role, roles, org_id FROM users WHERE id = \$1 FOR UPDATE`).
		WithArgs(uid).
		WillReturnRows(pgxmock.NewRows([]string{"id", "tenant_id", "role", "roles", "org_id"}).
			AddRow(uid, tenant, userRole, []string{userRole}, memberOrgID))
}

// casdoorMemberDefaultOrg 设好「迁回租户默认组织」一段的期望（DELETE 分支）。
func casdoorMemberDefaultOrg(mock pgxmock.PgxPoolIface, tenant string, defaultID int) {
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs(tenant).WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(defaultID))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(defaultID, tenant).WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectQuery(`SELECT enabled FROM organizations WHERE id=\$1 AND tenant_id=\$2 AND is_default FOR SHARE`).
		WithArgs(defaultID, tenant).
		WillReturnRows(pgxmock.NewRows([]string{"enabled"}).AddRow(true))
}

func TestOrgMemberRole_SetOrgAdminSyncsCasdoorFirst(t *testing.T) {
	um := &fakeProviderUserManager{}
	h, mock := casdoorMemberFixture(t, um)
	casdoorMemberFlow(mock, 7, "acme", false, 42, RoleUser, 7)
	mock.ExpectExec(`UPDATE users SET role = \$1, roles = \$2, updated_at = now\(\) WHERE id = \$3`).
		WithArgs(RoleOrgAdmin, pgxmock.AnyArg(), 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()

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
	casdoorMemberFlow(mock, 7, "acme", false, 42, RoleUser, 7)
	// ★ 不设任何 UPDATE users 期望：若代码在 Casdoor 失败后仍写本地，pgxmock 会报未预期 Exec。
	mock.ExpectRollback()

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
	casdoorMemberFlow(mock, 7, "acme", false, 42, RoleUser, 7)
	mock.ExpectExec(`UPDATE users SET role = \$1, roles = \$2, updated_at = now\(\) WHERE id = \$3`).
		WithArgs(RoleOrgAdmin, pgxmock.AnyArg(), 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()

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
	casdoorMemberFlow(mock, 7, "acme", false, 42, RoleOrgAdmin, 7)
	casdoorMemberDefaultOrg(mock, "acme", 1)
	mock.ExpectExec(`UPDATE users SET org_id = \$1, role = \$2, roles = \$3, updated_at = now\(\) WHERE id = \$4`).
		WithArgs(1, RoleUser, pgxmock.AnyArg(), 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()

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
	casdoorMemberFlow(mock, 7, "acme", false, 42, RoleOrgAdmin, 7)
	// ★ 无后续更新期望：Casdoor 失败 ⇒ 本地不得移出/降级（事务回滚亦保证）。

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
	casdoorMemberFlow(mock, 7, "acme", false, 42, RoleUser, 7)
	casdoorMemberDefaultOrg(mock, "acme", 1)
	mock.ExpectExec(`UPDATE users SET org_id = \$1, updated_at = now\(\) WHERE id = \$2`).
		WithArgs(1, 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()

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
