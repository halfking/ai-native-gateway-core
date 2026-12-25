package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sync/errgroup"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/licensing"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
	"github.com/kaixuan/llm-gateway-go/settings"
)

type tenantInfo struct {
	Code         string    `json:"code"`
	Name         string    `json:"name"`
	Status       string    `json:"status"`
	Description  string    `json:"description"`
	ContactEmail string    `json:"contact_email"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`

	// Aggregate stats (populated for list/detail)
	UserCount     int     `json:"user_count,omitempty"`
	APIKeyCount   int     `json:"api_key_count,omitempty"`
	Requests7d    int64   `json:"requests_7d,omitempty"`
	Tokens7d      int64   `json:"tokens_7d,omitempty"`
	Credits7d     int64   `json:"credits_7d,omitempty"`
	Cost7d        float64 `json:"cost_7d_usd,omitempty"`
	TotalRequests int64   `json:"total_requests,omitempty"`

	// 三级配额制（2026-11-27）：租户钱包余额（/tenants 列表余额列的数据源）。
	Wallet *orgWalletInfo `json:"wallet,omitempty"`
}

// orgWalletInfo 租户/组织钱包展示行（balance/limit NULL=不限制沿用 budget_usd 先例）。
type orgWalletInfo struct {
	BalanceCredits     *int64 `json:"balance_credits"`
	CreditLimitCredits *int64 `json:"credit_limit_credits"`
	CreditPolicy       string `json:"credit_policy"`
}

type createTenantRequest struct {
	Code         string `json:"code"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	Description  string `json:"description"`
	ContactEmail string `json:"contact_email"`
}

type updateTenantRequest struct {
	Name         *string `json:"name"`
	Status       *string `json:"status"`
	Description  *string `json:"description"`
	ContactEmail *string `json:"contact_email"`
}

type createTenantResponse struct {
	tenantInfo
	DefaultAdmin    *userInfo `json:"default_admin,omitempty"`
	InitialPassword string    `json:"initial_password,omitempty"`
}

type tenantModelBreakdown struct {
	Model    string  `json:"model"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Credits  int64   `json:"credits"`
	Cost     float64 `json:"cost_usd"`
}

