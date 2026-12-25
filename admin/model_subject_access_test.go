package admin

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
)

func TestModelPolicyPathByID(t *testing.T) {
	for _, scope := range []string{"org", "user"} {
		for _, method := range []string{"DELETE", "POST", "PATCH"} {
			t.Run(scope+"-"+method, func(t *testing.T) {
				h, m, stub := newOrgsTestFixture(t)
				defer m.Close()
				route := "/api/admin/orgs/7/model-policies/9"
				dispatch := h.handleOrgs
				if scope == "user" {
					route = "/api/users/7/model-policies/9"
					dispatch = h.handleUsers
				}
				sql := "UPDATE " + scope + "_model_policies"
				switch method {
				case "DELETE":
					m.ExpectExec(sql+" SET deleted_at = now").WithArgs(int64(9), 7, "tester").WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
				case "POST":
					route += "/undelete"
					m.ExpectExec(sql+" SET deleted_at = NULL").WithArgs(int64(9), 7).WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
				case "PATCH":
					m.ExpectBegin()
					m.ExpectExec("SELECT set_config").WithArgs("tester").WillReturnResult(pgconn.NewCommandTag("SELECT 1"))
					m.ExpectQuery(sql+" SET reason").WithArgs("", "allow", int64(9), 7).WillReturnRows(pgxmock.NewRows([]string{"id", "subject_id", "mode", "canonical_name", "reason", "created_by", "deleted_at", "deleted_by", "created_at", "updated_at"}).AddRow(9, 7, "allow", "m", "", "tester", nil, nil, nowPtr(), nowPtr()))
					m.ExpectCommit()
				}
				w := httptest.NewRecorder()
				dispatch(w, superAdminReq(method, route, `{"mode":"allow"}`))
				if w.Code != 200 {
					t.Fatalf("status %d: %s", w.Code, w.Body.String())
				}
				if len(stub.invalidatedOrgs)+len(stub.invalidatedUsers) != 1 {
					t.Fatal("expected invalidation")
				}
				if err := m.ExpectationsWereMet(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestSubjectPolicyPermissions(t *testing.T) {
	for _, tc := range []struct {
		name, role, method, tenant, target string
		org                                int
		roles                              []string
		want                               int
	}{
		{"tenant read", RoleTenantAdmin, "GET", "acme", "user", 5, nil, 200},
		{"tenant write", RoleTenantAdmin, "DELETE", "acme", "user", 5, nil, 200},
		{"higher role", RoleTenantAdmin, "DELETE", "acme", "user", 5, []string{"user", "super_admin"}, 403},
		{"same role", RoleTenantAdmin, "DELETE", "acme", "tenant_admin", 5, nil, 403},
		{"wrong tenant", RoleTenantAdmin, "GET", "remote", "user", 5, nil, 403},
		{"org read", RoleOrgAdmin, "GET", "acme", "user", 5, nil, 200},
		{"org write", RoleOrgAdmin, "DELETE", "acme", "user", 5, nil, 403},
		{"other org", RoleOrgAdmin, "GET", "acme", "user", 6, nil, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, m, _ := newOrgsTestFixture(t)
			defer m.Close()
			path := "/api/users/7/model-policies"
			if tc.method != "GET" {
				path += "/9"
			}
			if tc.role != RoleOrgAdmin || tc.method == "GET" {
				m.ExpectQuery("SELECT tenant_id, role, COALESCE.*org_id FROM users").WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "roles", "org_id"}).AddRow(tc.tenant, tc.target, tc.roles, tc.org))
			}
			if tc.role == RoleOrgAdmin && tc.method == "GET" {
				m.ExpectQuery("SELECT org_id FROM users").WithArgs(4).WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(int32(5)))
			}
			if tc.want == 200 && tc.method == "GET" {
				m.ExpectQuery("SELECT EXISTS").WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
				m.ExpectQuery("SELECT id, user_id").WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"id"}))
			}
			if tc.want == 200 && tc.method == "DELETE" {
				m.ExpectExec("UPDATE user_model_policies").WithArgs(int64(9), 7, "tester").WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
			}
			req := SetAuthContext(httptest.NewRequest(tc.method, path, strings.NewReader("")), &AuthContext{UserID: 4, Role: tc.role, TenantID: "acme", Username: "tester"})
			w := httptest.NewRecorder()
			h.handleUsers(w, req)
			if w.Code != tc.want {
				t.Errorf("expected %d, got %d %s", tc.want, w.Code, w.Body.String())
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestOrganizationPolicyPermissions(t *testing.T) {
	for _, tc := range []struct {
		name         string
		roles        []string
		targetTenant string
		want         int
	}{
		{"anonymous", nil, "", 403},
		{"member", []string{RoleUser}, "", 403},
		{"reader", []string{RoleOrgAdmin}, "", 403},
		{"manager", []string{RoleTenantAdmin}, "acme", 200},
		{"multi-role", []string{RoleOrgAdmin, RoleTenantAdmin}, "acme", 200},
		{"foreign organization", []string{RoleTenantAdmin}, "other", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, m, _ := newOrgsTestFixture(t)
			defer m.Close()
			r := httptest.NewRequest("DELETE", "/api/admin/orgs/7/model-policies/9", nil)
			if tc.roles != nil {
				r = SetAuthContext(r, &AuthContext{Username: "tester", TenantID: "acme", Role: tc.roles[0], Roles: tc.roles, UserID: 4})
			}
			if tc.targetTenant != "" {
				m.ExpectQuery("SELECT tenant_id FROM organizations").WithArgs(7).WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow(tc.targetTenant))
			}
			if tc.want == 200 {
				m.ExpectExec("UPDATE org_model_policies").WithArgs(int64(9), 7, "tester").WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
			}
			w := httptest.NewRecorder()
			h.handleOrgs(w, r)
			if w.Code != tc.want {
				t.Errorf("got %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTenantModelPolicyRequiresPlatformAdmin(t *testing.T) {
	for _, role := range []string{"", RoleUser, RoleOrgAdmin, RoleTenantAdmin, RoleSuperAdmin, "admin_key"} {
		r := httptest.NewRequest("POST", "/api/admin/tenants/acme/model-policies", nil)
		if role != "" {
			r = SetAuthContext(r, &AuthContext{TenantID: "acme", Role: role})
		}
		want := 403
		if role == RoleSuperAdmin || role == "admin_key" {
			want = 503
		} // authorized, no database
		w := httptest.NewRecorder()
		(&Handler{}).handleTenants(w, r)
		if w.Code != want {
			t.Errorf("role %q: got %d want %d", role, w.Code, want)
		}
	}
}
