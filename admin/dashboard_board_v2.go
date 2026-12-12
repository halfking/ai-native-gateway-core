package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kaixuan/llm-gateway-go/domains/metrics"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// boardAggregateErrorKind 是 board 聚合失败的分类（可单测的纯判定）。
//
// ★ 2026-11-30 真机审计轮（手机 4c308e2e）修的缺陷：
//   客户端在切页/换路由时用 AbortController 取消了**在途**的 board 聚合请求，
//   服务端把「context canceled」当成内部错误回 500 —— nginx access log 记500
//   ＋ admin error 日志记一条 "request metrics board failed"，于是
//   「用户自己取消了慢查询」被记成服务端故障，污染故障面（真机实测两次：
//   duration4.8s 的 context canceled 与 duration 30.0s 的 deadline exceeded）。
//
//   分类口径（沿 admin/logs.go:1967 的 499 先例）：
//     - canceled        ⇒ 客户端关闭 ⇒ 499（客户端已断开，写回无处可去）
//     - deadline        ⇒ 30s 聚合超时 ⇒ 503（可重试的过载语义，不是内部错误）
//     - internal        ⇒ 其它 ⇒ 500（真内部错误，保持原语义）
//
// ⚠️ 判「取消」要**两个来源都查**：err 自身链上可能没有 %w 包裹的 sentinel
//   （loader/DB 层常见），此时只有 r.Context().Err() 能看出客户端已走。
type boardAggregateErrorKind int

const (
	boardErrInternal boardAggregateErrorKind = iota
	boardErrCanceled
	boardErrDeadline
)

func classifyBoardAggregateError(reqCtx context.Context, err error) boardAggregateErrorKind {
	if err == nil {
		return boardErrInternal
	}
	if errors.Is(err, context.Canceled) || (reqCtx != nil && reqCtx.Err() == context.Canceled) {
		return boardErrCanceled
	}
	// ★★★ 2026-11-30 双周审计轮 A8：★ 与聚合读面统一守卫
	// ★（admin/aggregate_read_guard.go 的 isClientGoneOrTimeout）**同步**补
	// ★ socket 级超时判据（★ `pgconn.Timeout(err)` + `net.Error.Timeout()` ★）★。
	//
	// ★ 【为什么必须同步】★ ★ 本仓多处注释明写两个分类器「**逐字对齐**」
	// ★ ★（★ aggregate_read_guard.go 的 isAggCanceled 注释 ★、★
	// ★ ★ dashboard_board_aggregate_error_test.go 的钉测 ★）⇒ ⇒ ★ 若只改
	// ★ ★ 一边 ⇒ ⇒ ★ **那条注释就变成假话** ⇒ ⇒ ★ ⇒ ★ 下一个读者会按
	// ★ ★ 「两边一样」的前提去推理 ⇒ ⇒ ★ ⇒ 必须同步。
	//
	// ★ 【缺陷（与统一守卫同族）】★ ★ pgx 把裸 socket 超时包成
	// ★ ★ `errTimeout{netErr}` ⇒ ⇒ ★ `errors.Is(err, context.DeadlineExceeded)`
	// ★ ★ 为 false ⇒ ⇒ ★ ⇒ ★ 这类超时落到 boardErrInternal ⇒ ⇒ ★
	// ★ ★ **被记成 500**（★ 而它其实是可重试的过载 ⇒ ⇒ ★ 应该是 503 ★）。
	// ★ ★ ⇒ ★ 判据与统一守卫**同款两条**（★ pgconn.Timeout 管 pgconn 造的
	// ★ ★ 形态、net.Error.Timeout() 管裸 socket 形态 ★ ★ ⇒ ★ 两者互补 ★）。
	if errors.Is(err, context.DeadlineExceeded) || pgconn.Timeout(err) {
		return boardErrDeadline
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return boardErrDeadline
	}
	return boardErrInternal
}

// writeBoardAggregateError 按分类落响应（board 面与 drill 面共用）。
func writeBoardAggregateError(w http.ResponseWriter, r *http.Request, op string, err error) {
	var reqCtx context.Context
	if r != nil {
		reqCtx = r.Context()
	}
	switch classifyBoardAggregateError(reqCtx, err) {
	case boardErrCanceled:
		w.WriteHeader(499) // Client closed the request.
	case boardErrDeadline:
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics aggregation timed out", nil)
	default:
		writeInternalErr(w, op, err)
	}
}

func projectedBoardTimeRange(r *http.Request) (boardTimeRange, error) {
	from, to := r.URL.Query().Get("start"), r.URL.Query().Get("end")
	if strings.Contains(from, "T") || strings.Contains(to, "T") {
		start, end, err := parseExactUsageWindow(from, to)
		if err != nil {
			return boardTimeRange{}, err
		}
		return boardTimeRange{Start: start, End: end, Days: max(1, int(end.Sub(start)/(24*time.Hour))), Custom: true}, nil
	}
	return boardTimeRangeFromRequest(r)
}

func projectedBoardQuery(r *http.Request, tenant, owner string) (metrics.BoardQuery, boardTimeRange, error) {
	tr, err := projectedBoardTimeRange(r)
	if err != nil {
		return metrics.BoardQuery{}, tr, err
	}
	q := metrics.BoardQuery{
		MetricsFilter: metrics.MetricsFilter{
			TenantID: tenant, StartTime: tr.Start, EndTime: tr.End,
			IncludeProbes: queryBool(r, "include_probes"),
		},
		Owner: owner, BucketMinutes: tr.trendBucketMinutes(),
	}
	if raw := r.URL.Query().Get("provider_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			return q, tr, fmt.Errorf("provider_id must be a nonnegative integer")
		}
		if id > 0 {
			q.ProviderID = &id
		}
	}
	return q, tr, nil
}

