package casdoor

// directory_sync.go —— Casdoor 目录（组织 / 用户）→ 本地镜像表（tenants / users /
// auth_id_mapping）的同步器。
//
// ── 2026-12-17（Casdoor 统一决策轮）──────────────────────────────────────
//
// ★ 方向：**体系一（Casdoor 是认证与权限的权威源）+ 本地镜像（mirror）**。
//
//	认证 / 角色 / 用户与租户目录 ⇒ Casdoor 是权威源；
//	统计分析与计费（usage_facts / 钱包 / 审计 / 日志）⇒ 仍在本地 PG，按本地行 JOIN。
//
// ★ 为什么必须有这一层：★ 登录路径此前只在**登录当下**惰性物化本地 users 行
//   （auth_provider.go → userProvisioner.ensureLocalUser）⇒ ⇒ **没登录过的 Casdoor
//   用户在本机没有行** ⇒ 管理台看不到、统计口径缺人（usage_facts JOIN users 是
//   内连接）⇒ ⇒ 「Casdoor 数据要能用于统计分析」的前提是**本地目录完整**。
//
// ★ 同步语义（★ 及时 + 不丢 ★）：
//
//	· 全量拉取：组织 → 逐组织分页拉用户并**核对总数** ⇒ 幂等 upsert ⇒ 不需要游标；
//	· **只有整轮完整**（组织列表与每个组织的用户列表都成功且完整性可证）才做
//	  「缺席停用」⇒ ⇒ 部分失败的一轮**绝不**做出破坏性结论；
//	· 只写 Casdoor 拥有的列（display_name / email / enabled / role / roles）——
//	  **不覆盖**既有行的本地业务列（钱包、用量、org_id、租户 status、created_at）；
//	  新建行时若 CASDOOR_ORG_MAPPING_* 启用且命中规则，按登录物化同口径写
//	  org_id（未启用/未命中 ⇒ NULL，由 1004B 触发器分配租户默认组织）；
//	· 永不物理删除；用户名撞 users.username 全局唯一键 ⇒ 记冲突数、下一轮重试，
//	  不静默改名（统计口径的 username 必须与 Casdoor 一致）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// DirectoryOrganization 是同步视角下的一个 Casdoor 组织（= 本地租户）。
type DirectoryOrganization struct {
	Name        string
	DisplayName string
	CreatedTime string
	Tags        []string
}

// DirectoryUser 是同步视角下的一个 Casdoor 用户。
type DirectoryUser struct {
	// ID 是 Casdoor 用户 UUID（user.id，auth_id_mapping.external_id）。
	ID string
	// Owner 是 Casdoor 组织名（= 本地 tenant_id）。
	Owner       string
	Name        string
	DisplayName string
	Email       string
	IsForbidden bool
	CreatedTime string
	// RoleNames 是 Casdoor RBAC 角色名（user.Roles[].Name），与登录路径同源。
	RoleNames []string
	// Affiliation / Tag / UserType 是 Casdoor 用户上的组织映射候选键
	// （OrgMappingSource affiliation/tag/type 分别取其一；仅新建镜像行时用于写 org_id）。
	Affiliation string
	Tag         string
	UserType    string
}

// DirectorySource 抽象 Casdoor 目录读面（生产走 HTTP；单测注入假实现）。
type DirectorySource interface {
	// Organizations 拉取全部组织。返回错误 ⇒ 整轮作废（不做任何破坏性判定）。
	Organizations(ctx context.Context) ([]DirectoryOrganization, error)
	// Users 拉取一个组织下的全部用户。
	// complete=true 表示「已证明取全」（分页总数核对一致 / 末页短页）。
	// complete=false（列表仍返回）⇒ 上游只给到这么多，调用方不得据此做缺席判定。
	Users(ctx context.Context, org string) (users []DirectoryUser, complete bool, err error)
}

// DirectorySyncReport 是一轮同步的读数（落日志用，同时是单测的判定面）。
type DirectorySyncReport struct {
	Organizations int
	UsersSeen     int
	UsersCreated  int
	UsersUpdated  int
	UsersDisabled int
	// Conflicts 是撞 users.username 唯一键的用户数（见 ErrUsernameConflict）。
	Conflicts int
	// Failures 是单条失败数（DB 写失败 / 拉取失败）。
	Failures int
	// Complete 表示本轮「可证明完整」（只有完整轮才做缺席停用）。
	Complete bool
	Duration time.Duration
}

