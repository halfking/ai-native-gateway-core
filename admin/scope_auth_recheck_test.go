package admin

// scope_auth_recheck_test.go —— 请求期本地授权复核（scope_auth.go）的判据。
//
// 钉住语义：
//   ① 既有范围路径（读+写）恒需复核；
//   ② 其余路径的非安全方法（非 GET/HEAD/OPTIONS）需要复核（复核面扩到管理写面）；
//   ③ 安全方法与白名单外读取不额外查库（保持既有快路径）；
//   ④ verifyDirectoryActor：降权 / 停用 / 租户不符 / 多角色子集 / canonical 上界。

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScopeActorRecheckRequired(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		want   bool
	}{
		// 既有范围前缀：读方法也复核
		{"users exact", http.MethodGet, "/api/users", true},
		{"users child", http.MethodGet, "/api/users/42", true},
		{"admin users", http.MethodGet, "/api/admin/users", true},
		{"admin users child", http.MethodGet, "/api/admin/users/42/disable", true},
		{"admin tenants", http.MethodGet, "/api/admin/tenants/acme", true},
		{"admin orgs", http.MethodGet, "/api/admin/orgs/1", true},
		{"admin billing", http.MethodGet, "/api/admin/billing/overview", true},
		{"admin ledger", http.MethodGet, "/api/admin/ledger/entries", true},
		{"session analytics", http.MethodGet, "/api/admin/session-analytics/overview", true},

		// 前缀边界：不得误命中相邻名字
		{"users boundary", http.MethodGet, "/api/users2", false},
		{"billing boundary", http.MethodGet, "/api/admin/billingx", false},

		// 白名单外的安全方法：保持快路径（不查库）
		{"admin mcp read", http.MethodGet, "/api/admin/mcp/adapters", false},
		{"plugin nav read", http.MethodGet, "/api/v1/plugin-nav", false},
		{"head", http.MethodHead, "/api/admin/mcp/adapters", false},
		{"options", http.MethodOptions, "/api/admin/mcp/adapters", false},

		// 白名单外的写方法：新纳入复核（全部管理写面）
		{"mcp create", http.MethodPost, "/api/admin/mcp/adapters", true},
		{"mcp update", http.MethodPut, "/api/admin/mcp/adapters/foo", true},
		{"mcp delete", http.MethodDelete, "/api/admin/mcp/adapters/foo", true},
		{"settings put", http.MethodPut, "/api/settings", true},
		{"keys put", http.MethodPut, "/api/admin/keys", true},
		{"plugin install", http.MethodPost, "/api/v1/plugins/install", true},
		{"patch", http.MethodPatch, "/api/admin/auto-route/defaults", true},
		{"post on users", http.MethodPost, "/api/users", true},
		{"lowercase method normalized", "post", "/api/admin/mcp/adapters", true},
		{"root path post", http.MethodPost, "/api/auth/logout", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, scopeActorRecheckRequired(tc.method, tc.path),
				"%s %s", tc.method, tc.path)
		})
	}
}

func expectActorQuery(mock pgxmock.PgxPoolIface, userID int, username, tenantID string, role string, roles []string, lock bool) {
	q := `SELECT role,COALESCE\(roles,'\{\}'\) FROM users\s+WHERE id=\$1 AND username=\$2 AND tenant_id=\$3 AND enabled`
	if lock {
		q += ` FOR SHARE`
	}
	mock.ExpectQuery(q).
		WithArgs(userID, username, tenantID).
		WillReturnRows(pgxmock.NewRows([]string{"role", "roles"}).AddRow(role, roles))
}

