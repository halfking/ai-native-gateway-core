package admin

import (
	"net/http"
	"strconv"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/maas"
)

func (h *Handler) registerMaasBillingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/maas/coupons", h.superAdmin(h.handleAdminMaasCoupons))
	mux.HandleFunc("/api/admin/maas/bills/issue", h.superAdmin(h.handleAdminMaasBillsIssue))
	mux.HandleFunc("/api/admin/maas/bills/reconcile", h.superAdmin(h.handleAdminMaasBillsReconcile))
	// ★ 2026-11-27（一周审计轮）：账单支付跟踪路由接线（routemount 门抓出：
	//   registerBillPaymentRoutes 此前零调用点 ⇒ 5 条路由生产 404）。
	h.registerBillPaymentRoutes(mux)

	mux.HandleFunc("/api/maas/bills", h.admin(h.handleMaasBills))
	mux.HandleFunc("/api/maas/bills/export", h.admin(h.handleMaasBillsExport))
	mux.HandleFunc("/api/maas/coupons/activate", h.admin(h.handleMaasCouponActivate))
	mux.HandleFunc("/api/maas/coupons/redemptions", h.admin(h.handleMaasCouponRedemptions))
	mux.HandleFunc("/api/maas/invoices", h.admin(h.handleMaasInvoicesPlaceholder))
}

func (h *Handler) handleAdminMaasCoupons(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit := 50
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				limit = n
			}
		}
		items, err := svc.ListCoupons(r.Context(), limit)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	case http.MethodPost:
		var body maas.CreateCouponRequest
		if err := readJSONRequired(r, &body); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
			return
		}
		if body.CreatedBy == "" {
			body.CreatedBy = "admin"
		}
		c, err := svc.CreateCoupon(r.Context(), body)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		respPkg.WriteJSON(w, http.StatusCreated, c)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleAdminMaasBillsIssue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
		PeriodYM string `json:"period_ym"`
		All      bool   `json:"all"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if body.All {
		issued, skipped, err := svc.IssuePreviousMonthForAllTenants(r.Context(), time.Now().UTC())
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"issued":  issued,
			"skipped": skipped,
			"period":  maas.PreviousPeriodYM(time.Now().UTC(), time.UTC),
		})
		return
	}
	if body.TenantID == "" || body.PeriodYM == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id and period_ym required", nil)
		return
	}
	bill, err := svc.IssueMonthlyBill(r.Context(), body.TenantID, body.PeriodYM)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, bill)
}

func (h *Handler) handleAdminMaasBillsReconcile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	periodYM := r.URL.Query().Get("period_ym")
	if tenantID == "" || periodYM == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id and period_ym required", nil)
		return
	}
	reading, err := svc.ReconcileTripartite(r.Context(), tenantID, periodYM)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, reading)
}

func (h *Handler) handleMaasBills(w http.ResponseWriter, r *http.Request) {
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
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant required", nil)
		return
	}
	limit := 24
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	items, err := svc.ListMonthlyBills(r.Context(), tenantID, limit)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasBillsExport(w http.ResponseWriter, r *http.Request) {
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
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant required", nil)
		return
	}
	items, err := svc.ListMonthlyBills(r.Context(), tenantID, 120)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	csv := maas.FormatBillsCSV(items)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="bills.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(csv))
}

func (h *Handler) handleMaasCouponActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	tenantID := GetTenantID(r)
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant required", nil)
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	red, err := svc.ActivateCoupon(r.Context(), tenantID, body.Code)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, red)
}

func (h *Handler) handleMaasCouponRedemptions(w http.ResponseWriter, r *http.Request) {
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
	items, err := svc.ListCouponRedemptions(r.Context(), tenantID, 20)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMaasInvoicesPlaceholder(w http.ResponseWriter, r *http.Request) {
	svc := h.maasSvc()
	if svc == nil || !svc.Enabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	tenantID := GetTenantID(r)
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant required", nil)
		return
	}
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var body struct {
		BillID *int64 `json:"bill_id"`
	}
	_ = readJSONRequired(r, &body)
	inv, err := svc.CreateInvoicePlaceholder(r.Context(), tenantID, body.BillID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusAccepted, inv)
}

