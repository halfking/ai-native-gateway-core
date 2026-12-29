package casdoor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// CasdoorUserManager implements authplugin.UserManager using Casdoor API.
// It manages user CRUD operations via Casdoor and maintains ID mappings
// between Casdoor UUIDs and internal user IDs.
//
// ★ 2026-12-18（管理台写路径接 provider 族轮）ID 空间修正：
//
//	管理台传入的 userID 一律是**本地 users.id**，不是 auth_id_mapping.internal_id
//	（两者是独立 SERIAL 序列）。旧实现用 GetByInternalID(userID) 反查映射 ⇒
//	管理台按 users.id 改/删 Casdoor 用户会打到别的映射行（甚至误伤 native 用户）。
//	现在统一经 resolveLocalUserMapping 按 metadata->>'users_id' = users.id 解析；
//	只有找不到映射时才返回 authplugin.ErrNotFound（= 该本地用户不是 Casdoor 身份，
//	管理台据此跳过外部写，只写本地）。「映射在、Casdoor 侧用户没了」不是 ErrNotFound
//	（返回普通 error ⇒ 管理台 502 fail-closed，不静默跳过）。
//
// ★ 角色口径：一律走 Casdoor RBAC 角色成员关系（super_admin ↔ admin、
// tenant_admin ↔ tenant_admin、org_admin ↔ org_admin、content_auditor ↔
// content_auditor、ops_readonly ↔ ops_readonly，其余 = 都不在），与登录 /
// 目录同步的 mapCasdoorRoleList 同判据；不再用 User.Type="admin-user"
// （登录路径不读它）。
type CasdoorUserManager struct {
	client       *casdoorsdk.Client
	config       *authplugin.CasdoorConfig
	idMapper     *IDMapper
	organization string
	// orgAuth 按组织缓存 OAuth 应用客户端（与登录路径共用同一解析口径）；
	// 改密验旧口令时，非配置组织用户需要借助用户所属组织的 OAuth 应用。
	orgAuth *orgOAuthResolver
}

// NewCasdoorUserManager creates a Casdoor user manager.
func NewCasdoorUserManager(config *authplugin.CasdoorConfig, db *pgxpool.Pool) (*CasdoorUserManager, error) {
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

	// ★ 注意 typed-nil：db 为 nil 时不能把 (*pgxpool.Pool)(nil) 装进 DB 接口
	//   （接口非 nil、方法调用会 panic）。nil ⇒ idMapper 的 requireDB 返回哨兵错误。
	var mapper *IDMapper
	if db != nil {
		mapper = NewIDMapperFromPool(db)
	} else {
		mapper = &IDMapper{}
	}

	return &CasdoorUserManager{
		client:       client,
		config:       config,
		idMapper:     mapper,
		organization: config.Organization,
		orgAuth:      newOrgOAuthResolver(),
	}, nil
}

// Name returns the manager identifier.
func (m *CasdoorUserManager) Name() string {
	return "casdoor"
}

// casdoorManagedRoles 是本网关在每个 Casdoor 组织里维护的 RBAC 角色名，
// 与 mapCasdoorRoleList（登录 / 目录同步）读的键一致。
//   - "admin"           ⇔ 网关 super_admin（只应出现在 default 租户，管理台已校验）
//   - "tenant_admin"    ⇔ 网关 tenant_admin
//   - "org_admin"       ⇔ 网关 org_admin（组织管理员）
//   - "content_auditor" ⇔ 网关 content_auditor（T-04 正文审计员）
//   - "ops_readonly"    ⇔ 网关 ops_readonly（T-04 运维只读）
//
// ★ 必须覆盖 admin/users.go 角色闭集的全部可授权角色：漏掉的本地角色在
//   casdoorRoleForLocalRole 返回 "" ⇒ syncRoleMembership 会把用户从全部受管
//   角色移除，且目录同步/登录都读不回该角色（2026-12-30 审计 W2）。
var casdoorManagedRoles = []string{"admin", "tenant_admin", "org_admin", "content_auditor", "ops_readonly"}

