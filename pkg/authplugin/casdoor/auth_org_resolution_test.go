package casdoor

// auth_org_resolution_test.go —— 2026-12-18 多组织密码登录（方案 A）判据钉。
//
// 判据（对应 docs/CASDOOR-LOGIN-ORG-RESOLUTION-2026-12-18.md）：
//   ① 配置组织用户走原路径（不解析组织、不调管理 API），get-user 用
//      "owner/name" 限定（修复非配置组织查空）；
//   ② 跨组织用户：配置应用 invalid_grant ⇒ 按 auth_id_mapping 找候选组织 ⇒
//      get-application(admin/<org>-app) + get-cert(admin/cert-built-in) ⇒
//      用组织应用凭据重试 password grant ⇒ 用组织应用证书验签 ⇒ get-user(org/name)；
//   ③ 默认应用不可用（打码 "***" / 未启用 password / grantTypes 无 password /
//      组织不符）⇒ 列 get-organization-applications 挑可用者（确定性取名最小）；
//   ④ 组织无可用应用 ⇒ WARN + ErrInvalidCredentials，且负缓存（30s）避免重复打管理 API；
//   ⑤ 管理 API / 证书 API / DB 故障 ⇒ 服务故障（非 ErrInvalidCredentials），不写负缓存；
//   ⑥ 组织应用凭据错（invalid_grant）⇒ ErrInvalidCredentials；
//   ⑦ 缓存命中不重复解析；缓存 client 遇 invalid_client ⇒ 清缓存重取一次；
//   ⑧ 无候选组织（未镜像 / 属配置组织）⇒ ErrInvalidCredentials，不调管理 API。

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// ── 测试密钥与 JWT 签名 ─────────────────────────────────────────────────

var (
	testRSAMu    sync.Once
	testRSAKey   *rsa.PrivateKey
	testCertPEM  string
	testCertFail error
)

// testKeyMaterial 生成/复用一对 RSA 密钥与对应公钥 PEM（证书）。
func testKeyMaterial(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	testRSAMu.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			testCertFail = err
			return
		}
		der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		if err != nil {
			testCertFail = err
			return
		}
		testRSAKey = key
		testCertPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	})
	require.NoError(t, testCertFail, "generate test RSA key")
	return testRSAKey, testCertPEM
}

// signTestJWT 用 RS256 手工签一个 Casdoor 形态的 access token（只用标准库，
// 与 SDK 的 ParseJwtToken（jwt/v4 RS256）验签兼容）。
func signTestJWT(t *testing.T, key *rsa.PrivateKey, owner, name, id, displayName, email string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payloadJSON, err := json.Marshal(map[string]any{
		"owner":       owner,
		"name":        name,
		"id":          id,
		"displayName": displayName,
		"email":       email,
		"iss":         "http://fake-casdoor",
		"sub":         id,
		"iat":         time.Now().Add(-time.Minute).Unix(),
		"exp":         time.Now().Add(time.Hour).Unix(),
	})
	require.NoError(t, err)
	payload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := header + "." + payload
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	require.NoError(t, err)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// ── 假 Casdoor 端点辅助 ─────────────────────────────────────────────────

type fakeTokenRequest struct {
	ClientID     string
	ClientSecret string
	Username     string
	Password     string
	GrantType    string
}

func handleFakeTokenEndpoint(fake *fakeCasdoorServer, fn func(fakeTokenRequest) (int, map[string]any)) {
	fake.handle("/api/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request, body []byte) {
		form, _ := url.ParseQuery(string(body))
		req := fakeTokenRequest{
			ClientID:     form.Get("client_id"),
			ClientSecret: form.Get("client_secret"),
			Username:     form.Get("username"),
			Password:     form.Get("password"),
			GrantType:    form.Get("grant_type"),
		}
		status, payload := fn(req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	})
}

func fakeTokenSuccess(accessToken string) map[string]any {
	return map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    3600,
		"refresh_token": "refresh-1",
	}
}

func fakeTokenErr(code, desc string) map[string]any {
	return map[string]any{"error": code, "error_description": desc}
}

// fakeAppObj 构造 get-application / get-organization-applications 的应用对象。
func fakeAppObj(org, name, cid, csecret, cert string, enablePassword bool, grantTypes []string, disableSignin bool) map[string]any {
	return map[string]any{
		"owner":          "admin",
		"name":           name,
		"organization":   org,
		"clientId":       cid,
		"clientSecret":   csecret,
		"cert":           cert,
		"enablePassword": enablePassword,
		"grantTypes":     grantTypes,
		"disableSignin":  disableSignin,
	}
}

