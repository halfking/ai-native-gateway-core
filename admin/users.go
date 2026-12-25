package admin

import (
	"context"
	crypto_rand "crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
	"golang.org/x/crypto/bcrypt"
)

type userInfo struct {
	ID          int    `json:"id"`
	TenantID    string `json:"tenant_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	// Roles 多角色有效集（三级配额制 P1-b）：nil/空 = 回落 [Role]（存量兼容）。
	Roles              []string   `json:"roles,omitempty"`
	Enabled            bool       `json:"enabled"`
	MustChangePassword bool       `json:"must_change_password"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	CreatedAt          time.Time  `json:"created_at"`

	// 三级配额制（2026-11-27）：组织归属 + 用户/组织钱包（租户 users tab 余额列数据源）。
	Org       *orgRef        `json:"org,omitempty"`
	Wallet    *orgWalletInfo `json:"wallet,omitempty"`
	OrgWallet *orgWalletInfo `json:"org_wallet,omitempty"`
}

// orgRef 用户所属组织的精简引用（/tenants/{code}/users 与 /orgs/{id}/members 共用）。
type orgRef struct {
	ID   int    `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type createUserRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	TenantID    string `json:"tenant_id"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	// Roles 多角色数组（P1-b）：可选；主角色自动前置。
	Roles []string `json:"roles,omitempty"`
	// OrgID 组织归属（2026-12-23）：可选；>0 = 直接分配到该组织（同租户
	// enabled）；缺省 = 由触发器分配到租户默认组织。org_admin 账号必须归属
	// 某组织（缺省落默认组织）。
	OrgID *int `json:"org_id,omitempty"`
}

type updateUserRequest struct {
	DisplayName *string `json:"display_name"`
	Email       *string `json:"email"`
	Role        *string `json:"role"`
	// Roles 多角色数组（三级配额制 P1-b）：nil = 不改；空数组 = 清空（有效集
	// 回落 [Role]）；非空 = 覆盖（必须含 Role 主角色，校验见 updateUser）。
	Roles    *[]string `json:"roles,omitempty"`
	Enabled  *bool     `json:"enabled"`
	Password *string   `json:"password"`
	// OrgID 组织归属（2026-12-02 Casdoor 组织映射轮配套）：nil = 不改；
	// 0 = 清除组织归属（置 NULL）；>0 = 分配到该组织（必须同租户且 enabled）。
	// Casdoor 自动映射禁用/手动模式时，管理员经此字段分配组织。
	OrgID *int `json:"org_id"`
}

// ── 角色口径（2026-11-26 角色治理轮）────────────────────────────────
//
// 平台角色闭集（管理端可指派）：
//
//	RoleSuperAdmin  平台超级管理员 —— **只属于 default 租户**
//	RoleTenantAdmin 租户管理员     —— 只管本租户
//	RoleUser        普通用户       —— 只用密钥调网关，不进管理台
//
// ★ 不变量：**非 default 租户内不得存在 super_admin**。
//
//	理由：super_admin 是**平台级**身份（能看全部租户、能改全局配置），
//	把它挂在某个业务租户下 = 该租户拿到了平台权限 ⇒ 租户边界失效。
//	⇒ 判据只在这里一份（roleAllowedInTenant），创建与变更角色两条写路径同源调用。
//	⇒ 前端下拉只是提示层，真正的闸门在服务端（前端可被绕过）。
//
// ★ 口径来源：live 211 实测（2026-11-26）租户 chenb 下存在 super_admin 账号，
//
//	且 POST /api/users 对任意租户都接受 role=super_admin ⇒ 本轮收口。
const (
	RoleSuperAdmin  = "super_admin"
	RoleTenantAdmin = "tenant_admin"
	RoleOrgAdmin    = "org_admin"
	RoleUser        = "user"

	// T-04（2026-12-25，S-W4 P0）：正文查看分权的两个角色。
	//
	//	RoleOpsReadonly    运维只读：可读指标/健康/配置元数据/脱敏审计元数据；
	//	                   一律禁止写操作与正文接口（admin/content_access.go）。
	//	RoleContentAuditor 内容审计员：Bank Profile 下唯一可查看请求/响应正文的
	//	                   角色；每次查看须带事由头并同步写审计（失败即拒绝）。
	//
	// ★ 两者都是「非管理链角色」：不进入 roleLevel ⇒ 不改变 EffectiveTopRole
	//   对既有角色（super_admin/tenant_admin/org_admin/user）的表达；对它们
	//   的授予/账号操作由 super_admin 专属（见 ValidateRoleGrant /
	//   ValidateActorOverTarget）。
	RoleOpsReadonly    = "ops_readonly"
	RoleContentAuditor = "content_auditor"
)

// DefaultTenantCode 是唯一允许拥有 super_admin 的租户。
const DefaultTenantCode = "default"

// assignableRoles 是管理端可指派的角色闭集（闭集之外的字符串一律拒）。
var assignableRoles = map[string]bool{
	RoleSuperAdmin:     true,
	RoleTenantAdmin:    true,
	RoleOrgAdmin:       true,
	RoleUser:           true,
	RoleOpsReadonly:    true,
	RoleContentAuditor: true,
}

// exemptFromGrantChain 是「不在管理授权层级链上、由 super_admin 专属授予」
// 的两个角色（T-04）。它们不进入 roleLevel，因此不参与 EffectiveTopRole。
func exemptFromGrantChain(role string) bool {
	return role == RoleOpsReadonly || role == RoleContentAuditor
}

// roleAllowedInTenant 判「角色能否落在这个租户」。
// 两条规则：① 角色在闭集内；② super_admin 只能落在 default 租户。
func roleAllowedInTenant(role, tenantID string) bool {
	if !assignableRoles[role] {
		return false
	}
	if role == RoleSuperAdmin && tenantID != DefaultTenantCode {
		return false
	}
	return true
}

// roleOptionsForTenant 返回某租户可用的角色闭集（前端下拉同源口径）。
func roleOptionsForTenant(tenantID string) []string {
	if tenantID == DefaultTenantCode {
		return []string{RoleSuperAdmin, RoleTenantAdmin, RoleOrgAdmin, RoleContentAuditor, RoleOpsReadonly, RoleUser}
	}
	return []string{RoleTenantAdmin, RoleOrgAdmin, RoleContentAuditor, RoleOpsReadonly, RoleUser}
}

// roleLevel 是授予层级链的秩（2026-12-02 用户综合信息轮，owner 诉求②：
// 「只能给用户授予它之下的角色，如 系统管理员→租户管理→组织主管→用户」）。
// 数值越大权限越大；同秩不可授（改同角色=无操作，不会走到校验）。
// admin_key 是机器凭据档，不在人账号授予链里（assignableRoles 已排除）。
// T-04 的 ops_readonly / content_auditor 同样不在此链上（exemptFromGrantChain）。
var roleLevel = map[string]int{
	RoleUser:        1,
	RoleOrgAdmin:    2,
	RoleTenantAdmin: 3,
	RoleSuperAdmin:  4,
}

// ValidateRoleGrant 判「actor 能否把 targetRole 授给某个账号」。
// 层级不变量：只能授予**严格低于自己**的角色 —— tenant_admin 不能造另一个
// tenant_admin（同级横向扩权），更不能造 super_admin；super_admin 可以授
// tenant_admin / user。目标账号的原角色不影响该校验（降级自己以上的人
// 也按同一链判：降 tenant_admin→user 需要操作者已是 tenant_admin 以上，
// 但把同级 tenant_admin 降级也属于「操作同级账号」⇒ 同样拒绝）。
//
// T-04 例外：ops_readonly / content_auditor 不在层级链上，**仅 super_admin
// 可授**（content_auditor 持有正文查看权、ops_readonly 持平台级只读可见性
// ⇒ 不让 tenant_admin/org_admin 授出）。
//
// ★ 与 roleAllowedInTenant（租户不变量）是两条独立的闸：先层级、后租户。
// ★ 前端下拉是同口径的提示层（UsersView grantableRolesForActor）；
//
//	真闸在这里（前端可被绕过）。
func ValidateRoleGrant(actorRole, targetRole string) error {
	if exemptFromGrantChain(targetRole) {
		if actorRole == RoleSuperAdmin {
			return nil
		}
		return fmt.Errorf("role %s can only be granted by super_admin (actor=%s)", targetRole, actorRole)
	}
	actorLvl, ok := roleLevel[actorRole]
	if !ok {
		return fmt.Errorf("actor role is not on the grant chain")
	}
	targetLvl, ok := roleLevel[targetRole]
	if !ok {
		return fmt.Errorf("role must be one of: super_admin, tenant_admin, org_admin, content_auditor, ops_readonly, user")
	}
	if targetLvl >= actorLvl {
		return fmt.Errorf("cannot grant a role at or above your own level (actor=%s target=%s)", actorRole, targetRole)
	}
	return nil
}

// grantableRolesForActor 返回 actor 可授予的角色集合（前端下拉同源口径，
// 与 ValidateRoleGrant 一条判据两个出口）。admin_key 不在人账号授予链里。
func grantableRolesForActor(actorRole string) []string {
	switch actorRole {
	case RoleSuperAdmin:
		return []string{RoleTenantAdmin, RoleOrgAdmin, RoleContentAuditor, RoleOpsReadonly, RoleUser}
	case RoleTenantAdmin:
		return []string{RoleOrgAdmin, RoleUser}
	case RoleOrgAdmin:
		return []string{RoleUser}
	default:
		return []string{}
	}
}

