package admin

// 三级配额制 admin 面判据（2026-11-27）：
//
//   ① handleOrgs 路由分发：model-policies 子资源接线存在（org 级策略有
//      管理面入口 —— gate-with-call-site 纪律）；
//   ② org 级策略创建：落库形状钉死（mode/canonical/created_by 逐参）＋
//      写后 Checker 缓存失效被调用；
//   ③ user 钱包 PATCH：三态 limit（保持/设 NULL/设值）落库形状；
//   ④ mode 校验：allow/deny 之外 400，不落库；
//   ⑤ user 级策略路由的 super_admin 守卫。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
)

// stubModelPolicyChecker 钉「写路径调用了 Invalidate*」。
type stubModelPolicyChecker struct {
	invalidatedTenants      []string
	invalidatedOrgs         []int64
	invalidatedUsers        []int64
	invalidatedApplications []int64
}

func (s *stubModelPolicyChecker) Invalidate(tenantID string) {
	s.invalidatedTenants = append(s.invalidatedTenants, tenantID)
}
func (s *stubModelPolicyChecker) InvalidateOrg(orgID int64) {
	s.invalidatedOrgs = append(s.invalidatedOrgs, orgID)
}
func (s *stubModelPolicyChecker) InvalidateUser(userID int64) {
	s.invalidatedUsers = append(s.invalidatedUsers, userID)
}
func (s *stubModelPolicyChecker) InvalidateApplication(appID int64) {
	s.invalidatedApplications = append(s.invalidatedApplications, appID)
}

func newOrgsTestFixture(t *testing.T) (*Handler, pgxmock.PgxPoolIface, *stubModelPolicyChecker) {
	t.Helper()
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	h := &Handler{}
	h.orgPolicyDB = mock
	stub := &stubModelPolicyChecker{}
	h.modelPolicy = stub
	return h, mock, stub
}

// nowPtr returns a time.Time (not a string) for mock timestamp columns —
// pgx scan into *time.Time rejects string values.
func nowPtr() time.Time { return time.Unix(0, 0).UTC() }

func superAdminReq(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	return req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{Username: "tester", Role: "super_admin"}))
}

// TestOrgModelPolicyCreatePersistsRowAndInvalidates：
// POST org 级策略：落库整行（mode 逐参）+ InvalidateOrg 被调。
func TestOrgModelPolicyCreatePersistsRowAndInvalidates(t *testing.T) {
	h, mock, stub := newOrgsTestFixture(t)

	// subjectExists → organizations EXISTS
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM organizations").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	// BEGIN（set_config + INSERT 走同一事务）
	mock.ExpectBegin()
	// set_config（审计 actor GUC；带 $1 参 ⇒ WithArgs 钉 actor）
	mock.ExpectQuery("SELECT set_config\\('app.current_admin'").
		WithArgs("tester").
		WillReturnRows(pgxmock.NewRows([]string{"set_config"}).AddRow("tester"))
	// INSERT 整行
	mock.ExpectQuery("INSERT INTO org_model_policies \\(org_id, mode, canonical_name, reason, created_by\\)").
		WithArgs(7, "allow", "glm-5.1", "whitelist pilot", "tester").
		WillReturnRows(pgxmock.NewRows([]string{"id", "org_id", "mode", "canonical_name", "reason", "created_by", "deleted_at", "deleted_by", "created_at", "updated_at"}).
			AddRow(11, 7, "allow", "glm-5.1", "whitelist pilot", "tester", nil, nil, nowPtr(), nowPtr()))
	// COMMIT
	mock.ExpectCommit()

	req := superAdminReq(http.MethodPost, "/api/admin/orgs/7/model-policies", `{"canonical_name": "glm-5.1", "mode": "allow", "reason": "whitelist pilot"}`)
	w := httptest.NewRecorder()

	h.createSubjectModelPolicy(w, req, "org", 7)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s, want 201", w.Code, w.Body.String())
	}
	if len(stub.invalidatedOrgs) != 1 || stub.invalidatedOrgs[0] != 7 {
		t.Fatalf("InvalidateOrg must be called once with org 7, got %v", stub.invalidatedOrgs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestOrgModelPolicyCreateRejectsInvalidMode：mode 白名单外 400、不落库。
func TestOrgModelPolicyCreateRejectsInvalidMode(t *testing.T) {
	h, mock, stub := newOrgsTestFixture(t)

	req := superAdminReq(http.MethodPost, "/api/admin/orgs/7/model-policies", `{"canonical_name": "glm-5.1", "mode": "permissive"}`)
	w := httptest.NewRecorder()

	h.createSubjectModelPolicy(w, req, "org", 7)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for invalid mode", w.Code)
	}
	// mock 上没有任何 expectation ⇒ ExpectationsWereMet 恒 nil ⇒ 真判据是
	// 「没有期望也没有调用」（空 expectation + 400 即零 SQL 的机器判据）。
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("no SQL expectation should exist or be consumed for an invalid mode: %v", err)
	}
	if len(stub.invalidatedOrgs) != 0 {
		t.Error("cache must not be invalidated when the create is rejected")
	}
}