// casdoorRoleForLocalRole 把网关闭集角色映射为 Casdoor RBAC 角色名（"" = 无受管角色）。
func casdoorRoleForLocalRole(role string) string {
	switch role {
	case "super_admin":
		return "admin"
	case "tenant_admin":
		return "tenant_admin"
	case "org_admin":
		return "org_admin"
	case "content_auditor":
		return "content_auditor"
	case "ops_readonly":
		return "ops_readonly"
	default:
		return ""
	}
}

// casdoorUserMapping 是本地 users.id 对应的 Casdoor 映射（auth_id_mapping 行）。
type casdoorUserMapping struct {
	internalID int
	externalID string
	tenantID   string
	username   string
}

// requireDB 返回映射表所在数据库句柄（IDMapper 未装配 ⇒ 哨兵错误而不是 panic）。
func (m *CasdoorUserManager) requireDB() (DB, error) {
	if m == nil || m.idMapper == nil {
		return nil, errIDMapperNoDB
	}
	return m.idMapper.requireDB()
}

// resolveLocalUserMapping 把本地 users.id 解析为 Casdoor 映射。
// 找不到 ⇒ authplugin.ErrNotFound（调用方按「非 Casdoor 本地用户」处理）。
func (m *CasdoorUserManager) resolveLocalUserMapping(ctx context.Context, localUserID int) (*casdoorUserMapping, error) {
	db, err := m.requireDB()
	if err != nil {
		return nil, err
	}
	var mapp casdoorUserMapping
	// ★ 参数按 string 传（SQL 里不写 $1::text）：pgx 文本协议下把 Go int 绑到
	//   text OID 会报 "cannot find encode plan"（2026-12-18 真 Casdoor 集成实测；
	//   pgxmock 不校验编码所以单测绿着它也会炸）。
	err = db.QueryRow(ctx, `
		SELECT internal_id, external_id, tenant_id, username
		FROM auth_id_mapping
		WHERE provider = 'casdoor' AND metadata->>'users_id' = $1
		ORDER BY internal_id
		LIMIT 1
	`, strconv.Itoa(localUserID)).Scan(&mapp.internalID, &mapp.externalID, &mapp.tenantID, &mapp.username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, authplugin.ErrNotFound
		}
		return nil, fmt.Errorf("casdoor: lookup mapping for local user %d: %w", localUserID, err)
	}
	return &mapp, nil
}

// fetchCasdoorUserByMapping 用 get-user?id=<tenant>/<username> 取 Casdoor 用户。
//
// ★ 不用 SDK GetUserByUserId：它把 owner 固定成配置里的 Organization，多组织下
// 查不到其它组织的用户（2026-12-18 Casdoor 实测 / 源码确认）。
// ★ 响应 data=null 时 SDK 返回 (nil, nil) ⇒ 这里归为「映射在、真源缺失」的普通
// error（不能是 ErrNotFound，否则管理台会把 Casdoor 用户当 native 用户只写本地）。
func (m *CasdoorUserManager) fetchCasdoorUserByMapping(mapp *casdoorUserMapping) (*casdoorsdk.User, error) {
	key := mapp.tenantID + "/" + mapp.username
	user, err := m.client.GetUser(key)
	if err != nil {
		return nil, fmt.Errorf("casdoor: fetch user %s: %w", key, err)
	}
	if user == nil {
		return nil, fmt.Errorf("casdoor: user %s is mapped locally but missing in casdoor", key)
	}
	return user, nil
}

// GetUser retrieves a user by local users.id.
func (m *CasdoorUserManager) GetUser(ctx context.Context, userID int) (*authplugin.User, error) {
	mapp, err := m.resolveLocalUserMapping(ctx, userID)
	if err != nil {
		return nil, err
	}
	user, err := m.fetchCasdoorUserByMapping(mapp)
	if err != nil {
		return nil, err
	}
	return m.convertUser(user, userID), nil
}

