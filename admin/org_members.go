package admin

// 组织成员管理（2026-12-23）：
//
//	POST   /api/admin/orgs/{id}/members             添加成员（同租户用户 org_id → 该组织）
//	PATCH  /api/admin/orgs/{id}/members/{user_id}   设置组织管理员（role: org_admin | user）
//	DELETE /api/admin/orgs/{id}/members/{user_id}   移出成员（迁回租户默认组织；org_admin 降级为 user）
//
// 权限：组织操作仅租户管理员（+ super_admin/admin_key）；org_admin 只读
// （在 handleOrgs 的作用域闸处拒绝写请求）。
// 口径：users.org_id NOT NULL + 默认组织触发器（迁移 1004A/1004B）⇒「移出」
// 不是置 NULL，而是迁回租户默认组织。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

type orgMemberWriteRequest struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
}

type orgMemberRoleRequest struct {
	Role string `json:"role"`
}

// orgTenantAndDefault 读取组织所属租户与是否默认组织；不存在 ⇒ ok=false。
func (h *Handler) orgTenantAndDefault(ctx context.Context, orgID int) (tenantID string, isDefault bool, ok bool, err error) {
	err = h.policyDB().QueryRow(ctx, `
		SELECT tenant_id, COALESCE(is_default, false) FROM organizations WHERE id = $1
	`, orgID).Scan(&tenantID, &isDefault)
	if err != nil {
		if isNoRows(err) {
			return "", false, false, nil
		}
		return "", false, false, err
	}
	return tenantID, isDefault, true, nil
}

// findOrgMemberTarget 按 user_id 或 username 解析目标用户（返回 id/tenant/role/org_id）。
func (h *Handler) findOrgMemberTarget(ctx context.Context, orgTenant string, req orgMemberWriteRequest) (uid int, tenant, role string, orgID sql.NullInt32, ok bool, err error) {
	if req.UserID > 0 {
		err = h.policyDB().QueryRow(ctx, `
			SELECT id, tenant_id, role, org_id FROM users WHERE id = $1
		`, req.UserID).Scan(&uid, &tenant, &role, &orgID)
	} else if strings.TrimSpace(req.Username) != "" {
		err = h.policyDB().QueryRow(ctx, `
			SELECT id, tenant_id, role, org_id FROM users WHERE tenant_id = $1 AND username = $2
		`, orgTenant, strings.TrimSpace(req.Username)).Scan(&uid, &tenant, &role, &orgID)
	} else {
		return 0, "", "", orgID, false, fmt.Errorf("user_id or username is required")
	}
	if err != nil {
		if isNoRows(err) {
			return 0, "", "", orgID, false, nil
		}
		return 0, "", "", orgID, false, err
	}
	return uid, tenant, role, orgID, true, nil
}

// addOrgMember: POST /api/admin/orgs/{id}/members
func (h *Handler) addOrgMember(w http.ResponseWriter, r *http.Request, orgID int) {
	var req orgMemberWriteRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	orgTenant, _, ok, err := h.orgTenantAndDefault(ctx, orgID)
	if err != nil {
		writeInternalErr(w, "org precheck failed", err)
		return
	}
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
		return
	}

	uid, userTenant, _, userOrg, ok, err := h.findOrgMemberTarget(ctx, orgTenant, req)
	if err != nil {
		if strings.Contains(err.Error(), "required") {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		writeInternalErr(w, "lookup user failed", err)
		return
	}
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	if userTenant != orgTenant {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "user belongs to a different tenant than this organization", nil)
		return
	}
	if userOrg.Valid && int(userOrg.Int32) == orgID {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"status": "already_member", "org_id": orgID, "user_id": uid})
		return
	}
	if _, err := h.policyDB().Exec(ctx, `
		UPDATE users SET org_id = $1, updated_at = now() WHERE id = $2
	`, orgID, uid); err != nil {
		writeInternalWriteErr(w, "add org member failed", err)
		return
	}
	h.writeAuditLog(r, "org.member.add", "org", orgID, fmt.Sprintf("user_id=%d", uid))
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"status": "added", "org_id": orgID, "user_id": uid})
}

// updateOrgMember: PATCH /api/admin/orgs/{id}/members/{user_id} —— 设置组织管理员（org_admin）/普通用户（user）。
func (h *Handler) updateOrgMember(w http.ResponseWriter, r *http.Request, orgID, userID int) {
	var req orgMemberRoleRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if req.Role != RoleOrgAdmin && req.Role != RoleUser {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "role must be one of: org_admin, user", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	orgTenant, _, ok, err := h.orgTenantAndDefault(ctx, orgID)
	if err != nil {
		writeInternalErr(w, "org precheck failed", err)
		return
	}
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
		return
	}
	var userTenant, currentRole string
	var userOrg sql.NullInt32
	err = h.policyDB().QueryRow(ctx, `
		SELECT tenant_id, role, org_id FROM users WHERE id = $1
	`, userID).Scan(&userTenant, &currentRole, &userOrg)
	if err != nil {
		if isNoRows(err) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
			return
		}
		writeInternalErr(w, "lookup user failed", err)
		return
	}
	if userTenant != orgTenant || !userOrg.Valid || int(userOrg.Int32) != orgID {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "user is not a member of this organization", nil)
		return
	}
	if currentRole == RoleSuperAdmin || currentRole == RoleTenantAdmin {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot change role of tenant_admin/super_admin via organization membership", nil)
		return
	}
	// ★ 角色权威源是 Casdoor RBAC：先写 Casdoor，成功（或非 Casdoor 用户）再写本地。
	//   只写本地会被目录同步（每 60s 按 Casdoor 角色覆盖 role/roles）回滚 ⇒
	//   组织管理员设置 60s 内失效，且 Casdoor 登录角色取自 Casdoor ⇒ 失权。
	if !h.syncOrgMemberRoleToCasdoor(w, r, userID, req.Role) {
		return
	}
	roles := effectiveLoginRoles(req.Role, nil)
	if _, err := h.policyDB().Exec(ctx, `
		UPDATE users SET role = $1, roles = $2, updated_at = now() WHERE id = $3
	`, req.Role, roles, userID); err != nil {
		writeInternalWriteErr(w, "update org member role failed", err)
		return
	}
	h.writeAuditLog(r, "org.member.role", "org", orgID, fmt.Sprintf("user_id=%d role=%s->%s", userID, currentRole, req.Role))
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status": "updated", "org_id": orgID, "user_id": userID, "role": req.Role,
	})
}