// TestOrgModelPolicyRouteDispatch：model-policies 子资源从 handleOrgs 分发
// 到共享判定体（gate-with-call-site：无此分支则 org 策略无管理入口）。
func TestOrgModelPolicyRouteDispatch(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM organizations").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("SELECT id, org_id, mode, canonical_name").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"id", "org_id", "mode", "canonical_name", "reason", "created_by", "deleted_at", "deleted_by", "created_at", "updated_at"}).
			AddRow(1, 7, "deny", "minimax-m3", "bad model", "tester", nil, nil, nowPtr(), nowPtr()))

	req := superAdminReq(http.MethodGet, "/api/admin/orgs/7/model-policies", "")
	req.URL.Path = "/api/admin/orgs/7/model-policies"
	w := httptest.NewRecorder()

	h.handleOrgs(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200 (dispatch must reach org policy list)", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response not json: %v", err)
	}
	if resp["count"].(float64) != 1 {
		t.Fatalf("count = %v, want 1", resp["count"])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUserWalletPatchSetsValueLimit：user 钱包 PATCH 设值 limit 落库形状。
func TestUserWalletPatchSetsValueLimit(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	fifty := int64(50)
	// ensure row（全 3 参：id + COALESCE($2,0) + COALESCE($3,'warn')；本请求
	// balance/policy 缺省 ⇒ $2/$3 为 nil 值）
	mock.ExpectExec("INSERT INTO user_credit_wallets").
		WithArgs(42, (*int64)(nil), (*string)(nil)).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	// limit set value (JSON number → concrete 50)
	mock.ExpectExec("UPDATE user_credit_wallets SET credit_limit_credits = \\$2").
		WithArgs(42, fifty).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	// read back
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\)").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(0), &fifty, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/users/42/wallet", `{"credit_limit_credits": 50}`)
	w := httptest.NewRecorder()

	h.updateUserWallet(w, req, 42)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUserWalletPatchTriStateLimitNull：limit 设 NULL（JSON null）落库形状。
func TestUserWalletPatchTriStateLimitNull(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	// ensure row（no balance/policy change ⇒ driver 仍传全 3 参（$2/$3 为 nil 值））
	mock.ExpectExec("INSERT INTO user_credit_wallets").
		WithArgs(42, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	// limit set NULL（"unlimited" 哨兵 ⇒ SET credit_limit_credits = NULL）
	mock.ExpectExec("UPDATE user_credit_wallets SET credit_limit_credits = NULL").
		WithArgs(42).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\)").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(0), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/users/42/wallet", `{"credit_limit_credits": "unlimited"}`)
	w := httptest.NewRecorder()

	h.updateUserWallet(w, req, 42)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", w.Code, w.Body.String())
	}
	// 响应 wallet.credit_limit_credits 必须是 null（三态「设 NULL」落库后的读回）。
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response not json: %v", err)
	}
	if wallet, ok := resp["wallet"].(map[string]any); !ok {
		t.Fatalf("response missing wallet: %v", resp)
	} else if v, exists := wallet["credit_limit_credits"]; !exists || v != nil {
		t.Fatalf("credit_limit_credits = %v (exists=%v), want null", v, exists)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUserModelPolicyRouteGuard：非 super_admin 触碰 user 级策略 403。
// 走 handleUsers 真入口：tenant_admin（带租户作用域）通过 requireUserManager
// 后命中 model-policies 分支守卫 ⇒ 403 且零 SQL。
func TestUserModelPolicyRouteGuard(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	req := httptest.NewRequest(http.MethodPost, "/api/users/42/model-policies", strings.NewReader(`{"canonical_name":"x"}`))
	req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
		Username: "tenantadmin", Role: "tenant_admin", TenantID: "acme",
	}))
	req.URL.Path = "/api/users/42/model-policies"
	w := httptest.NewRecorder()

	h.handleUsers(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s, want 403 (model policy management is super_admin only)", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("no SQL should run when the role guard rejects: %v", err)
	}
}

