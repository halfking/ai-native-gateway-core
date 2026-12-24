package admin

// provider_write_test.go —— 2026-12-18（管理台写路径接 provider 族轮）判据。
//
// 钉住双写语义（见 admin/provider_write.go 口径说明）：
//   ① 建用户成功：本地 INSERT 先落库 → Casdoor CreateUser → LinkLocalUser
//      （externalID, tenantID, users.id 三者对齐）；
//   ② 建用户 Casdoor 失败/冲突：回 502/409，且删掉刚落的本地行（不留
//      Casdoor 没有的本地用户）；哈希链失败同样回滚；
//   ③ 改用户 Casdoor 失败 ⇒ 502 且**不执行**本地 UPDATE；ErrNotFound（native
//      本地用户）⇒ 跳过外部、照写本地；
//   ④ 删用户 / 重置口令：Casdoor 失败 ⇒ 502 且本地不动；ErrNotFound ⇒ 仅本地；
//   ⑤ updateTenant 改名：Casdoor 失败 ⇒ 502 且不写本地；组织不存在
//      （ErrNotFound）⇒ 仅本地写；
//   ⑥ createTenant：本地 code 已存在 ⇒ 409 且不得到 Casdoor 建孤儿组织；
//      Casdoor 建组织失败 ⇒ 502；本地事务失败 ⇒ 补偿删刚建的 Casdoor 组织；
//      默认管理员 Casdoor 建号失败 ⇒ 回滚本地半成品租户 + 补偿删组织；
//   ⑦ 未选中 casdoor（registry nil 或 manager=别的名字）⇒ 管理台零外呼。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// ── 假 manager ──────────────────────────────────────────────────────────

type fakeProviderUserManager struct {
	name        string
	createCalls []*authplugin.CreateUserRequest
	updateCalls []struct {
		id  int
		req *authplugin.UpdateUserRequest
	}
	deleteCalls []int
	resetCalls  []struct {
		id int
		pw string
	}
	changeCalls []struct {
		id  int
		old string
		new string
	}
	linkCalls []struct {
		externalID string
		tenantID   string
		localID    int
	}
	createFn func(context.Context, *authplugin.CreateUserRequest) (*authplugin.User, error)
	updateFn func(context.Context, int, *authplugin.UpdateUserRequest) (*authplugin.User, error)
	deleteFn func(context.Context, int) error
	resetFn  func(context.Context, int, string) error
	changeFn func(context.Context, int, string, string) error
	linkFn   func(context.Context, string, string, int) error
}

func (f *fakeProviderUserManager) managerName() string {
	if f.name == "" {
		return "casdoor"
	}
	return f.name
}

func (f *fakeProviderUserManager) Name() string { return f.managerName() }