func TestVerifyDirectoryActor_RoleStillValid(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "tenant_admin", Roles: []string{"tenant_admin"}}
	expectActorQuery(mock, 9, "ta", "acme", "tenant_admin", []string{"tenant_admin"}, false)

	require.NoError(t, verifyDirectoryActor(context.Background(), mock, a, false))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVerifyDirectoryActor_DemotedRoleRejected(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	// 签名角色是 super_admin，本地已降为 user ⇒ 拒绝
	a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "super_admin", Roles: []string{"super_admin"}}
	expectActorQuery(mock, 9, "ta", "acme", "user", []string{"user"}, false)

	err = verifyDirectoryActor(context.Background(), mock, a, false)
	assert.True(t, errors.Is(err, errWalletScope))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVerifyDirectoryActor_DisabledOrMissingRejected(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "tenant_admin", Roles: []string{"tenant_admin"}}
	mock.ExpectQuery(`SELECT role,COALESCE`).
		WithArgs(9, "ta", "acme").
		WillReturnError(pgx.ErrNoRows)

	err = verifyDirectoryActor(context.Background(), mock, a, true)
	assert.True(t, errors.Is(err, errWalletScope))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVerifyDirectoryActor_MultiRoleSubsetEnforced(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	// 签名时挂 tenant_admin + org_admin；本地已摘掉 org_admin ⇒ 拒绝
	a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "tenant_admin", Roles: []string{"tenant_admin", "org_admin"}}
	expectActorQuery(mock, 9, "ta", "acme", "tenant_admin", []string{"tenant_admin"}, false)

	err = verifyDirectoryActor(context.Background(), mock, a, false)
	assert.True(t, errors.Is(err, errWalletScope))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVerifyDirectoryActor_CanonicalCappedByDirectoryRole(t *testing.T) {
	t.Run("signed above local top rejected", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()

		a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "super_admin", Roles: []string{"super_admin"}, CanonicalUserID: "canon-1"}
		expectActorQuery(mock, 9, "ta", "acme", "tenant_admin", []string{"tenant_admin"}, false)
		err = verifyDirectoryActor(context.Background(), mock, a, false)
		assert.True(t, errors.Is(err, errWalletScope))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("signed below local top accepted", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()

		a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "tenant_admin", Roles: []string{"tenant_admin"}, CanonicalUserID: "canon-1"}
		expectActorQuery(mock, 9, "ta", "acme", "super_admin", []string{"super_admin"}, false)
		require.NoError(t, verifyDirectoryActor(context.Background(), mock, a, false))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("machine-only signed role rejected", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()

		a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "admin_key", Roles: []string{"admin_key"}, CanonicalUserID: "canon-1"}
		expectActorQuery(mock, 9, "ta", "acme", "super_admin", []string{"super_admin"}, false)
		err = verifyDirectoryActor(context.Background(), mock, a, false)
		assert.True(t, errors.Is(err, errWalletScope))
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyDirectoryActor_InvalidAuthRejected(t *testing.T) {
	err := verifyDirectoryActor(context.Background(), nil, nil, false)
	assert.True(t, errors.Is(err, errWalletScope))
	err = verifyDirectoryActor(context.Background(), nil, &AuthContext{UserID: 0}, false)
	assert.True(t, errors.Is(err, errWalletScope))
}

func TestVerifyDirectoryActor_DBErrorPropagates(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	boom := errors.New("connection reset")
	a := &AuthContext{UserID: 9, Username: "ta", TenantID: "acme", Role: "tenant_admin", Roles: []string{"tenant_admin"}}
	mock.ExpectQuery(`SELECT role,COALESCE`).
		WithArgs(9, "ta", "acme").
		WillReturnError(boom)

	err = verifyDirectoryActor(context.Background(), mock, a, false)
	require.Error(t, err)
	assert.False(t, errors.Is(err, errWalletScope), "non-scope errors must not be mapped to 403")
	assert.True(t, errors.Is(err, boom))
}

// TestCurrentScopeActorUsesRecheckPredicate 是源码合同门：谓词与 verifyDirectoryActor
// 各自有单测还不够——中间件接线若退回内联白名单，单测仍全绿。断言 currentScopeActor
// 函数体确实调用 scopeActorRecheckRequired(r.Method, r.URL.Path)，且不再内联前缀表。
func TestCurrentScopeActorUsesRecheckPredicate(t *testing.T) {
	raw, err := os.ReadFile("scope_auth.go")
	if err != nil {
		t.Fatalf("read scope_auth.go: %v", err)
	}
	src := string(raw)
	const anchor = "func currentScopeActor("
	i := strings.Index(src, anchor)
	if i < 0 {
		t.Fatal("scope_auth.go: currentScopeActor not found")
	}
	body := src[i:]
	if j := strings.Index(body[len(anchor):], "\nfunc "); j >= 0 {
		body = body[:len(anchor)+j]
	}
	// currentScopeActor 必须委托共享入口 RecheckActorForRequest（Echo 中间件
	// 走同一入口），且该入口必须调用谓词并重新读取本地 users 行。
	const delegate = "RecheckActorForRequest(r.Context(), db, a, r.Method, r.URL.Path)"
	if !strings.Contains(body, delegate) {
		t.Fatalf("scope_auth.go: currentScopeActor must call %s (request-time recheck not wired)", delegate)
	}
	if strings.Contains(body, `[]string{"/api/users"`) {
		t.Fatal("scope_auth.go: currentScopeActor must not inline the prefix allowlist again")
	}
	const helperAnchor = "func RecheckActorForRequest("
	hi := strings.Index(src, helperAnchor)
	if hi < 0 {
		t.Fatal("scope_auth.go: RecheckActorForRequest not found")
	}
	helperBody := src[hi:]
	if j := strings.Index(helperBody[len(helperAnchor):], "\nfunc "); j >= 0 {
		helperBody = helperBody[:len(helperAnchor)+j]
	}
	if !strings.Contains(helperBody, "scopeActorRecheckRequired(method, path)") {
		t.Fatal("scope_auth.go: RecheckActorForRequest must call scopeActorRecheckRequired(method, path)")
	}
	if !strings.Contains(helperBody, "verifyDirectoryActor(cctx, tx, a, false)") {
		t.Fatal("scope_auth.go: RecheckActorForRequest must re-read local users via verifyDirectoryActor")
	}
}

// TestRecheckActorForRequestNoOpPaths 钉住共享入口的零 DB 放行路径：
// db/auth 缺失、非 JWT、以及谓词判为不需要复核的安全方法都不触碰连接池。
// 用零值 *pgxpool.Pool 作哨兵：若提前路径误触查询会 panic，测试即失败。
func TestRecheckActorForRequestNoOpPaths(t *testing.T) {
	sentinel := new(pgxpool.Pool)
	ctx := context.Background()
	auth := &AuthContext{UserID: 7, TenantID: "acme", Username: "alice", Role: "super_admin", IsJWT: true}

	cases := []struct {
		name string
		db   *pgxpool.Pool
		a    *AuthContext
		path string
	}{
		{"nil db", nil, auth, "/api/admin/licenses"},
		{"nil auth", sentinel, nil, "/api/admin/licenses"},
		{"non-JWT auth", sentinel, &AuthContext{UserID: 7, Role: "super_admin"}, "/api/admin/licenses"},
		{"safe method outside prefixes", sentinel, auth, "/api/admin/licenses"},
	}
	for _, tc := range cases {
		if err := RecheckActorForRequest(ctx, tc.db, tc.a, http.MethodGet, tc.path); err != nil {
			t.Fatalf("%s: 期望放行，实际 %v", tc.name, err)
		}
	}
}
