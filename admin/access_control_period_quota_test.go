package admin

// 2026-12-23 权限层级轮 + 三级额度与用量轮测试：
//   - 组织成员增删改（add/update role/remove → 默认组织 + org_admin 降级）
//   - 周期性额度 API（PUT/DELETE/校验/GET 用量口径）
//   - 用量统计范围权限闸（tenant_admin / org_admin 收窄）
//   - handleTenants tenant_admin 作用域闸（权限先于 db 守卫）

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
)

func superReq(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	return SetAuthContext(req, &AuthContext{
		UserID: 1, TenantID: DefaultTenantCode, Username: "root", Role: RoleSuperAdmin, IsJWT: true,
	})
}

func tenantAdminReq(method, target, body, tenant string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	return SetAuthContext(req, &AuthContext{
		UserID: 9, TenantID: tenant, Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
	})
}

func orgAdminReq(method, target, body, tenant string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	return SetAuthContext(req, &AuthContext{
		UserID: 11, TenantID: tenant, Username: "oa", Role: RoleOrgAdmin, IsJWT: true,
	})
}

func TestOrgMemberLifecycle(t *testing.T) {
	orgRow := func(tenant string, isDefault bool) *pgxmock.Rows {
		return pgxmock.NewRows([]string{"tenant_id", "is_default", "enabled"}).AddRow(tenant, isDefault, true)
	}

	t.Run("add member moves user into org", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
			WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(9, "ta", "acme").WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleTenantAdmin, []string{}))
		mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\), enabled FROM organizations WHERE id = \$1 FOR SHARE`).
			WithArgs(7).WillReturnRows(orgRow("acme", false))
		mock.ExpectQuery(`SELECT id, tenant_id, role, roles, org_id FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"id", "tenant_id", "role", "roles", "org_id"}).AddRow(42, "acme", RoleUser, []string{}, nil))
		mock.ExpectExec(`UPDATE users SET org_id = \$1, updated_at = now\(\) WHERE id = \$2`).
			WithArgs(7, 42).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
		mock.ExpectCommit()

		req := SetAuthContext(httptest.NewRequest(http.MethodPost, "/api/admin/orgs/7/members", strings.NewReader(`{"user_id":42}`)), &AuthContext{
			UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
		})
		req.URL.Path = "/api/admin/orgs/7/members"
		w := httptest.NewRecorder()
		h.handleOrgs(w, req)

		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"added"`) {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("add member rejects cross-tenant user", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
			WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(9, "ta", "acme").WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleTenantAdmin, []string{}))
		mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\), enabled FROM organizations WHERE id = \$1 FOR SHARE`).
			WithArgs(7).WillReturnRows(orgRow("acme", false))
		mock.ExpectQuery(`SELECT id, tenant_id, role, roles, org_id FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"id", "tenant_id", "role", "roles", "org_id"}).AddRow(42, "other", RoleUser, []string{}, nil))
		mock.ExpectRollback()

		req := SetAuthContext(httptest.NewRequest(http.MethodPost, "/api/admin/orgs/7/members", strings.NewReader(`{"user_id":42}`)), &AuthContext{
			UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
		})
		w := httptest.NewRecorder()
		h.handleOrgs(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("set member org_admin updates role and roles", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
			WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(9, "ta", "acme").WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleTenantAdmin, []string{}))
		mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\), enabled FROM organizations WHERE id = \$1 FOR SHARE`).
			WithArgs(7).WillReturnRows(orgRow("acme", false))
		mock.ExpectQuery(`SELECT id, tenant_id, role, roles, org_id FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"id", "tenant_id", "role", "roles", "org_id"}).AddRow(42, "acme", RoleUser, []string{}, int32(7)))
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
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("remove member moves back to default org and demotes org_admin", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
			WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(9, "ta", "acme").WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleTenantAdmin, []string{}))
		mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\), enabled FROM organizations WHERE id = \$1 FOR SHARE`).
			WithArgs(7).WillReturnRows(orgRow("acme", false))
		mock.ExpectQuery(`SELECT id, tenant_id, role, roles, org_id FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"id", "tenant_id", "role", "roles", "org_id"}).AddRow(42, "acme", RoleOrgAdmin, []string{}, int32(7)))
		// ensureDefaultOrganization
		mock.ExpectQuery(`SELECT id FROM organizations`).
			WithArgs("acme").WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(1))
		mock.ExpectExec(`INSERT INTO org_credit_wallets`).
			WithArgs(1, "acme").WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
		mock.ExpectQuery(`SELECT enabled FROM organizations .*FOR SHARE`).WithArgs(1, "acme").WillReturnRows(pgxmock.NewRows([]string{"enabled"}).AddRow(true))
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
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("cannot remove member from default organization", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectQuery(`SELECT tenant_id FROM organizations WHERE id = \$1`).
			WithArgs(1).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(9, "ta", "acme").WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleTenantAdmin, []string{}))
		mock.ExpectQuery(`SELECT tenant_id, COALESCE\(is_default, false\), enabled FROM organizations WHERE id = \$1 FOR SHARE`).
			WithArgs(1).WillReturnRows(orgRow("acme", true))
		mock.ExpectRollback()

		req := SetAuthContext(httptest.NewRequest(http.MethodDelete, "/api/admin/orgs/1/members/42", nil), &AuthContext{
			UserID: 9, TenantID: "acme", Username: "ta", Role: RoleTenantAdmin, IsJWT: true,
		})
		w := httptest.NewRecorder()
		h.handleOrgs(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("org_admin cannot write member routes", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		req := orgAdminReq(http.MethodPost, "/api/admin/orgs/7/members", `{"user_id":42}`, "acme")
		req.URL.Path = "/api/admin/orgs/7/members"
		w := httptest.NewRecorder()
		h.handleOrgs(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
		}
		_ = mock
	})
}

func TestPeriodQuotaUpsertDeleteValidation(t *testing.T) {
	t.Run("upsert monthly policy", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(1, "root", DefaultTenantCode).
			WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleSuperAdmin, []string{}))
		mock.ExpectQuery(`INSERT INTO period_quota_policies`).
			WithArgs("tenant", "acme", "monthly", int64(1000), "block", true, "root").
			WillReturnRows(pgxmock.NewRows([]string{"updated_at"}).AddRow(nowPtr()))

		mock.ExpectCommit()
		req := superReq(http.MethodPut, "/api/admin/tenants/acme/period-quotas",
			`{"period":"monthly","limit_credits":1000,"overage_policy":"block"}`)
		w := httptest.NewRecorder()
		h.handleTenantPeriodQuotas(w, req, "acme")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"limit_credits":1000`) {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("invalid period rejected without SQL", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		req := superReq(http.MethodPut, "/api/admin/tenants/acme/period-quotas",
			`{"period":"yearly","limit_credits":10}`)
		w := httptest.NewRecorder()
		h.handleTenantPeriodQuotas(w, req, "acme")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("no SQL expected: %v", err)
		}
	})

	t.Run("negative limit rejected", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		req := superReq(http.MethodPut, "/api/admin/tenants/acme/period-quotas",
			`{"period":"daily","limit_credits":-1}`)
		w := httptest.NewRecorder()
		h.handleTenantPeriodQuotas(w, req, "acme")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("no SQL expected: %v", err)
		}
	})

	t.Run("delete policy", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(1, "root", DefaultTenantCode).
			WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleSuperAdmin, []string{}))
		mock.ExpectExec(`DELETE FROM period_quota_policies`).
			WithArgs("tenant", "acme", "monthly").
			WillReturnResult(pgconn.NewCommandTag("DELETE 1"))
		mock.ExpectCommit()
		req := superReq(http.MethodDelete, "/api/admin/tenants/acme/period-quotas?period=monthly", "")
		w := httptest.NewRecorder()
		h.handleTenantPeriodQuotas(w, req, "acme")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":true`) {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("get returns usage for all three periods", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		mock.ExpectQuery(`FROM period_quota_policies`).
			WithArgs("tenant", "acme").
			WillReturnRows(pgxmock.NewRows([]string{"period", "limit_credits", "overage_policy", "enabled", "updated_at"}).
				AddRow("monthly", int64(1000), "block", true, nowPtr()))
		arg := pgxmock.AnyArg()
		mock.ExpectQuery(`FROM usage_facts f`).
			WithArgs(arg, arg, "acme", arg, arg, arg, arg, arg, arg).
			WillReturnRows(pgxmock.NewRows([]string{"daily", "weekly", "monthly"}).AddRow(int64(2), int64(11), int64(250)))
		req := superReq(http.MethodGet, "/api/admin/tenants/acme/period-quotas", "")
		w := httptest.NewRecorder()
		h.handleTenantPeriodQuotas(w, req, "acme")
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, `"used_credits":2,`) || !strings.Contains(body, `"used_credits":11,`) || !strings.Contains(body, `"used_credits":250,`) {
			t.Fatalf("unexpected body: %s", body)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})
}

