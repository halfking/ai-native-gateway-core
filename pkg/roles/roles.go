// Package roles 是网关角色闭集、管理授权层级链与 Casdoor RBAC 角色映射的
// 单一真源（2027-01 W9 R5）。
//
// 此前同一份角色口径散落在四处字面量：admin/users.go（闭集/层级/租户下拉）、
// pkg/authplugin/casdoor/directory_sync.go（Casdoor 别名与优先级）、
// pkg/authplugin/casdoor/user_manager.go（受管角色与反向映射）、
// pkg/identity/verifier.go（JWT 角色准入）。任一处新增角色而其余漏改都会
// 造成静默漂移（如 T-04 新增 content_auditor/ops_readonly 时目录同步把用户
// 读成 user）。本包零内部依赖，只做常量与纯函数表，不持有可变全局状态：
// 所有 map/slice 均按值返回副本，调用方无法污染真源。
package roles

const (
	// SuperAdmin 平台超级管理员 —— 只属于 default 租户。
	SuperAdmin = "super_admin"
	// TenantAdmin 租户管理员 —— 只管本租户。
	TenantAdmin = "tenant_admin"
	// OrgAdmin 组织管理员。
	OrgAdmin = "org_admin"
	// User 普通用户。
	User = "user"
	// OpsReadonly 运维只读（T-04）：非授予链角色，仅 super_admin 可授。
	OpsReadonly = "ops_readonly"
	// ContentAuditor 内容审计员（T-04）：非授予链角色，仅 super_admin 可授。
	ContentAuditor = "content_auditor"
)

// AssignableSet 返回管理端可指派的角色闭集副本（闭集之外的字符串一律拒）。
func AssignableSet() map[string]bool {
	return map[string]bool{
		SuperAdmin:     true,
		TenantAdmin:    true,
		OrgAdmin:       true,
		User:           true,
		OpsReadonly:    true,
		ContentAuditor: true,
	}
}

// Assignable 判角色是否在可指派闭集内。
// 注意：精确匹配，不做 trim / 大小写归一（与原 supportedRole 口径一致）。
func Assignable(role string) bool {
	switch role {
	case User, OrgAdmin, TenantAdmin, SuperAdmin, OpsReadonly, ContentAuditor:
		return true
	default:
		return false
	}
}

// ExemptFromGrantChain 判角色是否「不在管理授权层级链上、由 super_admin
// 专属授予」（T-04）。它们不进入 Levels()，因此不参与 EffectiveTopRole。
func ExemptFromGrantChain(role string) bool {
	return role == OpsReadonly || role == ContentAuditor
}

// Levels 返回授予层级链的秩副本。数值越大权限越大；同秩不可授。
// 仅含 4 个链内角色：ops_readonly / content_auditor 缺席（取值为 0 是
// admin 侧多处「不在链上」的判据），admin_key 是机器凭据档同样不在链上。
func Levels() map[string]int {
	return map[string]int{
		User:        1,
		OrgAdmin:    2,
		TenantAdmin: 3,
		SuperAdmin:  4,
	}
}

// OptionsForTenant 返回某租户可用的角色闭集（前端下拉同源口径）。
// defaultTenantCode 由调用方传入（租户默认码的判据真源在调用方）。
// 顺序是前端展示契约，勿改：default 含 super_admin 领首，非 default 去掉它。
func OptionsForTenant(tenantID, defaultTenantCode string) []string {
	if tenantID == defaultTenantCode {
		return []string{SuperAdmin, TenantAdmin, OrgAdmin, ContentAuditor, OpsReadonly, User}
	}
	return []string{TenantAdmin, OrgAdmin, ContentAuditor, OpsReadonly, User}
}

// CasdoorAliases 返回 Casdoor RBAC 角色名 → 网关闭集角色的映射表副本。
// 覆盖全部 6 个可指派角色（含 T-04 的 content_auditor / ops_readonly），
// 每个角色同时接受下划线与连字符两种 Casdoor 命名（super_admin 另认 "admin"）。
func CasdoorAliases() map[string]string {
	return map[string]string{
		"admin":           SuperAdmin,
		"super_admin":     SuperAdmin,
		"super-admin":     SuperAdmin,
		"tenant_admin":    TenantAdmin,
		"tenant-admin":    TenantAdmin,
		"org_admin":       OrgAdmin,
		"org-admin":       OrgAdmin,
		"content_auditor": ContentAuditor,
		"content-auditor": ContentAuditor,
		"ops_readonly":    OpsReadonly,
		"ops-readonly":    OpsReadonly,
	}
}

// CasdoorPriority 返回 Casdoor 多角色 → 本地主角色（roles[0]）的固定优先级
// 副本：权限高者优先。不再依赖 Casdoor 角色数组返回顺序。user 不在其中
// （无任何已知角色时由调用方回落 ["user"]）。
func CasdoorPriority() []string {
	return []string{SuperAdmin, TenantAdmin, OrgAdmin, ContentAuditor, OpsReadonly}
}

// CasdoorRoleForLocal 把网关闭集角色映射为 Casdoor RBAC 角色名（"" = 无受管角色）。
func CasdoorRoleForLocal(role string) string {
	switch role {
	case SuperAdmin:
		return "admin"
	case TenantAdmin:
		return TenantAdmin
	case OrgAdmin:
		return OrgAdmin
	case ContentAuditor:
		return ContentAuditor
	case OpsReadonly:
		return OpsReadonly
	default:
		return ""
	}
}

// CasdoorManagedRoles 返回本网关在每个 Casdoor 组织里维护的 RBAC 角色名副本。
// 字面量逐项抄自原 user_manager.go 定义（不从 CasdoorPriority 派生，避免
// 派生口径差异被静默引入；测试断言两者与映射表自洽）。必须覆盖闭集里
// 全部有 Casdoor 角色的 5 项：漏掉的本地角色在 casdoorRoleForLocal 返回 ""
// ⇒ 角色同步会把用户从全部受管角色移除。
func CasdoorManagedRoles() []string {
	return []string{"admin", "tenant_admin", "org_admin", "content_auditor", "ops_readonly"}
}
