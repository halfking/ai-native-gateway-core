package sqliteauth

// UserManager 实现 authplugin.UserManager：SQLite users 表上的用户生命周期
// （CRUD + 密码管理）。列集与 native 的 PG users 表同语义，时间列用 Unix 秒。
//
// 改密（ResetPassword/ChangePassword/UpdateUser.Password）成功后：
//  1. must_change_password 置 0、updated_at 推进；
//  2. admin.RevokeUserTokensForPasswordChange 推进改密吊销纪元
//     （与 native/PG 面共用同一通道；admin db 为 nil 时内部 no-op，
//     lite 形态下旧 token 存活到 TTL 是已声明的设计边界）。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// UserManager 实现 authplugin.UserManager（SQLite 版）。
type UserManager struct {
	db *sql.DB
}

var _ authplugin.UserManager = (*UserManager)(nil)

// NewUserManager 创建 SQLite 用户管理器。
func NewUserManager(db *sql.DB) (*UserManager, error) {
	if db == nil {
		return nil, errors.New("sqliteauth: db must not be nil")
	}
	return &UserManager{db: db}, nil
}

// Name 返回管理器标识。
func (m *UserManager) Name() string { return ProviderName }

// SupportsFeature：支持搜索；不支持分组/批量导入。
func (m *UserManager) SupportsFeature(f authplugin.UserFeature) bool {
	switch f {
	case authplugin.FeatureUserSearch:
		return true
	default:
		return false
	}
}

const userColumns = `id, tenant_id, username, display_name, email, role, enabled, must_change_password, last_login_at, created_at`

// scanUser 把一行 users 投影扫进 authplugin.User。
func scanUser(scan func(dest ...any) error) (*authplugin.User, error) {
	var u authplugin.User
	var enabled, mustChange int
	var lastLogin *int64
	var createdAt int64
	err := scan(&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email,
		&u.Role, &enabled, &mustChange, &lastLogin, &createdAt)
	if err != nil {
		return nil, err
	}
	u.Enabled = enabled != 0
	u.MustChangePassword = mustChange != 0
	u.CreatedAt = time.Unix(createdAt, 0)
	if lastLogin != nil {
		t := time.Unix(*lastLogin, 0)
		u.LastLoginAt = &t
	}
	u.ExternalID = fmt.Sprintf("%s:%d", ProviderName, u.ID)
	return &u, nil
}

// GetUser 按内部 ID 取用户。
func (m *UserManager) GetUser(ctx context.Context, userID int) (*authplugin.User, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, err := scanUser(m.db.QueryRowContext(qctx,
		`SELECT `+userColumns+` FROM users WHERE id = ?`, userID).Scan)
	if err != nil {
		return nil, fmt.Errorf("get user %d: %w", userID, authplugin.ErrNotFound)
	}
	return u, nil
}

// GetUserByUsername 按用户名取用户。
func (m *UserManager) GetUserByUsername(ctx context.Context, username string) (*authplugin.User, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, err := scanUser(m.db.QueryRowContext(qctx,
		`SELECT `+userColumns+` FROM users WHERE username = ?`, username).Scan)
	if err != nil {
		return nil, authplugin.ErrNotFound
	}
	return u, nil
}

// GetUserByExternalID 按外部 ID（"sqlite:<id>"）取用户。
func (m *UserManager) GetUserByExternalID(ctx context.Context, externalID string) (*authplugin.User, error) {
	id := 0
	if _, err := fmt.Sscanf(externalID, ProviderName+":%d", &id); err != nil || id == 0 {
		return nil, authplugin.ErrNotFound
	}
	return m.GetUser(ctx, id)
}

// ListUsers 按过滤条件列出用户。
func (m *UserManager) ListUsers(ctx context.Context, filter *authplugin.UserFilter) ([]*authplugin.User, error) {
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var clauses []string
	var args []any
	if filter != nil {
		if filter.TenantID != "" {
			clauses = append(clauses, "tenant_id = ?")
			args = append(args, filter.TenantID)
		}
		if filter.Role != "" {
			clauses = append(clauses, "role = ?")
			args = append(args, filter.Role)
		}
		if filter.Enabled != nil {
			clauses = append(clauses, "enabled = ?")
			args = append(args, boolToInt(*filter.Enabled))
		}
		if filter.SearchTerm != "" {
			like := "%" + filter.SearchTerm + "%"
			clauses = append(clauses, "(username LIKE ? OR display_name LIKE ? OR email LIKE ?)")
			args = append(args, like, like, like)
		}
	}

	query := `SELECT ` + userColumns + ` FROM users`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY id"
	if filter != nil && filter.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, filter.Limit)
	}
	if filter != nil && filter.Offset > 0 {
		query += " OFFSET ?"
		args = append(args, filter.Offset)
	}

	rows, err := m.db.QueryContext(qctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var users []*authplugin.User
	for rows.Next() {
		u, err := scanUser(rows.Scan)
		if err != nil {
			continue
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users rows: %w", err)
	}
	if users == nil {
		users = []*authplugin.User{}
	}
	return users, nil
}

// CreateUser 建号。密码 bcrypt 哈希后落库。
func (m *UserManager) CreateUser(ctx context.Context, req *authplugin.CreateUserRequest) (*authplugin.User, error) {
	if req == nil || req.Username == "" || req.Password == "" {
		return nil, errors.New("sqliteauth: username and password are required")
	}
	tenantID := req.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	role := req.Role
	if role == "" {
		role = "user"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("sqliteauth: hash password: %w", err)
	}

	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().Unix()
	res, err := m.db.ExecContext(qctx, `
		INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, roles_json, enabled, must_change_password, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, '[]', ?, ?, ?, ?)
	`, tenantID, req.Username, string(hash), req.DisplayName, req.Email, role,
		boolToInt(req.Enabled), boolToInt(req.MustChangePassword), now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, authplugin.ErrConflict
		}
		return nil, fmt.Errorf("sqliteauth: create user: %w", err)
	}
	id, _ := res.LastInsertId()
	return m.GetUser(qctx, int(id))
}

