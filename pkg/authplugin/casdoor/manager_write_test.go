package casdoor

// manager_write_test.go —— 2026-12-18（管理台写路径接 provider 族轮）判据。
//
// 钉住语义（每条对应本轮本地 Casdoor 实测 + 设计承诺）：
//   ① 本地 users.id 经 auth_id_mapping.metadata.users_id 解析；无映射 ⇒ ErrNotFound；
//   ② 映射在但 Casdoor 侧用户缺失 ⇒ 普通 error（不是 ErrNotFound，管理台 fail-closed）；
//   ③ CreateUser：owner = req.TenantID（不是硬编码配置组织）；角色写进 RBAC 角色
//      成员（super_admin ↔ admin、tenant_admin ↔ tenant_admin），不再用 Type=admin-user；
//   ④ UpdateUser：口令仅显式传入时写（get-user 的掩码 "***" 不得回写）；
//   ⑤ DeleteUser：先摘受管角色成员再删用户，最后删映射；Casdoor 已无用户 ⇒ 幂等清理；
//   ⑥ ResetPassword：/api/set-password 且 oldPassword 为空（管理员重置，实测可用）；
//   ⑦ LinkLocalUser：把 users.id 写进 metadata.users_id，0 行 ⇒ 报错；
//   ⑧ TenantManager.CreateTenant：组织 + 默认应用（Casdoor 要求组织至少一个应用
//      才能建用户）；应用建失败要补偿删组织；重复组织 ⇒ ErrConflict；
//   ⑨ TenantManager.UpdateTenant：Name / DisplayName 都落到 org.DisplayName；
//   ⑩ 凭据走 HTTP Basic 头（不进 URL）。

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// ── 假 Casdoor HTTP 服务 ────────────────────────────────────────────────

type fakeCasdoorRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
	Form   url.Values
	Auth   string
}

type fakeCasdoorServer struct {
	t        *testing.T
	mu       sync.Mutex
	reqs     []fakeCasdoorRequest
	handlers map[string]func(w http.ResponseWriter, r *http.Request, body []byte)
	server   *httptest.Server
}

func newFakeCasdoorServer(t *testing.T) *fakeCasdoorServer {
	t.Helper()
	f := &fakeCasdoorServer{
		t:        t,
		handlers: map[string]func(w http.ResponseWriter, r *http.Request, body []byte){},
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form := url.Values{}
		ct := r.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
			if v, err := url.ParseQuery(string(raw)); err == nil {
				form = v
			}
		} else if strings.HasPrefix(ct, "multipart/form-data") {
			// SDK 的 SetPassword 等 isForm 请求走 multipart/form-data（非 urlencoded）
			if _, params, err := mime.ParseMediaType(ct); err == nil {
				mr := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
				for {
					part, perr := mr.NextPart()
					if perr != nil {
						break
					}
					pb, _ := io.ReadAll(part)
					form.Add(part.FormName(), string(pb))
				}
			}
		}
		rec := fakeCasdoorRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.Query(),
			Body:   raw,
			Form:   form,
			Auth:   r.Header.Get("Authorization"),
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, rec)
		h := f.handlers[r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			http.Error(w, "no fake handler for "+r.URL.Path, http.StatusNotFound)
			return
		}
		h(w, r, raw)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeCasdoorServer) handle(path string, fn func(w http.ResponseWriter, r *http.Request, body []byte)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = fn
}

func (f *fakeCasdoorServer) requests(path string) []fakeCasdoorRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeCasdoorRequest, 0)
	for _, r := range f.reqs {
		if r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func casdoorOKData(w http.ResponseWriter, data any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "msg": "", "data": data})
}

func casdoorOKAffected(w http.ResponseWriter) {
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "msg": "", "data": "Affected"})
}

func casdoorErrMsg(w http.ResponseWriter, msg string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "msg": msg, "data": nil})
}