func newOrgAuthProvider(t *testing.T, endpoint string, db DB) *CasdoorAuthProvider {
	t.Helper()
	_, pubPEM := testKeyMaterial(t)
	cfg := &authplugin.CasdoorConfig{
		Endpoint:     endpoint,
		ClientID:     "gw-client",
		ClientSecret: "gw-secret",
		Organization: "built-in",
		Application:  "gw-app",
		Certificate:  pubPEM,
	}
	p, err := NewCasdoorAuthProvider(cfg, nil)
	require.NoError(t, err)
	if db != nil {
		p.idMapper = NewIDMapper(db)
		p.provisioner = newUserProvisioner(p.idMapper, nil)
	}
	return p
}

// expectOrgCandidates 钉候选组织查询（SQL 形状 + 参数）。
func expectOrgCandidates(mock pgxmock.PgxPoolIface, username string, orgs ...string) {
	rows := mock.NewRows([]string{"tenant_id"})
	for _, o := range orgs {
		rows.AddRow(o)
	}
	mock.ExpectQuery(`SELECT DISTINCT tenant_id\s+FROM auth_id_mapping`).
		WithArgs(username, "built-in", orgResolutionMaxOrgs).
		WillReturnRows(rows)
}

// expectAuthProvisioning 钉 Authenticate 成功路径的 DB 写入面：
// 租户状态检查（2026-12-24 审计 C）+ Authenticate 里一次 MapOrCreate +
// ensureLocalUser 里一次 MapOrCreate + metadata.users_id 反查 + users 基本信息
// 与角色镜像同步（role/roles 按 Casdoor 角色写）。
func expectAuthProvisioning(mock pgxmock.PgxPoolIface, externalID, tenantID, username, displayName, email, role string, mappingID, localID int) {
	mock.ExpectQuery(`SELECT status FROM tenants WHERE code = \$1`).
		WithArgs(tenantID).
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))
	expectMappingCacheUpsert(mock, "casdoor", externalID, tenantID, username, displayName, email, mappingID)
	expectMappingCacheUpsert(mock, "casdoor", externalID, tenantID, username, displayName, email, mappingID)
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(mappingID).
		WillReturnRows(mock.NewRows([]string{"users_id"}).AddRow(strconv.Itoa(localID)))
	mock.ExpectExec(`UPDATE users`).
		WithArgs(localID, displayName, email, role, []string{role}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))
}

func requestQueryValues(fake *fakeCasdoorServer, path, key string) []string {
	var out []string
	for _, r := range fake.requests(path) {
		out = append(out, r.Query.Get(key))
	}
	return out
}

// ── ①：配置组织用户走原路径 + get-user 用 owner/name 限定 ───────────────