type tenantAppBreakdown struct {
	AppCode  string  `json:"application_code"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Credits  int64   `json:"credits"`
	Cost     float64 `json:"cost_usd"`
}

// tenantDailyStat — 租户统计按天时序行（2026-09-30 统计 UI 优化轮）。
// 无流量日由 SQL generate_series 左连接补零，前端趋势图拿到连续序列。
type tenantDailyStat struct {
	Date     string  `json:"date"` // YYYY-MM-DD
	Requests int64   `json:"requests"`
	Success  int64   `json:"success"`
	Errors   int64   `json:"errors"`
	Tokens   int64   `json:"tokens"`
	Credits  int64   `json:"credits"`
	Cost     float64 `json:"cost_usd"`
}

const tenantValidStatuses = "active|trial|suspended|expired|disabled"

// isValidTenantStatus checks if status is one of 5 allowed values.
func isValidTenantStatus(s string) bool {
	for _, v := range strings.Split(tenantValidStatuses, "|") {
		if v == s {
			return true
		}
	}
	return false
}

// isValidTenantCode validates tenant code format: 2-64 chars, lowercase ASCII
// letters/digits, hyphens, underscores. Must start with a letter or digit.
// No spaces, no Unicode, no uppercase - prevents injection and path traversal.
var tenantCodeBuf [256]bool

func init() {
	for c := 'a'; c <= 'z'; c++ {
		tenantCodeBuf[c] = true
	}
	for c := '0'; c <= '9'; c++ {
		tenantCodeBuf[c] = true
	}
	tenantCodeBuf['-'] = true
	tenantCodeBuf['_'] = true
}

// isValidTenantCode returns true if code is a valid tenant identifier:
// 2-64 chars, starts with [a-z0-9], only [a-z0-9_-] after.
func isValidTenantCode(code string) bool {
	if len(code) < 2 || len(code) > 64 {
		return false
	}
	// First char must be alphanumeric (not - or _)
	first := code[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for i := 0; i < len(code); i++ {
		if !tenantCodeBuf[code[i]] {
			return false
		}
	}
	return true
}

// handleTenants dispatches /api/admin/tenants and /api/admin/tenants/{code}/*
//
// 权限（2026-12-23 权限层级）：
//   - super_admin / admin_key：全部路由；
//   - tenant_admin：仅本租户的只读详情（GET /tenants/{code}）＋ 本级额度
//     管理（wallet、period-quotas）；创建/列举租户与其他子路由保持 403。
//   - 其余角色：403。
func (h *Handler) handleTenants(w http.ResponseWriter, r *http.Request) {
	// 角色权限闸必须先于 db 守卫（user_visibility_test 规约）：无权者永远 403，
	// 不因部署缺库退化成 503。

	// Strip /api/admin/tenants prefix
	path := strings.TrimPrefix(r.URL.Path, "/api/admin/tenants")
	path = strings.Trim(path, "/")

	// 先解析 {code}/{sub} 供权限闸判断（原先在 path=="" 之后才拆）。
	var gateCode, gateSub string
	if path != "" {
		gparts := strings.SplitN(path, "/", 2)
		gateCode = gparts[0]
		if len(gparts) > 1 {
			gateSub = gparts[1]
		}
	}
	if isModelPoliciesSubResource(gateSub) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "tenant model policy requires super_admin", nil)
		return
	}
	if auth := GetAuthContext(r); auth != nil && !auth.HasRole("super_admin") && !auth.HasRole("admin_key") {
		if !auth.HasRole("tenant_admin") {
			respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin role required for this endpoint", nil)
			return
		}
		if gateCode == "" || gateCode != auth.TenantID {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only access own tenant", nil)
			return
		}
		if gateSub == "" && r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only view own tenant", nil)
			return
		}
		if gateSub != "" && gateSub != "wallet" && gateSub != "period-quotas" {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant_admin can only manage own tenant wallet and quotas", nil)
			return
		}
	}

	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	if path == "" {
		// /api/admin/tenants
		switch r.Method {
		case http.MethodGet:
			h.listTenantsAdmin(w, r)
		case http.MethodPost:
			h.createTenant(w, r)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}

	// /api/admin/tenants/{code}[/{sub}]
	parts := strings.SplitN(path, "/", 2)
	code := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}

	if sub == "" {
		// /api/admin/tenants/{code}
		switch r.Method {
		case http.MethodGet:
			h.getTenant(w, r, code)
		case http.MethodPatch:
			h.updateTenant(w, r, code)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}

	// /api/admin/tenants/{code}/users|keys|stats|model-policies[/{check|audit|{id}...}]
	// sub is the SplitN tail, so for "/tenants/{code}/model-policies/audit"
	// sub == "model-policies/audit". We must match the prefix, not the bare
	// string, otherwise /check and /audit fall through to the unknown-sub-resource
	// branch (incident 2026-06-23: "unknown sub-resource: model-policies/audit"
	// on page load + "method not allowed" on /check).
	if isModelPoliciesSubResource(sub) {
		h.handleTenantModelPolicies(w, r, code)
		return
	}
	if isRecordingConsentSubResource(sub) {
		h.handleTenantRecordingConsent(w, r, code, sub)
		return
	}
	// 2026-12-16 核实修复（缺口 #7）：租户级信用上限/策略写点
	// GET/PATCH /api/admin/tenants/{code}/wallet（此前只有 maas 包内
	// UpdateTenantCreditLimit/Policy 两个零调用函数，UI 无处可写）。
	if sub == "wallet" {
		h.handleTenantWallet(w, r, code)
		return
	}
	// 2026-12-23 管理台三级额度与用量轮：租户级周期性额度（daily/weekly/monthly）。
	if sub == "period-quotas" {
		h.handleTenantPeriodQuotas(w, r, code)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	switch sub {
	case "users":
		h.listTenantUsers(w, r, code)
	case "keys":
		h.listTenantKeys(w, r, code)
	case "stats":
		h.getTenantStats(w, r, code)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown sub-resource: "+sub, nil)
	}
}

// isModelPoliciesSubResource reports whether the SplitN tail names the
// model-policies sub-tree (with or without a deeper path like /audit,
// /check, /{id}/undelete). Extracted as a pure helper so the routing rule
// is unit-testable without a DB pool (the handleTenants db guard otherwise
// short-circuits to 503 before routing is observable in tests).
//
// Pre-fix this matched only `sub == "model-policies"`, which silently
// dropped every /model-policies/{deeper} request.
func isModelPoliciesSubResource(sub string) bool {
	return sub == "model-policies" || strings.HasPrefix(sub, "model-policies/")
}

// ── listTenants: GET /api/admin/tenants ──────────────────────────

func (h *Handler) listTenantsAdmin(w http.ResponseWriter, r *http.Request) {
	// 2026-10-03：列表主查询和 7 天用量富化**必须用不同的预算**。
	//
	// 原来两者共用同一个 5s ctx，而 attachTenantUsage7d 那条聚合在真实数据量下
	// 要 20s+（request_logs_with_current_month 7 天 32 万行）。于是每次打开
	// /api/admin/tenants 都先白等满 5 秒，富化再被 ctx 掐断、用量列永远为空 ——
	// 代价全付了，收益一点没拿到（实测 duration_ms=5001，HTTP 仍 200）。
	//
	// 主查询保持 5s（它本身 12ms，预算只是兜底）；富化单独给 1.5s 且**不阻塞**
	// 列表返回：查不到就按 0 渲染，并在服务端留痕。页面对运营的价值来自租户名单，
	// 7 天用量是锦上添花，不该拖住前者。
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// ★ 2026-12-17（Casdoor 统一决策轮）：管理台统一读本地表（含 Casdoor 目录镜像）。
	//
	// 原「Casdoor 双路由」（request 期直连 Casdoor GetOrganizations + 本地统计富化）
	// 已退役：Casdoor 组织/用户由 pkg/authplugin/casdoor/directory_sync.go 周期镜像进
	// 本地 tenants/users 表 ⇒ 本端点与 native 模式**同一条查询路径**（status 五值
	// 过滤、量统计、钱包 JOIN 全部一致），不再有「Casdoor 组织无 status 字段 ⇒
	// 取值域收窄成 active 单值」的语义分叉。

	statusFilter := queryString(r, "status")
	where := "1=1"
	args := []any{}
	if statusFilter != "" {
		where = "status = $1"
		args = append(args, statusFilter)
	}

	rows, err := h.db.Query(ctx, `
		SELECT t.code, t.name, t.status, t.description, t.contact_email,
		       t.created_at, t.updated_at,
		       COALESCE(u.user_count, 0) AS user_count,
		       COALESCE(k.key_count, 0) AS key_count,
		       COALESCE(k.total_requests, 0) AS total_requests,
		       COALESCE(w.balance_credits, 0),
		       w.credit_limit_credits,
		       COALESCE(w.credit_policy, 'warn')
		FROM tenants t
		LEFT JOIN (
			SELECT tenant_id, COUNT(*) AS user_count
			FROM users GROUP BY tenant_id
		) u ON u.tenant_id = t.code
		LEFT JOIN (
			SELECT tenant_id,
			       COUNT(*) AS key_count,
			       SUM(COALESCE(total_requests, 0)) AS total_requests
			FROM api_keys GROUP BY tenant_id
		) k ON k.tenant_id = t.code
		LEFT JOIN tenant_credit_wallets w ON w.tenant_id = t.code
		WHERE `+where+`
		ORDER BY t.code
	`, args...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	tenants := make([]tenantInfo, 0)
	for rows.Next() {
		var t tenantInfo
		var balance int64
		var limit *int64
		var policy string
		if err := rows.Scan(&t.Code, &t.Name, &t.Status, &t.Description, &t.ContactEmail,
			&t.CreatedAt, &t.UpdatedAt, &t.UserCount, &t.APIKeyCount, &t.TotalRequests,
			&balance, &limit, &policy); err != nil {
			warnRowSkip("tenants.list", err)
			continue
		}
		b := balance
		t.Wallet = &orgWalletInfo{BalanceCredits: &b, CreditLimitCredits: limit, CreditPolicy: policy}
		tenants = append(tenants, t)
	}
	if writeAggRowsErr(w, r.Context(), "tenants.list", rows.Err()) {
		return
	}
	if tenants == nil {
		tenants = []tenantInfo{}
	}
	// 富化用独立且更短的预算：不占用列表主查询的 5s，也不把整页拖到超时。
	// 派生自 r.Context() 而非 ctx，这样列表主查询的 cancel() 不会连带掐掉它。
	usageCtx, usageCancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer usageCancel()
	h.attachTenantUsage7d(usageCtx, tenants)
	respPkg.WriteJSON(w, http.StatusOK, tenants)
}

// attachTenantUsage7d fills 7-day credits (tenant billing) + cost_usd (upstream) from request_logs.
func (h *Handler) attachTenantUsage7d(ctx context.Context, tenants []tenantInfo) {
	if len(tenants) == 0 {
		return
	}
	codes := make([]string, len(tenants))
	idx := make(map[string]int, len(tenants))
	for i, t := range tenants {
		codes[i] = t.Code
		idx[t.Code] = i
	}
	rows, err := h.db.Query(ctx, `
		SELECT tenant_id,
		       COUNT(*)::bigint,
		       COALESCE(SUM(COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(credits_charged, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(cost_usd, 0)), 0)::float8
		FROM request_logs_with_current_month
		WHERE tenant_id = ANY($1)
		  AND ts >= now() - INTERVAL '7 days'
		GROUP BY tenant_id
	`, codes)
	if err != nil {
		// 静默 return 会让「超时降级」和「这个租户确实没用量」长得一模一样。
		// 这里必须留痕：调用方只差一个 0 值，看不出来源。
		slog.Warn("tenants 7d usage enrichment failed; fields left at zero",
			"error", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var reqs, tokens, credits int64
		var cost float64
		if err := rows.Scan(&code, &reqs, &tokens, &credits, &cost); err != nil {
			warnRowSkip("tenants.attachUsage7d", err)
			continue
		}
		if i, ok := idx[code]; ok {
			tenants[i].Requests7d = reqs
			tenants[i].Tokens7d = tokens
			tenants[i].Credits7d = credits
			tenants[i].Cost7d = cost
		}
	}
	// 富化降级通道（无 ResponseWriter）：查询失败时上面已经直接 return，
	// 迭代中断同样不能静默——留痕后按已取到的租户继续，不把 7 天用量升格成
	// listTenants 的 500。
	if rerr := rows.Err(); rerr != nil {
		slog.Warn("tenants usage 7d enrichment iteration aborted; fields degraded", "error", rerr)
	}
}

// ── createTenant: POST /api/admin/tenants ─────────────────────────

func (h *Handler) createTenant(w http.ResponseWriter, r *http.Request) {
	var req createTenantRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.Name) == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "code and name are required", nil)
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	req.Name = strings.TrimSpace(req.Name)
	if !isValidTenantCode(req.Code) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "code must be 2-64 chars, lowercase alphanumeric, hyphens or underscores only", nil)
		return
	}
	if req.Status != "" && !isValidTenantStatus(req.Status) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "status must be one of: "+tenantValidStatuses, nil)
		return
	}
	if req.Status == "" {
		req.Status = "active"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// 2026-07-21: Community mode tenant limit guard (issue: docs/TODO_COMMUNITY_MODE.md).
	// In community mode (license missing/expired/unactivated) the gateway
	// caps tenants at licensing.MaxCommunityTenants. Reject new tenants
	// above that cap with 403 so the operator gets a clear upgrade hint
	// instead of a silent half-configured instance.
	if err := h.checkCommunityTenantLimit(ctx); err != nil {
		var cmErr *CommunityTenantLimitError
		if errors.As(err, &cmErr) {
			respPkg.WriteJSONError(w, http.StatusForbidden, cmErr.Error(), nil)
			return
		}
		// DB failure — log + 500 (do not silently bypass limit)
		writeInternalErr(w, "community mode limit check failed", err)
		return
	}

	adminUsername := DefaultTenantAdminUsername(req.Code)
	initialPassword := GenerateTenantAdminPassword(req.Code)
	hash, err := bcrypt.GenerateFromPassword([]byte(initialPassword), bcrypt.DefaultCost)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "password hash failed", nil)
		return
	}
	displayName := req.Name + " 管理员"
	if req.ContactEmail != "" {
		displayName = req.Name + " Admin"
	}

	// ── Casdoor 双写（体系一：Casdoor 是组织/身份权威源）────────────────────
	// 见 admin/provider_write.go：仅 registry 选中 casdoor manager 时启用。
	// 顺序：Casdoor 建组织（含默认应用 — Casdoor 要求组织至少一个应用才能建用户）
	// → 本地事务（租户 + 默认组织 + 默认管理员）→ Casdoor 建默认管理员 → 链。
	// 任一步失败：尽量补偿（删 Casdoor 组织 + 回滚本地已提交的半成品租户）。
	tm := h.casdoorTenantManager()
	um := h.casdoorUserManager()
	casdoorTenantCreated := false
	compensateCasdoorTenant := func() {
		if !casdoorTenantCreated || tm == nil {
			return
		}
		cctx, ccancel := context.WithTimeout(context.Background(), providerWriteTimeout)
		defer ccancel()
		if derr := tm.DeleteTenant(cctx, req.Code); derr != nil {
			slog.Warn("createTenant: compensate delete casdoor organization failed",
				"code", req.Code, "error", derr)
		}
	}
	if tm != nil {
		// 本地 code 预检：已存在的 code 不得到 Casdoor 建孤儿组织
		var exists bool
		if qerr := h.tenantDB().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`, req.Code).Scan(&exists); qerr != nil {
			writeInternalErr(w, "check tenant code failed", qerr)
			return
		}
		if exists {
			respPkg.WriteJSONError(w, http.StatusConflict, "tenant code already exists", nil)
			return
		}
		if _, terr := tm.CreateTenant(ctx, &authplugin.CreateTenantRequest{
			ID:          req.Code,
			Name:        req.Name,
			DisplayName: req.Name,
		}); terr != nil {
			if errors.Is(terr, authplugin.ErrConflict) {
				respPkg.WriteJSONError(w, http.StatusConflict, "tenant code already exists", nil)
				return
			}
			writeProviderWriteError(w, "create tenant", terr)
			return
		}
		casdoorTenantCreated = true
	}

	tx, err := h.tenantDB().Begin(ctx)
	if err != nil {
		compensateCasdoorTenant()
		writeInternalErr(w, "transaction start failed", err)
		return
	}
	//nolint:errcheck // deferred rollback, best-effort
	defer tx.Rollback(ctx)

	var t tenantInfo
	err = tx.QueryRow(ctx, `
		INSERT INTO tenants (code, name, status, description, contact_email)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING code, name, status, description, contact_email, created_at, updated_at
	`, req.Code, req.Name, req.Status, req.Description, req.ContactEmail).Scan(
		&t.Code, &t.Name, &t.Status, &t.Description, &t.ContactEmail, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		compensateCasdoorTenant()
		if strings.Contains(err.Error(), "duplicate key") {
			respPkg.WriteJSONError(w, http.StatusConflict, "tenant code already exists", nil)
			return
		}
		if strings.Contains(err.Error(), "check constraint") {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid status value", nil)
			return
		}
		writeInternalWriteErr(w, "create tenant failed", err)
		return
	}

	// 2026-12-16 核实修复（缺口 §8）：新租户必须先有默认组织，否则
	// users.org_id NOT NULL + 触发器 ensure_user_has_org 会拒绝插入默认管理员
	// （现网 POST /api/admin/tenants 恒 500 create default admin failed）。
	defaultOrgID, err := ensureDefaultOrganization(ctx, tx, req.Code)
	if err != nil {
		compensateCasdoorTenant()
		writeInternalWriteErr(w, "create default organization failed", err)
		return
	}

	var admin userInfo
	err = tx.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, enabled, must_change_password, org_id)
		VALUES ($1, $2, $3, $4, $5, 'tenant_admin', TRUE, TRUE, $6)
		RETURNING id, tenant_id, username, display_name, email, role, enabled, must_change_password, created_at
	`, req.Code, adminUsername, string(hash), displayName, req.ContactEmail, defaultOrgID).Scan(
		&admin.ID, &admin.TenantID, &admin.Username, &admin.DisplayName, &admin.Email,
		&admin.Role, &admin.Enabled, &admin.MustChangePassword, &admin.CreatedAt,
	)
	if err != nil {
		compensateCasdoorTenant()
		if strings.Contains(err.Error(), "duplicate key") {
			respPkg.WriteJSONError(w, http.StatusConflict, "default admin username already exists: "+adminUsername, nil)
			return
		}
		writeInternalWriteErr(w, "create default admin failed", err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		compensateCasdoorTenant()
		writeInternalWriteErr(w, "transaction commit failed", err)
		return
	}

	// ── Casdoor 建默认管理员 + 链（失败回滚本地半成品租户 + 补偿删 Casdoor 组织）──
	if um != nil {
		pctx, pcancel := context.WithTimeout(r.Context(), providerWriteTimeout)
		created, uerr := um.CreateUser(pctx, &authplugin.CreateUserRequest{
			TenantID:    req.Code,
			Username:    adminUsername,
			Password:    initialPassword,
			DisplayName: displayName,
			Email:       req.ContactEmail,
			Role:        RoleTenantAdmin,
			Enabled:     true,
		})
		if uerr != nil {
			pcancel()
			h.rollbackCreatedTenantRows(req.Code, admin.ID, defaultOrgID)
			compensateCasdoorTenant()
			if errors.Is(uerr, authplugin.ErrConflict) {
				respPkg.WriteJSONError(w, http.StatusConflict, "default admin username already exists: "+adminUsername, nil)
				return
			}
			writeProviderWriteError(w, "create default admin", uerr)
			return
		}
		if lerr := linkLocalUserWithRetry(pctx, um, created.ExternalID, req.Code, admin.ID); lerr != nil {
			pcancel()
			h.rollbackCreatedTenantRows(req.Code, admin.ID, defaultOrgID)
			compensateCasdoorTenant()
			writeProviderWriteError(w, "link default admin", lerr)
			return
		}
		pcancel()
	}

	t.UserCount = 1
	h.auditLog(getActorFromRequest(r), "tenant.create", "tenant", 0, map[string]any{
		"code":          t.Code,
		"name":          t.Name,
		"status":        t.Status,
		"default_admin": admin.Username,
	})
	h.auditLog(getActorFromRequest(r), "user.create", "user", admin.ID, map[string]any{
		"username": admin.Username,
		"role":     admin.Role,
		"tenant":   admin.TenantID,
		"source":   "tenant.create.auto",
	})
	respPkg.WriteJSON(w, http.StatusCreated, createTenantResponse{
		tenantInfo:      t,
		DefaultAdmin:    &admin,
		InitialPassword: initialPassword,
	})
}

// ── getTenant: GET /api/admin/tenants/{code} ──────────────────────

func (h *Handler) getTenant(w http.ResponseWriter, r *http.Request, code string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var t tenantInfo
	err := h.db.QueryRow(ctx, `
		SELECT code, name, status, description, contact_email, created_at, updated_at
		FROM tenants WHERE code = $1
	`, code).Scan(&t.Code, &t.Name, &t.Status, &t.Description, &t.ContactEmail, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
		return
	}

	// Populate aggregate stats
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE tenant_id = $1`, code).Scan(&t.UserCount)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM api_keys WHERE tenant_id = $1`, code).Scan(&t.APIKeyCount)

	// 7-day usage (billing credits + upstream cost from _request_logs)
	_ = h.db.QueryRow(ctx, `
		SELECT COUNT(*)::bigint,
		       COALESCE(SUM(COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(credits_charged, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(cost_usd, 0)), 0)::float8
		FROM request_logs_with_current_month
		WHERE tenant_id = $1 AND ts >= now() - INTERVAL '7 days'
	`, code).Scan(&t.Requests7d, &t.Tokens7d, &t.Credits7d, &t.Cost7d)
	_ = h.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(COALESCE(total_requests, 0)), 0) FROM api_keys WHERE tenant_id = $1
	`, code).Scan(&t.TotalRequests)

	respPkg.WriteJSON(w, http.StatusOK, t)
}