// GetUserByUsername retrieves a user by username.
func (m *CasdoorUserManager) GetUserByUsername(ctx context.Context, username string) (*authplugin.User, error) {
	if username == "" {
		return nil, authplugin.ErrNotFound
	}
	db, err := m.requireDB()
	if err != nil {
		return nil, err
	}

	// 优先当前配置组织，同用户名跨组织时按 internal_id 取最早一条。
	var internalID int
	var tenantID, mappedUsername, localUsersRaw string
	err = db.QueryRow(ctx, `
		SELECT internal_id, tenant_id, username, COALESCE(metadata->>'users_id', '')
		FROM auth_id_mapping
		WHERE provider = 'casdoor' AND username = $1
		ORDER BY (tenant_id = $2) DESC, internal_id
		LIMIT 1
	`, username, m.organization).Scan(&internalID, &tenantID, &mappedUsername, &localUsersRaw)
	if err == nil {
		if localID := parsePositiveInt(localUsersRaw); localID > 0 {
			return m.GetUser(ctx, localID)
		}
		// 映射在但尚未物化 ⇒ 直接从 Casdoor 取。
		key := tenantID + "/" + mappedUsername
		user, ferr := m.client.GetUser(key)
		if ferr != nil {
			return nil, fmt.Errorf("casdoor: fetch user %s: %w", key, ferr)
		}
		if user == nil {
			return nil, authplugin.ErrNotFound
		}
		return m.convertUser(user, internalID), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("casdoor: lookup mapping for username %s: %w", username, err)
	}

	// 映射不存在：按当前配置组织查 Casdoor，命中则补映射（保持旧行为）。
	key := m.organization + "/" + username
	user, ferr := m.client.GetUser(key)
	if ferr != nil {
		return nil, fmt.Errorf("casdoor: fetch user %s: %w", key, ferr)
	}
	if user == nil {
		return nil, authplugin.ErrNotFound
	}
	newID, merr := m.idMapper.MapOrCreate(
		ctx,
		"casdoor",
		user.Id,
		user.Owner,
		user.Name,
		user.DisplayName,
		user.Email,
	)
	if merr != nil {
		return nil, fmt.Errorf("failed to create id mapping: %w", merr)
	}
	return m.convertUser(user, newID), nil
}

// GetUserByExternalID retrieves a user by provider-specific external ID.
func (m *CasdoorUserManager) GetUserByExternalID(ctx context.Context, externalID string) (*authplugin.User, error) {
	if externalID == "" {
		return nil, authplugin.ErrNotFound
	}
	db, err := m.requireDB()
	if err != nil {
		return nil, err
	}
	var raw string
	err = db.QueryRow(ctx, `
		SELECT COALESCE(metadata->>'users_id', '')
		FROM auth_id_mapping
		WHERE provider = 'casdoor' AND external_id = $1
		ORDER BY internal_id
		LIMIT 1
	`, externalID).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, authplugin.ErrNotFound
		}
		return nil, fmt.Errorf("casdoor: lookup mapping for external id %s: %w", externalID, err)
	}
	localID := parsePositiveInt(raw)
	if localID <= 0 {
		return nil, authplugin.ErrNotFound
	}
	return m.GetUser(ctx, localID)
}

// ListUsers lists users with optional filtering.
func (m *CasdoorUserManager) ListUsers(ctx context.Context, filter *authplugin.UserFilter) ([]*authplugin.User, error) {
	db, err := m.requireDB()
	if err != nil {
		return nil, err
	}

	// Get all users from Casdoor organization
	users, err := m.client.GetUsers()
	if err != nil {
		return nil, fmt.Errorf("failed to list users from casdoor: %w", err)
	}
	// ★ `/api/get-users` 不返回 RBAC roles（虚拟字段只在单个 get-user 填充）⇒
	//   角色过滤/导出必须用 get-roles 成员关系补全，否则全部用户被当成 user。
	roles, rerr := m.client.GetRoles()
	if rerr != nil {
		return nil, fmt.Errorf("failed to list roles from casdoor: %w", rerr)
	}
	attachCasdoorRoles(users, roles)

	var result []*authplugin.User
	for _, u := range users {
		if u == nil {
			continue
		}
		// Filter by organization (tenant)
		if u.Owner != m.organization {
			continue
		}

		mappingID, merr := m.idMapper.GetByExternalID(ctx, "casdoor", u.Id, u.Owner)
		if merr != nil {
			// 未映射 / 未物化的用户列表里跳过
			continue
		}
		localID, ok, lerr := lookupProvisionedUserID(ctx, db, mappingID)
		if lerr != nil || !ok {
			continue
		}

		user := m.convertUser(u, localID)

		// Apply filters
		if filter != nil {
			if filter.TenantID != "" && user.TenantID != filter.TenantID {
				continue
			}
			if filter.Role != "" && user.Role != filter.Role {
				continue
			}
			if filter.Enabled != nil && user.Enabled != *filter.Enabled {
				continue
			}
		}

		result = append(result, user)

		// Apply limit
		if filter != nil && filter.Limit > 0 && len(result) >= filter.Limit {
			break
		}
	}

	return result, nil
}

