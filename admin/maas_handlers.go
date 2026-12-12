package admin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/maas"
)

func (h *Handler) registerMaasRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/maas/settings", h.superAdmin(h.handleMaasSettings))
	mux.HandleFunc("/api/admin/maas/model-rates/batch", h.superAdmin(h.handleMaasModelRateBatch))
	mux.HandleFunc("/api/admin/maas/model-rates/batch-reset", h.superAdmin(h.handleMaasModelRateBatchReset))
	mux.HandleFunc("/api/admin/maas/model-rates/batch-fill-global", h.superAdmin(h.handleMaasModelRateBatchFillGlobal))
	mux.HandleFunc("/api/admin/maas/model-rates", h.superAdmin(h.handleMaasModelRates))
	mux.HandleFunc("/api/admin/maas/model-rates/", h.superAdmin(h.handleMaasModelRateByID))
	mux.HandleFunc("/api/admin/maas/model-price-history", h.superAdmin(h.handleMaasModelPriceHistory))
	mux.HandleFunc("/api/admin/maas/model-price-changes", h.superAdmin(h.handleMaasModelPriceChanges))
	mux.HandleFunc("/api/admin/maas/model-price-mode", h.superAdmin(h.handleMaasModelPriceMode))
	// 2026-11-09（运营审计轮项4）：营销管理面。
	mux.HandleFunc("/api/admin/maas/plans-upsert", h.superAdmin(h.handleAdminMaasPlansUpsert))
	mux.HandleFunc("/api/admin/maas/plans/", h.superAdmin(h.handleAdminMaasPlanByIDPatch))
	mux.HandleFunc("/api/admin/maas/topup-packages-upsert", h.superAdmin(h.handleAdminMaasTopupUpsert))
	mux.HandleFunc("/api/admin/maas/topup-packages/", h.superAdmin(h.handleAdminMaasTopupByIDPatch))
	mux.HandleFunc("/api/admin/maas/coupons/", h.superAdmin(h.handleAdminMaasCouponByIDPatch))
	mux.HandleFunc("/api/admin/maas/campaigns/", h.superAdmin(h.handleAdminMaasCampaignStatus))
	mux.HandleFunc("/api/admin/maas/campaigns", h.superAdmin(h.handleAdminMaasCampaigns))
	// 2026-11-10（行情整合轮）：940 行情面【只读】消费——同步器
	// scripts/market-price-sync.py（宿主侧）单向落库，这里只读展示与对账，
	// 行情价禁止回流路由/计费表（红线）。
	mux.HandleFunc("/api/admin/maas/market-price-overview", h.superAdmin(h.handleMaasMarketPriceOverview))
	mux.HandleFunc("/api/admin/maas/market-price-sync-status", h.superAdmin(h.handleMaasMarketPriceSyncStatus))
	// ★ 2026-11-17（定价对比完善轮）：定价建议 —— 用采集到的 MaaS 行情价
	//   按策略（复制某平台 / 平均 / 最低 / 地板×加成）生成本地零售价建议，
	//   运营预览后「一键执行」；写入经 model_price_versions 期次账 + 批次留痕
	//   ⇒ 价格变更历史唯一、可审计。
	//   ★ 与采集侧红线的分界：**自动**同步禁止回流计费面；这里是**显式**
	//     人工动作（confirm=true + superAdmin）⇒ 回流有据可查。
	mux.HandleFunc("/api/admin/market/pricing-suggestions", h.superAdmin(h.handlePricingSuggestions))
	mux.HandleFunc("/api/admin/market/pricing-apply", h.superAdmin(h.handlePricingApply))
	mux.HandleFunc("/api/admin/market/pricing-batches", h.superAdmin(h.handlePricingSuggestionBatches))
	mux.HandleFunc("/api/admin/maas/plans", h.superAdmin(h.handleMaasPlans))
	mux.HandleFunc("/api/admin/maas/topup-packages", h.superAdmin(h.handleMaasTopupPackages))
	mux.HandleFunc("/api/admin/maas/tenants/", h.superAdmin(h.handleMaasTenantAdmin))
	mux.HandleFunc("/api/admin/maas/v2/tenants/{code}/usage/{section}", h.superAdmin(h.handleMaaSUsageV2))
	mux.HandleFunc("/api/admin/maas/orders", h.superAdmin(h.handleAdminMaasOrders))
	mux.HandleFunc("/api/admin/maas/orders/", h.superAdmin(h.handleAdminMaasOrderByID))

	mux.HandleFunc("/api/maas/settings", h.admin(h.handleMaasPublicSettings))
	mux.HandleFunc("/api/maas/models", h.admin(h.handleMaasPublicModels))
	mux.HandleFunc("/api/maas/plans", h.admin(h.handleMaasPublicPlans))
	mux.HandleFunc("/api/maas/topup-packages", h.admin(h.handleMaasPublicTopup))
	mux.HandleFunc("/api/maas/wallet", h.admin(h.handleMaasWallet))
	mux.HandleFunc("/api/maas/account", h.admin(h.handleMaasAccount))
	mux.HandleFunc("/api/maas/ledger", h.admin(h.handleMaasLedger))
	mux.HandleFunc("/api/maas/orders", h.admin(h.handleMaasOrders))
	mux.HandleFunc("/api/maas/orders/", h.admin(h.handleMaasOrderByID))
	mux.HandleFunc("/api/maas/usage/summary", h.admin(h.handleMaasUsageSummary))
	mux.HandleFunc("/api/maas/v2/usage/summary", h.admin(h.handleMaaSUsageV2))
	mux.HandleFunc("/api/maas/v2/usage/requests", h.admin(h.handleMaaSUsageV2))
	mux.HandleFunc("/api/maas/v2/my/{section}", h.admin(h.handleMaaSUsageV2))

	h.registerMaasBillingRoutes(mux)
	h.registerMaasMyRoutes(mux)
	h.registerMaasCampaignReconcileRoutes(mux)
}

