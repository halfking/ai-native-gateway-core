package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// quotaRowQuerier 是 QuotaCheckMiddleware 对 pgxpool 的最小依赖面（单次
// QueryRow）。抽成接口只为离线用 pgxmock 单测；生产仍传 *pgxpool.Pool。
type quotaRowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// QuotaCheckMiddleware 三级配额检查中间件（2026-12-08）
//
// 功能：在请求到达handler前检查三级配额（租户→组织→用户）
// 策略：
//   - credit_policy = 'warn': 允许负债，仅记录警告
//   - credit_policy = 'block': 余额不足时返回 HTTP 429
//
// 响应头：
//
//	X-RateLimit-Remaining: 剩余配额（最小层级）
//	X-RateLimit-Limit: 总配额（最小层级）
//	X-RateLimit-Reset: 重置时间（Unix时间戳）
//	Retry-After: 建议重试间隔（秒）
type QuotaCheckMiddleware struct {
	BaseMiddleware
	pool quotaRowQuerier
}

// NewQuotaCheckMiddleware 创建配额检查中间件
func NewQuotaCheckMiddleware(pool *pgxpool.Pool) *QuotaCheckMiddleware {
	return &QuotaCheckMiddleware{
		BaseMiddleware: BaseMiddleware{
			name: "quota_check",
			bypass: BypassRule{
				ExactPaths: []string{
					"/livez", "/healthz", "/healthz/full", "/readyz", "/version", "/metrics",
					"/readyz/request-metrics",
					"/", "/index.html", "/m", "/maintain", "/maintain-api",
				},
				PathPrefixes: []string{
					"/assets/",
					"/api/admin/", // 管理后台豁免配额检查
					"/mcp/",       // MCP网关有独立鉴权
				},
			},
		},
		pool: pool,
	}
}

// quotaCheckResult 配额检查结果
type quotaCheckResult struct {
	Allowed       bool   // 是否允许请求
	BlockedLevel  string // 阻断层级：tenant/org/user
	BlockedReason string // 阻断原因
	TenantBalance int64  // 租户余额
	OrgBalance    int64  // 组织余额
	UserBalance   int64  // 用户余额
	TenantLimit   *int64 // 租户限额（nil=无限制）
	OrgLimit      *int64 // 组织限额
	UserLimit     *int64 // 用户限额
}

// quotaErrorResponse HTTP 429响应体
type quotaErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Details struct {
		Level          string `json:"level"`           // tenant/org/user
		Balance        int64  `json:"balance"`         // 当前余额
		Limit          *int64 `json:"limit,omitempty"` // 限额（nil=无限制）
		EstimatedCost  int64  `json:"estimated_cost"`  // 预估成本
		RetryAfter     int    `json:"retry_after"`     // 建议重试间隔（秒）
		ResetTimestamp int64  `json:"reset_timestamp"` // 重置时间（Unix时间戳）
	} `json:"details"`
}

func (m *QuotaCheckMiddleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 跳过非LLM请求路径
		if !isLLMRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		// 从context提取租户和用户信息（由auth中间件注入）
		tenantID := getTenantIDFromContext(r.Context())
		ownerUser := getOwnerUserFromContext(r.Context())

		// 豁免检查：default租户和内部key
		if shouldExemptQuotaCheck(tenantID, ownerUser) {
			next.ServeHTTP(w, r)
			return
		}

		// 预估请求成本（简化版：固定1000积分）
		// TODO: 根据模型和token数精确预估
		estimatedCost := int64(1000)

		// 执行三级配额检查
		result, err := m.checkThreeTierQuota(r.Context(), tenantID, ownerUser, estimatedCost)
		if err != nil {
			slog.Error("quota check failed",
				"error", err,
				"tenant_id", tenantID,
				"owner_user", ownerUser)
			// 检查失败时降级：允许请求，但记录错误
			next.ServeHTTP(w, r)
			return
		}

		// 记录配额检查结果到context（供下游使用）
		r = r.WithContext(withQuotaCheckResult(r.Context(), result))

		// 如果被阻断，返回429
		if !result.Allowed {
			m.writeQuotaExceededResponse(w, result, estimatedCost)
			return
		}

		// 配额充足，继续处理请求
		next.ServeHTTP(w, r)
	})
}

