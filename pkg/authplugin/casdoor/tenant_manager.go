package casdoor

import (
	"context"
	"fmt"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// CasdoorTenantManager implements authplugin.TenantManager using Casdoor Organizations.
// It maps Casdoor organizations to internal tenants.
//
// ★ 2026-12-18（管理台写路径接 provider 族轮）实测补齐：
//   - CreateTenant 除建组织外，还给新组织建一个默认应用（<code>-app）——
//     Casdoor 要求每个组织至少有一个应用，否则该组织下 AddUser 被拒
//     （"The organization: X should have one application at least"，本地实测）。
//   - UpdateTenant 接受 Name / DisplayName 两种写法（都落到 org.DisplayName）；
//     旧实现忽略 req.DisplayName。
//   - Get/Update/Delete 的组织不存在判定走 org==nil（get-organization 对不存在
//     的组织返回 status ok + data null ⇒ SDK (nil,nil)），网络/服务错误不再被
//     误报成 ErrNotFound（否则管理台 rename 在 Casdoor 故障时会被静默跳过）。
type CasdoorTenantManager struct {
	client *casdoorsdk.Client
	config *authplugin.CasdoorConfig
}

// NewCasdoorTenantManager creates a Casdoor tenant manager.
func NewCasdoorTenantManager(config *authplugin.CasdoorConfig) (*CasdoorTenantManager, error) {
	if config == nil {
		return nil, fmt.Errorf("casdoor config is required")
	}

	// Validate required fields
	if config.Endpoint == "" {
		return nil, fmt.Errorf("casdoor endpoint is required")
	}
	if config.ClientID == "" {
		return nil, fmt.Errorf("casdoor client_id is required")
	}
	if config.ClientSecret == "" {
		return nil, fmt.Errorf("casdoor client_secret is required")
	}
	if config.Organization == "" {
		return nil, fmt.Errorf("casdoor organization is required")
	}
	if config.Application == "" {
		return nil, fmt.Errorf("casdoor application is required")
	}

	// Initialize Casdoor SDK client
	authConfig := &casdoorsdk.AuthConfig{
		Endpoint:         config.Endpoint,
		ClientId:         config.ClientID,
		ClientSecret:     config.ClientSecret,
		Certificate:      config.Certificate,
		OrganizationName: config.Organization,
		ApplicationName:  config.Application,
	}

	client := casdoorsdk.NewClientWithConf(authConfig)

	return &CasdoorTenantManager{
		client: client,
		config: config,
	}, nil
}

// Name returns the manager identifier.
func (m *CasdoorTenantManager) Name() string {
	return "casdoor"
}

// GetTenant retrieves a tenant by ID (organization name in Casdoor).
func (m *CasdoorTenantManager) GetTenant(ctx context.Context, tenantID string) (*authplugin.Tenant, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenant ID is required")
	}

	// Get organization from Casdoor
	org, err := m.client.GetOrganization(tenantID)
	if err != nil {
		return nil, fmt.Errorf("casdoor: get organization %s: %w", tenantID, err)
	}
	if org == nil {
		return nil, authplugin.ErrNotFound
	}

	return m.convertTenant(org), nil
}

// ListTenants lists all accessible tenants (organizations).
func (m *CasdoorTenantManager) ListTenants(ctx context.Context, filter *authplugin.TenantFilter) ([]*authplugin.Tenant, error) {
	// Get all organizations from Casdoor
	orgs, err := m.client.GetOrganizations()
	if err != nil {
		return nil, fmt.Errorf("failed to list organizations from casdoor: %w", err)
	}

	var result []*authplugin.Tenant
	for _, org := range orgs {
		tenant := m.convertTenant(org)

		// Apply filters
		if filter != nil {
			if filter.Status != "" && tenant.Status != filter.Status {
				continue
			}
			// Additional filters can be added here
		}

		result = append(result, tenant)

		// Apply limit
		if filter != nil && filter.Limit > 0 && len(result) >= filter.Limit {
			break
		}
	}

	return result, nil
}