// ValidateAssignableRole 校验「角色能否落在这个租户」，越界时返回可回给调用方的文案。
//
// ★ 这一份是**唯一口径**：admin 内部两条写路径（createUser / updateUser）与
//
//	pkg/authplugin/native 共用它 ⇒ 不会因为多一条入口就漏掉规则。
//
// normalizeUserRoles（P1-b，2026-11-27）：主角色前置 + 去重保序。
//
// 主角色（users.role）必须出现在数组首位——SignTokenWithRoles 的 Roles[0]=主角色
// 契约由此保证；重复项去重（保留首个出现位置）。
func normalizeUserRoles(primary string, roles []string) []string {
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
		out = append(out, r)
		seen[r] = true
	}
	return out
}

func ValidateAssignableRole(role, tenantID string) error {
	if !assignableRoles[role] {
		return fmt.Errorf("role must be one of: super_admin, tenant_admin, org_admin, content_auditor, ops_readonly, user")
	}
	if role == RoleSuperAdmin && tenantID != DefaultTenantCode {
		return fmt.Errorf("super_admin role is only allowed in the default tenant")
	}
	return nil
}

// userDB 返回用户管理写路径的查询面（窄注入面；nil ⇒ 生产 h.db）。
func (h *Handler) userDB() usersDB {
	if h.usersDB != nil {
		return h.usersDB
	}
	return h.db
}

// writeAuditLog inserts a row into routing_audit_log using r's AuthContext (best-effort, async).
func (h *Handler) writeAuditLog(r *http.Request, action, targetType string, targetID int, details any) {
	auth := GetAuthContext(r)
	actor := "unknown"
	if auth != nil && auth.Username != "" {
		actor = auth.Username
	}
	h.auditLog(actor, action, targetType, targetID, details)
}

// auditLog inserts a row into routing_audit_log synchronously (3s timeout).
// details is json-encoded so it can be a string, struct, map, or nil.
// Errors are logged but do not block the caller.
//
// 2026-07-16 hardening (incident: 4× "audit_log insert failed" with
// SQLSTATE 22P02 in gateway.stderr):
//
//   - JSONB column after_json is fed a marshaled []byte. json.Marshal
//     will fail for Go values containing NaN/±Inf floats, and PG JSONB
//     rejects null bytes (\x00) with SQLSTATE 22021.
//
//   - Best-effort: scrub the payload so it always parses as valid
//     JSONB. Strings are scrubbed of invalid UTF-8 / null bytes, map
//     values are recursively sanitized for NaN/Inf. If scrubbing
//     still fails, we fall back to a plain text payload so the audit
//     row is preserved (the alternative — silently dropping the
//     login event — is worse than storing raw text in after_json).
func (h *Handler) auditLog(actor, action, targetType string, targetID int, details any) {
	if h.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var payload []byte
	if details == nil {
		payload = []byte("null")
	} else {
		var err error
		payload, err = json.Marshal(details)
		if err != nil {
			slog.Warn("audit_log: failed to marshal details", "error", err)
			payload = []byte("null")
		}
	}
	payload = sanitizeJSONBPayload(payload)
	// 2026-07-16: Force text protocol to avoid pgx binary encoding issues (same fix as apihub/telemetry)
	_, err := h.policyDB().Exec(ctx, `INSERT INTO routing_audit_log (actor, action, target_type, target_id, after_json) VALUES ($1, $2, $3, $4, $5::text::jsonb)`, actor, action, targetType, targetID, string(payload))
	if err != nil {
		// Last-resort: PG still rejected (could be a transient type
		// issue we cannot sanitize). Try inserting the raw text form
		// so we never silently drop a login event. Cast through
		// ::text to bypass JSONB validation.
		if isJSONBValidationError(err) {
			fallback := auditJSONBValidationFallback(payload)
			if _, fbErr := h.policyDB().Exec(ctx,
				`INSERT INTO routing_audit_log (actor, action, target_type, target_id, after_json) VALUES ($1, $2, $3, $4, $5::text::jsonb)`,

				actor, action, targetType, targetID, string(fallback)); fbErr != nil {
				slog.Warn("audit_log insert failed (fallback also failed)",
					"action", action, "actor", actor, "error", err, "fallback_error", fbErr)
				return
			}
			slog.Warn("audit_log insert fell back to escaped payload",
				"action", action, "actor", actor, "error", err)
			return
		}
		slog.Warn("audit_log insert failed", "action", action, "actor", actor, "error", err)
	}
}

// sanitizeJSONBPayload ensures payload parses as valid JSON and that
// every string leaf contains valid UTF-8 with no null bytes. PG
// rejects "\x00" with SQLSTATE 22021 and any invalid JSON with
// SQLSTATE 22P02.
func sanitizeJSONBPayload(payload []byte) []byte {
	if len(payload) == 0 {
		return []byte("null")
	}
	// json.Valid only checks JSON syntax; it accepts invalid UTF-8
	// bytes because the JSON spec permits arbitrary bytes inside
	// string literals (escaped or not). PostgreSQL JSONB is stricter
	// and rejects invalid UTF-8 with SQLSTATE 22021. So we must also
	// verify utf8.Valid here before declaring a payload safe.
	if json.Valid(payload) && !strings.ContainsRune(string(payload), 0) && utf8.Valid(payload) {
		return payload
	}
	// Try to scrub and re-validate.
	scrubbed := scrubUTF8Bytes(payload)
	if !json.Valid(scrubbed) || !utf8.Valid(scrubbed) {
		return []byte("null")
	}
	return scrubbed
}

// scrubUTF8Bytes replaces invalid UTF-8 sequences with U+FFFD and
// drops NUL bytes. Operates on a []byte to preserve the original
// string boundaries around JSON tokens.
func scrubUTF8Bytes(b []byte) []byte {
	if utf8.Valid(b) && !containsNUL(b) {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			out = append(out, 0xEF, 0xBF, 0xBD) // U+FFFD UTF-8
		case r == 0:
			// strip NUL
		default:
			out = append(out, b[i:i+size]...)
		}
		i += size
	}
	return out
}

func containsNUL(b []byte) bool {
	for _, c := range b {
		if c == 0 {
			return true
		}
	}
	return false
}

// scrubUTF8 is a string wrapper for the fallback path.
func scrubUTF8(s string) string {
	return string(scrubUTF8Bytes([]byte(s)))
}

func auditJSONBValidationFallback(payload []byte) []byte {
	fallback, err := json.Marshal(map[string]string{"raw": scrubUTF8(string(payload))})
	if err != nil {
		return []byte(`{"raw":""}`)
	}
	return fallback
}