func TestAuthenticate_ConfigOrgUser_NoOrgResolutionAndQualifiedGetUser(t *testing.T) {
	key, _ := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	accessToken := signTestJWT(t, key, "built-in", "alice", "uuid-alice", "Alice D", "alice@built-in.local")

	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		if req.ClientID == "gw-client" && req.ClientSecret == "gw-secret" && req.Username == "alice" && req.Password == "pw" {
			return http.StatusOK, fakeTokenSuccess(accessToken)
		}
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "invalid username or password")
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("built-in", "alice", "uuid-alice", "Alice D", "alice@built-in.local", false, "admin"))
	})

	expectAuthProvisioning(mock, "uuid-alice", "built-in", "alice", "Alice D", "alice@built-in.local", "super_admin", 501, 42)

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	res, err := p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.NoError(t, err)
	require.NotNil(t, res)

	assert.True(t, res.Success)
	assert.Equal(t, 42, res.UserID, "AuthResult.UserID 必须是本地 users.id（物化结果）")
	assert.Equal(t, "built-in", res.TenantID)
	assert.Equal(t, "alice", res.Username)
	assert.Equal(t, "uuid-alice", res.ExternalID)
	assert.Equal(t, "super_admin", res.Role, "admin 角色 ⇒ super_admin")
	assert.Equal(t, accessToken, res.Token)

	// 主路径成功：不该碰管理 API（应用/证书/组织应用列表），也不该查候选组织
	assert.Empty(t, fake.requests("/api/get-application"))
	assert.Empty(t, fake.requests("/api/get-cert"))
	assert.Empty(t, fake.requests("/api/get-organization-applications"))
	// get-user 必须带 "owner/name" 限定（不能是裸用户名）
	assert.Equal(t, []string{"built-in/alice"}, requestQueryValues(fake, "/api/get-user", "id"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ②：跨组织用户经组织 OAuth 应用登录成功 ─────────────────────────────

func TestAuthenticate_CrossOrgUser_SuccessViaOrgApplication(t *testing.T) {
	key, _ := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	orgToken := signTestJWT(t, key, "tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local")

	var tokenCalls []fakeTokenRequest
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		tokenCalls = append(tokenCalls, req)
		switch req.ClientID {
		case "gw-client":
			// 配置应用属 built-in：找不到 tenant-a 的用户（真机同款错误）
			return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
		case "tenant-a-cid":
			if req.ClientSecret == "tenant-a-secret" && req.Username == "alice" && req.Password == "pw" {
				return http.StatusOK, fakeTokenSuccess(orgToken)
			}
			return http.StatusBadRequest, fakeTokenErr("invalid_grant", "invalid username or password")
		default:
			t.Errorf("unexpected token client_id=%q", req.ClientID)
			return http.StatusBadRequest, fakeTokenErr("invalid_client", "unexpected client")
		}
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, fakeAppObj("tenant-a", "tenant-a-app", "tenant-a-cid", "tenant-a-secret", "", true, []string{"password", "refresh_token"}, false))
	})
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "cert-built-in", "certificate": testCertPEM})
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local", false, "tenant_admin"))
	})

	expectOrgCandidates(mock, "alice", "tenant-a")
	expectAuthProvisioning(mock, "uuid-alice", "tenant-a", "alice", "Alice T", "alice@tenant-a.local", "tenant_admin", 502, 43)

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	res, err := p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.NoError(t, err)
	require.NotNil(t, res)

	assert.Equal(t, 43, res.UserID)
	assert.Equal(t, "tenant-a", res.TenantID)
	assert.Equal(t, "tenant_admin", res.Role)
	assert.Equal(t, orgToken, res.Token)

	// 两次 password grant：先配置应用，再组织应用
	require.Len(t, tokenCalls, 2)
	assert.Equal(t, "gw-client", tokenCalls[0].ClientID)
	assert.Equal(t, "tenant-a-cid", tokenCalls[1].ClientID)
	assert.Equal(t, "password", tokenCalls[1].GrantType)

	// 管理 API 形状：默认应用 id=admin/<org>-app；证书 id=admin/cert-built-in
	assert.Equal(t, []string{"admin/tenant-a-app"}, requestQueryValues(fake, "/api/get-application", "id"))
	assert.Equal(t, []string{"admin/cert-built-in"}, requestQueryValues(fake, "/api/get-cert", "id"))
	// get-user 用组织应用 client 查 tenant-a/alice（不是 built-in/alice）
	assert.Equal(t, []string{"tenant-a/alice"}, requestQueryValues(fake, "/api/get-user", "id"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑦a：组织应用解析结果缓存（第二次登录不重复调管理 API）────────────────

func TestAuthenticate_OrgOAuthClientCachedAcrossLogins(t *testing.T) {
	key, _ := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	orgToken := signTestJWT(t, key, "tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local")

	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		if req.ClientID == "tenant-a-cid" {
			return http.StatusOK, fakeTokenSuccess(orgToken)
		}
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, fakeAppObj("tenant-a", "tenant-a-app", "tenant-a-cid", "tenant-a-secret", "", true, []string{"password"}, false))
	})
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "cert-built-in", "certificate": testCertPEM})
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local", false))
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)

	// 第一次登录：解析组织应用 + 证书
	expectOrgCandidates(mock, "alice", "tenant-a")
	expectAuthProvisioning(mock, "uuid-alice", "tenant-a", "alice", "Alice T", "alice@tenant-a.local", "user", 502, 43)
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.NoError(t, err)

	// 第二次登录：命正缓存 ⇒ 不再调 get-application / get-cert
	expectOrgCandidates(mock, "alice", "tenant-a")
	expectAuthProvisioning(mock, "uuid-alice", "tenant-a", "alice", "Alice T", "alice@tenant-a.local", "user", 502, 43)
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.NoError(t, err)

	assert.Len(t, fake.requests("/api/get-application"), 1, "正缓存命中后不应重复取应用")
	assert.Len(t, fake.requests("/api/get-cert"), 1, "正缓存命中后不应重复取证书")
	assert.Len(t, fake.requests("/api/get-user"), 2)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ③：默认应用不可用 ⇒ 列组织应用挑可用者（拒绝打码/禁用/缺 password/异组织）──

