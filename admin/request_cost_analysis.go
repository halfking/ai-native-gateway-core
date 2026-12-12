package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// CostStats 成本统计数据
type CostStats struct {
	Mean float64 `json:"mean"`
	P95  float64 `json:"p95"`
	P5   float64 `json:"p5"`
}

// TopRequest 高成本请求
type TopRequest struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Model     string    `json:"model"`
	Tokens    int       `json:"tokens"`
	CostUSD   float64   `json:"cost_usd"`
	Caller    string    `json:"caller"`
}

// CostAnalysisResponse API 响应
type CostAnalysisResponse struct {
	Stats       CostStats    `json:"stats"`
	TopRequests []TopRequest `json:"top_requests"`
}

// HandleRequestCostAnalysis 处理请求成本分析 API
func (h *Handler) HandleRequestCostAnalysis(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// 解析查询参数
	view := r.URL.Query().Get("view")
	providerID := r.URL.Query().Get("provider_id")
	tenantID := r.URL.Query().Get("tenant_id")
	applicationID := r.URL.Query().Get("application_id")
	startStr := r.URL.Query().Get("start")
	endStr := r.URL.Query().Get("end")

	// 验证必需参数
	if view == "" || startStr == "" || endStr == "" {
		writeError(w, http.StatusBadRequest, "missing required parameters: view, start, end")
		return
	}

	// 解析时间
	start, err := time.Parse("2006-01-02", startStr)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid start date format, use YYYY-MM-DD")
		return
	}
	end, err := time.Parse("2006-01-02", endStr)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid end date format, use YYYY-MM-DD")
		return
	}

	// 查询数据
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	stats, err := h.getCostStats(ctx, view, providerID, tenantID, applicationID, start, end)
	if err != nil {
		writeInternalErr(w, "failed to get cost stats", err)
		return
	}

	topRequests, err := h.getTopRequests(ctx, view, providerID, tenantID, applicationID, start, end, 50)
	if err != nil {
		writeInternalErr(w, "failed to get top requests", err)
		return
	}

	response := CostAnalysisResponse{
		Stats:       stats,
		TopRequests: topRequests,
	}

	writeJSON(w, http.StatusOK, response)
}

// getCostStats 计算成本统计（mean, P95, P5）
func (h *Handler) getCostStats(ctx context.Context, view, providerID, tenantID, applicationID string, start, end time.Time) (CostStats, error) {
	if h.db == nil {
		return CostStats{}, fmt.Errorf("database not available")
	}

	// 构建 WHERE 子句
	where := "ts >= $1 AND ts < $2"
	args := []interface{}{start, end}
	argIndex := 3

	if view == "provider" && providerID != "" {
		where += fmt.Sprintf(" AND provider_id = $%d", argIndex)
		pid, _ := strconv.ParseInt(providerID, 10, 64)
		args = append(args, pid)
		argIndex++
	} else if view == "tenant" && tenantID != "" {
		where += fmt.Sprintf(" AND tenant_id = $%d", argIndex)
		args = append(args, tenantID)
		argIndex++
	} else if view == "application" && applicationID != "" {
		where += fmt.Sprintf(" AND application_id = $%d", argIndex)
		aid, _ := strconv.ParseInt(applicationID, 10, 64)
		args = append(args, aid)
	}

	query := fmt.Sprintf(`
		SELECT
			AVG(cost_usd) as mean,
			PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY cost_usd) as p95,
			PERCENTILE_CONT(0.05) WITHIN GROUP (ORDER BY cost_usd) as p5
		FROM request_logs
		WHERE %s AND cost_usd IS NOT NULL
	`, where)

	var stats CostStats
	err := h.db.QueryRowContext(ctx, query, args...).Scan(&stats.Mean, &stats.P95, &stats.P5)
	if err == sql.ErrNoRows {
		return CostStats{}, nil
	}
	if err != nil {
		return CostStats{}, fmt.Errorf("query cost stats: %w", err)
	}

	return stats, nil
}

// getTopRequests 获取高成本请求列表
func (h *Handler) getTopRequests(ctx context.Context, view, providerID, tenantID, applicationID string, start, end time.Time, limit int) ([]TopRequest, error) {
	if h.db == nil {
		return nil, fmt.Errorf("database not available")
	}

	// 构建 WHERE 子句
	where := "ts >= $1 AND ts < $2"
	args := []interface{}{start, end}
	argIndex := 3

	if view == "provider" && providerID != "" {
		where += fmt.Sprintf(" AND provider_id = $%d", argIndex)
		pid, _ := strconv.ParseInt(providerID, 10, 64)
		args = append(args, pid)
		argIndex++
	} else if view == "tenant" && tenantID != "" {
		where += fmt.Sprintf(" AND tenant_id = $%d", argIndex)
		args = append(args, tenantID)
		argIndex++
	} else if view == "application" && applicationID != "" {
		where += fmt.Sprintf(" AND application_id = $%d", argIndex)
		aid, _ := strconv.ParseInt(applicationID, 10, 64)
		args = append(args, aid)
		argIndex++
	}

	args = append(args, limit)

	query := fmt.Sprintf(`
		SELECT
			request_id,
			ts,
			COALESCE(outbound_model, client_model, '') as model,
			COALESCE(total_tokens, 0) as tokens,
			cost_usd,
			COALESCE(owner_user, tenant_id, '') as caller
		FROM request_logs
		WHERE %s AND cost_usd IS NOT NULL
		ORDER BY cost_usd DESC
		LIMIT $%d
	`, where, argIndex)

	rows, err := h.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query top requests: %w", err)
	}
	defer rows.Close()

	var requests []TopRequest
	for rows.Next() {
		var req TopRequest
		if err := rows.Scan(&req.ID, &req.Timestamp, &req.Model, &req.Tokens, &req.CostUSD, &req.Caller); err != nil {
			return nil, fmt.Errorf("scan row: %w", err)
		}
		requests = append(requests, req)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}

	return requests, nil
}
