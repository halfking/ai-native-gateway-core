package admin

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// defaultOrgDB 是 ensureDefaultOrganization 需要的最小读写面：
// *pgxpool.Pool、pgx.Tx 与窄接口 usersDB 都满足它。
type defaultOrgDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ensureDefaultOrganization 保证租户存在默认组织（is_default=true）及其
// 组织钱包，返回默认组织 id。
//
// 2026-12-16 核实修复（缺口 §8 建租户/建用户 500）：
// 迁移 1004A 只给「当时已存在的租户」补了默认组织，后续新建租户不会再自动
// 得到默认组织；而 users.org_id NOT NULL + 触发器 ensure_user_has_org 要求
// 租户必须有默认组织 ⇒ POST /api/admin/tenants 建默认管理员、POST /api/users
// 建用户都会 500（现网 115 租户中仅 22 个有默认组织）。
//
// 语义：已有默认组织直接返回；没有则建 code='default' 的默认组织并同步建
// 一行 org_credit_wallets（credit_limit NULL = 不限额、policy=warn，与
// 迁移 1004A 的默认组织钱包口径逐字一致）。
func ensureDefaultOrganization(ctx context.Context, db defaultOrgDB, tenantCode string) (int, error) {
	var id int
	err := db.QueryRow(ctx, `
		SELECT id FROM organizations
		WHERE tenant_id = $1 AND is_default = true
		LIMIT 1
	`, tenantCode).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("lookup default organization: %w", err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		err = db.QueryRow(ctx, `
			INSERT INTO organizations (tenant_id, code, name, description, is_default, enabled)
			VALUES ($1, 'default', $2, $3, true, true)
			ON CONFLICT (tenant_id, code) DO UPDATE SET is_default = true
			RETURNING id
		`, tenantCode, tenantCode+"_default_org",
			"Default organization for tenant "+tenantCode+" (auto-created on demand)").Scan(&id)
		if err != nil {
			return 0, fmt.Errorf("create default organization: %w", err)
		}
	}

	// 2026-12-16 复审修复（中-6）：无条件保证默认组织有钱包——已存在默认组织
	// 但缺 org_credit_wallets 行的历史租户不再被提前 return 漏过。
	if _, err := db.Exec(ctx, `
		INSERT INTO org_credit_wallets
			(org_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy, updated_at)
		VALUES ($1, $2, 0, 0, NULL, 'warn', now())
		ON CONFLICT (org_id) DO NOTHING
	`, id, tenantCode); err != nil {
		return 0, fmt.Errorf("create default organization wallet: %w", err)
	}
	return id, nil
}
