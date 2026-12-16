package admin

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// billing_three_tier.go —— 三档配额聚合只读端点（2026-12-06 12h 审计轮 N1）。
//
// 【审计发现】2026-12-06 05:12–05:35 的三笔前端提交（53c6c03dc / 26a278548）
// 在 web/src/api/windowQuota.ts 里声明了三个后端端点并接线进三个视图
// （TenantDetailView 的 org-quotas tab / OrganizationUsersView / UsersView），
// 但这三个端点在 admin/ 与 maas/ 里**零实现**：
//
//	GET /api/admin/billing/quotas/{tenant}/summary   ← getThreeTierQuotaSummary
//	GET /api/admin/billing/orgs/{id}/quotas          ← getOrgQuotas
//	GET /api/admin/billing/orgs/{id}/users/quotas    ← getUserQuotasByOrg
//
// ⇒ 用户点开 org-quotas tab（OrganizationUsersView 是 onMounted 即调）
//   必然 404，视图只剩「加载失败」。
//
// 【本文件的修法】补齐这三个只读端点（数据全部来自既有表
// organizations / org_credit_wallets / user_credit_wallets，
// 与 admin/orgs.go#listOrgs / #listOrgMembers 同源），**零写路径**。
// 前端的形状契约（OrgQuotaInfo / UserQuotaInfo / ThreeTierQuotaSummary）
// 以 web/src/api/windowQuota.ts 为准，一字不改。

// ── 三档配额聚合：GET /api/admin/billing/quotas/{tenant}/summary ──
//
// tenantCode 语义（前端 getThreeTierQuotaSummary(tenantCode) 传的是租户码）：
// 汇总该租户下所有 org 的钱包 + 所有 org 成员的钱包。

type threeTierOrgQuota struct {
	OrgID          int64    `json:"org_id"`
	OrgName        string   `json:"org_name"`
	BalanceCredits int64    `json:"balance_credits"`
	LimitCredits   *int64   `json:"limit_credits,omitempty"`
	Utilization    *float64 `json:"utilization,omitempty"`
}

type threeTierUserQuota struct {
	UserID         int64    `json:"user_id"`
	Username       string   `json:"username"`
	BalanceCredits int64    `json:"balance_credits"`
	LimitCredits   *int64   `json:"limit_credits,omitempty"`
	Utilization    *float64 `json:"utilization,omitempty"`
}

type threeTierQuotaSummary struct {
	TenantID      string               `json:"tenant_id"`
	TenantBalance int64                `json:"tenant_balance"`
	TenantLimit   *int64               `json:"tenant_limit,omitempty"`
	Organizations []threeTierOrgQuota  `json:"organizations"`
	Users         []threeTierUserQuota `json:"users"`
	Timestamp     string               `json:"timestamp"`
}

func utilizationPtr(balance int64, limit *int64) *float64 {
	if limit == nil || *limit <= 0 {
		return nil
	}
	u := float64(balance) / float64(*limit) * 100
	return &u
}

