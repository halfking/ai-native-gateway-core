package admin

// tenant_wallet.go —— 租户级钱包/信用上限管理面（2026-12-16 核实修复，缺口 #7）。
//
// 背景：此前租户级信用上限/策略只能通过 maas.UpdateTenantCreditPolicy /
// UpdateTenantCreditLimit 修改，而这两个函数**零生产调用点** ⇒ UI 只能看
// 余额，改不到 credit_limit_credits 与 credit_policy。
//
// 路由（挂在 /api/admin/tenants/ 前缀下，外层已是 h.superAdmin）：
//   GET   /api/admin/tenants/{code}/wallet
//   PATCH /api/admin/tenants/{code}/wallet（PUT 同义）
//
// 请求体与 org/user 钱包同构（updateOrgWalletRequest 的三态 limit 解析直接复用）：
//
//	{
//	  "balance_credits": 1000,           可选，设置余额
//	  "credit_limit_credits": 500 | "unlimited",  可选：数字=设值，"unlimited"=设 NULL
//	  "credit_policy": "warn" | "block"  可选
//	}
//
// 响应：{"wallet": {balance_credits, credit_limit_credits, credit_policy}}

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

func (h *Handler) handleTenantWallet(w http.ResponseWriter, r *http.Request, code string) {
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPatch && r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PATCH, PUT")
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	var req updateOrgWalletRequest
	if r.Method != http.MethodGet {
		if err := readJSON(r, &req); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
			return
		}
		if req.CreditPolicy != nil && *req.CreditPolicy != "warn" && *req.CreditPolicy != "block" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "credit_policy must be 'warn' or 'block'", nil)
			return
		}
	}
	limitVal, setNull, keep, perr := parseCreditLimit(req.CreditLimitCredits)
	if perr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, perr.Error(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 租户存在性预检（在任何写之前；不存在 ⇒ 404，避免 FK 违约被当 500）。
	var exists bool
	if err := h.policyDB().QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)`, code).Scan(&exists); err != nil {
		writeInternalErr(w, "tenant precheck failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found: "+code, nil)
		return
	}

	if r.Method != http.MethodGet {
		// 2026-12-16 复审修复（中-5）：写路径包事务——避免第 4 条 Exec 失败时
		// 前三步已提交的半截状态。
		tx, err := h.policyDB().Begin(ctx)
		if err != nil {
			writeInternalWriteErr(w, "begin tenant wallet tx failed", err)
			return
		}
		//nolint:errcheck // deferred rollback, best-effort
		defer tx.Rollback(ctx)

		if _, err := tx.Exec(ctx, `
			INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, credit_limit_credits, credit_policy)
			VALUES ($1, COALESCE($2, 0), NULL, COALESCE($3, 'warn'))
			ON CONFLICT (tenant_id) DO NOTHING
		`, code, req.BalanceCredits, req.CreditPolicy); err != nil {
			writeInternalWriteErr(w, "ensure tenant wallet failed", err)
			return
		}
		if req.BalanceCredits != nil {
			if _, err := tx.Exec(ctx,
				`UPDATE tenant_credit_wallets SET balance_credits = $2, updated_at = now() WHERE tenant_id = $1`, code, *req.BalanceCredits); err != nil {
				writeInternalWriteErr(w, "update tenant balance failed", err)
				return
			}
		}
		if req.CreditPolicy != nil {
			if _, err := tx.Exec(ctx,
				`UPDATE tenant_credit_wallets SET credit_policy = $2, updated_at = now() WHERE tenant_id = $1`, code, *req.CreditPolicy); err != nil {
				writeInternalWriteErr(w, "update tenant credit policy failed", err)
				return
			}
		}
		if !keep {
			if setNull {
				if _, err := tx.Exec(ctx,
					`UPDATE tenant_credit_wallets SET credit_limit_credits = NULL, updated_at = now() WHERE tenant_id = $1`, code); err != nil {
					writeInternalWriteErr(w, "clear tenant credit limit failed", err)
					return
				}
			} else {
				if _, err := tx.Exec(ctx,
					`UPDATE tenant_credit_wallets SET credit_limit_credits = $2, updated_at = now() WHERE tenant_id = $1`, code, *limitVal); err != nil {
					writeInternalWriteErr(w, "update tenant credit limit failed", err)
					return
				}
			}
		}
		if err := tx.Commit(ctx); err != nil {
			writeInternalWriteErr(w, "commit tenant wallet tx failed", err)
			return
		}
	}

	var balance int64
	var limit *int64
	var policy string
	if err := h.policyDB().QueryRow(ctx, `
		SELECT COALESCE(balance_credits, 0), credit_limit_credits, COALESCE(credit_policy, 'warn')
		FROM tenant_credit_wallets WHERE tenant_id = $1
	`, code).Scan(&balance, &limit, &policy); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "tenant wallet not found: "+code, nil)
			return
		}
		writeInternalErr(w, "read tenant wallet failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"wallet": orgWalletInfo{BalanceCredits: &balance, CreditLimitCredits: limit, CreditPolicy: policy},
	})
}