func (f *fakeProviderUserManager) GetUser(context.Context, int) (*authplugin.User, error) {
	return nil, errors.New("not used")
}
func (f *fakeProviderUserManager) GetUserByUsername(context.Context, string) (*authplugin.User, error) {
	return nil, errors.New("not used")
}
func (f *fakeProviderUserManager) GetUserByExternalID(context.Context, string) (*authplugin.User, error) {
	return nil, errors.New("not used")
}
func (f *fakeProviderUserManager) ListUsers(context.Context, *authplugin.UserFilter) ([]*authplugin.User, error) {
	return nil, errors.New("not used")
}
func (f *fakeProviderUserManager) CreateUser(ctx context.Context, req *authplugin.CreateUserRequest) (*authplugin.User, error) {
	f.createCalls = append(f.createCalls, req)
	if f.createFn != nil {
		return f.createFn(ctx, req)
	}
	return &authplugin.User{ExternalID: "uuid-default"}, nil
}
func (f *fakeProviderUserManager) UpdateUser(ctx context.Context, id int, req *authplugin.UpdateUserRequest) (*authplugin.User, error) {
	f.updateCalls = append(f.updateCalls, struct {
		id  int
		req *authplugin.UpdateUserRequest
	}{id, req})
	if f.updateFn != nil {
		return f.updateFn(ctx, id, req)
	}
	return &authplugin.User{ID: id}, nil
}
func (f *fakeProviderUserManager) DeleteUser(ctx context.Context, id int) error {
	f.deleteCalls = append(f.deleteCalls, id)
	if f.deleteFn != nil {
		return f.deleteFn(ctx, id)
	}
	return nil
}
func (f *fakeProviderUserManager) ResetPassword(ctx context.Context, id int, newPassword string) error {
	f.resetCalls = append(f.resetCalls, struct {
		id int
		pw string
	}{id, newPassword})
	if f.resetFn != nil {
		return f.resetFn(ctx, id, newPassword)
	}
	return nil
}
func (f *fakeProviderUserManager) ChangePassword(ctx context.Context, id int, oldPassword, newPassword string) error {
	f.changeCalls = append(f.changeCalls, struct {
		id  int
		old string
		new string
	}{id, oldPassword, newPassword})
	if f.changeFn != nil {
		return f.changeFn(ctx, id, oldPassword, newPassword)
	}
	return nil
}
func (f *fakeProviderUserManager) UpdateLastLogin(context.Context, int) error { return nil }
func (f *fakeProviderUserManager) SupportsFeature(authplugin.UserFeature) bool {
	return false
}
func (f *fakeProviderUserManager) LinkLocalUser(ctx context.Context, externalID, tenantID string, localUserID int) error {
	f.linkCalls = append(f.linkCalls, struct {
		externalID string
		tenantID   string
		localID    int
	}{externalID, tenantID, localUserID})
	if f.linkFn != nil {
		return f.linkFn(ctx, externalID, tenantID, localUserID)
	}
	return nil
}

type fakeProviderTenantManager struct {
	name        string
	createCalls []*authplugin.CreateTenantRequest
	updateCalls []struct {
		id  string
		req *authplugin.UpdateTenantRequest
	}
	deleteCalls []string
	createFn    func(context.Context, *authplugin.CreateTenantRequest) (*authplugin.Tenant, error)
	updateFn    func(context.Context, string, *authplugin.UpdateTenantRequest) (*authplugin.Tenant, error)
	deleteFn    func(context.Context, string) error
}

func (f *fakeProviderTenantManager) Name() string {
	if f.name == "" {
		return "casdoor"
	}
	return f.name
}

func (f *fakeProviderTenantManager) GetTenant(context.Context, string) (*authplugin.Tenant, error) {
	return nil, errors.New("not used")
}
func (f *fakeProviderTenantManager) ListTenants(context.Context, *authplugin.TenantFilter) ([]*authplugin.Tenant, error) {
	return nil, errors.New("not used")
}
func (f *fakeProviderTenantManager) CreateTenant(ctx context.Context, req *authplugin.CreateTenantRequest) (*authplugin.Tenant, error) {
	f.createCalls = append(f.createCalls, req)
	if f.createFn != nil {
		return f.createFn(ctx, req)
	}
	return &authplugin.Tenant{ID: req.ID, Name: req.Name}, nil
}
func (f *fakeProviderTenantManager) UpdateTenant(ctx context.Context, id string, req *authplugin.UpdateTenantRequest) (*authplugin.Tenant, error) {
	f.updateCalls = append(f.updateCalls, struct {
		id  string
		req *authplugin.UpdateTenantRequest
	}{id, req})
	if f.updateFn != nil {
		return f.updateFn(ctx, id, req)
	}
	return &authplugin.Tenant{ID: id}, nil
}
func (f *fakeProviderTenantManager) DeleteTenant(ctx context.Context, id string) error {
	f.deleteCalls = append(f.deleteCalls, id)
	if f.deleteFn != nil {
		return f.deleteFn(ctx, id)
	}
	return nil
}
func (f *fakeProviderTenantManager) EnableTenant(context.Context, string) error  { return nil }
func (f *fakeProviderTenantManager) DisableTenant(context.Context, string) error { return nil }
func (f *fakeProviderTenantManager) SupportsFeature(authplugin.TenantFeature) bool {
	return false
}