// removeOrgMember: DELETE /api/admin/orgs/{id}/members/{user_id}
// 迁回租户默认组织；org_admin 自动降级为 user。
func (h *Handler) removeOrgMember(w http.ResponseWriter, r *http.Request, orgID, userID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	orgTenant, isDefault, ok, err := h.orgTenantAndDefault(ctx, orgID)
	if err != nil {
		writeInternalErr(w, "org precheck failed", err)
		return
	}
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
		return
	}
	if isDefault {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot remove member from the default organization", nil)
		return
	}
	var userTenant, currentRole string
	var userOrg sql.NullInt32
	err = h.policyDB().QueryRow(ctx, `
		SELECT tenant_id, role, org_id FROM users WHERE id = $1
	`, userID).Scan(&userTenant, &currentRole, &userOrg)
	if err != nil {
		if isNoRows(err) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
			return
		}
		writeInternalErr(w, "lookup user failed", err)
		return
	}
	if userTenant != orgTenant || !userOrg.Valid || int(userOrg.Int32) != orgID {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "user is not a member of this organization", nil)
		return
	}
	if currentRole == RoleSuperAdmin || currentRole == RoleTenantAdmin {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot remove tenant_admin/super_admin via organization membership", nil)
		return
	}
	newRole := currentRole
	if currentRole == RoleOrgAdmin {
		newRole = RoleUser
		// 角色降级同样先写 Casdoor（否则目录同步 60s 内把 org_admin 角色提回）。
		// ★ 放在 ensureDefaultOrganization 之前：Casdoor 失败时不产生任何本地
		//   副作用（默认组织/钱包创建也一并推迟到外部写成功之后）。
		if !h.syncOrgMemberRoleToCasdoor(w, r, userID, newRole) {
			return
		}
	}
	defaultOrgID, derr := ensureDefaultOrganization(ctx, h.policyDB(), orgTenant)
	if derr != nil {
		writeInternalWriteErr(w, "ensure default organization failed", derr)
		return
	}
	if currentRole == RoleOrgAdmin {
		roles := effectiveLoginRoles(RoleUser, nil)
		if _, err := h.policyDB().Exec(ctx, `
			UPDATE users SET org_id = $1, role = $2, roles = $3, updated_at = now() WHERE id = $4
		`, defaultOrgID, newRole, roles, userID); err != nil {
			writeInternalWriteErr(w, "remove org member failed", err)
			return
		}
	} else {
		if _, err := h.policyDB().Exec(ctx, `
			UPDATE users SET org_id = $1, updated_at = now() WHERE id = $2
		`, defaultOrgID, userID); err != nil {
			writeInternalWriteErr(w, "remove org member failed", err)
			return
		}
	}
	h.writeAuditLog(r, "org.member.remove", "org", orgID, fmt.Sprintf("user_id=%d moved_to_org_id=%d role=%s->%s", userID, defaultOrgID, currentRole, newRole))
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status": "removed", "org_id": orgID, "user_id": userID,
		"moved_to_org_id": defaultOrgID, "role": newRole,
	})
}

// syncOrgMemberRoleToCasdoor 把本地角色变更同步到 Casdoor RBAC。
//
// 返回 false 表示已向 w 写出错误响应（502 fail-closed，本地不得再写）：
//   - 未启用 casdoor user manager（native 部署 / registry 未装配）⇒ 仅本地写，返回 true；
//   - ErrNotFound = 该本地用户没有 Casdoor 映射（native / 本地遗留）⇒ 跳过，返回 true；
//   - 其它 Casdoor 写失败 ⇒ 502 + 写明「no local change applied」，返回 false。
func (h *Handler) syncOrgMemberRoleToCasdoor(w http.ResponseWriter, r *http.Request, userID int, role string) bool {
	um := h.casdoorUserManager()
	if um == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerWriteTimeout)
	defer cancel()
	if _, err := um.UpdateUser(ctx, userID, &authplugin.UpdateUserRequest{Role: &role}); err != nil {
		if errors.Is(err, authplugin.ErrNotFound) {
			return true
		}
		writeProviderWriteError(w, "sync org member role", err)
		return false
	}
	return true
}