// ── updateTenant: PATCH /api/admin/tenants/{code} ──────────────────

func (h *Handler) updateTenant(w http.ResponseWriter, r *http.Request, code string) {
	var req updateTenantRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if req.Status != nil && !isValidTenantStatus(*req.Status) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "status must be one of: "+tenantValidStatuses, nil)
		return
	}
	// The 'default' tenant is the system fallback and must never be disabled.
	if code == "default" && req.Status != nil && (*req.Status == "disabled" || *req.Status == "suspended") {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "the default tenant cannot be disabled or suspended", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// ── Casdoor 双写：改名同步组织 DisplayName（先写 Casdoor，再更新本地）────
	// status/description/contact_email 仍是本地治理状态（Casdoor 组织无 status）。
	// ErrNotFound = 本地遗留租户在 Casdoor 无同名组织 ⇒ 跳过（仅本地写）。
	if rerr := h.syncCasdoorTenantRename(ctx, code, req.Name); rerr != nil {
		writeProviderWriteError(w, "update tenant", rerr)
		return
	}

	// Build dynamic SET
	var sets []string
	var args []any
	idx := 1
	if req.Name != nil {
		sets = append(sets, "name = $"+strconv.Itoa(idx))
		args = append(args, *req.Name)
		idx++
	}
	if req.Status != nil {
		sets = append(sets, "status = $"+strconv.Itoa(idx))
		args = append(args, *req.Status)
		idx++
	}
	if req.Description != nil {
		sets = append(sets, "description = $"+strconv.Itoa(idx))
		args = append(args, *req.Description)
		idx++
	}
	if req.ContactEmail != nil {
		sets = append(sets, "contact_email = $"+strconv.Itoa(idx))
		args = append(args, *req.ContactEmail)
		idx++
	}
	if len(sets) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "no fields to update", nil)
		return
	}
	sets = append(sets, "updated_at = now()")
	args = append(args, code)

	query := "UPDATE tenants SET " + strings.Join(sets, ", ") + " WHERE code = $" + strconv.Itoa(idx) +
		" RETURNING code, name, status, description, contact_email, created_at, updated_at"

	var t tenantInfo
	err := h.tenantDB().QueryRow(ctx, query, args...).Scan(
		&t.Code, &t.Name, &t.Status, &t.Description, &t.ContactEmail, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
			return
		}
		if strings.Contains(err.Error(), "check constraint") {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid status value", nil)
			return
		}
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	// Audit: differentiate status changes vs other updates
	action := "tenant.update"
	if req.Status != nil {
		if *req.Status == "disabled" {
			action = "tenant.disable"
		} else if t.Status == "active" || t.Status == "trial" {
			action = "tenant.enable"
		}
	}
	h.auditLog(getActorFromRequest(r), action, "tenant", 0, map[string]any{
		"code":        t.Code,
		"new_status":  t.Status,
		"update_keys": sets,
	})
	respPkg.WriteJSON(w, http.StatusOK, t)
}