func (h *Handler) maasSvc() *maas.Service {
	if h.db == nil {
		return nil
	}
	return maas.NewService(h.db)
}

func (h *Handler) handleMaasSettings(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		st, err := svc.GetSettings(r.Context())
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, st)
	case http.MethodPut:
		var body maas.Settings
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		if body.BaseCreditsPer1MIn <= 0 && body.BaseCreditsPer1M <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "base_credits_per_1m_in must be positive", nil)
			return
		}
		if body.GlobalDiscount < 0 || body.GlobalDiscount > 1 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "global_discount must be between 0 and 1", nil)
			return
		}
		if err := svc.UpdateSettings(r.Context(), body); err != nil {
			writeInternalWriteErr(w, "update settings failed", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// handleMaasModelPriceHistory GET /api/admin/maas/model-price-history
// ?canonical_id=&billing_mode=&limit= —— 一个模型的价格期历史（新→旧）。
// 2026-11-09（运营审计轮项2，迁移 952）。
func (h *Handler) handleMaasModelPriceHistory(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	q := r.URL.Query()
	id, err := strconv.Atoi(q.Get("canonical_id"))
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "canonical_id required", nil)
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := svc.ListModelPriceVersions(r.Context(), id, q.Get("billing_mode"), limit)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleMaasModelPriceChanges GET /api/admin/maas/model-price-changes
// ?days=&limit= —— 全局订价变化流（「订价变化模式」数据面）。
func (h *Handler) handleMaasModelPriceChanges(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	q := r.URL.Query()
	days, _ := strconv.Atoi(q.Get("days"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := svc.ListModelPriceChanges(r.Context(), days, limit)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleMaasModelPriceMode PUT /api/admin/maas/model-price-mode —— 为
// token_plan / booster_pack 模式写入一个参考价期（「一个模型一种模式一个
// 价格」；pay_as_you_go 期由 model-rates 写路径自动快照）。
func (h *Handler) handleMaasModelPriceMode(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var body struct {
		CanonicalID int    `json:"canonical_id"`
		BillingMode string `json:"billing_mode"`
		Prices      maas.ModelRateUpsert
		Note        string `json:"note"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if err := svc.UpsertModelPriceVersionForMode(r.Context(), body.CanonicalID, body.BillingMode, body.Prices, body.Note); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleMaasModelRates(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		resp, err := svc.ListAdminModelRates(r.Context())
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, resp)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleMaasModelRateByID(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/admin/maas/model-rates/")
	id, err := strconv.Atoi(strings.Trim(idStr, "/"))
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid canonical_id", nil)
		return
	}
	switch r.Method {
	case http.MethodPut:
		var body maas.ModelRateUpsert
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		if err := svc.UpsertModelRate(r.Context(), id, body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case http.MethodPatch:
		var body struct {
			Fields []string `json:"fields"`
		}
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		if err := svc.ResetModelRateFields(r.Context(), id, body.Fields); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				respPkg.WriteJSONError(w, http.StatusNotFound, "no custom rate for model", nil)
				return
			}
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case http.MethodDelete:
		if err := svc.DeleteModelRate(r.Context(), id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				respPkg.WriteJSONError(w, http.StatusNotFound, "no custom rate for model", nil)
				return
			}
			writeInternalWriteErr(w, "delete model rate failed", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleMaasModelRateBatch(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req struct {
		Updates []maas.ModelRateUpsertWithID `json:"updates"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if len(req.Updates) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "updates required", nil)
		return
	}
	updated, err := svc.BatchUpsertModelRates(r.Context(), req.Updates)
	if err != nil {
		writeInternalWriteErr(w, "batch upsert model rates failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"updated": updated})
}

// handleMaasModelRateBatchReset clears the given custom pricing fields across
// many canonical ids in one round trip (e.g. reset all selected rows).
func (h *Handler) handleMaasModelRateBatchReset(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req struct {
		Items []maas.BatchResetWithID `json:"items"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if len(req.Items) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "items required", nil)
		return
	}
	updated, err := svc.BatchResetModelRates(r.Context(), req.Items)
	if err != nil {
		writeInternalWriteErr(w, "batch reset model rates failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"updated": updated})
}

// handleMaasModelRateBatchFillGlobal materialises the current global
// effective rate onto the given canonical ids. Useful for "freeze current
// discount" operations.
func (h *Handler) handleMaasModelRateBatchFillGlobal(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req struct {
		Items []maas.BatchFillGlobalWithID `json:"items"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if len(req.Items) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "items required", nil)
		return
	}
	written, err := svc.BatchFillGlobalModelRates(r.Context(), req.Items)
	if err != nil {
		writeInternalWriteErr(w, "batch fill global model rates failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"updated": written})
}

func (h *Handler) handleMaasPlans(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	items, err := svc.ListPlans(r.Context(), false)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasTopupPackages(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	items, err := svc.ListTopupPackages(r.Context(), false)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasTenantAdmin(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/maas/tenants/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
		return
	}
	tenantCode := parts[0]
	action := parts[1]
	switch action {
	case "wallet":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		wallet, err := svc.GetWallet(r.Context(), tenantCode)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, wallet)
	case "account":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		account, err := svc.GetAccount(r.Context(), tenantCode)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, account)
	case "usage":
		if len(parts) < 3 || parts[1] != "usage" {
			respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
			return
		}
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		days := 7
		if v := r.URL.Query().Get("days"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				days = n
			}
		}
		limit := 10
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				limit = n
			}
		}
		switch parts[2] {
		case "summary":
			summary, err := svc.QueryUsageSummaryWithCost(r.Context(), tenantCode, days, limit)
			if err != nil {
				writeInternalErr(w, "internal error (see server logs)", err)
				return
			}
			respPkg.WriteJSON(w, http.StatusOK, summary)
		case "detail":
			ownerUser := r.URL.Query().Get("owner_user")
			detail, err := svc.QueryConsumptionDetail(r.Context(), tenantCode, ownerUser, days)
			if err != nil {
				writeInternalErr(w, "internal error (see server logs)", err)
				return
			}
			respPkg.WriteJSON(w, http.StatusOK, detail)
		default:
			respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
		}
	case "ledger":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		limit := 50
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				limit = n
			}
		}
		items, err := svc.ListLedger(r.Context(), tenantCode, limit)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	case "adjust":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		var body struct {
			Amount int64  `json:"amount"`
			Note   string `json:"note"`
		}
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		if err := svc.AdjustCredits(r.Context(), tenantCode, body.Amount, body.Note); err != nil {
			writeInternalWriteErr(w, "adjust credits failed", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "grant":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		var body struct {
			GrantedCredits int64  `json:"granted_credits"`
			Note           string `json:"note"`
		}
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		if err := svc.GrantCredits(r.Context(), tenantCode, body.GrantedCredits, body.Note); err != nil {
			writeInternalWriteErr(w, "grant credits failed", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "orders":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		limit := 20
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				limit = n
			}
		}
		items, err := svc.ListOrders(r.Context(), tenantCode, limit)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
	}
}

func (h *Handler) handleMaasPublicSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	st, err := svc.GetSettings(r.Context())
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.
		// Tenants see conversion knobs only, not internal cost data.
		WriteJSON(w, http.StatusOK, map[string]any{
			"cents_per_credit":    st.CentsPerCredit,
			"base_credits_per_1m": st.BaseCreditsPer1M,
			"currency_display":    st.CurrencyDisplay,
		})
}

func (h *Handler) handleMaasPublicModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	items, err := svc.ListPublicModels(r.Context())
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasPublicPlans(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	items, err := svc.ListPlans(r.Context(), true)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasPublicTopup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	items, err := svc.ListTopupPackages(r.Context(), true)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	tenantID := GetTenantID(r)
	wallet, err := svc.GetWallet(r.Context(), tenantID)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, wallet)
}

func (h *Handler) handleMaasAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	tenantID := GetTenantID(r)
	account, err := svc.GetAccount(r.Context(), tenantID)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, account)
}