// newProviderWriteHandler 构造带 registry（manager 名为 casdoor）的 handler。
func newProviderWriteHandler(t *testing.T, um authplugin.UserManager, tm authplugin.TenantManager, mock pgxmock.PgxPoolIface) *Handler {
	t.Helper()
	cfg := &authplugin.PluginConfig{}
	if um != nil {
		cfg.UserManager = "casdoor"
	}
	if tm != nil {
		cfg.TenantManager = "casdoor"
	}
	reg := authplugin.NewRegistry(cfg)
	if um != nil {
		if err := reg.RegisterUserManager(um); err != nil {
			t.Fatalf("RegisterUserManager: %v", err)
		}
	}
	if tm != nil {
		if err := reg.RegisterTenantManager(tm); err != nil {
			t.Fatalf("RegisterTenantManager: %v", err)
		}
	}
	h := &Handler{registry: reg}
	if mock != nil {
		h.usersDB = mock
		h.tenantsDB = mock
	}
	return h
}

func newMock(t *testing.T) pgxmock.PgxPoolIface {
	t.Helper()
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	t.Cleanup(mock.Close)
	return mock
}

func createUserInsertExpect(mock pgxmock.PgxPoolIface) {
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM tenants WHERE code = $1`)).
		WithArgs("chenb").
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM organizations`)).
		WithArgs("chenb").
		WillReturnRows(mock.NewRows([]string{"id"}).AddRow(5))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO org_credit_wallets`)).
		WithArgs(5, "chenb").
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO users`)).
		WithArgs("chenb", "worker", pgxmock.AnyArg(), "Worker", "w@x", RoleUser, []string{RoleUser}).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "created_at",
		}).AddRow(90, "chenb", "worker", "Worker", "w@x", RoleUser, []string{RoleUser}, true, true, time.Now()))
}

// ── ①：建用户成功 + 链 users.id ──────────────────────────────────────────

