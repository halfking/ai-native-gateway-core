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
	"fmt"
	"net/http"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

type orgMemberWriteRequest struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
}

type orgMemberRoleRequest struct {
	Role string `json:"role"`
}

func (h *Handler) addOrgMember(w http.ResponseWriter, r *http.Request, orgID int) {
	var req orgMemberWriteRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.UserID <= 0 && req.Username == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "user_id or username is required", nil)
		return
	}
	h.changeOrgMember(w, r, orgID, req, "")
}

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
	h.changeOrgMember(w, r, orgID, orgMemberWriteRequest{UserID: userID}, req.Role)
}

func (h *Handler) removeOrgMember(w http.ResponseWriter, r *http.Request, orgID, userID int) {
	h.changeOrgMember(w, r, orgID, orgMemberWriteRequest{UserID: userID}, "")
}

// Membership and account edits share the same grant hierarchy. Lock the
// destination and the account before interpreting either role or membership.
func (h *Handler) changeOrgMember(w http.ResponseWriter, r *http.Request, orgID int, req orgMemberWriteRequest, role string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	actor := GetAuthContext(r)
	tx, ok := h.beginDirectoryChange(ctx, w, actor)
	if !ok {
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var tenant string
	var isDefault, enabled bool
	if err := tx.QueryRow(ctx, `SELECT tenant_id, COALESCE(is_default, false), enabled FROM organizations WHERE id = $1 FOR SHARE`, orgID).Scan(&tenant, &isDefault, &enabled); err != nil {
		writeLookupErr(w, "org not found", err)
		return
	}
	if !IsSuperAdminOrLegacy(r) && (actor.EffectiveTopRole() != RoleTenantAdmin || actor.TenantID != tenant) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "organization management requires tenant_admin", nil)
		return
	}
	if !enabled && r.Method != http.MethodDelete {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "organization disabled", nil)
		return
	}
	if isDefault && r.Method == http.MethodDelete {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot remove member from the default organization", nil)
		return
	}

	var uid int
	var userOrg sql.NullInt32
	var userTenant, primary string
	var roles []string
	query := `SELECT id, tenant_id, role, roles, org_id FROM users WHERE id = $1 FOR UPDATE`
	args := []any{req.UserID}
	if req.UserID <= 0 {
		query = `SELECT id, tenant_id, role, roles, org_id FROM users WHERE tenant_id = $1 AND username = $2 FOR UPDATE`
		args = []any{tenant, req.Username}
	}
	if err := tx.QueryRow(ctx, query, args...).Scan(&uid, &userTenant, &primary, &roles, &userOrg); err != nil {
		writeLookupErr(w, "user not found", err)
		return
	}
	isMember := userOrg.Valid && int(userOrg.Int32) == orgID
	if userTenant != tenant {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "user belongs to a different tenant than this organization", nil)
		return
	}
	if r.Method != http.MethodPost && !isMember {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "user is not a member of this organization", nil)
		return
	}
	top := targetGrantRole(primary, roles)
	if r.Method != http.MethodPost && top != RoleUser && top != RoleOrgAdmin {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot change tenant_admin/super_admin via organization membership", nil)
		return
	}
	if !IsSuperAdminOrLegacy(r) && (actor.UserID == uid || ValidateActorOverTarget(actor.EffectiveTopRole(), top) != nil) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "user outside organization management scope", nil)
		return
	}
	reply := map[string]any{"org_id": orgID, "user_id": uid}
	var action, details string
	switch r.Method {
	case http.MethodPost:
		if isMember {
			reply["status"] = "already_member"
			respPkg.WriteJSON(w, http.StatusOK, reply)
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET org_id = $1, updated_at = now() WHERE id = $2`, orgID, uid); err != nil {
			writeInternalWriteErr(w, "add org member failed", err)
			return
		}
		action, details = "org.member.add", fmt.Sprintf("user_id=%d", uid)
		reply["status"] = "added"
	case http.MethodPatch:
		if _, err := tx.Exec(ctx, `UPDATE users SET role = $1, roles = $2, updated_at = now() WHERE id = $3`, role, effectiveLoginRoles(role, nil), uid); err != nil {
			writeInternalWriteErr(w, "update org member role failed", err)
			return
		}
		action, details = "org.member.role", fmt.Sprintf("user_id=%d role=%s->%s", uid, top, role)
		reply["status"], reply["role"] = "updated", role
	case http.MethodDelete:
		defaultID, err := ensureDefaultOrganization(ctx, tx, tenant)
		if err != nil {
			writeInternalWriteErr(w, "ensure default organization failed", err)
			return
		}
		if err = tx.QueryRow(ctx, `SELECT enabled FROM organizations WHERE id=$1 AND tenant_id=$2 AND is_default FOR SHARE`, defaultID, tenant).Scan(&enabled); err != nil {
			writeLookupErr(w, "default organization not found", err)
			return
		}
		if !enabled {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "default organization disabled", nil)
			return
		}
		if top == RoleOrgAdmin {
			_, err = tx.Exec(ctx, `UPDATE users SET org_id = $1, role = $2, roles = $3, updated_at = now() WHERE id = $4`, defaultID, RoleUser, effectiveLoginRoles(RoleUser, nil), uid)
		} else {
			_, err = tx.Exec(ctx, `UPDATE users SET org_id = $1, updated_at = now() WHERE id = $2`, defaultID, uid)
		}
		if err != nil {
			writeInternalWriteErr(w, "remove org member failed", err)
			return
		}
		action, details = "org.member.remove", fmt.Sprintf("user_id=%d moved_to_org_id=%d role=%s->%s", uid, defaultID, top, RoleUser)
		reply["status"], reply["moved_to_org_id"], reply["role"] = "removed", defaultID, RoleUser
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "unsupported membership operation", nil)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit organization membership", err)
		return
	}
	h.invalidateSubject("user", uid)
	h.writeAuditLog(r, action, "org", orgID, details)
	respPkg.WriteJSON(w, http.StatusOK, reply)
}