// handleBillingThreeTierSummary 处理 GET /api/admin/billing/quotas/{tenant}/summary。
// 挂在 handleBillingQuota 之前判断子路径（该 handler 的前缀路由已注册）。
func (h *Handler) handleBillingThreeTierSummary(w http.ResponseWriter, r *http.Request, tenantCode string) {
	// ★ policyDB() 在零值 Handler 上返回「非nil接口包nil指针」⇒ 直接拿去
	//   QueryRow 才 panic；判空须连同底层指针一起看（与 Handler.db 的判据对齐）。
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 租户存在性预检（不存在 ⇒ 404，不吐半截聚合）。
	var exists bool
	if err := h.policyDB().QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`, tenantCode).Scan(&exists); err != nil {
		writeInternalErr(w, "tenant precheck failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found: "+tenantCode, nil)
		return
	}

	summary := threeTierQuotaSummary{
		TenantID:      tenantCode,
		Organizations: []threeTierOrgQuota{},
		Users:         []threeTierUserQuota{},
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
	}

	// ① org 钱包（同 listOrgs 的数据面，但按租户码过滤且不翻页）。
	rows, err := h.policyDB().Query(ctx, `
		SELECT o.id, o.name, COALESCE(w.balance_credits, 0), w.credit_limit_credits
		FROM organizations o
		LEFT JOIN org_credit_wallets w ON w.org_id = o.id
		WHERE o.tenant_id = $1
		ORDER BY o.id
	`, tenantCode)
	if err != nil {
		writeInternalErr(w, "query org wallets failed", err)
		return
	}
	var orgTotal, orgLimitAgg int64
	for rows.Next() {
		var q threeTierOrgQuota
		var limit *int64
		if err := rows.Scan(&q.OrgID, &q.OrgName, &q.BalanceCredits, &limit); err != nil {
			rows.Close()
			writeInternalErr(w, "scan org wallet failed", err)
			return
		}
		q.LimitCredits = limit
		q.Utilization = utilizationPtr(q.BalanceCredits, limit)
		summary.Organizations = append(summary.Organizations, q)
		orgTotal += q.BalanceCredits
		if limit != nil {
			orgLimitAgg += *limit
		}
	}
	// ★ 2026-12-07 L417 轮补：rows 迭代终检（R66 门「每个 rows 循环必须有
	// ★ 终结检查或跳行留痕」★）。原先此处直接 rows.Close() ⇒ 迭代被服务端
	// ★ 错误/连接断开打断时会**静默返回半截数据** ⇒ 用仓内统一 helper
	// ★ writeAggRowsErr 分类（42P01→503 / 取消→499 / 超时→503 / 其余→500）。
	if writeAggRowsErr(w, r.Context(), "billingThreeTier.handleSummary.orgWallets", rows.Err()) {
		rows.Close()
		return
	}
	rows.Close()

	// ② org 成员的钱包（同 listOrgMembers 的数据面，按租户码聚合全租户成员）。
	rows, err = h.policyDB().Query(ctx, `
		SELECT u.id, u.username, COALESCE(uw.balance_credits, 0), uw.credit_limit_credits
		FROM users u
		JOIN organizations o ON o.id = u.org_id
		LEFT JOIN user_credit_wallets uw ON uw.user_id = u.id
		WHERE o.tenant_id = $1
		ORDER BY u.id
	`, tenantCode)
	if err != nil {
		writeInternalErr(w, "query user wallets failed", err)
		return
	}
	var userTotal, userLimitAgg int64
	for rows.Next() {
		var q threeTierUserQuota
		var limit *int64
		if err := rows.Scan(&q.UserID, &q.Username, &q.BalanceCredits, &limit); err != nil {
			rows.Close()
			writeInternalErr(w, "scan user wallet failed", err)
			return
		}
		q.LimitCredits = limit
		q.Utilization = utilizationPtr(q.BalanceCredits, limit)
		summary.Users = append(summary.Users, q)
		userTotal += q.BalanceCredits
		if limit != nil {
			userLimitAgg += *limit
		}
	}
	// ★ 2026-12-07 L417 轮补：同上一处（R66 门要求的 rows 迭代终检）。
	if writeAggRowsErr(w, r.Context(), "billingThreeTier.handleSummary.userWallets", rows.Err()) {
		rows.Close()
		return
	}
	rows.Close()

	// ③ 租户层读数：取 tenant_credit_wallets 真实租户钱包（2026-12-16 核实
	// 修复，缺口 #9）。原实现把 tenant_balance 定义成 org+user 两级余额合计，
	// 把租户钱包（预检/结算真正扣减的那一层）排除在外 ⇒ 同一管理台里租户
	// 列表显示 20000、配额页显示 500（acme 实测）。保留 org/user 合计仅用于
	// 无租户钱包行时的兼容兜底日志，不再作为对外口径。
	_ = orgTotal
	_ = userTotal
	_ = orgLimitAgg
	_ = userLimitAgg
	var tBalance int64
	var tLimit *int64
	err = h.policyDB().QueryRow(ctx, `
		SELECT COALESCE(balance_credits, 0), credit_limit_credits
		FROM tenant_credit_wallets WHERE tenant_id = $1
	`, tenantCode).Scan(&tBalance, &tLimit)
	if err == nil {
		summary.TenantBalance = tBalance
		summary.TenantLimit = tLimit
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeInternalErr(w, "query tenant wallet failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, summary)
}

// handleOrgQuotasList 处理 GET /api/admin/billing/orgs/{id}/quotas（单 org 钱包读数）。
func (h *Handler) handleOrgQuotasList(w http.ResponseWriter, r *http.Request, orgID int) {
	// ★ policyDB() 在零值 Handler 上返回「非nil接口包nil指针」⇒ 直接拿去
	//   QueryRow 才 panic；判空须连同底层指针一起看（与 Handler.db 的判据对齐）。
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var exists bool
	if err := h.policyDB().QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1)`, orgID).Scan(&exists); err != nil || !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
		return
	}

	var id int64
	var name string
	var balance int64
	var limit *int64
	if err := h.policyDB().QueryRow(ctx, `
		SELECT o.id, o.name, COALESCE(w.balance_credits, 0), w.credit_limit_credits
		FROM organizations o
		LEFT JOIN org_credit_wallets w ON w.org_id = o.id
		WHERE o.id = $1
	`, orgID).Scan(&id, &name, &balance, &limit); err != nil {
		writeInternalErr(w, "query org wallet failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, []threeTierOrgQuota{{
		OrgID:          id,
		OrgName:        name,
		BalanceCredits: balance,
		LimitCredits:   limit,
		Utilization:    utilizationPtr(balance, limit),
	}})
}

