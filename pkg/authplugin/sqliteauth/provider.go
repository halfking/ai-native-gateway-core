// Package sqliteauth 是 authplugin 体系的 SQLite（lite 形态）实现：
// AuthProvider / UserManager / TenantManager / ApprovalProvider 四接口，
// 数据落 storage/sqlite 的 users / tenants 表（SchemaSQL 建表）。
//
// 设计约束（对齐 pkg/authplugin/native 的 PG 实现）：
//   - bcrypt 密码哈希；登录失败统一映射 ErrInvalidCredentials（不泄漏存在性）；
//   - JWT 走 admin.SignTokenWithRoles 同一条本地 HS256 签发链（LLM_GATEWAY_JWT_SECRET
//     → cfg.SecretKey 回退），签出的 token 能过 AdminMiddleware → identity.Verify
//     的 legacy 验签路径，与 native 签发的 token 形态逐字节同构；
//   - 租户状态检查：非 default 租户 status='disabled' ⇒ ErrTenantDisabled；
//   - 改密后清 must_change_password 并推进 admin 包的改密吊销纪元
//     （admin.RevokeUserTokensForPasswordChange；db 为 nil 时该函数内部 no-op）。
//
// 与 native 的差异（如实声明）：
//   - last_login_at / created_at 用 SQLite INTEGER Unix 秒（PG 是 TIMESTAMPTZ）；
//   - roles 存 roles_json JSON 数组文本（PG 是 text[]）；
//   - ILIKE 搜索用 SQLite LIKE（大小写不敏感仅限 ASCII，搜索面足够）。
package sqliteauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// ProviderName 是本实现的注册名（PluginConfig.AuthProvider 等字段用此值选择）。
const ProviderName = "sqlite"

// AuthProvider 实现 authplugin.AuthProvider：SQLite users/tenants 表上的
// 用户名+密码认证，签发与 native 同链的本地 HS256 JWT。
type AuthProvider struct {
	db        *sql.DB
	secretKey string // JWT 签名密钥回退（LLM_GATEWAY_JWT_SECRET → cfg.SecretKey）
}

// 编译期接口契约断言。
var _ authplugin.AuthProvider = (*AuthProvider)(nil)

// NewAuthProvider 创建 SQLite 认证提供者。db 必须非 nil（lite 工厂的 *sql.DB）。
func NewAuthProvider(db *sql.DB, secretKey string) (*AuthProvider, error) {
	if db == nil {
		return nil, errors.New("sqliteauth: db must not be nil")
	}
	return &AuthProvider{db: db, secretKey: secretKey}, nil
}

// Name 返回提供者标识。
func (p *AuthProvider) Name() string { return ProviderName }

// SupportsFeature 报告可选能力：密码认证 + 本地 token 校验（无刷新/会话吊销面）。
func (p *AuthProvider) SupportsFeature(f authplugin.AuthFeature) bool {
	switch f {
	case authplugin.FeaturePasswordAuth, authplugin.FeatureTokenValidation:
		return true
	default:
		return false
	}
}