func newTestCasdoorUserManager(t *testing.T, endpoint string, db DB) *CasdoorUserManager {
	t.Helper()
	cfg := &authplugin.CasdoorConfig{
		Endpoint:     endpoint,
		ClientID:     "cid",
		ClientSecret: "csecret",
		Organization: "built-in",
		Application:  "gw-app",
	}
	m, err := NewCasdoorUserManager(cfg, nil)
	require.NoError(t, err)
	if db != nil {
		m.idMapper = NewIDMapper(db)
	}
	return m
}

func newTestCasdoorTenantManager(t *testing.T, endpoint string) *CasdoorTenantManager {
	t.Helper()
	cfg := &authplugin.CasdoorConfig{
		Endpoint:     endpoint,
		ClientID:     "cid",
		ClientSecret: "csecret",
		Organization: "built-in",
		Application:  "gw-app",
	}
	m, err := NewCasdoorTenantManager(cfg)
	require.NoError(t, err)
	return m
}

func expectResolveLocalUser(mock pgxmock.PgxPoolIface, localUserID int, internalID int, externalID, tenantID, username string) {
	mock.ExpectQuery(`SELECT internal_id, external_id, tenant_id, username\s+FROM auth_id_mapping\s+WHERE provider = 'casdoor' AND metadata->>'users_id' = \$1`).
		WithArgs(strconv.Itoa(localUserID)).
		WillReturnRows(mock.NewRows([]string{"internal_id", "external_id", "tenant_id", "username"}).
			AddRow(internalID, externalID, tenantID, username))
}

func expectMappingCacheUpsert(mock pgxmock.PgxPoolIface, provider, externalID, tenantID, username, displayName, email string, internalID int) {
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs(provider, externalID, tenantID).
		WillReturnRows(mock.NewRows([]string{"internal_id"}).AddRow(internalID))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(internalID, provider, externalID, displayName, email, username).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
}

func userJSON(owner, name, id, displayName, email string, forbidden bool, roleNames ...string) map[string]any {
	roles := make([]map[string]any, 0, len(roleNames))
	for _, rn := range roleNames {
		roles = append(roles, map[string]any{"owner": owner, "name": rn})
	}
	return map[string]any{
		"owner":       owner,
		"name":        name,
		"id":          id,
		"displayName": displayName,
		"email":       email,
		"type":        "normal-user",
		"isForbidden": forbidden,
		"password":    "***",
		"roles":       roles,
	}
}

// ── ① / ②：本地 users.id 解析与 ErrNotFound 边界 ─────────────────────────

func TestCasdoorUpdateUser_NoMappingReturnsErrNotFound(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	mock.ExpectQuery(`SELECT internal_id, external_id, tenant_id, username`).
		WithArgs("999").
		WillReturnError(pgx.ErrNoRows)

	fake := newFakeCasdoorServer(t)
	m := newTestCasdoorUserManager(t, fake.server.URL, mock)

	enabled := true
	_, err = m.UpdateUser(context.Background(), 999, &authplugin.UpdateUserRequest{Enabled: &enabled})
	require.Error(t, err)
	assert.ErrorIs(t, err, authplugin.ErrNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorUpdateUser_MappedButMissingInCasdoorIsNotErrNotFound(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "acme", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil) // Casdoor 侧用户不存在 ⇒ status ok + data null
	})
	m := newTestCasdoorUserManager(t, fake.server.URL, mock)

	enabled := true
	_, err = m.UpdateUser(context.Background(), 501, &authplugin.UpdateUserRequest{Enabled: &enabled})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrNotFound), "映射在、真源缺失不能退化成 ErrNotFound（管理台会当 native 用户跳过）")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ④：UpdateUser 字段、掩码口令、角色成员同步、Basic 头 ────────────────────