func TestUsageStatsScopeAuthorization(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	// tenant_admin own tenant scope → allowed without SQL
	w := httptest.NewRecorder()
	req := tenantAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=tenant&tenant_id=acme", "", "acme")
	if !h.authorizeUsageStatsScope(w, req, "tenant", "acme", 0, 0) {
		t.Fatalf("tenant_admin own tenant scope must be allowed: %s", w.Body.String())
	}
	// tenant_admin other tenant → 403
	w = httptest.NewRecorder()
	req = tenantAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=tenant&tenant_id=other", "", "acme")
	if h.authorizeUsageStatsScope(w, req, "tenant", "other", 0, 0) {
		t.Fatal("tenant_admin other tenant must be denied")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d, want 403", w.Code)
	}
	// tenant_admin org scope in own tenant
	w = httptest.NewRecorder()
	req = tenantAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=org&org_id=7", "", "acme")
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM organizations WHERE id = \$1 AND tenant_id = \$2\)`).
		WithArgs(int64(7), "acme").WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	if !h.authorizeUsageStatsScope(w, req, "org", "", 7, 0) {
		t.Fatalf("tenant_admin own org scope must be allowed: %s", w.Body.String())
	}

	// org_admin tenant scope → 403
	w = httptest.NewRecorder()
	req = orgAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=tenant&tenant_id=acme", "", "acme")
	if h.authorizeUsageStatsScope(w, req, "tenant", "acme", 0, 0) {
		t.Fatal("org_admin tenant scope must be denied")
	}
	// org_admin own org scope → allowed (actorOrgID query)
	w = httptest.NewRecorder()
	req = orgAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=org&org_id=7", "", "acme")
	mock.ExpectQuery(`SELECT org_id FROM users WHERE id = \$1`).
		WithArgs(11).WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(int32(7)))
	if !h.authorizeUsageStatsScope(w, req, "org", "", 7, 0) {
		t.Fatalf("org_admin own org scope must be allowed: %s", w.Body.String())
	}
	// org_admin other org → 403
	w = httptest.NewRecorder()
	req = orgAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=org&org_id=8", "", "acme")
	mock.ExpectQuery(`SELECT org_id FROM users WHERE id = \$1`).
		WithArgs(11).WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(int32(7)))
	if h.authorizeUsageStatsScope(w, req, "org", "", 8, 0) {
		t.Fatal("org_admin other org must be denied")
	}
	// org_admin user scope: only users inside own org allowed
	w = httptest.NewRecorder()
	req = orgAdminReq(http.MethodGet, "/api/admin/billing/usage-stats?scope=user&user_id=42", "", "acme")
	mock.ExpectQuery(`SELECT org_id FROM users WHERE id = \$1`).
		WithArgs(11).WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(int32(7)))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE id = \$1 AND tenant_id = \$2 AND org_id = \$3\)`).
		WithArgs(int64(42), "acme", 7).WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))
	if h.authorizeUsageStatsScope(w, req, "user", "", 0, 42) {
		t.Fatal("org_admin user outside own org must be denied")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
	_ = context.Background()
}

