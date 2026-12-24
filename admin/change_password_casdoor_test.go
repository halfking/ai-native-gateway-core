package admin

// change_password_casdoor_test.go —— 2026-12-24 审计（F）判据：
//
// handleChangePassword 此前只校验/更新本地 password_hash：
//   - auth_provider=casdoor 时本地 hash 是随机占位 ⇒ 自改密恒 403（功能不可用）；
//   - native 认证 + casdoor user manager（211 现状）时只改本地，不写 Casdoor
//     ⇒ Casdoor 登录仍用旧口令。
//
// 口径：
//   - casdoor 认证 + casdoor manager ⇒ ChangePassword（权威源验旧口令 + 改密），
//     旧口令错 ⇒ 403 "old password is incorrect"，provider 失败 ⇒ 502 本地不改；
//   - native 认证 + casdoor manager ⇒ 本地 bcrypt 校验通过后 ResetPassword 镜像；
//   - 无 manager ⇒ 行为与以前逐字一致。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
	"golang.org/x/crypto/bcrypt"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

func changePasswordFixture(t *testing.T, authProvider string, um *fakeProviderUserManager) *Handler {
	t.Helper()
	cfg := &authplugin.PluginConfig{
		AuthProvider: authProvider,
		UserManager:  "native",
	}
	if um != nil {
		cfg.UserManager = "casdoor"
	}
	reg := authplugin.NewRegistry(cfg)
	if um != nil {
		if err := reg.RegisterUserManager(um); err != nil {
			t.Fatalf("RegisterUserManager: %v", err)
		}
	}
	return &Handler{registry: reg}
}

func casdoorChangePasswordReq(userID int) *http.Request {
	req := httptest.NewRequest(http.MethodPut, "/api/auth/change-password",
		strings.NewReader(`{"old_password":"OldPass@123","new_password":"NewPass@456"}`))
	return SetAuthContext(req, &AuthContext{UserID: userID, TenantID: "acme", Username: "alice", Role: "user", IsJWT: true})
}

