package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/httpx"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// ControlPlane 实现 MCP 网关的管理面（控制面）。
//
// 鉴权：管理令牌（Authorization: Bearer <AdminToken> 或 X-Admin-Token）
// **或** 持有对应 scope 的业务 key（详见 mcp/control_scope.go）。
// AdminToken 未配置时：管理令牌不可用，但带 scope 的 key 仍可按权限访问；
// 若连 key 都无法判定（无凭据/凭据无效/账本不可达）⇒ 控制面不可用（503），
// 避免无鉴权的管理入口暴露。
//
// 例外：密钥引导面（keys/apply · keys/status · keys/claim）在
// Bootstrap.Enabled=true 时**免管理令牌**可达 —— 这是既有 tools/mcp-gateway 的
// D2「零人工介入接入」语义；未显式开启时仍走管理令牌。
type ControlPlane struct {
	gateway   *Gateway
	bootstrap *BootstrapService
}

// NewControlPlane 构造控制面。
func NewControlPlane(g *Gateway) *ControlPlane {
	return &ControlPlane{gateway: g, bootstrap: g.bootstrap}
}

// tenantOf 取请求的租户（缺省默认租户）。
//
// ★ 租户收口：业务 key（控制面身份非管理令牌）**只能操作自己所属租户** ⇒
//
//	这里直接返回该租户，忽略请求头里的 X-Tenant-Id（跨租户请求在鉴权阶段
//	就被 403 拒绝，见 control_scope.go 的 authorize）。管理令牌保持既有语义
//	（可带 X-Tenant-Id 指定租户）。
func (c *ControlPlane) tenantOf(r *http.Request) string {
	if id := controlIdentity(r); id != nil && !id.Admin {
		return id.TenantID
	}
	tenant := strings.TrimSpace(r.Header.Get("X-Tenant-Id"))
	if tenant == "" {
		tenant = strings.TrimSpace(r.URL.Query().Get("tenant"))
	}
	if tenant == "" {
		tenant = c.gateway.cfg.DefaultTenantID
	}
	return tenant
}

// Handler 返回控制面路由处理器。
//
// ★ 鉴权（2026-11-09 起扩展）：每个路由标注**所需能力位**，
//
//	管理令牌（Authorization: Bearer / X-Admin-Token）⇒ 全权（超集）；
//	业务 key（Authorization: Bearer / X-Api-Key）⇒ 持有该路由所需 scope 才放行。
//
// 能力位与路由的对应（详见 mcp/control_scope.go 与 docs/mcp-gateway/03 §6.7）：
//
//	mcp.register  注册面：适配器/工具/智能体/技能的创建与查看
//	mcp.manage    管理面：注册项的变更与删除、凭证签发/吊销/轮换、审批裁决
//	mcp.analyze   统计分析面：审计查询与导出、路由清单、能力目录、指标快照
//	mcp.topology  内部拓扑面：/health 的上游端点与熔断态（加严子位）
//
// 路由（相对挂载点）：
//
//	GET    /health            健康与上游状态（需 mcp.topology）
//	GET    /healthz           简易自检（公开）
//	GET    /routes            路由清单（适配器 + 工具）（需 mcp.analyze）
//	GET    /capabilities      能力目录与分层统计（需 mcp.analyze）
//	GET    /recommend         工具检索推荐（需 mcp.analyze）
//	GET    /catalog           面向智能体的 MCP 服务目录（需 mcp.analyze）
//	GET    /analysis          多维使用与安全分析（需 mcp.analyze）
//	GET    /stats             MCP 网关指标快照（需 mcp.analyze）
//	GET    /adapters          列出适配器（需 mcp.register）
//	POST   /adapters          注册适配器（需 mcp.register）
//	GET    /adapters/{name}   适配器详情（需 mcp.register）
//	PUT    /adapters/{name}   更新适配器（需 mcp.manage）
//	DELETE /adapters/{name}   删除适配器（需 mcp.manage）
//	GET    /tools             列出工具（需 mcp.register）
//	POST   /tools             注册工具（需 mcp.register）
//	GET    /tools/{name}      工具详情（需 mcp.register）
//	PUT    /tools/{name}      更新工具（需 mcp.manage）
//	DELETE /tools/{name}      删除工具（需 mcp.manage）
//	GET    /agents            列出智能体（需 mcp.register）
//	POST   /agents            注册智能体（需 mcp.register）
//	DELETE /agents/{id}       删除智能体（需 mcp.manage）
//	GET    /skills            列出技能（需 mcp.register）
//	POST   /skills            注册技能（需 mcp.register）
//	DELETE /skills/{id}       删除技能（需 mcp.manage）
//	GET    /keys              列出凭证（需 mcp.manage）
//	POST   /keys              签发凭证（需 mcp.manage；不可签出超出自身的权限）
//	POST   /keys/{id}/revoke  吊销凭证（需 mcp.manage）
//	POST   /keys/{id}/rotate  轮换凭证（需 mcp.manage；不可轮换更高权限的凭证）
//	GET    /approvals         列出审批（需 mcp.manage）
//	POST   /approvals         创建审批（需 mcp.manage）
//	POST   /approvals/{id}    裁决审批（approve/reject）（需 mcp.manage）
//	GET    /audit             审计查询（需 mcp.analyze）
//	GET    /audit/export      审计导出（JSONL）（需 mcp.analyze）
func (c *ControlPlane) Handler() http.Handler {
	mux := http.NewServeMux()
	c.mountUpstreamViews(mux)

	// 健康与只读视图。
	//
	// /health 含上游端点、熔断态等内部拓扑 ⇒ 需要 mcp.topology（比
	// mcp.analyze 更严的一位）；/healthz 是给探针用的公开自检（只回 "ok"，
	// 不泄露任何拓扑信息）。
	mux.HandleFunc("GET /health", c.scoped(ScopeTopology, c.handleHealth))
	mux.HandleFunc("GET /healthz", c.handleHealthz)

	// 统计与只读视图（需 mcp.analyze）。
	mux.HandleFunc("GET /routes", c.scoped(ScopeAnalyze, c.handleRoutes))
	mux.HandleFunc("GET /capabilities", c.scoped(ScopeAnalyze, c.handleCapabilities))
	mux.HandleFunc("GET /recommend", c.scoped(ScopeAnalyze, c.handleRecommend))
	mux.HandleFunc("GET /catalog", c.scoped(ScopeAnalyze, c.handleCatalog))
	mux.HandleFunc("GET /analysis", c.scoped(ScopeAnalyze, c.handleAnalysis))
	mux.HandleFunc("GET /stats", c.scoped(ScopeAnalyze, c.handleStats))

	// registry 联邦只读视图（ADR 2026-11-27 §4 D2b；需 mcp.analyze）。
	// 未启用联邦时 /registry/status 返回 {"enabled":false}，/registry/servers
	// 返回空清单——不 404，让看板可以无条件探测。
	mux.HandleFunc("GET /registry/status", c.scoped(ScopeAnalyze, c.handleRegistryStatus))
	mux.HandleFunc("GET /registry/servers", c.scoped(ScopeAnalyze, c.handleRegistryServers))

	// 注册面（需 mcp.register）：创建 + 查看。
	mux.HandleFunc("GET /adapters", c.scoped(ScopeRegister, c.handleListAdapters))
	mux.HandleFunc("POST /adapters", c.scoped(ScopeRegister, c.handleCreateAdapter))
	mux.HandleFunc("GET /adapters/{name}", c.scoped(ScopeRegister, c.handleGetAdapter))
	// 管理面（需 mcp.manage）：变更 + 删除。
	mux.HandleFunc("PUT /adapters/{name}", c.scoped(ScopeManage, c.handleUpdateAdapter))
	mux.HandleFunc("DELETE /adapters/{name}", c.scoped(ScopeManage, c.handleDeleteAdapter))

	mux.HandleFunc("GET /tools", c.scoped(ScopeRegister, c.handleListTools))
	mux.HandleFunc("POST /tools", c.scoped(ScopeRegister, c.handleCreateTool))
	mux.HandleFunc("GET /tools/{name}", c.scoped(ScopeRegister, c.handleGetTool))
	mux.HandleFunc("PUT /tools/{name}", c.scoped(ScopeManage, c.handleUpdateTool))
	mux.HandleFunc("DELETE /tools/{name}", c.scoped(ScopeManage, c.handleDeleteTool))

	mux.HandleFunc("GET /agents", c.scoped(ScopeRegister, c.handleListAgents))
	mux.HandleFunc("POST /agents", c.scoped(ScopeRegister, c.handleCreateAgent))
	mux.HandleFunc("DELETE /agents/{id}", c.scoped(ScopeManage, c.handleDeleteAgent))

	mux.HandleFunc("GET /skills", c.scoped(ScopeRegister, c.handleListSkills))
	mux.HandleFunc("POST /skills", c.scoped(ScopeRegister, c.handleCreateSkill))
	mux.HandleFunc("DELETE /skills/{id}", c.scoped(ScopeManage, c.handleDeleteSkill))

	// 凭证与审批（需 mcp.manage）。
	mux.HandleFunc("GET /keys", c.scoped(ScopeManage, c.handleListKeys))
	// 密钥引导面（D2/D3）：免认证面（受 IP/设备限流与幂等保护）或管理令牌面。
	mux.HandleFunc("POST /keys/apply", c.bootstrapOrAdmin(c.handleKeyApply))
	mux.HandleFunc("GET /keys/status/{id}", c.bootstrapOrAdmin(c.handleKeyStatus))
	mux.HandleFunc("POST /keys/claim", c.bootstrapOrAdmin(c.handleKeyClaim))
	mux.HandleFunc("POST /keys/requests/{id}/approve", c.scoped(ScopeManage, c.handleKeyApprove))
	mux.HandleFunc("POST /keys", c.scoped(ScopeManage, c.handleCreateKey))
	mux.HandleFunc("POST /keys/{id}/revoke", c.scoped(ScopeManage, c.handleRevokeKey))
	mux.HandleFunc("POST /keys/{id}/rotate", c.scoped(ScopeManage, c.handleRotateKey))

	mux.HandleFunc("GET /approvals", c.scoped(ScopeManage, c.handleListApprovals))
	mux.HandleFunc("POST /approvals", c.scoped(ScopeManage, c.handleCreateApproval))
	mux.HandleFunc("POST /approvals/{id}", c.scoped(ScopeManage, c.handleDecideApproval))

	// 审计与统计（需 mcp.analyze）。
	mux.HandleFunc("GET /audit", c.scoped(ScopeAnalyze, c.handleAudit))
	mux.HandleFunc("GET /audit/export", c.scoped(ScopeAnalyze, c.handleAuditExport))

	return mux
}

