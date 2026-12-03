package authplugin

import (
	"fmt"
	"sync"
)

// Registry manages plugin lifecycle and provider selection.
// It acts as a service locator for authentication-related providers.
//
// Thread-safe for concurrent access.
type Registry struct {
	mu                sync.RWMutex
	authProviders     map[string]AuthProvider
	userManagers      map[string]UserManager
	tenantManagers    map[string]TenantManager
	approvalProviders map[string]ApprovalProvider
	config            *PluginConfig
}

// PluginConfig specifies which plugins to use and their configuration.
type PluginConfig struct {
	// Provider selection (keys match registered provider names)
	AuthProvider     string // e.g., "native", "casdoor", "ldap"
	UserManager      string // e.g., "native", "casdoor"
	TenantManager    string // e.g., "native", "casdoor"
	ApprovalProvider string // e.g., "native", "hybrid"

	// Provider-specific configuration
	Native  *NativeConfig  // Native PostgreSQL provider config
	Casdoor *CasdoorConfig // Casdoor provider config
}

// NativeConfig contains native PostgreSQL provider configuration.
type NativeConfig struct {
	DatabaseDSN   string // PostgreSQL connection string
	JWTSecret     string // JWT signing secret (HS256)
	EncryptionKey []byte // Encryption key for sensitive data (32 bytes for AES-256)
}

// CasdoorConfig contains Casdoor connection parameters.
type CasdoorConfig struct {
	Endpoint      string // Casdoor server endpoint (e.g., https://casdoor.example.com)
	ClientID      string // OAuth2 client ID
	ClientSecret  string // OAuth2 client secret
	Organization  string // Casdoor organization name
	Application   string // Casdoor application name
	TLSSkipVerify bool   // Skip TLS verification (only for testing)
	Certificate   string // Optional: TLS certificate for verification

	// ★ 组织映射配置（2026-12-02 新增）
	// 控制是否将 Casdoor 用户自动映射到本地业务组织（organizations 表）。
	OrgMappingEnabled  bool   // 是否启用组织映射（false = 使用本地原生组织管理）
	OrgMappingSource   string // 映射数据源：affiliation/tag/type/manual/disabled（默认 disabled）
	OrgMappingFailOpen bool   // 映射失败时是否放行登录（true = 放行不设置 org_id；false = 拒绝登录）
}

// NewRegistry creates a new plugin registry with the given configuration.
func NewRegistry(config *PluginConfig) *Registry {
	if config == nil {
		config = &PluginConfig{
			AuthProvider:     "native",
			UserManager:      "native",
			TenantManager:    "native",
			ApprovalProvider: "native",
		}
	}
	return &Registry{
		authProviders:     make(map[string]AuthProvider),
		userManagers:      make(map[string]UserManager),
		tenantManagers:    make(map[string]TenantManager),
		approvalProviders: make(map[string]ApprovalProvider),
		config:            config,
	}
}

// ============================================================================
// AuthProvider Registration and Retrieval
// ============================================================================

// RegisterAuthProvider registers an authentication provider.
// Returns an error if a provider with the same name is already registered.
func (r *Registry) RegisterAuthProvider(provider AuthProvider) error {
	if provider == nil {
		return fmt.Errorf("authplugin: cannot register nil auth provider")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	name := provider.Name()
	if name == "" {
		return fmt.Errorf("authplugin: auth provider must have a non-empty name")
	}

	if _, exists := r.authProviders[name]; exists {
		return fmt.Errorf("authplugin: auth provider %q already registered", name)
	}

	r.authProviders[name] = provider
	return nil
}

// GetAuthProvider returns the configured authentication provider.
// Returns an error if the configured provider is not registered.
func (r *Registry) GetAuthProvider() (AuthProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	name := r.config.AuthProvider
	if name == "" {
		name = "native"
	}

	provider, ok := r.authProviders[name]
	if !ok {
		return nil, fmt.Errorf("authplugin: auth provider %q not found (available: %v)",
			name, r.listAuthProviders())
	}

	return provider, nil
}

// ListAuthProviders returns the names of all registered auth providers.
func (r *Registry) ListAuthProviders() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listAuthProviders()
}

func (r *Registry) listAuthProviders() []string {
	names := make([]string, 0, len(r.authProviders))
	for name := range r.authProviders {
		names = append(names, name)
	}
	return names
}

// ============================================================================
// UserManager Registration and Retrieval
// ============================================================================

