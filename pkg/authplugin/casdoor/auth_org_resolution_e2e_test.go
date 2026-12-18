package casdoor

// auth_org_resolution_e2e_test.go —— 真 SDK + 真 Casdoor + 真 PG 的多组织密码登录
// 集成验收（2026-12-18 方案 A）。
//
// 默认跳过；仅当 CASDOOR_E2E_TEST=1 且提供 CASDOOR_ENDPOINT / CASDOOR_CLIENT_ID /
// CASDOOR_CLIENT_SECRET / CASDOOR_ORGANIZATION / CASDOOR_APPLICATION /
// CASDOOR_CERTIFICATE / DATABASE_URL 时运行（本地隔离栈：localtest/casdoor-e2e）。
//
// 运行前提：本地 e2e 应用的 organization 临时置为 built-in（全局管理员；与
// manager_e2e_test.go 同一前提），测后恢复。
//
// 覆盖：配置应用（built-in 组织的 llm-gateway-e2e）找不到新组织用户 ⇒ 按本地
// 映射定位组织 ⇒ 取 <org>-app（含 cert-built-in 公钥）⇒ 组织应用 password grant
// 成功 ⇒ 用组织应用证书验签 ⇒ get-user(org/name) ⇒ 物化本地 users 行。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

func TestCasdoorAuthProviderE2E_CrossOrgPasswordLogin(t *testing.T) {
	cfg := casdoorE2EConfig(t)
	cfg.Certificate = strings.TrimSpace(os.Getenv("CASDOOR_CERTIFICATE"))
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping real Casdoor integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)

	tm, err := NewCasdoorTenantManager(cfg)
	if err != nil {
		t.Fatalf("NewCasdoorTenantManager: %v", err)
	}
	um, err := NewCasdoorUserManager(cfg, pool)
	if err != nil {
		t.Fatalf("NewCasdoorUserManager: %v", err)
	}

	orgCode := fmt.Sprintf("e2e-auth-%d", time.Now().UnixNano()/1e6)
	username := fmt.Sprintf("e2e-auth-user-%d", time.Now().UnixNano()/1e6)
	password := "E2eAuth@12345"

	if _, err := tm.CreateTenant(ctx, &authplugin.CreateTenantRequest{
		ID:          orgCode,
		Name:        "E2E Auth Org",
		DisplayName: "E2E Auth Org",
	}); err != nil {
		t.Fatalf("CreateTenant against real Casdoor: %v", err)
	}

	var loggedInLocalID int
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		// 本地：物化出的 users 行 + 该组织全部映射
		if loggedInLocalID > 0 {
			if _, derr := pool.Exec(cctx, `DELETE FROM users WHERE id = $1`, loggedInLocalID); derr != nil {
				t.Logf("cleanup: delete local user %d: %v", loggedInLocalID, derr)
			}
		}
		if _, derr := pool.Exec(cctx, `DELETE FROM auth_id_mapping WHERE provider = 'casdoor' AND tenant_id = $1`, orgCode); derr != nil {
			t.Logf("cleanup: delete mappings for %s: %v", orgCode, derr)
		}
		// Casdoor：用户 → 默认应用 → 组织
		if _, derr := tm.client.DeleteUser(&casdoorsdk.User{Owner: orgCode, Name: username}); derr != nil {
			t.Logf("cleanup: delete casdoor user %s/%s: %v", orgCode, username, derr)
		}
		if app, aerr := tm.client.GetApplication(defaultApplicationName(orgCode)); aerr == nil && app != nil {
			_, _ = tm.client.DeleteApplication(app)
		}
		if derr := tm.DeleteTenant(cctx, orgCode); derr != nil && !errors.Is(derr, authplugin.ErrNotFound) {
			t.Logf("cleanup: delete tenant %s: %v", orgCode, derr)
		}
	})

	if _, err := um.CreateUser(ctx, &authplugin.CreateUserRequest{
		TenantID:    orgCode,
		Username:    username,
		Password:    password,
		DisplayName: "E2E Auth User",
		Email:       username + "@e2e.local",
		Role:        "tenant_admin",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("CreateUser against real Casdoor: %v", err)
	}

	provider, err := NewCasdoorAuthProvider(cfg, pool)
	if err != nil {
		t.Fatalf("NewCasdoorAuthProvider: %v", err)
	}

	// ── 跨组织密码登录：配置应用是 built-in 组织的应用，用户在新组织下 ─────
	res, err := provider.Authenticate(ctx, &authplugin.AuthRequest{Username: username, Password: password})
	if err != nil {
		t.Fatalf("Authenticate(cross-org) against real Casdoor: %v", err)
	}
	if res == nil || !res.Success {
		t.Fatalf("Authenticate(cross-org) 返回不对：%+v", res)
	}
	if res.TenantID != orgCode || res.Username != username {
		t.Fatalf("AuthResult TenantID=%q Username=%q，期望 %q / %q", res.TenantID, res.Username, orgCode, username)
	}
	if res.Role != "tenant_admin" {
		t.Fatalf("AuthResult Role=%q，期望 tenant_admin（Casdoor RBAC tenant_admin）", res.Role)
	}
	if res.UserID <= 0 {
		t.Fatalf("AuthResult UserID=%d 应为本地 users.id", res.UserID)
	}
	loggedInLocalID = res.UserID

	// 本地物化行确实存在且 tenant_id = 组织名
	var localUsername, localTenant string
	if err := pool.QueryRow(ctx, `SELECT username, tenant_id FROM users WHERE id = $1`, res.UserID).Scan(&localUsername, &localTenant); err != nil {
		t.Fatalf("本地 users 行查询失败（users.id=%d）：%v", res.UserID, err)
	}
	if localUsername != username || localTenant != orgCode {
		t.Fatalf("本地 users 行=%q/%q，期望 %q/%q", localUsername, localTenant, username, orgCode)
	}

	// 映射 metadata.users_id 已指向本地 users.id
	var linked string
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(metadata->>'users_id', '')
		FROM auth_id_mapping
		WHERE provider = 'casdoor' AND tenant_id = $1 AND username = $2
	`, orgCode, username).Scan(&linked); err != nil {
		t.Fatalf("auth_id_mapping 查询失败：%v", err)
	}
	if linked != fmt.Sprintf("%d", res.UserID) {
		t.Fatalf("auth_id_mapping.metadata.users_id=%q，期望 %q", linked, fmt.Sprintf("%d", res.UserID))
	}

	// ── 跨组织错误口令：仍归 ErrInvalidCredentials（不是服务故障）─────────
	_, err = provider.Authenticate(ctx, &authplugin.AuthRequest{Username: username, Password: "definitely-wrong"})
	if !errors.Is(err, authplugin.ErrInvalidCredentials) {
		t.Fatalf("错误口令期望 ErrInvalidCredentials，实际 %v", err)
	}
}
