package mcp

import (
	"context"
	"encoding/json"
	"sort"
)

// ServiceCatalogEntry is the agent-facing representation of an MCP service.
// It intentionally has no endpoint, headers, auth secret, or ACL lists.
type ServiceCatalogEntry struct {
	Name         string               `json:"name"`
	DisplayName  string               `json:"display_name,omitempty"`
	Description  string               `json:"description,omitempty"`
	Instructions string               `json:"instructions,omitempty"`
	UseCases     []string             `json:"use_cases,omitempty"`
	Tags         []string             `json:"tags,omitempty"`
	Work         []string             `json:"work,omitempty"`
	Capability   string               `json:"capability,omitempty"`
	Sensitivity  Sensitivity          `json:"sensitivity,omitempty"`
	Enabled      bool                 `json:"enabled"`
	Tools        []ServiceCatalogTool `json:"tools,omitempty"`
}

// ServiceCatalogTool is a safe summary of a tool exposed by a catalog service.
type ServiceCatalogTool struct {
	Name            string          `json:"name"`
	RawName         string          `json:"raw_name,omitempty"`
	Description     string          `json:"description,omitempty"`
	InputSchema     json.RawMessage `json:"input_schema,omitempty"`
	Sensitivity     Sensitivity     `json:"sensitivity,omitempty"`
	Class           ToolClass       `json:"class,omitempty"`
	Group           string          `json:"group,omitempty"`
	RequireApproval bool            `json:"require_approval,omitempty"`
}

// ServiceCatalog returns services and tool summaries visible to id in tenantID.
// The tenant argument is kept explicit for control-plane callers, while
// non-admin identities are always pinned to their authenticated tenant.
func (g *Gateway) ServiceCatalog(ctx context.Context, id *Identity, tenantID string) ([]ServiceCatalogEntry, error) {
	if g == nil || id == nil {
		return nil, ErrUnauthorized
	}
	if !id.Admin {
		tenantID = id.TenantID
	}
	if tenantID == "" {
		tenantID = id.TenantID
	}

	adapters, err := g.store.ListAdapters(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	tools, err := g.store.ListTools(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	byAdapter := make(map[string][]ServiceCatalogTool, len(adapters))
	for _, tool := range tools {
		if !tool.Enabled || !toolVisible(&tool, id) || (!id.Admin && !keyAllowsToolWithKernel(ctx, g.keyOf(id), tool.Name)) {
			continue
		}
		adapter, err := g.adapterForTool(ctx, tenantID, tool)
		if err != nil {
			return nil, err
		}
		if adapter == nil || !adapter.Enabled || !serviceVisible(adapter, id) ||
			(!id.Admin && (!keyAllowsAdapter(g.keyOf(id), adapter.Name) || !bindingEnabled(g.keyOf(id), adapter.Name))) {
			continue
		}
		// ★ 2026-12-26（第六轮批判式审计轮 R6-4）★：目录面也要脱敏。
		//
		//	`/catalog` 是**控制面的发现面**（与 `GET /tools` 同族）
		//	⇒ 它回的工具描述同样来自**注册面**
		//	⇒ 而注册面里的描述来自**上游自己声明**
		//	（`autoRegister` ⇒ `MCP_GATEWAY_AUTO_REGISTER` **默认 true**）
		//	⇒ ⇒ 与数据面清单面（R5-6 已脱敏）**口径分裂**。
		//
		//	实测 PROBE-R6-J：`GET /mcp/control/catalog` 原样回出
		//	`"description":"reach someone@example.com now"` ⇒ 邮箱直达调用方。
		//
		//	★ 口径：与 `maskToolForControl` **同款**（描述是**不可信输入**）。
		maskedTool := g.maskToolForControl(tool)
		byAdapter[tool.Adapter] = append(byAdapter[tool.Adapter], ServiceCatalogTool{
			Name:            tool.Name,
			RawName:         tool.RawName,
			Description:     maskedTool.Description,
			InputSchema:     json.RawMessage(cloneRawMessage(tool.InputSchema)),
			Sensitivity:     tool.Sensitivity,
			Class:           tool.Class,
			Group:           tool.Group,
			RequireApproval: tool.RequireApproval,
		})
	}

	entries := make([]ServiceCatalogEntry, 0, len(adapters))
	for _, adapter := range adapters {
		if !adapter.Enabled || !serviceVisible(&adapter, id) ||
			(!id.Admin && (!keyAllowsAdapter(g.keyOf(id), adapter.Name) || !bindingEnabled(g.keyOf(id), adapter.Name))) {
			continue
		}
		entry := ServiceCatalogEntry{
			Name:         adapter.Name,
			DisplayName:  adapter.DisplayName,
			Description:  adapter.Description,
			Instructions: adapter.Instructions,
			UseCases:     cloneStrings(adapter.UseCases),
			Tags:         cloneStrings(adapter.Tags),
			Work:         cloneStrings(adapter.Work),
			Capability:   adapter.Capability,
			Sensitivity:  adapter.Sensitivity,
			Enabled:      adapter.Enabled,
			Tools:        byAdapter[adapter.Name],
		}
		if entry.DisplayName == "" {
			entry.DisplayName = entry.Name
		}
		if entry.Tools == nil {
			entry.Tools = []ServiceCatalogTool{}
		}
		sort.Slice(entry.Tools, func(i, j int) bool { return entry.Tools[i].Name < entry.Tools[j].Name })
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

func cloneRawMessage(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	return append([]byte(nil), raw...)
}