// ── listTenantUsers: GET /api/admin/tenants/{code}/users ───────────

func (h *Handler) listTenantUsers(w http.ResponseWriter, r *http.Request, code string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Verify tenant exists
	var exists bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`, code).Scan(&exists)
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT u.id, u.tenant_id, u.username, u.display_name, u.email, u.role, COALESCE(u.roles, '{}'), u.enabled, u.must_change_password, u.last_login_at, u.created_at,
		       u.org_id, o.code, o.name,
		       COALESCE(uw.balance_credits, 0), uw.credit_limit_credits, COALESCE(uw.credit_policy, 'warn'),
		       COALESCE(ow.balance_credits, 0), ow.credit_limit_credits, COALESCE(ow.credit_policy, 'warn')
		FROM users u
		LEFT JOIN organizations o ON o.id = u.org_id
		LEFT JOIN user_credit_wallets uw ON uw.user_id = u.id
		LEFT JOIN org_credit_wallets ow ON ow.org_id = u.org_id
		WHERE u.tenant_id = $1 ORDER BY u.id
	`, code)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	users := make([]userInfo, 0)
	for rows.Next() {
		var u userInfo
		var orgID *int
		var orgCode, orgName *string
		var uBal, oBal int64
		var uLimit, oLimit *int64
		var uPolicy, oPolicy string
		if err := rows.Scan(&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Email,
			&u.Role, &u.Roles, &u.Enabled, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt,
			&orgID, &orgCode, &orgName,
			&uBal, &uLimit, &uPolicy, &oBal, &oLimit, &oPolicy); err != nil {
			warnRowSkip("tenants.listUsers", err)
			continue
		}
		if orgID != nil {
			u.Org = &orgRef{ID: *orgID, Code: derefStr(orgCode), Name: derefStr(orgName)}
		}
		ub, ob := uBal, oBal
		u.Wallet = &orgWalletInfo{BalanceCredits: &ub, CreditLimitCredits: uLimit, CreditPolicy: uPolicy}
		if orgID != nil {
			u.OrgWallet = &orgWalletInfo{BalanceCredits: &ob, CreditLimitCredits: oLimit, CreditPolicy: oPolicy}
		}
		users = append(users, u)
	}
	if writeAggRowsErr(w, r.Context(), "tenants.listUsers", rows.Err()) {
		return
	}
	if users == nil {
		users = []userInfo{}
	}
	respPkg.WriteJSON(w, http.StatusOK, users)
}