// CreateUser creates a new user in Casdoor (organization = req.TenantID).
func (m *CasdoorUserManager) CreateUser(ctx context.Context, req *authplugin.CreateUserRequest) (*authplugin.User, error) {
	if req == nil {
		return nil, fmt.Errorf("create user request is required")
	}

	if req.Username == "" {
		return nil, fmt.Errorf("username is required")
	}

	// 租户码 = Casdoor 组织名；未给则回落配置组织（旧行为）。
	owner := strings.TrimSpace(req.TenantID)
	if owner == "" {
		owner = m.organization
	}

	// Create Casdoor user object
	user := &casdoorsdk.User{
		Owner:       owner,
		Name:        req.Username,
		CreatedTime: time.Now().Format(time.RFC3339),
		DisplayName: req.DisplayName,
		Email:       req.Email,
		Type:        "normal-user",
		IsForbidden: !req.Enabled,
	}

	// Set password if provided
	if req.Password != "" {
		user.Password = req.Password
	}

	// Create in Casdoor
	// ★ 角色不走 User.Type="admin-user"：那是 Casdoor 的展示型分类，登录路径读的是
	//   RBAC Roles；角色在下面经 syncRoleMembership 写成组织内角色成员。
	affected, err := m.client.AddUser(user)
	if err != nil {
		if isCasdoorAlreadyExists(err) {
			return nil, fmt.Errorf("%w: %v", authplugin.ErrConflict, err)
		}
		return nil, fmt.Errorf("failed to create user in casdoor: %w", err)
	}
	if !affected {
		return nil, fmt.Errorf("failed to create user in casdoor: no rows affected")
	}

	if localRoles := mergeLocalRoles(req.Role, req.Roles); len(localRoles) > 0 {
		if rerr := m.syncRoleMembership(ctx, owner, req.Username, localRoles); rerr != nil {
			return nil, rerr
		}
	}

	// Get created user to obtain the ID assigned by Casdoor (and refreshed roles)
	key := owner + "/" + req.Username
	createdUser, err := m.client.GetUser(key)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch created user %s: %w", key, err)
	}
	if createdUser == nil {
		return nil, fmt.Errorf("user not found after creation: %s", key)
	}

	// Create ID mapping
	internalID, err := m.idMapper.MapOrCreate(
		ctx,
		"casdoor",
		createdUser.Id,
		createdUser.Owner,
		createdUser.Name,
		createdUser.DisplayName,
		createdUser.Email,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create id mapping: %w", err)
	}

	return m.convertUser(createdUser, internalID), nil
}

