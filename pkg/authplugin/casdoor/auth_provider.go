package casdoor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// isCasdoorCredentialError 判断 err 是否属于「凭据/授权配置类」错误。
//
// ★ 判据：oauth2.RetrieveError 且其 RFC 6749 error code 属凭据族
//
//	（invalid_grant = 用户名或密码错；invalid_client = client_id/secret 错；
//	unauthorized_client = 应用没勾选 password grant）。
//	⇒ 这些仍归 authplugin.ErrInvalidCredentials（调用方映成 401）。
//
// ★ 其它一切（网络不可达 / DNS 失败 / 超时 / 5xx / 未知错误）**不**归凭据错
//
//	⇒ 归服务故障（502/503 语义），且不计入登录失败计数。
//
// ★ 为什么必须分：Casdoor 一次抖动与「用户输错密码」在调用方完全不可区分时，
//
//	运维会被指向错误方向（且真实故障无日志可查）。
func isCasdoorCredentialError(err error) bool {
	if err == nil {
		return false
	}
	var retrieveErr *oauth2.RetrieveError
	if !errors.As(err, &retrieveErr) {
		return false
	}
	switch retrieveErr.ErrorCode {
	case "invalid_grant", "invalid_client", "unauthorized_client":
		return true
	default:
		return false
	}
}

// CasdoorAuthProvider implements authplugin.AuthProvider using Casdoor.
// It handles authentication via Casdoor OAuth2/OIDC and maps external
// Casdoor user IDs to internal user IDs.
type CasdoorAuthProvider struct {
	client       *casdoorsdk.Client
	config       *authplugin.CasdoorConfig
	idMapper     *IDMapper
	provisioner  *userProvisioner
	organization string
	application  string
	orgAuth      *orgOAuthResolver // 多组织密码登录：按组织解析 OAuth 应用（方案 A，2026-12-18）
}

// NewCasdoorAuthProvider creates a Casdoor authentication provider.
// Requires valid Casdoor configuration with endpoint, clientID, and clientSecret.
// The database pool is used for ID mapping operations.
func NewCasdoorAuthProvider(config *authplugin.CasdoorConfig, db *pgxpool.Pool) (*CasdoorAuthProvider, error) {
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

	// ★ 2026-12-24 审计：db 为 nil 时不能把 typed-nil (*pgxpool.Pool)(nil) 装进
	//   DB 接口（接口非 nil、方法调用 panic）——否则 Authenticate 的
	//   `p.idMapper.db != nil` 门恒真、物化路径直接 panic。空 IDMapper 的
	//   db == nil，门正确跳过物化（与注释「db 未装配（单测）时跳过物化」一致）。
	var mapper *IDMapper
	if db != nil {
		mapper = NewIDMapperFromPool(db)
	} else {
		mapper = &IDMapper{}
	}

	// ── 初始化组织映射器（2026-12-02）────────────────────────────
	// 根据配置决定是否启用 Casdoor → 本地组织的自动映射。
	var orgMapper *OrgMapper
	if config.OrgMappingEnabled && config.OrgMappingSource != "" && config.OrgMappingSource != "disabled" {
		if db != nil {
			orgMapperConfig := &OrgMapperConfig{
				Enabled:  true,
				Source:   OrgMappingSource(config.OrgMappingSource),
				FailOpen: config.OrgMappingFailOpen,
			}
			orgMapper = NewOrgMapper(db, orgMapperConfig)
			slog.Info("casdoor: organization mapping enabled",
				"source", config.OrgMappingSource,
				"fail_open", config.OrgMappingFailOpen)
		} else {
			slog.Warn("casdoor: organization mapping enabled but database is not available; org mapping disabled")
		}
	} else {
		slog.Info("casdoor: organization mapping disabled, using native org management")
	}

	return &CasdoorAuthProvider{
		client:       client,
		config:       config,
		idMapper:     mapper,
		provisioner:  newUserProvisioner(mapper, orgMapper),
		organization: config.Organization,
		application:  config.Application,
		orgAuth:      newOrgOAuthResolver(),
	}, nil
}

// Name returns the provider identifier.
func (p *CasdoorAuthProvider) Name() string {
	return "casdoor"
}

