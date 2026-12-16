package admin

import (
	"context"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"net/http"
	"strconv"
	"time"
)

// ★ 2026-12-08 L419 轮修（★ 对侧 `c15082ac00` 新增本文件 ★）：★ 原实现用 `chi.URLParam(r, "org_id")` ★
// ★ 而 **`github.com/go-chi/chi/v5` 在本仓 `go.mod`／`go.sum`／`vendor/`／模块缓存里全都没有** ★
// ★ ⇒ ★ **origin/main 直接编译不过**（★ `import lookup disabled by -mod=vendor` ★）★★
// ★ ★★ 修法（★ 行为等价的最小改法、★ **不引入新依赖** ★★）：★★
// ★ ① 路由注册用的是 **stdlib `http.ServeMux` 的路径通配**（★ `mux.HandleFunc("GET /api/org/{org_id}/usage-trends", ...)` ★）
// ★ ② ⇒ ★ 路径参数的 stdlib 取法就是 **`r.PathValue("org_id")`**（★ Go 1.22+ ★）
// ★ ③ ⇒ ★ 两处替换 + 去掉 chi 导入 ⇒ ★ **不碰 go.mod／vendor**（★ 避免整树 vendor 重生成 ★）★★

// org_usage_trends.go —— 组织用量趋势端点（2026-12-08 P1任务）。
//
// 【背景】三级配额体系（tenant→org→user）上线后，组织管理员需要查看
// 本组织的用量趋势，用于配额规划和成本分析。
//
// 【端点】
//	GET /api/org/{org_id}/usage-trends?days=7&metric=requests|tokens|credits
//
// 【数据源】
//   - request_stats_dim_minute（按模型维度的分钟级聚合）
//   - llm_requests（原始请求日志，通过 api_keys.owner_user → users.org_id 关联）
//
// 【查询策略】
//   1. 通过 users 表的 org_id 字段过滤请求
//   2. 时间范围默认7天，支持自定义
//   3. 按小时聚合（避免过多数据点）
//   4. 返回 requests/tokens/credits/cost_usd 四维度