// isJSONBValidationError returns true for SQLSTATE 22P02 (invalid
// JSON) and 22021 (invalid UTF-8 / NUL byte). Used to decide whether
// to retry with the escaped-payload fallback.
func isJSONBValidationError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "22P02") ||
		strings.Contains(msg, "22021") ||
		strings.Contains(msg, "invalid input syntax for type json") ||
		strings.Contains(msg, "invalid byte sequence")
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// EnsureSeedAdmin creates the initial super_admin user if the users table is empty.
func EnsureSeedAdmin(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var count int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		slog.Warn("seed admin: failed to query users table", "error", err)
		return
	}
	if count > 0 {
		return
	}

	seedPassword := os.Getenv("LLM_GATEWAY_SEED_ADMIN_PASSWORD")
	if seedPassword == "" {
		// Generate a random password if not provided via environment variable
		// This is more secure than using a hardcoded default
		randomBytes := make([]byte, 16)
		if _, err := crypto_rand.Read(randomBytes); err != nil {
			slog.Error("seed admin: failed to generate random password", "error", err)
			return
		}
		seedPassword = fmt.Sprintf("Admin_%s", hex.EncodeToString(randomBytes))
		slog.Warn("seed admin: no LLM_GATEWAY_SEED_ADMIN_PASSWORD set, using generated password", "hint", "Set LLM_GATEWAY_SEED_ADMIN_PASSWORD env var for predictable password")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(seedPassword), bcrypt.DefaultCost)
	if err != nil {
		slog.Error("seed admin: bcrypt failed", "error", err)
		return
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO users (tenant_id, username, password_hash, display_name, role, enabled, must_change_password)
		VALUES ('default', 'admin', $1, '系统管理员', 'super_admin', TRUE, TRUE)
		ON CONFLICT (username) DO NOTHING
	`, string(hash))
	if err != nil {
		slog.Error("seed admin: insert failed", "error", err)
		return
	}
	slog.Info("seed admin user created", "username", "admin", "role", "super_admin")
}

func (h *Handler) handleUsers(w http.ResponseWriter, r *http.Request) {
	if !requireUserManager(w, r) {
		return
	}
	if r.URL.Path == "/api/users" || r.URL.Path == "/api/users/" {
		switch r.Method {
		case http.MethodGet:
			h.listUsers(w, r)
		case http.MethodPost:
			h.createUser(w, r)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/users/")
	idStr = strings.TrimSuffix(idStr, "/")

	if strings.Contains(idStr, "/password") {
		idStr = strings.TrimSuffix(idStr, "/password")
		id, err := strconv.Atoi(idStr)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user id", nil)
			return
		}
		if r.Method != http.MethodPut {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.resetUserPassword(w, r, id)
		return
	}

	// 三级配额制（2026-11-27）：user 级模型策略子资源
	// /api/users/{id}/model-policies[...]
	if strings.Contains(idStr, "/model-policies") {
		parts := strings.SplitN(idStr, "/model-policies", 2)
		id, cerr := strconv.Atoi(parts[0])
		if cerr != nil || id <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user id", nil)
			return
		}
		// 策略管理是平台级配置（跨租户影响数据面），限 super_admin。
		if auth := GetAuthContext(r); auth != nil && !auth.HasRole("super_admin") && !auth.HasRole("admin_key") {
			respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin role required for model policy management", nil)
			return
		}
		h.handleUserModelPolicies(w, r, id, strings.TrimSuffix(parts[1], "/"))
		return
	}

	// 三级配额制（2026-11-27）：user 级钱包子资源 /api/users/{id}/wallet
	if strings.Contains(idStr, "/wallet") {
		parts := strings.SplitN(idStr, "/wallet", 2)
		id, cerr := strconv.Atoi(parts[0])
		if cerr != nil || id <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user id", nil)
			return
		}
		if r.Method != http.MethodPatch && r.Method != http.MethodPut {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "wallet requires PATCH", nil)
			return
		}
		// 2026-12-23 权限层级：用户级额度属于「用户操作」⇒ super_admin /
		// 本租户 tenant_admin / 本组织 org_admin（后者仅限其组织内 role=user）。
		if !h.authorizeUserOperation(w, r, id) {
			return
		}
		h.updateUserWallet(w, r, id)
		return
	}

	// 2026-12-23 周期性额度（按月等）子资源 /api/users/{id}/period-quotas
	if strings.Contains(idStr, "/period-quotas") {
		parts := strings.SplitN(idStr, "/period-quotas", 2)
		id, cerr := strconv.Atoi(parts[0])
		if cerr != nil || id <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user id", nil)
			return
		}
		if !h.authorizeUserOperation(w, r, id) {
			return
		}
		h.handleUserPeriodQuotas(w, r, id)
		return
	}

	id, err := strconv.Atoi(idStr)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user id", nil)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getUserDetail(w, r, id)
	case http.MethodPut:
		h.updateUser(w, r, id)
	case http.MethodDelete:
		h.deleteUser(w, r, id)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// authorizeUserOperation 判 actor 能否对该用户执行「用户级操作」
// （改密/启停/改角色/钱包/周期额度/查看详情）。规则（2026-12-23 权限层级）：
//
//	super_admin / admin_key：任意用户
//	tenant_admin：本租户内的账号（同租户），且不得操作 ≥ 自身层级的账号
//	org_admin：本租户 + 本组织内、且严格低于自己的账号（role=user）
//
// 仅作为路由分派层闸；返回 false 时已写响应。target 不存在 ⇒ 404。
func (h *Handler) authorizeUserOperation(w http.ResponseWriter, r *http.Request, id int) bool {
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return false
	}
	if auth.HasRole(RoleSuperAdmin) || auth.HasRole("admin_key") {
		return true
	}
	// ★ 2026-12-24 12h 修订审计 FIX-1：actorRole 取**有效角色集的最高层级**
	//   （AuthContext.EffectiveTopRole），不再取主角色单值 ⇒ 多角色账号不再
	//   因 actorRole=="" 而跳过租户闸 / 组织闸 / 层级闸。
	actorRole := auth.EffectiveTopRole()
	if !requireUserScopeRole(w, r, actorRole) {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var targetTenant, targetRole string
	var targetOrg sql.NullInt32
	query := `SELECT tenant_id, role, org_id FROM users WHERE id = $1`
	if err := h.userDB().QueryRow(ctx, query, id).Scan(&targetTenant, &targetRole, &targetOrg); err != nil {
		writeLookupErr(w, "user not found", err)
		return false
	}
	if targetTenant != auth.TenantID {
		respPkg.WriteJSONError(w, http.StatusForbidden, actorRole+" can only manage users in own tenant", nil)
		return false
	}
	if err := ValidateActorOverTarget(actorRole, targetRole); err != nil {
		respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
		return false
	}
	if actorRole == RoleOrgAdmin {
		actorOrg, err := h.actorOrgID(ctx, r)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
			return false
		}
		if !targetOrg.Valid || int(targetOrg.Int32) != actorOrg {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only manage users in own organization", nil)
			return false
		}
	}
	return true
}

// requireUserManager prevents ordinary user principals from reaching the account
// directory and write surface. AdminMiddleware authenticates but intentionally
// does not enforce an administrative role.
func requireUserManager(w http.ResponseWriter, r *http.Request) bool {
	auth := GetAuthContext(r)
	if auth != nil && (auth.HasRole("tenant_admin") || auth.HasRole(RoleOrgAdmin)) && strings.TrimSpace(auth.TenantID) == "" {
		respPkg.WriteJSONError(w, http.StatusForbidden, "tenant scope unavailable", nil)
		return false
	}
	if auth != nil && (auth.HasRole("super_admin") || auth.HasRole("tenant_admin") || auth.HasRole(RoleOrgAdmin) || auth.HasRole("admin_key")) {
		return true
	}
	respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
	return false
}

// actorGrantRole 返回调用方在授予链上的角色（super_admin / tenant_admin / org_admin）。
// admin_key 与其它非人档角色返回 ""（不参与层级校验，保持既有语义）。
//
// ★ 2026-12-24 12h 修订审计 FIX-1（★ P0 ★）：口径由「主角色 auth.Role 单值」
// 改为「**有效角色集里的最高层级角色**」（AuthContext.EffectiveTopRole）⇒
// 多角色账号（主角色 user + 次角色 org_admin/tenant_admin）不再让本函数返回
// "" 从而**跳过全部作用域闸**（★ 跨租户删号 / 跨租户重置口令 / 自提权 ★）。
func actorGrantRole(r *http.Request) string {
	auth := GetAuthContext(r)
	if auth == nil {
		return ""
	}
	switch role := auth.EffectiveTopRole(); role {
	case RoleSuperAdmin, RoleTenantAdmin, RoleOrgAdmin:
		return role
	default:
		return ""
	}
}

// requireUserScopeRole 是用户级写路径的 **fail-closed** 守卫
// （★ 2026-12-24 12h 修订审计 FIX-1 ★）。
//
// ★ 为什么需要它：作用域闸的触发条件历史上是「actorRole 是 tenant_admin 或
// org_admin 才校验」⇒ actorRole 为空（不在链上）时**整段跳过**。FIX-1 已把
// actorRole 口径统一为有效角色集的最高层级，但为杜绝将来新增调用点再次
// 「靠 actorRole 为空来跳过闸」，这里改成显式的白名单放行：
//
//	super_admin / admin_key ⇒ 放行（平台级）；
//	tenant_admin / org_admin ⇒ 放行（随后按各自作用域校验）；
//	其它（含多角色账号里主角色是 user 的形态）⇒ 403。
func requireUserScopeRole(w http.ResponseWriter, r *http.Request, actorRole string) bool {
	if IsSuperAdminOrLegacy(r) {
		return true
	}
	if actorRole == RoleTenantAdmin || actorRole == RoleOrgAdmin {
		return true
	}
	respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
	return false
}

// actorOrgID 解析 org_admin 调用方所属组织（org_id）。
// 仅用于 org_admin 作用域校验；调用方应已确认角色为 org_admin。
func (h *Handler) actorOrgID(ctx context.Context, r *http.Request) (int, error) {
	auth := GetAuthContext(r)
	if auth == nil || auth.UserID <= 0 {
		return 0, fmt.Errorf("org_admin identity unavailable")
	}
	var orgID sql.NullInt32
	q := `SELECT org_id FROM users WHERE id = $1`
	var err error
	switch {
	case h.usersDB != nil:
		err = h.usersDB.QueryRow(ctx, q, auth.UserID).Scan(&orgID)
	case h.orgPolicyDB != nil:
		err = h.orgPolicyDB.QueryRow(ctx, q, auth.UserID).Scan(&orgID)
	case h.db != nil:
		err = h.db.QueryRow(ctx, q, auth.UserID).Scan(&orgID)
	default:
		return 0, fmt.Errorf("database not configured")
	}
	if err != nil {
		return 0, fmt.Errorf("resolve org_admin organization: %w", err)
	}
	if !orgID.Valid || orgID.Int32 <= 0 {
		return 0, fmt.Errorf("org_admin has no organization binding")
	}
	return int(orgID.Int32), nil
}

// ValidateActorOverTarget 判「actor 能否**操作**这个账号」（2026-12-04 审计轮，
// 补授予链的对偶面）：
//
//	① super_admin 可以操作任何账号（降级/启停/改密/删除）；
//	② tenant_admin 只能操作**严格低于自己**的账号（role=user）——
//	   不能动另一个 tenant_admin、更不能动 super_admin（哪怕只是
//	   「禁用」或「重置密码」，对上级账号的任何写动作都是越权面）。
//
// ★ 与 ValidateRoleGrant（授新角色 vs actor）是两条独立闸：
//
//	授予闸判「给出去的角色」，本闸判「被操作的账号」——只判前者时，
//	tenant_admin 把 super_admin 账号「降级成 user」会因新角色 user 低于
//	自己而放行（等于 tenant_admin 降级了上级，2026-12-04 审计实锤的漏洞）。
func ValidateActorOverTarget(actorRole, targetRole string) error {
	if actorRole == RoleSuperAdmin {
		return nil
	}
	// T-04：ops_readonly / content_auditor 账号由 super_admin 专属管理
	// （前者持平台级只读可见性，后者持正文查看权）⇒ tenant_admin/org_admin 不得操作。
	if exemptFromGrantChain(targetRole) {
		return fmt.Errorf("cannot modify an account with role %s (managed by super_admin)", targetRole)
	}
	actorLvl, ok := roleLevel[actorRole]
	if !ok {
		return fmt.Errorf("actor role is not on the grant chain")
	}
	targetLvl, ok := roleLevel[targetRole]
	if !ok {
		return fmt.Errorf("target account role is not on the grant chain")
	}
	if targetLvl >= actorLvl {
		return fmt.Errorf("cannot modify an account at or above your own level (actor=%s target=%s)", actorRole, targetRole)
	}
	return nil
}

// updateUserWalletRequest 镜像 updateOrgWalletRequest（limit 三态用
// RawMessage + parseCreditLimit：**int64 双指针在 encoding/json 下是死的
// —— JSON null 与缺省都把外层指针置 nil）。
type updateUserWalletRequest struct {
	BalanceCredits     *int64          `json:"balance_credits"`
	CreditLimitCredits json.RawMessage `json:"credit_limit_credits,omitempty"`
	CreditPolicy       *string         `json:"credit_policy"`
}

// updateUserWallet: PATCH /api/users/{id}/wallet —— 用户钱包调整
// （三级配额制 2026-11-27；语义与 updateOrgWallet 逐字对齐；
// limit 三态：缺省=保持 / 数值=设值 / "unlimited"=设 NULL）。
func (h *Handler) updateUserWallet(w http.ResponseWriter, r *http.Request, id int) {
	var req updateUserWalletRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if req.CreditPolicy != nil && *req.CreditPolicy != "warn" && *req.CreditPolicy != "block" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credit_policy must be 'warn' or 'block'", nil)
		return
	}
	limitVal, setNull, keep, perr := parseCreditLimit(req.CreditLimitCredits)
	if perr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, perr.Error(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 行随写随建（INSERT ... ON CONFLICT DO NOTHING + 后续 UPDATE 同 orgs 面）。
	if _, err := h.policyDB().Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, (SELECT tenant_id FROM users WHERE id = $1), COALESCE($2, 0), NULL, COALESCE($3, 'warn'))
		ON CONFLICT (user_id) DO NOTHING
	`, id, req.BalanceCredits, req.CreditPolicy); err != nil {
		writeInternalWriteErr(w, "ensure user wallet failed", err)
		return
	}
	if req.BalanceCredits != nil {
		// ★ 2026-12-24 12h 修订审计 FIX-7：旧余额**不再在事务外预读**，改由
		//   applyUserWalletBalanceChange 在事务内加锁（FOR UPDATE）读取 ⇒ 并发
		//   PATCH 的台账增量与钱包实际变动一致（旧口径会各记一笔增量）。
		if err := h.applyUserWalletBalanceChange(ctx, id, *req.BalanceCredits, walletOperator(r)); err != nil {
			if errors.Is(err, errWalletBalanceConflict) {
				respPkg.WriteJSONError(w, http.StatusConflict, "user wallet balance changed concurrently, retry", nil)
				return
			}
			writeInternalWriteErr(w, "update balance failed", err)
			return
		}
	}
	if req.CreditPolicy != nil {
		if _, err := h.policyDB().Exec(ctx, `UPDATE user_credit_wallets SET credit_policy = $2, updated_at = now() WHERE user_id = $1`, id, *req.CreditPolicy); err != nil {
			writeInternalWriteErr(w, "update policy failed", err)
			return
		}
	}
	if !keep {
		if setNull {
			if _, err := h.policyDB().Exec(ctx, `UPDATE user_credit_wallets SET credit_limit_credits = NULL, updated_at = now() WHERE user_id = $1`, id); err != nil {
				writeInternalWriteErr(w, "clear credit limit failed", err)
				return
			}
		} else {
			if _, err := h.policyDB().Exec(ctx, `UPDATE user_credit_wallets SET credit_limit_credits = $2, updated_at = now() WHERE user_id = $1`, id, *limitVal); err != nil {
				writeInternalWriteErr(w, "update credit limit failed", err)
				return
			}
		}
	}

	var balance int64
	var limit *int64
	var policy string
	if err := h.policyDB().QueryRow(ctx, `
		SELECT COALESCE(balance_credits, 0), credit_limit_credits, COALESCE(credit_policy, 'warn')
		FROM user_credit_wallets WHERE user_id = $1
	`, id).Scan(&balance, &limit, &policy); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	b := balance
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"wallet": orgWalletInfo{BalanceCredits: &b, CreditLimitCredits: limit, CreditPolicy: policy}})
}

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// ★ 2026-12-17（Casdoor 统一决策轮）：管理台统一读本地表（含 Casdoor 目录镜像）。
	//
	// 原「Casdoor 双路由」（request 期直连 Casdoor GetUsers 逐组织拉取 + 本地统计
	// 富化）已退役：在「体系一（Casdoor 权威 + 本地镜像）」下，Casdoor 组织/用户由
	// pkg/authplugin/casdoor/directory_sync.go 周期镜像进本地 tenants/users 表 ⇒
	// 本端点与 native 模式**同一条查询路径**（过滤/分页/钱包 JOIN/角色口径全部一致），
	// 不再有 N+1 与「Casdoor 用户本地无行 ⇒ 统计空白」的缺口。

	// tenant_admin can only list users in their own tenant
	// 三级配额制（2026-12-03 修复）：LEFT JOIN 用户钱包行。移动端 UserUsageView
	// 的详情页 selectedUser 来自本端点（fetchManagedUsers），此前缺 join ⇒
	// wallet 键永远不存在（omitempty）⇒ 钱包卡永远走「尚未配置」分支，
	// 表单永不渲染（真机 CDP 实证：fixture 行在库、UI 仍显示未配置）。
	// 口径与 listTenantUsers 对齐：无行 = 键不存在（不造默认值）；有行 =
	// {balance_credits, credit_limit_credits, credit_policy}。
	query := `SELECT u.id, u.tenant_id, u.username, u.display_name, u.email, u.role, COALESCE(u.roles, '{}'), u.enabled, u.must_change_password, u.last_login_at, u.created_at,
		       u.org_id, o.code, o.name,
		       COALESCE(uw.balance_credits, 0), uw.credit_limit_credits, COALESCE(uw.credit_policy, 'warn')
		FROM users u
		LEFT JOIN organizations o ON o.id = u.org_id
		LEFT JOIN user_credit_wallets uw ON uw.user_id = u.id`
	args := []any{}
	if IsOrgAdmin(r) && !IsSuperAdminOrLegacy(r) {
		actorOrg, aerr := h.actorOrgID(ctx, r)
		if aerr != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, aerr.Error(), nil)
			return
		}
		query += ` WHERE u.tenant_id = $1 AND u.org_id = $2`
		args = append(args, GetTenantID(r), actorOrg)
	} else if IsTenantAdmin(r) || (GetAuthContext(r) != nil && GetAuthContext(r).HasRole("tenant_admin")) {
		query += ` WHERE u.tenant_id = $1`
		args = append(args, GetTenantID(r))
	}
	query += ` ORDER BY u.id`
	rows, err := h.userDB().Query(ctx, query, args...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()
	var users []userInfo
	for rows.Next() {
		var u userInfo
		var wBal int64
		var wLimit *int64
		var wPolicy string
		var orgIDNull sql.NullInt32
		var orgCode, orgName *string
		if err := rows.Scan(&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt,
			&orgIDNull, &orgCode, &orgName, &wBal, &wLimit, &wPolicy); err != nil {
			warnRowSkip("users.list", err)
			continue
		}
		if orgIDNull.Valid && orgIDNull.Int32 > 0 {
			u.Org = &orgRef{ID: int(orgIDNull.Int32), Code: derefStr(orgCode), Name: derefStr(orgName)}
		}
		// 只有库里真有钱包行才拼 wallet（LEFT JOIN 无行时 credit_limit 为 NULL
		// 但 join 键本身不可判 ⇒ 用 user_id 是否非 NULL 判）。改用一个哨兵：
		// 再取一次 uw.user_id。
		if u.ID > 0 {
			var exists int
			_ = h.policyDB().QueryRow(ctx, `SELECT 1 FROM user_credit_wallets WHERE user_id = $1`, u.ID).Scan(&exists)
			if exists == 1 {
				bal := wBal
				u.Wallet = &orgWalletInfo{BalanceCredits: &bal, CreditLimitCredits: wLimit, CreditPolicy: wPolicy}
			}
		}
		users = append(users, u)
	}
	// 账号清单少一截 = 管理员看不见某个租户的用户（且前端以为就是全部）。
	if writeAggRowsErr(w, r.Context(), "users.list", rows.Err()) {
		return
	}
	if users == nil {
		users = []userInfo{}
	}
	respPkg.WriteJSON(w, http.StatusOK, users)
}

