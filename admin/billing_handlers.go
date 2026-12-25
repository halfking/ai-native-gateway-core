package admin

// 2026-11-29 billing 引擎插件化接线包（12h 审计 §三.A 处置方案 + handoff
// 「分层计费系统工作交接文档」任务 7/8）：把 maas/billing.AdminAPI 的六个
// 管理方法绑成 HTTP handlers 挂进 admin mux。
//
// 角色面：全部 super_admin——这是财务敏感操作面（改费率/买套餐/扣增值包），
// 与同树的 /api/admin/bills/* 同级（P0-2 先例），走 h.superAdmin 包装。
//
// 降级语义：billing 组件未装配（nil）⇒ 503 "billing not configured"，
// 不 404——端点存在性与装配状态分开表达（与 handleSalesSellable 同款）。
//
// 路由（REST 风格，复用 maas/billing 包注释里的既有路径约定）：
//   GET   /api/admin/billing/configs/{tenantID}      读配置（扁平 snake_case）
//   PUT   /api/admin/billing/configs/{tenantID}      写配置（全量替换 engine_config）
//   PATCH /api/admin/billing/configs/{tenantID}      写配置（缺省字段沿用既有配置）
//   GET   /api/admin/billing/modes                   可用计费模式
//   GET   /api/admin/billing/plans?active_only=      套餐列表
//   POST  /api/admin/billing/plans                   建套餐（201）
//   GET   /api/admin/billing/quotas/{tenantID}       配额使用（?period=current|YYYY-MM）
//   POST  /api/admin/billing/booster-packs           购买增值包（201）
//   GET   /api/admin/billing/booster-packs/{tenantID} 增值包列表

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/maas/billing"
)

// billingAdmin 将 billing.AdminAPI 挂进 Handler 的桥接结构。
// 组件可分别注入（main 装配序决定哪些可用），nil ⇒ 对应面 503。
type billingAdmin struct {
	api *billing.AdminAPI
}

// setBillingAdmin 由 main 装配时调用（SetBillingAdmin）。
func (h *Handler) SetBillingAdmin(api *billing.AdminAPI) {
	h.billingAdmin = &billingAdmin{api: api}
}

// newBillingAdminFromDB 兜底装配：只有 DB 池时也能提供部分只读面
// （loader/cache/quota/pack 未注入的方法各自 503）。
func newBillingAdminFromDB(pool *pgxpool.Pool) *billing.AdminAPI {
	return billing.NewAdminAPI(pool, nil, nil, nil, nil, nil)
}

// registerBillingRoutes 挂载计费管理面（db 就绪时才调用——调用点在
// RegisterRoutes 的 if h.db != nil 块内，与 bills/sales 同级）。
func (h *Handler) registerBillingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/billing/configs/", h.superAdmin(h.handleBillingConfig))
	mux.HandleFunc("/api/admin/billing/modes", h.superAdmin(h.handleBillingModes))
	mux.HandleFunc("/api/admin/billing/plans", h.superAdmin(h.handleBillingPlans))
	mux.HandleFunc("/api/admin/billing/quotas/", h.superAdmin(h.handleBillingQuota))
	mux.HandleFunc("/api/admin/billing/booster-packs", h.superAdmin(h.handleBillingPackCreate))
	mux.HandleFunc("/api/admin/billing/booster-packs/", h.superAdmin(h.handleBillingPackList))

	// 2026-12-06 套餐产品管理（tokenplan/api 两种类型）
	// 2026-12-08: 由 h.superAdmin 改为双角色中间件（super_admin/admin_key 全权；
	// tenant_admin 只读套餐目录）—— 语义见 subscriptionPlanAccessDecision。
	mux.HandleFunc("/api/admin/subscription-plans", h.subscriptionPlanTenantAdmin(h.handleSubscriptionPlans))
	mux.HandleFunc("/api/admin/subscription-plans/", h.subscriptionPlanTenantAdmin(h.handleSubscriptionPlans))
	mux.HandleFunc("POST /api/admin/tenants/{tenant_id}/subscribe", h.superAdmin(h.handleTenantSubscribe))
	mux.HandleFunc("GET /api/admin/tenants/{tenant_id}/subscription", h.superAdmin(h.handleTenantSubscription))

	// 2026-12-06 用量统计汇总（租户/组织/用户三级）
	// 2026-12-23 权限层级：改用 admin 认证包装 + handleUsageStats 内部范围校验
	// （super/admin_key 任意；tenant_admin 本租户；org_admin 本组织）。
	mux.HandleFunc("GET /api/admin/billing/usage-stats", h.admin(h.handleUsageStats))
	mux.HandleFunc("GET /api/admin/billing/scope-report", h.admin(h.handleScopeReport))

	// 2026-12-23 统一台账与逐层下钻（租户 → 组织 → 用户 → 请求明细）
	mux.HandleFunc("GET /api/admin/ledger/report", h.superAdmin(h.handleLedgerReport))

	// 2026-12-08 组织用量趋势API（三级配额体系 P1 任务 #1）
	// 组织管理员查看本组织的用量趋势和用户列表
	mux.HandleFunc("GET /api/org/{org_id}/usage-trends", h.admin(h.orgUsageTrendsHandler))
	mux.HandleFunc("GET /api/org/{org_id}/users", h.admin(h.orgUsersListHandler))
}