// bootstrapOrAdmin：引导面开启时免令牌，否则走管理令牌（或 mcp.admin 权限位）。
func (c *ControlPlane) bootstrapOrAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c.bootstrap != nil && c.bootstrap.cfg.Enabled {
			h(w, r)
			return
		}
		c.scoped(ScopeAdmin, h)(w, r)
	}
}

// ---------------------------------------------------------------------------
// 密钥引导面（D2/D3）
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleKeyApply(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	if c.bootstrap == nil {
		_ = httpx.WriteJSON(w, http.StatusServiceUnavailable, "application/json", map[string]any{
			"ok": false, "error": "bootstrap disabled",
		})
		return
	}
	var req ApplyRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil && err != io.EOF {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"ok": false, "error": "invalid JSON body",
		})
		return
	}
	result, status := c.bootstrap.Apply(r.Context(), req, ClientIP(r))
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", result.RetryAfterSeconds))
	}
	_ = httpx.WriteJSON(w, status, "application/json", result)
}

func (c *ControlPlane) handleKeyStatus(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	if c.bootstrap == nil {
		_ = httpx.WriteJSON(w, http.StatusServiceUnavailable, "application/json", map[string]any{
			"ok": false, "error": "bootstrap disabled",
		})
		return
	}
	body, status := c.bootstrap.Status(r.Context(), r.PathValue("id"), ClientIP(r))
	_ = httpx.WriteJSON(w, status, "application/json", body)
}