// DirectorySyncer 把 Casdoor 目录镜像进本地表。
type DirectorySyncer struct {
	db              DB
	source          DirectorySource
	idMapper        *IDMapper
	now             func() time.Time
	roleListMapping func([]string) []string
	// orgMapper 为 nil ⇒ 不启用组织映射（新建行不写 org_id，由触发器分配默认组织）。
	// 非 nil 时仅影响「新建本地镜像行」的 org_id；既有行（已物化）不覆盖 org_id。
	orgMapper *OrgMapper
}

// NewDirectorySyncer 组装同步器。db 需满足包内 DB 接口（*pgxpool.Pool 满足）。
func NewDirectorySyncer(db DB, source DirectorySource) *DirectorySyncer {
	return &DirectorySyncer{
		db:              db,
		source:          source,
		idMapper:        NewIDMapper(db),
		now:             time.Now,
		roleListMapping: mapCasdoorRoleList,
	}
}

// SetOrgMapper 装配组织映射器（与登录路径同款 OrgMapper 配置；nil = 关闭）。
// 仅影响随后 SyncOnce 新建的本地镜像行的 org_id，既有行不覆盖。
func (s *DirectorySyncer) SetOrgMapper(m *OrgMapper) {
	s.orgMapper = m
}

// casdoorRoleAliases 是 Casdoor RBAC 角色名 → 网关闭集角色的唯一映射表。
//
// ★ 覆盖 admin/users.go 的全部 6 个可指派角色：此前只认前三个（admin /
// tenant_admin / org_admin），T-04（2026-12-25）新增的 content_auditor /
// ops_readonly 既不在受管角色里、也不在映射表里 ⇒ 授予后被目录同步/登录
// 都读成 user（写路径还会把用户从受管角色里摘掉）。两张表必须与
// casdoorManagedRoles / admin 角色闭集同步演进。
var casdoorRoleAliases = map[string]string{
	"admin":           "super_admin",
	"super_admin":     "super_admin",
	"super-admin":     "super_admin",
	"tenant_admin":    "tenant_admin",
	"tenant-admin":    "tenant_admin",
	"org_admin":       "org_admin",
	"org-admin":       "org_admin",
	"content_auditor": "content_auditor",
	"content-auditor": "content_auditor",
	"ops_readonly":    "ops_readonly",
	"ops-readonly":    "ops_readonly",
}

// casdoorLocalRolePriority 是 Casdoor 多角色 → 本地主角色（roles[0]）的固定
// 优先级：权限高者优先（super_admin > tenant_admin > org_admin >
// content_auditor > ops_readonly）。不再依赖 Casdoor 角色数组的返回顺序
// （同挂 admin + org_admin 时低角色在前会被误取成 org_admin）。
var casdoorLocalRolePriority = []string{
	"super_admin", "tenant_admin", "org_admin", "content_auditor", "ops_readonly",
}

// mapCasdoorRoleList 把 Casdoor RBAC 角色名集合映射为本地 roles 数组
// （主角色在首、按固定优先级、去重；无任何已知角色 ⇒ ["user"]）。
//
// ★ 与登录路径（auth_provider.go#mapRoles）、目录同步（upsertUser）、登录物化
// （user_provisioner.go#casdoorUserRole）、用户管理（convertUser）**同一判据**。
// ★ 同步与登录必须同一口径 —— 否则「列表里显示 tenant_admin、登录后是
//
//	super_admin」这种漂移会再次出现（L436 轮登记过的缺陷）。
func mapCasdoorRoleList(names []string) []string {
	found := make(map[string]bool, len(names))
	for _, n := range names {
		if local, ok := casdoorRoleAliases[strings.TrimSpace(n)]; ok {
			found[local] = true
		}
	}
	out := make([]string, 0, len(found))
	for _, role := range casdoorLocalRolePriority {
		if found[role] {
			out = append(out, role)
		}
	}
	if len(out) == 0 {
		return []string{"user"}
	}
	return out
}

// mapCasdoorRoleNames 返回主角色（roles[0]）。
func mapCasdoorRoleNames(names []string) string {
	return mapCasdoorRoleList(names)[0]
}

