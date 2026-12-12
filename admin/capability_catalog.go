// Package admin — capability_catalog.go
//
// W4.2 能力绑 Key（前端）：GET /api/capabilities 返回**可售卖会话能力词表**
// （internal/capability 的 Builtin 六项），供管理面 Key 创建/编辑表单渲染
// 勾选项。这是词表枚举端点，与另外两个 capabilities 端点**词表不相交**：
//   - GET /api/admin/capabilities（capabilities.go）：实例功能开关位
//     （cost_reconciliation 等），派生自 handler 装配；
//   - GET /api/v2/capabilities（cmd/gateway/capabilities.go）：平台成熟度
//     发现文档（GW-0.2），service 级 features 阶梯。
//
// 三者同名不同物是历史分层；本端点是唯一消费 internal/capability.Registry
// 的只读面。
//
// # 鉴权
//
// 与 GET /api/keys 同档（admin 中间件 + requireUserManager：super_admin /
// tenant_admin / admin_key）。词表本身不敏感（ID/名称/描述），但表单只在
// Key 管理页出现，不必向普通用户暴露。
package admin

import (
	"net/http"

	"github.com/kaixuan/llm-gateway-go/internal/capability"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// capabilityCatalogResponse 是 GET /api/capabilities 的载荷。
// capabilities 按 ID 排序（Registry.List 保证）。
type capabilityCatalogResponse struct {
	Capabilities []capability.Capability `json:"capabilities"`
}

// handleCapabilityCatalog GET /api/capabilities —— 词表枚举（只读）。
// Registry 每次现建：Builtin 是编译期常量，构建成本可忽略，与
// createKey/updateKeyCapabilities 的校验路径同款做法（单一事实源）。
func (h *Handler) handleCapabilityCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if !requireUserManager(w, r) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, capabilityCatalogResponse{
		Capabilities: capability.NewRegistry().List(),
	})
}