func (h *Handler) handleMaasOrders(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit := 20
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				limit = n
			}
		}
		tenantID := GetTenantID(r)
		items, err := svc.ListOrders(r.Context(), tenantID, limit)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	case http.MethodPost:
		var body maas.CreateOrderRequest
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		tenantID := GetTenantID(r)
		order, err := svc.CreateOrder(r.Context(), tenantID, body)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusCreated, order)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleMaasOrderByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/maas/orders/")
	id, err := strconv.ParseInt(strings.Trim(idStr, "/"), 10, 64)
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid order id", nil)
		return
	}
	tenantID := GetTenantID(r)
	order, err := svc.GetOrder(r.Context(), id, tenantID)
	if err != nil {
		writeLookupErr(w, "order not found", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, order)
}

func (h *Handler) handleAdminMaasOrders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	items, err := svc.ListOrders(r.Context(), "", limit)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleAdminMaasOrderByID(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/maas/orders/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid order id", nil)
		return
	}
	if len(parts) >= 2 && parts[1] == "confirm" {
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		var body struct {
			Note string `json:"note"`
		}
		_ = readJSONRequired(r, &body)
		if err := svc.ConfirmOrder(r.Context(), id, body.Note); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	order, err := svc.GetOrder(r.Context(), id, "")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "order not found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, order)
}