func TestHandleTenants_TenantAdminScopeGate(t *testing.T) {
	// own tenant detail/period-quotas pass role gate → db guard 503 (h.db nil);
	// other tenant / mutate → 403.
	h := &Handler{}
	req := tenantAdminReq(http.MethodGet, "/api/admin/tenants/acme/period-quotas", "", "acme")
	w := httptest.NewRecorder()
	h.handleTenants(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("own period-quotas should pass gate then hit db guard: status=%d body=%s", w.Code, w.Body.String())
	}
	req = tenantAdminReq(http.MethodGet, "/api/admin/tenants/other/period-quotas", "", "acme")
	w = httptest.NewRecorder()
	h.handleTenants(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("other tenant must be 403: status=%d body=%s", w.Code, w.Body.String())
	}
	req = tenantAdminReq(http.MethodPatch, "/api/admin/tenants/acme", `{"name":"x"}`, "acme")
	w = httptest.NewRecorder()
	h.handleTenants(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("tenant_admin patch must be 403: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestPeriodQuotaMutationRechecksActor(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			h, mock, _ := newOrgsTestFixture(t)
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT role,COALESCE`).WithArgs(9, "ta", "acme").
				WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(RoleUser, []string{}))
			mock.ExpectRollback()
			req := tenantAdminReq(method, "/api/admin/tenants/acme/period-quotas?period=daily",
				`{"period":"daily","limit_credits":5}`, "acme")
			w := httptest.NewRecorder()
			h.handleTenantPeriodQuotas(w, req, "acme")
			if w.Code != http.StatusForbidden {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPeriodQuotaUserReadScopesHistoricalOrganization(t *testing.T) {
	for _, tc := range []struct {
		name     string
		actorOrg int32
		want     int
	}{
		{"own", 8, http.StatusOK},
		{"transferred", 9, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mock, _ := newOrgsTestFixture(t)
			mock.ExpectQuery("FROM period_quota_policies").WithArgs("user", "17").
				WillReturnRows(pgxmock.NewRows([]string{"period", "limit_credits", "overage_policy", "enabled", "updated_at"}))
			mock.ExpectQuery("SELECT org_id FROM users").WithArgs(11).
				WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(tc.actorOrg))
			if tc.want == http.StatusOK {
				anyValue := pgxmock.AnyArg()
				mock.ExpectQuery("FROM usage_facts f.*org_wallet.*credit_ledger_with_current_month.*posting.*posting.org_id.*=\\$5").
					WithArgs(anyValue, anyValue, "sample", 17, "8", anyValue, anyValue, anyValue, anyValue, anyValue, anyValue).
					WillReturnRows(pgxmock.NewRows([]string{"daily", "weekly", "monthly"}).AddRow(int64(1), int64(2), int64(3)))
			}
			req := orgAdminReq(http.MethodGet, "/api/users/17/period-quotas", "", "sample")
			w := httptest.NewRecorder()
			h.getPeriodQuotas(w, req, periodQuotaSubject{Scope: "user", TenantID: "sample", SubjectKey: "17", UserID: 17, OrgID: 8})
			if w.Code != tc.want {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.want == http.StatusOK && !strings.Contains(w.Body.String(), `"restricted":true`) {
				t.Fatalf("missing warning about organization-only history: %s", w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