func TestAuthenticate_CrossOrgUser_FallsBackToOrgApplicationList(t *testing.T) {
	key, _ := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	orgToken := signTestJWT(t, key, "tenant-b", "bob", "uuid-bob", "Bob T", "bob@tenant-b.local")

	var tokenClients []string
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		tokenClients = append(tokenClients, req.ClientID)
		switch req.ClientID {
		case "gw-client":
			return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
		case "good-cid":
			if req.ClientSecret != "good-secret" {
				t.Errorf("good app used wrong secret")
			}
			return http.StatusOK, fakeTokenSuccess(orgToken)
		default:
			t.Errorf("unexpected token client_id=%q（打码/禁用/异组织应用不得被选中）", req.ClientID)
			return http.StatusBadRequest, fakeTokenErr("invalid_client", "unexpected client")
		}
	})
	// 默认应用被打码（非管理员视角 / 配置异常）
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, fakeAppObj("tenant-b", "tenant-b-app", "***", "***", "***", false, []string{}, false))
	})
	fake.handle("/api/get-organization-applications", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		assert.Equal(t, "tenant-b", r.URL.Query().Get("organization"))
		otherOrg := fakeAppObj("other-org", "tenant-b-001-otherorg", "otherorg-cid", "otherorg-secret", "", true, []string{"password"}, false)
		masked := fakeAppObj("tenant-b", "tenant-b-000-masked", "***", "***", "", false, []string{"password"}, false)
		disabled := fakeAppObj("tenant-b", "tenant-b-000-disabled", "disabled-cid", "disabled-secret", "", true, []string{"password"}, true)
		nopw := fakeAppObj("tenant-b", "tenant-b-000-nopw", "nopw-cid", "nopw-secret", "", true, []string{"authorization_code"}, false)
		good1 := fakeAppObj("tenant-b", "tenant-b-bbb-good", "good-cid", "good-secret", "", true, []string{"password", "refresh_token"}, false)
		good2 := fakeAppObj("tenant-b", "tenant-b-ccc-good", "third-cid", "third-secret", "", true, []string{"password"}, false)
		casdoorOKData(w, []map[string]any{nopw, otherOrg, masked, disabled, good2, good1})
	})
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "cert-built-in", "certificate": testCertPEM})
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-b", "bob", "uuid-bob", "Bob T", "bob@tenant-b.local", false))
	})

	expectOrgCandidates(mock, "bob", "tenant-b")
	expectAuthProvisioning(mock, "uuid-bob", "tenant-b", "bob", "Bob T", "bob@tenant-b.local", "user", 503, 44)

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	res, err := p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "bob", Password: "pw"})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 44, res.UserID)
	assert.Equal(t, "tenant-b", res.TenantID)

	assert.Equal(t, []string{"gw-client", "good-cid"}, tokenClients,
		"必须在可用应用里确定性取名字最小者（tenant-b-bbb-good），跳过打码/禁用/缺 password/异组织应用")
	assert.Len(t, fake.requests("/api/get-application"), 1)
	assert.Len(t, fake.requests("/api/get-organization-applications"), 1)
	assert.Equal(t, []string{"tenant-b/bob"}, requestQueryValues(fake, "/api/get-user", "id"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ④：无可用应用 ⇒ ErrInvalidCredentials + 负缓存 ───────────────────────

func TestAuthenticate_CrossOrgUser_NoUsableApp_NegativeCached(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	tokenCalls := 0
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		tokenCalls++
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})
	// 默认应用不存在（data: null）
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "msg": "", "data": nil})
	})
	// 组织里只有打码与禁用应用
	fake.handle("/api/get-organization-applications", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, []map[string]any{
			fakeAppObj("tenant-c", "tenant-c-masked", "***", "***", "", false, []string{}, false),
			fakeAppObj("tenant-c", "tenant-c-disabled", "d-cid", "d-secret", "", true, []string{"password"}, true),
			fakeAppObj("tenant-c", "tenant-c-nopw", "n-cid", "n-secret", "", true, []string{"refresh_token"}, false),
		})
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)

	expectOrgCandidates(mock, "carol", "tenant-c")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "carol", Password: "pw"})
	assert.ErrorIs(t, err, authplugin.ErrInvalidCredentials)
	assert.Len(t, fake.requests("/api/get-application"), 1)
	assert.Len(t, fake.requests("/api/get-organization-applications"), 1)
	assert.Len(t, fake.requests("/api/get-cert"), 0, "无可用应用不应继续取证书")
	assert.Equal(t, 1, tokenCalls, "无可用应用时不应再发组织应用 password grant")

	// 第二次：负缓存命中 ⇒ 不重复调管理 API
	expectOrgCandidates(mock, "carol", "tenant-c")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "carol", Password: "pw"})
	assert.ErrorIs(t, err, authplugin.ErrInvalidCredentials)
	assert.Len(t, fake.requests("/api/get-application"), 1, "负缓存内不应重复取应用")
	assert.Len(t, fake.requests("/api/get-organization-applications"), 1, "负缓存内不应重复列应用")
	assert.Equal(t, 2, tokenCalls)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑤a：管理 API 故障 ⇒ 服务故障（非 ErrInvalidCredentials），不写负缓存 ──