func TestHandleChangePassword_CasdoorAuthUsesProviderChangePassword(t *testing.T) {
	um := &fakeProviderUserManager{}
	h := changePasswordFixture(t, "casdoor", um)
	mock := newMock(t)
	h.orgPolicyDB = mock

	// provider 验旧口令+改密成功后，本地只更新占位 hash 与 must_change_password
	mock.ExpectExec(`UPDATE users SET password_hash = \$1, must_change_password = FALSE, updated_at = now\(\) WHERE id = \$2`).
		WithArgs(pgxmock.AnyArg(), 7).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s，期望 200", w.Code, w.Body.String())
	}
	if len(um.changeCalls) != 1 {
		t.Fatalf("ChangePassword 调用次数 = %d，期望 1", len(um.changeCalls))
	}
	call := um.changeCalls[0]
	if call.id != 7 || call.old != "OldPass@123" || call.new != "NewPass@456" {
		t.Fatalf("ChangePassword 参数不对：%+v", call)
	}
	if len(um.resetCalls) != 0 {
		t.Fatalf("casdoor 认证不应走 ResetPassword；实际 %d 次", len(um.resetCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestHandleChangePassword_CasdoorAuthOldPasswordWrongReturns403(t *testing.T) {
	um := &fakeProviderUserManager{
		changeFn: func(context.Context, int, string, string) error {
			return authplugin.ErrInvalidCredentials
		},
	}
	h := changePasswordFixture(t, "casdoor", um)
	mock := newMock(t)
	h.orgPolicyDB = mock

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s，期望 403", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "old password is incorrect") {
		t.Fatalf("body=%s", w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("旧口令错误不得写本地：%v", err)
	}
}

func TestHandleChangePassword_CasdoorAuthProviderFailureReturns502WithoutLocalWrite(t *testing.T) {
	um := &fakeProviderUserManager{
		changeFn: func(context.Context, int, string, string) error {
			return errors.New("casdoor internal detail")
		},
	}
	h := changePasswordFixture(t, "casdoor", um)
	mock := newMock(t)
	h.orgPolicyDB = mock

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s，期望 502", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "casdoor internal detail") {
		t.Fatalf("响应不得回显 provider 内部错误：%s", w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("provider 失败不得写本地：%v", err)
	}
}

func TestHandleChangePassword_CasdoorAuthUnknownLocalUserFallsBackToLocal(t *testing.T) {
	// ErrNotFound = 无 Casdoor 映射的本地遗留用户：回落本地 bcrypt 校验。
	// 本地口令错误 ⇒ 403（证明回落路径真的跑了本地校验）。
	um := &fakeProviderUserManager{
		changeFn: func(context.Context, int, string, string) error {
			return authplugin.ErrNotFound
		},
	}
	h := changePasswordFixture(t, "casdoor", um)
	mock := newMock(t)
	h.orgPolicyDB = mock
	mock.ExpectQuery(`SELECT password_hash FROM users WHERE id = \$1`).
		WithArgs(7).
		WillReturnRows(mock.NewRows([]string{"password_hash"}).AddRow("not-a-bcrypt-hash"))

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "old password is incorrect") {
		t.Fatalf("status=%d body=%s，期望本地校验 403", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestHandleChangePassword_NativeAuthMirrorsResetToCasdoor(t *testing.T) {
	um := &fakeProviderUserManager{}
	h := changePasswordFixture(t, "native", um)
	mock := newMock(t)
	h.orgPolicyDB = mock
	hash := bcryptHashForTest(t, "OldPass@123")
	mock.ExpectQuery(`SELECT password_hash FROM users WHERE id = \$1`).
		WithArgs(7).
		WillReturnRows(mock.NewRows([]string{"password_hash"}).AddRow(hash))
	mock.ExpectExec(`UPDATE users SET password_hash = \$1, must_change_password = FALSE, updated_at = now\(\) WHERE id = \$2`).
		WithArgs(pgxmock.AnyArg(), 7).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s，期望 200", w.Code, w.Body.String())
	}
	if len(um.changeCalls) != 0 {
		t.Fatalf("native 认证不应走 ChangePassword；实际 %d 次", len(um.changeCalls))
	}
	if len(um.resetCalls) != 1 {
		t.Fatalf("ResetPassword 镜像调用次数 = %d，期望 1", len(um.resetCalls))
	}
	if um.resetCalls[0].id != 7 || um.resetCalls[0].pw != "NewPass@456" {
		t.Fatalf("ResetPassword 参数不对：%+v", um.resetCalls[0])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestHandleChangePassword_NativeAuthMirrorFailureReturns502WithoutLocalWrite(t *testing.T) {
	um := &fakeProviderUserManager{
		resetFn: func(context.Context, int, string) error {
			return errors.New("casdoor unavailable")
		},
	}
	h := changePasswordFixture(t, "native", um)
	mock := newMock(t)
	h.orgPolicyDB = mock
	hash := bcryptHashForTest(t, "OldPass@123")
	mock.ExpectQuery(`SELECT password_hash FROM users WHERE id = \$1`).
		WithArgs(7).
		WillReturnRows(mock.NewRows([]string{"password_hash"}).AddRow(hash))

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s，期望 502", w.Code, w.Body.String())
	}
	if len(um.resetCalls) != 1 {
		t.Fatalf("ResetPassword 镜像调用次数 = %d，期望 1", len(um.resetCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("镜像失败不得写本地：%v", err)
	}
}

func TestHandleChangePassword_NativeAuthRejectsOldPasswordMismatchBeforeMirror(t *testing.T) {
	um := &fakeProviderUserManager{}
	h := changePasswordFixture(t, "native", um)
	mock := newMock(t)
	h.orgPolicyDB = mock
	hash := bcryptHashForTest(t, "Different@999")
	mock.ExpectQuery(`SELECT password_hash FROM users WHERE id = \$1`).
		WithArgs(7).
		WillReturnRows(mock.NewRows([]string{"password_hash"}).AddRow(hash))

	w := httptest.NewRecorder()
	h.handleChangePassword(w, casdoorChangePasswordReq(7))

	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s，期望 403", w.Code, w.Body.String())
	}
	if len(um.resetCalls) != 0 {
		t.Fatalf("本地旧口令校验失败不得调用 ResetPassword；实际 %d 次", len(um.resetCalls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// bcryptHashForTest 生成与用户口令对应的 bcrypt 哈希（本地校验路径用）。
func bcryptHashForTest(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	return string(hash)
}