// getUserDetail: GET /api/users/{id} —— 用户详情（含组织归属 + 用户/组织钱包）。
// 权限与列表同口径（super_admin 任意；tenant_admin 本租户；org_admin 本组织）。
func (h *Handler) getUserDetail(w http.ResponseWriter, r *http.Request, id int) {
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	where := `u.id = $1`
	args := []any{id}
	if !auth.HasRole(RoleSuperAdmin) && !auth.HasRole("admin_key") {
		if auth.HasRole(RoleOrgAdmin) {
			actorOrg, aerr := h.actorOrgID(ctx, r)
			if aerr != nil {
				respPkg.WriteJSONError(w, http.StatusForbidden, aerr.Error(), nil)
				return
			}
			where += ` AND u.tenant_id = $2 AND u.org_id = $3`
			args = append(args, GetTenantID(r), actorOrg)
		} else if auth.HasRole(RoleTenantAdmin) {
			where += ` AND u.tenant_id = $2`
			args = append(args, GetTenantID(r))
		} else {
			respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
			return
		}
	}
	var u userInfo
	var orgIDNull sql.NullInt32
	var orgCode, orgName sql.NullString
	var uBal, owBal *int64
	var uLimit, owLimit *int64
	var uPolicy, owPolicy *string
	err := h.policyDB().QueryRow(ctx, `
		SELECT u.id, u.tenant_id, u.username, u.display_name, u.email, u.role, COALESCE(u.roles, '{}'), u.enabled, u.must_change_password, u.last_login_at, u.created_at,
		       u.org_id, o.code, o.name,
		       uw.balance_credits, uw.credit_limit_credits, uw.credit_policy,
		       ow.balance_credits, ow.credit_limit_credits, ow.credit_policy
		FROM users u
		LEFT JOIN organizations o ON o.id = u.org_id
		LEFT JOIN user_credit_wallets uw ON uw.user_id = u.id
		LEFT JOIN org_credit_wallets ow ON ow.org_id = u.org_id
		WHERE `+where, args...).Scan(
		&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt,
		&orgIDNull, &orgCode, &orgName,
		&uBal, &uLimit, &uPolicy,
		&owBal, &owLimit, &owPolicy,
	)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	if orgIDNull.Valid && orgIDNull.Int32 > 0 {
		u.Org = &orgRef{ID: int(orgIDNull.Int32), Code: orgCode.String, Name: orgName.String}
	}
	if uBal != nil {
		b := *uBal
		p := "warn"
		if uPolicy != nil && *uPolicy != "" {
			p = *uPolicy
		}
		u.Wallet = &orgWalletInfo{BalanceCredits: &b, CreditLimitCredits: uLimit, CreditPolicy: p}
	}
	if orgIDNull.Valid && orgIDNull.Int32 > 0 && owBal != nil {
		b := *owBal
		p := "warn"
		if owPolicy != nil && *owPolicy != "" {
			p = *owPolicy
		}
		u.OrgWallet = &orgWalletInfo{BalanceCredits: &b, CreditLimitCredits: owLimit, CreditPolicy: p}
	}
	respPkg.WriteJSON(w, http.StatusOK, u)
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if req.Username == "" || req.Password == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "username and password are required", nil)
		return
	}
	if len(req.Password) < 8 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "password must be at least 8 characters", nil)
		return
	}
	if err := ValidatePasswordComplexity(req.Password); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if req.TenantID == "" {
		req.TenantID = DefaultTenantCode
	}
	// ★ 2026-12-24 12h 修订审计 FIX-1（★ P0 ★）：授予链 fail-closed 守卫 ⇒
	//   授予链判定必须有一个可判定的 actor 角色；不在链上的身份（除 admin_key
	//   这类平台级机器凭据外）一律拒，而不是「跳过授予链校验」。
	if grantChainRole := actorGrantRole(r); grantChainRole == "" && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	// tenant_admin can only create users in their own tenant, and only with roles below itself
	if IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		if req.TenantID != GetTenantID(r) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only create users in own tenant", nil)
			return
		}
		if req.Role == RoleSuperAdmin {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin cannot create super_admin users", nil)
			return
		}
	}
	// org_admin（2026-12-23）：只能在本租户、本组织内创建普通用户。
	orgAdminActor := IsOrgAdmin(r) && !IsSuperAdminOrLegacy(r)
	if orgAdminActor {
		req.TenantID = GetTenantID(r)
		if req.TenantID == "" {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin must have a tenant binding", nil)
			return
		}
		if req.Role == "" {
			req.Role = RoleUser
		}
		if req.Role != RoleUser {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only create regular users", nil)
			return
		}
		orgCtx, orgCancel := context.WithTimeout(r.Context(), 3*time.Second)
		actorOrg, aerr := h.actorOrgID(orgCtx, r)
		orgCancel()
		if aerr != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, aerr.Error(), nil)
			return
		}
		if req.OrgID != nil && *req.OrgID != actorOrg {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only create users in own organization", nil)
			return
		}
		req.OrgID = &actorOrg
	}
	// Verify tenant exists and is not disabled
	ctxCheck, cancelCheck := context.WithTimeout(r.Context(), 3*time.Second)
	var tenantStatus string
	err := h.userDB().QueryRow(ctxCheck, `SELECT status FROM tenants WHERE code = $1`, req.TenantID).Scan(&tenantStatus)
	cancelCheck()
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant does not exist: "+req.TenantID, nil)
		return
	}
	if tenantStatus == "disabled" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot create user in disabled tenant: "+req.TenantID, nil)
		return
	}
	if req.Role == "" {
		req.Role = RoleTenantAdmin
	}
	// ★ 角色闭集 + 租户不变量（唯一口径）：普通用户（user）是合法角色；
	//   super_admin 只允许落在 default 租户 ⇒ 非 default 租户只能建
	//   tenant_admin 或 user。
	if err := ValidateAssignableRole(req.Role, req.TenantID); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	// ★ 授予层级链（2026-12-02 用户综合信息轮）：只能授**低于自己**的角色。
	//   tenant_admin 建号只能造 user（此前已挡 super_admin，本轮补齐同级
	//   tenant_admin 这一格）；super_admin 不受限（除租户不变量外）。
	grantChainRole := actorGrantRole(r)
	if grantChainRole != "" {
		if err := ValidateRoleGrant(grantChainRole, req.Role); err != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
			return
		}
	}
	// Roles 多角色（P1-b）：可选；归一化（主角色前置+去重）后逐成员走同一份
	// 闭集 + 租户不变量校验。
	createRoles := effectiveLoginRoles(req.Role, req.Roles)
	for _, r := range createRoles {
		if err := ValidateAssignableRole(r, req.TenantID); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		if grantChainRole != "" {
			if err := ValidateRoleGrant(grantChainRole, r); err != nil {
				respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
				return
			}
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "password hash failed", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// 2026-12-23：可选组织归属（createUserRequest.OrgID）。>0 必须同租户且 enabled。
	var orgAssign *int
	if req.OrgID != nil {
		if *req.OrgID < 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "org_id must be >= 0", nil)
			return
		}
		if *req.OrgID > 0 {
			var ok bool
			if err := h.policyDB().QueryRow(ctx,
				`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND tenant_id = $2 AND enabled = TRUE)`,
				*req.OrgID, req.TenantID).Scan(&ok); err != nil {
				writeInternalErr(w, "check org failed", err)
				return
			}
			if !ok {
				respPkg.WriteJSONError(w, http.StatusBadRequest,
					"org not found in tenant or disabled (org_id must reference an enabled organization in the same tenant)", nil)
				return
			}
			v := *req.OrgID
			orgAssign = &v
		}
	}
	// 2026-12-16 核实修复（缺口 §8）：users.org_id NOT NULL + 触发器
	// ensure_user_has_org 要求租户有默认组织；缺默认组织的租户此前建用户必
	// 500（"tenant % has no default organization"）。这里按需建默认组织。
	if _, derr := ensureDefaultOrganization(ctx, h.userDB(), req.TenantID); derr != nil {
		writeInternalWriteErr(w, "ensure default organization failed", derr)
		return
	}
	var u userInfo
	if orgAssign != nil {
		err = h.userDB().QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, roles, must_change_password, org_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, TRUE, $8)
			RETURNING id, tenant_id, username, display_name, email, role, roles, enabled, must_change_password, created_at
		`, req.TenantID, req.Username, string(hash), req.DisplayName, req.Email, req.Role, createRoles, *orgAssign).Scan(
			&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.CreatedAt,
		)
	} else {
		err = h.userDB().QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, roles, must_change_password)
			VALUES ($1, $2, $3, $4, $5, $6, $7, TRUE)
			RETURNING id, tenant_id, username, display_name, email, role, roles, enabled, must_change_password, created_at
		`, req.TenantID, req.Username, string(hash), req.DisplayName, req.Email, req.Role, createRoles).Scan(
			&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.CreatedAt,
		)
	}
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			respPkg.WriteJSONError(w, http.StatusConflict, "username already exists", nil)
			return
		}
		writeInternalWriteErr(w, "create user failed", err)
		return
	}
	if orgAssign != nil {
		var orgCode, orgName string
		if oerr := h.policyDB().QueryRow(ctx, `SELECT code, name FROM organizations WHERE id = $1`, *orgAssign).Scan(&orgCode, &orgName); oerr == nil {
			u.Org = &orgRef{ID: *orgAssign, Code: orgCode, Name: orgName}
		}
	}
	// ── Casdoor 双写（体系一：Casdoor 是身份权威源 + 本地镜像）─────────────
	// 见 admin/provider_write.go 的口径说明：仅 registry 选中 casdoor manager 时
	// 启用（native 部署零变化）。本地行先落库拿 users.id ⇒ Casdoor 建号失败必须
	// 回滚本地行（不留 Casdoor 没有的用户）。
	if um := h.casdoorUserManager(); um != nil {
		pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
		created, cerr := um.CreateUser(pctx, &authplugin.CreateUserRequest{
			TenantID:    req.TenantID,
			Username:    req.Username,
			Password:    req.Password,
			DisplayName: req.DisplayName,
			Email:       req.Email,
			Role:        req.Role,
			Enabled:     true,
		})
		if cerr != nil {
			pcancel()
			_, _ = h.userDB().Exec(ctx, `DELETE FROM users WHERE id = $1`, u.ID)
			if errors.Is(cerr, authplugin.ErrConflict) {
				respPkg.WriteJSONError(w, http.StatusConflict, "username already exists", nil)
				return
			}
			writeProviderWriteError(w, "create user", cerr)
			return
		}
		if lerr := linkLocalUserWithRetry(pctx, um, created.ExternalID, req.TenantID, u.ID); lerr != nil {
			pcancel()
			// 映射在、未指向任何行 ⇒ 删本地行后下一轮目录同步按 Casdoor 重新物化（自愈）。
			_, _ = h.userDB().Exec(ctx, `DELETE FROM users WHERE id = $1`, u.ID)
			writeProviderWriteError(w, "link created user", lerr)
			return
		}
		pcancel()
	}
	h.writeAuditLog(r, "user.create", "user", u.ID, fmt.Sprintf("username=%s role=%s tenant=%s", u.Username, u.Role, u.TenantID))
	respPkg.WriteJSON(w, http.StatusCreated, u)
}