func TestAuthenticate_OrgFallback_ManagementAPIErrorIsServiceFault(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		http.Error(w, "upstream boom", http.StatusInternalServerError)
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)

	expectOrgCandidates(mock, "alice", "tenant-a")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials), "管理 API 5xx 不得归成凭据错：%v", err)
	assert.Contains(t, err.Error(), "casdoor organization password grant failed")

	// 服务故障不写负缓存 ⇒ 下一次仍会重试管理 API
	expectOrgCandidates(mock, "alice", "tenant-a")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials))
	assert.Len(t, fake.requests("/api/get-application"), 2, "服务故障不得写负缓存")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑤b：证书 API 故障 / 证书缺失 ⇒ 服务故障，不写负缓存 ────────────────────

func TestAuthenticate_OrgFallback_CertificateFailureIsServiceFault(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, fakeAppObj("tenant-a", "tenant-a-app", "tenant-a-cid", "tenant-a-secret", "", true, []string{"password"}, false))
	})
	// 证书接口报权限错（status:error ⇒ SDK 返回 error）
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorErrMsg(w, "Unauthorized operation")
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)

	expectOrgCandidates(mock, "alice", "tenant-a")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials), "证书 API 故障不得归成凭据错：%v", err)
	assert.Contains(t, err.Error(), "get certificate")

	expectOrgCandidates(mock, "alice", "tenant-a")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials))
	assert.Len(t, fake.requests("/api/get-cert"), 2, "证书故障不得写负缓存")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑤c：候选组织查询 DB 故障 ⇒ 服务故障 ─────────────────────────────────

func TestAuthenticate_OrgLookupDBErrorIsServiceFault(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})

	mock.ExpectQuery(`SELECT DISTINCT tenant_id`).
		WithArgs("alice", "built-in", orgResolutionMaxOrgs).
		WillReturnError(errors.New("connection refused"))

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials), "DB 故障不得归成凭据错：%v", err)
	assert.Contains(t, err.Error(), "org resolution lookup failed")
	assert.Empty(t, fake.requests("/api/get-application"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑥：组织应用凭据错（invalid_grant）⇒ ErrInvalidCredentials ─────────────

func TestAuthenticate_OrgAppCredentialError_ReturnsInvalidCredentials(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		if req.ClientID == "tenant-a-cid" {
			return http.StatusBadRequest, fakeTokenErr("invalid_grant",
				"invalid username or password: password or code is incorrect, you have 10 remaining chances")
		}
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, fakeAppObj("tenant-a", "tenant-a-app", "tenant-a-cid", "tenant-a-secret", "", true, []string{"password"}, false))
	})
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "cert-built-in", "certificate": testCertPEM})
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	expectOrgCandidates(mock, "alice", "tenant-a")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "wrong"})
	assert.ErrorIs(t, err, authplugin.ErrInvalidCredentials)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑦b：缓存 client 遇 invalid_client ⇒ 清缓存重取一次（secret 轮换）────