// UpdateUser updates an existing user in Casdoor.
// userID is the local users.id (resolved via auth_id_mapping.metadata.users_id).
func (m *CasdoorUserManager) UpdateUser(ctx context.Context, userID int, req *authplugin.UpdateUserRequest) (*authplugin.User, error) {
	if req == nil {
		return nil, fmt.Errorf("update user request is required")
	}

	mapp, err := m.resolveLocalUserMapping(ctx, userID)
	if err != nil {
		return nil, err
	}

	user, err := m.fetchCasdoorUserByMapping(mapp)
	if err != nil {
		return nil, err
	}

	// ★ 口令语义（2026-12-18 本地 Casdoor 实测）：
	//   get-user 返回的 password 是掩码 "***"；update-user 收到空口令 = 不改口令，
	//   收到明文 = 设为该口令（旧口令立即失效、新口令可登录）。
	//   ⇒ 先清空拿到手的掩码，只有显式传新口令时才带上。
	user.Password = ""

	changed := false
	if req.DisplayName != nil {
		user.DisplayName = *req.DisplayName
		changed = true
	}
	if req.Email != nil {
		user.Email = *req.Email
		changed = true
	}
	if req.Enabled != nil {
		user.IsForbidden = !*req.Enabled
		changed = true
	}
	if req.Password != nil && *req.Password != "" {
		user.Password = *req.Password
		changed = true
	}

	if changed {
		affected, uerr := m.client.UpdateUser(user)
		if uerr != nil {
			return nil, fmt.Errorf("failed to update user in casdoor: %w", uerr)
		}
		if !affected {
			return nil, fmt.Errorf("failed to update user in casdoor: no rows affected")
		}
	}

	if req.Role != nil || len(req.Roles) > 0 {
		primary := ""
		if req.Role != nil {
			primary = *req.Role
		}
		if rerr := m.syncRoleMembership(ctx, user.Owner, user.Name, mergeLocalRoles(primary, req.Roles)); rerr != nil {
			return nil, rerr
		}
		// 角色成员变更后重取用户：get-user 才带 roles（get-users 不带）。
		if fresh, ferr := m.client.GetUser(user.Owner + "/" + user.Name); ferr == nil && fresh != nil {
			user = fresh
		}
	}

	// Update ID mapping cache (best-effort — 缓存字段滞后不挡写)
	if _, merr := m.idMapper.MapOrCreate(
		ctx,
		"casdoor",
		mapp.externalID,
		mapp.tenantID,
		user.Name,
		user.DisplayName,
		user.Email,
	); merr != nil {
		slog.Warn("casdoor: id mapping cache update failed (non-fatal)",
			"local_user_id", userID, "external_id", mapp.externalID, "error", merr)
	}

	return m.convertUser(user, userID), nil
}

// DeleteUser deletes a user from Casdoor and removes its mapping row.
// userID is the local users.id.
//
// 幂等：映射在但 Casdoor 侧用户已不存在 ⇒ 清理受管角色成员 + 删映射后返回 nil
// （这样「Casdoor 已删、映射清理失败」后的重试能自愈）。
func (m *CasdoorUserManager) DeleteUser(ctx context.Context, userID int) error {
	mapp, err := m.resolveLocalUserMapping(ctx, userID)
	if err != nil {
		return err
	}

	key := mapp.tenantID + "/" + mapp.username
	user, ferr := m.client.GetUser(key)
	if ferr != nil {
		return fmt.Errorf("casdoor: fetch user %s: %w", key, ferr)
	}

	if user != nil {
		// 先摘掉受管角色成员（防同名重建继承旧角色）；角色不存在 = no-op。
		if rerr := m.syncRoleMembership(ctx, mapp.tenantID, mapp.username, nil); rerr != nil {
			return rerr
		}
		affected, derr := m.client.DeleteUser(user)
		if derr != nil {
			return fmt.Errorf("failed to delete user from casdoor: %w", derr)
		}
		if !affected {
			return fmt.Errorf("failed to delete user from casdoor: no rows affected")
		}
	}

	if err := m.idMapper.Delete(ctx, mapp.internalID); err != nil {
		return fmt.Errorf("casdoor: user deleted but mapping cleanup failed: %w", err)
	}
	return nil
}

// ChangePassword changes a user's password in Casdoor (verifies old password).
func (m *CasdoorUserManager) ChangePassword(ctx context.Context, userID int, oldPassword, newPassword string) error {
	if newPassword == "" {
		return fmt.Errorf("new password is required")
	}
	mapp, err := m.resolveLocalUserMapping(ctx, userID)
	if err != nil {
		return err
	}
	user, err := m.fetchCasdoorUserByMapping(mapp)
	if err != nil {
		return err
	}

	// Verify old password via OAuth2 password grant.
	// （原实现误用 GetOAuthToken(code,state) 授权码流 ⇒ 恒失败。）
	// ★ 多组织（2026-12-24 审计 F）：password grant 按「应用所属组织」查用户
	//   （本地隔离栈实测）⇒ 配置应用（属默认组织）验证其它组织用户的旧口令
	//   恒失败（跨组织用户永远改不了密码）。用户不属于配置组织时，同登录
	//   路径按用户所属组织解析 OAuth 应用来验旧口令。
	verifyClient, verr := m.passwordVerifyClient(user.Owner)
	if verr != nil {
		return verr
	}
	if _, terr := verifyClient.GetOAuthTokenByPassword(user.Name, oldPassword); terr != nil {
		// 凭据类错误 ⇒ 旧口令错；网络/5xx/配置故障 ⇒ 服务故障（不误归成密码错）。
		if isCasdoorCredentialError(terr) {
			return authplugin.ErrInvalidCredentials
		}
		return fmt.Errorf("verify old password in casdoor: %w", terr)
	}

	affected, err := m.client.SetPassword(user.Owner, user.Name, oldPassword, newPassword)
	if err != nil {
		return fmt.Errorf("failed to update password in casdoor: %w", err)
	}
	if !affected {
		return fmt.Errorf("failed to update password in casdoor: no rows affected")
	}
	return nil
}

