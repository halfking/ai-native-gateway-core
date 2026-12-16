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
func (h *Handler) listTenantsFromCasdoor(ctx context.Context) ([]tenantInfo, error) {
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

	err := h.db.QueryRow(statsCtx, `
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

	// Optionally attach 7-day usage (like listTenantsAdmin does)
	// This is done separately in the original implementation
	h.attachTenantUsage7dSingle(statsCtx, tenant)
}

// attachTenantUsage7dSingle attaches 7-day usage statistics for a single tenant.
func (h *Handler) attachTenantUsage7dSingle(ctx context.Context, tenant *tenantInfo) {
	var requests, tokens, credits int64
	var cost float64

	err := h.db.QueryRow(ctx, `
		SELECT 
			COUNT(*)::bigint,
			COALESCE(SUM(COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0)), 0)::bigint,
			COALESCE(SUM(COALESCE(credits_charged, 0)), 0)::bigint,
			COALESCE(SUM(COALESCE(cost_usd, 0)), 0)::float8
		FROM request_logs_with_current_month
		WHERE tenant_id = $1
		  AND ts >= NOW() - INTERVAL '7 days'
	`, tenant.Code).Scan(&requests, &tokens, &credits, &cost)

	if err != nil {
		slog.Warn("failed to attach 7-day usage", "tenant", tenant.Code, "error", err)
		return
	}

	tenant.Requests7d = requests
	tenant.Tokens7d = tokens
	tenant.Credits7d = credits
	tenant.Cost7d = cost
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
	err := h.db.QueryRow(statsCtx,
		`SELECT id, last_login_at FROM users WHERE username = $1 AND tenant_id = $2`,
		user.Username, user.TenantID).Scan(&localID, &lastLogin)

	if err == nil {
		user.ID = localID
		user.LastLoginAt = lastLogin

		// Get wallet information if user exists locally
		var balance int64
		var limit *int64
		var policy string
		err := h.db.QueryRow(statsCtx, `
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