func TestCasdoorDualWrite_CreateUser_SuccessLinksLocalUser(t *testing.T) {
	mock := newMock(t)
	createUserInsertExpect(mock)

	um := &fakeProviderUserManager{
		createFn: func(_ context.Context, req *authplugin.CreateUserRequest) (*authplugin.User, error) {
			return &authplugin.User{ID: 90, ExternalID: "uuid-9", TenantID: req.TenantID, Username: req.Username}, nil
		},
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"worker","password":"Grant#Chain2026","tenant_id":"chenb","role":"user","display_name":"Worker","email":"w@x"}`)
	rec := httptest.NewRecorder()
	h.createUser(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("期望 201，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.createCalls) != 1 {
		t.Fatalf("CreateUser 调用次数 = %d，期望 1", len(um.createCalls))
	}
	got := um.createCalls[0]
	if got.TenantID != "chenb" || got.Username != "worker" || got.Role != RoleUser || !got.Enabled {
		t.Fatalf("CreateUserRequest 参数不对：%+v", got)
	}
	if len(um.linkCalls) != 1 {
		t.Fatalf("LinkLocalUser 调用次数 = %d，期望 1", len(um.linkCalls))
	}
	link := um.linkCalls[0]
	if link.externalID != "uuid-9" || link.tenantID != "chenb" || link.localID != 90 {
		t.Fatalf("LinkLocalUser 参数不对：%+v", link)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// ── ②：Casdoor 失败/冲突/链失败 ⇒ 回滚本地行 ─────────────────────────────

func TestCasdoorDualWrite_CreateUser_ProviderFailureRollsBackLocalRow(t *testing.T) {
	mock := newMock(t)
	createUserInsertExpect(mock)
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM users WHERE id = $1`)).
		WithArgs(90).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	um := &fakeProviderUserManager{
		createFn: func(context.Context, *authplugin.CreateUserRequest) (*authplugin.User, error) {
			return nil, errors.New("casdoor internal detail")
		},
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"worker","password":"Grant#Chain2026","tenant_id":"chenb","role":"user","display_name":"Worker","email":"w@x"}`)
	rec := httptest.NewRecorder()
	h.createUser(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "casdoor internal detail") {
		t.Fatalf("响应不得回显 provider 内部错误：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("期望本地行被回滚：%v", err)
	}
}

func TestCasdoorDualWrite_CreateUser_ConflictMaps409AndRollsBack(t *testing.T) {
	mock := newMock(t)
	createUserInsertExpect(mock)
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM users WHERE id = $1`)).
		WithArgs(90).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	um := &fakeProviderUserManager{
		createFn: func(context.Context, *authplugin.CreateUserRequest) (*authplugin.User, error) {
			return nil, fmt.Errorf("username exists: %w", authplugin.ErrConflict)
		},
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"worker","password":"Grant#Chain2026","tenant_id":"chenb","role":"user","display_name":"Worker","email":"w@x"}`)
	rec := httptest.NewRecorder()
	h.createUser(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("期望 409，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("冲突后本地行必须回滚：%v", err)
	}
}

func TestCasdoorDualWrite_CreateUser_LinkFailureRollsBack(t *testing.T) {
	mock := newMock(t)
	createUserInsertExpect(mock)
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM users WHERE id = $1`)).
		WithArgs(90).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	um := &fakeProviderUserManager{
		linkFn: func(context.Context, string, string, int) error {
			return errors.New("mapping update returned 0 rows")
		},
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"worker","password":"Grant#Chain2026","tenant_id":"chenb","role":"user","display_name":"Worker","email":"w@x"}`)
	rec := httptest.NewRecorder()
	h.createUser(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.linkCalls) != 3 {
		t.Fatalf("LinkLocalUser 重试次数 = %d，期望 3", len(um.linkCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("链失败后本地行必须回滚：%v", err)
	}
}

// ── ③：改用户 ────────────────────────────────────────────────────────────

func TestCasdoorDualWrite_UpdateUser_ProviderFailureDoesNotWriteLocal(t *testing.T) {
	mock := newMock(t)
	um := &fakeProviderUserManager{
		updateFn: func(context.Context, int, *authplugin.UpdateUserRequest) (*authplugin.User, error) {
			return nil, errors.New("casdoor down")
		},
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPut, "/api/users/77", `{"display_name":"New Name"}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 77)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.updateCalls) != 1 || um.updateCalls[0].id != 77 {
		t.Fatalf("UpdateUser 调用不对：%+v", um.updateCalls)
	}
	if req := um.updateCalls[0].req; req.DisplayName == nil || *req.DisplayName != "New Name" {
		t.Fatalf("UpdateUserRequest.DisplayName 不对：%+v", req)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("Casdoor 失败时不应触达本地 SQL：%v", err)
	}
}

func TestCasdoorDualWrite_UpdateUser_ErrNotFoundFallsBackToLocalOnly(t *testing.T) {
	mock := newMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users SET display_name = $1, updated_at = now() WHERE id = $2 RETURNING`)).
		WithArgs("New Name", 77).
		WillReturnRows(pgxmock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role", "roles",
			"enabled", "must_change_password", "last_login_at", "created_at", "org_id",
		}).AddRow(77, "chenb", "worker", "New Name", "", RoleUser, []string{RoleUser}, true, false, nil, time.Now(), nil))

	um := &fakeProviderUserManager{
		updateFn: func(context.Context, int, *authplugin.UpdateUserRequest) (*authplugin.User, error) {
			return nil, authplugin.ErrNotFound
		},
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPut, "/api/users/77", `{"display_name":"New Name"}`)
	rec := httptest.NewRecorder()
	h.updateUser(rec, req, 77)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200（native 本地用户仅写本地），实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// ── ④：删用户 / 重置口令 ─────────────────────────────────────────────────

func TestCasdoorDualWrite_DeleteUser_ProviderFailureDoesNotDeleteLocal(t *testing.T) {
	mock := newMock(t)
	um := &fakeProviderUserManager{
		deleteFn: func(context.Context, int) error { return errors.New("casdoor down") },
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodDelete, "/api/users/90", "")
	rec := httptest.NewRecorder()
	h.deleteUser(rec, req, 90)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.deleteCalls) != 1 || um.deleteCalls[0] != 90 {
		t.Fatalf("DeleteUser 调用不对：%+v", um.deleteCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("Casdoor 失败时不得删本地行：%v", err)
	}
}

func TestCasdoorDualWrite_DeleteUser_ErrNotFoundDeletesLocalOnly(t *testing.T) {
	mock := newMock(t)
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM users WHERE id = $1`)).
		WithArgs(90).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	um := &fakeProviderUserManager{
		deleteFn: func(context.Context, int) error { return authplugin.ErrNotFound },
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodDelete, "/api/users/90", "")
	rec := httptest.NewRecorder()
	h.deleteUser(rec, req, 90)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

