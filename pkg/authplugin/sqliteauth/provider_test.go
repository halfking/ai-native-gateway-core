package sqliteauth

// 行为单测：seed 幂等性、登录三态（成功/错密码/禁用）、强制改密标记、
// 改密（旧密码验证 + 标记清除）、租户禁用拒绝登录、负控（坏 JWT 拒绝）。

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// TestSeedBootstrap_Idempotent 幂等：两次 seed 只建一次租户与 admin。
func TestSeedBootstrap_Idempotent(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	r1, err := SeedBootstrap(ctx, db, "init-pass-1234")
	if err != nil {
		t.Fatalf("seed#1: %v", err)
	}
	if !r1.TenantCreated || !r1.AdminCreated {
		t.Fatalf("seed#1 want created both, got %+v", r1)
	}
	if r1.InitialPassword != "" {
		t.Fatalf("seed#1 提供了初始密码，InitialPassword 应为空，got %q", r1.InitialPassword)
	}

	r2, err := SeedBootstrap(ctx, db, "")
	if err != nil {
		t.Fatalf("seed#2: %v", err)
	}
	if r2.TenantCreated || r2.AdminCreated {
		t.Fatalf("seed#2 应为幂等 no-op，got %+v", r2)
	}
}

// TestSeedBootstrap_RandomPassword 未提供密码时生成随机密码且只存哈希。
func TestSeedBootstrap_RandomPassword(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	r, err := SeedBootstrap(ctx, db, "")
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if r.AdminCreated && r.InitialPassword == "" {
		t.Fatalf("随机密码模式 InitialPassword 不应为空（调用方需要打印一次）")
	}
	var hash string
	if err := db.QueryRow(`SELECT password_hash FROM users WHERE username='admin'`).Scan(&hash); err != nil {
		t.Fatalf("read admin hash: %v", err)
	}
	if hash == r.InitialPassword || len(hash) < 40 {
		t.Fatalf("库中应存 bcrypt 哈希而非明文，got %q", hash)
	}
}

// TestAuthenticate_ForceChangePassword 首启 admin 必须带强制改密标记，且
// 签出的 token 能被同 secret 验回（AdminMiddleware legacy 验签链）。
func TestAuthenticate_ForceChangePassword(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := SeedBootstrap(ctx, db, "init-pass-1234"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	p, err := NewAuthProvider(db, "test-jwt-secret-32bytes-long!!!!!")
	if err != nil {
		t.Fatalf("new auth provider: %v", err)
	}

	res, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "init-pass-1234"})
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if !res.Success || !res.MustChangePassword {
		t.Fatalf("首登必须强制改密，got %+v", res)
	}
	if res.Token == "" {
		t.Fatalf("token 不应为空")
	}

	// 验签链闭环：本地签发的 token 能被 ValidateToken 验回。
	claims, err := p.ValidateToken(ctx, res.Token)
	if err != nil {
		t.Fatalf("validate token: %v", err)
	}
	if claims.UserID != res.UserID || !claims.MustChangePassword {
		t.Fatalf("claims 不回环，got %+v", claims)
	}
}

// TestAuthenticate_WrongPasswordAndDisabled 三态：错密码拒、不存在用户拒
// （错误同形不泄漏存在性）、禁用用户拒。
func TestAuthenticate_WrongPasswordAndDisabled(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := SeedBootstrap(ctx, db, "init-pass-1234"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := db.Exec(`UPDATE users SET enabled=0 WHERE username='admin'`); err != nil {
		t.Fatalf("disable admin: %v", err)
	}

	p, _ := NewAuthProvider(db, "s")

	// 禁用用户（正确密码）→ ErrUserDisabled
	if _, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "init-pass-1234"}); err != authplugin.ErrUserDisabled {
		t.Fatalf("disabled user want ErrUserDisabled, got %v", err)
	}

	// 启用后错密码 → ErrInvalidCredentials
	if _, err := db.Exec(`UPDATE users SET enabled=1 WHERE username='admin'`); err != nil {
		t.Fatalf("enable admin: %v", err)
	}
	if _, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "wrong-pass"}); err != authplugin.ErrInvalidCredentials {
		t.Fatalf("wrong password want ErrInvalidCredentials, got %v", err)
	}

	// 不存在用户 → 同 ErrInvalidCredentials（不泄漏存在性）
	if _, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "ghost", Password: "whatever"}); err != authplugin.ErrInvalidCredentials {
		t.Fatalf("ghost user want ErrInvalidCredentials, got %v", err)
	}
}