// checkThreeTierQuota 检查三级配额（租户→组织→用户）
//
// ★ 2026-12-25（部署压测定位）：原实现每请求 4 条串行 DB 往返（解析
// user+org、tenant 钱包、org 钱包、user 钱包）。共享 PG 负载下 4 次往返
// 放大预处理排队（压测实测 handler 入口到派发入队 20.9s，客户端 30s 超时）。
// 合并为 1 条 LEFT JOIN 查询，判定顺序（tenant → org → user）、钱包缺失
// 降级（Warn + 放行）与阻断时结果字段填充语义与拆分版逐字一致。
func (m *QuotaCheckMiddleware) checkThreeTierQuota(
	ctx context.Context,
	tenantID, ownerUser string,
	estimatedCost int64,
) (*quotaCheckResult, error) {
	result := &quotaCheckResult{
		Allowed: true, // 默认允许
	}

	// 1. 解析用户/组织 + 三级钱包（单次往返）
	// credit_limit_credits 可空（NULL=不限额）：SQL 侧拆成 has_*_limit 布尔 +
	// COALESCE(...,0)，避免把 NULL 与 0 混淆，也避免扫描 **int64。
	var (
		orgID           int
		hasTenantWallet bool
		tenantBalance   int64
		hasTenantLimit  bool
		tenantLimit     int64
		tenantPolicy    string
		hasOrgWallet    bool
		orgBalance      int64
		hasOrgLimit     bool
		orgLimit        int64
		orgPolicy       string
		hasUserWallet   bool
		userBalance     int64
		hasUserLimit    bool
		userLimit       int64
		userPolicy      string
	)
	err := m.pool.QueryRow(ctx, `
		SELECT
			COALESCE(COALESCE(u.org_id, o.id), 0),
			(tw.tenant_id IS NOT NULL),
			COALESCE(tw.balance_credits, 0),
			(tw.credit_limit_credits IS NOT NULL),
			COALESCE(tw.credit_limit_credits, 0),
			COALESCE(tw.credit_policy, 'warn'),
			(ow.org_id IS NOT NULL),
			COALESCE(ow.balance_credits, 0),
			(ow.credit_limit_credits IS NOT NULL),
			COALESCE(ow.credit_limit_credits, 0),
			COALESCE(ow.credit_policy, 'warn'),
			(uw.user_id IS NOT NULL),
			COALESCE(uw.balance_credits, 0),
			(uw.credit_limit_credits IS NOT NULL),
			COALESCE(uw.credit_limit_credits, 0),
			COALESCE(uw.credit_policy, 'warn')
		FROM users u
		LEFT JOIN organizations o ON o.tenant_id = u.tenant_id AND o.is_default = true
		LEFT JOIN tenant_credit_wallets tw ON tw.tenant_id = u.tenant_id
		LEFT JOIN org_credit_wallets ow ON ow.org_id = COALESCE(u.org_id, o.id)
		LEFT JOIN user_credit_wallets uw ON uw.user_id = u.id
		WHERE u.username = $1 AND u.tenant_id = $2
		LIMIT 1
	`, ownerUser, tenantID).Scan(
		&orgID,
		&hasTenantWallet, &tenantBalance, &hasTenantLimit, &tenantLimit, &tenantPolicy,
		&hasOrgWallet, &orgBalance, &hasOrgLimit, &orgLimit, &orgPolicy,
		&hasUserWallet, &userBalance, &hasUserLimit, &userLimit, &userPolicy,
	)
	if err != nil {
		return nil, fmt.Errorf("resolve user org: %w", err)
	}

	// 2. 检查租户配额
	if hasTenantWallet {
		result.TenantBalance = tenantBalance
		if hasTenantLimit {
			v := tenantLimit
			result.TenantLimit = &v
		}
		if tenantPolicy == "block" && tenantBalance < estimatedCost {
			result.Allowed = false
			result.BlockedLevel = "tenant"
			result.BlockedReason = "tenant insufficient balance"
			return result, nil
		}
	} else {
		// 租户钱包不存在，允许通过（降级策略）
		slog.Warn("tenant wallet not found, allowing request",
			"tenant_id", tenantID)
	}

	// 3. 检查组织配额
	if orgID > 0 && hasOrgWallet {
		result.OrgBalance = orgBalance
		if hasOrgLimit {
			v := orgLimit
			result.OrgLimit = &v
		}
		if orgPolicy == "block" && orgBalance < estimatedCost {
			result.Allowed = false
			result.BlockedLevel = "org"
			result.BlockedReason = "organization insufficient balance"
			return result, nil
		}
	} else if orgID > 0 {
		// 组织钱包不存在，允许通过（降级策略）
		slog.Warn("org wallet not found, allowing request",
			"org_id", orgID,
			"tenant_id", tenantID)
	}

	// 4. 检查用户配额
	if hasUserWallet {
		result.UserBalance = userBalance
		if hasUserLimit {
			v := userLimit
			result.UserLimit = &v
		}
		if userPolicy == "block" && userBalance < estimatedCost {
			result.Allowed = false
			result.BlockedLevel = "user"
			result.BlockedReason = "user insufficient balance"
			return result, nil
		}
	} else {
		// 用户钱包不存在，允许通过（优雅降级）
		slog.Warn("user wallet not found, allowing request",
			"tenant_id", tenantID,
			"user", ownerUser)
	}

	return result, nil
}

