package sqliteauth

// TenantManager 实现 authplugin.TenantManager：SQLite tenants 表上的租户
// 生命周期。lite 形态的核心消费场景只有两个：
//  1. 登录面租户状态检查（AuthProvider 内联 SQL，不走本管理器）；
//  2. 管理面 /api/auth/me、租户列表等只读端点。
//
// TenantPolicy / ApprovalProvider 是多租户治理面，lite 形态不承载：
//   - Policy 恒 nil（登录面不读它）；
//   - ApprovalProvider 用 noApprovalProvider 占位（registry IsConfigured
//     需要 non-nil 注册项；lite 无审批面，方法恒返回 disabled 配置）。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// TenantManager 实现 authplugin.TenantManager（SQLite 版）。
type TenantManager struct {
	db *sql.DB
}

var _ authplugin.TenantManager = (*TenantManager)(nil)

// NewTenantManager 创建 SQLite 租户管理器。
func NewTenantManager(db *sql.DB) (*TenantManager, error) {
	if db == nil {
		return nil, errors.New("sqliteauth: db must not be nil")
	}
	return &TenantManager{db: db}, nil
}

// Name 返回管理器标识。
func (m *TenantManager) Name() string { return ProviderName }

// SupportsFeature：支持隔离语义声明；无层级/配额面。
func (m *TenantManager) SupportsFeature(f authplugin.TenantFeature) bool {
	switch f {
	case authplugin.FeatureTenantIsolation:
		return true
	default:
		return false
	}
}

