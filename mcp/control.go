package mcp

import (
	"bufio"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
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

	// probeMu 保护最近一次主动健康探测结果（按 tenant + adapter 名索引）。
	// 2027-01-02 审计 P0-2/P0-3：/health 过去把「启用」当作「健康」，
	// 且探测结果只进审计不落状态；这里保存轻量内存快照供 /health 消费。
	probeMu     sync.Mutex
	probeStates map[string]AdapterProbeState
}

// maxAdapterProbeHistory 是每个适配器保留的最近主动探测记录条数上限（时间线）。
// 超出后按最旧优先淘汰（环形窗口），避免探测历史无限增长。
const maxAdapterProbeHistory = 20

// AdapterProbeState 是单个适配器最近一次主动探测的结果快照。
//
// 2027-01-02 起经 Store 持久化（文件存储模式下重启后仍可读回 /health）；
// 快照带 JSON 标签以便随 MCP store 文件落盘。
type AdapterProbeState struct {
	OK         bool      `json:"ok"`
	StatusCode int       `json:"status_code,omitempty"`
	LatencyMs  int64     `json:"latency_ms,omitempty"`
	ErrorKind  string    `json:"error_kind,omitempty"`
	Error      string    `json:"error,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}

// probeStateTTL 是一次主动探测结论的有效期（2027-01-02 审计 F-02）。
//
// 主动探测只在管理员显式触发时发生，仓库内没有后台探测器
// （grep：mcp/ 与 cmd/gateway/ 内只有手动触发的 handleAdapterHealthCheck）
// ⇒ 结论会无限期停留在 /health 上。超过该窗口后快照退场：健康口径退回
// passive（启用且未熔断），并显式标注 stale 与 age_seconds，避免
// "很久以前的一次失败"被当成当下事实把适配器永久钉在 unhealthy。
const probeStateTTL = 10 * time.Minute

const probeStateKeySep = "\x00"

func probeStateKey(tenant, name string) string { return tenant + probeStateKeySep + name }

func (c *ControlPlane) recordProbeState(tenant, name string, result adapterHealthCheckResult) {
	if c == nil || tenant == "" || name == "" {
		return
	}
	now := time.Now().UTC()
	st := AdapterProbeState{
		OK:         result.OK,
		StatusCode: result.StatusCode,
		LatencyMs:  result.LatencyMs,
		ErrorKind:  result.ErrorKind,
		Error:      result.Error,
		CheckedAt:  now,
	}
	c.probeMu.Lock()
	if c.probeStates == nil {
		c.probeStates = map[string]AdapterProbeState{}
	}
	// 过期快照清理：探测是低频动作，一次全量扫描成本可忽略，但保证
	// map 不会随 tenant×adapter 组合无限增长。
	for k, v := range c.probeStates {
		if now.Sub(v.CheckedAt) > probeStateTTL {
			delete(c.probeStates, k)
		}
	}
	c.probeStates[probeStateKey(tenant, name)] = st
	c.probeMu.Unlock()

	// 落盘在 probeMu 锁外：批量探测并发 4，fileStore 落盘是临时文件 +
	// fsync + rename，持锁写盘会把并发探测串行到 fsync 上。失败仅告警，
	// 内存快照仍然生效（持久化是增强，不是健康判据的前置条件）。
	if c.gateway != nil && c.gateway.store != nil {
		if err := c.gateway.store.PutAdapterProbeState(context.Background(), tenant, name, st); err != nil {
			slog.Warn("mcp: persist adapter probe state failed", "tenant", tenant, "adapter", name, "error", err)
		}
	}
}

// probeStatesFor 返回该租户在 /health 可见的最近探测快照（adapter 名 → 状态）。
//
// 数据来源两层：
//   - Store 持久化的快照（文件存储模式下重启后仍可读回）：只采纳 TTL 内的
//     新鲜条目 —— 过期结论不再作为健康判据，也不以 stale 形式从磁盘"复活"；
//   - 进程内快照：保持既有语义（过期条目在下次探测写入前仍可见，并显式标注
//     stale/age_seconds）。同键与持久化层比较 CheckedAt 取较新者：同一
//     Gateway 上可能挂多个 ControlPlane（数据面 Mount 与管理代理各自构造），
//     A 的内存快照不得覆盖 B 已写库的更新结论。
func (c *ControlPlane) probeStatesFor(ctx context.Context, tenant string) map[string]AdapterProbeState {
	out := map[string]AdapterProbeState{}
	if c == nil {
		return out
	}
	if c.gateway != nil && c.gateway.store != nil {
		persisted, err := c.gateway.store.GetAdapterProbeStates(ctx, tenant)
		if err != nil {
			slog.Warn("mcp: load persisted adapter probe states failed", "tenant", tenant, "error", err)
		} else {
			now := time.Now()
			for name, st := range persisted {
				if now.Sub(st.CheckedAt) <= probeStateTTL {
					out[name] = st
				}
			}
		}
	}
	c.probeMu.Lock()
	defer c.probeMu.Unlock()
	for k, st := range c.probeStates {
		t, name, ok := strings.Cut(k, probeStateKeySep)
		if !ok || name == "" {
			continue
		}
		if tenant != "" && t != tenant {
			continue
		}
		if cur, exists := out[name]; !exists || st.CheckedAt.After(cur.CheckedAt) {
			out[name] = st
		}
	}
	return out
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
//	GET    /adapters          列出适配器（默认排除已归档；?include_archived=true 含归档）（需 mcp.register）
//	POST   /adapters          注册适配器（需 mcp.register）
//	GET    /adapters/{name}   适配器详情（含已归档，响应带 archived 标记）（需 mcp.register）
//	GET    /adapters/{name}/probe-history 最近主动探测记录（需 mcp.topology）
//	PUT    /adapters/{name}   更新适配器（需 mcp.manage）
//	DELETE /adapters/{name}   删除适配器（硬删，同时清墓碑与探测快照/历史）（需 mcp.manage）
//	POST   /adapters/{name}/archive 归档适配器（软删：写墓碑、数据面退场、可恢复）（需 mcp.manage）
//	POST   /adapters/{name}/restore 恢复已归档适配器（清墓碑）（需 mcp.manage）
//	GET    /tools             列出工具（需 mcp.register）
//	POST   /tools             注册工具（需 mcp.register）
//	GET    /tools/{name}      工具详情（需 mcp.register）
//	PUT    /tools/{name}      更新工具（需 mcp.manage）
//	DELETE /tools/{name}      删除工具（需 mcp.manage）
//	GET    /agents            列出智能体（需 mcp.register）
//	POST   /agents            注册智能体（需 mcp.register）
//	PUT    /agents/{id}       局部更新智能体（需 mcp.manage）
//	DELETE /agents/{id}       删除智能体（需 mcp.manage）
//	GET    /skills            列出技能（需 mcp.register）
//	POST   /skills            注册技能（需 mcp.register）
//	PUT    /skills/{id}       局部更新技能（需 mcp.manage）
//	DELETE /skills/{id}       删除技能（需 mcp.manage）
//	GET    /keys              列出凭证与只读治理视图（生命周期/到期/最近使用派生字段 + summary；usage 调用量/令牌计数无数据源 ⇒ available=false）（需 mcp.manage）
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
	mux.HandleFunc("POST /registry/sync", c.scoped(ScopeManage, c.handleRegistrySync))

	// 注册面（需 mcp.register）：创建 + 查看。
	mux.HandleFunc("GET /adapters", c.scoped(ScopeRegister, c.handleListAdapters))
	mux.HandleFunc("POST /adapters", c.scoped(ScopeRegister, c.handleCreateAdapter))
	mux.HandleFunc("GET /adapters/{name}", c.scoped(ScopeRegister, c.handleGetAdapter))
	mux.HandleFunc("GET /adapters/{name}/probe-history", c.scoped(ScopeTopology, c.handleAdapterProbeHistory))
	// 管理面（需 mcp.manage）：变更 + 删除。
	mux.HandleFunc("PUT /adapters/{name}", c.scoped(ScopeManage, c.handleUpdateAdapter))
	mux.HandleFunc("DELETE /adapters/{name}", c.scoped(ScopeManage, c.handleDeleteAdapter))
	mux.HandleFunc("POST /adapters/{name}/archive", c.scoped(ScopeManage, c.handleArchiveAdapter))
	mux.HandleFunc("POST /adapters/{name}/restore", c.scoped(ScopeManage, c.handleRestoreAdapter))
	mux.HandleFunc("POST /adapters/{name}/health-check", c.scoped(ScopeManage, c.handleAdapterHealthCheck))
	mux.HandleFunc("POST /adapters/health-check/batch", c.scoped(ScopeManage, c.handleAdapterHealthCheckBatch))
	mux.HandleFunc("POST /adapters/state/batch", c.scoped(ScopeManage, c.handleAdapterBatchState))

	mux.HandleFunc("GET /tools", c.scoped(ScopeRegister, c.handleListTools))
	mux.HandleFunc("POST /tools", c.scoped(ScopeRegister, c.handleCreateTool))
	mux.HandleFunc("GET /tools/{name}", c.scoped(ScopeRegister, c.handleGetTool))
	mux.HandleFunc("PUT /tools/{name}", c.scoped(ScopeManage, c.handleUpdateTool))
	mux.HandleFunc("DELETE /tools/{name}", c.scoped(ScopeManage, c.handleDeleteTool))

	mux.HandleFunc("GET /agents", c.scoped(ScopeRegister, c.handleListAgents))
	mux.HandleFunc("POST /agents", c.scoped(ScopeRegister, c.handleCreateAgent))
	mux.HandleFunc("PUT /agents/{id}", c.scoped(ScopeManage, c.handleUpdateAgent))
	mux.HandleFunc("DELETE /agents/{id}", c.scoped(ScopeManage, c.handleDeleteAgent))

	mux.HandleFunc("GET /skills", c.scoped(ScopeRegister, c.handleListSkills))
	mux.HandleFunc("POST /skills", c.scoped(ScopeRegister, c.handleCreateSkill))
	mux.HandleFunc("PUT /skills/{id}", c.scoped(ScopeManage, c.handleUpdateSkill))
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
	probeStates := c.probeStatesFor(r.Context(), tenant)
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
		circuit := c.gateway.breaker.State(a.Name)
		// 健康口径（2027-01-02 审计 P0-2）：启用只是必要条件，熔断打开
		// 或最近一次主动探测失败都判为不健康；无探测记录时退回被动口径
		// （启用且未熔断），并用 health_source 显式标注来源。
		ok := a.Enabled && circuit != circuitOpen
		source := "passive"
		item := map[string]any{
			"name":          a.Name,
			"endpoint":      safeEndpoint(a.Endpoint),
			"enabled":       a.Enabled,
			"healthy":       ok,
			"circuit":       circuit,
			"health_source": source,
			"capability":    a.Capability,
		}
		if st, has := probeStates[a.Name]; has {
			// 新鲜度分层（2027-01-02 审计 F-02）：探测快照只在其 TTL 内
			// 作为健康判据；过期后退回 passive 口径，但仍显式暴露
			// stale/age_seconds，让运维看得见"结论有多旧"。
			age := time.Since(st.CheckedAt)
			fresh := age <= probeStateTTL
			if fresh {
				source = "probe"
				item["health_source"] = source
				if !st.OK {
					ok = false
					item["healthy"] = false
				}
			}
			item["last_probe"] = map[string]any{
				"ok":          st.OK,
				"status_code": st.StatusCode,
				"latency_ms":  st.LatencyMs,
				"error_kind":  st.ErrorKind,
				"error":       st.Error,
				"checked_at":  st.CheckedAt.Format(time.RFC3339),
				"stale":       !fresh,
				"age_seconds": int(age.Seconds()),
			}
		}
		// 被动面归类证据（2027-W01 R3）：最近一次真实 tools/call 的结果与
		// error_kind（与 last_probe 同形）。只作证据展示，不改 healthy 判定。
		//
		// ★ 不输出 error 文本：被动错误来自某个租户的具体调用（可能回显该
		//   租户的工具参数/上游上下文），而共享适配器（TenantID 为空）的被动
		//   状态全租户共用 ⇒ 文本只留在有 scope 约束的审计 Detail 里。
		if pst, has := c.gateway.passiveState(a.TenantID, a.Name); has {
			pAge := time.Since(pst.CheckedAt)
			item["last_passive_call"] = map[string]any{
				"ok":          pst.OK,
				"status_code": pst.StatusCode,
				"latency_ms":  pst.LatencyMs,
				"error_kind":  pst.ErrorKind,
				"checked_at":  pst.CheckedAt.Format(time.RFC3339),
				"stale":       pAge > passiveStateTTL,
				"age_seconds": int(pAge.Seconds()),
			}
		}
		if ok {
			healthy++
		}
		items = append(items, item)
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
			"name": t.Name,
			// ★ 2026-12-26（第十三轮批判式审计轮 R13-2）★：`raw_name` 是
			//   **上游自述**的自由文本 ⇒ 必须过脱敏器
			//   （与 `/tools` / `/catalog` 两面**同口径**）。
			"raw_name":    c.gateway.maskControlText(t.RawName),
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
		AgentID:         strings.TrimSpace(q.Get("agent_id")),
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

// handleRegistrySync 管理员手动触发一次联邦 registry 同步（需 mcp.manage）。
// 未启用联邦时返回 409；并发调用由 RegistrySyncer.syncMu 串行化；
// 同步结果落入状态视图并写审计日志。
func (c *ControlPlane) handleRegistrySync(w http.ResponseWriter, r *http.Request) {
	syncer := c.gateway.RegistrySyncer()
	if syncer == nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{
			"enabled": false,
			"error":   "registry sync is not enabled",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	err := syncer.SyncOnce(ctx)
	outcome := "allowed"
	reason := ""
	if err != nil {
		outcome = "denied"
		reason = err.Error()
	}
	if c.gateway != nil && c.gateway.audit != nil {
		c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), AuditEvent{
			Kind:    AuditKindRegistrySync,
			Outcome: outcome,
			Reason:  reason,
		}))
	}

	var view *RegistrySyncStatus
	if st := c.gateway.RegistrySyncStatus(); st != nil {
		v := *st
		v.Entries = c.registryEntriesFor(r, st.Entries)
		v.SnapshotCount = len(v.Entries)
		if id := controlIdentity(r); id != nil && !id.Admin {
			v.LastError = ""
			v.NextRetryAfter = time.Time{}
		}
		view = &v
	}

	if err != nil {
		errMsg := err.Error()
		if id := controlIdentity(r); id != nil && !id.Admin {
			errMsg = "registry sync failed"
		}
		_ = httpx.WriteJSON(w, http.StatusBadGateway, "application/json", map[string]any{
			"ok":     false,
			"error":  errMsg,
			"status": view,
		})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"ok":     true,
		"status": view,
	})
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

func queryBool(r *http.Request, key string) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (c *ControlPlane) handleListAdapters(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	// 2027-W01 R3：默认排除已归档适配器（与数据面同口径）；
	// ?include_archived=true 时一并列出并逐条带 archived 标记。
	includeArchived := queryBool(r, "include_archived")
	entries, err := c.gateway.store.ListAdapterEntries(r.Context(), tenant, includeArchived)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	id := controlIdentity(r)
	visible := make([]any, 0, len(entries))
	for _, entry := range entries {
		adapter := entry.Adapter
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
		// ★ 2026-12-26（第九轮批判式审计轮 R9-1）★：适配器的**自由文本**
		//   （`Description` / `Instructions`）来自上游自述 ⇒ 不可信
		//   ⇒ 与工具描述**同款**脱敏 ⇒ 与 `GET /tools` 的口径**一致**。
		visible = append(visible, controlAdapterViewWithState(c.gateway.maskAdapterForControl(adapter), entry.Archived, id))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"adapters": visible})
}

func (c *ControlPlane) handleCreateAdapter(w http.ResponseWriter, r *http.Request) {
	var in Adapter
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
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
	entry, err := c.gateway.store.GetAdapterEntry(r.Context(), in.TenantID, in.Name, true)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if entry != nil && entry.Archived {
		// 2027-W01 R3：已归档键位不可直接重建（否则新记录会落在墓碑下不可见）；
		// 先 restore 或硬删后再创建。
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{
			"error": "adapter is archived; restore or delete it before re-creating",
		})
		return
	}
	var existing *Adapter
	if entry != nil {
		existing = &entry.Adapter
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
	// ★ 第十轮审计 ★：写响应面与读出面同口径脱敏（此前原样回出注册面原文）。
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", controlAdapterView(c.gateway.maskAdapterForControl(in), controlIdentity(r)))
}

// handleAdapterProbeHistory 返回某个适配器最近的主动探测记录（时间线，最新在前）。
//
// 数据来自 Store 持久化的探测历史（PutAdapterProbeState 同步追加，最多
// maxAdapterProbeHistory 条，跨重启保留在文件存储模式下）；可见性/允许表/
// 绑定禁用门控与单适配器详情、/health 同口径（不可见一律 404）。
func (c *ControlPlane) handleAdapterProbeHistory(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "adapter name required"})
		return
	}
	adapter, err := c.gateway.store.GetAdapter(r.Context(), tenant, name)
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
		if !id.Admin && !bindingEnabled(c.gateway.keyOf(id), adapter.Name) {
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
			return
		}
	}
	history, err := c.gateway.store.GetAdapterProbeHistory(r.Context(), tenant, adapter.Name)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	items := make([]map[string]any, 0, len(history))
	for i := len(history) - 1; i >= 0; i-- {
		st := history[i]
		items = append(items, map[string]any{
			"ok":          st.OK,
			"status_code": st.StatusCode,
			"latency_ms":  st.LatencyMs,
			"error_kind":  st.ErrorKind,
			"error":       st.Error,
			"checked_at":  st.CheckedAt.Format(time.RFC3339),
		})
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"name":    adapter.Name,
		"history": items,
		"total":   len(items),
	})
}

func (c *ControlPlane) handleGetAdapter(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	entry, err := c.gateway.store.GetAdapterEntry(r.Context(), tenant, r.PathValue("name"), true)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if entry == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	adapter := &entry.Adapter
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
	// ★ 2026-12-26（第九轮批判式审计轮 R9-1）★：单条适配器视图**同样**脱敏
	//   ⇒ 与列表面（`GET /adapters`）**同口径**。
	// 2027-W01 R3：详情按 includeArchived 查找 ⇒ 已归档条目回 200 且带
	// archived 标记（列表面默认不列归档，按名查询仍可见其状态，供 restore 判断）。
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json",
		controlAdapterViewWithState(c.gateway.maskAdapterForControl(*adapter), entry.Archived, controlIdentity(r)))
}

// controlAdapterView keeps registration identities from receiving upstream
// routing credentials. Endpoint visibility requires the stricter topology
// scope, while static forwarding headers are reserved for the management
// token because they may contain credentials even when AuthSecret is empty.
func controlAdapterView(adapter Adapter, id *Identity) any {
	return controlAdapterViewWithState(adapter, false, id)
}

// controlAdapterViewWithState 在 controlAdapterView 基础上标注归档状态
// （2027-W01 R3）：只在 archived=true 时附加 `"archived": true` ⇒ 未归档
// 响应形状与旧契约逐字段一致。
func controlAdapterViewWithState(adapter Adapter, archived bool, id *Identity) any {
	if id == nil || id.Admin {
		if !archived {
			return adapter
		}
		return struct {
			Adapter
			Archived bool `json:"archived"`
		}{Adapter: adapter, Archived: true}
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
	if archived {
		view["archived"] = true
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
	// ★ 2026-12-27（第十六轮批判式审计轮 R16-3）★：**能力域**也要
	//	**封闭词表** ⇒ ⇒ 与 `Visibility` / `Sensitivity` **同款**。
	//
	//	根因：`validateAdapterPolicy` 只校验 `Visibility` 与 `Sensitivity`
	//	  ⇒ ⇒ **能力域没有任何词表约束** ⇒ ⇒ 控制面可写入
	//	    `"capability":"cap <邮箱>"` ⇒ ⇒ 明文进审计环
	//	  ⇒ ⇒ **随 NDJSON 落盘**（长期留存面）。
	//
	//	实测 PROBE-R16-I：数据面 `tools/call` 的审计事件
	//	  `capability="<邮箱>"` ⇒ 落盘文件含明文。
	//
	//	★ 为什么这是**根因修法**而不是「遮一下」★：
	//	  审计环侧遮蔽（R16-3 的兜底）只是**最后一道**闸
	//	  ⇒ ⇒ 而**写入口收口**才是**第一道**闸
	//	  ⇒ ⇒ 自由文本**根本进不来** ⇒ ⇒ 后续任何新增的
	//	    审计维度位都**默认**拿不到明文。
	//
	//	★ 词表从哪来 ★：
	//	  `ValidCapability`（`mcp/capability.go`）**正是**入站能力域
	//	  已经在用的那张封闭词表（`code` / `memory` / `agent` / `wiki` /
	//	  `apikey` / `federation` / `reasoning`）
	//	  ⇒ ⇒ **同一张表** ⇒ ⇒ 适配器默认能力域与请求级覆盖
	//	  **不可能**分裂（★ 与 R14-3「三份 scope 词表同源」**同款口径** ★）。
	//
	//	★ 为什么**空值放行** ★：
	//	  能力域是**可选**的（`Adapter.Capability` 可为空 ⇒
	//	  `effectiveCapability` 回落请求级覆盖 ⇒ ⇒ 空值是**合法**的
	//	  「不设默认能力域」形态）⇒ ⇒ 空串**必须放行**
	//	  ⇒ ⇒ 否则会误伤既有部署（`POST /adapters` 不带 capability
	//	  是**既有契约**，见 `tests/mcp-gateway-maestro/run.sh` 的样本）。
	//
	//	★ 既有部署**零影响**（实测口径）★：
	//	  全仓适配器 `capability` 的取值只有 `memory`（registry 同步
	//	  固定值）与 `code`（Maestro 验收脚本）⇒ ⇒ **都在词表内**
	//	  ⇒ ⇒ 既有注册与调用**行为零变化**。
	if adapter.Capability != "" && !ValidCapability(adapter.Capability) {
		return fmt.Errorf("capability must be one of %s", strings.Join(ValidCapabilities(), ", "))
	}
	return nil
}

func (c *ControlPlane) handleUpdateAdapter(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	name := r.PathValue("name")
	entry, err := c.gateway.store.GetAdapterEntry(r.Context(), tenant, name, true)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if entry == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	existing := &entry.Adapter
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	if entry.Archived {
		// 2027-W01 R3：已归档适配器不可直接改写（先 restore）。
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{
			"error": "adapter is archived; restore it before updating",
		})
		return
	}
	if existing.managed {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{"error": "managed connection"})
		return
	}
	// ★ 2026-12-26（第七轮批判式审计轮 R7-2）★：**局部更新语义**。
	//
	//	修复前：用**值类型** `Adapter` 解码 ⇒ 未出现的字段 = 零值 = 覆盖为空
	//	⇒ 一次「只改 description」的 PUT 把 `endpoint`（⇒ 空串 ⇒ 调用 502
	//	`unsupported protocol scheme ""`）、`auth_mode`（⇒ 空串 ⇒ 出站
	//	**不再带凭据头**，凭据却仍留在 Store ⇒ 凭据黑洞）、`capability` /
	//	`visibility` / `teams` / `sensitivity` **全部静默清空**。
	//
	//	修法：改用**指针字段**的 patch 结构体（`adapterPatch`）
	//	⇒ 没传的字段**保留原值**，传了的才覆盖。
	//
	//	★ `AuthSecret` 是 `json:"-"` ⇒ 请求体**根本传不进来**
	//	  ⇒ 它由既有逻辑「为空则保留原值」处理（不在 patch 里）。
	var in adapterPatch
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged, err := in.apply(*existing)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged.Name = name
	merged.TenantID = existing.TenantID
	merged.CreatedAt = existing.CreatedAt
	merged.UpdatedAt = c.gateway.now()
	// ★ 旧客户端省略 `provider_name` 时**保留已有分组**（既有契约）。
	if in.ProviderName == nil || *in.ProviderName == "" {
		merged.ProviderName = existing.ProviderName
	}
	if merged.AuthSecret == "" {
		merged.AuthSecret = existing.AuthSecret
	}
	if err := validateAdapterPolicy(merged); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if err := c.gateway.store.PutAdapter(r.Context(), merged); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.invalidateToolCache(name)
	// ★ 第十轮审计 ★：局部更新会保留既有 description / instructions ⇒ 响应面必须脱敏。
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", controlAdapterView(c.gateway.maskAdapterForControl(merged), controlIdentity(r)))
}

// cleanupAdapterRuntime 清理某适配器的运行期状态（工具缓存、熔断、被动状态、
// 主动探测快照/历史）。删除与归档共用同一清理集（2027-W01 R3），避免同名重建/
// 恢复后沿用旧证据或旧熔断态。
func (c *ControlPlane) cleanupAdapterRuntime(r *http.Request, ownerTenant, reqTenant, name string) {
	c.gateway.invalidateToolCache(name)
	c.gateway.breaker.Reset(name)
	c.gateway.clearPassiveState(ownerTenant, name)
	c.clearProbeState(ownerTenant, name)
	if reqTenant != "" && reqTenant != ownerTenant {
		c.clearProbeState(reqTenant, name)
		// 共享适配器的主动探测快照按请求租户键位落盘（recordProbeState），
		// 与 owner 键位不同 ⇒ 需单独清请求租户那条。
		if err := c.gateway.store.ClearAdapterProbeState(r.Context(), reqTenant, name); err != nil {
			slog.Warn("mcp: clear adapter probe state failed", "tenant", reqTenant, "adapter", name, "error", err)
		}
	}
}

// clearProbeState 清除进程内最近一次主动探测快照（/health 消费的内存层）。
func (c *ControlPlane) clearProbeState(tenant, name string) {
	if c == nil || name == "" {
		return
	}
	c.probeMu.Lock()
	delete(c.probeStates, probeStateKey(tenant, name))
	c.probeMu.Unlock()
}

func (c *ControlPlane) handleDeleteAdapter(w http.ResponseWriter, r *http.Request) {
	reqTenant := c.tenantOf(r)
	tenant := reqTenant
	name := r.PathValue("name")
	entry, err := c.gateway.store.GetAdapterEntry(r.Context(), reqTenant, name, true)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	var existing *Adapter
	if entry != nil {
		existing = &entry.Adapter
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
	c.cleanupAdapterRuntime(r, tenant, reqTenant, name)
	c.gateway.audit.Record(AuditEvent{
		Kind:     AuditKindAdmin,
		Outcome:  OutcomeAllowed,
		TenantID: tenant,
		Adapter:  name,
		Reason:   "adapter_deleted",
	})
	w.WriteHeader(http.StatusNoContent)
}

// handleArchiveAdapter 归档适配器（软删，2027-W01 R3）。
//
// 语义：
//   - 写独立墓碑（Store.archived，不是 Adapter 字段）并清该键位的探测快照/历史；
//   - 数据面（tools/list、tools/call、catalog、upstreams、bootstrap、健康检查、
//     探测历史）与默认列表按 GetAdapter/ListAdapters 口径自动退场；
//   - 运行期状态清理集与硬删对齐（工具缓存、熔断、被动状态、主动探测内存层）；
//   - 幂等：已归档再 archive 返回 200 + archived 视图（不重复记审计）；
//   - managed 连接不可归档（409，与硬删同口径）。
func (c *ControlPlane) handleArchiveAdapter(w http.ResponseWriter, r *http.Request) {
	reqTenant := c.tenantOf(r)
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "adapter name required"})
		return
	}
	entry, err := c.gateway.store.GetAdapterEntry(r.Context(), reqTenant, name, true)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if entry == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	owner := entry.Adapter.TenantID
	if !c.controlOwnerOK(w, r, owner) {
		return
	}
	if entry.Adapter.managed {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{"error": "managed connection"})
		return
	}
	if entry.Archived {
		_ = httpx.WriteJSON(w, http.StatusOK, "application/json",
			controlAdapterViewWithState(c.gateway.maskAdapterForControl(entry.Adapter), true, controlIdentity(r)))
		return
	}
	changed, err := c.gateway.store.ArchiveAdapter(r.Context(), owner, name)
	if err != nil {
		switch {
		case errors.Is(err, ErrConflict):
			_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{"error": "managed connection"})
		case errors.Is(err, ErrNotFound):
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		default:
			writeControlStoreError(w, err)
		}
		return
	}
	if changed {
		c.cleanupAdapterRuntime(r, owner, reqTenant, name)
		c.gateway.audit.Record(AuditEvent{
			Kind:     AuditKindAdmin,
			Outcome:  OutcomeAllowed,
			TenantID: owner,
			Adapter:  name,
			Reason:   "adapter_archived",
		})
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json",
		controlAdapterViewWithState(c.gateway.maskAdapterForControl(entry.Adapter), true, controlIdentity(r)))
}

// handleRestoreAdapter 取消归档（清墓碑，2027-W01 R3）。
//
// 幂等：未归档的现有适配器返回 200 + 未归档视图（不重复记审计）；
// 归档墓碑不存在（或不是归档态）返回 404；managed 连接不可 restore（409）。
func (c *ControlPlane) handleRestoreAdapter(w http.ResponseWriter, r *http.Request) {
	reqTenant := c.tenantOf(r)
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "adapter name required"})
		return
	}
	entry, err := c.gateway.store.GetAdapterEntry(r.Context(), reqTenant, name, true)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if entry == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	owner := entry.Adapter.TenantID
	if !c.controlOwnerOK(w, r, owner) {
		return
	}
	if entry.Adapter.managed {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]string{"error": "managed connection"})
		return
	}
	if !entry.Archived {
		_ = httpx.WriteJSON(w, http.StatusOK, "application/json",
			controlAdapterViewWithState(c.gateway.maskAdapterForControl(entry.Adapter), false, controlIdentity(r)))
		return
	}
	changed, err := c.gateway.store.RestoreAdapter(r.Context(), owner, name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
			return
		}
		writeControlStoreError(w, err)
		return
	}
	if changed {
		c.gateway.invalidateToolCache(name)
		c.gateway.audit.Record(AuditEvent{
			Kind:     AuditKindAdmin,
			Outcome:  OutcomeAllowed,
			TenantID: owner,
			Adapter:  name,
			Reason:   "adapter_restored",
		})
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json",
		controlAdapterViewWithState(c.gateway.maskAdapterForControl(entry.Adapter), false, controlIdentity(r)))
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
			visible = append(visible, c.gateway.maskToolForControl(tool))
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
		visible = append(visible, c.gateway.maskToolForControl(tool))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"tools": visible})
}

func (c *ControlPlane) handleCreateTool(w http.ResponseWriter, r *http.Request) {
	var in Tool
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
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
	// ★ 第十轮审计 ★：写响应面与 GET /tools 同口径脱敏（描述 + 输入 schema）。
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", c.gateway.maskToolForControl(in))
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
	// ★ 2026-12-26（第九轮批判式审计轮 R9-2）★：**单条面也必须脱敏**。
	//
	//	根因：R6-4 给**列表面**（`GET /tools`）套了 `maskToolForControl`
	//	  ⇒ 而**单条面**（`GET /tools/{name}`）**原样**回出 `tool`
	//	  ⇒ ⇒ 同一个字段（`description`）、同一个对象、两条面
	//	  ⇒ ⇒ **列表面已脱敏、单条面未脱敏** ⇒ 口径**分裂**
	//	  ⇒ ⇒ 只要客户端按「先列后取」或按 URI 直取，**都能拿到明文**
	//	  ⇒ ⇒ 与 R6-4 想堵的洞**同族**（同一个洞的两条路径）。
	//
	//	实测 PROBE-R9-B：`GET /mcp/control/tools/{name}` 原样回出
	//	  `description="reach someone@example.com now"`
	//	  ⇒ 而**同一次**会话里的 `GET /mcp/control/tools`（列表面）
	//	  回的是 `[REDACTED_EMAIL]` ⇒ ⇒ **两面对拍**即可看出分裂。
	//
	//	★ 口径：单条面与列表面**同一个**脱敏函数 ⇒ 口径**不可能**再分裂。
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", c.gateway.maskToolForControl(*tool))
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
	// ★ 2026-12-26（第七轮批判式审计轮 R7-1）★：**局部更新语义**。
	//
	//	修复前：用**值类型** `Tool` 解码 ⇒ 未出现的字段 = 零值 = 覆盖为空
	//	⇒ 一次「只改 description」的 PUT 把 `sensitivity` / `require_approval`
	//	/ `allowed_params` / `input_schema` / `enabled` **全部静默清空**
	//	⇒ 高敏工具的**审批闸被击穿**（实测：不带审批凭据即可调用成功）
	//	⇒ 且非法枚举（`sensitivity:"nuclear"`）可落库。
	//
	//	修法：改用**指针字段**的 patch 结构体（`toolPatch`）
	//	⇒ 没传的字段**保留原值**，传了的才覆盖；
	//	枚举字段**仍要校验**（与 POST 侧同口径）。
	var in toolPatch
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged, err := in.apply(*existing)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged.Name = name
	merged.TenantID = existing.TenantID
	merged.Adapter = existing.Adapter
	merged.CreatedAt = existing.CreatedAt
	merged.UpdatedAt = c.gateway.now()
	if err := c.gateway.store.PutTool(r.Context(), merged); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	c.gateway.registerCatalogTool(&merged)
	// ★ 第十轮审计 ★：局部更新会保留既有描述与 schema ⇒ 响应面必须脱敏。
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", c.gateway.maskToolForControl(merged))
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
	// ★ 2026-12-26（第十一轮批判式审计轮 R11-3）★：**智能体自由文本也脱敏**
	//   ⇒ 与工具（R6-4）／适配器（R9-1/R10-3）**同口径**。
	//   ⇒ 写响应面（`POST /agents`）**同样**走这条 ⇒ 与第十轮 R10-2 同款。
	masked := make([]Agent, 0, len(agents))
	for _, a := range agents {
		masked = append(masked, c.gateway.maskAgentForControl(a))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"agents": masked})
}

func (c *ControlPlane) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var in Agent
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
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
	// ★ 第十一轮 R11-3 ★：写响应面与读响应面**同口径**（与第十轮 R10-2 同款）。
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", c.gateway.maskAgentForControl(in))
}

func (c *ControlPlane) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	id := r.PathValue("id")
	existing, err := c.gateway.store.GetAgent(r.Context(), tenant, id)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "agent not found"})
		return
	}
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	var in agentPatch
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged, err := in.apply(*existing)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged.ID = existing.ID
	merged.TenantID = existing.TenantID
	merged.CreatedAt = existing.CreatedAt
	merged.UpdatedAt = c.gateway.now()
	if err := c.gateway.store.PutAgent(r.Context(), merged); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	// 写响应面与读响应面同口径脱敏（与 create/list 一致）。
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", c.gateway.maskAgentForControl(merged))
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
	// ★ 第十一轮 R11-3 ★：技能自由文本也脱敏 ⇒ 与智能体、工具、适配器**同口径**。
	masked := make([]Skill, 0, len(skills))
	for _, s := range skills {
		masked = append(masked, c.gateway.maskSkillForControl(s))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"skills": masked})
}

func (c *ControlPlane) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	var in Skill
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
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
	// ★ 第十一轮 R11-3 ★：写响应面与读响应面**同口径**（与第十轮 R10-2 同款）。
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", c.gateway.maskSkillForControl(in))
}

func (c *ControlPlane) handleUpdateSkill(w http.ResponseWriter, r *http.Request) {
	tenant := c.tenantOf(r)
	id := r.PathValue("id")
	existing, err := c.gateway.store.GetSkill(r.Context(), tenant, id)
	if err != nil {
		writeControlStoreError(w, err)
		return
	}
	if existing == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "skill not found"})
		return
	}
	if !c.controlOwnerOK(w, r, existing.TenantID) {
		return
	}
	var in skillPatch
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged, err := in.apply(*existing)
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	merged.ID = existing.ID
	merged.TenantID = existing.TenantID
	merged.CreatedAt = existing.CreatedAt
	merged.UpdatedAt = c.gateway.now()
	if err := c.gateway.store.PutSkill(r.Context(), merged); err != nil {
		_ = httpx.WriteJSON(w, http.StatusConflict, "application/json", map[string]any{"error": err.Error()})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", c.gateway.maskSkillForControl(merged))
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
	// 2027-W01 R3 收尾：只读治理视图（派生生命周期/到期/最近使用 + 汇总 +
	// 明确的 usage 不可用口径），不改 Key 存储结构、不增热路径写、不改授权。
	now := c.gateway.now()
	views := make([]KeyGovernanceView, 0, len(keys))
	var summary KeyGovernanceSummary
	for i := range keys {
		// 列表不暴露哈希与明文。
		keys[i].Hash = ""
		// ★ 2026-12-26（第十三轮批判式审计轮 R13-8）★：凭证的六个
		//   **用户自填**自由文本位（`Scopes` / `AllowedTools` /
		//   `DeniedTools` / `AllowedAdapters` / `Name` / `AgentID` /
		//   `Bindings` 的键名）⇒ 列表面必须脱敏。
		//   ⇒ 授权判定**读注册面**、不读这份响应 ⇒ 零行为变化。
		masked := c.gateway.maskKeyForControl(keys[i])
		view := buildKeyGovernanceView(masked, now)
		summary.accumulate(view)
		views = append(views, view)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{
		"keys":    views,
		"summary": summary,
		"usage":   newUnavailableKeyUsage(),
		"as_of":   now.UTC().Format(time.RFC3339),
	})
}

func (c *ControlPlane) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	if !c.localKeyManagementAllowed(w) {
		return
	}
	var spec KeySpec
	status, err := decodeControlBody(w, r, &spec)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	if spec.TenantID == "" {
		spec.TenantID = c.tenantOf(r)
	}
	// ★ 2026-12-26（第十四轮批判式审计轮 R14-1）★：**scope 封闭词表校验**
	//   （写出面收口 ⇒ 根治 R-L491-4）。
	//
	//	根因：scope **没有封闭词表** ⇒ ⇒ 客户端可把任意文本写进 `Scopes`
	//	  ⇒ ⇒ 该文本进**注册面**（落盘）＋**审计环**（NDJSON 落盘）
	//	  ⇒ ⇒ 而历轮修法**只遮了读出面** ⇒ ⇒ 本类只治了读侧。
	//
	//	修法：**未知 scope 直接拒绝**（400）⇒ ⇒ 写出面不再原样接收。
	//
	//	★ 口径：
	//	  · **只**在控制面**签发**这条写出路径上收口
	//	    ⇒ ⇒ 数据面**读**既有 key 的 scope **不受影响**
	//	    ⇒ ⇒ 存量 key（可能含历史未知 scope）**继续可用**
	//	  · 授权判定**零变化**（`HasScope` 只做精确相等 ⇒
	//	    未知 scope 本来就不授权 ⇒ 拒绝它不改变任何授权语义）
	//	  · **省略** scopes 时仍走既有默认档 `[mcp.read, mcp.execute]`
	//	    （`IssueKey` 的既有行为逐字不动）
	//	  · 词表**同源**＝`ControlScopes()` ＋ `WriteScopes()`
	//	    （见 R14-3：**两类**位都要认 ⇒ ⇒ 否则控制面签不出
	//	    `mcp.write` ⇒ ⇒ 与 HEAD 行为不一致 ⇒ ⇒ 行为回归）
	if unknown := unknownScopes(spec.Scopes); len(unknown) > 0 {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error":          "unknown scope",
			"unknown_scopes": unknown,
			// ★ 回出口径含**两类**位 ⇒ ⇒ 客户端照着提示就能
			//	  申请到合法 scope（**含**写授权位）⇒ ⇒ 零歧义。
			"valid_scopes": append(append([]string{}, ControlScopes()...), WriteScopes()...),
		})
		c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), AuditEvent{
			Kind:     AuditKindAuthz,
			Outcome:  OutcomeDenied,
			TenantID: spec.TenantID,
			Reason:   "unknown_scope",
			Detail:   map[string]any{"unknown_scopes": unknown},
		}))
		return
	}
	// ★ 2026-12-26（第十五轮批判式审计轮 R15-5）★ / 2026-12-27
	//   （第十六轮批判式审计轮 R16-5）★：**归一 scope** ⇒ ⇒ 判定口径
	//   与落库口径**同形** ⇒ ⇒ 不再「静默降权」。
	//
	//	根因：`unknownScopes` 用 `TrimSpace` **判定**（`" mcp.read "` 通过）
	//	  ⇒ ⇒ 而落库曾**原样存** ⇒ ⇒ 落库带空白
	//	  ⇒ ⇒ `HasScope` 精确相等 ⇒ ⇒ **不授权**
	//	  ⇒ ⇒ 实测 PROBE-R15-O：**201 Created** 但 key 调不动。
	//
	//	★ 第十六轮把它**补成两层**（R16-5）★：
	//	  · **本层**（handler）＝**判定前**归一 ⇒ ⇒ 下面那道
	//	    `delegateScopesOK` 权限放大校验看到的**已是归一后的** scope
	//	    ⇒ ⇒ 否则 `" mcp.read "` 会被误判成「超出签发者权限」
	//	    ⇒ ⇒ **假拒绝**（签发者明明持有 `mcp.read`）。
	//	  · **写入口层**（`IssueKey`，见 `mcp/auth.go`）＝**唯一**落库点
	//	    ⇒ ⇒ 覆盖**轮换** / **bootstrap** / **嵌入式直调**等
	//	    **全部**路径 ⇒ ⇒ 第十五轮的「只修一个 handler」缺口闭合。
	//
	//	★ 放在未知 scope 校验**之后** ⇒ ⇒
	//	  · 未知 scope 仍被 400 拒（封闭词表的目的不受影响）
	//	  · 归一只做**去空白 + 去重**（不新增/不删除任何词表外的值）
	//	  ⇒ ⇒ 与 R14-1 的口径**同款**（封闭词表 + 归一）。
	spec.Scopes = normalizeScopeList(spec.Scopes)
	// ★ 权限放大防护：业务 key 签发的凭证**不得超出签发者自身权限**。
	//   管理令牌不受限（超集）；业务 key 逐个 scope 校验（含省略 scopes 时
	//   的既有默认档 [mcp.read, mcp.execute]）。
	if issuer := controlIdentity(r); issuer != nil && !issuer.Admin {
		if spec.TenantID != issuer.TenantID {
			c.writeTenantMismatch(w, issuer, issuer.TenantID, spec.TenantID)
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
		// ★ 2026-12-26（第十三轮批判式审计轮 R13-8）★：写响应面同样脱敏
		//   （与列表面同口径）⇒ 六个用户自填自由文本位不得原样回出。
		"key":    c.gateway.maskKeyForControl(*key),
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
		// ★ 2026-12-26（第十三轮批判式审计轮 R13-8）★：写响应面同样脱敏
		//   （与列表面／创建面同口径）。
		"key":    c.gateway.maskKeyForControl(*key),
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
	// ★ 2026-12-26（第十三轮批判式审计轮 R13-1）★：**申请理由**是用户自填的
	//   自由文本 ⇒ 列表面必须脱敏（与写响应面同口径）。
	masked := make([]Approval, 0, len(approvals))
	for _, a := range approvals {
		masked = append(masked, c.gateway.maskApprovalForControl(a))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"approvals": masked})
}

func (c *ControlPlane) handleCreateApproval(w http.ResponseWriter, r *http.Request) {
	var in Approval
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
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
	// ★ 2026-12-26（第五轮批判式审计轮 R5-8）★：审批 ID **不得**由时钟推导。
	//
	//	修复前：`apr_<UnixNano>` ⇒ **同一纳秒**内的并发创建 ⇒ **同 ID**
	//	⇒ `PutApproval` 是普通 map 赋值 ⇒ **后写覆盖先写**
	//	⇒ 一条申请**凭空消失**，且存活那条的 `requester` 被**别人**改写
	//	⇒ 自批禁令比的是**已被改写**的 requester ⇒ 攻击者得以裁决
	//	  「本该属于受害者」的审批（实测 PROBE-R5-AB：300 次并发创建
	//	  撞出 9 个同 ID；`creators=[alice bob]` 而库里只有 1 条）。
	//
	//	★ 修法：ID 走**密码学随机**（与 `newCallID` 同款口径）
	//	  ⇒ 碰撞概率可忽略 ⇒ 两条申请**必然**是两条记录。
	//	★ 兜底：随机源不可用时仍要**保证不碰撞** ⇒ 用
	//	  「时钟 ＋ 单调计数器」组合（同一进程内唯一）⇒ 不退化成纯时钟。
	in.ID = newApprovalID(now)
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
		// ★ 2026-12-26（第五轮批判式审计轮 R5-7）★：同时记**主体指纹**
		//	（不含 KeyID）⇒ 兄弟 key 代批能被识别（见 `approvalSubject`）。
		in.RequesterSubject = approvalSubject(id)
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
	// ★ 2026-12-26（第十三轮批判式审计轮 R13-1）★：**申请理由**是用户自填的
	//   自由文本 ⇒ 写响应面必须脱敏（与列表面同口径）。
	_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", c.gateway.maskApprovalForControl(in))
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

// approvalSubject 取身份的**主体指纹**（租户内的稳定主体标识）。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-7）★：为什么不能直接用 KeyID。
//
//	`approvalPrincipal` 在**没有 UserID** 时回退到 **KeyID**
//	⇒ 同租户内**每把 key 各自一个**主体标识
//	⇒ 自批禁令（比字符串）**永不触发** ⇒ **兄弟 key 互相代批**
//	⇒ 高敏工具的审批闸形同虚设（实测 PROBE-R5-AA）。
//
//	★ 口径：主体指纹取「**用户 / 组织 / 智能体**」这一层
//	  （**不含 KeyID**）：
//	· 有 `UserID` ⇒ 指纹 = `UserID`（与 `approvalPrincipal` 一致）。
//	· 无 `UserID` 但有 `OrgID`/`AgentID` ⇒ 指纹 = 该标识
//	  （同组织／同智能体的 key 视为**同一主体**）。
//	· 三者皆空 ⇒ 指纹 = **空串** ⇒ 视为「**主体不可辨**」
//	  ⇒ 业务 key 一律不得裁决（fail-closed，见裁决侧判据）。
//
//	★ 为什么这样能堵住兄弟 key：同一租户内、**没有 UserID** 的
//	  所有 key ⇒ 指纹**相同** ⇒ 代批被识别为「同主体自批」⇒ 403。
//	★ 边界：若租户内两把 key 属于**不同** `OrgID`/`AgentID`
//	  ⇒ 指纹不同 ⇒ 仍可互相代批 ⇒ 但那时它们本就是**不同主体**
//	  ⇒ 属既有「同租户多主体协作」语义 ⇒ 登记为遗留（见审计报告）。
func approvalSubject(id *Identity) string {
	if id == nil || id.Admin {
		return ""
	}
	switch {
	case id.UserID != "":
		return id.UserID
	case id.AgentID != "":
		return "agent:" + id.AgentID
	case id.OrgID != "":
		return "org:" + id.OrgID
	default:
		return ""
	}
}

// legacyApprovalSubject 从**存量**审批的 `Requester` 推断主体指纹。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-7）★：存量审批没有
//
//	`RequesterSubject` 字段 ⇒ 只能从 `Requester` 反推。
//
//	★ 判据：`Requester` 是**真实 UserID** ⇒ 指纹 = 它
//	  （与 `approvalSubject` 对有 UserID 的身份口径一致）。
//	★ `Requester` 是 **KeyID**（无 UserID 时的回退值）⇒ 指纹**不可辨**
//	  ⇒ 返回空串 ⇒ 裁决侧按 fail-closed 拒。
//	★ `Requester` 为空 ⇒ 同样不可辨 ⇒ 空串。
//
//	★ 2026-12-26（第六轮批判式审计轮 R6-2）★：**前缀判据不够**。
//
//	第五轮用「`key_` 前缀」区分 UserID 与 KeyID
//	（本地账本的 KeyID 确实是 `"key_" + hash[:16]`，见 `Gateway.IssueKey`）
//	⇒ 但**生产部署走的是共享验签路径**
//	（`cmd/gateway/mcp_shared_auth.go` ⇒ `SharedCredential.ID`
//	  ＝ `strconv.Itoa(info.ID)`）
//	⇒ 那条路径上的 KeyID 是**纯数字串**（如 `"42"`）
//	⇒ ⇒ 存量审批的 `Requester = "42"` 被**误判成真实 UserID**
//	⇒ ⇒ 主体指纹**变得可辨** ⇒ 兄弟 key（同一 OrgID、无 UserID）
//	  的存量审批**又能互相代批** ⇒ R5-7 的 fail-closed **被绕过**
//	（实测 PROBE-R6-G：裁决人主体 `"org:7"`、存量指纹 `"42"`
//	  ⇒ 判为「不同主体」⇒ 放行）。
//
//	★ 修法：**两条 KeyID 命名空间都认**（`key_` 前缀 **＋ 纯数字串**）
//	  ⇒ 数字串一律判为「KeyID ⇒ 主体不可辨」⇒ fail-closed 恢复。
//	★ 代价（刻意选择 fail-closed 一侧）：**纯数字的 UserID**
//	  在存量审批上也会被判为「不可辨」⇒ 业务 key 不能裁决它
//	  ⇒ 这是**窄的可用性代价**，方向与「主体不可辨 ⇒ 拒」一致。
func legacyApprovalSubject(requester string) string {
	requester = strings.TrimSpace(requester)
	if requester == "" {
		return ""
	}
	if isKeyIDShape(requester) {
		// ★ KeyID ⇒ 主体不可辨（不能据此断定「与裁决人不同主体」）。
		return ""
	}
	return requester
}

// isKeyIDShape 判定一个标识串**长得像不像**一把 key 的 ID。
//
// ★ 2026-12-26（第六轮批判式审计轮 R6-2）★：两条已知命名空间。
//
//	① **本地账本**：`Gateway.IssueKey` ⇒ `"key_" + HashSecret(...)[:16]`
//	  ⇒ 固定 `key_` 前缀。
//	② **共享验签**（生产路径）：`cmd/gateway/mcp_shared_auth.go`
//	  ⇒ `SharedCredential.ID = strconv.Itoa(info.ID)`
//	  ⇒ **纯数字串**（无任何前缀）。
//
//	★ 口径：两条都判为「像 KeyID」⇒ 主体**不可辨** ⇒ fail-closed。
//	  ⇒ 宁可**多拒一次**（纯数字 UserID 的存量审批要重新申请），
//	  也不**少拒一次**（兄弟 key 互相代批）。
func isKeyIDShape(id string) bool {
	if strings.HasPrefix(id, "key_") {
		return true
	}
	// ★ 纯数字串 ⇒ 共享验签路径的 KeyID 形状。
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return len(id) > 0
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

// approvalIDMu 是审批 ID 兜底计数器的锁。
var approvalIDMu sync.Mutex

// approvalIDCounter 是审批 ID 的**进程内单调计数器**（兜底路径用）。
var approvalIDCounter uint64

// newApprovalID 生成一条**不会碰撞**的审批 ID。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-8）★：为什么不能由时钟推导。
//
//	原实现是 `apr_<UnixNano>` ⇒ 同一纳秒内的并发创建得到**同一个 ID**
//	⇒ `PutApproval` 是普通 map 赋值 ⇒ **后写覆盖先写**
//	⇒ 一条申请凭空消失、存活那条的 `requester` 被别人改写
//	⇒ 自批禁令比的是**已被改写**的 requester
//	⇒ 攻击者得以裁决「本该属于受害者」的审批
//	（实测 PROBE-R5-AB：300 次并发创建撞出 9 个同 ID）。
//
//	★ 口径（与 `newCallID` 同款）：
//	· 首选**密码学随机**（6 字节）⇒ 碰撞概率可忽略。
//	· 随机源不可用 ⇒ 退化为「毫秒时钟 ＋ 进程内单调计数器」
//	  ⇒ 同一进程内**必然唯一**（计数器单调递增）⇒ 不再退化成纯时钟。
func newApprovalID(now time.Time) string {
	var b [6]byte
	if _, err := crand.Read(b[:]); err != nil {
		approvalIDMu.Lock()
		approvalIDCounter++
		seq := approvalIDCounter
		approvalIDMu.Unlock()
		return fmt.Sprintf("apr_%013x%06x", now.UnixMilli(), seq&0xffffff)
	}
	return fmt.Sprintf("apr_%013x%s", now.UnixMilli(), hex.EncodeToString(b[:]))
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
	status, err := decodeControlBody(w, r, &in)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge {
			_ = httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, "application/json", map[string]any{
				"error": "request body exceeds the control plane limit (65536 bytes)",
			})
			return
		}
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
	//
	// ★ 2026-12-26（第五轮批判式审计轮 R5-9）★：**状态机闸必须原子**。
	//
	//	修复前：状态检查（`approval.Status != ApprovalPending`）与
	//	写回（`PutApproval`）是**两个分离的动作**、中间没有锁
	//	⇒ 两个并发裁决都能读到 `pending` ⇒ 都能过闸 ⇒ 都能写成功
	//	⇒ **同一条审批被裁决两次**、且**两条** `approval_approved`
	//	  审计事件（实测 PROBE-R5-AC：30 轮里 5 轮出现 >1 次成功裁决；
	//	  `-race` 下 51/60 轮）。
	//
	//	修法：裁决走 `store.DecideApproval` ⇒ 「判状态 ＋ 改 ＋ 写」
	//	在**同一个临界区**里完成 ⇒ 并发裁决**只有一个**能过。
	//
	//	⇒ 下面的状态检查**保留**（作为可读性说明与负控锚点），
	//	  但**真正的闸**在存储层的临界区里。
	now := c.gateway.now()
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
	decidedBy := "admin"
	if id := controlIdentity(r); id != nil && !id.Admin {
		decidedBy = approvalPrincipal(id)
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
	//
	//	★ 2026-12-26（第五轮批判式审计轮 R5-9）★：**状态闸在前**。
	//	  已裁决的审批先按「已裁决」拒（`approval_already_decided`），
	//	  再走主体判定 ⇒ 拒绝**理由**不因主体判定而变
	//	  （既有 R3-17 的审计契约要求 `approval_already_decided`
	//	  事件仍带调用方归因）。
	if approval.Status != ApprovalPending {
		c.writeForbidden(w, controlIdentity(r), ScopeManage, controlScopes(r), "approval_already_decided")
		return
	}
	if id := controlIdentity(r); id != nil && !id.Admin {
		requester := approval.Requester
		principal := approvalPrincipal(id)
		subject := approvalSubject(id)
		// 申请人未知（历史审批）或与裁决人同主体 ⇒ 拒绝。
		//
		// ★ `requester == ""` 的历史审批无法证明「申请人 ≠ 裁决人」
		//   ⇒ 业务 key 一律不得裁决（fail-closed 方向）。
		//
		// ★ 2026-12-26（第五轮批判式审计轮 R5-7）★：**主体指纹**也参与判定。
		//
		//	修复前：只比 `requester == principal` ⇒ 无 UserID 时
		//	requester 是 **KeyID** ⇒ 兄弟 key 各自不同 ⇒ 禁令**永不触发**
		//	⇒ 同租户内两把无 UserID 的 key 可以**互相代批**
		//	⇒ 高敏工具的审批闸形同虚设（实测 PROBE-R5-AA：
		//	  keyB 裁决 keyA 的审批 status=200、keyA 随即用该审批
		//	  成功调用高敏工具）。
		//
		//	修法：主体指纹（**不含 KeyID**）相同 ⇒ 同主体 ⇒ 拒绝。
		//	★ 主体指纹为空（主体不可辨 / 存量审批无此字段）
		//	  ⇒ 业务 key 一律不得裁决（fail-closed）。
		if requester == "" || requester == principal {
			c.writeForbidden(w, id, ScopeManage, id.Scopes, "self_approval_denied")
			return
		}
		// ★ 存量审批（无 `RequesterSubject`）⇒ 主体指纹**不可辨**。
		//
		//	★ 为什么不直接拒：存量审批是**上线前**签发的、字段还不存在
		//	  ⇒ 一律拒 ⇒ 运维手里的一批**合法**审批全部作废
		//	  ⇒ 那是「修复引入的可用性事故」⇒ 必须给一条**窄**的出路。
		//
		//	★ 窄在哪：只对「`Requester` 是一个**真实的 UserID**」
		//	  的存量审批放行 —— 那条审批的申请人**已知**
		//	  ⇒ 与裁决人的主体指纹比一次即可。
		//	  ⇒ 兄弟 key（无 UserID）的存量审批**仍然**被拒
		//	  （它们的 requester 是 KeyID ⇒ 不可辨 ⇒ fail-closed）。
		legacySubject := approval.RequesterSubject
		if legacySubject == "" {
			legacySubject = legacyApprovalSubject(approval.Requester)
		}
		if subject == "" || legacySubject == "" || subject == legacySubject {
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
	//
	// ★ 2026-12-26（第五轮批判式审计轮 R5-9）★：裁决**原子化**。
	//
	//	「判状态 ＋ 改字段 ＋ 写回」必须落在**同一个临界区**
	//	⇒ 否则并发裁决可双双通过状态闸（实测 PROBE-R5-AC）。
	decided, err := c.gateway.store.DecideApproval(r.Context(), id, func(a *Approval) error {
		// ★ 状态闸在**临界区内**再判一次（外层那次只是可读性说明）。
		if a.Status != ApprovalPending {
			return fmt.Errorf("%w: approval %q is not pending (status=%s)", ErrConflict, id, a.Status)
		}
		a.Status = in.Decision
		a.DecidedAt = &now
		a.DecidedBy = decidedBy
		if in.ExpiresAt != nil {
			a.ExpiresAt = in.ExpiresAt
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrConflict) {
			// ★ 并发裁决的**失败方** ⇒ 状态已被别人改过 ⇒ 403。
			c.writeForbidden(w, controlIdentity(r), ScopeManage, controlScopes(r), "approval_already_decided")
			return
		}
		_ = httpx.WriteJSON(w, http.StatusInternalServerError, "application/json", map[string]any{"error": err.Error()})
		return
	}
	approval = decided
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
	// ★ 2026-12-26（第十三轮批判式审计轮 R13-1）★：裁决响应面同样脱敏
	//   （申请理由会被原样带回 ⇒ 与创建/列表两面同口径）。
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", c.gateway.maskApprovalForControl(*approval))
}

// ---------------------------------------------------------------------------
// 审计
// ---------------------------------------------------------------------------

func (c *ControlPlane) handleAudit(w http.ResponseWriter, r *http.Request) {
	// ★ 2026-12-27（第十六轮批判式审计轮 R16-1）★：**过滤面与
	// `AuditFilter` 的字段集同形** ⇒ ⇒ 同一个过滤器**只有一个**装配点。
	//
	//	根因：此前 `handleAudit` **手抄**了一份**更短**的过滤维度
	//	  （只有 `user_id` / `key_id` / `tool` / `adapter` / `kind` /
	//	    `outcome` 六个）⇒ ⇒ 而 `AuditFilter` 有**十四个**维度
	//	  ⇒ ⇒ 其余八个维度（`org_id` / `department` /
	//	    `application_code` / `client_profile` / `workload_id` /
	//	    `team` / `capability` / `work` / `sensitivity`）被
	//	  **静默忽略** ⇒ ⇒ **不是零命中，是「以为过滤了、其实没过滤」**
	//	  ⇒ ⇒ 运维按 `org_id` 查 ⇒ 拿回**别的组织**的事件
	//	  ⇒ ⇒ 而 HTTP 200 + 一屏事件 ⇒ 看着像「查到了」。
	//
	//	实测 PROBE-R16-A：`GET /mcp/control/audit?org_id=org-A`
	//	  ⇒ 返回 **2** 条事件（`org-A` 与 `org-B` 各一条）
	//	  ⇒ ⇒ 而**已接线**的 `?tool=tool-A` ⇒ 返回 **1** 条 ⇒ 对照清晰。
	//
	//	★ 为什么不能「补几个字段」★：
	//	  历轮的口径分裂（第六轮的 adapter/工具、第十三轮的审批…）
	//	  全部源于「同一份过滤器在两处各手抄一次」⇒ ⇒ 本轮**改口径**
	//	  ⇒ **两个查询面共用同一个装配函数** ⇒ ⇒ 以后新增维度
	//	  **不可能**再分裂（新增只改一处）。
	//
	//	★ 边界：`Limit` 的默认值仍由本函数决定（`analysisFilterFromRequest`
	//	  不设 limit ⇒ 分析面要全量）⇒ ⇒ 两个面的 limit 语义**有意不同**。
	filter, err := analysisFilterFromRequest(r, c.auditTenant(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	filter.Limit = 100
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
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
	// ★ 2026-12-27（第十七轮批判式审计轮 R17-1）★：**导出面**也是
	//	审计查询面 ⇒ ⇒ 必须与 `/audit` / `/analysis` **共用同一个
	//	过滤器装配函数** ⇒ ⇒ 否则「以为过滤了、其实没过滤」。
	//
	//	根因：第十六轮 R16-1 把 `/audit` 改成了共用
	//	  `analysisFilterFromRequest` ⇒ ⇒ **方向完全正确**
	//	  ⇒ ⇒ 但**那份「同一个过滤器只有一个装配点」的承诺只兑现了
	//	    两个面** ⇒ ⇒ **第三个装配点被漏掉**：
	//	    `handleAuditExport` 仍手写
	//	    `AuditFilter{TenantID: c.auditTenant(r)}`
	//	  ⇒ ⇒ 运维在导出 URL 上加 `?org_id=org-A` ⇒ ⇒ **静默忽略**
	//	  ⇒ ⇒ 导出的是**整个租户**的事件 ⇒ ⇒ 拿着导出文件去做
	//	    SIEM 对账 ⇒ ⇒ **按组织切片的结论是错的**。
	//
	//	实测 PROBE-R17-A：`GET /mcp/control/audit/export?org_id=org-A`
	//	  ⇒ 回出 **org-B** 的事件行（`org-A` 的那一行没出现）
	//	  ⇒ ⇒ 而同一租户下 `/audit?org_id=org-A` **正确**只回 org-A。
	//
	//	★ 为什么这是**本轮（第十六轮）修法自身的漏** ★：
	//	  R16-1 的原话是「两个查询面共用同一个装配函数 ⇒ ⇒ 以后新增
	//	  维度**不可能**再分裂（新增只改一处）」⇒ ⇒ 而「新增维度只改
	//	  一处」确实做到了 ⇒ ⇒ 但「**新增一个查询面**」这条路径
	//	  **没被覆盖** ⇒ ⇒ 第三个面**又手抄了一次** ⇒ ⇒
	//	  ⇒ **同一个洞的第十七轮形态**（历轮反复复发的那一个）。
	//
	//	★ 为什么导出面**必须**支持同一套过滤维度 ★：
	//	  `/audit/export` 是 **SIEM 友好**的 NDJSON 导出面
	//	  （`docs/mcp-gateway/03-legacy-merge-map.md` 第 38 项）
	//	  ⇒ ⇒ 而 SIEM 侧的切片口径**必须**与查询面**一致**
	//	  ⇒ ⇒ 否则「查出来的」与「导出来的」不是同一批事件
	//	  ⇒ ⇒ 对账口径分裂。
	//
	//	★ 边界 ★：
	//	  · **limit 语义有意不同** ⇒ ⇒ 导出面**不设 limit**
	//	    （导出的是**全量**已保留事件 ⇒ ⇒ 与 `/analysis` 同款）
	//	  · **响应头**仍是 `application/x-ndjson`（既有契约不变）
	//  · 非法 `sensitivity` / `since` / `until` ⇒ ⇒ **400**
	//    （与另两个面**同款**⇒ ⇒ 口径同形 ⇒ 不再是「导出面独有的
	//      宽松」）
	filter, err := analysisFilterFromRequest(r, c.auditTenant(r))
	if err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": err.Error()})
		return
	}
	filter.Limit = 0
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	bw := bufio.NewWriter(w)
	defer func() { _ = bw.Flush() }()
	if _, err := c.gateway.audit.ExportFilteredJSONL(bw, filter); err != nil {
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