// defaultApplicationName 是新组织默认应用的命名（Casdoor 应用 owner 恒为 admin，
// 名字全局唯一 ⇒ 用组织名做前缀避免跨组织撞名）。
func defaultApplicationName(orgName string) string {
	return orgName + "-app"
}

// CreateTenant creates a new tenant (organization + default application) in Casdoor.
func (m *CasdoorTenantManager) CreateTenant(ctx context.Context, req *authplugin.CreateTenantRequest) (*authplugin.Tenant, error) {
	if req == nil {
		return nil, fmt.Errorf("create tenant request is required")
	}

	if req.ID == "" {
		return nil, fmt.Errorf("tenant ID is required")
	}

	if req.Name == "" {
		return nil, fmt.Errorf("tenant name is required")
	}

	displayName := req.DisplayName
	if displayName == "" {
		displayName = req.Name
	}

	// Create Casdoor organization object
	org := &casdoorsdk.Organization{
		Owner:       "admin", // Default owner for organizations
		Name:        req.ID,
		CreatedTime: "", // Will be set by Casdoor
		DisplayName: displayName,
		WebsiteUrl:  "",
		Favicon:     "",
	}

	// Create in Casdoor
	affected, err := m.client.AddOrganization(org)
	if err != nil {
		if isCasdoorAlreadyExists(err) {
			return nil, fmt.Errorf("%w: %v", authplugin.ErrConflict, err)
		}
		return nil, fmt.Errorf("failed to create organization in casdoor: %w", err)
	}
	if !affected {
		return nil, fmt.Errorf("failed to create organization in casdoor: no rows affected")
	}

	// ★ 新组织必须至少有一个应用：Casdoor 在 AddUser 时校验
	//   "The organization: <name> should have one application at least"
	//   （2026-12-18 本地 Casdoor 实测）⇒ 同一步创建默认应用。
	app := &casdoorsdk.Application{
		Owner:          "admin",
		Name:           defaultApplicationName(req.ID),
		Organization:   req.ID,
		DisplayName:    defaultApplicationName(req.ID),
		EnablePassword: true,
		GrantTypes:     []string{"password", "refresh_token"},
	}
	appAffected, aerr := m.client.AddApplication(app)
	if aerr != nil || !appAffected {
		// 补偿：删掉刚建的组织，不留「有组织无应用」的半成品
		if _, derr := m.client.DeleteOrganization(org); derr != nil {
			// 补删失败只记到返回 error 里（调用方据此 502；组织残留需人工清理）
			return nil, fmt.Errorf("failed to create default application for organization %s: %v (compensation delete organization failed: %w)", req.ID, aerr, derr)
		}
		if aerr != nil {
			return nil, fmt.Errorf("failed to create default application for organization %s: %w", req.ID, aerr)
		}
		return nil, fmt.Errorf("failed to create default application for organization %s: no rows affected", req.ID)
	}

	// Get created organization to obtain full details
	createdOrg, err := m.client.GetOrganization(req.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch created organization: %w", err)
	}
	if createdOrg == nil {
		return nil, fmt.Errorf("organization not found after creation: %s", req.ID)
	}

	return m.convertTenant(createdOrg), nil
}