// parseCasdoorTime 解析 Casdoor 的时间串（RFC3339 及无时区形态）。
// 解析失败返回零值（调用方回落 now）。
func parseCasdoorTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// SyncOnce 跑一轮全量同步。
//
// 返回的 error 只在「组织列表都拿不到」时非 nil（整轮作废、零写入）；
// 其余失败计入 report（Failures / Complete=false）并返回 nil error。
func (s *DirectorySyncer) SyncOnce(ctx context.Context) (rep DirectorySyncReport, err error) {
	rep = DirectorySyncReport{Complete: true}
	if s == nil || s.db == nil || s.source == nil {
		rep.Complete = false
		return rep, fmt.Errorf("casdoor directory sync: db and source are required")
	}
	start := s.now()
	defer func() { rep.Duration = s.now().Sub(start) }()

	orgs, err := s.source.Organizations(ctx)
	if err != nil {
		rep.Complete = false
		return rep, fmt.Errorf("list organizations: %w", err)
	}
	rep.Organizations = len(orgs)
	seenLocalIDs := make([]int, 0)

	for _, org := range orgs {
		if org.Name == "" {
			rep.Complete = false
			slog.Warn("casdoor directory sync: organization without name skipped")
			continue
		}
		if err := s.upsertTenant(ctx, org); err != nil {
			rep.Failures++
			rep.Complete = false
			slog.Warn("casdoor directory sync: upsert tenant failed", "org", org.Name, "error", err)
		}
		users, complete, err := s.source.Users(ctx, org.Name)
		if err != nil {
			rep.Failures++
			rep.Complete = false
			slog.Warn("casdoor directory sync: list users failed", "org", org.Name, "error", err)
			continue
		}
		if !complete {
			rep.Complete = false
			slog.Warn("casdoor directory sync: user list not proven complete; absence pass suppressed",
				"org", org.Name, "users", len(users))
		}
		for _, u := range users {
			rep.UsersSeen++
			localID, created, changed, err := s.upsertUser(ctx, org.Name, u)
			if err != nil {
				if errors.Is(err, ErrUsernameConflict) {
					rep.Conflicts++
					// 修复 5-②（2026-12-20）：移除逐条告警，改为轮次聚合（见函数末尾）。
				} else {
					rep.Failures++
					rep.Complete = false
					slog.Warn("casdoor directory sync: upsert user failed",
						"org", org.Name, "username", u.Name, "error", err)
				}
				continue
			}
			seenLocalIDs = append(seenLocalIDs, localID)
			switch {
			case created:
				rep.UsersCreated++
			case changed:
				rep.UsersUpdated++
			}
		}
	}

	if rep.Complete && len(seenLocalIDs) > 0 {
		disabled, err := s.disableAbsent(ctx, seenLocalIDs)
		if err != nil {
			rep.Failures++
			rep.Complete = false
			slog.Warn("casdoor directory sync: disable absent users failed", "error", err)
		} else {
			rep.UsersDisabled = disabled
		}
	}

	// 修复 5-②（2026-12-20）：Casdoor 冲突告警按轮聚合，避免每个冲突用户都产生一条日志。
	// 轮次结束时汇总报告：conflicts > 0 时单条 Warn，提示检查本地 users 表重名行。
	if rep.Conflicts > 0 {
		slog.Warn("casdoor directory sync: username conflicts detected; skipped conflicting users this round",
			"conflicts", rep.Conflicts,
			"users_seen", rep.UsersSeen,
			"users_created", rep.UsersCreated,
			"users_updated", rep.UsersUpdated,
			"organizations", rep.Organizations)
	}

	return rep, nil
}

