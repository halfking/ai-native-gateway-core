package mcp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// matchPattern 判断工具名是否命中模式。
//
// 支持：
//   - 精确名："memory__search"
//   - 前缀通配："memory__*"
//   - 全通配："*"
func matchPattern(pattern, name string) bool {
	if pattern == "" {
		return false
	}
	if pattern == name || pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(name, prefix)
	}
	re, err := regexp.Compile("^" + regexp.QuoteMeta(pattern) + "$")
	if err != nil {
		return false
	}
	return re.MatchString(name)
}

// matchAny 判断名称是否命中任一模式。
func matchAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if matchPattern(p, name) {
			return true
		}
	}
	return false
}

// toolVisible 判断工具对某身份是否可见（ContextForge 的 L1 可见性层）。
//
//   - private：仅该工具所属的 agent（或同租户下的显式主体）可见。
//   - team：命中 key 的组织/团队即可见。
//   - public：所有已认证主体可见。
func toolVisible(t *Tool, id *Identity) bool {
	if t == nil || id == nil {
		return false
	}
	if id.Admin {
		return true
	}
	switch t.Visibility {
	case "", VisibilityPublic:
		return true
	case VisibilityTeam:
		if len(t.Teams) == 0 {
			return false
		}
		for _, team := range t.Teams {
			if team == id.OrgID || team == id.TenantID {
				return true
			}
		}
		return false
	case VisibilityPrivate:
		if t.AgentID != "" {
			return id.AgentID != "" && t.AgentID == id.AgentID
		}
		// A private tool without an agent owner must name its tenant. Treat an
		// ownerless global tool as hidden instead of projecting the caller's
		// tenant onto it (which would expose one copy to every tenant).
		return t.TenantID != "" && t.TenantID == id.TenantID
	default:
		return false
	}
}

// BlockedServices comes from all three scopes. Adapter names are literal.
func (id *Identity) blocksService(name string) bool {
	for _, service := range id.BlockedServices {
		if service == "*" || service == name {
			return true
		}
	}
	return false
}

// serviceVisible reports whether an adapter may be discovered or used by an
// identity. It is deliberately separate from toolVisible because an adapter
// can contain several tools and resources. Every adapter-facing path must call
// this predicate before fetching from or forwarding to the upstream service.
//
// Evaluation order is security-significant. Tenant isolation runs first,
// followed by deny lists, explicit allow lists, and finally visibility. An
// empty visibility preserves the pre-governance public behavior.
func serviceVisible(a *Adapter, id *Identity) bool {
	if a == nil || id == nil {
		return false
	}
	// The control-plane management token is the explicit global operator. Its
	// requested tenant has already been selected by tenantOf, so it must not be
	// rejected because the synthetic identity carries the default tenant or no
	// user/org selectors.
	if id.Admin {
		return true
	}
	// Store.ListAdapters already applies this boundary, but keep it here too so
	// callers that obtained an adapter directly cannot bypass tenant isolation.
	if a.TenantID != "" && a.TenantID != id.TenantID {
		return false
	}
	if id.blocksService(a.Name) || matchAny(a.DeniedUsers, id.UserID) ||
		matchAny(a.DeniedOrgs, id.OrgID) ||
		matchAny(a.DeniedTenants, id.TenantID) {
		return false
	}

	hasAllowList := len(a.AllowedUsers) > 0 || len(a.AllowedOrgs) > 0 || len(a.AllowedTenants) > 0
	if hasAllowList {
		// Every configured dimension is a constraint. This prevents a broad
		// tenant allow list from bypassing a narrower user or org restriction.
		if len(a.AllowedUsers) > 0 && !matchAny(a.AllowedUsers, id.UserID) {
			return false
		}
		if len(a.AllowedOrgs) > 0 && !matchAny(a.AllowedOrgs, id.OrgID) {
			return false
		}
		if len(a.AllowedTenants) > 0 && !matchAny(a.AllowedTenants, id.TenantID) {
			return false
		}
	}

	switch a.Visibility {
	case "", VisibilityPublic:
		return true
	case VisibilityPrivate:
		// A tenant-owned private service is visible within that tenant. A shared
		// private service must name an explicit user/org/tenant allow selector.
		if a.TenantID != "" && a.TenantID == id.TenantID {
			return true
		}
		if hasAllowList {
			return true
		}
		return a.OrgID != "" && a.OrgID == id.OrgID
	case VisibilityTeam:
		if a.OrgID != "" && a.OrgID == id.OrgID {
			return true
		}
		// Explicit user/tenant allows are valid team selectors too. The
		// allow-list prechecks above still require every configured dimension to
		// match, and deny lists have already taken precedence.
		return matchAny(a.Teams, id.OrgID) || matchAny(a.Teams, id.TenantID) ||
			matchAny(a.AllowedOrgs, id.OrgID) || matchAny(a.AllowedUsers, id.UserID) ||
			matchAny(a.AllowedTenants, id.TenantID)
	default:
		return false
	}
}