var _ = pgx.ErrNoRows // keep import if helpers change

// TestUserWalletRouteScopedAuthorization：2026-12-23 权限层级 —— 用户级额度属于
// 「用户操作」：tenant_admin 可管本租户用户、org_admin 仅可管本组织内 role=user；
// 越租户/越组织一律 403。用非法 JSON 体（400）证明通过了路由闸而未真正写钱包。
func TestUserWalletRouteScopedAuthorization(t *testing.T) {
	t.Run("tenant_admin same tenant passes gate", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		h.usersDB = mock
		mock.ExpectQuery("SELECT tenant_id, role, org_id FROM users WHERE id = \\$1").
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, nil))

		req := httptest.NewRequest(http.MethodPatch, "/api/users/42/wallet", strings.NewReader(`{`))
		req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
			Username: "tenantadmin", Role: RoleTenantAdmin, TenantID: "acme",
		}))
		w := httptest.NewRecorder()
		h.handleUsers(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s, want 400 (passed gate, invalid JSON)", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("tenant_admin cross tenant forbidden", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		h.usersDB = mock
		mock.ExpectQuery("SELECT tenant_id, role, org_id FROM users WHERE id = \\$1").
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("other", RoleUser, nil))

		req := httptest.NewRequest(http.MethodPatch, "/api/users/42/wallet", strings.NewReader(`{"credit_limit_credits": 50}`))
		req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
			Username: "tenantadmin", Role: RoleTenantAdmin, TenantID: "acme",
		}))
		w := httptest.NewRecorder()
		h.handleUsers(w, req)

		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d body=%s, want 403", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("org_admin own org user passes gate", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		h.usersDB = mock
		mock.ExpectQuery("SELECT tenant_id, role, org_id FROM users WHERE id = \\$1").
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, int32(7)))
		mock.ExpectQuery("SELECT org_id FROM users WHERE id = \\$1").
			WithArgs(9).
			WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(int32(7)))

		req := httptest.NewRequest(http.MethodPatch, "/api/users/42/wallet", strings.NewReader(`{`))
		req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
			Username: "orgadmin", Role: RoleOrgAdmin, TenantID: "acme", UserID: 9,
		}))
		w := httptest.NewRecorder()
		h.handleUsers(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s, want 400 (passed gate, invalid JSON)", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})

	t.Run("org_admin other org forbidden", func(t *testing.T) {
		h, mock, _ := newOrgsTestFixture(t)
		h.usersDB = mock
		mock.ExpectQuery("SELECT tenant_id, role, org_id FROM users WHERE id = \\$1").
			WithArgs(42).
			WillReturnRows(pgxmock.NewRows([]string{"tenant_id", "role", "org_id"}).AddRow("acme", RoleUser, int32(8)))
		mock.ExpectQuery("SELECT org_id FROM users WHERE id = \\$1").
			WithArgs(9).
			WillReturnRows(pgxmock.NewRows([]string{"org_id"}).AddRow(int32(7)))

		req := httptest.NewRequest(http.MethodPatch, "/api/users/42/wallet", strings.NewReader(`{"credit_limit_credits": 50}`))
		req = req.WithContext(context.WithValue(req.Context(), authContextKey{}, &AuthContext{
			Username: "orgadmin", Role: RoleOrgAdmin, TenantID: "acme", UserID: 9,
		}))
		w := httptest.NewRecorder()
		h.handleUsers(w, req)

		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d body=%s, want 403", w.Code, w.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("SQL shape mismatch: %v", err)
		}
	})
}

