package casdoor

// user_manager_change_password_test.go —— 2026-12-24 审计（F）判据：
//
// CasdoorUserManager.ChangePassword 的旧口令验证走 OAuth2 password grant。
// password grant 按「应用所属组织」查用户 ⇒ 配置应用（属配置组织）验证
// 其它组织用户的旧口令恒失败（跨组织用户永远改不了密码）。
// 口径：
//   - 用户属配置组织 ⇒ 用配置应用 client 验证（零额外管理 API 调用）；
//   - 用户属其它组织 ⇒ 复用登录路径的组织 OAuth 应用解析（orgOAuthClient）验证；
//   - 凭据类错误 ⇒ ErrInvalidCredentials；网络/5xx/无可用应用 ⇒ 服务故障（不误归凭据错）；
//   - 旧口令验证通过后 SetPassword 用 user.Owner/user.Name 全限定。

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

func TestCasdoorChangePassword_ConfigOrgUserUsesConfiguredClient(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "built-in", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("built-in", "alice", "uuid-1", "Alice", "a@x", false))
	})
	var tokenCalls []fakeTokenRequest
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		tokenCalls = append(tokenCalls, req)
		if req.ClientID == "cid" && req.ClientSecret == "csecret" && req.Username == "alice" && req.Password == "OldPass@123" {
			return http.StatusOK, fakeTokenSuccess("tok")
		}
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "invalid username or password")
	})
	fake.handle("/api/set-password", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	require.NoError(t, m.ChangePassword(context.Background(), 501, "OldPass@123", "NewPass@456"))

	// 同组织：不解析组织应用（零管理 API 调用）
	assert.Empty(t, fake.requests("/api/get-application"))
	assert.Empty(t, fake.requests("/api/get-cert"))
	require.Len(t, tokenCalls, 1)
	assert.Equal(t, "cid", tokenCalls[0].ClientID)

	reqs := fake.requests("/api/set-password")
	require.Len(t, reqs, 1)
	assert.Equal(t, "built-in", reqs[0].Form.Get("userOwner"))
	assert.Equal(t, "alice", reqs[0].Form.Get("userName"))
	assert.Equal(t, "OldPass@123", reqs[0].Form.Get("oldPassword"))
	assert.Equal(t, "NewPass@456", reqs[0].Form.Get("newPassword"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorChangePassword_CrossOrgUserUsesOrgOAuthApplication(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "tenant-a", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-1", "Alice", "a@x", false))
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		assert.Equal(t, "admin/tenant-a-app", r.URL.Query().Get("id"))
		casdoorOKData(w, fakeAppObj("tenant-a", "tenant-a-app", "tenant-a-cid", "tenant-a-secret", "", true, []string{"password"}, false))
	})
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "cert-built-in", "certificate": testCertPEM})
	})
	var tokenCalls []fakeTokenRequest
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		tokenCalls = append(tokenCalls, req)
		// 配置应用（属 built-in）认不出 tenant-a 用户（真机同款 invalid_grant）
		if req.ClientID == "cid" {
			return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
		}
		if req.ClientID == "tenant-a-cid" && req.ClientSecret == "tenant-a-secret" &&
			req.Username == "alice" && req.Password == "OldPass@123" {
			return http.StatusOK, fakeTokenSuccess("tok")
		}
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "invalid username or password")
	})
	fake.handle("/api/set-password", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	require.NoError(t, m.ChangePassword(context.Background(), 501, "OldPass@123", "NewPass@456"))

	// 跨组织：直接用所属组织的 OAuth 应用验旧口令（不先打配置应用）
	require.Len(t, tokenCalls, 1)
	assert.Equal(t, "tenant-a-cid", tokenCalls[0].ClientID)
	assert.Equal(t, "password", tokenCalls[0].GrantType)
	assert.Len(t, fake.requests("/api/get-application"), 1)
	assert.Len(t, fake.requests("/api/get-cert"), 1)

	reqs := fake.requests("/api/set-password")
	require.Len(t, reqs, 1)
	assert.Equal(t, "tenant-a", reqs[0].Form.Get("userOwner"))
	assert.Equal(t, "alice", reqs[0].Form.Get("userName"))
	assert.Equal(t, "NewPass@456", reqs[0].Form.Get("newPassword"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorChangePassword_WrongOldPasswordIsInvalidCredentials(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "built-in", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("built-in", "alice", "uuid-1", "Alice", "a@x", false))
	})
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "invalid username or password")
	})
	fake.handle("/api/set-password", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	err = m.ChangePassword(context.Background(), 501, "WrongPass@123", "NewPass@456")
	require.Error(t, err)
	assert.ErrorIs(t, err, authplugin.ErrInvalidCredentials)
	assert.Empty(t, fake.requests("/api/set-password"), "旧口令错误不得调用 set-password")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorChangePassword_NonCredentialFailureIsNotInvalidCredentials(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "built-in", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("built-in", "alice", "uuid-1", "Alice", "a@x", false))
	})
	fake.handle("/api/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		http.Error(w, "casdoor down", http.StatusServiceUnavailable)
	})

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	err = m.ChangePassword(context.Background(), 501, "OldPass@123", "NewPass@456")
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials), "服务故障不得误归成旧口令错误")
	assert.Contains(t, err.Error(), "verify old password in casdoor")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorChangePassword_CrossOrgNoUsableAppIsServiceError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "tenant-a", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-1", "Alice", "a@x", false))
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil) // 默认应用不存在
	})
	fake.handle("/api/get-organization-applications", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, []map[string]any{})
	})

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	err = m.ChangePassword(context.Background(), 501, "OldPass@123", "NewPass@456")
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials), "组织无可用应用是服务/配置故障，不是旧口令错误")
	assert.Contains(t, err.Error(), "no usable OAuth application")
	require.NoError(t, mock.ExpectationsWereMet())
}