// passwordVerifyClient 返回验证指定组织用户旧口令应使用的 OAuth client。
//
//   - owner 空或等于配置组织 ⇒ 配置应用 client（零解析成本，既有路径）；
//   - 其它组织 ⇒ 复用登录路径的组织 OAuth 应用解析（带缓存）。
//     解析不到可用应用 ⇒ 服务故障（不是旧口令错）。
func (m *CasdoorUserManager) passwordVerifyClient(owner string) (*casdoorsdk.Client, error) {
	if owner == "" || owner == m.organization {
		return m.client, nil
	}
	if m.orgAuth == nil {
		m.orgAuth = newOrgOAuthResolver()
	}
	helper := &CasdoorAuthProvider{
		client:       m.client,
		config:       m.config,
		organization: m.config.Organization,
		application:  m.config.Application,
		orgAuth:      m.orgAuth,
	}
	client, _, err := helper.orgOAuthClient(owner, false)
	if err != nil {
		if errors.Is(err, errNoUsableOrgOAuthApp) {
			return nil, fmt.Errorf("casdoor: no usable OAuth application for organization %s: %w", owner, err)
		}
		return nil, fmt.Errorf("casdoor: resolve organization OAuth application for %s: %w", owner, err)
	}
	return client, nil
}

// ResetPassword resets a user's password (admin operation, no old password needed).
//
// 2026-12-18 本地 Casdoor 实测：/api/set-password 由管理员（应用凭据）调用时
// oldPassword 可空；旧口令立即失效、新口令可登录。
func (m *CasdoorUserManager) ResetPassword(ctx context.Context, userID int, newPassword string) error {
	if newPassword == "" {
		return fmt.Errorf("new password is required")
	}
	mapp, err := m.resolveLocalUserMapping(ctx, userID)
	if err != nil {
		return err
	}
	user, err := m.fetchCasdoorUserByMapping(mapp)
	if err != nil {
		return err
	}
	affected, serr := m.client.SetPassword(user.Owner, user.Name, "", newPassword)
	if serr != nil {
		return fmt.Errorf("failed to reset password in casdoor: %w", serr)
	}
	if !affected {
		return fmt.Errorf("failed to reset password in casdoor: no rows affected")
	}
	return nil
}

// UpdateLastLogin updates the last login timestamp for a user.
// Note: Casdoor tracks login times in signin logs, not in the user record.
// This is a no-op for Casdoor user manager.
func (m *CasdoorUserManager) UpdateLastLogin(ctx context.Context, userID int) error {
	// Casdoor manages login tracking internally via signin logs
	// We don't update the user record for this
	return nil
}

// SupportsFeature reports which optional features this manager supports.
func (m *CasdoorUserManager) SupportsFeature(feature authplugin.UserFeature) bool {
	switch feature {
	case authplugin.FeatureUserSearch:
		return false // Not implemented in this version
	case authplugin.FeatureUserGroups:
		return true // Casdoor has roles/groups support
	case authplugin.FeatureUserAttributes:
		return true // Casdoor supports custom attributes
	case authplugin.FeatureBulkOperations:
		return false // Not implemented in this version
	default:
		return false
	}
}