func TestAuthenticate_OrgFallback_CachedClientInvalidClientRefreshesOnce(t *testing.T) {
	key, pubPEM := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	orgToken := signTestJWT(t, key, "tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local")

	var tokenClients []string
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		tokenClients = append(tokenClients, req.ClientID)
		switch req.ClientID {
		case "gw-client":
			return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
		case "old-cid":
			return http.StatusBadRequest, fakeTokenErr("invalid_client", "invalid client secret")
		case "fresh-cid":
			if req.ClientSecret == "fresh-secret" {
				return http.StatusOK, fakeTokenSuccess(orgToken)
			}
			return http.StatusBadRequest, fakeTokenErr("invalid_client", "invalid client secret")
		default:
			return http.StatusBadRequest, fakeTokenErr("invalid_client", "unexpected client")
		}
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, fakeAppObj("tenant-a", "tenant-a-app", "fresh-cid", "fresh-secret", "", true, []string{"password"}, false))
	})
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "cert-built-in", "certificate": testCertPEM})
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local", false))
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	// 预置一个用旧 secret 的缓存 client（模拟 secret 轮换后缓存未过期）
	stale := casdoorsdk.NewClientWithConf(&casdoorsdk.AuthConfig{
		Endpoint:         fake.server.URL,
		ClientId:         "old-cid",
		ClientSecret:     "old-secret",
		Certificate:      pubPEM,
		OrganizationName: "tenant-a",
		ApplicationName:  "tenant-a-app",
	})
	p.orgAuth.put("tenant-a", stale)

	expectOrgCandidates(mock, "alice", "tenant-a")
	expectAuthProvisioning(mock, "uuid-alice", "tenant-a", "alice", "Alice T", "alice@tenant-a.local", "user", 502, 43)

	res, err := p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, orgToken, res.Token)
	assert.Equal(t, []string{"gw-client", "old-cid", "fresh-cid"}, tokenClients)
	assert.Len(t, fake.requests("/api/get-application"), 1, "invalid_client 后清缓存重取一次")
	assert.Len(t, fake.requests("/api/get-cert"), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑧：无候选组织（未镜像 / 属配置组织）⇒ ErrInvalidCredentials，不调管理 API ──

func TestAuthenticate_NoMappingCandidate_ReturnsInvalidCredentials(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	expectOrgCandidates(mock, "ghost") // 零行
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "ghost", Password: "pw"})
	assert.ErrorIs(t, err, authplugin.ErrInvalidCredentials)
	assert.Empty(t, fake.requests("/api/get-application"))
	assert.Empty(t, fake.requests("/api/get-organization-applications"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── 主路径非凭据错（5xx）⇒ 服务故障，且不查候选组织 ─────────────────────

func TestAuthenticate_PrimaryNonCredentialFailureSkipsOrgResolution(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		http.Error(w, "casdoor down", http.StatusServiceUnavailable)
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	// 没有 DB 期望：若代码错误地查候选组织，pgxmock 会报未预期查询
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, authplugin.ErrInvalidCredentials))
	assert.Contains(t, err.Error(), "casdoor password grant failed")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── 单元：casdoorUserRef / orgAppUsableForPasswordGrant / resolver TTL ───

func TestCasdoorUserRef(t *testing.T) {
	assert.Equal(t, "tenant-a/alice", casdoorUserRef(&casdoorsdk.Claims{User: casdoorsdk.User{Owner: "tenant-a", Name: "alice"}}))
	assert.Equal(t, "alice", casdoorUserRef(&casdoorsdk.Claims{User: casdoorsdk.User{Owner: "", Name: "alice"}}))
	assert.Equal(t, "tenant-a/alice", casdoorUserRef(&casdoorsdk.Claims{User: casdoorsdk.User{Owner: "tenant-a", Name: "tenant-a/alice"}}))
	assert.Equal(t, "", casdoorUserRef(nil))
}

func TestOrgAppUsableForPasswordGrant(t *testing.T) {
	ok := func() *casdoorsdk.Application {
		return &casdoorsdk.Application{
			Name: "org-app", Organization: "org",
			ClientId: "cid", ClientSecret: "csec",
			EnablePassword: true, GrantTypes: []string{"password"},
		}
	}
	assert.True(t, orgAppUsableForPasswordGrant("org", ok()))
	assert.True(t, orgAppUsableForPasswordGrant("org", &casdoorsdk.Application{
		Organization: "org", ClientId: "cid", ClientSecret: "csec",
		EnablePassword: true, GrantTypes: []string{"authorization_code", "Password"},
	}), "grantTypes 匹配应大小写无关")

	cases := map[string]func() *casdoorsdk.Application{
		"nil":             func() *casdoorsdk.Application { return nil },
		"org 不符":          func() *casdoorsdk.Application { a := ok(); a.Organization = "other"; return a },
		"空 clientId":      func() *casdoorsdk.Application { a := ok(); a.ClientId = ""; return a },
		"空 clientSecret":  func() *casdoorsdk.Application { a := ok(); a.ClientSecret = ""; return a },
		"打码 clientSecret": func() *casdoorsdk.Application { a := ok(); a.ClientSecret = "***"; return a },
		"打码 clientId":     func() *casdoorsdk.Application { a := ok(); a.ClientId = "***"; return a },
		"未启用 password":    func() *casdoorsdk.Application { a := ok(); a.EnablePassword = false; return a },
		"禁用登录":            func() *casdoorsdk.Application { a := ok(); a.DisableSignin = true; return a },
		"grantTypes 无 password": func() *casdoorsdk.Application {
			a := ok()
			a.GrantTypes = []string{"authorization_code"}
			return a
		},
		"grantTypes 为空": func() *casdoorsdk.Application { a := ok(); a.GrantTypes = nil; return a },
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			assert.False(t, orgAppUsableForPasswordGrant("org", mk()))
		})
	}
}