func (c *ControlPlane) handleKeyClaim(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	if c.bootstrap == nil {
		_ = httpx.WriteJSON(w, http.StatusServiceUnavailable, "application/json", map[string]any{
			"ok": false, "error": "bootstrap disabled",
		})
		return
	}
	var req struct {
		RequestID  string `json:"requestId"`
		ClaimToken string `json:"claimToken"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil && err != io.EOF {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"ok": false, "error": "invalid JSON body",
		})
		return
	}
	body, status := c.bootstrap.Claim(r.Context(), req.RequestID, req.ClaimToken, ClientIP(r))
	_ = httpx.WriteJSON(w, status, "application/json", body)
}

func (c *ControlPlane) handleKeyApprove(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	if c.bootstrap == nil {
		_ = httpx.WriteJSON(w, http.StatusServiceUnavailable, "application/json", map[string]any{
			"ok": false, "error": "bootstrap disabled",
		})
		return
	}
	body, status := c.bootstrap.approveApplicationFor(r.Context(), r.PathValue("id"), "", controlIdentity(r))
	_ = httpx.WriteJSON(w, status, "application/json", body)
}

// ---------------------------------------------------------------------------
// 健康与只读视图
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleHealth(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	adapters, err := c.gateway.store.ListAdapters(r.Context(), tenant)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	items := make([]map[string]any, 0, len(adapters))
	healthy := 0
	for _, a := range adapters {
		if id := controlIdentity(r); id != nil && !serviceVisible(&a, id) {
			continue
		}
		if id := controlIdentity(r); id != nil && !id.Admin && !keyAllowsAdapter(c.gateway.keyOf(id), a.Name) {
			continue
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：健康清单同属发现面，绑定禁用
		//   的适配器不应出现（否则「这个后端还活着」会被误当作可用）。
		if id := controlIdentity(r); id != nil && !id.Admin && !bindingEnabled(c.gateway.keyOf(id), a.Name) {
			continue
		}
		ok := a.Enabled
		if ok {
			healthy++
		}
		items = append(items, map[string]any{
			"name":       a.Name,
			"endpoint":   safeEndpoint(a.Endpoint),
			"enabled":    a.Enabled,
			"healthy":    ok,
			"circuit":    c.gateway.breaker.State(a.Name),
			"capability": a.Capability,
		})
	}
	uptime := c.gateway.UptimeSeconds()
	// ★ 刷新运行时长指标（口径见 mcp/metrics.go 的注释）：只声明不 Set ⇒
	//   它在 /metrics 上恒为 0 ⇒ 面板上是一条平的线。
	uptimeSeconds.Set(float64(uptime))
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"status":           "ok",
		"version":          Version,
		"uptime_seconds":   uptime,
		"adapters":         items,
		"adapters_total":   len(items),
		"adapters_healthy": healthy,
	})
}

func (c *ControlPlane) handleHealthz(w http.ResponseWriter, r *http.Request) {
	// ★ 探针端点也刷新运行时长指标：部署里被周期性打的是 /healthz（而不是
	//   需要管理令牌的 /health）⇒ 不在这里 Set 的话，指标值会停在最后一次
	//   /health 调用的时刻（甚至一直是构造时的初值 0）。
	uptimeSeconds.Set(float64(c.gateway.UptimeSeconds()))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (c *ControlPlane) handleRoutes(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	adapters, err := c.gateway.store.ListAdapters(r.Context(), tenant)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	tools, err := c.gateway.store.ListTools(r.Context(), tenant)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	routes := make([]map[string]any, 0, len(adapters))
	for _, a := range adapters {
		if id := controlIdentity(r); id != nil && !serviceVisible(&a, id) {
			continue
		}
		if id := controlIdentity(r); id != nil && !id.Admin && !keyAllowsAdapter(c.gateway.keyOf(id), a.Name) {
			continue
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：路由表也是发现面，绑定禁用
		//   的适配器不应出现在其中（与 tools/call、tools/list 同口径）。
		if id := controlIdentity(r); id != nil && !id.Admin && !bindingEnabled(c.gateway.keyOf(id), a.Name) {
			continue
		}
		route := map[string]any{
			"path":       "/mcp/adapters/" + a.Name + "/mcp",
			"adapter":    a.Name,
			"enabled":    a.Enabled,
			"capability": a.Capability,
		}
		if id := controlIdentity(r); id != nil && id.HasScope(ScopeTopology) {
			route["endpoint"] = safeEndpoint(a.Endpoint)
		}
		routes = append(routes, route)
	}
	toolList := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		adapter, err := c.gateway.adapterForTool(r.Context(), tenant, t)
		if err != nil {
			_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
			return
		}
		if adapter == nil || !adapter.Enabled {
			continue
		}
		id := controlIdentity(r)
		if id != nil && (!serviceVisible(adapter, id) || !id.Admin && !keyAllowsAdapter(c.gateway.keyOf(id), adapter.Name)) {
			continue
		}
		if id != nil && !id.Admin && !bindingEnabled(c.gateway.keyOf(id), adapter.Name) {
			continue
		}
		if id != nil && !id.Admin {
			if !toolVisible(&t, id) || !keyAllowsToolWithKernel(r.Context(), c.gateway.keyOf(id), t.Name) {
				continue
			}
		}
		toolList = append(toolList, map[string]any{
			"name":        t.Name,
			"raw_name":    t.RawName,
			"adapter":     t.Adapter,
			"enabled":     t.Enabled,
			"visibility":  string(t.Visibility),
			"sensitivity": string(t.Sensitivity),
			"group":       t.Group,
		})
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"data_plane": "/mcp",
		"routes":     routes,
		"tools":      toolList,
	})
}

func (c *ControlPlane) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"capabilities": c.gateway.capability.AllCapabilities(),
		"stats":        c.gateway.capability.CapabilityStats(),
		"mapping":      capabilityToTools,
	})
}

func (c *ControlPlane) handleRecommend(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	topK := 5
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"query":           query,
		"recommendations": c.gateway.capability.RecommendTools(query, topK),
	})
}

// handleCatalog returns a tenant-scoped, identity-filtered agent directory.
// The catalog DTO deliberately excludes upstream endpoint, headers, auth
// secrets, and service ACL lists even for management identities.
func (c *ControlPlane) handleCatalog(w http.ResponseWriter, r *http.Request) {
	id := controlIdentity(r)
	services, err := c.gateway.ServiceCatalog(r.Context(), id, c.tenantOf(r))
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			_ = httpx.WriteJSON(w, http.StatusUnauthorized, "application/json", map[string]any{"error": "unauthorized"})
			return
		}
		c.gateway.logger.Warn("mcp: catalog query failed", "error", err)
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": "catalog unavailable"})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"services": services,
		"count":    len(services),
	})
}

// handleAnalysis returns bounded, tenant-scoped usage and safety aggregates.
// The report is derived from the currently retained audit ring and states its
// source explicitly. Business keys are pinned to their authenticated tenant
// by auditTenant, while an administrator may select a tenant with X-Tenant-Id
// or the tenant query parameter.
func (c *ControlPlane) handleAnalysis(w http.ResponseWriter, r *http.Request) {
	filter, err := analysisFilterFromRequest(r, c.auditTenant(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	report := c.gateway.audit.Analyze(filter)
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", report)
}

func analysisFilterFromRequest(r *http.Request, tenant string) (AuditFilter, error) {
	q := r.URL.Query()
	filter := AuditFilter{
		TenantID:        tenant,
		UserID:          strings.TrimSpace(q.Get("user_id")),
		OrgID:           strings.TrimSpace(q.Get("org_id")),
		Department:      strings.TrimSpace(q.Get("department")),
		KeyID:           strings.TrimSpace(q.Get("key_id")),
		Tool:            strings.TrimSpace(q.Get("tool")),
		Adapter:         strings.TrimSpace(q.Get("adapter")),
		Kind:            strings.TrimSpace(q.Get("kind")),
		ApplicationCode: strings.TrimSpace(q.Get("application_code")),
		ClientProfile:   strings.TrimSpace(q.Get("client_profile")),
		WorkloadID:      strings.TrimSpace(q.Get("workload_id")),
		Team:            strings.TrimSpace(q.Get("team")),
		Capability:      strings.TrimSpace(q.Get("capability")),
		Work:            strings.TrimSpace(q.Get("work")),
		Outcome:         strings.TrimSpace(q.Get("outcome")),
	}
	if v := strings.TrimSpace(q.Get("sensitivity")); v != "" {
		filter.Sensitivity = Sensitivity(v)
		if !filter.Sensitivity.ValidSensitivity() {
			return AuditFilter{}, fmt.Errorf("invalid sensitivity %q", v)
		}
	}
	if v := strings.TrimSpace(q.Get("since")); v != "" {
		parsed, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return AuditFilter{}, fmt.Errorf("invalid since %q", v)
		}
		filter.Since = parsed
	}
	if v := strings.TrimSpace(q.Get("until")); v != "" {
		parsed, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return AuditFilter{}, fmt.Errorf("invalid until %q", v)
		}
		filter.Until = parsed
	}
	if !filter.Since.IsZero() && !filter.Until.IsZero() && filter.Until.Before(filter.Since) {
		return AuditFilter{}, errors.New("until must not be before since")
	}
	return filter, nil
}

// ---------------------------------------------------------------------------
// 指标快照（统计分析出口）
// ---------------------------------------------------------------------------

// mcpMetricPrefixes 是 MCP 网关指标族的命名前缀。
//
// ★ 只收前缀白名单：主网关的 /metrics 里还有大量其它子系统的族，不该混进
//
//	「MCP 网关的统计出口」里造成误读。
var mcpMetricPrefixes = []string{"mcp_gateway_", "tool_allow_", "bindings_"}

// mcpMetricExact 是「前缀会误伤」而单独点名的族。
//
// ★ `keys_*` 在主网关注册表里可能与其它子系统重名 ⇒ 只认 MCP 网关自己注册
//
//	的这五个（其余同前缀族不收）。
var mcpMetricExact = map[string]bool{
	"keys_apply_total":              true,
	"keys_apply_replay_total":       true,
	"keys_apply_rate_limited_total": true,
	"keys_claim_total":              true,
	"keys_status_total":             true,
}

// isMCPMetricFamily 报告指标族是否属于 MCP 网关。
func isMCPMetricFamily(name string) bool {
	if mcpMetricExact[name] {
		return true
	}
	for _, p := range mcpMetricPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// handleStats 输出 MCP 网关自身的指标快照（JSON）。
//
// ★ 为什么不是 /metrics：全局 /metrics 是 Prometheus 抓取面（属于运维网络
//
//	域，不在业务 key 的 scope 体系内）；这里是**给业务 key 用的**统计出口
//	⇒ 需要 mcp.analyze，且只返回 MCP 网关自己的指标族。
//
// handleRegistryStatus 联邦同步器状态（ADR §4 D2b）。未启用时 enabled=false。
func (c *ControlPlane) handleRegistryStatus(w http.ResponseWriter, r *http.Request) {
	st := c.gateway.RegistrySyncStatus()
	if st == nil {
		_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"enabled": false})
		return
	}
	view := *st
	view.Entries = c.registryEntriesFor(r, st.Entries)
	view.SnapshotCount = len(view.Entries)
	if id := controlIdentity(r); id != nil && !id.Admin {
		// Sync errors can include the configured registry URL, query parameters,
		// or transport details. Business analyze keys receive only the filtered
		// snapshot and a generic status, while administrators retain diagnostics.
		view.LastError = ""
		view.NextRetryAfter = time.Time{}
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", view)
}

// handleRegistryServers 联邦条目视图（ADR §4 D2b）。未启用时空清单。
func (c *ControlPlane) handleRegistryServers(w http.ResponseWriter, r *http.Request) {
	st := c.gateway.RegistrySyncStatus()
	if st == nil {
		_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"servers": []any{}, "count": 0, "enabled": false})
		return
	}
	entries := c.registryEntriesFor(r, st.Entries)
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"servers": entries,
		"count":   len(entries),
		"enabled": true,
	})
}

func (c *ControlPlane) registryEntriesFor(r *http.Request, entries []RegistryEntryView) []RegistryEntryView {
	id := controlIdentity(r)
	if id == nil || id.Admin {
		return append([]RegistryEntryView(nil), entries...)
	}
	filtered := make([]RegistryEntryView, 0, len(entries))
	for _, entry := range entries {
		// Registry snapshots are tenant-owned. Unknown/empty tenant entries
		// are not safe to expose to a business identity.
		if entry.TenantID != id.TenantID || entry.AdapterName == "" {
			continue
		}
		adapter, err := c.gateway.store.GetAdapter(r.Context(), id.TenantID, entry.AdapterName)
		if err != nil || adapter == nil || !serviceVisible(adapter, id) || !keyAllowsAdapter(c.gateway.keyOf(id), adapter.Name) {
			continue
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：registry 快照也是发现面 ⇒
		//   绑定禁用的适配器不得出现在服务端点清单里（与 tools/list 同口径）。
		if !bindingEnabled(c.gateway.keyOf(id), adapter.Name) {
			continue
		}
		if !id.HasScope(ScopeTopology) {
			entry.Endpoint = ""
		} else {
			entry.Endpoint = safeEndpoint(entry.Endpoint)
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func (c *ControlPlane) handleStats(w http.ResponseWriter, r *http.Request) {
	if id := controlIdentity(r); id != nil && !id.Admin {
		// The legacy Prometheus families have no tenant labels; exporting them
		// through a tenant key would expose other tenants' tools and traffic.
		_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
			"families": []any{}, "family_count": 0, "scope": "tenant_audit_only",
			"uptime_seconds": c.gateway.UptimeSeconds(),
			"audit":          c.gateway.audit.FilteredStats(AuditFilter{TenantID: id.TenantID}),
		})
		return
	}
	// ★ 抓取时刻求值的指标（mcp_gateway_uptime_seconds）先刷新再收集：
	//   否则快照里那份是上一次的读数（甚至压根没有该族）。
	c.gateway.RefreshUptimeMetric()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	out := make([]map[string]any, 0, len(families))
	for _, mf := range families {
		name := mf.GetName()
		if !isMCPMetricFamily(name) {
			continue
		}
		items := make([]map[string]any, 0, len(mf.GetMetric()))
		for _, m := range mf.GetMetric() {
			labels := map[string]string{}
			for _, lp := range m.GetLabel() {
				labels[lp.GetName()] = lp.GetValue()
			}
			items = append(items, map[string]any{
				"labels": labels,
				"value":  metricSampleValue(m, mf.GetType()),
			})
		}
		out = append(out, map[string]any{
			"name":    name,
			"type":    mf.GetType().String(),
			"help":    mf.GetHelp(),
			"metrics": items,
		})
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"families":       out,
		"family_count":   len(out),
		"uptime_seconds": int(c.gateway.UptimeSeconds()),
		"audit":          c.gateway.audit.FilteredStats(AuditFilter{TenantID: c.auditTenant(r)}),
	})
}

// metricSampleValue 取指标样本的标量值（直方图/摘要取样本数）。
//
// ★ 指标**类型**取自族（family），不是样本本身（dto.Metric 没有类型字段）。
func metricSampleValue(m *dto.Metric, kind dto.MetricType) float64 {
	switch kind {
	case dto.MetricType_COUNTER:
		return m.GetCounter().GetValue()
	case dto.MetricType_GAUGE:
		return m.GetGauge().GetValue()
	case dto.MetricType_HISTOGRAM:
		return float64(m.GetHistogram().GetSampleCount())
	case dto.MetricType_SUMMARY:
		return float64(m.GetSummary().GetSampleCount())
	default:
		return 0
	}
}

// ---------------------------------------------------------------------------
// 适配器
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleListAdapters(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	adapters, err := c.gateway.store.ListAdapters(r.Context(), tenant)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	id := controlIdentity(r)
	visible := make([]any, 0, len(adapters))
	for _, adapter := range adapters {
		if id != nil && !serviceVisible(&adapter, id) {
			continue
		}
		if id != nil && !id.Admin && !keyAllowsAdapter(c.gateway.keyOf(id), adapter.Name) {
			continue
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：绑定开关要与调用面同口径。
		//   此前控制面列表漏判 bindings ⇒ 被 key 显式禁用的适配器仍出现在
		//   「适配器」列表里（发现面与调用面口径不一致）。
		if id != nil && !id.Admin && !bindingEnabled(c.gateway.keyOf(id), adapter.Name) {
			continue
		}
		visible = append(visible, controlAdapterView(adapter, id))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"adapters": visible})
}

func (c *ControlPlane) handleCreateAdapter(w http.ResponseWriter, r *http.Request) {
	var in Adapter
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if in.Name == "" || in.Endpoint == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "name and endpoint are required",
		})
		return
	}
	if err := validateAdapterPolicy(in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if !c.bindControlTenant(w, r, &in.TenantID) {
		return
	}
	c.gateway.registrationMu.Lock()
	defer c.gateway.registrationMu.Unlock()
	existing, err := c.gateway.store.GetAdapter(r.Context(), in.TenantID, in.Name)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing != nil && !c.canReplaceRegistration(w, r, existing.TenantID) {
		return
	}
	now := c.gateway.now()
	in.CreatedAt = now
	in.UpdatedAt = now
	if in.ProtocolVersion == "" {
		in.ProtocolVersion = ProtocolVersion
	}
	if err := c.gateway.store.PutAdapter(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.invalidateToolCache(in.Name)
	c.gateway.audit.Record(AuditEvent{
		Kind:     AuditKindAdmin,
		Outcome:  OutcomeAllowed,
		TenantID: in.TenantID,
		Adapter:  in.Name,
		Reason:   "adapter_created",
	})
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", controlAdapterView(in, controlIdentity(r)))
}

func (c *ControlPlane) handleGetAdapter(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	adapter, err := c.gateway.store.GetAdapter(r.Context(), tenant, r.PathValue("name"))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if adapter == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	if id := controlIdentity(r); id != nil {
		if !serviceVisible(adapter, id) || (!id.Admin && !keyAllowsAdapter(c.gateway.keyOf(id), adapter.Name)) {
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
			return
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：单资源查询也是发现面。此前
		//   `GET /adapters/{name}` 只判可见性与适配器允许表，漏判 bindings
		//   ⇒ 被 key 显式禁用的适配器仍可被逐个探测出来（实测 200 + 完整
		//   适配器元数据）。列表面已收口，单资源面必须同口径。
		if !id.Admin && !bindingEnabled(c.gateway.keyOf(id), adapter.Name) {
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
			return
		}
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", controlAdapterView(*adapter, controlIdentity(r)))
}

// controlAdapterView keeps registration identities from receiving upstream
// routing credentials. Endpoint visibility requires the stricter topology
// scope, while static forwarding headers are reserved for the management
// token because they may contain credentials even when AuthSecret is empty.
func controlAdapterView(adapter Adapter, id *Identity) any {
	if id == nil || id.Admin {
		return adapter
	}
	view := map[string]any{
		"name":               adapter.Name,
		"tenant_id":          adapter.TenantID,
		"display_name":       adapter.DisplayName,
		"description":        adapter.Description,
		"instructions":       adapter.Instructions,
		"use_cases":          adapter.UseCases,
		"tags":               adapter.Tags,
		"work":               adapter.Work,
		"protocol_version":   adapter.ProtocolVersion,
		"auth_mode":          adapter.AuthMode,
		"labels":             adapter.Labels,
		"manual":             adapter.Manual,
		"capability":         adapter.Capability,
		"visibility":         adapter.Visibility,
		"teams":              adapter.Teams,
		"org_id":             adapter.OrgID,
		"sensitivity":        adapter.Sensitivity,
		"enabled":            adapter.Enabled,
		"timeout_ms":         adapter.TimeoutMS,
		"max_concurrent":     adapter.MaxConcurrent,
		"rate_limit_per_min": adapter.RateLimitPerMin,
		"created_at":         adapter.CreatedAt,
		"updated_at":         adapter.UpdatedAt,
	}
	if id.HasScope(ScopeTopology) {
		view["endpoint"] = safeEndpoint(adapter.Endpoint)
	}
	return view
}

// safeEndpoint is used only for human/agent-facing control responses. Query
// strings and URL userinfo are common places for bearer tokens and API keys,
// so topology views intentionally keep only the scheme, host and path.
func safeEndpoint(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func validateAdapterPolicy(adapter Adapter) error {
	if adapter.Visibility != "" && !adapter.Visibility.ValidVisibility() {
		return fmt.Errorf("visibility must be one of private/team/public")
	}
	if adapter.Sensitivity != "" && !adapter.Sensitivity.ValidSensitivity() {
		return fmt.Errorf("sensitivity must be one of read/write/high")
	}
	return nil
}

func (c *ControlPlane) handleUpdateAdapter(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	name := r.PathValue("name")
	existing, err := c.gateway.store.GetAdapter(r.Context(), tenant, name)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if existing == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	if existing.managed {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{"error": "managed connection"})
		return
	}
	var in Adapter
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	in.Name = name
	in.TenantID = existing.TenantID
	in.CreatedAt = existing.CreatedAt
	in.UpdatedAt = c.gateway.now()
	if in.ProviderName == "" {
		in.ProviderName = existing.ProviderName
	}
	if in.AuthSecret == "" {
		in.AuthSecret = existing.AuthSecret
	}
	if err := validateAdapterPolicy(in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if err := c.gateway.store.PutAdapter(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.invalidateToolCache(name)
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", controlAdapterView(in, controlIdentity(r)))
}

func (c *ControlPlane) handleDeleteAdapter(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	name := r.PathValue("name")
	existing, err := c.gateway.store.GetAdapter(r.Context(), tenant, name)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing != nil && !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	if existing != nil {
		tenant = existing.TenantID
	}
	if err := c.gateway.store.DeleteAdapter(r.Context(), tenant, name); err != nil {
		if errors.Is(err, ErrConflict) {
			_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{"error": "managed connection"})
			return
		}
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.invalidateToolCache(name)
	c.gateway.audit.Record(AuditEvent{
		Kind:     AuditKindAdmin,
		Outcome:  OutcomeAllowed,
		TenantID: tenant,
		Adapter:  name,
		Reason:   "adapter_deleted",
	})
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleListTools(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	tools, err := c.gateway.store.ListTools(r.Context(), tenant)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	id := controlIdentity(r)
	visible := make([]Tool, 0, len(tools))
	for _, tool := range tools {
		if id == nil || id.Admin {
			visible = append(visible, tool)
			continue
		}
		adapter, err := c.gateway.adapterForTool(r.Context(), tenant, tool)
		if err != nil {
			_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
			return
		}
		if adapter == nil || !serviceVisible(adapter, id) || !keyAllowsAdapter(c.gateway.keyOf(id), adapter.Name) ||
			!bindingEnabled(c.gateway.keyOf(id), adapter.Name) ||
			!tool.Enabled || !toolVisible(&tool, id) || !keyAllowsToolWithKernel(r.Context(), c.gateway.keyOf(id), tool.Name) {
			continue
		}
		visible = append(visible, tool)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"tools": visible})
}

func (c *ControlPlane) handleCreateTool(w http.ResponseWriter, r *http.Request) {
	var in Tool
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if in.Name == "" || in.Adapter == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "name and adapter are required",
		})
		return
	}
	if !c.bindControlTenant(w, r, &in.TenantID) {
		return
	}
	c.gateway.registrationMu.Lock()
	defer c.gateway.registrationMu.Unlock()
	existing, err := c.gateway.store.GetTool(r.Context(), in.TenantID, in.Name)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing != nil && !c.canReplaceRegistration(w, r, existing.TenantID) {
		return
	}
	if in.Visibility == "" {
		in.Visibility = VisibilityPublic
	}
	if !in.Visibility.ValidVisibility() {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "visibility must be one of private/team/public",
		})
		return
	}
	if in.Sensitivity == "" {
		in.Sensitivity = SensitivityRead
	}
	if !in.Sensitivity.ValidSensitivity() {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "sensitivity must be one of read/write/high",
		})
		return
	}
	now := c.gateway.now()
	in.CreatedAt = now
	in.UpdatedAt = now
	if err := c.gateway.store.PutTool(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.registerCatalogTool(&in)
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", in)
}

func (c *ControlPlane) handleGetTool(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	tool, err := c.gateway.store.GetTool(r.Context(), tenant, r.PathValue("name"))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if tool == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "tool not found"})
		return
	}
	if id := controlIdentity(r); id != nil && !id.Admin {
		adapter, err := c.gateway.adapterForTool(r.Context(), tenant, *tool)
		if err != nil {
			_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
			return
		}
		if adapter == nil || !serviceVisible(adapter, id) || !keyAllowsAdapter(c.gateway.keyOf(id), adapter.Name) ||
			!bindingEnabled(c.gateway.keyOf(id), adapter.Name) ||
			!tool.Enabled || !toolVisible(tool, id) || !keyAllowsToolWithKernel(r.Context(), c.gateway.keyOf(id), tool.Name) {
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "tool not found"})
			return
		}
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", tool)
}

func (c *ControlPlane) handleUpdateTool(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	name := r.PathValue("name")
	existing, err := c.gateway.store.GetTool(r.Context(), tenant, name)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if existing == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "tool not found"})
		return
	}
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	var in Tool
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	in.Name = name
	in.TenantID = existing.TenantID
	in.Adapter = existing.Adapter
	in.CreatedAt = existing.CreatedAt
	in.UpdatedAt = c.gateway.now()
	if err := c.gateway.store.PutTool(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.registerCatalogTool(&in)
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", in)
}

func (c *ControlPlane) handleDeleteTool(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	name := r.PathValue("name")
	existing, err := c.gateway.store.GetTool(r.Context(), tenant, name)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing != nil && !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	if existing != nil {
		tenant = existing.TenantID
	}
	if err := c.gateway.store.DeleteTool(r.Context(), tenant, name); err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.catalogMu.Lock()
	delete(c.gateway.catalog, name)
	c.gateway.catalogMu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// 智能体与技能
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleListAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := c.gateway.store.ListAgents(r.Context(), c.tenantOf(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"agents": agents})
}

func (c *ControlPlane) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var in Agent
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if in.Name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "name is required"})
		return
	}
	if !c.bindControlTenant(w, r, &in.TenantID) {
		return
	}
	now := c.gateway.now()
	in.ID = fmt.Sprintf("agent_%d", now.UnixNano())
	in.CreatedAt = now
	in.UpdatedAt = now
	if err := c.gateway.store.PutAgent(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", in)
}

func (c *ControlPlane) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	existing, err := c.gateway.store.GetAgent(r.Context(), c.tenantOf(r), r.PathValue("id"))
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	if err := c.gateway.store.DeleteAgent(r.Context(), c.tenantOf(r), r.PathValue("id")); err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ControlPlane) handleListSkills(w http.ResponseWriter, r *http.Request) {
	skills, err := c.gateway.store.ListSkills(r.Context(), c.tenantOf(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"skills": skills})
}

func (c *ControlPlane) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	var in Skill
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if in.Name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "name is required"})
		return
	}
	if !c.bindControlTenant(w, r, &in.TenantID) {
		return
	}
	now := c.gateway.now()
	in.ID = fmt.Sprintf("skill_%d", now.UnixNano())
	in.CreatedAt = now
	in.UpdatedAt = now
	if err := c.gateway.store.PutSkill(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", in)
}

func (c *ControlPlane) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	existing, err := c.gateway.store.GetSkill(r.Context(), c.tenantOf(r), r.PathValue("id"))
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	if err := c.gateway.store.DeleteSkill(r.Context(), c.tenantOf(r), r.PathValue("id")); err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// 凭证
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleListKeys(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	keys, err := c.gateway.store.ListKeys(r.Context(), c.tenantOf(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	// 列表不暴露哈希与明文。
	for i := range keys {
		keys[i].Hash = ""
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"keys": keys})
}

func (c *ControlPlane) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	var spec KeySpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if spec.TenantID == "" {
		spec.TenantID = c.tenantOf(r)
	}
	// ★ 权限放大防护：业务 key 签发的凭证**不得超出签发者自身权限**。
	//   管理令牌不受限（超集）；业务 key 逐个 scope 校验（含省略 scopes 时
	//   的既有默认档 [mcp.read, mcp.execute]）。
	if issuer := controlIdentity(r); issuer != nil && !issuer.Admin {
		if spec.TenantID != issuer.TenantID {
			c.writeTenantMismatch(w, issuer.TenantID)
			return
		}
		if exceeded, err := delegateScopesOK(issuer, spec.Scopes); err != nil {
			_ = httpx.WriteJSON(w, http.StatusForbidden, "application/json", map[string]any{
				"error":          "forbidden",
				"reason":         "scope_escalation",
				"exceeded_scope": exceeded,
				"granted_scopes": issuer.Scopes,
			})
			c.gateway.audit.Record(AuditEvent{
				Kind:     AuditKindAuthz,
				Outcome:  OutcomeDenied,
				TenantID: issuer.TenantID,
				KeyID:    issuer.KeyID,
				Reason:   "scope_escalation",
				Detail:   map[string]any{"exceeded_scope": exceeded, "granted_scopes": issuer.Scopes},
			})
			return
		}
		if !delegationWithinIssuer(issuer, spec) {
			c.writeForbidden(w, issuer, ScopeManage, issuer.Scopes, "delegation_escalation")
			return
		}
	}
	key, secret, err := c.gateway.IssueKey(r.Context(), spec)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", map[string]any{
		"key":    key,
		"secret": secret,
		"note":   "secret is returned once and never stored in plaintext",
	})
}

func (c *ControlPlane) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	if err := c.gateway.RevokeKey(r.Context(), c.tenantOf(r), r.PathValue("id")); err != nil {
		status := StatusError(err)
		_ = httpx.WriteJSON(w, status, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"status": "revoked"})
}

func (c *ControlPlane) handleRotateKey(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	// ★ 轮换会返回**新 key 的明文** ⇒ 若目标 key 的权限高于轮换者，轮换者
	//   等于拿到了一把更 powerful 的凭证 ⇒ 业务 key 只能轮换「不超出自身
	//   权限」的凭证（权限放大防护）。
	if issuer := controlIdentity(r); issuer != nil && !issuer.Admin {
		target, err := c.gateway.store.GetKey(r.Context(), c.tenantOf(r), r.PathValue("id"))
		if err != nil {
			_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
			return
		}
		if target == nil {
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "key not found"})
			return
		}
		if !keyScopesWithinIssuer(issuer, target) || !delegationWithinIssuer(issuer, keySpecOf(target)) {
			_ = httpx.WriteJSON(w, http.StatusForbidden, "application/json", map[string]any{
				"error":          "forbidden",
				"reason":         "scope_escalation",
				"granted_scopes": issuer.Scopes,
				"target_scopes":  target.Scopes,
			})
			c.gateway.audit.Record(AuditEvent{
				Kind:     AuditKindAuthz,
				Outcome:  OutcomeDenied,
				TenantID: issuer.TenantID,
				KeyID:    issuer.KeyID,
				Reason:   "scope_escalation",
				Detail:   map[string]any{"target_key_id": target.ID, "target_scopes": target.Scopes},
			})
			return
		}
	}
	key, secret, err := c.gateway.RotateKey(r.Context(), c.tenantOf(r), r.PathValue("id"))
	if err != nil {
		status := StatusError(err)
		_ = httpx.WriteJSON(w, status, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"key":    key,
		"secret": secret,
		"note":   "old credential revoked; new secret is returned once",
	})
}

// ---------------------------------------------------------------------------
// 审批
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	approvals, err := c.gateway.store.ListApprovals(r.Context(), c.tenantOf(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"approvals": approvals})
}

func (c *ControlPlane) handleCreateApproval(w http.ResponseWriter, r *http.Request) {
	var in Approval
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if in.Tool == "" {
		// ★ 2026-12-26（第三轮批判式审计轮 R3-18）★：**审批创建被拒 ⇒ 也要落审计**。
		//
		//	修复前：审批**创建成功**有审计事件（R-F6），但**创建被拒**
		//	（400）**一条审计都不落** ⇒ 「有人尝试用通配/空工具名申请
		//	万能审批」在审计环里**查无此记录** ⇒ 被拒的攻击尝试不可复盘。
		//
		//	实测 PROBE4-2：通配审批创建被拒（400）时
		//	auditBefore=1 → auditAfter=1 ⇒ **拒绝事件零审计**。
		c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), AuditEvent{
			Kind:    AuditKindAuthz,
			Outcome: OutcomeDenied,
			Reason:  "approval_create_rejected",
			Detail:  map[string]any{"requested_tool": in.Tool, "reject_reason": "tool_required"},
		}))
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "tool is required"})
		return
	}
	if !c.bindControlTenant(w, r, &in.TenantID) {
		return
	}
	now := c.gateway.now()
	in.ID = fmt.Sprintf("apr_%d", now.UnixNano())
	in.Status = ApprovalPending
	in.CreatedAt = now
	// ★ 2026-12-25（第二轮批判式审计轮 R-F6b）★：**申请人由服务端推导**，
	//	不再接受请求体里的 `requester`。
	//
	//	修复前：`Approval.Requester` 直接来自请求体 ⇒ 调用方可自填
	//	（实测：置空即可让**任意**主体使用该审批 —— PROBE-L：
	//	`user-b` 拿着 `requester=""` 的审批成功调用了高敏工具）。
	//
	//	修法：**申请人由服务端按调用者身份推导**：
	//	· 业务 key ⇒ `requester` = 该 key 的**主体标识**
	//	  （`approvalPrincipal`，见下）⇒ 请求体里的 requester **被忽略**
	//	  （不能替别人申请、也不能申请成「无人」）。
	//	· 管理令牌 ⇒ `requester` = **请求体给的值**（可为空 = 租户通用批）
	//	  ⇒ 管理员仍能「代某主体申请/批准」（既有工作流需要）。
	//
	//	★ 关键细节：业务 key 的主体标识**不能退化成空串** ——
	//	  空 requester 的审批只能由**管理令牌**使用（见 `checkApproval`），
	//	  若一把**没有 UserID** 的业务 key 能创建它，就等于自己造了一把
	//	  租户通用审批 ⇒ 自我放行 ⇒ 前面的自批禁令也会被绕过。
	//	⇒ 无 UserID 时回退到 **KeyID**（仍是该 key 专属）。
	if id := controlIdentity(r); id != nil && !id.Admin {
		in.Requester = approvalPrincipal(id)
	}
	// ★ 2026-12-26（第三轮批判式审计轮 R3-1）★：**审批必须绑定到具体工具**。
	//
	//	修复前：R-F6 只堵了 `Tool == ""` ⇒ 但 `Tool = "*"`（或
	//	`memora__*`）仍是**通配** ⇒ 一条 `Tool="*"` 的审批放行了
	//	**任意**高敏工具（实测 PROBE-R3-1：status=200）⇒ 与 R-F6
	//	想堵的「万能审批」是同一个洞，只是换了写法。
	//
	//	★ 为什么不能沿用「工具允许表」那套通配语义：
	//	  `AllowedTools` 的通配是**运维配置面**的既有契约（见
	//	  `mcp/policy.go#matchPattern` 的 `memora__*` 前缀匹配、
	//	  `control_delegation_boundaries_test.go` 的既有断言）；
	//	  而审批是**运行时放行凭据** ⇒ 一条通配审批 = 永久万能钥匙
	//	  ⇒ 与「一次授权、一次工具」的语义相反。
	//
	//	修法：审批的 `Tool` 必须是**精确工具名**（不允许通配）。
	//	  创建时拒绝通配形态 ⇒ 存量通配审批在使用侧也拒绝
	//	  （fail-closed ⇒ 宁可要人重新申请，也不能让万能钥匙继续生效）。
	if !approvalToolIsExact(in.Tool) {
		// ★ 2026-12-26（第三轮批判式审计轮 R3-18）★：拒绝也留审计。
		//
		//	实测 PROBE4-2：通配审批创建被拒（400）时 audit 环**零增量**
		//	⇒ 「尝试申请万能审批」被静默吞掉 ⇒ 与 R3-17 同族。
		c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), AuditEvent{
			Kind:    AuditKindAuthz,
			Outcome: OutcomeDenied,
			Tool:    in.Tool,
			Reason:  "approval_create_rejected",
			Detail:  map[string]any{"requested_tool": in.Tool, "reject_reason": "wildcard_tool_not_allowed"},
		}))
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "tool must be an exact tool name (wildcard approval grants are not allowed)",
		})
		return
	}
	if err := c.gateway.store.PutApproval(r.Context(), in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	// ★ 2026-12-25（A-4）★：审批**创建**留审计事件。
	//
	//	此前审批创建/裁决**零审计**（实测 PROBE-O：auditBefore=0 →
	//	auditAfter=0）⇒ 审批是**高敏工具的唯一放行凭据**，而它的
	//	「谁申请、谁批的」在审计环里**查无此记录** ⇒ 事后无法复盘
	//	「这次高敏调用是被谁授权的」。
	c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), AuditEvent{
		Kind:     AuditKindAdmin,
		Outcome:  OutcomeAllowed,
		TenantID: in.TenantID,
		Tool:     in.Tool,
		Reason:   "approval_created",
		Detail: map[string]any{
			"approval_id": in.ID,
			"requester":   in.Requester,
			"status":      in.Status,
		},
	}))
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", in)
}

