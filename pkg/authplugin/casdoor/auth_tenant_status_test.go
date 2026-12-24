package casdoor

// auth_tenant_status_test.go —— 2026-12-24 审计（C）判据：
//
// 本地租户被禁用（tenants.status='disabled'）后，其下 Casdoor 用户不得再登录。
// native 路径与 legacy JWT 路径都检查租户状态，Casdoor 路径此前漏检。
// 口径：
//   - status == "disabled" ⇒ ErrTenantDisabled；
//   - 本地查无租户行（内置组织 / 尚未镜像）⇒ 放行（不误伤）；
//   - default / 空组织 / 未装配 DB ⇒ 不查（保持既有行为）。

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

func TestAuthenticate_DisabledTenantRejected(t *testing.T) {
	key, _ := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	accessToken := signTestJWT(t, key, "tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local")
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusOK, fakeTokenSuccess(accessToken)
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local", false))
	})

	mock.ExpectQuery(`SELECT status FROM tenants WHERE code = \$1`).
		WithArgs("tenant-a").
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("disabled"))

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	res, err := p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	assert.Nil(t, res)
	assert.ErrorIs(t, err, authplugin.ErrTenantDisabled)
	// 租户禁用必须在 MapOrCreate / 物化之前拒绝：没有后续 DB 预期残留
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuthenticate_DisabledTenantRejectedBeforeAnyProvisioning(t *testing.T) {
	// 即使 get-user 返回的是 org_admin / tenant_admin 角色，禁用租户也一律拒绝。
	key, _ := testKeyMaterial(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	fake := newFakeCasdoorServer(t)
	accessToken := signTestJWT(t, key, "tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local")
	handleFakeTokenEndpoint(fake, func(req fakeTokenRequest) (int, map[string]any) {
		return http.StatusOK, fakeTokenSuccess(accessToken)
	})
	fake.handle("/api/get-user", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		casdoorOKData(w, userJSON("tenant-a", "alice", "uuid-alice", "Alice T", "alice@tenant-a.local", false, "tenant_admin"))
	})

	mock.ExpectQuery(`SELECT status FROM tenants WHERE code = \$1`).
		WithArgs("tenant-a").
		WillReturnRows(mock.NewRows([]string{"status"}).AddRow("disabled"))

	p := newOrgAuthProvider(t, fake.server.URL, mock)
	res, err := p.Authenticate(context.Background(), &authplugin.AuthRequest{Username: "alice", Password: "pw"})
	assert.Nil(t, res)
	assert.ErrorIs(t, err, authplugin.ErrTenantDisabled)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCheckCasdoorTenantStatus_Semantics(t *testing.T) {
	t.Run("active tenant allowed", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()
		mock.ExpectQuery(`SELECT status FROM tenants WHERE code = \$1`).
			WithArgs("tenant-a").
			WillReturnRows(mock.NewRows([]string{"status"}).AddRow("active"))

		p := newOrgAuthProvider(t, "http://127.0.0.1:1", mock)
		require.NoError(t, p.checkCasdoorTenantStatus(context.Background(), "tenant-a"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing tenant row allowed (built-in / not mirrored)", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()
		mock.ExpectQuery(`SELECT status FROM tenants WHERE code = \$1`).
			WithArgs("built-in").
			WillReturnError(pgx.ErrNoRows)

		p := newOrgAuthProvider(t, "http://127.0.0.1:1", mock)
		require.NoError(t, p.checkCasdoorTenantStatus(context.Background(), "built-in"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query failure is service error, not tenant disabled", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()
		mock.ExpectQuery(`SELECT status FROM tenants WHERE code = \$1`).
			WithArgs("tenant-a").
			WillReturnError(errors.New("db down"))

		p := newOrgAuthProvider(t, "http://127.0.0.1:1", mock)
		err = p.checkCasdoorTenantStatus(context.Background(), "tenant-a")
		require.Error(t, err)
		assert.False(t, errors.Is(err, authplugin.ErrTenantDisabled), "DB 故障不得误归成租户禁用")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty / default skipped without query", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		defer mock.Close()

		p := newOrgAuthProvider(t, "http://127.0.0.1:1", mock)
		require.NoError(t, p.checkCasdoorTenantStatus(context.Background(), ""))
		require.NoError(t, p.checkCasdoorTenantStatus(context.Background(), "default"))
		// 零查询期望：若错误地发起了查询，pgxmock 会返回未预期调用错误
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nil db skipped", func(t *testing.T) {
		p := newOrgAuthProvider(t, "http://127.0.0.1:1", nil)
		require.NoError(t, p.checkCasdoorTenantStatus(context.Background(), "tenant-a"))
	})
}