// TestTenantWalletPatchSetsLimit：租户级信用上限写点 PATCH /api/admin/tenants/{code}/wallet
// （2026-12-16 缺口 #7：此前只有零调用点的 maas.UpdateTenantCreditLimit/Policy）。
func TestTenantWalletPatchSetsLimit(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	fiveHundred := int64(500)
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM tenants").
		WithArgs("acme").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO tenant_credit_wallets").
		WithArgs("acme", (*int64)(nil), (*string)(nil)).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectExec("UPDATE tenant_credit_wallets SET credit_limit_credits = \\$2").
		WithArgs("acme", fiveHundred).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\)").
		WithArgs("acme").
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(20000), &fiveHundred, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/admin/tenants/acme/wallet", `{"credit_limit_credits":500}`)
	rec := httptest.NewRecorder()
	h.handleTenantWallet(rec, req, "acme")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"balance_credits":20000`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestTenantWalletPatchUnlimitedClearsLimit：credit_limit_credits="unlimited"
// ⇒ 事务内 SET NULL（2026-12-16 复审修复高-1 的后端配套契约）。
func TestTenantWalletPatchUnlimitedClearsLimit(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM tenants").
		WithArgs("acme").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO tenant_credit_wallets").
		WithArgs("acme", (*int64)(nil), (*string)(nil)).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectExec("UPDATE tenant_credit_wallets SET credit_limit_credits = NULL").
		WithArgs("acme").
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\)").
		WithArgs("acme").
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(20000), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/admin/tenants/acme/wallet", `{"credit_limit_credits":"unlimited"}`)
	rec := httptest.NewRecorder()
	h.handleTenantWallet(rec, req, "acme")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"credit_limit_credits":null`) {
		t.Fatalf("unlimited must clear limit in response, body=%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestTenantWalletMethodNotAllowedAllow：不支持的方法 405 且带 Allow 头。
func TestTenantWalletMethodNotAllowedAllow(t *testing.T) {
	h, _, _ := newOrgsTestFixture(t)
	req := superAdminReq(http.MethodDelete, "/api/admin/tenants/acme/wallet", "")
	rec := httptest.NewRecorder()
	h.handleTenantWallet(rec, req, "acme")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") || !strings.Contains(allow, "PATCH") {
		t.Fatalf("Allow header missing, got %q", allow)
	}
}

// TestTenantWalletMissingTenantReturns404：不存在租户 ⇒ 404 且写前短路。
func TestTenantWalletMissingTenantReturns404(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM tenants").
		WithArgs("nope").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))

	req := superAdminReq(http.MethodPatch, "/api/admin/tenants/nope/wallet", `{"credit_limit_credits":100}`)
	rec := httptest.NewRecorder()
	h.handleTenantWallet(rec, req, "nope")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d body=%s, want 404", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations (write after precheck?): %v", err)
	}
}

// TestCreateUser_EnsuresDefaultOrganizationWhenMissing：租户无默认组织时，
// 建用户前自动补建默认组织 + 钱包（缺口 §8：否则触发器 ensure_user_has_org
// 拒插 ⇒ 现网 500）。
func TestCreateUser_EnsuresDefaultOrganizationWhenMissing(t *testing.T) {
	h, mock := newUsersHandler(t)
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM tenants WHERE code = $1`)).
		WithArgs("newco").
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM organizations`)).
		WithArgs("newco").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO organizations`)).
		WithArgs("newco", "newco_default_org", pgxmock.AnyArg()).
		WillReturnRows(mock.NewRows([]string{"id"}).AddRow(123))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO org_credit_wallets`)).
		WithArgs(123, "newco").
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO users`)).
		WithArgs("newco", "u1", pgxmock.AnyArg(), "", "", RoleUser, []string{RoleUser}).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "created_at",
		}).AddRow(200, "newco", "u1", "", "", RoleUser, []string{RoleUser}, true, true, time.Now()))

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"u1","password":"ValidPass123","tenant_id":"newco","role":"user"}`)
	rec := httptest.NewRecorder()
	h.createUser(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("期望 201，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}