// RegisterUserManager registers a user manager.
// Returns an error if a manager with the same name is already registered.
func (r *Registry) RegisterUserManager(manager UserManager) error {
	if manager == nil {
		return fmt.Errorf("authplugin: cannot register nil user manager")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	name := manager.Name()
	if name == "" {
		return fmt.Errorf("authplugin: user manager must have a non-empty name")
	}

	if _, exists := r.userManagers[name]; exists {
		return fmt.Errorf("authplugin: user manager %q already registered", name)
	}

	r.userManagers[name] = manager
	return nil
}

// GetUserManager returns the configured user manager.
// Returns an error if the configured manager is not registered.
func (r *Registry) GetUserManager() (UserManager, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	name := r.config.UserManager
	if name == "" {
		name = "native"
	}

	manager, ok := r.userManagers[name]
	if !ok {
		return nil, fmt.Errorf("authplugin: user manager %q not found (available: %v)",
			name, r.listUserManagers())
	}

	return manager, nil
}

// ListUserManagers returns the names of all registered user managers.
func (r *Registry) ListUserManagers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listUserManagers()
}

func (r *Registry) listUserManagers() []string {
	names := make([]string, 0, len(r.userManagers))
	for name := range r.userManagers {
		names = append(names, name)
	}
	return names
}

// ============================================================================
// TenantManager Registration and Retrieval
// ============================================================================

// RegisterTenantManager registers a tenant manager.
// Returns an error if a manager with the same name is already registered.
func (r *Registry) RegisterTenantManager(manager TenantManager) error {
	if manager == nil {
		return fmt.Errorf("authplugin: cannot register nil tenant manager")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	name := manager.Name()
	if name == "" {
		return fmt.Errorf("authplugin: tenant manager must have a non-empty name")
	}

	if _, exists := r.tenantManagers[name]; exists {
		return fmt.Errorf("authplugin: tenant manager %q already registered", name)
	}

	r.tenantManagers[name] = manager
	return nil
}

// GetTenantManager returns the configured tenant manager.
// Returns an error if the configured manager is not registered.
func (r *Registry) GetTenantManager() (TenantManager, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	name := r.config.TenantManager
	if name == "" {
		name = "native"
	}

	manager, ok := r.tenantManagers[name]
	if !ok {
		return nil, fmt.Errorf("authplugin: tenant manager %q not found (available: %v)",
			name, r.listTenantManagers())
	}

	return manager, nil
}

// ListTenantManagers returns the names of all registered tenant managers.
func (r *Registry) ListTenantManagers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listTenantManagers()
}

func (r *Registry) listTenantManagers() []string {
	names := make([]string, 0, len(r.tenantManagers))
	for name := range r.tenantManagers {
		names = append(names, name)
	}
	return names
}

// ============================================================================
// ApprovalProvider Registration and Retrieval
// ============================================================================

// RegisterApprovalProvider registers an approval provider.
// Returns an error if a provider with the same name is already registered.
func (r *Registry) RegisterApprovalProvider(provider ApprovalProvider) error {
	if provider == nil {
		return fmt.Errorf("authplugin: cannot register nil approval provider")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	name := provider.Name()
	if name == "" {
		return fmt.Errorf("authplugin: approval provider must have a non-empty name")
	}

	if _, exists := r.approvalProviders[name]; exists {
		return fmt.Errorf("authplugin: approval provider %q already registered", name)
	}

	r.approvalProviders[name] = provider
	return nil
}

// GetApprovalProvider returns the configured approval provider.
// Returns an error if the configured provider is not registered.
func (r *Registry) GetApprovalProvider() (ApprovalProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	name := r.config.ApprovalProvider
	if name == "" {
		name = "native"
	}

	provider, ok := r.approvalProviders[name]
	if !ok {
		return nil, fmt.Errorf("authplugin: approval provider %q not found (available: %v)",
			name, r.listApprovalProviders())
	}

	return provider, nil
}

// ListApprovalProviders returns the names of all registered approval providers.
func (r *Registry) ListApprovalProviders() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listApprovalProviders()
}

func (r *Registry) listApprovalProviders() []string {
	names := make([]string, 0, len(r.approvalProviders))
	for name := range r.approvalProviders {
		names = append(names, name)
	}
	return names
}

// ============================================================================
// Utility Methods
// ============================================================================

// Config returns a copy of the registry configuration.
func (r *Registry) Config() *PluginConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()

	// Return a shallow copy to prevent external mutation
	configCopy := *r.config
	return &configCopy
}

// IsConfigured checks if all required providers are registered and configured.
func (r *Registry) IsConfigured() error {
	if _, err := r.GetAuthProvider(); err != nil {
		return fmt.Errorf("auth provider not configured: %w", err)
	}
	if _, err := r.GetUserManager(); err != nil {
		return fmt.Errorf("user manager not configured: %w", err)
	}
	if _, err := r.GetTenantManager(); err != nil {
		return fmt.Errorf("tenant manager not configured: %w", err)
	}
	if _, err := r.GetApprovalProvider(); err != nil {
		return fmt.Errorf("approval provider not configured: %w", err)
	}
	return nil
}