// Authenticate verifies username+password against Casdoor and returns auth result.
// This uses OAuth2 password grant flow to obtain an access token from Casdoor.
//
// Flow:
// 1. Call Casdoor OAuth2 password grant with username/password
// 2. Parse JWT token to extract user claims
// 3. Fetch full user details from Casdoor API
// 4. Check if user is enabled/disabled
// 5. Map Casdoor UUID to internal user ID (or create new mapping)
// 6. Return authentication result with tokens
func (p *CasdoorAuthProvider) Authenticate(ctx context.Context, req *authplugin.AuthRequest) (*authplugin.AuthResult, error) {
	if req == nil {
		return nil, fmt.Errorf("auth request is required")
	}
	if req.Username == "" || req.Password == "" {
		return nil, authplugin.ErrInvalidCredentials
	}

	// Call Casdoor OAuth2 password grant
	// This returns an access token if credentials are valid
	//
	// 2026-11-15 12h 审计轮 P1 根修：原调 GetOAuthToken(username, password)
	// 是**授权码模式**签名 GetOAuthToken(code, state)——用户名被当授权码、
	// 密码被当 state 传给 /api/login/oauth2_access_token 的 code 兑换端点，
	// 密码登录必然失败且错误被吞成 ErrInvalidCredentials（无日志）。
	// 正确通道 = Resource Owner Password Credentials Grant
	// （GetOAuthTokenByPassword；前提：Casdoor 应用 Grant types 勾选 password）。
	// 密码 grant + 多组织回退（2026-12-18 方案 A）：先按配置应用登录；
	// 凭据错时按本地目录镜像找用户所属组织并改用该组织 OAuth 应用重试。
	// ★ 2026-11-16 12h 修订审计轮 P2 根修语义保留在 authenticateWithOrgFallback：
	//   凭据类错误（invalid_grant/invalid_client/unauthorized_client）归
	//   ErrInvalidCredentials；网络/超时/5xx/配置故障归服务故障并留 WARN 日志
	//   （否则 Casdoor 一次抖动就把租户登录失败率打上去，且真实故障无日志）。
	// ★ 多组织边界（2026-12-18 方案 A）：
	//   ① 只在「凭据类错误」时尝试组织解析：无候选 / 无可用应用 / 组织应用口令错
	//      一律 ErrInvalidCredentials；管理 API / 证书 API / DB / 网络故障归服务故障；
	//   ② 候选组织来自本地目录镜像 auth_id_mapping（provider='casdoor'），
	//      排除配置组织本身；每组织最多试一次，解析结果按组织短期缓存；
	//   ③ 组织应用凭据取自 Casdoor 管理 API（配置应用需属 built-in 才有全局管理员
	//      权限）；不在登录热路径创建应用；
	//   ④ 组织应用签发的 token 用其应用证书验签，get-user 带 owner/name 限定；
	//   ⑤ 缓存 TTL：正缓存 5 分钟 / 负缓存 30 秒；缓存 client 遇 invalid_client
	//      时清缓存重取一次（覆盖应用 secret 轮换）。
	token, tokenClient, err := p.authenticateWithOrgFallback(ctx, req.Username, req.Password)
	if err != nil {
		return nil, err
	}

	if token == nil || token.AccessToken == "" {
		return nil, authplugin.ErrInvalidCredentials
	}

	// Parse JWT to extract claims（用签发该 token 的 client 验签：不同组织的
	// 应用可能用不同证书签发，见 auth_org_resolution.go）。
	claims, err := tokenClient.ParseJwtToken(token.AccessToken)
	if err != nil {
		return nil, fmt.Errorf("parse casdoor token: %w", err)
	}

	// Get full user details from Casdoor API（带 "owner/name" 限定：非配置组织
	// 的用户按裸用户名查会被配置组织限定而查空）。
	user, err := tokenClient.GetUser(casdoorUserRef(claims))
	if err != nil {
		return nil, fmt.Errorf("get casdoor user: %w", err)
	}

	if user == nil {
		return nil, authplugin.ErrNotFound
	}

	// Check if user is disabled in Casdoor
	if user.IsForbidden {
		return nil, authplugin.ErrUserDisabled
	}

	// ★ 本地租户治理状态检查（2026-12-24 审计）：native 路径与 legacy JWT 路径
	//   都拒绝 disabled 租户的登录，Casdoor 路径此前漏检 ⇒ 租户被停用后，
	//   其下 Casdoor 用户仍可登录拿本地 JWT。租户归属取 Casdoor 组织（user.Owner）。
	if terr := p.checkCasdoorTenantStatus(ctx, user.Owner); terr != nil {
		return nil, terr
	}

	// Map Casdoor user ID to internal ID (or create new mapping)
	mappingID, err := p.idMapper.MapOrCreate(
		ctx,
		"casdoor",
		user.Id,    // Casdoor UUID
		user.Owner, // Organization = tenant
		user.Name,  // Username
		user.DisplayName,
		user.Email,
	)
	if err != nil {
		return nil, fmt.Errorf("id mapping failed: %w", err)
	}

	// ★ 2026-11-27 L135 轮（断点①修复）：把 casdoor 身份**物化成本地 users 行**，
	//   AuthResult.UserID 一律携带 users.id —— 不再直接下发 auth_id_mapping 的
	//   internal_id（独立 SERIAL，与 users.id 是两个 ID 空间；直接下发会撞上
	//   同号 native 用户的撤销纪元/审计/profile 语义）。
	//   db 未装配（单测）时跳过物化、保持旧行为（返回映射 ID），登录面调用方
	//   （admin/handleLogin）在无 DB 时本来就 503。
	//
	// ★ 2026-12-02：传递完整 user 对象给 provisioner，支持组织映射。
	localID := mappingID
	if p.idMapper.db != nil {
		localID, err = p.provisioner.ensureLocalUser(ctx, p.idMapper.db, user, user.Id, user.Owner, user.Name, user.DisplayName, user.Email)
		if err != nil {
			if errors.Is(err, ErrUsernameConflict) {
				// 用户名撞存量本地用户：fail-closed，可判读的错误。
				return nil, fmt.Errorf("%w", err)
			}
			return nil, fmt.Errorf("local user provisioning failed: %w", err)
		}
	}

	// Map Casdoor role to internal role（多角色：主角色 + 完整 roles 数组）
	roles := p.mapRoles(user)
	role := roles[0]

	// Calculate token expiration time
	expiresAt := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)

	return &authplugin.AuthResult{
		Success:      true,
		UserID:       localID,
		ExternalID:   user.Id,
		Username:     user.Name,
		TenantID:     user.Owner,
		Role:         role,
		Roles:        roles,
		DisplayName:  user.DisplayName,
		Email:        user.Email,
		Enabled:      !user.IsForbidden,
		Token:        token.AccessToken,
		TokenType:    "Bearer",
		ExpiresAt:    expiresAt,
		RefreshToken: token.RefreshToken,
		Metadata: map[string]interface{}{
			"casdoor_id":         user.Id,
			"organization":       user.Owner,
			"phone":              user.Phone, // Store phone in metadata
			"casdoor_mapping_id": mappingID,
			"casdoor_roles": func() []string {
				roles := make([]string, len(user.Roles))
				for i, r := range user.Roles {
					roles[i] = r.Name
				}
				return roles
			}(),
			"provider": "casdoor",
		},
	}, nil
}

