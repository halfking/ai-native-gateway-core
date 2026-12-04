package sqliteauth

// SeedBootstrap 是 lite 形态的首启用户引导：保证 default 租户与 admin
// 管理员存在。幂等（可每次启动调用）：
//   - default 租户缺失 ⇒ 创建（active）；
//   - admin 用户缺失 ⇒ 用初始密码创建（role=super_admin、
//     must_change_password=1 ⇒ 首登被中间件强制走改密面）；
//   - admin 已存在 ⇒ 不动（不重置密码、不改状态）。
//
// 初始密码来源由调用方决定（推荐 LLM_GATEWAY_LITE_ADMIN_PASSWORD env 注入，
// 不落盘、不进聊天记录）；为空时兜底生成随机密码并经返回值告知调用方
// 打印一次（数据库里只有 bcrypt 哈希）。

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// SeedResult 描述一次引导的结果。
type SeedResult struct {
	// TenantCreated 本次启动新建了 default 租户。
	TenantCreated bool
	// AdminCreated 本次启动新建了 admin 用户。
	AdminCreated bool
	// InitialPassword 仅在 AdminCreated 且调用方未提供初始密码时非空
	// （随机生成的一次性密码，库中只存 bcrypt 哈希）。
	InitialPassword string
}

// SeedBootstrap 执行首启引导（幂等）。
func SeedBootstrap(ctx context.Context, db *sql.DB, initialAdminPassword string) (*SeedResult, error) {
	if db == nil {
		return nil, errors.New("sqliteauth: db must not be nil")
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res := &SeedResult{}

	// ── default 租户 ────────────────────────────────────────────────
	now := time.Now().Unix()
	tenantRes, err := db.ExecContext(qctx, `
		INSERT INTO tenants (code, name, display_name, status, created_at, updated_at)
		VALUES ('default', 'default', 'Default Tenant', 'active', ?, ?)
		ON CONFLICT(code) DO NOTHING
	`, now, now)
	if err != nil {
		return nil, fmt.Errorf("sqliteauth: seed default tenant: %w", err)
	}
	if n, _ := tenantRes.RowsAffected(); n > 0 {
		res.TenantCreated = true
	}

	// ── admin 用户 ──────────────────────────────────────────────────
	var exists int
	if err := db.QueryRowContext(qctx,
		`SELECT COUNT(*) FROM users WHERE username = 'admin'`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("sqliteauth: probe admin user: %w", err)
	}
	if exists > 0 {
		return res, nil
	}

	password := initialAdminPassword
	if password == "" {
		// 随机 24 hex 字符（128bit 熵），仅经返回值输出一次。
		buf := make([]byte, 12)
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("sqliteauth: generate admin password: %w", err)
		}
		password = hex.EncodeToString(buf)
		res.InitialPassword = password
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("sqliteauth: hash admin password: %w", err)
	}
	if _, err := db.ExecContext(qctx, `
		INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, roles_json, enabled, must_change_password, created_at, updated_at)
		VALUES ('default', 'admin', ?, 'Administrator', '', 'super_admin', '[]', 1, 1, ?, ?)
	`, string(hash), now, now); err != nil {
		return nil, fmt.Errorf("sqliteauth: seed admin user: %w", err)
	}
	res.AdminCreated = true
	return res, nil
}

// SetAdminPassword 把 admin 用户的密码改为指定值并清除强制改密标记
// （供 CLI 管理通道使用；网关进程外的离线操作，直接写同一 SQLite 库）。
// 用户不存在返回 ErrNotFound 语义错误。
func SetAdminPassword(ctx context.Context, db *sql.DB, newPassword string) error {
	if db == nil {
		return errors.New("sqliteauth: db must not be nil")
	}
	if newPassword == "" {
		return errors.New("sqliteauth: password must not be empty")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("sqliteauth: hash password: %w", err)
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := db.ExecContext(qctx, `
		UPDATE users SET password_hash = ?, must_change_password = 0, updated_at = ? WHERE username = 'admin'
	`, string(hash), time.Now().Unix())
	if err != nil {
		return fmt.Errorf("sqliteauth: set admin password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("sqliteauth: admin user not found (run seed first)")
	}
	return nil
}