// Summary returns a human-readable summary of the registry configuration.
func (r *Registry) Summary() string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return fmt.Sprintf("AuthPlugin Registry:\n"+
		"  Auth Provider: %s (available: %v)\n"+
		"  User Manager: %s (available: %v)\n"+
		"  Tenant Manager: %s (available: %v)\n"+
		"  Approval Provider: %s (available: %v)",
		r.config.AuthProvider, r.listAuthProviders(),
		r.config.UserManager, r.listUserManagers(),
		r.config.TenantManager, r.listTenantManagers(),
		r.config.ApprovalProvider, r.listApprovalProviders(),
	)
}

// ============================================================================
// Hot-switch (2026-11-27 L135 round, breakpoint ③ fix)
// ============================================================================

// SwitchConfig atomically replaces the provider-selection part of the
// registry configuration. It is the hot-switch entry the plugin-config PUT
// handler uses: after a successful switch, every subsequent Get*Provider call
// resolves against the new selection — no restart, no env mutation.
//
// The Casdoor/Native sub-config pointers are carried over unchanged (they
// describe connection parameters, not selection). Passing nil is a no-op.
//
// ★ 语义边界：切换只改「选中谁」，不改「有谁」。若新选择指向一个尚未注册的
//
//	provider，Get*Provider 会返回 not-found —— 调用方（plugin-config PUT）
//	先经 validateProviderSelection 确认目标在 available 列表里才允许到这里。
func (r *Registry) SwitchConfig(authProvider, userManager, tenantManager, approvalProvider string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Copy-on-write: replace the config struct wholesale so any reader that
	// holds an old *PluginConfig copy (Config() returns a shallow copy) keeps
	// a coherent snapshot.
	next := *r.config
	if authProvider != "" {
		next.AuthProvider = authProvider
	}
	if userManager != "" {
		next.UserManager = userManager
	}
	if tenantManager != "" {
		next.TenantManager = tenantManager
	}
	if approvalProvider != "" {
		next.ApprovalProvider = approvalProvider
	}
	r.config = &next
}

// SwapCasdoorConfig atomically replaces the Casdoor connection sub-config and
// (optionally) the provider selection in one step. It is the hot-swap entry
// the plugin-config PUT handler uses when the request carries new Casdoor
// connection parameters: provider instances are rebuilt by the caller
// (cmd/gateway re-wiring) BEFORE this call, so the swap is pure state.
//
// ★ 2026-12-03（Casdoor 参数可配置化轮）：SwitchConfig 刻意不触达
// Casdoor/Native 子配置（连接参数不是选择）；但「表字段在场 > env 回退」的
// 参数链要求 PUT 面能把新参数写进 registry，否则 GET 读到的永远是启动时的
// env 快照。nil casdoor 是 no-op（只换选择），空串选择字段同样保持现状。
func (r *Registry) SwapCasdoorConfig(casdoor *CasdoorConfig, authProvider, userManager, tenantManager, approvalProvider string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	next := *r.config
	if casdoor != nil {
		next.Casdoor = casdoor
	}
	if authProvider != "" {
		next.AuthProvider = authProvider
	}
	if userManager != "" {
		next.UserManager = userManager
	}
	if tenantManager != "" {
		next.TenantManager = tenantManager
	}
	if approvalProvider != "" {
		next.ApprovalProvider = approvalProvider
	}
	r.config = &next
}

// ReplaceCasdoorProviders atomically swaps the registered casdoor provider
// instances (auth / user manager / tenant manager / approval) with freshly
// rebuilt ones. This is the other half of parameter hot-swap: provider
// instances capture their casdoorsdk client at construction time, so new
// connection parameters require NEW instances — Register* would reject the
// duplicate name, hence this dedicated replace entry.
//
// 全部四个参数必须非 nil 且 Name()=="casdoor"（否则整体不换、返回错误）：
// 「半新半旧」的 provider 集合比全旧更危险（登录面/审批面口径分叉）。
func (r *Registry) ReplaceCasdoorProviders(auth AuthProvider, user UserManager, tenant TenantManager, approval ApprovalProvider) error {
	if auth == nil || user == nil || tenant == nil || approval == nil {
		return fmt.Errorf("authplugin: ReplaceCasdoorProviders requires all four providers (got auth=%v user=%v tenant=%v approval=%v)",
			auth != nil, user != nil, tenant != nil, approval != nil)
	}
	if auth.Name() != "casdoor" || user.Name() != "casdoor" || tenant.Name() != "casdoor" || approval.Name() != "casdoor" {
		return fmt.Errorf("authplugin: ReplaceCasdoorProviders expects providers named %q (got %q/%q/%q/%q)",
			"casdoor", auth.Name(), user.Name(), tenant.Name(), approval.Name())
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.authProviders["casdoor"] = auth
	r.userManagers["casdoor"] = user
	r.tenantManagers["casdoor"] = tenant
	r.approvalProviders["casdoor"] = approval
	return nil
}
