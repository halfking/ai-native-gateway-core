package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/domains/metrics"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

var errTenantStatsBackfillRunning = errors.New("request metrics backfill is running")
var errTenantStatsPayload = errors.New("tenant request metrics response failed")

// tenantStatsQuerier 是租户统计 V2 读路径的窄注入面（h.db 是具体
// *pgxpool.Pool，单测注不进 pgxmock）。
type tenantStatsQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (h *Handler) tenantStatsQueryDB() tenantStatsQuerier {
	if h.tenantStatsDB != nil {
		return h.tenantStatsDB
	}
	if h.db == nil {
		return nil
	}
	return h.db
}

type tenantStatsV2 struct {
	accountProjectionMeta
	Days          int                    `json:"days"`
	TotalRequests int64                  `json:"total_requests"`
	TotalTokens   int64                  `json:"total_tokens"`
	TotalCredits  int64                  `json:"total_credits"`
	TotalCost     float64                `json:"total_cost_usd"`
	NonUSDRows    int64                  `json:"cost_rows_outside_usd"`
	UniqueKeys    int                    `json:"unique_keys"`
	UniqueModels  int                    `json:"unique_models"`
	UniqueApps    int                    `json:"unique_apps"`
	InputTokens   int64                  `json:"input_tokens"`
	OutputTokens  int64                  `json:"output_tokens"`
	CacheRead     int64                  `json:"cache_read_tokens"`
	CacheWrite    int64                  `json:"cache_write_tokens"`
	AvgLatencyMS  float64                `json:"avg_latency_ms"`
	ByModel       []tenantModelBreakdown `json:"by_model"`
	ByApplication []tenantAppBreakdown   `json:"by_application"`
	Daily         []tenantDailyStat      `json:"daily"`
}

func (h *Handler) handleTenantStatsV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	code := r.PathValue("code")
	if code == "" || (r.URL.Query().Get("tenant_id") != "" && r.URL.Query().Get("tenant_id") != code) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant does not match the requested statistics scope", nil)
		return
	}
	query, err := parseRequestStatsV2WithDefaultDays(r, code, 7)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	db := h.tenantStatsQueryDB()
	if db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are unavailable", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.tenants WHERE code=$1)`, code).Scan(&exists); err != nil {
		writeTenantStatsError(w, ctx, code, "tenant existence check", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
		return
	}
	// 30s 结果缓存 + singleflight：同 (租户, 查询参数, 身份) 只读一次投影。
	// 缺省时间窗与显式 days=7 等价，统一归一成 days=7 以共用缓存键。
	norm := url.Values{}
	for k, vs := range r.URL.Query() {
		norm[k] = append([]string(nil), vs...)
	}
	norm.Del("tenant_id")
	if !norm.Has("days") && !norm.Has("start") && !norm.Has("end") && !norm.Has("day") {
		norm.Set("days", "7")
	}
	cacheKey := "tenant-stats-v2|" + code + "|" + norm.Encode() + "|" + query.Timezone + "|" + requestAuthScopeKey(r)
	payload, err := computeCached(r.Context(), h.responseReadCache(), cacheKey, 30*time.Second, func(base context.Context) (tenantStatsV2, error) {
		cctx, ccancel := context.WithTimeout(base, usageAggregateTimeout)
		defer ccancel()
		result, err := metrics.ReadProjectedTenantActivity(cctx, db, query.MetricsFilter, query.Timezone)
		if err != nil {
			return tenantStatsV2{}, err
		}
		if !result.Ready {
			return tenantStatsV2{}, errTenantStatsBackfillRunning
		}
		payload, perr := projectedTenantStatsPayload(result, query)
		if perr != nil {
			return tenantStatsV2{}, fmt.Errorf("%w: %v", errTenantStatsPayload, perr)
		}
		return payload, nil
	})
	if err != nil {
		if errors.Is(err, errTenantStatsBackfillRunning) {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics backfill is running", nil)
			return
		}
		if errors.Is(err, errTenantStatsPayload) {
			writeInternalErr(w, "tenant request metrics response failed", err)
			return
		}
		writeAccountUsageErrorV2(w, err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, payload)
}

func projectedTenantStatsPayload(result metrics.ProjectedAccountActivity, query metrics.RequestStatsQuery) (tenantStatsV2, error) {
	var computed struct {
		Kpi struct {
			userStatsKpi
			NonUSDRows   int64   `json:"cost_rows_outside_usd"`
			UniqueKeys   int     `json:"unique_keys"`
			UniqueModels int     `json:"unique_models"`
			UniqueApps   int     `json:"unique_apps"`
			InputTokens  int64   `json:"input_tokens"`
			OutputTokens int64   `json:"output_tokens"`
			CacheRead    int64   `json:"cache_read_tokens"`
			CacheWrite   int64   `json:"cache_write_tokens"`
			AvgLatencyMS float64 `json:"avg_latency_ms"`
		} `json:"kpi"`
		Daily  []tenantDailyStat `json:"daily"`
		Models []userStatsBucket `json:"top_models"`
		Apps   []userStatsBucket `json:"top_apps"`
	}
	if err := json.Unmarshal(result.Payload, &computed); err != nil {
		return tenantStatsV2{}, err
	}
	kpi := computed.Kpi
	out := tenantStatsV2{
		accountProjectionMeta: accountUsageSourceV2(result, query),
		Days:                  len(computed.Daily), TotalRequests: kpi.Requests, TotalTokens: kpi.Tokens, TotalCredits: kpi.Credits, TotalCost: kpi.CostUSD,
		NonUSDRows: kpi.NonUSDRows, UniqueKeys: kpi.UniqueKeys, UniqueModels: kpi.UniqueModels, UniqueApps: kpi.UniqueApps,
		InputTokens: kpi.InputTokens, OutputTokens: kpi.OutputTokens, CacheRead: kpi.CacheRead, CacheWrite: kpi.CacheWrite, AvgLatencyMS: kpi.AvgLatencyMS,
		ByModel: make([]tenantModelBreakdown, 0, len(computed.Models)), ByApplication: make([]tenantAppBreakdown, 0, len(computed.Apps)), Daily: computed.Daily,
	}
	for _, row := range computed.Models {
		out.ByModel = append(out.ByModel, tenantModelBreakdown{Model: row.Name, Requests: row.Requests, Tokens: row.Tokens, Credits: row.Credits, Cost: row.CostUSD})
	}
	for _, row := range computed.Apps {
		out.ByApplication = append(out.ByApplication, tenantAppBreakdown{AppCode: row.Name, Requests: row.Requests, Tokens: row.Tokens, Credits: row.Credits, Cost: row.CostUSD})
	}
	return out, nil
}