// UpdateTenant updates an existing tenant (organization) in Casdoor.
//
// Name 与 DisplayName 都落到 org.DisplayName（网关侧 tenants.name 是展示名；
// Casdoor 组织名 org.Name = 租户码不可改）。
func (m *CasdoorTenantManager) UpdateTenant(ctx context.Context, tenantID string, req *authplugin.UpdateTenantRequest) (*authplugin.Tenant, error) {
	if req == nil {
		return nil, fmt.Errorf("update tenant request is required")
	}

	if tenantID == "" {
		return nil, fmt.Errorf("tenant ID is required")
	}

	// Get existing organization from Casdoor
	org, err := m.client.GetOrganization(tenantID)
	if err != nil {
		return nil, fmt.Errorf("casdoor: get organization %s: %w", tenantID, err)
	}
	if org == nil {
		return nil, authplugin.ErrNotFound
	}

	changed := false
	if req.DisplayName != nil && *req.DisplayName != "" {
		org.DisplayName = *req.DisplayName
		changed = true
	} else if req.Name != nil {
		org.DisplayName = *req.Name
		changed = true
	}
	if !changed {
		// 没有需要写回 Casdoor 的字段 ⇒ 直接返回现状
		return m.convertTenant(org), nil
	}

	// Update in Casdoor
	affected, err := m.client.UpdateOrganization(org)
	if err != nil {
		return nil, fmt.Errorf("failed to update organization in casdoor: %w", err)
	}
	if !affected {
		return nil, fmt.Errorf("failed to update organization in casdoor: no rows affected")
	}

	return m.convertTenant(org), nil
}

// DeleteTenant deletes a tenant (organization) from Casdoor.
func (m *CasdoorTenantManager) DeleteTenant(ctx context.Context, tenantID string) error {
	if tenantID == "" {
		return fmt.Errorf("tenant ID is required")
	}

	// Get organization from Casdoor
	org, err := m.client.GetOrganization(tenantID)
	if err != nil {
		return fmt.Errorf("casdoor: get organization %s: %w", tenantID, err)
	}
	if org == nil {
		return authplugin.ErrNotFound
	}

	// Delete from Casdoor
	affected, err := m.client.DeleteOrganization(org)
	if err != nil {
		return fmt.Errorf("failed to delete organization from casdoor: %w", err)
	}
	if !affected {
		return fmt.Errorf("failed to delete organization from casdoor: no rows affected")
	}

	return nil
}

// DisableTenant disables a tenant (prevents user logins).
// Note: Casdoor organizations don't have a direct enabled/disabled field.
// For now, this is not fully supported.
func (m *CasdoorTenantManager) DisableTenant(ctx context.Context, tenantID string) error {
	// Casdoor doesn't have a native disable/enable feature for organizations
	return fmt.Errorf("disabling tenants is not supported by Casdoor tenant manager")
}

// EnableTenant enables a tenant (allows user logins).
// Note: Casdoor organizations don't have a direct enabled/disabled field.
// For now, this is not fully supported.
func (m *CasdoorTenantManager) EnableTenant(ctx context.Context, tenantID string) error {
	// Casdoor doesn't have a native disable/enable feature for organizations
	return fmt.Errorf("enabling tenants is not supported by Casdoor tenant manager")
}

// SupportsFeature reports which optional features this manager supports.
func (m *CasdoorTenantManager) SupportsFeature(feature authplugin.TenantFeature) bool {
	switch feature {
	case authplugin.FeatureTenantHierarchy:
		return false // Casdoor organizations are flat
	case authplugin.FeatureTenantIsolation:
		return true // Casdoor enforces tenant isolation
	case authplugin.FeatureTenantQuotas:
		return false // Not implemented in this version
	default:
		return false
	}
}

// convertTenant converts a Casdoor organization to authplugin.Tenant.
func (m *CasdoorTenantManager) convertTenant(org *casdoorsdk.Organization) *authplugin.Tenant {
	if org == nil {
		return nil
	}

	// Casdoor organizations don't have a direct status field
	// We assume all organizations are active by default
	status := "active"

	return &authplugin.Tenant{
		ID:          org.Name,
		Name:        org.Name,
		DisplayName: org.DisplayName,
		Status:      status,
		Tags:        []string{},
		IsInternal:  false,
		IsForbidden: false,
		Policy:      nil,
		Metadata: map[string]interface{}{
			"owner":       org.Owner,
			"website_url": org.WebsiteUrl,
			"favicon":     org.Favicon,
			"provider":    "casdoor",
		},
	}
}