func (h *Handler) updateUser(w http.ResponseWriter, r *http.Request, id int) {
	if !requireUserManager(w, r) {
		return
	}
	// ★ 2026-12-24 12h 修订审计 FIX-1（★ P0 ★）：fail-closed 守卫 ⇒ 作用域闸与
	//   层级闸不再因 actorRole=="" 被整段跳过（跨租户改档案 / 自提权）。
	if !requireUserScopeRole(w, r, actorGrantRole(r)) {
		return
	}
	var req updateUserRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	// 目标用户的租户与当前角色：租户边界判定、角色不变量、审计「旧角色→新角色」
	// 三处都要用 ⇒ 只查一次（变更角色时必查；tenant_admin 操作时必查）。
	// ★ 2026-11-28 审计轮补 `req.Roles != nil`：只改 roles 数组、不改 role 的请求
	//   也需要 targetRole/targetTenant（Roles 归一化主角色前置 + 成员租户闭集校验
	//   都依赖它们）——此前 super_admin 只改 roles 时 targetRole 恒空串。
	var targetTenant, targetRole string
	actorRole := actorGrantRole(r)
	// org_id 分配也需要 targetTenant（组织必须与用户同租户）⇒ 补 req.OrgID != nil 条件。
	if req.Role != nil || req.Roles != nil || req.OrgID != nil || IsTenantAdmin(r) || actorRole == RoleOrgAdmin {
		ctxLookup, cancelLookup := context.WithTimeout(r.Context(), 3*time.Second)
		err := h.userDB().QueryRow(ctxLookup, `SELECT tenant_id, role FROM users WHERE id = $1`, id).Scan(&targetTenant, &targetRole)
		cancelLookup()
		if err != nil {
			writeLookupErr(w, "user not found", err)
			return
		}
	}
	// tenant_admin / org_admin can only update users in their own tenant
	if (IsTenantAdmin(r) || actorRole == RoleOrgAdmin) && !IsSuperAdminOrLegacy(r) && targetTenant != GetTenantID(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, actorRole+" can only update users in own tenant", nil)
		return
	}
	// org_admin（2026-12-23）：只能操作本组织内、严格低于自己的账号（role=user）。
	if actorRole == RoleOrgAdmin && !IsSuperAdminOrLegacy(r) {
		ctxOrg, cancelOrg := context.WithTimeout(r.Context(), 3*time.Second)
		actorOrg, aerr := h.actorOrgID(ctxOrg, r)
		if aerr != nil {
			cancelOrg()
			respPkg.WriteJSONError(w, http.StatusForbidden, aerr.Error(), nil)
			return
		}
		var targetOrg sql.NullInt32
		oerr := h.userDB().QueryRow(ctxOrg, `SELECT org_id FROM users WHERE id = $1`, id).Scan(&targetOrg)
		cancelOrg()
		if oerr != nil {
			writeLookupErr(w, "user not found", oerr)
			return
		}
		if !targetOrg.Valid || int(targetOrg.Int32) != actorOrg {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only update users in own organization", nil)
			return
		}
		if req.OrgID != nil && *req.OrgID != actorOrg {
			respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin cannot move users out of own organization", nil)
			return
		}
	}
	// ⑥ 操作对象层级闸（2026-12-04 审计轮，授予链的对偶面）：tenant_admin
	//   不能操作 ≥ 自己的账号（禁用/改密/降级上级账号都是越权面）。
	//   有 targetRole 才能判；未触发 lookup 的请求（只改 display_name/email 的
	//   super_admin）不受影响。
	if actorRole != "" && targetRole != "" {
		if err := ValidateActorOverTarget(actorRole, targetRole); err != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
			return
		}
	}
	if req.Role != nil {
		// ② tenant_admin 永远不能授予 super_admin（与租户无关）。
		if *req.Role == RoleSuperAdmin && IsTenantAdmin(r) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin cannot set super_admin role", nil)
			return
		}
		// ① 角色闭集 + ③ 租户不变量（与 createUser 同一份口径）。
		if err := ValidateAssignableRole(*req.Role, targetTenant); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		// ⑤ 授予层级链（2026-12-02 用户综合信息轮）：只能授**低于自己**的角色
		//   （tenant_admin 不能造同级 tenant_admin / 更高；super_admin 不受限）。
		//   与租户不变量是两条独立闸：先层级、后租户。
		if actorRole := actorGrantRole(r); actorRole != "" {
			if err := ValidateRoleGrant(actorRole, *req.Role); err != nil {
				respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
				return
			}
		}
		// ④ 不能把最后一个（启用的）平台超管降级 ⇒ 等于关掉管理台唯一入口。
		if targetRole == RoleSuperAdmin && *req.Role != RoleSuperAdmin {
			ctxOthers, cancelOthers := context.WithTimeout(r.Context(), 3*time.Second)
			var others int
			err := h.userDB().QueryRow(ctxOthers, `SELECT count(*) FROM users WHERE role = $1 AND enabled AND id <> $2`, RoleSuperAdmin, id).Scan(&others)
			cancelOthers()
			if err == nil && others == 0 {
				respPkg.WriteJSONError(w, http.StatusConflict, "cannot demote the last super_admin", nil)
				return
			}
		}
	}
	// Roles 多角色数组校验（P1-b）：主角色必须在集内（Roles[0] 契约在签发侧
	// 强制 ⇒ 这里同样前置主角色保证首元素即主角色）；每个成员走同一份闭集 +
	// 租户不变量（roleAllowedInTenant）。
	if req.Roles != nil {
		// ★ 2026-11-28 审计轮：同请求改 role + roles 时必须用**新**主角色归一化——
		//   targetRole 是库里的旧主角色，用它会把旧主角色前置进 roles[0]、且保留
		//   调用方未提交的旧角色（违反 Roles[0]=主角色 契约）。
		primaryForRoles := targetRole
		if req.Role != nil {
			primaryForRoles = *req.Role
		}
		normalized := normalizeUserRoles(primaryForRoles, *req.Roles)
		grantChainRole := actorGrantRole(r)
		for _, r := range normalized {
			if err := ValidateAssignableRole(r, targetTenant); err != nil {
				respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
				return
			}
			// 授予层级链（同主角色口径）：逐成员判「授低于自己」。
			if grantChainRole != "" {
				if err := ValidateRoleGrant(grantChainRole, r); err != nil {
					respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
					return
				}
			}
		}
		req.Roles = &normalized
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var sets []string
	var args []any
	argIdx := 1
	if req.DisplayName != nil {
		sets = append(sets, "display_name = $"+strconv.Itoa(argIdx))
		args = append(args, *req.DisplayName)
		argIdx++
	}
	if req.Email != nil {
		sets = append(sets, "email = $"+strconv.Itoa(argIdx))
		args = append(args, *req.Email)
		argIdx++
	}
	if req.Role != nil {
		// 角色值本身已在上面校验过（闭集 + 租户不变量 + 最后一个超管保护）。
		sets = append(sets, "role = $"+strconv.Itoa(argIdx))
		args = append(args, *req.Role)
		argIdx++
	}
	if req.Roles != nil {
		sets = append(sets, "roles = $"+strconv.Itoa(argIdx))
		args = append(args, *req.Roles)
		argIdx++
	}
	if req.Enabled != nil {
		sets = append(sets, "enabled = $"+strconv.Itoa(argIdx))
		args = append(args, *req.Enabled)
		argIdx++
	}
	// OrgID 组织归属（2026-12-02 Casdoor 组织映射轮配套）：0=清除 / >0=分配。
	// >0 时校验目标组织必须同租户且 enabled（跨租户分配会破坏租户边界——
	// 组织的钱包/模型策略全按 tenant_id 隔离，跨租户 org_id 等于租户逃逸通道）。
	if req.OrgID != nil {
		if *req.OrgID < 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "org_id must be >= 0 (0 = clear org membership)", nil)
			return
		}
		if *req.OrgID > 0 {
			var ok bool
			if err := h.policyDB().QueryRow(ctx,
				`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND tenant_id = $2 AND enabled = TRUE)`,
				*req.OrgID, targetTenant).Scan(&ok); err != nil {
				writeInternalErr(w, "check org failed", err)
				return
			}
			if !ok {
				respPkg.WriteJSONError(w, http.StatusBadRequest,
					"org not found in user's tenant or disabled (org_id must reference an enabled organization in the same tenant)", nil)
				return
			}
		}
		if *req.OrgID == 0 {
			sets = append(sets, "org_id = NULL")
		} else {
			sets = append(sets, "org_id = $"+strconv.Itoa(argIdx))
			args = append(args, *req.OrgID)
			argIdx++
		}
	}
	if req.Password != nil {
		if len(*req.Password) < 8 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "password must be at least 8 characters", nil)
			return
		}
		if err := ValidatePasswordComplexity(*req.Password); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "password hash failed", nil)
			return
		}
		sets = append(sets, "password_hash = $"+strconv.Itoa(argIdx), "must_change_password = TRUE")
		args = append(args, string(hash))
		argIdx++
	}
	if len(sets) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "no fields to update", nil)
		return
	}
	// ── Casdoor 双写（先写 Casdoor，再写本地镜像）──────────────────────────
	// ErrNotFound = 该本地用户没有 Casdoor 映射（native / 本地用户）⇒ 仅本地写。
	// 其它错误 ⇒ 502 且不执行本地 UPDATE（下一轮目录同步也会按 Casdoor 收敛）。
	if um := h.casdoorUserManager(); um != nil &&
		(req.DisplayName != nil || req.Email != nil || req.Role != nil || req.Enabled != nil || req.Password != nil) {
		pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
		_, perr := um.UpdateUser(pctx, id, &authplugin.UpdateUserRequest{
			DisplayName: req.DisplayName,
			Email:       req.Email,
			Role:        req.Role,
			Enabled:     req.Enabled,
			Password:    req.Password,
		})
		pcancel()
		if perr != nil && !errors.Is(perr, authplugin.ErrNotFound) {
			writeProviderWriteError(w, "update user", perr)
			return
		}
	}
	sets = append(sets, "updated_at = now()")
	args = append(args, id)
	// roles 进 RETURNING（2026-11-30 L143⑦ 收口）：roles 列 NOT NULL DEFAULT '{}'
	// （迁移 1005），与 createUser 的 INSERT RETURNING 同款无 COALESCE；缺它的
	// 期间，只改 roles 数组的请求响应里 roles 恒 null，调用方误读成「角色被清空」。
	// org_id 进 RETURNING（2026-12-02 Casdoor 组织映射轮配套）：改组织后响应
	// 必须带新归属，调用方（前端/OrgMapper 排查）不用再发一次 GET。
	query := "UPDATE users SET " + strings.Join(sets, ", ") + " WHERE id = $" + strconv.Itoa(argIdx) +
		" RETURNING id, tenant_id, username, display_name, email, role, roles, enabled, must_change_password, last_login_at, created_at, org_id"
	var u userInfo
	// orgID 用 sql.NullInt32（pgx/pgxmock 对裸 *int 目标的 Scan 支持不一致——
	// pgxmock 报 "destination kind 'ptr' not supported"；NullInt32 两侧通吃）。
	var orgIDNull sql.NullInt32
	err := h.userDB().QueryRow(ctx, query, args...).Scan(
		&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt, &orgIDNull,
	)
	if err != nil {
		slog.Warn("admin updateUser: update scan failed", "user_id", id, "error", err)
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	// org_id → org 精简引用（与 listOrgMembers 的 orgRef 同形状；NULL = 无组织）。
	if orgIDNull.Valid && orgIDNull.Int32 > 0 {
		orgID := int(orgIDNull.Int32)
		var orgCode, orgName string
		if err := h.policyDB().QueryRow(ctx,
			`SELECT code, name FROM organizations WHERE id = $1`, orgID).Scan(&orgCode, &orgName); err == nil {
			u.Org = &orgRef{ID: orgID, Code: orgCode, Name: orgName}
		}
	}
	// Enrich audit: distinguish enable/disable/role/password changes
	auditDetail := fmt.Sprintf("username=%s", u.Username)
	if req.Enabled != nil {
		if *req.Enabled {
			auditDetail += " enabled=true"
		} else {
			auditDetail += " enabled=false(disabled)"
		}
	}
	if req.Role != nil {
		// 角色变更记「旧→新」，否则审计里只看到新值 ⇒ 看不出是谁被降级。
		if targetRole != "" {
			auditDetail += fmt.Sprintf(" role=%s->%s", targetRole, *req.Role)
		} else {
			auditDetail += fmt.Sprintf(" role=%s", *req.Role)
		}
	}
	if req.Password != nil {
		auditDetail += " password_changed=true"
	}
	h.writeAuditLog(r, "user.update", "user", u.ID, auditDetail)
	respPkg.WriteJSON(w, http.StatusOK, u)
}

