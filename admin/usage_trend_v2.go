package admin

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/domains/metrics"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

func (h *Handler) handleUsageTrendV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	tenant, owner, ok := requestStatsV2Scope(r)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusForbidden, "request statistics require administrator access", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are unavailable", nil)
		return
	}
	tr, err := boardTimeRangeFromRequest(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	f := usageTrendFiltersFromRequest(r)
	modelsOnly := strings.HasSuffix(r.URL.Path, "/trend-models")
	query := metrics.RequestStatsQuery{
		MetricsFilter: metrics.MetricsFilter{TenantID: tenant, StartTime: tr.Start, EndTime: tr.End},
		Group:         "trend-bucket", BucketMinutes: tr.trendBucketMinutes(), Timezone: "UTC", Models: f.models,
		ClientModel: f.dims.clientModel, EndUser: f.dims.endUserID, KeyPrefix: f.dims.apiKeyPrefix,
		// ★ 客户端身份过滤（2026-12-02 轮）：与「Top 5 客户端」卡片的分组键
		//   **同一个表达式**（metrics 侧 requestClientKey = clientidentity.ExprSlim）
		//   ⇒ 卡片数字与筛选后的数字逐条对得上。
		ClientName: f.dims.clientName,
		AppCode:    f.dims.applicationCode, TaskType: f.dims.taskType, Owner: owner,
	}
	// 三级配额制维度（2026-11-27）：org/user 深链过滤直达 request_metrics 投影列。
	if f.orgID != "" {
		query.OrgID = &f.orgID
	}
	if f.userID != "" {
		query.UserID = &f.userID
	}
	if f.providerID > 0 {
		query.ProviderID = &f.providerID
	}
	if f.apiKeyID > 0 {
		query.APIKey = &f.apiKeyID
	}
	if modelsOnly {
		query.Group, query.Limit = "trend-model", 100
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if strings.HasSuffix(r.URL.Path, "/top-rankings") {
		h.writeUsageRankingsV2(ctx, w, query, queryInt(r, "users_limit", 10))
		return
	}
	result, err := metrics.ReadRequestStats(ctx, h.db, query)
	if err != nil {
		if IsMissingRelationError(err) {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are not initialized", nil)
			return
		}
		writeInternalErr(w, "request metrics trend failed", err)
		return
	}
	models := make([]usageTrendModelEntry, 0, len(result.Items))
	rows := make([]usageTrendRow, 0, len(result.Items))
	for _, item := range result.Items {
		var value struct {
			Key      string  `json:"key"`
			Model    string  `json:"model"`
			Requests int64   `json:"total_requests"`
			Tokens   int64   `json:"total_tokens"`
			Credits  int64   `json:"total_credits_charged"`
			CostUSD  float64 `json:"total_cost_usd"`
		}
		if err := json.Unmarshal(item, &value); err != nil {
			writeInternalErr(w, "request metrics trend decoding failed", err)
			return
		}
		if modelsOnly {
			models = append(models, usageTrendModelEntry{value.Model, value.Requests, value.Tokens, value.Credits, value.CostUSD})
			continue
		}
		bucket, err := time.Parse(time.RFC3339, value.Key)
		if err != nil {
			writeInternalErr(w, "request metrics trend bucket failed", err)
			return
		}
		rows = append(rows, usageTrendRow{value.Model, bucket, value.Requests, value.Tokens, value.Credits, value.CostUSD})
	}
	reason := ""
	if !result.Ready {
		reason = "request_metrics_backfill"
	}
	start, end := tr.Start.UTC().Format(time.RFC3339), tr.End.UTC().Format(time.RFC3339)
	if modelsOnly {
		respPkg.WriteJSON(w, http.StatusOK, usageTrendModelsResponse{
			Start: start, End: end, Source: result.Source, Models: models, Degraded: !result.Ready, DegradedReason: reason,
		})
		return
	}
	series := pivotUsageTrendRows(foldUsageTrendRows(rows, f.top, len(f.models) != 0))
	sort.SliceStable(series, func(i, j int) bool {
		if series[i].Model == usageTrendOthersKey {
			return false
		}
		return series[j].Model == usageTrendOthersKey || series[i].TotalRequests > series[j].TotalRequests
	})
	resp := usageTrendSeriesResponse{
		Start: start, End: end, Source: result.Source, BucketMinutes: query.BucketMinutes, Top: f.top,
		Series: series, Degraded: !result.Ready, DegradedReason: reason,
	}
	if r.URL.Query().Get("with_summary") == "1" && result.Ready {
		// ★ 2026-11-30 12h 审计轮 B-9：汇总**独立预算**。
		//   旧实现复用 series 的 45s ctx ⇒ series 吃掉大部分预算时，汇总拿
		//   剩余时间 ⇒ 超时 ⇒ resp.Summary=nil ⇒ 前端 9 张卡置空，且**没有
		//   错误横幅**（只有 series 失败才设 error）⇒ 负载下卡片静默消失。
		//   修法：汇总用自己的 ctx —— 从 r.Context() 派生（★ 不用 series 的
		//   ctx：那正是被吃光的那个；客户端断开仍能取消），预算 10s。
		//   ★ 代价（诚实边界）：最坏情况下总包络 = 45s(series) + 10s(summary)
		//   = 55s。取舍理由：汇总是**单行聚合**（通常远快于 1s），真拖到 10s
		//   说明 DB 已在挣扎 —— 此时多给 10s 远优于「卡片静默消失」。
		sumCtx, sumCancel := context.WithTimeout(r.Context(), usageTrendSummaryTimeout)
		resp.Summary = readUsageTrendSummary(sumCtx, h.db, query)
		sumCancel()
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// usageTrendSummaryTimeout 统计卡汇总的独立预算（12h 审计轮 B-9）。
const usageTrendSummaryTimeout = 10 * time.Second

// usageTrendSummaryDB 与 metrics.requestStatsDB 同形（该接口未导出）。
type usageTrendSummaryDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// readUsageTrendSummary 用与趋势序列**同一份** RequestStatsQuery（只换分组）读统计卡汇总。
//
// ★ 为什么不让页面去调 /api/usage/v2/summary：那个端点只认 provider_id/api_key_id 等
//   少数参数，不认多模型、五维、org/user 深链条件 ⇒ 页面选了供应商，表格与图表已经
//   按它过滤，统计卡却仍是全站（用户实测：「选择不同供应商，数据没有过滤」）。
//   同一个查询结构换分组，才能保证卡片与表格的过滤条件逐项一致。
// ★ 失败只降级为「不带卡片」：主图表不该因为汇总读失败而整页报错。
func readUsageTrendSummary(ctx context.Context, db usageTrendSummaryDB, query metrics.RequestStatsQuery) *usageTrendSummary {
	query.Group, query.BucketMinutes, query.Limit = "summary", 0, 0
	result, err := metrics.ReadRequestStats(ctx, db, query)
	if err != nil || !result.Ready || len(result.Items) != 1 {
		if err != nil {
			slog.Warn("usage trend summary failed", "error", err)
		}
		return nil
	}
	var value struct {
		Requests    int64   `json:"total_requests"`
		Prompt      int64   `json:"total_prompt_tokens"`
		Completion  int64   `json:"total_completion_tokens"`
		CacheRead   int64   `json:"cache_read_tokens"`
		Models      int64   `json:"unique_models"`
		SuccessRate float64 `json:"success_rate"`
		Credits     int64   `json:"total_credits_charged"`
		CostUSD     float64 `json:"total_cost_usd"`
		AvgLatency  float64 `json:"avg_latency_ms"`
	}
	if err := json.Unmarshal(result.Items[0], &value); err != nil {
		slog.Warn("usage trend summary decoding failed", "error", err)
		return nil
	}
	return &usageTrendSummary{
		TotalRequests: value.Requests, TotalPromptTokens: value.Prompt, TotalCompletionTokens: value.Completion,
		TotalCachedTokens: value.CacheRead, UniqueModels: value.Models, SuccessRate: value.SuccessRate,
		TotalCreditsCharged: value.Credits, TotalCostUSD: value.CostUSD,
		AvgLatencyMs: value.AvgLatency,
	}
}

// Read all rankings from the same committed projection snapshot.
func (h *Handler) writeUsageRankingsV2(ctx context.Context, w http.ResponseWriter, query metrics.RequestStatsQuery, usersLimit int) {
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeInternalErr(w, "request metrics rankings failed", err)
		return
	}
	defer tx.Rollback(ctx)

	type entry struct {
		Name         string  `json:"name"`
		RequestCount int64   `json:"request_count"`
		TotalTokens  int64   `json:"total_tokens"`
		TotalCostUSD float64 `json:"total_cost_usd"`
	}
	response := map[string]any{"source": "request_metrics", "degraded": false}
	if usersLimit < 1 {
		usersLimit = 10
	}
	usersLimit = min(usersLimit, 50)
	for _, group := range []string{"models", "clients", "users", "keys", "projects", "tasks"} {
		query.Group, query.Limit = "top-"+group, 5
		if group == "users" {
			query.Limit = usersLimit
		}
		result, err := metrics.ReadRequestStats(ctx, tx, query)
		if err != nil {
			if IsMissingRelationError(err) {
				respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are not initialized", nil)
				return
			}
			writeInternalErr(w, "request metrics rankings failed", err)
			return
		}
		if !result.Ready {
			response["degraded"], response["degraded_reason"] = true, "request_metrics_backfill"
		}
		entries := make([]entry, 0, len(result.Items))
		for _, row := range result.Items {
			var item struct {
				Key      string  `json:"key"`
				Requests int64   `json:"total_requests"`
				Tokens   int64   `json:"total_tokens"`
				Cost     float64 `json:"total_cost_usd"`
			}
			if err := json.Unmarshal(row, &item); err != nil {
				writeInternalErr(w, "request metrics ranking decoding failed", err)
				return
			}
			entries = append(entries, entry{item.Key, item.Requests, item.Tokens, item.Cost})
		}
		if group == "keys" {
			group = "api_keys"
		}
		response["top_"+group] = entries
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "request metrics rankings commit failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, response)
}