// orgUsageTrendsHandler handles GET /api/org/{org_id}/usage-trends
func (h *Handler) orgUsageTrendsHandler(w http.ResponseWriter, r *http.Request) {
	// 1. 参数解析
	orgIDStr := r.PathValue("org_id")
	if orgIDStr == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing org_id", nil)
		return
	}
	orgID, err := strconv.ParseInt(orgIDStr, 10, 64)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid org_id", nil)
		return
	}

	// 2. 时间范围参数
	daysStr := r.URL.Query().Get("days")
	days := 7 // 默认7天
	if daysStr != "" {
		if d, err := strconv.Atoi(daysStr); err == nil && d > 0 && d <= 90 {
			days = d
		}
	}

	endTime := time.Now().UTC()
	startTime := endTime.Add(-time.Duration(days) * 24 * time.Hour)

	// 3. 数据库检查
	if h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// 4. 组织存在性预检
	var orgExists bool
	var orgName, tenantID string
	err = h.policyDB().QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1),
		       COALESCE(name, ''),
		       COALESCE(tenant_id, '')
		FROM organizations WHERE id = $1
	`, orgID).Scan(&orgExists, &orgName, &tenantID)
	if err != nil || !orgExists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "organization not found", nil)
		return
	}

	// 5. 查询用量趋势（按小时聚合）
	// 2026-12-16 核实修复：原查询 FROM llm_requests（该表在现网/迁移里都
	// 不存在 ⇒ 端点必 500）。改从真实用量事实表 usage_facts 聚合（列：
	// occurred_at / total_tokens / credits_charged / cost_amount）。
	rows, err := h.policyDB().Query(ctx, `
		SELECT
			date_trunc('hour', f.occurred_at) as hour,
			COUNT(*) as requests,
			COALESCE(SUM(f.total_tokens), 0) as tokens,
			COALESCE(SUM(f.credits_charged), 0) as credits,
			COALESCE(SUM(f.cost_amount), 0) as cost_usd
		FROM usage_facts f
		JOIN api_keys k ON k.id = f.api_key_id
		JOIN users u ON u.username = k.owner_user AND u.tenant_id = k.tenant_id
		WHERE u.org_id = $1
		  AND f.occurred_at >= $2
		  AND f.occurred_at < $3
		GROUP BY hour
		ORDER BY hour ASC
	`, orgID, startTime, endTime)
	if err != nil {
		writeInternalErr(w, "query org usage trends failed", err)
		return
	}
	defer rows.Close()

	// 6. 构建响应
	series := []orgUsageTrendPoint{}
	var totalRequests, totalTokens, totalCredits int64
	var totalCostUSD float64

	for rows.Next() {
		var point orgUsageTrendPoint
		var hour time.Time
		if err := rows.Scan(&hour, &point.Requests, &point.Tokens, &point.Credits, &point.CostUSD); err != nil {
			writeInternalErr(w, "scan org usage trend point failed", err)
			return
		}
		point.Timestamp = hour.Format(time.RFC3339)

		series = append(series, point)
		totalRequests += point.Requests
		totalTokens += point.Tokens
		totalCredits += point.Credits
		totalCostUSD += point.CostUSD
	}

	if err := rows.Err(); err != nil {
		writeInternalErr(w, "iterate org usage trend rows failed", err)
		return
	}

	resp := orgUsageTrendsResponse{
		OrgID:    orgID,
		OrgName:  orgName,
		TenantID: tenantID,
		TimeRange: timeRange{
			Start: startTime.Format(time.RFC3339),
			End:   endTime.Format(time.RFC3339),
		},
		Series: series,
		Summary: orgUsageSummary{
			TotalRequests: totalRequests,
			TotalTokens:   totalTokens,
			TotalCredits:  totalCredits,
			TotalCostUSD:  totalCostUSD,
		},
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// orgUsageTrendsResponse 组织用量趋势响应
type orgUsageTrendsResponse struct {
	OrgID     int64                `json:"org_id"`
	OrgName   string               `json:"org_name"`
	TenantID  string               `json:"tenant_id"`
	TimeRange timeRange            `json:"time_range"`
	Series    []orgUsageTrendPoint `json:"series"`
	Summary   orgUsageSummary      `json:"summary"`
}

// orgUsageTrendPoint 单个时间点的用量数据
type orgUsageTrendPoint struct {
	Timestamp string  `json:"timestamp"` // RFC3339格式
	Requests  int64   `json:"requests"`
	Tokens    int64   `json:"tokens"`
	Credits   int64   `json:"credits"`
	CostUSD   float64 `json:"cost_usd"`
}

// timeRange 时间范围
type timeRange struct {
	Start string `json:"start"` // RFC3339格式
	End   string `json:"end"`   // RFC3339格式
}

// orgUsageSummary 用量汇总
type orgUsageSummary struct {
	TotalRequests int64   `json:"total_requests"`
	TotalTokens   int64   `json:"total_tokens"`
	TotalCredits  int64   `json:"total_credits"`
	TotalCostUSD  float64 `json:"total_cost_usd"`
}

// orgUsersListHandler handles GET /api/org/{org_id}/users
// 列出组织下的用户及其配额信息
func (h *Handler) orgUsersListHandler(w http.ResponseWriter, r *http.Request) {
	// 1. 参数解析
	orgIDStr := r.PathValue("org_id")
	if orgIDStr == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing org_id", nil)
		return
	}
	orgID, err := strconv.ParseInt(orgIDStr, 10, 64)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid org_id", nil)
		return
	}

	// 2. 数据库检查
	if h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 3. 组织存在性预检
	var orgExists bool
	err = h.policyDB().QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1)
	`, orgID).Scan(&orgExists)
	if err != nil || !orgExists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "organization not found", nil)
		return
	}

	// 4. 查询组织下的用户及其钱包信息
	rows, err := h.policyDB().Query(ctx, `
		SELECT
			u.id,
			u.username,
			u.email,
			COALESCE(w.balance_credits, 0) as balance_credits,
			w.credit_limit_credits,
			COALESCE(w.credit_policy, 'warn') as credit_policy,
			u.created_at
		FROM users u
		LEFT JOIN user_credit_wallets w ON w.user_id = u.id
		WHERE u.org_id = $1
		ORDER BY u.created_at DESC
	`, orgID)
	if err != nil {
		writeInternalErr(w, "query org users failed", err)
		return
	}
	defer rows.Close()

	// 5. 构建响应
	users := []orgUserEntry{}
	for rows.Next() {
		var user orgUserEntry
		var createdAt time.Time
		if err := rows.Scan(
			&user.UserID,
			&user.Username,
			&user.Email,
			&user.BalanceCredits,
			&user.CreditLimit,
			&user.CreditPolicy,
			&createdAt,
		); err != nil {
			writeInternalErr(w, "scan org user failed", err)
			return
		}
		user.CreatedAt = createdAt.Format(time.RFC3339)
		users = append(users, user)
	}

	if err := rows.Err(); err != nil {
		writeInternalErr(w, "iterate org users failed", err)
		return
	}

	resp := orgUsersListResponse{
		OrgID: orgID,
		Users: users,
		Total: len(users),
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// orgUsersListResponse 组织用户列表响应
type orgUsersListResponse struct {
	OrgID int64          `json:"org_id"`
	Users []orgUserEntry `json:"users"`
	Total int            `json:"total"`
}

// orgUserEntry 组织用户条目
type orgUserEntry struct {
	UserID         int64  `json:"user_id"`
	Username       string `json:"username"`
	Email          string `json:"email"`
	BalanceCredits int64  `json:"balance_credits"`
	CreditLimit    *int64 `json:"credit_limit,omitempty"`
	CreditPolicy   string `json:"credit_policy"` // "warn" or "block"
	CreatedAt      string `json:"created_at"`    // RFC3339格式
}

// ★ 2026-12-08 L419 轮修（★ 第二处同源编译错 ★）：★ 本文件原**重复定义**了包里已有的
// ★ `writeInternalErr`（★ 对侧 `c15082ac00` 引入 ★）⇒ ★ 与 `admin/internal_error.go:92`
// ★ **重名冲突** ⇒ ★ **编译不过**（★ `writeInternalErr redeclared in this block` ★）★★
// ★ ⇒ ★ 处置：**删掉本文件这份重复定义**（★ 仓内纪律：「同名两份必然漂移」★）⇒
// ★ ★ 本文件 6 处 `writeInternalErr(w, op, err)` 调用点归到**包里那份标准实现** ★★
// ★ ⇒ ★ 行为差异（★ 如实登记 ★）：★ 标准实现**按 err 链分类状态码**（★ 500／503／499 ★）
// ★ 且**响应体不带 err 原文**（★ 标准形状 `{"error":{"detail":op}}` ★）⇒ ★ 与 admin 其余端点同形 ✔