// writeQuotaExceededResponse 写入429响应
func (m *QuotaCheckMiddleware) writeQuotaExceededResponse(
	w http.ResponseWriter,
	result *quotaCheckResult,
	estimatedCost int64,
) {
	resp := quotaErrorResponse{
		Error:   "quota_exceeded",
		Message: fmt.Sprintf("Insufficient %s quota to process this request", result.BlockedLevel),
	}

	// 设置详情
	resp.Details.Level = result.BlockedLevel
	resp.Details.EstimatedCost = estimatedCost
	resp.Details.RetryAfter = 3600  // 建议1小时后重试
	resp.Details.ResetTimestamp = 0 // TODO: 实现配额重置逻辑

	switch result.BlockedLevel {
	case "tenant":
		resp.Details.Balance = result.TenantBalance
		resp.Details.Limit = result.TenantLimit
	case "org":
		resp.Details.Balance = result.OrgBalance
		resp.Details.Limit = result.OrgLimit
	case "user":
		resp.Details.Balance = result.UserBalance
		resp.Details.Limit = result.UserLimit
	}

	// 设置响应头
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-RateLimit-Remaining", fmt.Sprintf("%d", resp.Details.Balance))
	if resp.Details.Limit != nil {
		w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", *resp.Details.Limit))
	}
	w.Header().Set("Retry-After", fmt.Sprintf("%d", resp.Details.RetryAfter))
	w.WriteHeader(http.StatusTooManyRequests)

	// 写入响应体
	json.NewEncoder(w).Encode(resp)

	// 记录指标
	slog.Warn("request blocked by quota check",
		"level", result.BlockedLevel,
		"balance", resp.Details.Balance,
		"estimated_cost", estimatedCost,
		"reason", result.BlockedReason)
}

// isLLMRequest 判断是否是LLM请求路径
func isLLMRequest(r *http.Request) bool {
	path := r.URL.Path
	// 检查常见的LLM请求路径
	return (r.Method == http.MethodPost || r.Method == http.MethodPut) &&
		(path == "/v1/chat/completions" ||
			path == "/v1/completions" ||
			path == "/v1/embeddings" ||
			path == "/v1/images/generations")
}

// shouldExemptQuotaCheck 判断是否豁免配额检查
func shouldExemptQuotaCheck(tenantID, ownerUser string) bool {
	// 1. 检查是否豁免 default 租户（可配置）
	if tenantID == "default" && settings.TieredExemptDefaultTenant() {
		return true
	}

	// 2. 检查是否豁免系统内部 key（通过 owner_user 判断）
	// 系统 key 的 owner_user 通常是特殊标识（如 "credential-selfcheck-worker"）
	if settings.TieredExemptInternalKeys() && isSystemOwner(ownerUser) {
		return true
	}

	return false
}

// isSystemOwner 判断是否是系统内部owner
func isSystemOwner(ownerUser string) bool {
	// 与 middleware/origin_mw.go 保持一致的系统owner列表
	systemOwners := []string{
		"credential-selfcheck-worker",
		"model-probe-worker",
		"active-probe-worker",
		"passive-probe-worker",
		"node-probe-worker",
	}
	for _, so := range systemOwners {
		if ownerUser == so {
			return true
		}
	}
	return false
}

// Context helpers
type quotaCheckResultKey struct{}

func withQuotaCheckResult(ctx context.Context, result *quotaCheckResult) context.Context {
	return context.WithValue(ctx, quotaCheckResultKey{}, result)
}

func getQuotaCheckResult(ctx context.Context) *quotaCheckResult {
	if v := ctx.Value(quotaCheckResultKey{}); v != nil {
		if result, ok := v.(*quotaCheckResult); ok {
			return result
		}
	}
	return nil
}

// Context keys for tenant and user identification
const (
	tenantIDCtxKey  = "middleware.tenant_id"
	ownerUserCtxKey = "auth.owner_user" // 与origin_mw.go保持一致
)

func getTenantIDFromContext(ctx context.Context) string {
	// 优先从middleware设置的key读取
	if v := ctx.Value(tenantIDCtxKey); v != nil {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	// 兼容：从domains/session包设置的key读取（通过类型匹配）
	// 使用相同结构的匿名类型作为key
	type tenantIDContextKey struct{}
	if v := ctx.Value(tenantIDContextKey{}); v != nil {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return "default"
}

func getOwnerUserFromContext(ctx context.Context) string {
	// auth_mw.go 在验证后注入 "auth.owner_user"
	if v := ctx.Value(ownerUserCtxKey); v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