func TestCasdoorUpdateUser_FieldsPasswordAndRoleMembership(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "acme", "alice")

	fake := newFakeCasdoorServer(t)
	currentUser := userJSON("acme", "alice", "uuid-1", "Old", "old@x", false)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		assert.Equal(t, "acme/alice", r.URL.Query().Get("id"))
		casdoorOKData(w, currentUser)
	})
	fake.handle("/api/get-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil) // 受管角色都不存在 ⇒ 需要时创建
	})
	fake.handle("/api/add-role", func(w http.ResponseWriter, r *http.Request, body []byte) {
		var role map[string]any
		_ = json.Unmarshal(body, &role)
		if name, _ := role["name"].(string); name == "tenant_admin" {
			// 模拟 Casdoor 在角色建好后把成员挂到用户返回里
			currentUser = userJSON("acme", "alice", "uuid-1", "New", "old@x", false, "tenant_admin")
		}
		casdoorOKAffected(w)
	})
	fake.handle("/api/update-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})

	expectMappingCacheUpsert(mock, "casdoor", "uuid-1", "acme", "alice", "New", "old@x", 7)

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	newName := "New"
	newRole := "tenant_admin"
	newPassword := "NewPass@123"
	got, err := m.UpdateUser(context.Background(), 501, &authplugin.UpdateUserRequest{
		DisplayName: &newName,
		Role:        &newRole,
		Password:    &newPassword,
	})
	require.NoError(t, err)
	assert.Equal(t, "tenant_admin", got.Role)
	assert.Equal(t, "New", got.DisplayName)

	// update-user 请求体：displayName/新口令；不是把 get-user 的掩码口令回写
	updReqs := fake.requests("/api/update-user")
	require.Len(t, updReqs, 1)
	var sent map[string]any
	require.NoError(t, json.Unmarshal(updReqs[0].Body, &sent))
	assert.Equal(t, "New", sent["displayName"])
	assert.Equal(t, "NewPass@123", sent["password"])
	assert.Equal(t, false, sent["isForbidden"])

	// 角色成员：tenant_admin 角色被创建且成员为 acme/alice；admin 角色不建（user 没要它）
	roleReqs := fake.requests("/api/add-role")
	require.Len(t, roleReqs, 1)
	var roleBody map[string]any
	require.NoError(t, json.Unmarshal(roleReqs[0].Body, &roleBody))
	assert.Equal(t, "acme", roleBody["owner"])
	assert.Equal(t, "tenant_admin", roleBody["name"])
	assert.Equal(t, []any{"acme/alice"}, roleBody["users"])

	// 凭据走 Basic 头、URL 不带 secret
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("cid:csecret"))
	for _, r := range fake.requests("/api/update-user") {
		assert.Equal(t, wantAuth, r.Auth)
		assert.NotContains(t, r.Query.Encode(), "csecret")
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ③：CreateUser owner=租户码、角色走 RBAC、重复用户映射 ErrConflict ─────────

func TestCasdoorCreateUser_UsesTenantOwnerAndRBACRole(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	var addUserBody map[string]any
	fake.handle("/api/add-user", func(w http.ResponseWriter, r *http.Request, body []byte) {
		_ = json.Unmarshal(body, &addUserBody)
		casdoorOKAffected(w)
	})
	fake.handle("/api/get-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})
	fake.handle("/api/add-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		assert.Equal(t, "acme/alice", r.URL.Query().Get("id"))
		casdoorOKData(w, userJSON("acme", "alice", "uuid-9", "Alice", "a@x", false, "admin"))
	})

	// MapOrCreate：无映射 ⇒ 插入
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-9", "acme").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery(`INSERT INTO auth_id_mapping`).
		WithArgs("uuid-9", "casdoor", "acme", "alice", "Alice", "a@x").
		WillReturnRows(mock.NewRows([]string{"internal_id"}).AddRow(33))

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	got, err := m.CreateUser(context.Background(), &authplugin.CreateUserRequest{
		TenantID:    "acme",
		Username:    "alice",
		Password:    "Passw0rd!",
		DisplayName: "Alice",
		Email:       "a@x",
		Role:        "super_admin",
		Enabled:     true,
	})
	require.NoError(t, err)
	assert.Equal(t, "super_admin", got.Role)
	assert.Equal(t, "uuid-9", got.ExternalID)

	assert.Equal(t, "acme", addUserBody["owner"], "owner 必须取 req.TenantID（多组织）")
	assert.Equal(t, "alice", addUserBody["name"])
	assert.Equal(t, "normal-user", addUserBody["type"], "角色不再用 Type=admin-user")
	assert.Equal(t, "Passw0rd!", addUserBody["password"])
	assert.Equal(t, false, addUserBody["isForbidden"])

	// super_admin ⇒ 创建角色 admin，成员 acme/alice
	roleReqs := fake.requests("/api/add-role")
	require.Len(t, roleReqs, 1)
	var roleBody map[string]any
	require.NoError(t, json.Unmarshal(roleReqs[0].Body, &roleBody))
	assert.Equal(t, "admin", roleBody["name"])
	assert.Equal(t, []any{"acme/alice"}, roleBody["users"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorCreateUser_DuplicateMapsErrConflict(t *testing.T) {
	fake := newFakeCasdoorServer(t)
	fake.handle("/api/add-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorErrMsg(w, "Username already exists")
	})
	m := newTestCasdoorUserManager(t, fake.server.URL, nil)

	_, err := m.CreateUser(context.Background(), &authplugin.CreateUserRequest{
		TenantID: "acme", Username: "alice", Password: "x", Enabled: true,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, authplugin.ErrConflict)
}

// ── ⑤：DeleteUser 先摘角色成员再删用户再删映射；用户已无 ⇒ 幂等 ─────────────

func TestCasdoorDeleteUser_RemovesRoleMembershipThenDeletesMapping(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "acme", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("acme", "alice", "uuid-1", "Alice", "a@x", false, "admin"))
	})
	fake.handle("/api/get-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch r.URL.Query().Get("id") {
		case "acme/admin":
			casdoorOKData(w, map[string]any{
				"owner": "acme", "name": "admin", "isEnabled": true,
				"users": []string{"acme/alice", "acme/bob"},
			})
		default:
			casdoorOKData(w, nil)
		}
	})
	fake.handle("/api/update-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})
	fake.handle("/api/delete-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})
	mock.ExpectExec(`DELETE FROM auth_id_mapping WHERE internal_id = \$1`).
		WithArgs(7).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	require.NoError(t, m.DeleteUser(context.Background(), 501))

	// 角色成员只剩 bob（alice 被摘掉）
	updRoleReqs := fake.requests("/api/update-role")
	require.Len(t, updRoleReqs, 1)
	var roleBody map[string]any
	require.NoError(t, json.Unmarshal(updRoleReqs[0].Body, &roleBody))
	assert.Equal(t, []any{"acme/bob"}, roleBody["users"])

	// 顺序：角色成员更新先于删用户
	order := make([]string, 0)
	fake.mu.Lock()
	for _, r := range fake.reqs {
		order = append(order, r.Path)
	}
	fake.mu.Unlock()
	idxUpdateRole, idxDeleteUser := -1, -1
	for i, p := range order {
		if p == "/api/update-role" {
			idxUpdateRole = i
		}
		if p == "/api/delete-user" {
			idxDeleteUser = i
		}
	}
	require.NotEqual(t, -1, idxUpdateRole)
	require.NotEqual(t, -1, idxDeleteUser)
	assert.Less(t, idxUpdateRole, idxDeleteUser)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorDeleteUser_IdempotentWhenUserAlreadyGone(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "acme", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})
	fake.handle("/api/get-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})
	mock.ExpectExec(`DELETE FROM auth_id_mapping WHERE internal_id = \$1`).
		WithArgs(7).
		WillReturnResult(pgxmock.NewResult("DELETE", 1))

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	require.NoError(t, m.DeleteUser(context.Background(), 501))
	assert.Empty(t, fake.requests("/api/delete-user"), "Casdoor 侧已无用户 ⇒ 不调 delete-user")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑥：ResetPassword 走 /api/set-password（空旧口令）────────────────────────

func TestCasdoorResetPassword_UsesSetPasswordWithEmptyOldPassword(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "acme", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("acme", "alice", "uuid-1", "Alice", "a@x", false))
	})
	fake.handle("/api/set-password", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	require.NoError(t, m.ResetPassword(context.Background(), 501, "ResetPass@123"))

	reqs := fake.requests("/api/set-password")
	require.Len(t, reqs, 1)
	assert.Equal(t, "acme", reqs[0].Form.Get("userOwner"))
	assert.Equal(t, "alice", reqs[0].Form.Get("userName"))
	assert.Equal(t, "", reqs[0].Form.Get("oldPassword"))
	assert.Equal(t, "ResetPass@123", reqs[0].Form.Get("newPassword"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑦：LinkLocalUser ──────────────────────────────────────────────────────

func TestCasdoorLinkLocalUser_WritesUsersIDIntoMetadata(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	mock.ExpectExec(`UPDATE auth_id_mapping\s+SET metadata = COALESCE\(metadata, '\{\}'::jsonb\) \|\| jsonb_build_object\('users_id', \$3::int\)`).
		WithArgs("uuid-1", "acme", 501).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	m := newTestCasdoorUserManager(t, "http://127.0.0.1:1", mock)
	require.NoError(t, m.LinkLocalUser(context.Background(), "uuid-1", "acme", 501))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCasdoorLinkLocalUser_NoMappingRowIsError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs("uuid-1", "acme", 501).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	m := newTestCasdoorUserManager(t, "http://127.0.0.1:1", mock)
	err = m.LinkLocalUser(context.Background(), "uuid-1", "acme", 501)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found while linking")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑧ / ⑨：TenantManager ──────────────────────────────────────────────────

func TestCasdoorTenantCreate_CreatesOrganizationAndDefaultApplication(t *testing.T) {
	fake := newFakeCasdoorServer(t)
	fake.handle("/api/add-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})
	fake.handle("/api/add-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})
	fake.handle("/api/get-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "acme", "displayName": "Acme Corp"})
	})

	m := newTestCasdoorTenantManager(t, fake.server.URL)
	got, err := m.CreateTenant(context.Background(), &authplugin.CreateTenantRequest{
		ID: "acme", Name: "Acme Corp",
	})
	require.NoError(t, err)
	assert.Equal(t, "acme", got.ID)
	assert.Equal(t, "Acme Corp", got.DisplayName)

	// 组织：owner=admin, name=code, displayName=name
	orgReqs := fake.requests("/api/add-organization")
	require.Len(t, orgReqs, 1)
	var orgBody map[string]any
	require.NoError(t, json.Unmarshal(orgReqs[0].Body, &orgBody))
	assert.Equal(t, "admin", orgBody["owner"])
	assert.Equal(t, "acme", orgBody["name"])
	assert.Equal(t, "Acme Corp", orgBody["displayName"])

	// 默认应用：Casdoor 建用户要求组织至少一个应用
	appReqs := fake.requests("/api/add-application")
	require.Len(t, appReqs, 1)
	var appBody map[string]any
	require.NoError(t, json.Unmarshal(appReqs[0].Body, &appBody))
	assert.Equal(t, "acme-app", appBody["name"])
	assert.Equal(t, "acme", appBody["organization"])
	assert.Equal(t, true, appBody["enablePassword"])
}

func TestCasdoorTenantCreate_ConflictMapsErrConflict(t *testing.T) {
	fake := newFakeCasdoorServer(t)
	fake.handle("/api/add-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorErrMsg(w, `pq: duplicate key value violates unique constraint "organization_pkey" (23505)`)
	})

	m := newTestCasdoorTenantManager(t, fake.server.URL)
	_, err := m.CreateTenant(context.Background(), &authplugin.CreateTenantRequest{ID: "acme", Name: "Acme"})
	require.Error(t, err)
	assert.ErrorIs(t, err, authplugin.ErrConflict)
	assert.Empty(t, fake.requests("/api/add-application"), "冲突时不得建应用")
}

func TestCasdoorTenantCreate_CompensatesOrganizationWhenApplicationFails(t *testing.T) {
	fake := newFakeCasdoorServer(t)
	fake.handle("/api/add-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})
	fake.handle("/api/add-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorErrMsg(w, "application add failed")
	})
	fake.handle("/api/delete-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKAffected(w)
	})

	m := newTestCasdoorTenantManager(t, fake.server.URL)
	_, err := m.CreateTenant(context.Background(), &authplugin.CreateTenantRequest{ID: "acme", Name: "Acme"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create default application")

	delReqs := fake.requests("/api/delete-organization")
	require.Len(t, delReqs, 1, "应用失败必须补偿删掉刚建的组织")
	assert.Equal(t, "admin/acme", delReqs[0].Query.Get("id"))
}

func TestCasdoorTenantUpdate_WritesDisplayNameFromEitherField(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  *authplugin.UpdateTenantRequest
	}{
		{"DisplayName", func() *authplugin.UpdateTenantRequest {
			v := "New Name"
			return &authplugin.UpdateTenantRequest{DisplayName: &v}
		}()},
		{"Name", func() *authplugin.UpdateTenantRequest {
			v := "New Name"
			return &authplugin.UpdateTenantRequest{Name: &v}
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeCasdoorServer(t)
			fake.handle("/api/get-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
				casdoorOKData(w, map[string]any{"owner": "admin", "name": "acme", "displayName": "Old Name"})
			})
			fake.handle("/api/update-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
				casdoorOKAffected(w)
			})
			m := newTestCasdoorTenantManager(t, fake.server.URL)
			got, err := m.UpdateTenant(context.Background(), "acme", tc.req)
			require.NoError(t, err)
			assert.Equal(t, "New Name", got.DisplayName)

			reqs := fake.requests("/api/update-organization")
			require.Len(t, reqs, 1)
			var body map[string]any
			require.NoError(t, json.Unmarshal(reqs[0].Body, &body))
			assert.Equal(t, "New Name", body["displayName"])
		})
	}
}

func TestCasdoorTenantGet_MissingIsErrNotFound(t *testing.T) {
	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-organization", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, nil)
	})
	m := newTestCasdoorTenantManager(t, fake.server.URL)
	_, err := m.GetTenant(context.Background(), "missing-org")
	require.Error(t, err)
	assert.ErrorIs(t, err, authplugin.ErrNotFound)
}