// ── listTenantKeys: GET /api/admin/tenants/{code}/keys ─────────────

func (h *Handler) listTenantKeys(w http.ResponseWriter, r *http.Request, code string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Verify tenant exists
	var exists bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`, code).Scan(&exists)
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT ak.id, ak.tenant_id, ak.key_prefix, ak.key_alias, ak.owner_user,
		       ak.enabled, ak.status, ak.application_id, app.code AS app_code,
		       ak.total_requests, ak.total_cost_usd, ak.expires_at, ak.created_at
		FROM api_keys ak
		LEFT JOIN applications app ON app.id = ak.application_id
		WHERE ak.tenant_id = $1
		ORDER BY ak.id DESC
	`, code)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type tenantKeyInfo struct {
		ID        int        `json:"id"`
		TenantID  string     `json:"tenant_id"`
		KeyPrefix string     `json:"key_prefix"`
		KeyAlias  *string    `json:"key_alias,omitempty"`
		OwnerUser *string    `json:"owner_user,omitempty"`
		Enabled   bool       `json:"enabled"`
		Status    string     `json:"status"`
		AppID     int        `json:"application_id"`
		AppCode   *string    `json:"application_code,omitempty"`
		TotalReqs int64      `json:"total_requests"`
		TotalCost float64    `json:"total_cost_usd"`
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
		CreatedAt time.Time  `json:"created_at"`
	}

	keys := make([]tenantKeyInfo, 0)
	for rows.Next() {
		var k tenantKeyInfo
		var expiresAt *time.Time
		if err := rows.Scan(&k.ID, &k.TenantID, &k.KeyPrefix, &k.KeyAlias, &k.OwnerUser,
			&k.Enabled, &k.Status, &k.AppID, &k.AppCode,
			&k.TotalReqs, &k.TotalCost, &expiresAt, &k.CreatedAt); err != nil {
			warnRowSkip("tenants.listKeys", err)
			continue
		}
		k.ExpiresAt = expiresAt
		keys = append(keys, k)
	}
	if writeAggRowsErr(w, r.Context(), "tenants.listKeys", rows.Err()) {
		return
	}
	if keys == nil {
		keys = []tenantKeyInfo{}
	}
	respPkg.WriteJSON(w, http.StatusOK, keys)
}