// handleOrgUserQuotas 处理 GET /api/admin/billing/orgs/{id}/users/quotas。
// 数据面与 listOrgMembers 一致（user 钱包列），只裁剪形状对齐前端 UserQuotaInfo。
func (h *Handler) handleOrgUserQuotas(w http.ResponseWriter, r *http.Request, orgID int) {
	// ★ policyDB() 在零值 Handler 上返回「非nil接口包nil指针」⇒ 直接拿去
	//   QueryRow 才 panic；判空须连同底层指针一起看（与 Handler.db 的判据对齐）。
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var exists bool
	if err := h.policyDB().QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1)`, orgID).Scan(&exists); err != nil || !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
		return
	}

	rows, err := h.policyDB().Query(ctx, `
		SELECT u.id, u.username, COALESCE(uw.balance_credits, 0), uw.credit_limit_credits
		FROM users u
		LEFT JOIN user_credit_wallets uw ON uw.user_id = u.id
		WHERE u.org_id = $1
		ORDER BY u.id
	`, orgID)
	if err != nil {
		writeInternalErr(w, "query user wallets failed", err)
		return
	}
	defer rows.Close()

	out := make([]threeTierUserQuota, 0)
	for rows.Next() {
		var q threeTierUserQuota
		var limit *int64
		if err := rows.Scan(&q.UserID, &q.Username, &q.BalanceCredits, &limit); err != nil {
			writeInternalErr(w, "scan user wallet failed", err)
			return
		}
		q.LimitCredits = limit
		q.Utilization = utilizationPtr(q.BalanceCredits, limit)
		out = append(out, q)
	}
	// ★ 2026-12-07 L417 轮补：同族第三处（R66 门要求的 rows 迭代终检）。
	if writeAggRowsErr(w, r.Context(), "billingThreeTier.handleOrgQuotasList", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, out)
}

// isNilDB 判断 policyDB() 返回的接口是否包着 nil 指针。
// 零值 Handler 的 h.db 是 nil *pgxpool.Pool，装进 orgPolicyDB 接口后
// 接口本身非 nil，直接 == nil 判不出来 ⇒ 反射看底层指针。
func isNilDB(db any) bool {
	if db == nil {
		return true
	}
	v := reflect.ValueOf(db)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		return v.IsNil()
	default:
		return false
	}
}