// keyAllowsTool 判断 key 的允许/拒绝表是否放行该工具。
//
// 拒绝表优先级高于允许表（deny-wins，与企业安全惯例一致）。
func keyAllowsTool(k *Key, toolName string) bool {
	if k == nil {
		return false
	}
	if matchAny(k.DeniedTools, toolName) {
		return false
	}
	if len(k.AllowedTools) == 0 {
		return true
	}
	return matchAny(k.AllowedTools, toolName)
}

// keyAllowsAdapter 判断 key 是否允许访问该适配器。
func keyAllowsAdapter(k *Key, adapter string) bool {
	if k == nil {
		return false
	}
	if len(k.AllowedAdapters) == 0 {
		return true
	}
	return matchAny(k.AllowedAdapters, adapter)
}

// bindingEnabled 判断 key 对该后端的绑定是否启用。
//
// 未登记该后端视为启用（交由上游自己校验），与既有 tools/mcp-gateway 的
// bindings 执法语义一致。
func bindingEnabled(k *Key, backend string) bool {
	if k == nil || k.Bindings == nil {
		return true
	}
	v, ok := k.Bindings[backend]
	if !ok {
		return true
	}
	return v
}

// classOf 返回工具的调用类别。
//
// 显式 Class 优先；否则按敏感度推导（read→read，write/high→write）。
func classOf(t *Tool) ToolClass {
	if t == nil {
		return ClassRead
	}
	if t.Class.ValidToolClass() {
		return t.Class
	}
	switch t.Sensitivity {
	case SensitivityWrite, SensitivityHigh:
		return ClassWrite
	default:
		return ClassRead
	}
}

// validateParams 校验工具入参。
//
// 两道闸：
//  1. 参数白名单（Tool.AllowedParams 非空时，只允许这些键）。
//  2. JSON Schema 校验（Tool.InputSchema 非空时按 schema 校验）。
func validateParams(t *Tool, args map[string]any) error {
	if t == nil {
		return nil
	}
	if len(t.AllowedParams) > 0 {
		for k := range args {
			if !containsStr(t.AllowedParams, k) {
				return fmt.Errorf("%w: parameter %q is not in the allowed list", ErrForbidden, k)
			}
		}
	}
	if len(t.InputSchema) == 0 {
		return nil
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(t.InputSchema)))
	if err != nil {
		// schema 本身坏了属于服务端问题：不阻断调用（fail-open），但要能被观测到。
		return nil
	}
	compiler := jsonschema.NewCompiler()
	const resourceURL = "mem://tool-schema.json"
	if err := compiler.AddResource(resourceURL, doc); err != nil {
		return nil
	}
	schema, err := compiler.Compile(resourceURL)
	if err != nil {
		return nil
	}
	if err := schema.Validate(args); err != nil {
		return fmt.Errorf("%w: invalid parameters: %s", ErrForbidden, err.Error())
	}
	return nil
}

// decodeArgs 把 JSON-RPC params.arguments 解码为 map。
// decodeArgs 解析工具调用的 `arguments`。
//
// ★ 2026-12-26（第七轮批判式审计轮 R7-8）★：**数字保留原始字面量**。
//
//	修复前：用裸 `json.Unmarshal` ⇒ 数字落进 `float64`
//	⇒ `12345678901234567890` ⇒ `12345678901234567000`
//	⇒ `9007199254740993`（2^53+1）⇒ `9007199254740992`
//	⇒ 且**键序被重排、重复键被坍缩**（Go map 序列化按 key 排序）。
//
//	★ 文档 `04-operations.md` 第 18 条（第二轮 R-A-6）已登记「**大整数不被静默
//	  改写** ⇒ 全链路 `json.Number`（`UseNumber`）⇒ 精度/数字形态/**键序逐字节
//	  保真**」⇒ ⇒ **出参方向**（`decodeJSONUseNumber`）已修，
//	  **入参方向**（本函数）至今是裸 `map[string]any` 往返
//	  ⇒ ★ 这正是「**修复只覆盖了一个面**」的第七轮版本。
//
//	★ 后果直达上游：上游按被改写的订单号查库 ⇒ 客户端查 A、上游查 B。
//	  且 20 位及以上的 ID **不被银行卡规则脱敏**（`\d{16,19}`）
//	  ⇒ 改写后的数字原样到达，**没有任何脱敏痕迹掩盖它**。
func decodeArgs(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := decodeJSONUseNumber(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: arguments must be a JSON object", ErrForbidden)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