func (h *Handler) deleteUser(w http.ResponseWriter, r *http.Request, id int) {
	// tenant_admin / org_admin can only delete users in own tenant(/org), and
	// only accounts below their own level（2026-12-04 审计轮：删掉上级账号 = 越权面）。
	actorRole := actorGrantRole(r)
	// ★ 2026-12-24 12h 修订审计 FIX-1（★ P0 ★）：fail-closed 守卫 ⇒ 不在授予链上
	//   的身份（含多角色账号里主角色是 user 的形态）不再「靠 actorRole 为空跳过
	//   作用域闸」⇒ 跨租户删号路径关闭。
	if !requireUserScopeRole(w, r, actorRole) {
		return
	}
	if (actorRole == RoleTenantAdmin || actorRole == RoleOrgAdmin) && !IsSuperAdminOrLegacy(r) {
		ctxCheck, cancelCheck := context.WithTimeout(r.Context(), 3*time.Second)
		var userTenant, userRole string
		err := h.userDB().QueryRow(ctxCheck, `SELECT tenant_id, role FROM users WHERE id = $1`, id).Scan(&userTenant, &userRole)
		if err != nil {
			cancelCheck()
			writeLookupErr(w, "user not found", err)
			return
		}
		if userTenant != GetTenantID(r) {
			cancelCheck()
			respPkg.WriteJSONError(w, http.StatusForbidden, actorRole+" can only delete users in own tenant", nil)
			return
		}
		if err := ValidateActorOverTarget(actorRole, userRole); err != nil {
			cancelCheck()
			respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
			return
		}
		if actorRole == RoleOrgAdmin {
			actorOrg, aerr := h.actorOrgID(ctxCheck, r)
			var targetOrg sql.NullInt32
			var oerr error
			if aerr == nil {
				oerr = h.userDB().QueryRow(ctxCheck, `SELECT org_id FROM users WHERE id = $1`, id).Scan(&targetOrg)
			}
			cancelCheck()
			if aerr != nil {
				respPkg.WriteJSONError(w, http.StatusForbidden, aerr.Error(), nil)
				return
			}
			if oerr != nil || !targetOrg.Valid || int(targetOrg.Int32) != actorOrg {
				respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only delete users in own organization", nil)
				return
			}
		} else {
			cancelCheck()
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// ── Casdoor 双写（先删 Casdoor 账号 + 映射，再删本地镜像行）──────────────
	// ErrNotFound = 非 Casdoor 本地用户 ⇒ 仅删本地。Casdoor 失败 ⇒ 502 且本地不删。
	// 若 Casdoor 删成功而本地 DELETE 失败：重试时映射已删 ⇒ 第二次按 ErrNotFound
	// 跳过外部写、删本地行，自愈。
	if um := h.casdoorUserManager(); um != nil {
		pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
		derr := um.DeleteUser(pctx, id)
		pcancel()
		if derr != nil && !errors.Is(derr, authplugin.ErrNotFound) {
			writeProviderWriteError(w, "delete user", derr)
			return
		}
	}
	tag, err := h.userDB().Exec(ctx, "DELETE FROM users WHERE id = $1", id)
	if err != nil {
		writeInternalWriteErr(w, "delete failed", err)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	h.writeAuditLog(r, "user.delete", "user", id, fmt.Sprintf("user_id=%d", id))
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) resetUserPassword(w http.ResponseWriter, r *http.Request, id int) {
	// tenant_admin / org_admin can only reset passwords for users in own
	// tenant(/org), and only accounts below their own level（2026-12-04 审计轮）。
	actorRole := actorGrantRole(r)
	if (actorRole == RoleTenantAdmin || actorRole == RoleOrgAdmin) && !IsSuperAdminOrLegacy(r) {
		ctxCheck, cancelCheck := context.WithTimeout(r.Context(), 3*time.Second)
		var userTenant, userRole string
		err := h.userDB().QueryRow(ctxCheck, `SELECT tenant_id, role FROM users WHERE id = $1`, id).Scan(&userTenant, &userRole)
		if err != nil {
			cancelCheck()
			writeLookupErr(w, "user not found", err)
			return
		}
		if userTenant != GetTenantID(r) {
			cancelCheck()
			respPkg.WriteJSONError(w, http.StatusForbidden, actorRole+" can only reset passwords for users in own tenant", nil)
			return
		}
		if err := ValidateActorOverTarget(actorRole, userRole); err != nil {
			cancelCheck()
			respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
			return
		}
		if actorRole == RoleOrgAdmin {
			actorOrg, aerr := h.actorOrgID(ctxCheck, r)
			var targetOrg sql.NullInt32
			var oerr error
			if aerr == nil {
				oerr = h.userDB().QueryRow(ctxCheck, `SELECT org_id FROM users WHERE id = $1`, id).Scan(&targetOrg)
			}
			cancelCheck()
			if aerr != nil {
				respPkg.WriteJSONError(w, http.StatusForbidden, aerr.Error(), nil)
				return
			}
			if oerr != nil || !targetOrg.Valid || int(targetOrg.Int32) != actorOrg {
				respPkg.WriteJSONError(w, http.StatusForbidden, "org_admin can only reset passwords for users in own organization", nil)
				return
			}
		} else {
			cancelCheck()
		}
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if len(req.Password) < 8 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "password must be at least 8 characters", nil)
		return
	}
	if err := ValidatePasswordComplexity(req.Password); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	// ★ 2026-12-24 12h 修订审计 FIX-1（★ P0 ★）：fail-closed 守卫 ⇒ 跨租户
	//   重置口令（⇒ 账号接管）路径关闭。
	//
	//   ★ 位置说明：守卫放在「请求体解析 + 口令强度校验」**之后**、任何写操作
	//     之前 —— 保留既有契约「非法入参 ⇒ 400 且零 DB 交互」（users_password_test.go
	//     三条用例钉住），同时把「不在授予链上的身份」彻底挡在写路径之外。
	if !requireUserScopeRole(w, r, actorRole) {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "password hash failed", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// ── Casdoor 双写（先改 Casdoor 口令，再改本地镜像口令哈希）──────────────
	// ErrNotFound = 非 Casdoor 本地用户 ⇒ 仅改本地。Casdoor 失败 ⇒ 502 且本地不改。
	if um := h.casdoorUserManager(); um != nil {
		pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
		perr := um.ResetPassword(pctx, id, req.Password)
		pcancel()
		if perr != nil && !errors.Is(perr, authplugin.ErrNotFound) {
			writeProviderWriteError(w, "reset user password", perr)
			return
		}
	}
	tag, err := h.userDB().Exec(ctx, `UPDATE users SET password_hash = $1, must_change_password = TRUE, updated_at = now() WHERE id = $2`, string(hash), id)
	if err != nil {
		writeInternalWriteErr(w, "update failed", err)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	// R56 audit: an admin-forced reset (e.g. credential-leak response) must
	// revoke the target user's existing tokens exactly like the B4
	// self-service change does — otherwise the old JWT stays valid until its
	// remaining TTL. A failed write must not fail the reset itself (same
	// trade as the B4 self-change path).
	if revokeErr := revokeUserTokensForPasswordChange(ctx, h.db, id); revokeErr != nil {
		slog.Warn("admin password reset succeeded but token revocation failed",
			"user_id", id,
			"error", revokeErr,
		)
	}
	h.writeAuditLog(r, "user.reset_password", "user", id, fmt.Sprintf("user_id=%d password_reset_by_admin", id))
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "password_reset"})
}

func (h *Handler) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "not authenticated", nil)
		return
	}
	if h.db == nil {
		// Without DB we can't load the user, but the JWT is valid. Return
		// a minimal userInfo synthesized from the JWT claims so the SPA can
		// keep working in offline / no-DB mode.
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	// AdminMiddleware now only accepts JWT (no sk-* fallback), so auth.IsJWT is always true
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var u userInfo
	err := h.policyDB().QueryRow(ctx, `
		SELECT id, tenant_id, username, display_name, email, role, COALESCE(roles, '{}'), enabled, must_change_password, last_login_at, created_at
		FROM users WHERE id = $1
	`, auth.UserID).Scan(&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}

	// 2026-07-10: Also return a fresh JWT in the response so the SPA can persist it
	// to localStorage and use it as Authorization: Bearer header on subsequent calls.
	// This fixes the "cookie-only hydration" gap where the user has a valid cookie
	// but no JWT in localStorage (e.g., logged in before the unified-auth change).
	token, expiresAt, signErr := SignTokenWithRoles(u.ID, u.TenantID, u.Username, u.Role, effectiveLoginRoles(u.Role, u.Roles), h.secret, u.MustChangePassword)
	if signErr != nil {
		// Don't fail the /me call if signing fails — just return user info
		respPkg.WriteJSON(w, http.StatusOK, u)
		return
	}
	// Refresh the HttpOnly cookie too
	setSessionCookie(w, r, token, expiresAt)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"access_token": token,
		"expires_at":   expiresAt.Format(time.RFC3339),
		"user":         u,
	})
}