// ── 角色成员同步细节：已在角色里且目标一致 ⇒ 不写 update-role ──────────────

func TestCasdoorUpdateUser_RoleUnchangedDoesNotRewriteRole(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	expectResolveLocalUser(mock, 501, 7, "uuid-1", "acme", "alice")

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("acme", "alice", "uuid-1", "Alice", "a@x", false, "tenant_admin"))
	})
	fake.handle("/api/get-role", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch r.URL.Query().Get("id") {
		case "acme/tenant_admin":
			casdoorOKData(w, map[string]any{
				"owner": "acme", "name": "tenant_admin", "isEnabled": true,
				"users": []string{"acme/alice"},
			})
		default:
			casdoorOKData(w, nil)
		}
	})

	// 只改 role 为当前已生效的 tenant_admin：成员已在、admin 角色不存在且不该建 ⇒ 无任何角色写
	expectMappingCacheUpsert(mock, "casdoor", "uuid-1", "acme", "alice", "Alice", "a@x", 7)

	m := newTestCasdoorUserManager(t, fake.server.URL, mock)
	role := "tenant_admin"
	got, err := m.UpdateUser(context.Background(), 501, &authplugin.UpdateUserRequest{Role: &role})
	require.NoError(t, err)
	assert.Equal(t, "tenant_admin", got.Role)
	assert.Empty(t, fake.requests("/api/update-role"))
	assert.Empty(t, fake.requests("/api/add-role"))
	assert.Empty(t, fake.requests("/api/update-user"))
	require.NoError(t, mock.ExpectationsWereMet())
}