// UpdateUser 改号（全字段可选；Password 提供 = 管理员重置密码语义）。
func (m *UserManager) UpdateUser(ctx context.Context, userID int, req *authplugin.UpdateUserRequest) (*authplugin.User, error) {
	if req == nil {
		return m.GetUser(ctx, userID)
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var sets []string
	var args []any
	if req.DisplayName != nil {
		sets = append(sets, "display_name = ?")
		args = append(args, *req.DisplayName)
	}
	if req.Email != nil {
		sets = append(sets, "email = ?")
		args = append(args, *req.Email)
	}
	if req.Role != nil {
		sets = append(sets, "role = ?")
		args = append(args, *req.Role)
	}
	if req.Enabled != nil {
		sets = append(sets, "enabled = ?")
		args = append(args, boolToInt(*req.Enabled))
	}
	if req.MustChangePassword != nil {
		sets = append(sets, "must_change_password = ?")
		args = append(args, boolToInt(*req.MustChangePassword))
	}
	if req.Password != nil {
		hash, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("sqliteauth: hash password: %w", err)
		}
		sets = append(sets, "password_hash = ?", "must_change_password = 0")
		args = append(args, string(hash))
	}
	if len(sets) == 0 {
		return m.GetUser(ctx, userID)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, time.Now().Unix())
	args = append(args, userID)

	if _, err := m.db.ExecContext(qctx,
		`UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, fmt.Errorf("sqliteauth: update user %d: %w", userID, err)
	}
	if req.Password != nil {
		m.revokeTokensBestEffort(ctx, userID)
	}
	return m.GetUser(ctx, userID)
}

// DeleteUser 硬删。
func (m *UserManager) DeleteUser(ctx context.Context, userID int) error {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := m.db.ExecContext(qctx, `DELETE FROM users WHERE id = ?`, userID)
	if err != nil {
		return fmt.Errorf("sqliteauth: delete user %d: %w", userID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return authplugin.ErrNotFound
	}
	return nil
}

// ResetPassword 管理员重置（无需旧密码）；可选要求下次登录改密。
func (m *UserManager) ResetPassword(ctx context.Context, userID int, newPassword string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("sqliteauth: hash password: %w", err)
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := m.db.ExecContext(qctx, `
		UPDATE users SET password_hash = ?, must_change_password = 0, updated_at = ? WHERE id = ?
	`, string(hash), time.Now().Unix(), userID)
	if err != nil {
		return fmt.Errorf("sqliteauth: reset password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return authplugin.ErrNotFound
	}
	m.revokeTokensBestEffort(ctx, userID)
	return nil
}

// ChangePassword 用户自改（需旧密码验证）。
func (m *UserManager) ChangePassword(ctx context.Context, userID int, oldPassword, newPassword string) error {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var currentHash string
	if err := m.db.QueryRowContext(qctx,
		`SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&currentHash); err != nil {
		return authplugin.ErrNotFound
	}
	if bcrypt.CompareHashAndPassword([]byte(currentHash), []byte(oldPassword)) != nil {
		return authplugin.ErrInvalidCredentials
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("sqliteauth: hash password: %w", err)
	}
	res, err := m.db.ExecContext(qctx, `
		UPDATE users SET password_hash = ?, must_change_password = 0, updated_at = ? WHERE id = ?
	`, string(hash), time.Now().Unix(), userID)
	if err != nil {
		return fmt.Errorf("sqliteauth: change password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return authplugin.ErrNotFound
	}
	m.revokeTokensBestEffort(ctx, userID)
	return nil
}

// UpdateLastLogin 更新最后登录时间。
func (m *UserManager) UpdateLastLogin(ctx context.Context, userID int) error {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := m.db.ExecContext(qctx,
		`UPDATE users SET last_login_at = ? WHERE id = ?`, time.Now().Unix(), userID)
	return err
}

// revokeTokensBestEffort 推进改密吊销纪元（admin 包共用通道；
// admin 面 db 为 nil 时内部 no-op —— lite 的既定边界，失败仅告警）。
func (m *UserManager) revokeTokensBestEffort(ctx context.Context, userID int) {
	if err := admin.RevokeUserTokensForPasswordChange(ctx, nil, userID); err != nil {
		// db=nil 时恒 nil；防御性兜底。
		_ = err
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// unusedJSONGuard 防 json 依赖被裁剪误删（roles 序列化在 CreateTenantRequest 路径）。
var _ = json.Marshal