// checkCasdoorTenantStatus 检查本地租户治理状态（tenants.status）。
//
//   - 未装配 DB（单测）/ 空组织 / default：放行（保持既有行为）；
//   - 本地查无该租户行（尚未镜像/内置组织）：放行（Casdoor 侧用户有效即可）；
//   - status == "disabled"：ErrTenantDisabled（与 native provider 同判据）；
//   - 其它查询错误：返回包装错误（服务故障，不误归成租户禁用）。
func (p *CasdoorAuthProvider) checkCasdoorTenantStatus(ctx context.Context, tenantID string) error {
	if p.idMapper == nil || p.idMapper.db == nil || tenantID == "" || tenantID == "default" {
		return nil
	}
	var status string
	err := p.idMapper.db.QueryRow(ctx, `SELECT status FROM tenants WHERE code = $1`, tenantID).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("check tenant status: %w", err)
	}
	if status == "disabled" {
		return authplugin.ErrTenantDisabled
	}
	return nil
}

// ValidateToken verifies a Casdoor JWT token and returns claims.
// This parses and validates the JWT signature using Casdoor's public key.
func (p *CasdoorAuthProvider) ValidateToken(ctx context.Context, token string) (*authplugin.TokenClaims, error) {
	if token == "" {
		return nil, authplugin.ErrInvalidToken
	}

	// Parse and validate JWT token
	claims, err := p.client.ParseJwtToken(token)
	if err != nil {
		return nil, authplugin.ErrInvalidToken
	}

	if claims == nil {
		return nil, authplugin.ErrInvalidToken
	}

	// Map external ID to internal ID
	// If user is not mapped yet, internal ID will be 0
	internalID, err := p.idMapper.GetByExternalID(ctx, "casdoor", claims.Id, claims.Owner)
	if err != nil {
		// User not mapped yet - this is OK for pure Casdoor tokens
		// They will get mapped on first login via Authenticate()
		internalID = 0
	}

	// Handle audience - take first element if it's a slice
	var audience string
	if len(claims.Audience) > 0 {
		audience = claims.Audience[0]
	}

	// Handle timestamps - NumericDate can be nil
	var issuedAt, expiresAt time.Time
	if claims.IssuedAt != nil {
		issuedAt = claims.IssuedAt.Time
	}
	if claims.ExpiresAt != nil {
		expiresAt = claims.ExpiresAt.Time
	}

	return &authplugin.TokenClaims{
		UserID:     internalID,
		ExternalID: claims.Id,
		Username:   claims.Name,
		TenantID:   claims.Owner,
		Role:       p.mapRoleFromClaims(claims),
		Issuer:     claims.Issuer,
		Audience:   audience,
		IssuedAt:   issuedAt,
		ExpiresAt:  expiresAt,
	}, nil
}

