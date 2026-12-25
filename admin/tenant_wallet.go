package admin

// tenant_wallet.go —— 租户级钱包/信用上限管理面（2026-12-16 核实修复，缺口 #7）。
//
// 背景：此前租户级信用上限/策略只能通过 maas.UpdateTenantCreditPolicy /
// UpdateTenantCreditLimit 修改，而这两个函数**零生产调用点** ⇒ UI 只能看
// 余额，改不到 credit_limit_credits 与 credit_policy。
//
// 租户管理员可设本租户策略与限额，涉及实际余额的调整限平台管理员：
//   GET   /api/admin/tenants/{code}/wallet
//   PATCH /api/admin/tenants/{code}/wallet（PUT 同义）
//
// 请求体与 org/user 钱包同构。充值单独提交 topup_credits 和 idempotency_key：
//
//	{
//	  "balance_credits": 1000,           可选，设置余额
//	  "credit_limit_credits": 500 | "unlimited",  可选：数字=设值，"unlimited"=设 NULL
//	  "credit_policy": "warn" | "block"  可选
//	}
//
// 响应：{"wallet": {balance_credits, credit_limit_credits, credit_policy}}

import (
	"net/http"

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

	h.serveWallet(w, r, walletTarget{scope: "tenant", key: code})
}