// approvalPrincipal 取调用者的审批主体标识。
//
// ★ 管理令牌（Admin）⇒ 空串：全局运维身份，可为任意主体代批。
//
//	空串的审批是「租户内通用凭据」⇒ 只能由管理令牌创建
//	（业务 key 永远拿不到空串 ⇒ 无法自造通用审批）。
//
// ★ 业务 key ⇒ UserID 优先；无 UserID 时回退 KeyID
//
//	（保证主体标识**非空** ⇒ 审批始终绑定到具体主体）。
func approvalPrincipal(id *Identity) string {
	if id == nil || id.Admin {
		return ""
	}
	if id.UserID != "" {
		return id.UserID
	}
	return id.KeyID
}

// approvalToolIsExact 判定审批的工具名是否为**精确名**（非通配）。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-1）★：
//
//	审批是**运行时放行凭据** ⇒ 一条 `Tool="*"` 的审批 = 永久万能钥匙
//	⇒ 与「一次授权、一次工具」的语义相反。
//
//	★ 与「工具允许表」的口径**刻意不同**：`AllowedTools` 的通配是
//	  **运维配置面**的既有契约（`memora__*` 前缀匹配，见
//	  `mcp/policy.go#matchPattern`）⇒ 保留；审批侧收紧为精确名。
//
//	判据：空串 ⇒ 不精确；含 `*` ⇒ 通配 ⇒ 不精确；其余 ⇒ 精确。
//	（`matchPattern` 只支持 `*` 与「前缀*」两种通配形态 ⇒ 含 `*`
//	  即等价于「可覆盖多工具」。）
func approvalToolIsExact(tool string) bool {
	tool = strings.TrimSpace(tool)
	if tool == "" {
		return false
	}
	return !strings.Contains(tool, "*")
}

