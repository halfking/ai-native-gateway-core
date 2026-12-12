package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
	"github.com/kaixuan/llm-gateway-go/secret"
)

// pluginConfigDB 是 plugin-config GET/PUT 的窄注入面（★ 2026-11-27 L135 轮 ★）。
// 刻意保持窄接口（QueryRow + Exec）：db 字段是具体 *pgxpool.Pool，无法在单测里
// 注入 pgxmock，而「PUT 落库语句形状（整行覆盖、含四列）」与「GET source 判定
// 查询」这两条判据必须能被单测钉住 —— 按 controlledBodyDB / loginDB 的同款
// 范式开窄口。nil ⇒ 用 h.db（生产路径零变化）。
type pluginConfigDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PluginConfigHandler handles plugin configuration management API requests.
// Provides endpoints to query and update provider selections (Native vs Casdoor).
type PluginConfigHandler struct {
	registry *authplugin.Registry
	db       *pgxpool.Pool
	// configDB 是窄注入面：nil ⇒ h.db。作用见 pluginConfigDB 注释。
	configDB pluginConfigDB
	// keyring 是 client_secret 落库加密面（★ 2026-12-03 Casdoor 参数可配置化轮 ★）。
	// nil ⇒ 拒绝带 secret 的 PUT（400 指路 env），GET 的 masked 值退化为纯 "****"
	//（无法解密展示前缀）。生产装配见 cmd/gateway main.go SetPluginConfigKeyring。
	keyring *secret.Keyring
	// rebuildCasdoor 是 PUT 携带参数时的实例重建回调（生产装配到
	// cmd/gateway 的 rebuildCasdoorProviders：用合并后参数重建四 provider
	// 并重注册，失败回滚报错）。nil ⇒ PUT 携带参数被拒（400），防止「表里
	// 存了参数但 provider 实例还是旧参数」的口径分叉。测试注入桩。
	rebuildCasdoor func(cfg *authplugin.CasdoorConfig) error
}

// NewPluginConfigHandler creates a new plugin config handler.
func NewPluginConfigHandler(registry *authplugin.Registry, db *pgxpool.Pool) *PluginConfigHandler {
	return &PluginConfigHandler{
		registry: registry,
		db:       db,
	}
}

// SetPluginConfigKeyring 注入 client_secret 落库加密面（生产：main.go 装配）。
func (h *PluginConfigHandler) SetPluginConfigKeyring(kr *secret.Keyring) {
	h.keyring = kr
}

// SetCasdoorRebuilder 注入 PUT 参数热切换的实例重建回调（生产：main.go 装配）。
func (h *PluginConfigHandler) SetCasdoorRebuilder(fn func(cfg *authplugin.CasdoorConfig) error) {
	h.rebuildCasdoor = fn
}

// setPluginConfigDB 注入窄查询面（仅测试使用；nil ⇒ h.db 生产路径）。
func (h *PluginConfigHandler) setPluginConfigDB(db pluginConfigDB) {
	h.configDB = db
}

// configQuerier 返回生效的查询面：显式注入优先，否则回落具体连接池。
// typed-nil 判定在具体类型上做（Go 经典坑：typed-nil 装进接口后 != nil）。
func (h *PluginConfigHandler) configQuerier() pluginConfigDB {
	if h.configDB != nil {
		return h.configDB
	}
	if h.db == nil {
		return nil
	}
	return h.db
}

// GetPluginConfig handles GET /api/admin/plugin-config
// Returns the current plugin provider configuration.
func (h *PluginConfigHandler) GetPluginConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if h.registry == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "plugin registry not available", nil)
		return
	}

	config := h.registry.Config()
	if config == nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "failed to get plugin config", nil)
		return
	}

	// Get available providers
	authProviders := h.registry.ListAuthProviders()
	userManagers := h.registry.ListUserManagers()
	tenantManagers := h.registry.ListTenantManagers()
	approvalProviders := h.registry.ListApprovalProviders()

	// Check which providers are actually functional
	status := h.checkProviderStatus()

	response := map[string]interface{}{
		"current": map[string]string{
			"auth_provider":     config.AuthProvider,
			"user_manager":      config.UserManager,
			"tenant_manager":    config.TenantManager,
			"approval_provider": config.ApprovalProvider,
		},
		"available": map[string][]string{
			"auth_providers":     authProviders,
			"user_managers":      userManagers,
			"tenant_managers":    tenantManagers,
			"approval_providers": approvalProviders,
		},
		"status": status,
		"source": h.getConfigSource(),
	}

	// ★ 2026-12-03（Casdoor 参数可配置化轮）：registry 参数面 masked 回显。
	// 表列（事实源）里的密文不在此读 —— registry.Casdoor 是启动装配（表>env
	// 合并）后的运行态，GET 读它保证「保存后再 GET」口径一致。secret 永远
	// masked（"******"），参数未配置（nil）⇒ 字段缺省。
	if config.Casdoor != nil {
		response["casdoor_params"] = map[string]interface{}{
			"endpoint":        config.Casdoor.Endpoint,
			"client_id":       config.Casdoor.ClientID,
			"client_secret":   maskCasdoorSecret(config.Casdoor.ClientSecret),
			"organization":    config.Casdoor.Organization,
			"application":     config.Casdoor.Application,
			"tls_skip_verify": config.Casdoor.TLSSkipVerify,
			"certificate":     config.Casdoor.Certificate,
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, response)
}