// billingAPI 取桥接的 AdminAPI；未装配时写 503 并返回 nil。
func (h *Handler) billingAPI(w http.ResponseWriter) *billing.AdminAPI {
	if h.billingAdmin == nil || h.billingAdmin.api == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "billing not configured", nil)
		return nil
	}
	return h.billingAdmin.api
}

// ── 计费配置 ─────────────────────────────────────────────────────────

// billingConfigResponse 是 GET 配置的对外形状。
//
// 2026-12-16 核实修复（写路径断链 #4）：前端（windowQuota.ts#getBillingConfig）
// 按顶层 snake_case 读 {tenant_id, billing_mode, plan_id, engine_config}；
// 原先直接序列化 billing.BillingConfig（无 json tag ⇒ Go 字段名）且包在
// {"config":…} 里 ⇒ 前端恒读 undefined。这里做显式 DTO，不动 BillingConfig
// 自身的 JSON（缓存序列化依赖原形状）。
type billingConfigResponse struct {
	TenantID        string                 `json:"tenant_id"`
	BillingMode     billing.BillingMode    `json:"billing_mode"`
	PlanID          *int64                 `json:"plan_id,omitempty"`
	EngineConfig    map[string]interface{} `json:"engine_config"`
	CachePriority   int                    `json:"cache_priority"`
	CacheTTLSeconds int                    `json:"cache_ttl_seconds"`
	PreloadHint     bool                   `json:"preload_hint"`
}

func (h *Handler) handleBillingConfig(w http.ResponseWriter, r *http.Request) {
	api := h.billingAPI(w)
	if api == nil {
		return
	}
	tenantID := strings.TrimPrefix(r.URL.Path, "/api/admin/billing/configs/")
	tenantID = strings.Trim(tenantID, "/")
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required in path", nil)
		return
	}

	switch r.Method {
	case http.MethodGet:
		cfg, err := api.GetBillingConfig(r.Context(), tenantID)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusNotFound, "billing config not found: "+err.Error(), nil)
			return
		}
		engineConfig := cfg.EngineConfig
		if engineConfig == nil {
			engineConfig = map[string]interface{}{}
		}
		respPkg.WriteJSON(w, http.StatusOK, billingConfigResponse{
			TenantID:        cfg.TenantID,
			BillingMode:     cfg.BillingMode,
			PlanID:          cfg.PlanID,
			EngineConfig:    engineConfig,
			CachePriority:   cfg.CacheHint.Priority,
			CacheTTLSeconds: int(cfg.CacheHint.TTL.Seconds()),
			PreloadHint:     cfg.CacheHint.PreloadHint,
		})

	case http.MethodPut, http.MethodPatch:
		var req billing.UpdateBillingConfigRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), nil)
			return
		}
		// 路径参数是权威（body 里的 tenant_id 忽略，防错位写）。
		req.TenantID = tenantID
		req.Partial = r.Method == http.MethodPatch
		if err := api.UpdateBillingConfig(r.Context(), &req); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "update billing config: "+err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "updated"})

	default:
		w.Header().Set("Allow", "GET, PUT, PATCH")
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// ── 计费模式 ─────────────────────────────────────────────────────────

