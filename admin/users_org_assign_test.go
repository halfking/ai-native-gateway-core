package admin

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ── 2026-12-02 Casdoor 组织映射轮：updateUser org_id 分配钉测 ──
//
// ★ 背景：Casdoor 自动映射禁用/手动模式时，「管理员手动分配组织」是唯一的
//   组织归属写路径。四条判据：
//   C1 同租户 enabled 组织 → 200 且响应带 org 精简引用；
//   C2 跨租户组织 → 400（租户边界：组织钱包/模型策略按 tenant_id 隔离，
//      跨租户 org_id = 租户逃逸通道）；
//   C3 disabled 组织 → 400（OrgMapper 的 organizations 查询带 enabled=TRUE，
//      分配到一个禁用组织等于映射永远解析不出来）；
//   C4 org_id=0 → 清除归属（org_id=NULL）且不再查 organizations。
//   变异守卫：摘掉 updateUser 里的 org 校验分支 ⇒ C2/C3 当场红。

func TestUpdateUserOrgID_AssignSameTenantOrg(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()
	// org 校验与 org 精简引用查询走 policyDB()（orgPolicyDB 窄口）⇒ 注入同一 mock。
	h.orgPolicyDB = mock

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleUser, []string{}))
	// org 校验查询：同租户 + enabled → true
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND tenant_id = $2 AND enabled = TRUE)`)).
		WithArgs(7, DefaultTenantCode).
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users SET org_id = $1, updated_at = now() WHERE id = $2 RETURNING`)).
		WithArgs(7, 42).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "last_login_at", "created_at", "org_id",
		}).AddRow(42, DefaultTenantCode, "worker", "", "", RoleUser, []string{RoleUser}, true, false, nil, time.Now(), 7))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT code, name FROM organizations WHERE id = $1`)).
		WithArgs(7).
		WillReturnRows(mock.NewRows([]string{"code", "name"}).AddRow("org-rd", "研发团队"))

	req := superAdminRequest(http.MethodPut, "/api/users/42", `{"org_id":7}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 42)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"org":{"id":7,"code":"org-rd","name":"研发团队"}`) {
		t.Fatalf("响应必须带 org 精简引用：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

func TestUpdateUserOrgID_RejectCrossTenantOrg(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()
	h.orgPolicyDB = mock
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleUser, []string{}))
	// 目标组织属于别的租户 → EXISTS=false
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND tenant_id = $2 AND enabled = TRUE)`)).
		WithArgs(9, DefaultTenantCode).
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(false))

	req := superAdminRequest(http.MethodPut, "/api/users/42", `{"org_id":9}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 42)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("跨租户分配必须 400，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "org not found in user's tenant or disabled") {
		t.Fatalf("错误文案不对：%s", rec.Body.String())
	}
}

func TestUpdateUserOrgID_RejectDisabledOrg(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()
	h.orgPolicyDB = mock
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleUser, []string{}))
	// 组织同租户但 disabled → EXISTS=false
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND tenant_id = $2 AND enabled = TRUE)`)).
		WithArgs(8, DefaultTenantCode).
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(false))

	req := superAdminRequest(http.MethodPut, "/api/users/42", `{"org_id":8}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 42)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("disabled 组织必须 400，实际 %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUpdateUserOrgID_ClearMembership(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleUser, []string{}))
	// org_id=0 → org_id = NULL（无参数占位）⇒ 不查 organizations、UPDATE 只带 updated_at
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users SET org_id = NULL, updated_at = now() WHERE id = $1 RETURNING`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "last_login_at", "created_at", "org_id",
		}).AddRow(42, DefaultTenantCode, "worker", "", "", RoleUser, []string{RoleUser}, true, false, nil, time.Now(), nil))

	req := superAdminRequest(http.MethodPut, "/api/users/42", `{"org_id":0}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 42)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	// org_id=NULL ⇒ 响应不带 org 字段
	if strings.Contains(rec.Body.String(), `"org":`) {
		t.Fatalf("清除后响应不应带 org 字段：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// 负参拒绝：org_id=-1 必须 400，不触发任何 SQL。
func TestUpdateUserOrgID_RejectNegative(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT tenant_id, role, roles FROM users WHERE id = $1`)).
		WithArgs(42).
		WillReturnRows(mock.NewRows([]string{"tenant_id", "role", "roles"}).AddRow(DefaultTenantCode, RoleUser, []string{}))

	req := superAdminRequest(http.MethodPut, "/api/users/42", `{"org_id":-1}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 42)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("负 org_id 必须 400，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("负参后不应有额外 SQL 期望：%v", err)
	}
}