// UpdatePluginConfig handles PUT /api/admin/plugin-config
// Updates the plugin provider configuration.
//
// ★ 2026-12-03（Casdoor 参数可配置化轮）：请求体新增可选 casdoor_params 段
// （endpoint/client_id/client_secret/organization/application/tls_skip_verify/
// certificate）。语义：
//   - 段缺省 ⇒ 不碰参数（纯 provider 选择切换，零行为变化）。
//   - client_secret 值为 "******"（masked 回显）或空串 ⇒ 保持现状（merge）。
//   - 其余字段空串 ⇒ 保持现状；非空 ⇒ 覆盖。落库前整体经 validateCasdoorParams
//     形状校验，secret 经 AES-256-GCM 加密成信封密文落库。
//   - 携带参数的 PUT 在落库成功后先重建 casdoor provider 实例（rebuildCasdoor
//     回调，生产装配到 cmd/gateway）再 registry.SwapCasdoorConfig —— 「不重启
//     生效」契约扩展到参数级；重建失败 ⇒ 500，表已落库但 registry 保持旧参数
//     （重启后表优先级高于 env ⇒ 重启收敛，PUT 面响应里如实说明）。
func (h *PluginConfigHandler) UpdatePluginConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if h.registry == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "plugin registry not available", nil)
		return
	}

	var req struct {
		AuthProvider     string             `json:"auth_provider"`
		UserManager      string             `json:"user_manager"`
		TenantManager    string             `json:"tenant_manager"`
		ApprovalProvider string             `json:"approval_provider"`
		CasdoorParams    *casdoorParamsWire `json:"casdoor_params"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}

	// Validate that requested providers are available
	if err := h.validateProviderSelection(&struct {
		AuthProvider     string `json:"auth_provider"`
		UserManager      string `json:"user_manager"`
		TenantManager    string `json:"tenant_manager"`
		ApprovalProvider string `json:"approval_provider"`
	}{
		AuthProvider:     req.AuthProvider,
		UserManager:      req.UserManager,
		TenantManager:    req.TenantManager,
		ApprovalProvider: req.ApprovalProvider,
	}); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	// ★ 2026-11-27 L135 轮（P0-2b 热切换收口）：
	//   ① 删除 os.Setenv 四行副作用 —— env 是进程级全局，PUT 之后（a）同进程
	//      的 loadPluginConfig 在重启前不会再读它（热切换根本不靠 env），
	//      （b）重启后 env 覆盖 plugin_config 表 ⇒ 数据库里「已切换」的口径
	//      被启动环境静默打回 ⇒ 配置源分叉。表是唯一事实源。
	//   ② 空字段语义改为「保持现状」：旧实现把空串直接写进 plugin_config 表，
	//      撞 CHECK 约束（valid_*_provider IN ('native','casdoor')）⇒
	//      局部更新请求（只切 approval_provider）今天就是 500；同时空串覆盖
	//      其它列的既有值。现在局部字段合并进当前 registry 配置，整行落库。
	//   ③ savePluginConfig 成功后 registry.SwitchConfig 原子换选择 ⇒ 登录面
	//      （handleLogin → registry.GetAuthProvider）与审批面
	//      （approval_config_handler → registry.GetApprovalProvider）立即用新
	//      provider —— 不重启、不写 env。casdoor 需在网关启动时配置了
	//      CASDOOR_* env（装配点据此注册 casdoor provider），否则 PUT 会在
	//      validateProviderSelection 处被拒（"not available"）。

	// Merge partial request onto the current selection (empty = keep current)
	current := h.registry.Config()
	merged := &pluginConfigUpdate{
		AuthProvider:     firstNonEmpty(req.AuthProvider, current.AuthProvider),
		UserManager:      firstNonEmpty(req.UserManager, current.UserManager),
		TenantManager:    firstNonEmpty(req.TenantManager, current.TenantManager),
		ApprovalProvider: firstNonEmpty(req.ApprovalProvider, current.ApprovalProvider),
	}

	// ── Casdoor 参数段（可选）：merge 进当前 registry 参数 + secret 加密 ──
	var mergedCasdoor *authplugin.CasdoorConfig
	var casdoorSecretChanged bool
	if req.CasdoorParams != nil {
		mc, err := h.mergeCasdoorParams(current.Casdoor, req.CasdoorParams)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		if mc != nil {
			if err := validateCasdoorParamsShape(mc); err != nil {
				respPkg.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("casdoor_params: %v", err), nil)
				return
			}
			mergedCasdoor = mc
			casdoorSecretChanged = req.CasdoorParams.ClientSecret != "" &&
				req.CasdoorParams.ClientSecret != maskedSecretValue
		}
	}

	// Persist to database (plugin_config table) — the single source of truth
	if err := h.savePluginConfig(r.Context(), merged, mergedCasdoor); err != nil {
		writeInternalWriteErr(w, "failed to save configuration", err)
		return
	}

	// Hot-switch the shared registry: subsequent Get*Provider calls resolve
	// against the new selection immediately (no restart).
	if mergedCasdoor != nil {
		// 参数级热切换：先用合并参数重建 casdoor provider 实例（生产回调装配
		// 到 cmd/gateway；重建失败 ⇒ registry 保持旧实例，响应如实说明），
		// 成功后原子换 registry 的 Casdoor 子配置 + provider 选择。
		if h.rebuildCasdoor != nil {
			if err := h.rebuildCasdoor(mergedCasdoor); err != nil {
				writeInternalWriteErr(w, "parameters saved but Casdoor provider rebuild failed. Selection unchanged. Restart required to apply", err)
				return
			}
		} else if casdoorSecretChanged || casdoorParamsDiffer(current.Casdoor, mergedCasdoor) {
			respPkg.
				// 无重建回调（测试/退化装配）且参数真的变了 ⇒ 拒绝热切换谎报。
				// 表已落库 ⇒ 重启后生效；这里如实说明而不是假装热切换成功。
				WriteJSONError(w, http.StatusInternalServerError,
					"parameters saved but no casdoor rebuilder is wired; restart required to apply", nil)
			return
		}
		h.registry.SwapCasdoorConfig(mergedCasdoor, merged.AuthProvider, merged.UserManager, merged.TenantManager, merged.ApprovalProvider)
	} else {
		h.registry.SwitchConfig(merged.AuthProvider, merged.UserManager, merged.TenantManager, merged.ApprovalProvider)
	}

	slog.Info("plugin configuration updated (hot-switched)",
		"auth_provider", merged.AuthProvider,
		"user_manager", merged.UserManager,
		"tenant_manager", merged.TenantManager,
		"approval_provider", merged.ApprovalProvider,
		"casdoor_params_updated", mergedCasdoor != nil,
	)
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": "plugin configuration updated and hot-switched (no restart required)",
		"config": map[string]string{
			"auth_provider":     merged.AuthProvider,
			"user_manager":      merged.UserManager,
			"tenant_manager":    merged.TenantManager,
			"approval_provider": merged.ApprovalProvider,
		},
	})
}

// GetProviderStatus handles GET /api/admin/plugin-providers
// Returns status information for all registered providers.
func (h *PluginConfigHandler) GetProviderStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if h.registry == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "plugin registry not available", nil)
		return
	}

	status := h.checkProviderStatus()
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"providers": status,
		"summary":   h.registry.Summary(),
	})
}

// Helper methods

func (h *PluginConfigHandler) validateProviderSelection(req *struct {
	AuthProvider     string `json:"auth_provider"`
	UserManager      string `json:"user_manager"`
	TenantManager    string `json:"tenant_manager"`
	ApprovalProvider string `json:"approval_provider"`
}) error {
	// Check auth provider
	if req.AuthProvider != "" {
		available := h.registry.ListAuthProviders()
		if !containsStringItem(available, req.AuthProvider) {
			return fmt.Errorf("auth provider %q not available (available: %v)", req.AuthProvider, available)
		}
	}

	// Check user manager
	if req.UserManager != "" {
		available := h.registry.ListUserManagers()
		if !containsStringItem(available, req.UserManager) {
			return fmt.Errorf("user manager %q not available (available: %v)", req.UserManager, available)
		}
	}

	// Check tenant manager
	if req.TenantManager != "" {
		available := h.registry.ListTenantManagers()
		if !containsStringItem(available, req.TenantManager) {
			return fmt.Errorf("tenant manager %q not available (available: %v)", req.TenantManager, available)
		}
	}

	// Check approval provider
	if req.ApprovalProvider != "" {
		available := h.registry.ListApprovalProviders()
		if !containsStringItem(available, req.ApprovalProvider) {
			return fmt.Errorf("approval provider %q not available (available: %v)", req.ApprovalProvider, available)
		}
	}

	return nil
}

func (h *PluginConfigHandler) checkProviderStatus() map[string]interface{} {
	status := make(map[string]interface{})

	// Check auth provider
	authProvider, err := h.registry.GetAuthProvider()
	status["auth_provider"] = map[string]interface{}{
		"name":      getProviderName(authProvider),
		"available": err == nil,
		"error":     getErrorString(err),
	}

	// Check user manager
	userManager, err := h.registry.GetUserManager()
	status["user_manager"] = map[string]interface{}{
		"name":      getProviderName(userManager),
		"available": err == nil,
		"error":     getErrorString(err),
	}

	// Check tenant manager
	tenantManager, err := h.registry.GetTenantManager()
	status["tenant_manager"] = map[string]interface{}{
		"name":      getProviderName(tenantManager),
		"available": err == nil,
		"error":     getErrorString(err),
	}

	// Check approval provider
	approvalProvider, err := h.registry.GetApprovalProvider()
	status["approval_provider"] = map[string]interface{}{
		"name":      getProviderName(approvalProvider),
		"available": err == nil,
		"error":     getErrorString(err),
	}

	return status
}

func (h *PluginConfigHandler) getConfigSource() string {
	// Determine where the current config comes from
	if os.Getenv("AUTH_PROVIDER") != "" {
		return "environment"
	}

	// Check if config exists in database
	db := h.configQuerier()
	if db == nil {
		return "default"
	}
	ctx := context.Background()
	var count int
	err := db.QueryRow(ctx, "SELECT COUNT(*) FROM plugin_config WHERE id = 1").Scan(&count)
	if err == nil && count > 0 {
		return "database"
	}

	return "default"
}

// pluginConfigUpdate is the merged (request ∪ current) provider selection
// that gets persisted and hot-switched. Separate type from the wire request
// struct so savePluginConfig's signature documents what it stores.
type pluginConfigUpdate struct {
	AuthProvider     string
	UserManager      string
	TenantManager    string
	ApprovalProvider string
}

// firstNonEmpty returns a if non-empty, else b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (h *PluginConfigHandler) savePluginConfig(ctx context.Context, req *pluginConfigUpdate, casdoor *authplugin.CasdoorConfig) error {
	db := h.configQuerier()
	if db == nil {
		return fmt.Errorf("database not available")
	}

	// ── casdoor_config JSONB（1014 列）：nil ⇒ 传 NULL，列语义不变 ──────
	var casdoorJSON any
	if casdoor != nil {
		// secret 落库前加密成信封密文（admin/handler.go encryptCred 同款
		// keyring + round-trip 自检）。keyring 缺席 ⇒ 拒存（400 已在入口拦，
		// 这里是防御性再判）。
		cfgCopy := *casdoor
		if cfgCopy.ClientSecret != "" && !strings.Contains(cfgCopy.ClientSecret, ":") {
			if h.keyring == nil {
				return fmt.Errorf("no encryption key configured (CREDENTIAL_ENCRYPTION_KEY/SECRET_KEY): refusing to store client_secret in plaintext")
			}
			envelope, err := h.encryptSecret([]byte(cfgCopy.ClientSecret))
			if err != nil {
				return fmt.Errorf("encrypt casdoor client_secret: %w", err)
			}
			cfgCopy.ClientSecret = envelope
		}
		raw, err := json.Marshal(casdoorConfigJSON{
			Endpoint:      cfgCopy.Endpoint,
			ClientID:      cfgCopy.ClientID,
			ClientSecret:  cfgCopy.ClientSecret,
			Organization:  cfgCopy.Organization,
			Application:   cfgCopy.Application,
			TLSSkipVerify: cfgCopy.TLSSkipVerify,
			Certificate:   cfgCopy.Certificate,
		})
		if err != nil {
			return fmt.Errorf("marshal casdoor config: %w", err)
		}
		casdoorJSON = raw
	}

	// Upsert into plugin_config table（五列整行覆盖；casdoor_config 为 NULL 时
	// ON CONFLICT 分支显式置 NULL —— 「段缺省 = 不碰参数」由调用方传 nil 表达，
	// 走 COALESCE 保持旧值，见下方两个 query 形状）
	if casdoor == nil {
		query := `
			INSERT INTO plugin_config (id, auth_provider, user_manager, tenant_manager, approval_provider, updated_at)
			VALUES (1, $1, $2, $3, $4, NOW())
			ON CONFLICT (id) DO UPDATE SET
				auth_provider = EXCLUDED.auth_provider,
				user_manager = EXCLUDED.user_manager,
				tenant_manager = EXCLUDED.tenant_manager,
				approval_provider = EXCLUDED.approval_provider,
				updated_at = NOW()
		`
		_, err := db.Exec(ctx, query,
			req.AuthProvider,
			req.UserManager,
			req.TenantManager,
			req.ApprovalProvider,
		)
		return err
	}

	query := `
		INSERT INTO plugin_config (id, auth_provider, user_manager, tenant_manager, approval_provider, casdoor_config, updated_at)
		VALUES (1, $1, $2, $3, $4, $5, NOW())
		ON CONFLICT (id) DO UPDATE SET
			auth_provider = EXCLUDED.auth_provider,
			user_manager = EXCLUDED.user_manager,
			tenant_manager = EXCLUDED.tenant_manager,
			approval_provider = EXCLUDED.approval_provider,
			casdoor_config = EXCLUDED.casdoor_config,
			updated_at = NOW()
	`
	_, err := db.Exec(ctx, query,
		req.AuthProvider,
		req.UserManager,
		req.TenantManager,
		req.ApprovalProvider,
		casdoorJSON,
	)
	return err
}

// ============================================================================
// Casdoor 连接参数（★ 2026-12-03 参数可配置化轮 ★）
// ============================================================================

// maskedSecretValue 是 GET 响应里 client_secret 的回显占位。PUT 收到它 =
// 「保持现状」（前端把 masked 值原样发回时不得覆盖真实 secret）。
const maskedSecretValue = "******"

// casdoorParamsWire 是 PUT 请求体里 casdoor_params 段的线格式（snake_case）。
type casdoorParamsWire struct {
	Endpoint      string `json:"endpoint"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	Organization  string `json:"organization"`
	Application   string `json:"application"`
	TLSSkipVerify *bool  `json:"tls_skip_verify"`
	Certificate   string `json:"certificate"`
}

