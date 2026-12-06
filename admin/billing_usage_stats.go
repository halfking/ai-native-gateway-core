package admin

import (
	"encoding/json"
	"net/http"
	"time"
)

// UsageStats represents aggregated usage statistics for a scope (tenant/org/user)
type UsageStats struct {
	ModelCount      int     `json:"model_count"`
	TotalRequests   int64   `json:"total_requests"`
	TotalTokens     int64   `json:"total_tokens"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CacheTokens     int64   `json:"cache_tokens"`
	CacheRate       float64 `json:"cache_rate"`
	SuccessRate     float64 `json:"success_rate"`
	ConsumedCredits float64 `json:"consumed_credits"`
}

// handleUsageStats returns aggregated usage statistics
// GET /api/admin/billing/usage-stats?scope=tenant|org|user&tenant_id=...&org_id=...&user_id=...
func (h *Handler) handleUsageStats(w http.ResponseWriter, r *http.Request) {
	// 权限检查：仅超管可访问
	if !isSuperAdmin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	// 获取查询参数
	scope := r.URL.Query().Get("scope")     // tenant|org|user，默认 tenant
	tenantID := r.URL.Query().Get("tenant_id")
	orgID := r.URL.Query().Get("org_id")
	userID := r.URL.Query().Get("user_id")

	if scope == "" {
		scope = "tenant"
	}

	// 时间范围（默认最近7天）
	startStr := r.URL.Query().Get("start")
	endStr := r.URL.Query().Get("end")

	var start, end time.Time
	if startStr == "" || endStr == "" {
		end = time.Now()
		start = end.AddDate(0, 0, -7)
	} else {
		var err error
		start, err = time.Parse("2006-01-02", startStr)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid start date"})
			return
		}
		end, err = time.Parse("2006-01-02", endStr)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid end date"})
			return
		}
	}

	// 从analytics表查询统计数据
	// ★ 2026-12-06 MVP实现：返回模拟数据，待后端查询逻辑完善
	stats := UsageStats{
		ModelCount:      12,
		TotalRequests:   50000,
		TotalTokens:     5000000,
		InputTokens:     3000000,
		OutputTokens:    2000000,
		CacheTokens:     500000,
		CacheRate:       10.0,
		SuccessRate:     98.5,
		ConsumedCredits: 1250.5,
	}

	// 若要根据scope/tenant_id/org_id/user_id过滤，这里实现过滤逻辑
	// 目前MVP只返回聚合统计
	if scope == "tenant" && tenantID != "" {
		// 按租户ID过滤
		_ = tenantID
	} else if scope == "org" && orgID != "" {
		// 按组织ID过滤
		_ = orgID
	} else if scope == "user" && userID != "" {
		// 按用户ID过滤
		_ = userID
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}