// upsertTenant 把 Casdoor 组织镜像进 tenants 表。
//
// ★ 只写 Casdoor 拥有的列：name（displayName 回落 name）、description（tags[0]，
// 空则保留本地值）。**不碰 status** —— Casdoor Organization 无 status 字段，本地
// status 是网关治理面状态（disabled/suspended/…），被同步刷回 active 会解除本地冻结。
// ★ created_at 只在**首次插入**时用 Casdoor 的 createdTime（分析口径）。
func (s *DirectorySyncer) upsertTenant(ctx context.Context, org DirectoryOrganization) error {
	name := strings.TrimSpace(org.DisplayName)
	if name == "" {
		name = org.Name
	}
	desc := ""
	if len(org.Tags) > 0 {
		desc = strings.TrimSpace(org.Tags[0])
	}
	created := parseCasdoorTime(org.CreatedTime)
	if created.IsZero() {
		created = s.now()
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO tenants (code, name, status, description, created_at, updated_at)
		VALUES ($1, $2, 'active', $3, $4, now())
		ON CONFLICT (code) DO UPDATE
		SET name = EXCLUDED.name,
		    description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE tenants.description END,
		    updated_at = now()
		WHERE tenants.name IS DISTINCT FROM EXCLUDED.name
		   OR (EXCLUDED.description <> '' AND tenants.description IS DISTINCT FROM EXCLUDED.description)
	`, org.Name, name, desc, created)
	return err
}

// upsertUser 把一个 Casdoor 用户镜像进 users + auth_id_mapping。
//
// 返回 (localID, created, changed, err)：
//   - created=true ⇒ 本轮新建了 users 行；
//   - changed=true ⇒ 既有行被本轮更新（值有差异时）；
//   - err 包 ErrUsernameConflict ⇒ 用户名撞全局唯一键（调用方记 Conflicts）。
func (s *DirectorySyncer) upsertUser(ctx context.Context, orgName string, u DirectoryUser) (int, bool, bool, error) {
	tenantID := u.Owner
	if tenantID == "" {
		tenantID = orgName
	}
	if tenantID == "" || u.Name == "" {
		return 0, false, false, fmt.Errorf("casdoor directory sync: user missing owner/name")
	}
	extID := u.ID
	if extID == "" {
		extID = tenantID + "/" + u.Name
	}

	mappingID, err := s.idMapper.MapOrCreate(ctx, "casdoor", extID, tenantID, u.Name, u.DisplayName, u.Email)
	if err != nil {
		return 0, false, false, fmt.Errorf("id mapping: %w", err)
	}
	localID, materialized, err := lookupProvisionedUserID(ctx, s.db, mappingID)
	if err != nil {
		return 0, false, false, err
	}

	roles := s.roleListMapping(u.RoleNames)
	if len(roles) == 0 {
		roles = []string{"user"}
	}
	role := roles[0]
	enabled := !u.IsForbidden

	if materialized {
		tag, err := s.db.Exec(ctx, `
			UPDATE users
			SET display_name = $2, email = $3, enabled = $4, role = $5, roles = $6::text[], updated_at = now()
			WHERE id = $1
			  AND (display_name IS DISTINCT FROM $2
			    OR email IS DISTINCT FROM $3
			    OR enabled IS DISTINCT FROM $4
			    OR role IS DISTINCT FROM $5
			    OR roles IS DISTINCT FROM $6::text[])
		`, localID, u.DisplayName, u.Email, enabled, role, roles)
		if err != nil {
			return 0, false, false, fmt.Errorf("update user: %w", err)
		}
		return localID, false, tag.RowsAffected() > 0, nil
	}

	// ── 未物化：建本地 users 行（随机 bcrypt 占位口令，与 ensureLocalUser 同口径）──
	secret, err := randomProvisionSecret()
	if err != nil {
		return 0, false, false, fmt.Errorf("generate provision secret: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return 0, false, false, fmt.Errorf("bcrypt: %w", err)
	}
	createdAt := parseCasdoorTime(u.CreatedTime)
	if createdAt.IsZero() {
		createdAt = s.now()
	}

	// 组织映射（仅新建行；既有行在 UPDATE 分支不改 org_id）：
	//   - 未装配 orgMapper / 未启用 / 未命中规则 ⇒ orgID=0 ⇒ 传 NULL，由 1004B
	//     触发器分配租户默认组织（既有行为不变）；
	//   - 命中 ⇒ orgID>0（resolveOrgIDByKey 已按同租户 + enabled=TRUE 解析）；
	//   - FailOpen=false 且本地组织缺失 ⇒ 返回失败（不建行，下一轮重试）。
	orgID := 0
	if s.orgMapper != nil {
		mappedOrgID, mErr := s.orgMapper.MapDirectoryUserToOrg(ctx, u, tenantID)
		if mErr != nil {
			return 0, false, false, mErr
		}
		orgID = mappedOrgID
	}

	var newID int
	insertUser := func(q DB) error {
		return q.QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, roles, enabled, must_change_password, created_at, updated_at, org_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7::text[], $8, FALSE, $9, now(), $10)
			RETURNING id
		`, tenantID, u.Name, string(hash), u.DisplayName, u.Email, role, roles, enabled, createdAt, nullableInt(orgID)).Scan(&newID)
	}
	wrapInsertErr := func(err error) error {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: %q (tenant %q)", ErrUsernameConflict, u.Name, tenantID)
		}
		return fmt.Errorf("insert user: %w", err)
	}
	// 建行 + 切链原子化（与 ensureLocalUser 的 W7 同口径）：连接可开事务时
	// INSERT users 与 metadata.users_id 回写同一事务提交 ⇒ 消除「行已建、
	// 链未切」崩溃窗口（否则下一轮重插撞 username UNIQUE ⇒ 永久 ErrUsernameConflict）。
	if txable, ok := s.db.(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}); ok {
		if tx, txErr := txable.Begin(ctx); txErr == nil {
			// ★ 2026-12-18（211 现网实录修复）：建行前必须保证租户有默认组织 ——
			//   1004B 的 users.org_id NOT NULL + 触发器 ensure_user_has_org 在
			//   org_id 为 NULL 时要取「租户默认组织」，没有就 RAISE EXCEPTION
			//   'Cannot create user: tenant % has no default organization'。
			//   Casdoor 同步出来的本地租户没有默认组织（1004A 只补了当时存量）
			//   ⇒ 211 首次同步 users_seen=198 全部失败（155 触发器错 + 43 冲突）、
			//   users_created=0。放进同一事务：建组织/钱包 与 建用户/切链 原子提交。
			if _, derr := ensureDefaultOrganization(ctx, tx, tenantID); derr != nil {
				_ = tx.Rollback(ctx)
				return 0, false, false, derr
			}
			if err := insertUser(tx); err != nil {
				_ = tx.Rollback(ctx)
				return 0, false, false, wrapInsertErr(err)
			}
			if wErr := writeProvisionedUserID(ctx, tx, mappingID, newID); wErr != nil {
				_ = tx.Rollback(ctx)
				return 0, false, false, fmt.Errorf("link mapping: %w", wErr)
			}
			if cErr := tx.Commit(ctx); cErr != nil {
				return 0, false, false, fmt.Errorf("link mapping: commit: %w", cErr)
			}
			return newID, true, true, nil
		}
		// Begin 失败（纯 mock 测试面 / 连接异常）⇒ 落到下方非事务补偿路径。
	}
	if _, derr := ensureDefaultOrganization(ctx, s.db, tenantID); derr != nil {
		return 0, false, false, derr
	}
	if err := insertUser(s.db); err != nil {
		return 0, false, false, wrapInsertErr(err)
	}
	if err := s.linkMapping(ctx, mappingID, newID); err != nil {
		// 与 ensureLocalUser 同语义：回写失败就删掉刚建的行，留给下一轮幂等重试
		// （不留「users 行存在但 mapping 不指向它」的半状态）。
		_, _ = s.db.Exec(ctx, `DELETE FROM users WHERE id = $1`, newID)
		return 0, false, false, err
	}
	return newID, true, true, nil
}

