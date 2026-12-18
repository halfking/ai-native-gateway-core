package casdoor

// manager_e2e_test.go —— 真 SDK + 真 Casdoor 的写路径集成验收（2026-12-18）。
//
// 默认跳过；仅当 CASDOOR_E2E_TEST=1 且提供 CASDOOR_ENDPOINT /
// CASDOOR_CLIENT_ID / CASDOOR_CLIENT_SECRET / CASDOOR_ORGANIZATION /
// CASDOOR_APPLICATION / DATABASE_URL 时运行（本地隔离栈：localtest/casdoor-e2e）。
//
// 目的：manager_write_test.go 的 httptest 假服务只验证「我们以为的 Casdoor
// 协议」；本文件用**真实 casdoor-go-sdk v1.59.0 调用真 Casdoor**，钉住
// create-tenant/create-user/role/update/reset/delete 的真实路径与响应语义，
// 避免「错形态 + 错单测」一起进 main。
//
// 注意：CreateTenant 需要应用属 built-in 组织（全局管理员）；本地 e2e 应用
// 默认属 kaixuan-e2e ⇒ 运行前需把本地 application.organization 置为 built-in
// （只动本地隔离库）。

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

func casdoorE2EConfig(t *testing.T) *authplugin.CasdoorConfig {
	t.Helper()
	if os.Getenv("CASDOOR_E2E_TEST") != "1" {
		t.Skip("CASDOOR_E2E_TEST != 1; skipping real Casdoor integration test")
	}
	need := func(k string) string {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			t.Skipf("%s not set; skipping real Casdoor integration test", k)
		}
		return v
	}
	return &authplugin.CasdoorConfig{
		Endpoint:     need("CASDOOR_ENDPOINT"),
		ClientID:     need("CASDOOR_CLIENT_ID"),
		ClientSecret: need("CASDOOR_CLIENT_SECRET"),
		Organization: need("CASDOOR_ORGANIZATION"),
		Application:  need("CASDOOR_APPLICATION"),
	}
}