func (h *Handler) handleBillingModes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	api := h.billingAPI(w)
	if api == nil {
		return
	}
	resp, err := api.ListBillingModes(r.Context())
	if err != nil {
		writeInternalErr(w, "list billing modes failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// ── 套餐 ─────────────────────────────────────────────────────────────

func (h *Handler) handleBillingPlans(w http.ResponseWriter, r *http.Request) {
	api := h.billingAPI(w)
	if api == nil {
		return
	}
	switch r.Method {
	case http.MethodGet:
		activeOnly := r.URL.Query().Get("active_only") != "false"
		resp, err := api.ListPlans(r.Context(), activeOnly)
		if err != nil {
			writeInternalErr(w, "list plans failed", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, resp)

	case http.MethodPost:
		var req billing.CreatePlanRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), nil)
			return
		}
		id, err := api.CreatePlan(r.Context(), &req)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "create plan: "+err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusCreated, map[string]int64{"plan_id": id})

	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// ── 配额使用 ─────────────────────────────────────────────────────────

func (h *Handler) handleBillingQuota(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	// ★ 只读子路径在取 billingAPI（可 503）**之前**分流——它们走 policyDB，
	//   不依赖 billing 引擎装配：
	//     GET …/quotas/{tenant}/summary      （2026-12-06 N1 三档配额聚合）
	//     GET …/quotas/{tenant}/window-trend （2026-12-16 真实 7 天用量趋势，替掉前端 Math.random）
	if parts := strings.SplitN(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/billing/quotas/"), "/"), "/", 2); len(parts) == 2 {
		switch parts[1] {
		case "summary":
			h.handleBillingThreeTierSummary(w, r, parts[0])
			return
		case "window-trend":
			h.handleWindowQuotaTrend(w, r, parts[0])
			return
		}
	}
	api := h.billingAPI(w)
	if api == nil {
		return
	}
	tenantID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/billing/quotas/"), "/")
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required in path", nil)
		return
	}
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "current"
	}
	// ?window=five_hour|weekly|monthly（2026-12-03 套餐窗口轮）：窗口读数
	// 形态——与月度读数同端点分流，租户的窗口限额/已用/策略一次看全。
	if windowParam := r.URL.Query().Get("window"); windowParam != "" {
		resp, err := api.GetWindowQuotaUsage(r.Context(), tenantID, windowParam)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "get window quota usage: "+err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, resp)
		return
	}
	resp, err := api.GetQuotaUsage(r.Context(), tenantID, period)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "get quota usage: "+err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// ── 增值包 ───────────────────────────────────────────────────────────

func (h *Handler) handleBillingPackCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	api := h.billingAPI(w)
	if api == nil {
		return
	}
	var req billing.PurchasePackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), nil)
		return
	}
	id, err := api.PurchasePack(r.Context(), &req)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "purchase pack: "+err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusCreated, map[string]int64{"pack_id": id})
}

func (h *Handler) handleBillingPackList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	api := h.billingAPI(w)
	if api == nil {
		return
	}
	tenantID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/billing/booster-packs/"), "/")
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required in path", nil)
		return
	}
	resp, err := api.ListPacks(r.Context(), tenantID)
	if err != nil {
		writeInternalErr(w, "list packs failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// billingPageParam 保留给后续分页扩展（ListPacks 目前全量返回）。
var _ = strconv.Itoa