func TestOrgOAuthResolverCacheTTL(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newOrgOAuthResolver()
	r.now = func() time.Time { return now }

	client := casdoorsdk.NewClientWithConf(&casdoorsdk.AuthConfig{Endpoint: "http://x"})
	r.put("org-a", client)
	got, hit := r.get("org-a")
	assert.True(t, hit)
	assert.Same(t, client, got)

	now = now.Add(orgOAuthCacheTTL + time.Second)
	_, hit = r.get("org-a")
	assert.False(t, hit, "正缓存超过 TTL 应失效")

	// 负缓存（client=nil）：hit=true 且 client=nil
	r.put("org-b", nil)
	got, hit = r.get("org-b")
	assert.True(t, hit)
	assert.Nil(t, got)
	now = now.Add(orgOAuthNegativeTTL + time.Second)
	_, hit = r.get("org-b")
	assert.False(t, hit, "负缓存超过 TTL 应失效")

	// invalidate
	r.put("org-a", client)
	r.invalidate("org-a")
	_, hit = r.get("org-a")
	assert.False(t, hit)
}

// ── 证书解析：显式 Cert / 证书缺失回落配置证书 ────────────────────────────

func TestOrgAppCertificate_ExplicitCertNameQualifiedWithAdmin(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		assert.Equal(t, "admin/my-cert", r.URL.Query().Get("id"))
		casdoorOKData(w, map[string]any{"owner": "admin", "name": "my-cert", "certificate": "EXPLICIT-PEM"})
	})
	p := newOrgAuthProvider(t, fake.server.URL, mock)
	pemOut, err := p.orgAppCertificate("tenant-a", &casdoorsdk.Application{Organization: "tenant-a", Cert: "my-cert"})
	require.NoError(t, err)
	assert.Equal(t, "EXPLICIT-PEM", pemOut)
}

func TestOrgAppCertificate_MissingFallsBackToConfiguredCert(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	fake.handle("/api/get-cert", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "msg": "", "data": nil})
	})
	p := newOrgAuthProvider(t, fake.server.URL, mock)
	_, wantPEM := testKeyMaterial(t)
	pemOut, err := p.orgAppCertificate("tenant-a", &casdoorsdk.Application{Organization: "tenant-a", Cert: ""})
	require.NoError(t, err)
	assert.Equal(t, wantPEM, pemOut, "证书查不到时回落配置证书")
	assert.Equal(t, []string{"admin/cert-built-in"}, requestQueryValues(fake, "/api/get-cert", "id"))
}

func TestAuthenticate_OrgAppUnusableWhenGetApplicationReturnsNil(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusBadRequest, fakeTokenErr("invalid_grant", "the user does not exist")
	})
	fake.handle("/api/get-application", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "msg": "", "data": nil})
	})
	fake.handle("/api/get-organization-applications", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, []map[string]any{})
	})

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	expectOrgCandidates(mock, "alice", "tenant-a")
	_, err = p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	assert.ErrorIs(t, err, authplugin.ErrInvalidCredentials)
	assert.Len(t, fake.requests("/api/get-organization-applications"), 1, "默认应用 nil 应落列表回落")
	require.NoError(t, mock.ExpectationsWereMet())
}