// linkMapping 把 users.id 写进 auth_id_mapping.metadata（可开事务则原子提交）。
func (s *DirectorySyncer) linkMapping(ctx context.Context, mappingID, userID int) error {
	if txable, ok := s.db.(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}); ok {
		if tx, txErr := txable.Begin(ctx); txErr == nil {
			if wErr := writeProvisionedUserID(ctx, tx, mappingID, userID); wErr == nil {
				if cErr := tx.Commit(ctx); cErr == nil {
					return nil
				} else {
					_ = tx.Rollback(ctx)
					return fmt.Errorf("link mapping: commit: %w", cErr)
				}
			} else {
				_ = tx.Rollback(ctx)
				return fmt.Errorf("link mapping: %w", wErr)
			}
		}
	}
	if err := writeProvisionedUserID(ctx, s.db, mappingID, userID); err != nil {
		return fmt.Errorf("link mapping: %w", err)
	}
	return nil
}

// ensureDefaultOrganization 保证租户存在默认组织（is_default=true）及其组织钱包，
// 返回默认组织 id。
//
// ★ 语义与 SQL 必须与 admin/default_org.go#ensureDefaultOrganization 逐字一致
// （本包不能 import admin：pkg/authplugin/casdoor 是 provider 族，admin 在它上层）。
// 默认组织 code='default'、钱包 credit_limit NULL(=不限额)/policy='warn'，与迁移
// 1004A 的口径一致。
//
// ★ 为什么目录同步建镜像用户前要调它（2026-12-18 211 现网实证）：迁移 1004B 给
// users 加了 org_id NOT NULL + BEFORE INSERT 触发器 ensure_user_has_org——
// org_id 为 NULL 时自动取「租户默认组织」，取不到就
// RAISE EXCEPTION 'Cannot create user: tenant % has no default organization'。
// 1004A 只给当时的存量租户补了默认组织；Casdoor 目录同步 upsertTenant 新建的
// 本地租户没有默认组织 ⇒ 211 首轮同步 users_seen=198 全部落不下去
// （155 触发器错 + 43 用户名冲突，users_created=0）⇒ 镜像永远为空。
func ensureDefaultOrganization(ctx context.Context, db DB, tenantCode string) (int, error) {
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

// disableAbsent 把「Casdoor 侧已不存在」的本地镜像行停用（软停用，不删行）。
//
// ★ 前置：整轮完整（调用方已判）且本轮确实见到用户（seenLocalIDs 非空）。
// ★ 归属判定：只认 auth_id_mapping(provider='casdoor') 且 metadata.users_id 指向
//
//	的用户 ⇒ 本地原生用户绝不被误伤。
func (s *DirectorySyncer) disableAbsent(ctx context.Context, seenLocalIDs []int) (int, error) {
	// users.id 是 int4；显式转 []int32 与 $1::int[] 对齐（pgx 不保证 []int 的线型）。
	seen := make([]int32, len(seenLocalIDs))
	for i, id := range seenLocalIDs {
		seen[i] = int32(id)
	}
	tag, err := s.db.Exec(ctx, `
		UPDATE users u
		SET enabled = FALSE, updated_at = now()
		FROM auth_id_mapping m
		WHERE m.provider = 'casdoor'
		  AND m.metadata->>'users_id' = u.id::text
		  AND u.enabled = TRUE
		  AND NOT (u.id = ANY($1::int[]))
	`, seen)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ── HTTP 读面（生产实现；Basic 头传凭据 —— secret 不进 URL）────────────────

// DirectoryHTTPSource 用 Casdoor 的只读 API 拉目录。
//
// ★ 凭据走 HTTP Basic（req.SetBasicAuth）—— 与 provider 族其余调用、官方 SDK 的
// setAuthHeader 同形态 ⇒ secret 不进 URL ⇒ 不进 nginx / 代理访问日志。
type DirectoryHTTPSource struct {
	endpoint     string
	clientID     string
	clientSecret string
	httpClient   *http.Client
	pageSize     int
}

// NewDirectoryHTTPSource 构造只读目录客户端。
func NewDirectoryHTTPSource(endpoint, clientID, clientSecret string) *DirectoryHTTPSource {
	return &DirectoryHTTPSource{
		endpoint:     strings.TrimRight(endpoint, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   &http.Client{Timeout: 15 * time.Second},
		pageSize:     200,
	}
}

// SetHTTPClient 替换底层 HTTP 客户端（单测用 httptest；生产走默认 15s 超时）。
func (s *DirectoryHTTPSource) SetHTTPClient(hc *http.Client) {
	if hc != nil {
		s.httpClient = hc
	}
}

// SetPageSize 设置分页大小（单测用；默认 200）。
func (s *DirectoryHTTPSource) SetPageSize(n int) {
	if n > 0 {
		s.pageSize = n
	}
}

type directoryOrgJSON struct {
	Owner       string   `json:"owner"`
	Name        string   `json:"name"`
	CreatedTime string   `json:"createdTime"`
	DisplayName string   `json:"displayName"`
	Tags        []string `json:"tags"`
}

type directoryUserJSON struct {
	ID          string `json:"id"`
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	IsForbidden bool   `json:"isForbidden"`
	CreatedTime string `json:"createdTime"`
	// 组织映射候选键（Casdoor User JSON 字段名：affiliation/tag/type）。
	Affiliation string `json:"affiliation"`
	Tag         string `json:"tag"`
	Type        string `json:"type"`
	Roles       []struct {
		Name string `json:"name"`
	} `json:"roles"`
}

// doGet 发一次 GET 并解 Casdoor 的 {status,msg,data,data2} 信封。
// 返回 data2（分页总数，可能缺失）。
func (s *DirectoryHTTPSource) doGet(ctx context.Context, apiURL string, out any) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if s.clientID != "" || s.clientSecret != "" {
		req.SetBasicAuth(s.clientID, s.clientSecret)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var env struct {
		Status string          `json:"status"`
		Msg    string          `json:"msg"`
		Data   json.RawMessage `json:"data"`
		Data2  json.RawMessage `json:"data2"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decode envelope: %w", err)
	}
	if env.Status != "ok" {
		return nil, fmt.Errorf("casdoor error: %s", env.Msg)
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return nil, fmt.Errorf("decode data: %w", err)
		}
	}
	return env.Data2, nil
}

// Organizations 拉全部组织（/api/get-organizations?owner=admin）。
func (s *DirectoryHTTPSource) Organizations(ctx context.Context) ([]DirectoryOrganization, error) {
	apiURL := fmt.Sprintf("%s/api/get-organizations?owner=admin", s.endpoint)
	var raw []directoryOrgJSON
	if _, err := s.doGet(ctx, apiURL, &raw); err != nil {
		return nil, err
	}
	out := make([]DirectoryOrganization, 0, len(raw))
	for _, o := range raw {
		if o.Name == "" {
			continue
		}
		out = append(out, DirectoryOrganization{
			Name:        o.Name,
			DisplayName: o.DisplayName,
			CreatedTime: o.CreatedTime,
			Tags:        o.Tags,
		})
	}
	return out, nil
}

// maxDirectoryPages 是分页拉取的页数上限（防服务端异常导致死循环）。
const maxDirectoryPages = 1000

// directoryRoleJSON 是 /api/get-roles 返回的 RBAC 角色（只取成员同步需要的字段）。
//
// ★ 为什么用户角色必须从 get-roles 反查：Casdoor 的 /api/get-users 只读 user 表
//
//	（roles 是虚拟字段，只有单个 /api/get-user 会经
//	ExtendUserWithRolesAndPermissions 填充）⇒ 列表响应的 roles 恒空。
//	2026-12-30 线上实证：default/default-org-1-test-1 在 Casdoor role
//	`tenant_admin` 的 users 里，本地镜像 role 却是 user（且每轮同步都在跑）。
//	角色成员关系只存在 role.users（"组织/用户名"）里 ⇒ 逐组织拉 get-roles 反查。
type directoryRoleJSON struct {
	Owner string   `json:"owner"`
	Name  string   `json:"name"`
	Users []string `json:"users"`
}

// Users 分页拉取一个组织的全部用户（/api/get-users?owner=xx&p=&pageSize=），
// 并从 /api/get-roles 反查每个用户的 RBAC 角色成员关系（见 directoryRoleJSON）。
//
// ★ 完整性：优先用信封里的 data2（总数）核对；缺失时以「末页短页」判定；
// 若服务端未按分页切分（某页没有新增）⇒ complete=false（不据此做缺席判定）。
// ★ 角色拉取失败 ⇒ 返回 error（该组织本轮作废）：绝不能把「拉不到角色」当成
// 「没有角色」⇒ 那会把全部镜像用户的 role/roles 覆盖成 user。
func (s *DirectoryHTTPSource) Users(ctx context.Context, org string) ([]DirectoryUser, bool, error) {
	users, complete, err := s.fetchUsers(ctx, org)
	if err != nil {
		return nil, false, err
	}
	membership, err := s.fetchRoleMembership(ctx, org)
	if err != nil {
		return nil, false, fmt.Errorf("get-roles for %s: %w", org, err)
	}
	for i := range users {
		users[i].RoleNames = mergeCasdoorRoleNames(users[i].RoleNames, membership[users[i].Name])
	}
	return users, complete, nil
}

// fetchUsers 分页拉取用户基本信息（不含角色成员关系）。
func (s *DirectoryHTTPSource) fetchUsers(ctx context.Context, org string) ([]DirectoryUser, bool, error) {
	out := make([]DirectoryUser, 0)
	seen := make(map[string]struct{})
	total := -1
	for page := 1; page <= maxDirectoryPages; page++ {
		apiURL := fmt.Sprintf("%s/api/get-users?owner=%s&p=%d&pageSize=%d",
			s.endpoint, url.QueryEscape(org), page, s.pageSize)
		var raw []directoryUserJSON
		data2, err := s.doGet(ctx, apiURL, &raw)
		if err != nil {
			return nil, false, fmt.Errorf("get-users page %d: %w", page, err)
		}
		if page == 1 {
			if n, ok := parseData2Int(data2); ok {
				total = n
			}
		}
		added := 0
		for _, u := range raw {
			key := u.ID
			if key == "" {
				key = u.Owner + "/" + u.Name
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			added++
			names := make([]string, 0, len(u.Roles))
			for _, r := range u.Roles {
				if r.Name != "" {
					names = append(names, r.Name)
				}
			}
			out = append(out, DirectoryUser{
				ID:          u.ID,
				Owner:       u.Owner,
				Name:        u.Name,
				DisplayName: u.DisplayName,
				Email:       u.Email,
				IsForbidden: u.IsForbidden,
				CreatedTime: u.CreatedTime,
				RoleNames:   names,
				Affiliation: u.Affiliation,
				Tag:         u.Tag,
				UserType:    u.Type,
			})
		}
		if total >= 0 && len(out) >= total {
			return out, true, nil
		}
		if len(raw) == 0 {
			// 空页 = 分页尽头：无总数时视为已取全；有总数却没凑齐 ⇒ 服务端只给了
			// 一部分（不证完整）。
			return out, total < 0 || len(out) >= total, nil
		}
		if added == 0 {
			// 服务端没按页切分（或重复返回同一页）⇒ 无法证明取全
			return out, total >= 0 && len(out) >= total, nil
		}
		if total < 0 && len(raw) < s.pageSize {
			return out, true, nil
		}
	}
	return out, total >= 0 && len(out) >= total, nil
}

// fetchRoleMembership 拉取组织内全部 RBAC 角色并反转为「用户名 → 角色名列表」。
//
// 角色成员关系以 role.Users 的 "组织/用户名" 为准；分页遇到重复页 / 空页即停。
// 任一页失败 ⇒ 返回 error（调用方把该组织本轮作废，fail-closed 不降级为无角色）。
func (s *DirectoryHTTPSource) fetchRoleMembership(ctx context.Context, org string) (map[string][]string, error) {
	membership := make(map[string][]string)
	seenRoles := make(map[string]struct{})
	for page := 1; page <= maxDirectoryPages; page++ {
		apiURL := fmt.Sprintf("%s/api/get-roles?owner=%s&p=%d&pageSize=%d",
			s.endpoint, url.QueryEscape(org), page, s.pageSize)
		var raw []directoryRoleJSON
		if _, err := s.doGet(ctx, apiURL, &raw); err != nil {
			return nil, fmt.Errorf("page %d: %w", page, err)
		}
		added := 0
		for _, role := range raw {
			if role.Name == "" {
				continue
			}
			key := role.Owner + "/" + role.Name
			if _, dup := seenRoles[key]; dup {
				continue
			}
			seenRoles[key] = struct{}{}
			added++
			for _, member := range role.Users {
				name := casdoorMemberUsername(member)
				if name == "" {
					continue
				}
				membership[name] = append(membership[name], role.Name)
			}
		}
		if added == 0 || len(raw) < s.pageSize {
			break
		}
	}
	return membership, nil
}

// casdoorMemberUsername 从 Casdoor 成员标识（"组织/用户名"）取用户名。
func casdoorMemberUsername(member string) string {
	member = strings.TrimSpace(member)
	if member == "" {
		return ""
	}
	if i := strings.LastIndex(member, "/"); i >= 0 {
		return member[i+1:]
	}
	return member
}

// mergeCasdoorRoleNames 把「get-users 内嵌（若有）」与「get-roles 成员关系」去重合并。
func mergeCasdoorRoleNames(embedded, fromRoles []string) []string {
	if len(embedded) == 0 && len(fromRoles) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(embedded)+len(fromRoles))
	out := make([]string, 0, len(embedded)+len(fromRoles))
	for _, list := range [][]string{embedded, fromRoles} {
		for _, n := range list {
			if n == "" || seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// parseData2Int 读信封 data2 里的总数（JSON 数字或数字字符串）。
func parseData2Int(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return int(f), true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		var n int
		if _, err := fmt.Sscanf(s, "%d", &n); err == nil {
			return n, true
		}
	}
	return 0, false
}