// Authenticate 校验用户名+密码并签发 JWT。
func (p *AuthProvider) Authenticate(ctx context.Context, req *authplugin.AuthRequest) (*authplugin.AuthResult, error) {
	if req.Username == "" || req.Password == "" {
		return nil, authplugin.ErrInvalidCredentials
	}

	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var u struct {
		ID                 int
		TenantID           string
		Username           string
		PasswordHash       string
		DisplayName        string
		Email              string
		Role               string
		Roles              []string
		Enabled            bool
		MustChangePassword bool
	}
	var rolesJSON string
	err := p.db.QueryRowContext(qctx, `
		SELECT id, tenant_id, username, password_hash, display_name, email, role, roles_json, enabled, must_change_password
		FROM users WHERE username = ?
	`, req.Username).Scan(
		&u.ID, &u.TenantID, &u.Username, &u.PasswordHash,
		&u.DisplayName, &u.Email, &u.Role, &rolesJSON, &u.Enabled, &u.MustChangePassword,
	)
	if err != nil {
		// 用户不存在 → 与密码错误同响应（不泄漏存在性）。
		return nil, authplugin.ErrInvalidCredentials
	}
	u.Roles = parseRolesJSON(rolesJSON)

	if !u.Enabled {
		return nil, authplugin.ErrUserDisabled
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		return nil, authplugin.ErrInvalidCredentials
	}

	// 租户状态检查（与 native 同语义：default 租户免检）。
	if u.TenantID != "" && u.TenantID != "default" {
		var status string
		if terr := p.db.QueryRowContext(qctx, `SELECT status FROM tenants WHERE code = ?`, u.TenantID).Scan(&status); terr != nil || status == "disabled" {
			return nil, authplugin.ErrTenantDisabled
		}
	}

	// Best-effort last_login 更新（与 native 同：忽略错误）。
	// ★ 2026-12-05（12h 修订审计轮 · P1-4）：旧形态把返回值和 error 都不接
	//   ⇒ SQLite 写失败（磁盘满 / 库锁 / 只读）时【无任何日志】
	//   ⇒ last_login_at 永远不更新，管理台「最近登录」系统性为空、且无从发现。
	// ⇒ 现在接住 error 并记 Warn（仍然不阻断登录——它本来就是 best-effort）。
	if _, lerr := p.db.ExecContext(qctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, time.Now().Unix(), u.ID); lerr != nil {
		slog.Warn("sqliteauth: update last_login_at failed", "error", lerr, "user_id", u.ID)
	}

	token, expiresAt, signErr := admin.SignTokenWithRoles(u.ID, u.TenantID, u.Username, u.Role, u.Roles, p.secretKey, u.MustChangePassword)
	if signErr != nil {
		slog.Error("sqliteauth: sign token failed", "error", signErr)
		return nil, fmt.Errorf("sqliteauth: sign token: %w", signErr)
	}

	return &authplugin.AuthResult{
		Success:            true,
		UserID:             u.ID,
		ExternalID:         fmt.Sprintf("%s:%d", ProviderName, u.ID),
		Username:           u.Username,
		TenantID:           u.TenantID,
		Role:               u.Role,
		Roles:              u.Roles,
		DisplayName:        u.DisplayName,
		Email:              u.Email,
		Enabled:            u.Enabled,
		MustChangePassword: u.MustChangePassword,
		Token:              token,
		TokenType:          "Bearer",
		ExpiresAt:          expiresAt,
	}, nil
}

// ValidateToken 校验本地签发的 HS256 JWT（与 admin 中间件同一验签链）。
func (p *AuthProvider) ValidateToken(ctx context.Context, token string) (*authplugin.TokenClaims, error) {
	claims, err := admin.VerifyToken(token, p.secretKey)
	if err != nil {
		return nil, authplugin.ErrInvalidToken
	}
	out := &authplugin.TokenClaims{
		UserID:             claims.UserID,
		Username:           claims.Username,
		TenantID:           claims.TenantID,
		Role:               claims.Role,
		MustChangePassword: claims.MustChangePassword,
	}
	if claims.IssuedAt != nil {
		out.IssuedAt = claims.IssuedAt.Time
	}
	if claims.ExpiresAt != nil {
		out.ExpiresAt = claims.ExpiresAt.Time
	}
	return out, nil
}

// RefreshToken 不支持（本地 JWT 无刷新面）。
func (p *AuthProvider) RefreshToken(ctx context.Context, refreshToken string) (*authplugin.AuthResult, error) {
	return nil, authplugin.ErrInvalidToken
}

// Logout 是 no-op（无状态 JWT 无服务端会话面；与 native 一致）。
func (p *AuthProvider) Logout(ctx context.Context, token string) error { return nil }

// parseRolesJSON 解析 roles_json（空/[]/坏值 ⇒ nil = 单角色语义）。
func parseRolesJSON(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	clean := make([]string, 0, len(out))
	for _, r := range out {
		r = strings.TrimSpace(r)
		if r != "" {
			clean = append(clean, r)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}