// casdoorConfigJSON 是 plugin_config.casdoor_config 列的存储形状（snake_case，
// 与迁移 1014 文件头注释逐字一致）。secret 字段存信封密文。
type casdoorConfigJSON struct {
	Endpoint      string `json:"endpoint"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	Organization  string `json:"organization"`
	Application   string `json:"application"`
	TLSSkipVerify bool   `json:"tls_skip_verify"`
	Certificate   string `json:"certificate"`
}

// mergeCasdoorParams 把 wire 段 merge 进当前 Casdoor 配置。
// 当前参数为 nil（env-only 或从未配置）⇒ wire 段必须给全必填字段（endpoint/
// client_id/client_secret/organization/application），否则 400。
// secret 为 masked/空 ⇒ 保持现状。返回 nil = 无实质变化（不落参数列）。
func (h *PluginConfigHandler) mergeCasdoorParams(current *authplugin.CasdoorConfig, wire *casdoorParamsWire) (*authplugin.CasdoorConfig, error) {
	base := &authplugin.CasdoorConfig{}
	if current != nil {
		base = &authplugin.CasdoorConfig{
			Endpoint:     current.Endpoint,
			ClientID:     current.ClientID,
			ClientSecret: current.ClientSecret,
			Organization: current.Organization,
			Application:  current.Application,
			Certificate:  current.Certificate,
		}
		// OrgMapping 三元组不在管理面参数里（走 CASDOOR_ORG_MAPPING_* env），
		// merge 时原样保留，避免参数 PUT 悄悄关掉组织映射。
		base.OrgMappingEnabled = current.OrgMappingEnabled
		base.OrgMappingSource = current.OrgMappingSource
		base.OrgMappingFailOpen = current.OrgMappingFailOpen
	}

	base.Endpoint = firstNonEmpty(wire.Endpoint, base.Endpoint)
	base.ClientID = firstNonEmpty(wire.ClientID, base.ClientID)
	base.Organization = firstNonEmpty(wire.Organization, base.Organization)
	base.Application = firstNonEmpty(wire.Application, base.Application)
	base.Certificate = firstNonEmpty(wire.Certificate, base.Certificate)
	if wire.TLSSkipVerify != nil {
		base.TLSSkipVerify = *wire.TLSSkipVerify
	}
	if wire.ClientSecret != "" && wire.ClientSecret != maskedSecretValue {
		secretChanged := wire.ClientSecret != base.ClientSecret
		base.ClientSecret = wire.ClientSecret
		if secretChanged && h.keyring == nil {
			return nil, fmt.Errorf(
				"no encryption key available (CREDENTIAL_ENCRYPTION_KEY/SECRET_KEY/KEYRING_JSON): " +
					"cannot store client_secret; configure the key env or keep using CASDOOR_CLIENT_SECRET env")
		}
	}

	if base.Endpoint == "" && base.ClientID == "" && base.ClientSecret == "" &&
		base.Organization == "" && base.Application == "" {
		return nil, nil // 全空 ⇒ 无参数面
	}
	return base, nil
}

// validateCasdoorParamsShape 服务端形状校验（沿 provider_settings.go
// validateSettingValue 的封闭枚举 + 逐字段校验先例）。必填五件套 + endpoint
// http(s) 前缀，与 pkg/authplugin.validateCasdoorConfig 同口径但不引 env 名。
func validateCasdoorParamsShape(cfg *authplugin.CasdoorConfig) error {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return fmt.Errorf("endpoint is required")
	}
	if !strings.HasPrefix(cfg.Endpoint, "http://") && !strings.HasPrefix(cfg.Endpoint, "https://") {
		return fmt.Errorf("endpoint must start with http:// or https://")
	}
	if strings.TrimSpace(cfg.ClientID) == "" {
		return fmt.Errorf("client_id is required")
	}
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		return fmt.Errorf("client_secret is required")
	}
	if strings.TrimSpace(cfg.Organization) == "" {
		return fmt.Errorf("organization is required")
	}
	if strings.TrimSpace(cfg.Application) == "" {
		return fmt.Errorf("application is required")
	}
	return nil
}

// casdoorParamsDiffer 比较 registry 当前参数与新参数（构造参数面：endpoint/
// client_id/organization/application/tls_skip_verify/certificate；secret 单独
// 由 casdoorSecretChanged 判定，因为当前 registry 值是明文、新值已加密前）。
func casdoorParamsDiffer(cur, next *authplugin.CasdoorConfig) bool {
	if cur == nil {
		return true
	}
	return cur.Endpoint != next.Endpoint ||
		cur.ClientID != next.ClientID ||
		cur.Organization != next.Organization ||
		cur.Application != next.Application ||
		cur.TLSSkipVerify != next.TLSSkipVerify ||
		cur.Certificate != next.Certificate
}

// encryptSecret 加密 secret（AES-256-GCM 信封）+ round-trip 自检
// （admin/handler.go encryptCred 同款纪律：密文先自解验读，坏信封不出手）。
func (h *PluginConfigHandler) encryptSecret(plaintext []byte) (string, error) {
	if h.keyring == nil {
		return "", fmt.Errorf("keyring not configured")
	}
	envelope, err := secret.EncryptAESGCM(plaintext, h.keyring)
	if err != nil {
		return "", err
	}
	if _, derr := secret.DecryptAESGCM(envelope, h.keyring); derr != nil {
		return "", fmt.Errorf("encryptSecret round-trip failed: %w", derr)
	}
	return envelope, nil
}

// maskCasdoorSecret 把信封密文转成 masked 展示值（"******"）。
func maskCasdoorSecret(envelope string) string {
	if envelope == "" {
		return ""
	}
	return maskedSecretValue
}

// Utility functions

func containsStringItem(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

type namedProvider interface {
	Name() string
}

func getProviderName(provider interface{}) string {
	if provider == nil {
		return ""
	}
	if np, ok := provider.(namedProvider); ok {
		return np.Name()
	}
	return "unknown"
}

func getErrorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