func scanTenant(scan func(dest ...any) error) (*authplugin.Tenant, error) {
	var t authplugin.Tenant
	var createdAt, updatedAt int64
	if err := scan(&t.ID, &t.Name, &t.DisplayName, &t.Status, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	t.CreatedAt = time.Unix(createdAt, 0)
	t.UpdatedAt = time.Unix(updatedAt, 0)
	return &t, nil
}

// GetTenant 按租户 code 取租户。
func (m *TenantManager) GetTenant(ctx context.Context, tenantID string) (*authplugin.Tenant, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	t, err := scanTenant(m.db.QueryRowContext(qctx, `
		SELECT code, name, display_name, status, created_at, updated_at FROM tenants WHERE code = ?
	`, tenantID).Scan)
	if err != nil {
		return nil, fmt.Errorf("get tenant %s: %w", tenantID, authplugin.ErrNotFound)
	}
	return t, nil
}

// ListTenants 列出租户。
func (m *TenantManager) ListTenants(ctx context.Context, filter *authplugin.TenantFilter) ([]*authplugin.Tenant, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	query := `SELECT code, name, display_name, status, created_at, updated_at FROM tenants`
	if filter != nil && filter.Status != "" {
		query += " WHERE status = '" + strings.ReplaceAll(filter.Status, "'", "") + "'"
	}
	query += " ORDER BY code"
	if filter != nil && filter.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d OFFSET %d", filter.Limit, filter.Offset)
	}

	rows, err := m.db.QueryContext(qctx, query)
	if err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	defer rows.Close()

	out := []*authplugin.Tenant{}
	for rows.Next() {
		t, err := scanTenant(rows.Scan)
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateTenant 建租户（code 唯一）。
func (m *TenantManager) CreateTenant(ctx context.Context, req *authplugin.CreateTenantRequest) (*authplugin.Tenant, error) {
	if req == nil || req.ID == "" || req.Name == "" {
		return nil, errors.New("sqliteauth: tenant id and name are required")
	}
	displayName := req.DisplayName
	if displayName == "" {
		displayName = req.Name
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().Unix()
	if _, err := m.db.ExecContext(qctx, `
		INSERT INTO tenants (code, name, display_name, status, created_at, updated_at)
		VALUES (?, ?, ?, 'active', ?, ?)
	`, req.ID, req.Name, displayName, now, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, authplugin.ErrConflict
		}
		return nil, fmt.Errorf("sqliteauth: create tenant: %w", err)
	}
	return m.GetTenant(qctx, req.ID)
}

// UpdateTenant 改租户元数据。
func (m *TenantManager) UpdateTenant(ctx context.Context, tenantID string, req *authplugin.UpdateTenantRequest) (*authplugin.Tenant, error) {
	if req == nil {
		return m.GetTenant(ctx, tenantID)
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var sets []string
	var args []any
	if req.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *req.Name)
	}
	if req.DisplayName != nil {
		sets = append(sets, "display_name = ?")
		args = append(args, *req.DisplayName)
	}
	if len(sets) == 0 {
		return m.GetTenant(ctx, tenantID)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, time.Now().Unix())
	args = append(args, tenantID)
	if _, err := m.db.ExecContext(qctx,
		`UPDATE tenants SET `+strings.Join(sets, ", ")+` WHERE code = ?`, args...); err != nil {
		return nil, fmt.Errorf("sqliteauth: update tenant: %w", err)
	}
	return m.GetTenant(ctx, tenantID)
}

// DeleteTenant 删租户。有用户挂靠时拒绝（SQLite 外键不覆盖本查询语义）。
func (m *TenantManager) DeleteTenant(ctx context.Context, tenantID string) error {
	if tenantID == "default" {
		return errors.New("sqliteauth: cannot delete default tenant")
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var n int
	if err := m.db.QueryRowContext(qctx,
		`SELECT COUNT(*) FROM users WHERE tenant_id = ?`, tenantID).Scan(&n); err != nil {
		return fmt.Errorf("sqliteauth: count tenant users: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("sqliteauth: tenant %s still has %d users", tenantID, n)
	}
	res, err := m.db.ExecContext(qctx, `DELETE FROM tenants WHERE code = ?`, tenantID)
	if err != nil {
		return fmt.Errorf("sqliteauth: delete tenant: %w", err)
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return authplugin.ErrNotFound
	}
	return nil
}

// EnableTenant / DisableTenant 切租户状态（disabled ⇒ 登录被拒）。
func (m *TenantManager) EnableTenant(ctx context.Context, tenantID string) error {
	return m.setStatus(ctx, tenantID, "active")
}

func (m *TenantManager) DisableTenant(ctx context.Context, tenantID string) error {
	return m.setStatus(ctx, tenantID, "disabled")
}

func (m *TenantManager) setStatus(ctx context.Context, tenantID, status string) error {
	if tenantID == "default" && status != "active" {
		return errors.New("sqliteauth: cannot disable default tenant")
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := m.db.ExecContext(qctx,
		`UPDATE tenants SET status = ?, updated_at = ? WHERE code = ?`,
		status, time.Now().Unix(), tenantID)
	if err != nil {
		return fmt.Errorf("sqliteauth: set tenant status: %w", err)
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return authplugin.ErrNotFound
	}
	return nil
}

// noApprovalProvider 是 lite 形态的审批面占位：registry 的 ApprovalProvider
// 槽位必须有 non-nil 注册项（IsConfigured 校验），而 lite 无审批治理面。
// 所有读返回 disabled 配置/空集，所有写返回明确错误（不谎报成功）。
type noApprovalProvider struct{}

var _ authplugin.ApprovalProvider = (*noApprovalProvider)(nil)

func (noApprovalProvider) Name() string { return ProviderName }

func (noApprovalProvider) SupportsFeature(f authplugin.ApprovalFeature) bool { return false }

func (noApprovalProvider) GetConfig(ctx context.Context, tenantID string) (*authplugin.ApprovalConfig, error) {
	return &authplugin.ApprovalConfig{Enabled: false, TimeoutAction: "deny"}, nil
}

func (noApprovalProvider) UpdateConfig(ctx context.Context, tenantID string, config *authplugin.ApprovalConfig) error {
	return errors.New("sqliteauth: approval plane is not available in lite mode")
}

func (noApprovalProvider) GetApprovers(ctx context.Context, tenantID string) ([]*authplugin.Approver, error) {
	return []*authplugin.Approver{}, nil
}

func (noApprovalProvider) AddApprover(ctx context.Context, tenantID string, approver *authplugin.Approver) error {
	return errors.New("sqliteauth: approval plane is not available in lite mode")
}

func (noApprovalProvider) UpdateApprover(ctx context.Context, tenantID, userID string, approver *authplugin.Approver) error {
	return errors.New("sqliteauth: approval plane is not available in lite mode")
}

func (noApprovalProvider) RemoveApprover(ctx context.Context, tenantID, userID string) error {
	return errors.New("sqliteauth: approval plane is not available in lite mode")
}

func (noApprovalProvider) GetRules(ctx context.Context, tenantID string) ([]*authplugin.ApprovalRule, error) {
	return []*authplugin.ApprovalRule{}, nil
}

func (noApprovalProvider) AddRule(ctx context.Context, tenantID string, rule *authplugin.ApprovalRule) error {
	return errors.New("sqliteauth: approval plane is not available in lite mode")
}

func (noApprovalProvider) RemoveRule(ctx context.Context, tenantID, ruleName string) error {
	return errors.New("sqliteauth: approval plane is not available in lite mode")
}

// NewApprovalProvider 返回 lite 审批面占位。
func NewApprovalProvider() authplugin.ApprovalProvider { return noApprovalProvider{} }