func (h *Handler) handleDashboardBoardV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	tenant, owner, allowed := requestStatsV2Scope(r)
	if !allowed {
		respPkg.WriteJSONError(w, http.StatusForbidden, "request statistics require a resolved identity", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are unavailable", nil)
		return
	}
	query, tr, err := projectedBoardQuery(r, tenant, owner)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()

	board, err := metrics.ReadRequestBoard(ctx, h.db, query)
	if err != nil {
		if IsMissingRelationError(err) {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are not initialized", nil)
			return
		}
		writeBoardAggregateError(w, r, "request metrics board failed", err)
		return
	}
	payload, err := projectedBoardPayload(board, query, tr)
	if err != nil {
		writeInternalErr(w, "request metrics board response failed", err)
		return
	}
	if tenant == "" && owner == "" {
		if h.bodySizeTracker != nil {
			if stats, err := h.bodySizeTracker.GetStats(ctx); err == nil {
				payload["body_stats"] = stats
			}
		}
		if includeBoardOperational(r) {
			payload["operational"] = h.boardOperationalPayload(ctx)
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, payload)
}

func projectedBoardPayload(board metrics.RequestBoard, query metrics.BoardQuery, tr boardTimeRange) (map[string]any, error) {
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(board.Summary, &summary); err != nil {
		return nil, err
	}
	if summary == nil {
		return nil, fmt.Errorf("missing projected board summary")
	}
	summary["summary_source"] = json.RawMessage(`"request_metrics"`)
	if !board.Ready {
		summary["degraded_summary"] = json.RawMessage("true")
		summary["summary_missing_view"] = json.RawMessage(`"request_metrics"`)
	}
	pies := emptyBoardPies()
	for dimension, rows := range board.Pies {
		items := make([]boardPieItem, 0, len(rows))
		for _, row := range rows {
			items = append(items, boardPieItem(row))
		}
		if dimension == "client_ips" {
			items = classifyClientIPPie(items)
		}
		pies[dimension] = items
	}
	rows := make([]usageTrendRow, 0, len(board.ModelPoints))
	for _, p := range board.ModelPoints {
		rows = append(rows, usageTrendRow{Model: p.Model, Bucket: p.Bucket, Requests: p.Requests, Tokens: p.Tokens, Credits: p.Credits, CostUSD: p.CostUSD})
	}
	modelSeries := pivotUsageTrendRows(rows)
	sort.SliceStable(modelSeries, func(i, j int) bool {
		if modelSeries[i].Model == usageTrendOthersKey {
			return false
		}
		return modelSeries[j].Model == usageTrendOthersKey || modelSeries[i].TotalRequests > modelSeries[j].TotalRequests
	})
	probeScope := "excluded"
	if query.IncludeProbes {
		probeScope = "included"
	}
	payload := map[string]any{
		"summary": summary, "pies": pies, "trends": board.Trends,
		"model_series": modelSeries, "bucket_minutes": query.BucketMinutes, "provider_rows": board.ProviderRows,
		"source": "request_metrics", "days": tr.Days, "probe_scope": probeScope,
		"window_start": query.StartTime.UTC(), "window_end": query.EndTime.UTC(),
		"tenant_id": query.TenantID, "provider_id": query.ProviderID,
		"updated_at": board.UpdatedAt, "pending_since": board.PendingSince,
		"degraded": !board.Ready,
	}
	if tr.Custom {
		location := settings.SystemTimezoneLocation()
		payload["range_start"] = tr.Start.In(location).Format(time.DateOnly)
		payload["range_end"] = tr.End.Add(-time.Nanosecond).In(location).Format(time.DateOnly)
		payload["includes_today"] = tr.includesTodaySystemTz()
	}
	if !board.Ready {
		payload["degraded_reason"] = "request_metrics_backfill"
		payload["degraded_pies"] = map[string]any{
			"dimensions": []string{"clients", "client_ips", "identity_hashes", "models", "errors", "tenants", "providers"},
			"reason":     "request_metrics_backfill",
		}
		payload["degraded_trends"] = true
		payload["trends_missing_view"] = "request_metrics"
	}
	return payload, nil
}

func (h *Handler) handleDashboardBoardErrorDrillV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	tenant, owner, allowed := requestStatsV2Scope(r)
	if !allowed {
		respPkg.WriteJSONError(w, http.StatusForbidden, "request statistics require a resolved identity", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are unavailable", nil)
		return
	}
	params := r.URL.Query()
	kind, dimension := strings.TrimSpace(params.Get("error_kind")), params.Get("dimension")
	if kind == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "error_kind required", nil)
		return
	}
	if dimension == "" {
		dimension = "model"
	}
	switch dimension {
	case "model", "provider", "client":
	default:
		respPkg.WriteJSONError(w, http.StatusBadRequest, "unsupported board drill dimension", nil)
		return
	}
	query, _, err := projectedBoardQuery(r, tenant, owner)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if from, to := params.Get("window_start"), params.Get("window_end"); from != "" || to != "" {
		start, end, err := parseExactUsageWindow(from, to)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid board drill window", nil)
			return
		}
		query.StartTime, query.EndTime = start, end
	}
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	items, ready, err := metrics.ReadBoardErrorDrill(ctx, h.db, query, kind, dimension)
	if err != nil {
		if IsMissingRelationError(err) {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are not initialized", nil)
			return
		}
		writeBoardAggregateError(w, r, "request metrics drill failed", err)
		return
	}
	if !ready {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics backfill is running", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"source": "request_metrics", "error_kind": kind, "dimension": dimension, "items": items,
	})
}