// controlScopes 取控制面请求者的能力位（用于写禁止响应）。
func controlScopes(r *http.Request) []string {
	if id := controlIdentity(r); id != nil {
		return id.Scopes
	}
	return nil
}

func (c *ControlPlane) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	approval, err := c.gateway.store.GetApproval(r.Context(), id)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if approval == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "approval not found"})
		return
	}
	if !c.controlOwnerOK(w, r, approval.TenantID) {
		return
	}
	var in struct {
		Decision  string     `json:"decision"`
		DecidedBy string     `json:"decided_by"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	switch in.Decision {
	case ApprovalApproved, ApprovalRejected:
	default:
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "decision must be approved or rejected",
		})
		return
	}
	// ★ 2026-12-26（第三轮批判式审计轮 R3-3）★：**状态机闸**。
	//
	//	修复前：只校验 `in.Decision` 的取值 ⇒ 一条**已裁决**的审批
	//	（approved/rejected）可以被**再次裁决**（实测 PROBE-R3-3：
	//	已 approved 的审批被改成 rejected，status=200）⇒
	//	「谁批的、批成什么」这条链在审计环里**可被反复覆写**。
	//
	//	修法：只允许 `pending` 的审批被裁决 ⇒ 已裁决的审批**不可改判**
	//	  （改判要重新申请一条新的审批 ⇒ 审计链上留下新的一条，
	//	  而不是把旧的那条悄悄改掉）。
	if approval.Status != ApprovalPending {
		c.writeForbidden(w, controlIdentity(r), ScopeManage, controlScopes(r), "approval_already_decided")
		return
	}
	now := c.gateway.now()
	approval.Status = in.Decision
	approval.DecidedAt = &now
	// ★ 2026-12-25（R-F6c）★：**裁决人由服务端推导**，不接受请求体里的
	//	`decided_by`（实测：PROBE-K 里请求体填 `"someone-else-entirely"`
	//	就被原样落库 ⇒ 审计里的「谁批的」可被任意伪造）。
	//
	//	修法：管理令牌 ⇒ `decided_by` 记为 `admin`（全局运维身份）；
	//	业务 key ⇒ 记为该 key 的**主体标识**。
	//
	//	★ 口径统一（R-F6f）：主体标识一律走 `approvalPrincipal(id)`
	//	  （UserID 优先、无 UserID 回退 KeyID）⇒ 与「申请人」侧、
	//	  与 `checkApproval` 的主体比对**同一个函数**。
	//	  此前裁决人记的是裸 `id.UserID` ⇒ 一把**没有 UserID** 的业务
	//	  key 裁决后 `decided_by` 落成**空串** ⇒ 审计里「谁批的」丢失
	//	  （实测 PROBE-C2：requester=<keyID> 但 decided_by=""）。
	if id := controlIdentity(r); id != nil && !id.Admin {
		approval.DecidedBy = approvalPrincipal(id)
	} else {
		approval.DecidedBy = "admin"
	}
	// ★ 2026-12-25（R-F6d）★：**自批禁令**。
	//
	//	修复前：一把只持有 `mcp.manage` + `mcp.execute` 的**业务 key**
	//	可以：① 自建审批（请求体 `requester` 留空）⇒ ② 自批
	//	（`decided_by` 随便填）⇒ ③ 用该审批调用**高敏工具**
	//	（实测 PROBE-M：status=200，高敏工具被成功调用）
	//	⇒ **审批闸被业务 key 自我放行**，高敏工具形同无闸。
	//
	//	修法：**审批申请人 ≠ 裁决人**。业务 key 不得裁决自己申请的审批
	//	（`approval.Requester == 裁决人` ⇒ 403 `self_approval_denied`）。
	//	管理令牌不受此限（全局运维身份可为任意主体代批）。
	if id := controlIdentity(r); id != nil && !id.Admin {
		requester := approval.Requester
		principal := approvalPrincipal(id)
		// 申请人未知（历史审批）或与裁决人同主体 ⇒ 拒绝。
		//
		// ★ `requester == ""` 的历史审批无法证明「申请人 ≠ 裁决人」
		//   ⇒ 业务 key 一律不得裁决（fail-closed 方向）。
		if requester == "" || requester == principal {
			c.writeForbidden(w, id, ScopeManage, id.Scopes, "self_approval_denied")
			return
		}
	}
	// ★ 2026-12-26（第三轮批判式审计轮 R3-2）★：**过期时间不被清空**。
	//
	//	修复前：`approval.ExpiresAt = in.ExpiresAt` **无条件覆盖**
	//	⇒ 请求体不带 `expires_at` ⇒ nil ⇒ 一条**已过期**的审批
	//	在被裁决后**过期时间被清空** ⇒ 变成**永不过期**的凭据
	//	（实测 PROBE-R3-2：裁决后 ExpiresAt=nil）。
	//
	//	修法：
	//	· 请求体**显式给了** `expires_at` ⇒ 用它（裁决人有权设定到期）。
	//	· 请求体**没给** ⇒ **保留原值**（不因「裁决」这一动作延长凭据寿命）。
	//	  仍为 nil（原本就是永不过期）⇒ 保持 nil ⇒ 既有限行为不变。
	if in.ExpiresAt != nil {
		approval.ExpiresAt = in.ExpiresAt
	}
	if err := c.gateway.store.PutApproval(r.Context(), *approval); err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	// ★ 2026-12-25（A-4）★：审批**裁决**留审计事件（含裁决人）。
	c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), AuditEvent{
		Kind:     AuditKindAdmin,
		Outcome:  OutcomeAllowed,
		TenantID: approval.TenantID,
		Tool:     approval.Tool,
		Reason:   "approval_" + approval.Status,
		Detail: map[string]any{
			"approval_id": approval.ID,
			"decided_by":  approval.DecidedBy,
			"requester":   approval.Requester,
		},
	}))
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", approval)
}

// ---------------------------------------------------------------------------
// 审计
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := AuditFilter{
		TenantID: c.auditTenant(r),
		UserID:   q.Get("user_id"),
		KeyID:    q.Get("key_id"),
		Tool:     q.Get("tool"),
		Adapter:  q.Get("adapter"),
		Kind:     q.Get("kind"),
		Outcome:  q.Get("outcome"),
		Limit:    100,
	}
	if v := q.Get("limit"); v != "" {
		if n, err := parseInt(v); err == nil && n > 0 && n <= 1000 {
			filter.Limit = n
		}
	}
	events := c.gateway.audit.Query(filter)
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"events": events,
		"stats":  c.gateway.audit.FilteredStats(filter),
	})
}

func (c *ControlPlane) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	bw := bufio.NewWriter(w)
	defer func() { _ = bw.Flush() }()
	if _, err := c.gateway.audit.ExportFilteredJSONL(bw, AuditFilter{TenantID: c.auditTenant(r)}); err != nil {
		c.gateway.logger.Warn("mcp: audit export failed", "error", err)
	}
}

func parseInt(s string) (int, error) {
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err != nil {
		return 0, err
	}
	return n, nil
}

// localKeyManagementAllowed prevents a configured host verifier from being
// undermined by issuing MCP-local keys that the authoritative verifier will
// never accept. Standalone mcp-gateway deployments without a shared verifier
// retain the existing local key lifecycle.
func (c *ControlPlane) localKeyManagementAllowed(w http.ResponseWriter) bool {
	if c != nil && c.gateway != nil && c.gateway.sharedCredentialVerifier() != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{
			"error": "local MCP key management is disabled when the shared API-key verifier is configured",
		})
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// 网关辅助
// ---------------------------------------------------------------------------

// invalidateToolCache 让某个适配器的工具清单缓存失效。
func (g *Gateway) invalidateToolCache(adapter string) {
	g.toolCacheMu.Lock()
	defer g.toolCacheMu.Unlock()
	for key := range g.toolCache {
		if key.adapter == adapter {
			delete(g.toolCache, key)
		}
	}
}

// registerCatalogTool 把工具登记进内存目录（授权时读取）。
func (g *Gateway) registerCatalogTool(t *Tool) {
	if t == nil {
		return
	}
	g.catalogMu.Lock()
	defer g.catalogMu.Unlock()
	cp := *t
	g.catalog[t.Name] = &cp
}

// LoadCatalog 从注册面加载工具目录（启动时调用）。
func (g *Gateway) LoadCatalog(ctx context.Context, tenantID string) error {
	tools, err := g.store.ListTools(ctx, tenantID)
	if err != nil {
		return err
	}
	g.catalogMu.Lock()
	defer g.catalogMu.Unlock()
	g.catalog = map[string]*Tool{}
	for i := range tools {
		cp := tools[i]
		g.catalog[cp.Name] = &cp
	}
	return nil
}

// SortedAdapters 返回按名排序的适配器列表（面板用）。
func SortedAdapters(adapters []Adapter) []Adapter {
	out := make([]Adapter, len(adapters))
	copy(out, adapters)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