func TestCasdoorDualWrite_ResetPassword_ProviderFailureDoesNotUpdateLocal(t *testing.T) {
	mock := newMock(t)
	um := &fakeProviderUserManager{
		resetFn: func(context.Context, int, string) error { return errors.New("casdoor down") },
	}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPost, "/api/users/90/reset-password", `{"password":"NewPass@123"}`)
	rec := httptest.NewRecorder()
	h.resetUserPassword(rec, req, 90)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.resetCalls) != 1 || um.resetCalls[0].id != 90 || um.resetCalls[0].pw != "NewPass@123" {
		t.Fatalf("ResetPassword 调用不对：%+v", um.resetCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("Casdoor 失败时不得改本地口令哈希：%v", err)
	}
}

func TestCasdoorDualWrite_ResetPassword_SuccessUpdatesLocal(t *testing.T) {
	mock := newMock(t)
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET password_hash = $1, must_change_password = TRUE, updated_at = now() WHERE id = $2`)).
		WithArgs(pgxmock.AnyArg(), 90).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	um := &fakeProviderUserManager{}
	h := newProviderWriteHandler(t, um, nil, mock)

	req := superAdminRequest(http.MethodPost, "/api/users/90/reset-password", `{"password":"NewPass@123"}`)
	rec := httptest.NewRecorder()
	h.resetUserPassword(rec, req, 90)

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.resetCalls) != 1 {
		t.Fatalf("ResetPassword 调用次数 = %d，期望 1", len(um.resetCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// ── ⑤：updateTenant 改名同步 ─────────────────────────────────────────────

func TestCasdoorDualWrite_UpdateTenant_RenameProviderFailureReturns502(t *testing.T) {
	withCommunityMode(t, false)
	mock := newMock(t)
	tm := &fakeProviderTenantManager{
		updateFn: func(context.Context, string, *authplugin.UpdateTenantRequest) (*authplugin.Tenant, error) {
			return nil, errors.New("casdoor down")
		},
	}
	h := newProviderWriteHandler(t, nil, tm, mock)

	req := superAdminRequest(http.MethodPut, "/api/admin/tenants/acme", `{"name":"Acme New"}`)
	rec := httptest.NewRecorder()
	h.updateTenant(rec, req, "acme")

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(tm.updateCalls) != 1 || tm.updateCalls[0].id != "acme" {
		t.Fatalf("UpdateTenant 调用不对：%+v", tm.updateCalls)
	}
	upd := tm.updateCalls[0].req
	if upd.Name == nil || *upd.Name != "Acme New" || upd.DisplayName == nil || *upd.DisplayName != "Acme New" {
		t.Fatalf("UpdateTenantRequest 不对：%+v", upd)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("Casdoor 失败时不得写本地租户：%v", err)
	}
}

func TestCasdoorDualWrite_UpdateTenant_RenameNotFoundStillWritesLocal(t *testing.T) {
	withCommunityMode(t, false)
	mock := newMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE tenants SET name = $1, updated_at = now() WHERE code = $2 RETURNING code, name, status, description, contact_email, created_at, updated_at`)).
		WithArgs("Acme New", "acme").
		WillReturnRows(mock.NewRows([]string{
			"code", "name", "status", "description", "contact_email", "created_at", "updated_at",
		}).AddRow("acme", "Acme New", "active", "", "", time.Now(), time.Now()))

	tm := &fakeProviderTenantManager{
		updateFn: func(context.Context, string, *authplugin.UpdateTenantRequest) (*authplugin.Tenant, error) {
			return nil, authplugin.ErrNotFound
		},
	}
	h := newProviderWriteHandler(t, nil, tm, mock)

	req := superAdminRequest(http.MethodPut, "/api/admin/tenants/acme", `{"name":"Acme New"}`)
	rec := httptest.NewRecorder()
	h.updateTenant(rec, req, "acme")

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200（Casdoor 无同名组织 ⇒ 仅本地写），实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"Acme New"`) {
		t.Fatalf("响应未反映新名称：%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// ── ⑥：createTenant 预检 / 失败补偿 / 回滚 ───────────────────────────────

func TestCasdoorDualWrite_CreateTenant_CodeExistsReturns409WithoutCasdoorCall(t *testing.T) {
	withCommunityMode(t, false)
	mock := newMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`)).
		WithArgs("acme2").
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(true))

	tm := &fakeProviderTenantManager{}
	h := newProviderWriteHandler(t, nil, tm, mock)

	req := superAdminRequest(http.MethodPost, "/api/admin/tenants", `{"code":"acme2","name":"Acme Two"}`)
	rec := httptest.NewRecorder()
	h.createTenant(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("期望 409，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(tm.createCalls) != 0 {
		t.Fatalf("本地 code 已存在时不得调 Casdoor CreateTenant：%+v", tm.createCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

func TestCasdoorDualWrite_CreateTenant_ProviderFailureReturns502NoLocal(t *testing.T) {
	withCommunityMode(t, false)
	mock := newMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`)).
		WithArgs("acme2").
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(false))

	tm := &fakeProviderTenantManager{
		createFn: func(context.Context, *authplugin.CreateTenantRequest) (*authplugin.Tenant, error) {
			return nil, errors.New("casdoor down")
		},
	}
	h := newProviderWriteHandler(t, nil, tm, mock)

	req := superAdminRequest(http.MethodPost, "/api/admin/tenants", `{"code":"acme2","name":"Acme Two"}`)
	rec := httptest.NewRecorder()
	h.createTenant(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(tm.createCalls) != 1 {
		t.Fatalf("CreateTenant 调用次数 = %d，期望 1", len(tm.createCalls))
	}
	if got := tm.createCalls[0]; got.ID != "acme2" || got.Name != "Acme Two" || got.DisplayName != "Acme Two" {
		t.Fatalf("CreateTenantRequest 不对：%+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("Casdoor 建组织失败后不应开始本地事务：%v", err)
	}
}

func TestCasdoorDualWrite_CreateTenant_LocalTxFailureCompensatesCasdoorOrg(t *testing.T) {
	withCommunityMode(t, false)
	mock := newMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`)).
		WithArgs("acme2").
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO tenants`)).
		WithArgs("acme2", "Acme Two", "active", "", "").
		WillReturnError(errors.New("insert tenants failed"))
	mock.ExpectRollback()

	tm := &fakeProviderTenantManager{}
	h := newProviderWriteHandler(t, nil, tm, mock)

	req := superAdminRequest(http.MethodPost, "/api/admin/tenants", `{"code":"acme2","name":"Acme Two"}`)
	rec := httptest.NewRecorder()
	h.createTenant(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("期望 500，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(tm.deleteCalls) != 1 || tm.deleteCalls[0] != "acme2" {
		t.Fatalf("本地事务失败必须补偿删 Casdoor 组织，deleteCalls=%v", tm.deleteCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

func TestCasdoorDualWrite_CreateTenant_DefaultAdminFailureRollsBackBoth(t *testing.T) {
	withCommunityMode(t, false)
	mock := newMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`)).
		WithArgs("acme2").
		WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO tenants`)).
		WithArgs("acme2", "Acme Two", "active", "", "").
		WillReturnRows(mock.NewRows([]string{
			"code", "name", "status", "description", "contact_email", "created_at", "updated_at",
		}).AddRow("acme2", "Acme Two", "active", "", "", time.Now(), time.Now()))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM organizations`)).
		WithArgs("acme2").
		WillReturnRows(mock.NewRows([]string{"id"}).AddRow(321))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO org_credit_wallets`)).
		WithArgs(321, "acme2").
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO users`)).
		WithArgs("acme2", DefaultTenantAdminUsername("acme2"), pgxmock.AnyArg(), "Acme Two 管理员", "", 321).
		WillReturnRows(mock.NewRows([]string{
			"id", "tenant_id", "username", "display_name", "email", "role",
			"enabled", "must_change_password", "created_at",
		}).AddRow(400, "acme2", DefaultTenantAdminUsername("acme2"), "Acme Two 管理员", "", RoleTenantAdmin, true, true, time.Now()))
	mock.ExpectCommit()
	// Casdoor 建默认管理员失败后的本地回滚（顺序固定）
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM users WHERE id = $1`)).
		WithArgs(400).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM org_credit_wallets WHERE org_id = $1`)).
		WithArgs(321).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM organizations WHERE id = $1`)).
		WithArgs(321).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM tenants WHERE code = $1`)).
		WithArgs("acme2").
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	um := &fakeProviderUserManager{
		createFn: func(context.Context, *authplugin.CreateUserRequest) (*authplugin.User, error) {
			return nil, errors.New("casdoor create admin failed")
		},
	}
	tm := &fakeProviderTenantManager{}
	h := newProviderWriteHandler(t, um, tm, mock)

	req := superAdminRequest(http.MethodPost, "/api/admin/tenants", `{"code":"acme2","name":"Acme Two"}`)
	rec := httptest.NewRecorder()
	h.createTenant(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("期望 502，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.createCalls) != 1 {
		t.Fatalf("CreateUser 调用次数 = %d，期望 1", len(um.createCalls))
	}
	if got := um.createCalls[0]; got.TenantID != "acme2" || got.Role != RoleTenantAdmin || !got.Enabled {
		t.Fatalf("默认管理员 CreateUserRequest 不对：%+v", got)
	}
	if len(tm.deleteCalls) != 1 || tm.deleteCalls[0] != "acme2" {
		t.Fatalf("默认管理员失败必须补偿删 Casdoor 组织，deleteCalls=%v", tm.deleteCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足（本地半成品租户必须回滚）：%v", err)
	}
}

// ── ⑦：未选中 casdoor ⇒ 零外呼 ───────────────────────────────────────────

func TestCasdoorDualWrite_NativeManagerDoesNotCallCasdoorHelpers(t *testing.T) {
	mock := newMock(t)
	createUserInsertExpect(mock)

	um := &fakeProviderUserManager{name: "native"}
	tm := &fakeProviderTenantManager{name: "native"}
	h := newProviderWriteHandler(t, um, tm, mock)
	// cfg 里选的是 "casdoor"，但注册的 manager Name()="native" ⇒ 不应当被当作 Casdoor。
	req := superAdminRequest(http.MethodPost, "/api/users",
		`{"username":"worker","password":"Grant#Chain2026","tenant_id":"chenb","role":"user","display_name":"Worker","email":"w@x"}`)
	rec := httptest.NewRecorder()
	h.createUser(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("期望 201，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(um.createCalls) != 0 || len(um.linkCalls) != 0 {
		t.Fatalf("非 casdoor manager 不应被外呼：create=%d link=%d", len(um.createCalls), len(um.linkCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}