// TestChangePassword_Flow 改密全链：旧密码验证 → must_change_password 清除 →
// 新密码可登录、旧密码被拒。
func TestChangePassword_Flow(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := SeedBootstrap(ctx, db, "init-pass-1234"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	um, err := NewUserManager(db)
	if err != nil {
		t.Fatalf("new user manager: %v", err)
	}
	admin, err := um.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if !admin.MustChangePassword {
		t.Fatalf("seed 后 must_change_password 应为 true")
	}

	// 错旧密码 → 拒
	if err := um.ChangePassword(ctx, admin.ID, "wrong-old", "new-pass-9999"); err != authplugin.ErrInvalidCredentials {
		t.Fatalf("change with wrong old want ErrInvalidCredentials, got %v", err)
	}
	// 正确旧密码 → 成功且清除强制改密
	if err := um.ChangePassword(ctx, admin.ID, "init-pass-1234", "new-pass-9999"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	after, err := um.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get after change: %v", err)
	}
	if after.MustChangePassword {
		t.Fatalf("改密后 must_change_password 应为 false")
	}

	p, _ := NewAuthProvider(db, "s")
	if _, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "new-pass-9999"}); err != nil {
		t.Fatalf("login with new password: %v", err)
	}
	if _, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "init-pass-1234"}); err != authplugin.ErrInvalidCredentials {
		t.Fatalf("old password should be rejected, got %v", err)
	}
}

// TestTenantDisabled_BlocksLogin 禁用租户（非 default）拒绝其用户登录。
func TestTenantDisabled_BlocksLogin(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := SeedBootstrap(ctx, db, "init-pass-1234"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	tm, err := NewTenantManager(db)
	if err != nil {
		t.Fatalf("new tenant manager: %v", err)
	}
	if _, err := tm.CreateTenant(ctx, &authplugin.CreateTenantRequest{ID: "acme", Name: "acme"}); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	if _, err := db.Exec(`UPDATE users SET tenant_id='acme' WHERE username='admin'`); err != nil {
		t.Fatalf("move admin to acme: %v", err)
	}
	if err := tm.DisableTenant(ctx, "acme"); err != nil {
		t.Fatalf("disable tenant: %v", err)
	}

	p, _ := NewAuthProvider(db, "s")
	if _, err := p.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "init-pass-1234"}); err != authplugin.ErrTenantDisabled {
		t.Fatalf("disabled tenant want ErrTenantDisabled, got %v", err)
	}
	// default 租户保护：不可禁用、不可删。
	if err := tm.DisableTenant(ctx, "default"); err == nil {
		t.Fatalf("default tenant must not be disableable")
	}
	if err := tm.DeleteTenant(ctx, "default"); err == nil {
		t.Fatalf("default tenant must not be deletable")
	}
}

// TestValidateToken_BadToken 负控：伪 token、错误 secret 的 token 都要拒。
func TestValidateToken_BadToken(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	p, err := NewAuthProvider(db, "secret-A")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if _, err := p.ValidateToken(ctx, "not-a-jwt"); err == nil {
		t.Fatalf("garbage token must be rejected")
	}

	// 用另一个 secret 签发的 token 也要拒（防跨部署 token 复用）。
	other, _ := NewAuthProvider(db, "secret-B")
	res, err := other.Authenticate(ctx, &authplugin.AuthRequest{})
	_ = res
	if err == nil {
		t.Fatalf("empty credentials must be rejected")
	}
	// admin 用户不存在（未 seed），先 seed 再跨 secret 验。
	if _, err := SeedBootstrap(ctx, db, "init-pass-1234"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	resB, err := other.Authenticate(ctx, &authplugin.AuthRequest{Username: "admin", Password: "init-pass-1234"})
	if err != nil {
		t.Fatalf("auth with secret-B: %v", err)
	}
	if _, err := p.ValidateToken(ctx, resB.Token); err == nil {
		t.Fatalf("token signed by another secret must be rejected by secret-A validator")
	}
	_ = time.Now
}