func (h *Handler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	auth := GetAuthContext(r)
	if auth == nil || !auth.IsJWT {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "jwt authentication required", nil)
		return
	}
	var req changePasswordRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if len(req.NewPassword) < 8 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "new password must be at least 8 characters", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	um := h.casdoorUserManager()
	casdoorAuth := false
	if h.registry != nil && h.registry.Config() != nil {
		casdoorAuth = strings.EqualFold(h.registry.Config().AuthProvider, "casdoor")
	}
	providerVerified := false
	if casdoorAuth && um != nil {
		// ★ 2026-12-24 审计 F：auth_provider=casdoor 时口令权威源是 Casdoor，
		//   本地 password_hash 只是随机占位 ⇒ 本地 bcrypt 校验恒 403（自改密
		//   功能整体不可用）。改走 Casdoor ChangePassword：验旧口令 + 改密在
		//   权威源完成（跨组织用户按其所属组织 OAuth 应用验旧口令）。
		pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
		perr := um.ChangePassword(pctx, auth.UserID, req.OldPassword, req.NewPassword)
		pcancel()
		switch {
		case perr == nil:
			providerVerified = true
		case errors.Is(perr, authplugin.ErrInvalidCredentials):
			respPkg.WriteJSONError(w, http.StatusForbidden, "old password is incorrect", nil)
			return
		case errors.Is(perr, authplugin.ErrNotFound):
			// 本地遗留用户（无 Casdoor 映射）：回落本地口令校验
		default:
			writeProviderWriteError(w, "change password", perr)
			return
		}
	}
	if !providerVerified {
		var currentHash string
		err := h.policyDB().QueryRow(ctx, "SELECT password_hash FROM users WHERE id = $1", auth.UserID).Scan(&currentHash)
		if err != nil {
			writeLookupErr(w, "user not found", err)
			return
		}
		if err := bcrypt.CompareHashAndPassword([]byte(currentHash), []byte(req.OldPassword)); err != nil {
			respPkg.WriteJSONError(w, http.StatusForbidden, "old password is incorrect", nil)
			return
		}
		// ★ 2026-12-24 审计 F：native 认证 + Casdoor 用户管理（211 现状）
		//   只改本地口令不会写 Casdoor ⇒ Casdoor 登录仍用旧口令。本地校验
		//   通过后把新口令镜像到 Casdoor（ErrNotFound = 非 Casdoor 用户，跳过）。
		if um != nil {
			pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
			perr := um.ResetPassword(pctx, auth.UserID, req.NewPassword)
			pcancel()
			if perr != nil && !errors.Is(perr, authplugin.ErrNotFound) {
				writeProviderWriteError(w, "change password mirror reset", perr)
				return
			}
		}
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeInternalErr(w, "password hash failed", err)
		return
	}
	_, err = h.policyDB().Exec(ctx, `UPDATE users SET password_hash = $1, must_change_password = FALSE, updated_at = now() WHERE id = $2`, string(newHash), auth.UserID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "update failed", nil)
		return
	}
	// B4 (2026-09-22): revoke every token issued before now — old JWTs stay
	// cryptographically valid until expiry, so the epoch record is what
	// makes the auth middlewares reject them (401) immediately. A failed
	// write must not fail the password change itself; the exposure window
	// is then bounded by the remaining token TTL as before.
	if revokeErr := revokeUserTokensForPasswordChange(ctx, h.db, auth.UserID); revokeErr != nil {
		slog.Warn("password change succeeded but token revocation failed",
			"user_id", auth.UserID,
			"error", revokeErr,
		)
	}
	h.writeAuditLog(r, "user.change_password", "user", auth.UserID, "self")
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "password_changed"})
}
