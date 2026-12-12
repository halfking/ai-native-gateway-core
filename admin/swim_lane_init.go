package admin

import (
	"context"
	"encoding/json"
	"fmt"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"net/http"
	"time"
)

// SwimLaneInitRequest 泳道初始化请求
type SwimLaneInitRequest struct {
	Hours int `json:"hours"` // 查询最近N小时的数据，默认1小时
}

// SwimLaneInitResponse 泳道初始化响应
type SwimLaneInitResponse struct {
	Requests []SwimLaneRequest `json:"requests"`
	Stats    SwimLaneStats     `json:"stats"`
}

// SwimLaneRequest 单个请求数据
type SwimLaneRequest struct {
	RequestID        string   `json:"request_id"`
	Timestamp        string   `json:"timestamp"`
	Model            string   `json:"model"`
	Vendor           string   `json:"vendor"`
	Provider         string   `json:"provider"`
	Status           string   `json:"status"`
	ErrorKind        string   `json:"error_kind,omitempty"`
	LatencyMS        *int     `json:"latency_ms,omitempty"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
	PromptTokens     *int     `json:"prompt_tokens,omitempty"`
	CompletionTokens *int     `json:"completion_tokens,omitempty"`
}

// SwimLaneStats 统计数据
type SwimLaneStats struct {
	TotalCount    int            `json:"total_count"`
	SuccessCount  int            `json:"success_count"`
	FailureCount  int            `json:"failure_count"`
	VendorStats   map[string]int `json:"vendor_stats"`
	ProviderStats map[string]int `json:"provider_stats"`
	ModelStats    map[string]int `json:"model_stats"`
}

// HandleSwimLaneInit 处理泳道初始化请求
// GET /api/admin/dashboard/swim-lane-init?hours=1
func (h *Handler) HandleSwimLaneInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not available", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	// 解析参数
	hoursStr := r.URL.Query().Get("hours")
	hours := 1 // 默认1小时
	if hoursStr != "" {
		if h, err := parseInt(hoursStr); err == nil && h > 0 && h <= 24 {
			hours = h
		}
	}

	// 查询数据
	tenantID := GetTenantID(r)
	if IsSuperAdminOrLegacy(r) {
		tenantID = ""
	}
	requests, stats, err := h.fetchSwimLaneDataForTenant(ctx, hours, tenantID)
	if err != nil {
		writeInternalTextErr(w, "Failed to fetch swim lane data", err)
		return
	}

	// 返回响应
	resp := SwimLaneInitResponse{
		Requests: requests,
		Stats:    stats,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// fetchSwimLaneData 从数据库查询泳道初始化数据
func (h *Handler) fetchSwimLaneData(ctx context.Context, hours int) ([]SwimLaneRequest, SwimLaneStats, error) {
	return h.fetchSwimLaneDataForTenant(ctx, hours, "")
}

func (h *Handler) fetchSwimLaneDataForTenant(ctx context.Context, hours int, tenantID string) ([]SwimLaneRequest, SwimLaneStats, error) {
	// 查询最近N小时的请求数据
	since := time.Now().Add(-time.Duration(hours) * time.Hour)

	// 2026-07-27: This SQL previously selected non-existent columns
	// (request_at, model, original_model_family, credential_name,
	// credential_code, status) on _request_logs_hot, whose actual schema is
	// LIKE _request_logs (ts, client_model, canonical_id, credential_id,
	// provider_id, request_status, ...). Any call returned a 500. Rewritten
	// against the real columns + the canonical→family→vendor and credential
	// joins used elsewhere by the live-stream aggregation path.
	// 2026-10-13 S3 波 2（停写切换）：原读 _request_logs_hot，停写后热窗排空
	// 泳道恒空；改读 canonical 视图（12 列全在 118 契约内，会话臂服务新
	// 流量）。已登记退化：会话臂 client_model 依赖 734 details 层，缺
	// details 行的轮次 vendor 回退到 mf.vendor 或 'unknown'。
	query := `
		SELECT
			rl.request_id,
			rl.ts,
			COALESCE(
				NULLIF(NULLIF(TRIM(mc.canonical_name), ''), '<unknown>'),
				NULLIF(NULLIF(TRIM(rl.outbound_model), ''), '<unknown>'),
				NULLIF(NULLIF(TRIM(rl.client_model), ''), '<unknown>'),
				'unknown') AS model,
			COALESCE(NULLIF(mf.vendor, ''), COALESCE(NULLIF(NULLIF(TRIM(rl.client_model), ''), '<unknown>'), ''), 'unknown') AS vendor,
			COALESCE(NULLIF(p.display_name, ''), NULLIF(p.catalog_code, ''), p.code, 'unknown') AS provider,
			COALESCE(rl.request_status, '') AS status,
			COALESCE(rl.error_kind, '') AS error_kind,
			COALESCE(rl.latency_ms, 0) AS latency_ms,
			COALESCE(rl.cost_usd, 0) AS cost_usd,
			COALESCE(rl.prompt_tokens, 0) AS prompt_tokens,
			COALESCE(rl.completion_tokens, 0) AS completion_tokens
		FROM request_logs_with_current_month rl
		LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id
		LEFT JOIN model_families   mf ON mf.id = mc.family
		LEFT JOIN credentials      c  ON c.id  = rl.credential_id
		LEFT JOIN providers        p  ON p.id  = c.provider_id
		WHERE rl.ts >= $1
	`
	args := []any{since}
	if tenantID != "" {
		query += " AND rl.tenant_id = $2"
		args = append(args, tenantID)
	}
	query += " ORDER BY rl.ts DESC LIMIT 500"

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		return nil, SwimLaneStats{}, err
	}
	defer rows.Close()

	// R36：make(…,0)——空窗时序列化 [] 而非 null（R35 nil-slice 批同族）。
	requests := make([]SwimLaneRequest, 0)
	stats := SwimLaneStats{
		VendorStats:   make(map[string]int),
		ProviderStats: make(map[string]int),
		ModelStats:    make(map[string]int),
	}

	for rows.Next() {
		var req SwimLaneRequest
		var requestAt time.Time

		err := rows.Scan(
			&req.RequestID,
			&requestAt,
			&req.Model,
			&req.Vendor,
			&req.Provider,
			&req.Status,
			&req.ErrorKind,
			&req.LatencyMS,
			&req.CostUSD,
			&req.PromptTokens,
			&req.CompletionTokens,
		)
		if err != nil {
			return nil, SwimLaneStats{}, err
		}

		req.Timestamp = requestAt.Format(time.RFC3339)
		requests = append(requests, req)

		// 统计
		stats.TotalCount++
		if req.Status == "success" {
			stats.SuccessCount++
		} else if req.Status == "failure" {
			stats.FailureCount++
		}

		stats.VendorStats[req.Vendor]++
		stats.ProviderStats[req.Provider]++
		stats.ModelStats[req.Model]++
	}

	return requests, stats, rows.Err()
}

func parseInt(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