// RefreshToken exchanges a refresh token for a new access token.
// This uses Casdoor's refresh token endpoint to obtain a fresh access token.
func (p *CasdoorAuthProvider) RefreshToken(ctx context.Context, refreshToken string) (*authplugin.AuthResult, error) {
	if refreshToken == "" {
		return nil, fmt.Errorf("refresh token is required")
	}

	// Exchange refresh token for new access token
	token, err := p.client.RefreshOAuthToken(refreshToken)
	if err != nil {
		return nil, fmt.Errorf("refresh casdoor token: %w", err)
	}

	if token == nil || token.AccessToken == "" {
		return nil, fmt.Errorf("invalid token response from casdoor")
	}

	// Parse new token to get user info
	claims, err := p.client.ParseJwtToken(token.AccessToken)
	if err != nil {
		return nil, fmt.Errorf("parse refreshed token: %w", err)
	}

	// Map to internal ID
	internalID, err := p.idMapper.GetByExternalID(ctx, "casdoor", claims.Id, claims.Owner)
	if err != nil {
		return nil, fmt.Errorf("user not mapped: %w", err)
	}

	expiresAt := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)

	return &authplugin.AuthResult{
		Success:      true,
		UserID:       internalID,
		ExternalID:   claims.Id,
		Username:     claims.Name,
		TenantID:     claims.Owner,
		Role:         p.mapRoleFromClaims(claims),
		Token:        token.AccessToken,
		TokenType:    "Bearer",
		ExpiresAt:    expiresAt,
		RefreshToken: token.RefreshToken,
	}, nil
}

// Logout revokes a Casdoor session (if supported).
// Note: Casdoor JWT tokens are stateless and cannot be revoked server-side.
// This is a no-op for Casdoor provider.
func (p *CasdoorAuthProvider) Logout(ctx context.Context, token string) error {
	// Casdoor SDK does not provide token revocation API
	// JWT tokens are stateless and expire naturally
	return nil
}

// SupportsFeature reports which optional features this provider supports.
func (p *CasdoorAuthProvider) SupportsFeature(feature authplugin.AuthFeature) bool {
	switch feature {
	case authplugin.FeaturePasswordAuth:
		return true // OAuth2 password grant
	case authplugin.FeatureTokenValidation:
		return true // JWT validation
	case authplugin.FeatureRefreshToken:
		return true // OAuth2 refresh token
	case authplugin.FeatureSessionRevocation:
		return false // JWT tokens cannot be revoked
	case authplugin.FeatureMFA:
		return false // Not implemented yet (Casdoor supports it though)
	default:
		return false
	}
}

// mapRole converts Casdoor roles to internal role enum.
// 判据收口到 mapCasdoorRoleNames（directory_sync.go），与目录同步同一口径。
func (p *CasdoorAuthProvider) mapRole(user *casdoorsdk.User) string {
	return p.mapRoles(user)[0]
}

// mapRoles 返回网关有效角色数组（主角色在前；无已知角色 ⇒ ["user"]）。
func (p *CasdoorAuthProvider) mapRoles(user *casdoorsdk.User) []string {
	if user == nil {
		return []string{"user"}
	}
	names := make([]string, 0, len(user.Roles))
	for _, role := range user.Roles {
		if role == nil {
			continue
		}
		names = append(names, role.Name)
	}
	return mapCasdoorRoleList(names)
}

// mapRoleFromClaims extracts role from JWT claims.
// Used when we only have the JWT token without full user object.
func (p *CasdoorAuthProvider) mapRoleFromClaims(claims *casdoorsdk.Claims) string {
	if claims == nil {
		return "user"
	}

	// Note: claims.Tag is a string field in casdoor-go-sdk, not a map
	// We'll need to parse it or rely on other claim fields
	// For now, return default role - this can be enhanced based on Casdoor's claim structure
	return "user"
}