func (h *Handler) handleMaasUsageSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	days := 7
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			days = n
		}
	}
	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	tenantID := GetTenantID(r)
	summary, err := svc.QueryUsageSummary(r.Context(), tenantID, days, limit)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, summary)
}

func (h *Handler) handleMaasLedger(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	tenantID := GetTenantID(r)
	items, err := svc.ListLedger(r.Context(), tenantID, limit)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ---- 2026-11-09（运营审计轮项4）：营销管理面（套餐/加油包/券/活动） ----

func (h *Handler) handleAdminMaasPlansUpsert(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var body maas.PlanUpsert
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if err := svc.UpsertPlan(r.Context(), body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleAdminMaasPlanByIDPatch(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPatch {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/maas/plans/"), "/")
	id, err := strconv.Atoi(idStr)
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid plan id", nil)
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSONRequired(r, &body); err != nil || body.Enabled == nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "enabled required", nil)
		return
	}
	if err := svc.SetPlanEnabled(r.Context(), id, *body.Enabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "plan not found", nil)
			return
		}
		writeInternalWriteErr(w, "set plan enabled failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleAdminMaasTopupUpsert(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var body maas.TopupUpsert
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if err := svc.UpsertTopupPackage(r.Context(), body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleAdminMaasTopupByIDPatch(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPatch {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/maas/topup-packages/"), "/")
	id, err := strconv.Atoi(idStr)
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid package id", nil)
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSONRequired(r, &body); err != nil || body.Enabled == nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "enabled required", nil)
		return
	}
	if err := svc.SetTopupPackageEnabled(r.Context(), id, *body.Enabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "package not found", nil)
			return
		}
		writeInternalWriteErr(w, "set topup package enabled failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleAdminMaasCouponByIDPatch(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPatch {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/maas/coupons/"), "/")
	id, err := strconv.Atoi(idStr)
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid coupon id", nil)
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if err := svc.SetCouponStatus(r.Context(), id, body.Status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "coupon not found", nil)
			return
		}
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleMaasMarketPriceOverview GET /api/admin/maas/market-price-overview
// ?q=&resolved=&limit= —— 市场参考价 vs 我方零售/实付 对比（940 只读面）。
func (h *Handler) handleMaasMarketPriceOverview(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := svc.MarketPriceOverview(r.Context(), q.Get("q"), q.Get("resolved") == "true", limit)
	if err != nil {
		writeInternalWriteErr(w, "market price overview failed", err)
		return
	}
	syncRuns, err := svc.MarketPriceSyncRuns(r.Context(), 3)
	if err != nil {
		syncRuns = nil
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "sync": syncRuns})
}

// handleMaasMarketPriceSyncStatus GET /api/admin/maas/market-price-sync-status
// ?limit= —— 同步台账（源条数 = 落地 + 拒绝，可对账）。
func (h *Handler) handleMaasMarketPriceSyncStatus(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := svc.MarketPriceSyncRuns(r.Context(), limit)
	if err != nil {
		writeInternalWriteErr(w, "market price sync failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleAdminMaasCampaigns(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := svc.ListCampaignsAdmin(r.Context())
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	case http.MethodPost:
		var body maas.CampaignUpsert
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		c, err := svc.CreateCampaign(r.Context(), body)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusCreated, c)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleAdminMaasCampaignStatus(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if r.Method != http.MethodPatch {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	prefix := "/api/admin/maas/campaigns/"
	suffix := "/status"
	path := strings.Trim(r.URL.Path, "/")
	idStr := strings.TrimSuffix(strings.TrimPrefix(path, strings.Trim(prefix, "/")), suffix)
	id64, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id64 <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid campaign id", nil)
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if err := svc.SetCampaignStatus(r.Context(), id64, body.Status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "campaign not found", nil)
			return
		}
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