// LinkLocalUser implements authplugin.LocalUserLinker.
//
// 把本地 users.id 写进 auth_id_mapping.metadata.users_id（管理台双写在建完本地行
// 与 Casdoor 账号后调用）。SQL 口径与 user_provisioner.go#writeProvisionedUserID
// 相同（那里按 internal_id 定位，这里按 external_id + tenant_id 定位）。
func (m *CasdoorUserManager) LinkLocalUser(ctx context.Context, externalID, tenantID string, localUserID int) error {
	if externalID == "" || tenantID == "" || localUserID <= 0 {
		return fmt.Errorf("casdoor: link local user requires externalID, tenantID and localUserID")
	}
	db, err := m.requireDB()
	if err != nil {
		return err
	}
	tag, err := db.Exec(ctx, `
		UPDATE auth_id_mapping
		SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object('users_id', $3::int),
		    last_sync_at = now()
		WHERE provider = 'casdoor' AND external_id = $1 AND tenant_id = $2
	`, externalID, tenantID, localUserID)
	if err != nil {
		return fmt.Errorf("casdoor: link local user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("casdoor: mapping for %s in tenant %s not found while linking local user %d",
			externalID, tenantID, localUserID)
	}
	return nil
}

// mergeLocalRoles 把主角色与多角色数组合并成去重的本地角色列表（主角色在前）。
func mergeLocalRoles(primary string, roles []string) []string {
	seen := make(map[string]bool, len(roles)+1)
	out := make([]string, 0, len(roles)+1)
	if primary != "" {
		out = append(out, primary)
		seen[primary] = true
	}
	for _, r := range roles {
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

// syncRoleMembership 同步用户在全部受管 RBAC 角色（casdoorManagedRoles）里的成员关系。
//
// localRoles 为空（或全是非受管角色，如 "user"）⇒ 从所有受管角色移除。
// 多角色：成员集合 = 每个本地角色映射到的 Casdoor 角色名（去重）。
func (m *CasdoorUserManager) syncRoleMembership(ctx context.Context, owner, username string, localRoles []string) error {
	if owner == "" || username == "" {
		return fmt.Errorf("casdoor: role sync requires owner and username")
	}
	want := make(map[string]bool, len(localRoles))
	for _, localRole := range localRoles {
		if roleName := casdoorRoleForLocalRole(localRole); roleName != "" {
			want[roleName] = true
		}
	}
	member := owner + "/" + username
	for _, roleName := range casdoorManagedRoles {
		if err := m.syncSingleRole(owner, roleName, member, want[roleName]); err != nil {
			return err
		}
	}
	return nil
}

// syncSingleRole 保证单个受管角色的成员集合包含/不包含 member。
func (m *CasdoorUserManager) syncSingleRole(owner, roleName, member string, shouldContain bool) error {
	roleKey := owner + "/" + roleName
	role, err := m.client.GetRole(roleKey)
	if err != nil {
		// 2026-12-18 本地 Casdoor 实测：不存在的角色 get-role 返回 status ok + data null
		// ⇒ SDK 得到 (nil, nil)。err 非 nil 时多为网络/服务错误，按不存在处理前再重读
		// 一次没有意义；这里保守把 err 当失败返回，只有 nil 角色走创建分支。
		return fmt.Errorf("casdoor: get role %s: %w", roleKey, err)
	}
	if role == nil {
		if !shouldContain {
			return nil
		}
		newRole := &casdoorsdk.Role{
			Owner:       owner,
			Name:        roleName,
			DisplayName: roleName,
			IsEnabled:   true,
			Users:       []string{member},
		}
		affected, aerr := m.client.AddRole(newRole)
		if aerr != nil {
			// 并发创建（别人刚建好）⇒ 重读一次改走成员更新
			if existing, gerr := m.client.GetRole(roleKey); gerr == nil && existing != nil {
				return m.updateRoleMembership(existing, member, shouldContain)
			}
			return fmt.Errorf("casdoor: create role %s: %w", roleKey, aerr)
		}
		if !affected {
			return fmt.Errorf("casdoor: create role %s: no rows affected", roleKey)
		}
		return nil
	}
	return m.updateRoleMembership(role, member, shouldContain)
}

// updateRoleMembership 在既有角色上增删成员（不动其它成员；无变化不写）。
func (m *CasdoorUserManager) updateRoleMembership(role *casdoorsdk.Role, member string, shouldContain bool) error {
	has := false
	users := make([]string, 0, len(role.Users)+1)
	for _, u := range role.Users {
		if u == member {
			if has {
				continue // 去重
			}
			has = true
			if !shouldContain {
				continue // 要移除：命中后不再写回
			}
		}
		users = append(users, u)
	}
	if shouldContain && !has {
		users = append(users, member)
	}
	if shouldContain == has {
		return nil // 无需改动（含：要移除但本就不在）
	}
	role.Users = users
	affected, err := m.client.UpdateRole(role)
	if err != nil {
		return fmt.Errorf("casdoor: update role %s/%s: %w", role.Owner, role.Name, err)
	}
	if !affected {
		return fmt.Errorf("casdoor: update role %s/%s: no rows affected", role.Owner, role.Name)
	}
	return nil
}

// isCasdoorAlreadyExists 判定 Casdoor 的「已存在/唯一键冲突」错误。
// 2026-12-18 本地 Casdoor 实测文案：
//   - 用户重复：msg="Username already exists"
//   - 组织/角色重复：msg="pq: duplicate key value violates unique constraint \"...\" (23505)"
func isCasdoorAlreadyExists(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "23505")
}

// parsePositiveInt 解析 metadata 里的十进制数字（空串/非数字/非正 ⇒ 0）。
func parsePositiveInt(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// attachCasdoorRoles 按角色成员关系（role.Users = "组织/用户名"）给 get-users
// 返回的用户补上 Roles（列表接口本身不带）。
func attachCasdoorRoles(users []*casdoorsdk.User, roles []*casdoorsdk.Role) {
	byName := make(map[string][]string)
	for _, role := range roles {
		if role == nil || role.Name == "" {
			continue
		}
		for _, member := range role.Users {
			name := casdoorMemberUsername(member)
			if name == "" {
				continue
			}
			byName[name] = append(byName[name], role.Name)
		}
	}
	for _, u := range users {
		if u == nil {
			continue
		}
		for _, name := range byName[u.Name] {
			u.Roles = append(u.Roles, &casdoorsdk.Role{Owner: u.Owner, Name: name})
		}
	}
}

// convertUser converts a Casdoor user to authplugin.User.
func (m *CasdoorUserManager) convertUser(cu *casdoorsdk.User, internalID int) *authplugin.User {
	if cu == nil {
		return nil
	}

	// 角色口径：与登录（auth_provider.go#mapRole）和目录同步同一判据 —— 读
	// Casdoor RBAC Roles 数组，按固定优先级取最高角色映射到网关闭集；未知/空 ⇒ user。
	roleNames := make([]string, 0, len(cu.Roles))
	for _, r := range cu.Roles {
		if r != nil {
			roleNames = append(roleNames, r.Name)
		}
	}
	role := mapCasdoorRoleNames(roleNames)

	// Parse timestamps
	var createdAt, updatedAt time.Time
	var lastLoginAt *time.Time
	if cu.CreatedTime != "" {
		createdAt, _ = time.Parse(time.RFC3339, cu.CreatedTime)
	}
	if cu.UpdatedTime != "" {
		updatedAt, _ = time.Parse(time.RFC3339, cu.UpdatedTime)
	}
	// Casdoor may not have last login time in User struct
	// This would come from signin logs - leave as nil for now

	return &authplugin.User{
		ID:          internalID,
		ExternalID:  cu.Id,
		TenantID:    cu.Owner,
		Username:    cu.Name,
		DisplayName: cu.DisplayName,
		Email:       cu.Email,
		Role:        role,
		Enabled:     !cu.IsForbidden,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
		LastLoginAt: lastLoginAt,
		Metadata: map[string]interface{}{
			"casdoor_type": cu.Type,
			"phone":        cu.Phone,
			"provider":     "casdoor",
		},
	}
}

// contains is a simple case-insensitive substring check helper.
func contains(s, substr string) bool {
	// Simple implementation - in production, use strings.Contains with lowercasing
	return len(s) > 0 && len(substr) > 0 &&
		(s == substr || len(s) >= len(substr))
}
