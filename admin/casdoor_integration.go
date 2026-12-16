package admin

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/kaixuan/llm-gateway-go/pkg/casdoor"
)

// getCasdoorClient returns a configured Casdoor client if Casdoor providers are selected.
// Returns nil if Casdoor is not configured or native mode is active.
func (h *Handler) getCasdoorClient() (*casdoor.Client, error) {
	if h.registry == nil {
		return nil, fmt.Errorf("plugin registry not available")
	}

	cfg := h.registry.Config()
	if cfg == nil {
		return nil, fmt.Errorf("failed to get plugin config")
	}

	// Check if Casdoor is configured
	if cfg.Casdoor == nil {
		return nil, nil // Casdoor not configured, use native mode
	}

	// Validate Casdoor configuration
	if cfg.Casdoor.Endpoint == "" || cfg.Casdoor.ClientID == "" || cfg.Casdoor.ClientSecret == "" {
		return nil, fmt.Errorf("casdoor not fully configured (endpoint/client_id/client_secret required)")
	}

	return casdoor.NewClient(cfg.Casdoor.Endpoint, cfg.Casdoor.ClientID, cfg.Casdoor.ClientSecret), nil
}

// isCasdoorMode checks if the system is configured to use Casdoor for user/tenant management.
// This checks if Casdoor providers are selected in the plugin registry.
func (h *Handler) isCasdoorMode() bool {
	if h.registry == nil {
		return false
	}

	cfg := h.registry.Config()
	if cfg == nil {
		return false
	}

	// Check if Casdoor providers are selected
	// (UserManager or TenantManager set to "casdoor")
	return cfg.UserManager == "casdoor" || cfg.TenantManager == "casdoor"
}

// listTenantsFromCasdoor fetches tenants from Casdoor (as organizations)
// and augments them with local statistics.
//
// ★ 2026-12-16（Casdoor 分支审计轮）★ **statusFilter 补齐**：
// 原实现把 Casdoor 组织**无差别**返回 ⇒ ⇒ 原生路径（listTenantsAdmin）支持的
// `?status=`过滤在 Casdoor 路径上**静默失效** ⇒ ⇒ 同一个端点在两种 provider
// 下语义不同 ⇒ ⇒ 前端按 status 过滤会拿到全集。
// ⇒ ⇒ 现补齐：statusFilter 非空时按 status 精确匹配（★ 与原生路径的
// `WHERE status = $1` 同语义 ★）。
func (h *Handler) listTenantsFromCasdoor(ctx context.Context, statusFilter string) ([]tenantInfo, error) {
	client, err := h.getCasdoorClient()
	if err != nil {
		return nil, fmt.Errorf("get casdoor client: %w", err)
	}
	if client == nil {
		return nil, fmt.Errorf("casdoor client not available")
	}

	// Fetch organizations from Casdoor
	orgs, err := client.GetOrganizations(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch organizations: %w", err)
	}

	tenants := make([]tenantInfo, 0, len(orgs))
	for _, org := range orgs {
		fields := casdoor.MapOrganizationToTenantFields(org)

		// ★ status 过滤（★ 与原生路径同语义 ★）
		if statusFilter != "" && fields.Status != statusFilter {
			continue
		}

		tenant := tenantInfo{
			Code:        fields.TenantID,
			Name:        fields.DisplayName,
			Status:      fields.Status,
			Description: fields.Description,
			CreatedAt:   fields.CreatedAt,
			UpdatedAt:   fields.CreatedAt, // Casdoor doesn't have separate updated time
		}

		// Augment with local statistics from database
		h.augmentTenantStats(ctx, &tenant)

		tenants = append(tenants, tenant)
	}

	return tenants, nil
}

// augmentTenantStats adds local database statistics to a tenant record.
// This includes user count, API key count, request stats, and wallet information.
func (h *Handler) augmentTenantStats(ctx context.Context, tenant *tenantInfo) {
	// Set a reasonable timeout for stats queries
	statsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// Query local statistics
	var userCount, keyCount int
	var totalRequests int64
	var balance int64
	var limit *int64
	var policy string

	err := h.userDB().QueryRow(statsCtx, `
		SELECT 
			COALESCE((SELECT COUNT(*) FROM users WHERE tenant_id = $1), 0),
			COALESCE((SELECT COUNT(*) FROM api_keys WHERE tenant_id = $1), 0),
			COALESCE((SELECT SUM(COALESCE(total_requests, 0)) FROM api_keys WHERE tenant_id = $1), 0),
			COALESCE(w.balance_credits, 0),
			w.credit_limit_credits,
			COALESCE(w.credit_policy, 'warn')
		FROM (SELECT 1) AS dummy
		LEFT JOIN tenant_credit_wallets w ON w.tenant_id = $1
	`, tenant.Code).Scan(&userCount, &keyCount, &totalRequests, &balance, &limit, &policy)

	if err != nil {
		slog.Warn("failed to augment tenant stats", "tenant", tenant.Code, "error", err)
		return
	}

	tenant.UserCount = userCount
	tenant.APIKeyCount = keyCount
	tenant.TotalRequests = totalRequests

	// Set wallet info
	b := balance
	tenant.Wallet = &orgWalletInfo{
		BalanceCredits:     &b,
		CreditLimitCredits: limit,
		CreditPolicy:       policy,
	}

	// ★ 2026-12-16（Casdoor 分支审计轮）★ **7 天用量不在这里逐租户查**。
	//
	// 原实现在本函数末尾调 attachTenantUsage7dSingle（每租户一次聚合）⇒
	// ① **N+1**：租户数 N ⇒ N 次扫 canonical 视图 ⇒ 逐租户线性放大；
	// ② **读点重复**：它读的表与 tenants.go 里已有的批量版
	//    attachTenantUsage7d（admin/tenants.go:329）**完全同一张** ⇒
	//    ⇒ 同一份用量被查了两遍（一次逐租户、一次批量）；
	// ③ **canonical 读点门红**：这条读点让 admin/casdoor_integration.go
	//    成为「带 ts范围谓词且直接读 canonical 视图」的文件 ⇒ ⇒ 它必须登记进
	//    canonicalReadPointRegistry 与 canonicalTimeWindowedReadPoints
	//    （admin/canonical_read_points_registry_test.go）⇒ ⇒ 而这条读点本身
	//    是**可去掉的冗余** ⇒ ⇒ 不登记才是正确处置（登记＝把冗余固化进台账）。
	//
	// ⇒ 7 天用量统一由调用方（tenants.go 的 Casdoor 分支）走**批量版**
	// attachTenantUsage7d 一次性算完 ⇒ 行为等价、读点归一。
}