func TestCasdoorManagerE2E_WritePathAgainstRealCasdoor(t *testing.T) {
	cfg := casdoorE2EConfig(t)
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
	// t.Cleanup（LIFO）：先注册的 pool.Close 最后执行 —— 否则 defer 会先关池，
	// 后面 Cleanup 里的映射清理 SQL 静默失败（2026-12-18 实测失败轮留下的行）。
	t.Cleanup(pool.Close)

	tm, err := NewCasdoorTenantManager(cfg)
	if err != nil {
		t.Fatalf("NewCasdoorTenantManager: %v", err)
	}
	um, err := NewCasdoorUserManager(cfg, pool)
	if err != nil {
		t.Fatalf("NewCasdoorUserManager: %v", err)
	}

	orgCode := fmt.Sprintf("e2e-wp-%d", time.Now().UnixNano()/1e6)
	username := fmt.Sprintf("wp-user-%d", time.Now().UnixNano()/1e6)
	localUserID := int(time.Now().Unix()%1_000_000) + 7_000_000 // 测试用本地 users.id 占位

	// ── 租户：建组织 + 默认应用 ───────────────────────────────────────────
	createdTenant, err := tm.CreateTenant(ctx, &authplugin.CreateTenantRequest{
		ID:          orgCode,
		Name:        "WP E2E Org",
		DisplayName: "WP E2E Org",
	})
	if err != nil {
		t.Fatalf("CreateTenant against real Casdoor: %v", err)
	}
	if createdTenant.ID != orgCode || createdTenant.DisplayName != "WP E2E Org" {
		t.Fatalf("CreateTenant 返回不对：%+v", createdTenant)
	}

	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		// 先删用户与映射（DeleteUser 已覆盖正常路径）；再删默认应用与组织。
		if app, aerr := tm.client.GetApplication(defaultApplicationName(orgCode)); aerr == nil && app != nil {
			_, _ = tm.client.DeleteApplication(app)
		}
		if derr := tm.DeleteTenant(cctx, orgCode); derr != nil && !errors.Is(derr, authplugin.ErrNotFound) {
			t.Logf("cleanup: delete tenant %s: %v", orgCode, derr)
		}
		_, _ = pool.Exec(cctx, `DELETE FROM auth_id_mapping WHERE provider = 'casdoor' AND tenant_id = $1`, orgCode)
	})

	// 默认应用必须已建（Casdoor 要求组织至少一个应用才能 AddUser）
	app, err := tm.client.GetApplication(defaultApplicationName(orgCode))
	if err != nil || app == nil {
		t.Fatalf("默认应用 %s 未创建：app=%v err=%v", defaultApplicationName(orgCode), app, err)
	}
	if app.Organization != orgCode {
		t.Fatalf("默认应用 organization=%q，期望 %q", app.Organization, orgCode)
	}

	gotTenant, err := tm.GetTenant(ctx, orgCode)
	if err != nil || gotTenant == nil || gotTenant.ID != orgCode {
		t.Fatalf("GetTenant(%s): %+v err=%v", orgCode, gotTenant, err)
	}
	if _, err := tm.GetTenant(ctx, orgCode+"-missing"); !errors.Is(err, authplugin.ErrNotFound) {
		t.Fatalf("GetTenant(缺失) 期望 ErrNotFound，实际 %v", err)
	}

	// 改名同步到 org.DisplayName
	newName := "WP E2E Renamed"
	if _, err := tm.UpdateTenant(ctx, orgCode, &authplugin.UpdateTenantRequest{Name: &newName}); err != nil {
		t.Fatalf("UpdateTenant rename: %v", err)
	}
	if got, err := tm.GetTenant(ctx, orgCode); err != nil || got == nil || got.DisplayName != newName {
		t.Fatalf("改名后 GetTenant 不对：%+v err=%v", got, err)
	}

	// ── 用户：CreateUser（角色 RBAC 成员）→ LinkLocalUser → 读回 ──────────
	oldPass := "WpPass@12345"
	createdUser, err := um.CreateUser(ctx, &authplugin.CreateUserRequest{
		TenantID:    orgCode,
		Username:    username,
		Password:    oldPass,
		DisplayName: "WP User",
		Email:       "wp@e2e.local",
		Role:        "tenant_admin",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateUser against real Casdoor: %v", err)
	}
	if createdUser.ExternalID == "" {
		t.Fatalf("CreateUser 未返回 ExternalID（Casdoor user id）")
	}
	if createdUser.Role != "tenant_admin" {
		t.Fatalf("CreateUser Role=%q，期望 tenant_admin", createdUser.Role)
	}

	// 重复用户 ⇒ ErrConflict（真实 Casdoor 文案 "Username already exists"）
	if _, derr := um.CreateUser(ctx, &authplugin.CreateUserRequest{
		TenantID: orgCode, Username: username, Password: oldPass, Enabled: true,
	}); !errors.Is(derr, authplugin.ErrConflict) {
		t.Fatalf("重复 CreateUser 期望 ErrConflict，实际 %v", derr)
	}

	if err := um.LinkLocalUser(ctx, createdUser.ExternalID, orgCode, localUserID); err != nil {
		t.Fatalf("LinkLocalUser: %v", err)
	}

	// 通过本地 users.id 读回（resolve metadata.users_id + get-user）
	byLocal, err := um.GetUser(ctx, localUserID)
	if err != nil {
		t.Fatalf("GetUser(localUserID=%d): %v", localUserID, err)
	}
	if byLocal.Username != username || byLocal.Role != "tenant_admin" || !byLocal.Enabled {
		t.Fatalf("GetUser 返回不对：%+v", byLocal)
	}

	// 角色成员确实进了 Casdoor RBAC 角色 tenant_admin
	cu, err := um.client.GetUser(orgCode + "/" + username)
	if err != nil || cu == nil {
		t.Fatalf("SDK get-user: %v", err)
	}
	roleNames := make([]string, 0, len(cu.Roles))
	for _, r := range cu.Roles {
		if r != nil {
			roleNames = append(roleNames, r.Name)
		}
	}
	if !containsString(roleNames, "tenant_admin") {
		t.Fatalf("Casdoor 用户 roles=%v，期望含 tenant_admin", roleNames)
	}

	// ── UpdateUser：字段 + 角色切换（摘 tenant_admin、挂 admin）+ 禁用 ──────
	newDisplay := "WP User Renamed"
	newEmail := "wp2@e2e.local"
	newRole := "super_admin"
	enabledFalse := false
	enabledTrue := true
	updated, err := um.UpdateUser(ctx, localUserID, &authplugin.UpdateUserRequest{
		DisplayName: &newDisplay,
		Email:       &newEmail,
		Enabled:     &enabledFalse,
		Role:        &newRole,
	})
	if err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if updated.DisplayName != newDisplay || updated.Email != newEmail || updated.Role != "super_admin" || updated.Enabled {
		t.Fatalf("UpdateUser 返回不对：%+v", updated)
	}
	cu, err = um.client.GetUser(orgCode + "/" + username)
	if err != nil || cu == nil {
		t.Fatalf("SDK get-user after update: %v", err)
	}
	roleNames = roleNames[:0]
	for _, r := range cu.Roles {
		if r != nil {
			roleNames = append(roleNames, r.Name)
		}
	}
	if !containsString(roleNames, "admin") || containsString(roleNames, "tenant_admin") {
		t.Fatalf("角色切换后 roles=%v，期望只含 admin", roleNames)
	}
	if !cu.IsForbidden {
		t.Fatalf("Enabled=false 后 Casdoor IsForbidden 应为 true")
	}

	// ── ResetPassword：管理员空旧口令重置 ─────────────────────────────────
	newPass := "WpNew@67890"
	if err := um.ResetPassword(ctx, localUserID, newPass); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if _, err := um.UpdateUser(ctx, localUserID, &authplugin.UpdateUserRequest{Enabled: &enabledTrue}); err != nil {
		t.Fatalf("re-enable user: %v", err)
	}

	// 口令生效验证用新组织的默认应用作 OAuth client（Casdoor 密码模式按
	// 「应用所属组织」找用户）：get-application 返回明文 clientSecret。
	orgClient := casdoorsdk.NewClientWithConf(&casdoorsdk.AuthConfig{
		Endpoint:         cfg.Endpoint,
		ClientId:         app.ClientId,
		ClientSecret:     app.ClientSecret,
		OrganizationName: orgCode,
		ApplicationName:  defaultApplicationName(orgCode),
	})
	if _, err := orgClient.GetOAuthTokenByPassword(username, oldPass); err == nil {
		t.Fatalf("重置后旧口令仍能登录")
	}
	if _, err := orgClient.GetOAuthTokenByPassword(username, newPass); err != nil {
		t.Fatalf("重置后新口令无法登录: %v", err)
	}

	// ── DeleteUser：摘角色成员 + 删用户 + 删映射 ─────────────────────────
	if err := um.DeleteUser(ctx, localUserID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if cu, err := um.client.GetUser(orgCode + "/" + username); err != nil || cu != nil {
		t.Fatalf("DeleteUser 后 Casdoor 用户仍在：user=%v err=%v", cu, err)
	}
	var remaining int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM auth_id_mapping WHERE provider = 'casdoor' AND tenant_id = $1 AND external_id = $2`,
		orgCode, createdUser.ExternalID).Scan(&remaining); err != nil {
		t.Fatalf("count mapping after delete: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("DeleteUser 后 auth_id_mapping 仍剩 %d 行", remaining)
	}
	if _, err := um.GetUser(ctx, localUserID); !errors.Is(err, authplugin.ErrNotFound) {
		t.Fatalf("DeleteUser 后 GetUser(localUserID) 期望 ErrNotFound，实际 %v", err)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
