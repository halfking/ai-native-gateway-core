package admin

// billing_window_trend.go —— 窗口配额页「最近 N 天用量趋势」的真实数据端点
//（2026-12-16 多级额度核实修复）。
//
// 背景：WindowQuotaUsage.vue 原用 Math.random() 生成 7 天趋势（前端原型），
// 现网部署产物里确实带着它 ⇒ 管理台「流量监控」展示的是编造数字。本端点从
// 真实事实表 usage_facts 按 UTC 日聚合（requests/tokens/credits），前端改为
// 消费本端点；缺失日期补 0（真零，不编造）。
//
// 路由：GET /api/admin/billing/quotas/{tenant}/window-trend?days=7
// 权限：与外层 handleBillingQuota 同档（superAdmin 包装）。

import (
	"context"
	"net/http"
	"strconv"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

type windowTrendPoint struct {
	Date     string `json:"date"` // YYYY-MM-DD（UTC）
	Requests int64  `json:"requests"`
	Tokens   int64  `json:"tokens"`
	Credits  int64  `json:"credits"`
}

type windowTrendResponse struct {
	TenantID string             `json:"tenant_id"`
	Days     int                `json:"days"`
	Points   []windowTrendPoint `json:"points"`
}

// handleWindowQuotaTrend 处理 GET /api/admin/billing/quotas/{tenant}/window-trend。
func (h *Handler) handleWindowQuotaTrend(w http.ResponseWriter, r *http.Request, tenantCode string) {
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if tenantCode == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required in path", nil)
		return
	}

	days := 7
	if raw := r.URL.Query().Get("days"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 90 {
			days = n
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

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

	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start := today.AddDate(0, 0, -(days - 1))
	endExclusive := today.AddDate(0, 0, 1)

	rows, err := h.policyDB().Query(ctx, `
		SELECT to_char(occurred_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day,
		       COUNT(*)::bigint AS requests,
		       COALESCE(SUM(total_tokens), 0)::bigint AS tokens,
		       COALESCE(SUM(credits_charged), 0)::bigint AS credits
		FROM usage_facts
		WHERE tenant_id = $1 AND occurred_at >= $2 AND occurred_at < $3
		GROUP BY day
		ORDER BY day
	`, tenantCode, start, endExclusive)
	if err != nil {
		writeInternalErr(w, "query window trend failed", err)
		return
	}
	byDay := make(map[string]windowTrendPoint, days)
	for rows.Next() {
		var p windowTrendPoint
		if err := rows.Scan(&p.Date, &p.Requests, &p.Tokens, &p.Credits); err != nil {
			rows.Close()
			writeInternalErr(w, "scan window trend row failed", err)
			return
		}
		byDay[p.Date] = p
	}
	if writeAggRowsErr(w, r.Context(), "billingWindowTrend", rows.Err()) {
		rows.Close()
		return
	}
	rows.Close()

	points := make([]windowTrendPoint, 0, days)
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		if p, ok := byDay[d]; ok {
			points = append(points, p)
		} else {
			points = append(points, windowTrendPoint{Date: d})
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, windowTrendResponse{
		TenantID: tenantCode,
		Days:     days,
		Points:   points,
	})
}