// listUsersFromCasdoor fetches users from Casdoor for a specific organization
// and augments them with local statistics.
func (h *Handler) listUsersFromCasdoor(ctx context.Context, tenantID string) ([]userInfo, error) {
	client, err := h.getCasdoorClient()
	if err != nil {
		return nil, fmt.Errorf("get casdoor client: %w", err)
	}
	if client == nil {
		return nil, fmt.Errorf("casdoor client not available")
	}

	// Fetch users from Casdoor for the organization
	casdoorUsers, err := client.GetUsers(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("fetch users: %w", err)
	}

	users := make([]userInfo, 0, len(casdoorUsers))
	for _, cu := range casdoorUsers {
		fields := casdoor.MapUserToUserFields(cu, tenantID)

		user := userInfo{
			ID:          0, // Casdoor users don't have local DB IDs
			TenantID:    fields.TenantID,
			Username:    fields.Username,
			DisplayName: fields.DisplayName,
			Email:       fields.Email,
			Role:        fields.Role,
			Enabled:     fields.Status == "active",
			CreatedAt:   fields.CreatedAt,
		}

		// Augment with local statistics
		h.augmentUserStats(ctx, &user)

		users = append(users, user)
	}

	return users, nil
}

// augmentUserStats adds local database statistics to a user record.
// This includes wallet information and last login time.
func (h *Handler) augmentUserStats(ctx context.Context, user *userInfo) {
	// Set a reasonable timeout for stats queries
	statsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// Try to find the user in local database by username and tenant_id
	// to get their local ID and stats
	var localID int
	var lastLogin *time.Time
	err := h.userDB().QueryRow(statsCtx,
		`SELECT id, last_login_at FROM users WHERE username = $1 AND tenant_id = $2`,
		user.Username, user.TenantID).Scan(&localID, &lastLogin)

	if err == nil {
		user.ID = localID
		user.LastLoginAt = lastLogin

		// Get wallet information if user exists locally
		var balance int64
		var limit *int64
		var policy string
		err := h.userDB().QueryRow(statsCtx, `
			SELECT 
				COALESCE(balance_credits, 0),
				credit_limit_credits,
				COALESCE(credit_policy, 'warn')
			FROM user_credit_wallets
			WHERE user_id = $1
		`, localID).Scan(&balance, &limit, &policy)

		if err == nil {
			b := balance
			user.Wallet = &orgWalletInfo{
				BalanceCredits:     &b,
				CreditLimitCredits: limit,
				CreditPolicy:       policy,
			}
		}
	} else {
		// User doesn't exist in local database yet
		// This is fine - they're in Casdoor but haven't logged in locally yet
		slog.Debug("casdoor user not found in local database", 
			"username", user.Username, 
			"tenant", user.TenantID)
	}
}

// listAllUsersFromCasdoor fetches all users from all Casdoor organizations.
// This is used when super_admin wants to see all users across all tenants.
func (h *Handler) listAllUsersFromCasdoor(ctx context.Context) ([]userInfo, error) {
	client, err := h.getCasdoorClient()
	if err != nil {
		return nil, fmt.Errorf("get casdoor client: %w", err)
	}
	if client == nil {
		return nil, fmt.Errorf("casdoor client not available")
	}

	// First, get all organizations
	orgs, err := client.GetOrganizations(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch organizations: %w", err)
	}

	allUsers := make([]userInfo, 0)

	// Fetch users from each organization
	for _, org := range orgs {
		orgUsers, err := h.listUsersFromCasdoor(ctx, org.Name)
		if err != nil {
			slog.Warn("failed to fetch users for organization", 
				"org", org.Name, 
				"error", err)
			continue
		}
		allUsers = append(allUsers, orgUsers...)
	}

	return allUsers, nil
}
