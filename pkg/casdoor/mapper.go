package casdoor

import (
	"fmt"
	"time"
)

// ★ 2026-12-16（Casdoor 分支审计轮）★ 角色闭集常量 —— 与 admin 包的
// assignableRoles（admin/users.go:105）**同值**。
//
// ★ 这里**独立声明**而不是 import admin 包 ⇒ ★ pkg/casdoor 不依赖 admin
// ⇒ ★ 避免 admin ↔ pkg/casdoor 的导入环（admin 本身要 import pkg/casdoor）。
// ★ 两侧的等价性由 pkg/casdoor 单测 + admin 侧的角色闭集门共同守住。
const (
	// RoleUser 是网关的普通用户角色（闭集内）。
	RoleUser = "user"
	// RoleTenantAdmin 是网关的租户管理员角色（闭集内、管本租户）。
	RoleTenantAdmin = "tenant_admin"
)

// TenantFields represents mapped tenant fields from a Casdoor organization.
type TenantFields struct {
	TenantID    string
	Name        string
	DisplayName string
	Description string
	Status      string
	CreatedAt   time.Time
}

// UserFields represents mapped user fields from a Casdoor user.
type UserFields struct {
	UserID      string
	Username    string
	DisplayName string
	Email       string
	Phone       string
	Role        string
	TenantID    string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MapOrganizationToTenantFields maps a Casdoor organization to Gateway tenant fields.
// Follows Memora's pattern: Organization.Name → tenant_id
func MapOrganizationToTenantFields(org Organization) TenantFields {
	tenantID := org.Name
	name := org.Name
	displayName := org.DisplayName
	if displayName == "" {
		displayName = org.Name
	}

	description := ""
	if len(org.Tags) > 0 {
		description = org.Tags[0]
	}

	// Casdoor organizations are always active
	status := "active"

	createdAt := ParseTime(org.CreatedTime)

	return TenantFields{
		TenantID:    tenantID,
		Name:        name,
		DisplayName: displayName,
		Description: description,
		Status:      status,
		CreatedAt:   createdAt,
	}
}

// MapUserToUserFields maps a Casdoor user to Gateway user fields.
// orgName is passed explicitly for tenant_id mapping.
//
// ★ 2026-12-16（Casdoor 分支审计轮）★ **角色映射回闭集**：
// 原实现把 Casdoor 的 IsAdmin 映射成 role="admin" ⇒ ⇒ 但网关的**平台角色闭集**
// 是 {super_admin, tenant_admin, user}（admin/users.go:95 `assignableRoles`）⇒
// ⇒ "admin" **不在闭集内** ⇒ ⇒ 该值落到前端/下游后既不是 super_admin 也不是
// tenant_admin ⇒ ⇒ 管理员态被静默降级成普通用户态。
// ⇒ ⇒ 现按闭集映射：**Casdoor 组织管理员 ⇒ tenant_admin**（管本组织），
// ⇒ ⇒ **绝不产出 super_admin** —— ★ super_admin 是平台级身份、且只允许落在
// default 租户（admin/users.go:116 `roleAllowedInTenant`）⇒ ⇒ 由 Casdoor 的
// 组织管理员位直接派生 super_admin 会**突破租户边界**。
func MapUserToUserFields(user User, orgName string) UserFields {
	// User ID format: owner/username (e.g., "built-in/admin")
	userID := fmt.Sprintf("%s/%s", user.Owner, user.Name)
	username := user.Name
	displayName := user.DisplayName
	if displayName == "" {
		displayName = user.Name
	}

	// Map Casdoor admin flag to the Gateway role closed set.
	//
	// ★ Casdoor 的 IsAdmin 语义是「**本组织**的管理员」⇒ ⇒ 对应网关的
	// ★ tenant_admin（管本租户）⇒ ⇒ 不等价于 super_admin。
	role := RoleUser
	if user.IsAdmin {
		role = RoleTenantAdmin
	}

	// Map Casdoor forbidden status
	status := "active"
	if user.IsForbidden {
		status = "forbidden"
	}

	createdAt := ParseTime(user.CreatedTime)
	updatedAt := ParseTime(user.UpdatedTime)

	return UserFields{
		UserID:      userID,
		Username:    username,
		DisplayName: displayName,
		Email:       user.Email,
		Phone:       user.Phone,
		Role:        role,
		TenantID:    orgName,
		Status:      status,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}
}

// ParseTime parses Casdoor's ISO8601 timestamp format.
// Returns zero time if parsing fails.
func ParseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}

	// Try RFC3339 format first (most common)
	t, err := time.Parse(time.RFC3339, s)
	if err == nil {
		return t
	}

	// Try alternative format with timezone
	t, err = time.Parse("2006-01-02T15:04:05Z07:00", s)
	if err == nil {
		return t
	}

	// Try format without timezone
	t, err = time.Parse("2006-01-02T15:04:05", s)
	if err == nil {
		return t
	}

	// Return zero time if all formats fail
	return time.Time{}
}