// ── getTenantStats: GET /api/admin/tenants/{code}/stats ───────────

func (h *Handler) getTenantStats(w http.ResponseWriter, r *http.Request, code string) {
	// 2026-09-30 R36-B3：5s 在真库上不够——byModel/byApp/daily 聚合在
	// 百万行级 usage/request 家族上实测可达 3s+（252-dev 实测），5s 会把
	// 后续查询饿死成静默空序列。上调至 10s（与 users 端点 15s 同量级）。
	// 2026-10-18：停写态走 stats_usage_daily 仍会与小时 rollup 重建抢锁
	// （245 journal：rebuild daily buckets 57014 与 rollup totals 同窗），
	// 10s 预算不够；提到 30s，仍远低于前端用户可等上限。
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	// Verify tenant exists.
	//
	// 2026-09-30 (R36-B4): the error was discarded as `_ =`, so ANY database
	// failure — deadline, connection loss, 57014 statement_timeout — left
	// `exists` at its zero value and the handler answered 404 "tenant not
	// found" for a tenant that exists. A database error is not a missing
	// tenant; surface it as a failure so the caller does not cache a false 404.
	var exists bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`, code).Scan(&exists); err != nil {
		writeTenantStatsError(w, ctx, code, "tenant existence check", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
		return
	}

	daysStr := queryString(r, "days")
	days, _ := strconv.Atoi(daysStr)
	if days < 1 {
		days = 7
	}
	if days > 365 {
		days = 365
	}

	type tenantStats struct {
		Days          int                    `json:"days"`
		TotalRequests int64                  `json:"total_requests"`
		TotalTokens   int64                  `json:"total_tokens"`
		TotalCredits  int64                  `json:"total_credits"`
		TotalCost     float64                `json:"total_cost_usd"`
		UniqueKeys    int                    `json:"unique_keys"`
		UniqueModels  int                    `json:"unique_models"`
		UniqueApps    int                    `json:"unique_apps"`
		InputTokens   int64                  `json:"input_tokens"`
		OutputTokens  int64                  `json:"output_tokens"`
		CacheRead     int64                  `json:"cache_read_tokens"`
		CacheWrite    int64                  `json:"cache_write_tokens"`
		AvgLatencyMs  float64                `json:"avg_latency_ms"`
		ByModel       []tenantModelBreakdown `json:"by_model"`
		ByApplication []tenantAppBreakdown   `json:"by_application"`
		Daily         []tenantDailyStat      `json:"daily"`
	}

	var s tenantStats
	s.Days = days

	// 2026-10-18：S4 停写后 default/7d 仍在 by-model/by-app 上把 10s 打穿
	// （~1e5 session_turns 行）。优先走 stats_usage_daily（与 /api/admin/stats
	// 同源）；rollup 缺表时再回落 raw union。
	if h.tryTenantStatsFromDailyRollup(w, ctx, code, days) {
		return
	}

	// 2026-09-30 三十六轮合并定稿（远端十五轮 P1 实勘 + 本轮 R36-B3 真库根修）：
	// ① hot 保留窗仅 8h（partition_manager.DefaultRetentionWindow）——days<=7
	// 走 hot-only 会让默认"近 7 天"视图 totals/credits/daily 只见最近 ~8h、
	// 前 ~6 天恒零，且与同响应 byModel/byApp 自相矛盾 → 全窗口统一读并集。
	// ② 富化视图 request_logs_with_current_month（LATERAL request_class + 双
	// NOT EXISTS 反连接 session_turns）带租户过滤 COUNT 即 30s 超时（252-dev
	// 实测，users 端点头注同因放弃该视图）→ 聚合读面改走内联 raw union
	//（migration 330 首发形态）：显式列投影——真库 hot 与父表列数已漂移，
	// SELECT * UNION 报 42601。语义：不排除已进 session_turns 的请求（与
	// totals/修复前父表读法一致，统计聚合数全量请求）。
	//
	// 2026-10-13 S3 波 3 + 2026-10-18 停写路径加速：logsTable 由
	// tenantStatsLogsTableSQL 按写门分支生成。双写期保留冻结点 + 双子
	// 反连接；S4 停写后撤掉对空 _request_logs 的相关子查询（真库 default
	// 1 天窗 4 段并行把 10s 预算打穿成 504）。细节见该函数头注。
	logsTable := tenantStatsLogsTableSQL(settings.RequestLogsWriteEnabled())
	usageTable := "usage_ledger_with_current_month"

	// ── 五段聚合并行（2026-10-15 可靠性轮根修）──
	//
	// 修前形态：totals/credits/byModel/byApplication/daily 五段**串行**共用一个
	// 10s ctx 预算（CURRENT-STATE.md 第二十九节实测：30 天窗 1,516,587 行，
	// 六段串行总和 >10s ⇒ days=30 确定性 504；days=7 冷启动也偶发顶穿）。
	// 五段互相独立、各写各的字段 ⇒ 改 errgroup 并行，墙钟 = max(段) 而非 sum(段)，
	// 实测 DB 侧最重段 ~6s ⇒ 30 天窗回到预算内。错误语义保持 R36-B4 定稿
	// 「哪段死都响亮报错」：首个失败的段经 g.Wait() 冒泡，携段名走
	// writeTenantStatsError（DeadlineExceeded 仍判 504 + 缩窗提示）。
	// 池容量 32（db.go poolMaxConnsFromEnv 缺省），5 并发查询无池饥饿。
	g, gctx := errgroup.WithContext(ctx)

	// 1/5 totals（上游成本走 usage_ledger；credits 在下一段）。R36-B4 注释保留：
	// 这两段曾 `_ =` 吞错发布全零 200 —— 并行化不改变「响亮失败」的定稿。
	g.Go(func() error {
		if err := h.db.QueryRow(gctx, `
		SELECT COUNT(*), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cost_usd), 0.0),
		       COUNT(DISTINCT api_key_id), COUNT(DISTINCT COALESCE(NULLIF(raw_model_name, ''), canonical_id::text)),
		       COUNT(DISTINCT application_id)
		FROM `+usageTable+`
		WHERE tenant_id = $1 AND ts >= now() - ($2 * INTERVAL '1 day')
	`, code, days).Scan(&s.TotalRequests, &s.TotalTokens, &s.TotalCost,
			&s.UniqueKeys, &s.UniqueModels, &s.UniqueApps); err != nil {
			return statsStageError{"totals aggregate", err}
		}
		return nil
	})

	// 2/5 credits + token 构成（logsTable 四腿 union）
	g.Go(func() error {
		if err := h.db.QueryRow(gctx, `
		SELECT COALESCE(SUM(COALESCE(credits_charged, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(prompt_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(completion_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(cache_read_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(cache_write_tokens, 0)), 0)::bigint,
		       COALESCE(AVG(latency_ms), 0)::float8
		FROM `+logsTable+`
		WHERE tenant_id = $1 AND ts >= now() - ($2 * INTERVAL '1 day')
	`, code, days).Scan(
			&s.TotalCredits, &s.InputTokens, &s.OutputTokens,
			&s.CacheRead, &s.CacheWrite, &s.AvgLatencyMs); err != nil {
			return statsStageError{"credits aggregate", err}
		}
		return nil
	})

	// 3/5 byModel（R78 扫描失败跳行留痕的口径保留）
	g.Go(func() error {
		modelRows, err := h.db.Query(gctx, `
		SELECT COALESCE(NULLIF(TRIM(outbound_model), ''), NULLIF(TRIM(client_model), ''), '<unknown>') AS model,
		       COUNT(*)::bigint,
		       COALESCE(SUM(COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(credits_charged, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(cost_usd, 0)), 0)::float8
		FROM `+logsTable+`
		WHERE tenant_id = $1 AND ts >= now() - ($2 * INTERVAL '1 day')
		GROUP BY 1
		ORDER BY SUM(COALESCE(credits_charged, 0)) DESC, SUM(COALESCE(cost_usd, 0)) DESC
		LIMIT 20
	`, code, days)
		if err != nil {
			return statsStageError{"by-model aggregate", err}
		}
		defer modelRows.Close()
		for modelRows.Next() {
			var m tenantModelBreakdown
			if scanErr := modelRows.Scan(&m.Model, &m.Requests, &m.Tokens, &m.Credits, &m.Cost); scanErr != nil {
				warnRowSkip("tenants.stats.byModel", scanErr)
				continue
			}
			s.ByModel = append(s.ByModel, m)
		}
		if rerr := modelRows.Err(); rerr != nil {
			return statsStageError{"by-model aggregate iteration", rerr}
		}
		return nil
	})

	// 4/5 byApplication（R65：别名 rl 必须从新行开始——logsTable 片段以
	// sqlreadguard 行注释收尾，同一行拼接的 token 会被注释吞掉）
	g.Go(func() error {
		appRows, err := h.db.Query(gctx, `
		SELECT COALESCE(app.code, '<none>') AS app_code,
		       COUNT(*)::bigint,
		       COALESCE(SUM(COALESCE(rl.prompt_tokens, 0) + COALESCE(rl.completion_tokens, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(rl.credits_charged, 0)), 0)::bigint,
		       COALESCE(SUM(COALESCE(rl.cost_usd, 0)), 0)::float8
		FROM `+logsTable+`
		rl
		LEFT JOIN applications app ON app.id = rl.application_id
		WHERE rl.tenant_id = $1 AND rl.ts >= now() - ($2 * INTERVAL '1 day')
		GROUP BY app.code
		ORDER BY SUM(COALESCE(rl.credits_charged, 0)) DESC, SUM(COALESCE(rl.cost_usd, 0)) DESC
		LIMIT 20
	`, code, days)
		if err != nil {
			return statsStageError{"by-application aggregate", err}
		}
		defer appRows.Close()
		for appRows.Next() {
			var a tenantAppBreakdown
			if scanErr := appRows.Scan(&a.AppCode, &a.Requests, &a.Tokens, &a.Credits, &a.Cost); scanErr != nil {
				warnRowSkip("tenants.stats.byApplication", scanErr)
				continue
			}
			s.ByApplication = append(s.ByApplication, a)
		}
		if rerr := appRows.Err(); rerr != nil {
			return statsStageError{"by-application aggregate iteration", rerr}
		}
		return nil
	})

	// 5/5 daily（generate_series 左连接补零；日切钉 Asia/Shanghai，R36-A3）
	g.Go(func() error {
		dailyRows, err := h.db.Query(gctx, `
		WITH days AS (
			SELECT generate_series(
				cst_today() - (($2::int - 1) * INTERVAL '1 day'),
				cst_today(),
				INTERVAL '1 day')::date AS d
		), agg AS (
			SELECT cst_day_start(ts)::date AS d,
			       COUNT(*)::bigint AS requests,
			       COUNT(*) FILTER (WHERE success IS TRUE)::bigint AS success,
			       COUNT(*) FILTER (WHERE success IS NOT TRUE)::bigint AS errors,
			       COALESCE(SUM(COALESCE(total_tokens, 0)), 0)::bigint AS tokens,
			       COALESCE(SUM(COALESCE(credits_charged, 0)), 0)::bigint AS credits,
			       COALESCE(SUM(COALESCE(cost_usd, 0)), 0)::float8 AS cost
			FROM `+logsTable+`
			WHERE tenant_id = $1 AND ts >= now() - ($2 * INTERVAL '1 day')
			GROUP BY 1
		)
		SELECT to_char(days.d, 'YYYY-MM-DD'),
		       COALESCE(agg.requests, 0), COALESCE(agg.success, 0), COALESCE(agg.errors, 0),
		       COALESCE(agg.tokens, 0), COALESCE(agg.credits, 0), COALESCE(agg.cost, 0)
		FROM days LEFT JOIN agg ON agg.d = days.d
		ORDER BY days.d
	`, code, days)
		if err != nil {
			// R36-B4 定稿口径：全零趋势 200 是实质错答案，不是缺答案。
			return statsStageError{"daily aggregate", err}
		}
		for dailyRows.Next() {
			var d tenantDailyStat
			if scanErr := dailyRows.Scan(&d.Date, &d.Requests, &d.Success, &d.Errors, &d.Tokens, &d.Credits, &d.Cost); scanErr != nil {
				dailyRows.Close()
				return statsStageError{"daily aggregate scan", scanErr}
			}
			s.Daily = append(s.Daily, d)
		}
		if rerr := dailyRows.Err(); rerr != nil {
			dailyRows.Close()
			return statsStageError{"daily aggregate iteration", rerr}
		}
		dailyRows.Close()
		return nil
	})

	if err := g.Wait(); err != nil {
		var se statsStageError
		if errors.As(err, &se) {
			writeTenantStatsError(w, ctx, code, se.stage, se.err)
			return
		}
		writeTenantStatsError(w, ctx, code, "stats pipeline", err)
		return
	}
	if s.ByModel == nil {
		s.ByModel = []tenantModelBreakdown{}
	}
	if s.ByApplication == nil {
		s.ByApplication = []tenantAppBreakdown{}
	}
	if s.Daily == nil {
		s.Daily = []tenantDailyStat{}
	}

	respPkg.WriteJSON(w, http.StatusOK, s)
}

// statsStageError carries which parallel stats stage failed so the error
// answer keeps the per-stage detail of the pre-parallel serial pipeline.
type statsStageError struct {
	stage string
	err   error
}

func (e statsStageError) Error() string { return e.stage + ": " + e.err.Error() }

// writeTenantStatsError reports a failed stage of the tenant stats pipeline as
// an explicit HTTP error instead of letting the zero value reach the client.
//
// 2026-09-30 (R36-B4): every aggregate in getTenantStats used to swallow its
// error, so one dead context produced a fully-formed 200 whose totals were
// zero and whose breakdowns were empty. That is the worst failure shape for a
// stats endpoint — the caller cannot distinguish "no traffic" from "the query
// was killed", and both reconcile and billing read these numbers.
//
// A context deadline is reported as 504 with a hint to narrow `days`, because
// the aggregates are sequential on one shared 10s budget and the 30-day window
// is the one that overruns it. Anything else is a 500.
func writeTenantStatsError(w http.ResponseWriter, ctx context.Context, code, stage string, err error) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		slog.Warn("tenant stats: stage exceeded context budget",
			"tenant", code, "stage", stage, "err", err)
		respPkg.WriteJSONError(w, http.StatusGatewayTimeout,
			"tenant stats query timed out; retry with a smaller days window", nil)
		return
	}
	slog.Error("tenant stats: stage failed", "tenant", code, "stage", stage, "err", err)
	respPkg.WriteJSONError(w, http.StatusInternalServerError, "tenant stats query failed", nil)
}

// getActorFromRequest returns the username from AuthContext, or "unknown".
func getActorFromRequest(r *http.Request) string {
	auth := GetAuthContext(r)
	if auth != nil && auth.Username != "" {
		return auth.Username
	}
	return "unknown"
}

// CommunityTenantLimitError signals that createTenant is blocked because
// the gateway is running in community mode and the tenant cap is reached.
// Returning a typed error lets the caller writeError with a 403 without
// inspecting free-form strings.
type CommunityTenantLimitError struct {
	Current int
	Max     int
}

func (e *CommunityTenantLimitError) Error() string {
	return "community_mode: tenant limit reached (" +
		strconv.Itoa(e.Current) + "/" + strconv.Itoa(e.Max) +
		"). Activate a license to add more tenants."
}

// checkCommunityTenantLimit enforces the community-mode tenant cap.
//
// Returns nil if not in community mode or if the cap is not yet reached.
// Returns *CommunityTenantLimitError (HTTP 403) when the cap is full.
// Returns a generic error for DB failures (callers should 500, NOT bypass).
//
// Cheap O(1) — only does a SELECT COUNT(*) when community mode is active.
func (h *Handler) checkCommunityTenantLimit(ctx context.Context) error {
	if !licensing.IsCommunityMode() {
		return nil
	}
	var count int
	if err := h.tenantDB().QueryRow(ctx, `SELECT COUNT(*) FROM tenants`).Scan(&count); err != nil {
		return err
	}
	if count >= licensing.MaxCommunityTenants {
		return &CommunityTenantLimitError{
			Current: count,
			Max:     licensing.MaxCommunityTenants,
		}
	}
	return nil
}
