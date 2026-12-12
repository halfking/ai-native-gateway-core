package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// user_usage_stats.go — /users 页面用户级统计端点（2026-09-30 统计 UI 优化轮）。
//
// 数据面选型（本地 8782 库实证，2026-09-30）：
//   - 读面 = usage_facts（report_rollup 快照同源的事实表，occurred_at 有索引、
//     实时流入、自带 credits_charged/latency_ms/ttft_ms/status/raw_model_name），
//     owner 维度经 api_keys.owner_user（= 平台账号 username）关联；
//     口径与对账快照一致（窗口内全部事实行）。
//   - 放弃 request_logs_with_current_month：全 owner GROUP BY 本地实测
//     22–35s（视图外层 LATERAL request_class 富化 + 中间层 NOT EXISTS
//     相关子查询 542K 次/行索引扫描），页面端点不可用。
//   - _request_logs.owner_user 本地全空；api_key_owner_user 虽有值但读面过重。
//   - 不依赖 session_owners 视图（仓内 schema 与本地库均无定义，独立遗留项）。
//
// 权限与 /api/users 同口径：super_admin/admin_key 全量；tenant_admin 限本租户
// （usage_facts.tenant_id 过滤 + 目标用户须属本租户）。
//
// usage_facts 多行可共享 request_id（修订/种子复用），rollup 的口径即
// 「窗口内全部事实行」，本组端点保持一致，不做 per-request 去重。

// userUsageRow — usage-summary 单行。
type userUsageRow struct {
	OwnerUser  string     `json:"username"`
	Requests   int64      `json:"requests"`
	Tokens     int64      `json:"tokens"`
	Credits    int64      `json:"credits"`
	LastActive *time.Time `json:"last_active_at"`
}

// userUsageSummaryResponse — GET /api/admin/users/usage-summary 响应。
type userUsageSummaryResponse struct {
	Days  int            `json:"days"`
	Items []userUsageRow `json:"items"`
}

// usageSummaryObservation contains only operational metadata, never business data.
// rowsElapsed includes Next's I/O wait as well as Scan; phase identifies where
// the failure surfaced, not the database's underlying cause.
type usageSummaryObservation struct {
	phase          string
	acquireElapsed time.Duration
	queryElapsed   time.Duration
	rowsElapsed    time.Duration
	totalElapsed   time.Duration
	backendPID     uint32
}

// attrs deliberately classifies errors without formatting or logging them.
func (o usageSummaryObservation) attrs(stat *pgxpool.Stat, ctxErr, err error) []any {
	cancelClass := "none"
	if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		cancelClass = "deadline_exceeded"
	} else if errors.Is(ctxErr, context.Canceled) || errors.Is(err, context.Canceled) {
		cancelClass = "canceled"
	}
	phaseElapsed := o.rowsElapsed
	switch o.phase {
	case "acquire":
		phaseElapsed = o.acquireElapsed
	case "query":
		phaseElapsed = o.queryElapsed
	}
	attrs := []any{
		"phase", o.phase,
		"phase_elapsed_ms", float64(phaseElapsed) / float64(time.Millisecond),
		"acquire_elapsed_ms", float64(o.acquireElapsed) / float64(time.Millisecond),
		"query_elapsed_ms", float64(o.queryElapsed) / float64(time.Millisecond),
		"rows_elapsed_ms", float64(o.rowsElapsed) / float64(time.Millisecond),
		"total_elapsed_ms", float64(o.totalElapsed) / float64(time.Millisecond),
		"pool_acquired", stat.AcquiredConns(), "pool_idle", stat.IdleConns(),
		"pool_total", stat.TotalConns(), "pool_max", stat.MaxConns(),
		"ctx_cancel", cancelClass,
	}
	if o.backendPID != 0 {
		attrs = append(attrs, "backend_pid", o.backendPID)
	}
	return attrs
}

// handleUserUsageSummary GET /api/admin/users/usage-summary?days=30
// 一次 GROUP BY 出全量账号维度聚合，供 /users 列表用量列与顶部统计条；
// 顶部统计（活跃账号数等）由前端拿 items 对用户列表 reduce 得出。
func (h *Handler) handleUserUsageSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if !requireUserManager(w, r) {
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not available", nil)
		return
	}

	days := queryInt(r, "days", 30)
	if days < 1 || days > 365 {
		days = 30
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	// tenant_admin 限本租户（usage_facts.tenant_id 直接过滤）；super/admin_key 全量。
	where := ""
	args := []any{days}
	if IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		tenantID := GetTenantID(r)
		if tenantID == "" {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant scope unavailable", nil)
			return
		}
		where = " AND f.tenant_id = $2"
		args = append(args, tenantID)
	}

	started := time.Now()
	observation := usageSummaryObservation{}
	observe := func(phase string, err error) {
		observation.phase = phase
		observation.totalElapsed = time.Since(started)
		level := slog.LevelDebug
		if err != nil {
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "user_usage_summary observation", observation.attrs(h.db.Stat(), ctx.Err(), err)...)
	}

	conn, err := h.db.Acquire(ctx)
	observation.acquireElapsed = time.Since(started)
	if err != nil {
		observe("acquire", err)
		writeInternalErr(w, "query failed", err)
		return
	}
	defer conn.Release()
	observation.backendPID = conn.Conn().PgConn().PID()

	queryStarted := time.Now()
	rows, err := conn.Query(ctx, `
		SELECT agg.owner, agg.requests, agg.tokens, agg.credits, agg.last_active
		FROM (
			SELECT k.owner_user AS owner, k.tenant_id AS tenant,
			       COUNT(*)::bigint AS requests,
			       COALESCE(SUM(f.total_tokens), 0)::bigint AS tokens,
			       COALESCE(SUM(f.credits_charged), 0)::bigint AS credits,
			       MAX(f.occurred_at) AS last_active
			FROM usage_facts f
			JOIN api_keys k ON k.id = f.api_key_id AND k.tenant_id = f.tenant_id
			WHERE f.occurred_at >= cst_days_ago($1)
			  AND COALESCE(k.owner_user, '') <> ''`+where+`
			GROUP BY 1, 2
		) agg
		JOIN users u ON u.username = agg.owner AND u.tenant_id = agg.tenant
		ORDER BY agg.requests DESC
	`, args...)
	observation.queryElapsed = time.Since(queryStarted)
	if err != nil {
		observe("query", err)
		writeInternalErr(w, "query failed", err)
		return
	}
	// Registered after Release so rows always close before returning the conn.
	defer rows.Close()

	rowsStarted := time.Now()
	resp := userUsageSummaryResponse{Days: days, Items: []userUsageRow{}}
	for rows.Next() {
		var row userUsageRow
		if err := rows.Scan(&row.OwnerUser, &row.Requests, &row.Tokens, &row.Credits, &row.LastActive); err != nil {
			observation.rowsElapsed = time.Since(rowsStarted)
			observe("scan", err)
			writeInternalErr(w, "usage summary scan failed", err)
			return
		}
		resp.Items = append(resp.Items, row)
	}
	observation.rowsElapsed = time.Since(rowsStarted)
	if err := rows.Err(); err != nil {
		observe("rows", err)
		writeInternalErr(w, "query failed", err)
		return
	}
	observe("complete", nil)
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// userStatsKpi — 单用户画像 KPI。
type userStatsKpi struct {
	Requests     int64   `json:"requests"`
	Tokens       int64   `json:"tokens"`
	CostUSD      float64 `json:"cost_usd"`
	Credits      int64   `json:"credits"`
	Errors       int64   `json:"errors"`
	ErrorRate    float64 `json:"error_rate"`
	LatencyP95Ms *int64  `json:"latency_p95_ms"`
}

// userStatsBucket — Top 模型/应用/密钥行。
type userStatsBucket struct {
	ID       *int64  `json:"id,omitempty"` // API Key ID (仅 top_keys 有值，供前端跳转)
	Name     string  `json:"name"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Credits  int64   `json:"credits"`
	CostUSD  float64 `json:"cost_usd"`
}

// userStatsRecentRequest — 最近请求行（ttft=首字延迟，latency=总耗时）。
type userStatsRecentRequest struct {
	RequestID    string    `json:"request_id"`
	Ts           time.Time `json:"ts"`
	Model        string    `json:"model"`
	FirstChunkMs *int64    `json:"first_chunk_ms"`
	TotalMs      *int64    `json:"total_ms"`
	Credits      int64     `json:"credits"`
	Status       string    `json:"status"`
}

// userStatsResponse — GET /api/admin/users/{id}/stats 响应。
type userStatsResponse struct {
	UserID    int                      `json:"user_id"`
	Username  string                   `json:"username"`
	Days      int                      `json:"days"`
	Kpi       userStatsKpi             `json:"kpi"`
	Daily     []tenantDailyStat        `json:"daily"`
	TopModels []userStatsBucket        `json:"top_models"`
	TopApps   []userStatsBucket        `json:"top_apps"`
	TopKeys   []userStatsBucket        `json:"top_keys"`
	KeyCount  int                      `json:"key_count"`
	Recent    []userStatsRecentRequest `json:"recent_requests"`
}

// handleUserStats GET /api/admin/users/{id}/stats?days=30
// users.id → users.username → api_keys.owner_user = username 关联
// usage_facts 聚合；无用量用户返回零值 KPI + 全零 daily（前端空态）。
func (h *Handler) handleUserStats(w http.ResponseWriter, r *http.Request, id int) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if !requireUserManager(w, r) {
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not available", nil)
		return
	}

	days := queryInt(r, "days", 30)
	if days < 1 || days > 90 {
		days = 30
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeInternalErr(w, "begin user stats snapshot", err)
		return
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	// 解析用户 + 权限（tenant_admin 只能看本租户用户）。
	// 仅 ErrNoRows 映射 404；基础设施错误（DB 不可达/超时）走 500，
	// 不与「用户不存在」混淆（R36-A2 审计修复，先例 analytics.go R46 F9）。
	var username, tenantID string
	err = tx.QueryRow(ctx, `SELECT username, tenant_id FROM users WHERE id = $1`, id).Scan(&username, &tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	if err != nil {
		slog.Warn("user_stats: lookup user failed", "user_id", id, "err", err)
		writeInternalErr(w, "lookup user failed", err)
		return
	}
	if IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		myTenant := GetTenantID(r)
		if myTenant == "" {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant scope unavailable", nil)
			return
		}
		if myTenant != tenantID {
			respPkg.
				// 跨租户目标与不存在统一 404 掩蔽（R36-A4，对齐兄弟实现
				// requireSessionTaskAccess 的口径）：先 403 会构成跨租户用户
				// ID 存在性 oracle。
				WriteJSONError(w, http.StatusNotFound, "user not found", nil)
			return
		}
	}

	resp := userStatsResponse{
		UserID: id, Username: username, Days: days,
		Kpi:       userStatsKpi{},
		Daily:     []tenantDailyStat{},
		TopModels: []userStatsBucket{},
		TopApps:   []userStatsBucket{},
		TopKeys:   []userStatsBucket{},
		Recent:    []userStatsRecentRequest{},
	}
	// Only complete statistics are returned. Failed queries must not look like zero usage.
	if err := tx.QueryRow(ctx,
		`SELECT COUNT(*) FROM api_keys WHERE owner_user = $1 AND tenant_id = $2`,
		username, tenantID).Scan(&resp.KeyCount); err != nil {
		writeInternalErr(w, "key count query failed", err)
		return
	}

	// 事实行统一过滤片：该账号名下密钥 + 租户 + 窗口。
	// 时区标准化：使用UTC日边界（migration 991）
	const factFilter = ` f.api_key_id IN (SELECT id FROM api_keys WHERE owner_user = $1 AND tenant_id = $2)
		AND f.tenant_id = $2 AND f.occurred_at >= cst_days_ago($3)`

	// KPI（单行聚合；窗口内无事实行时全部零值）。Scan 错误（超时/连接）
	// 必须 500，绝不静默降级成「该用户无用量」。
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)::bigint,
		       COALESCE(SUM(f.total_tokens), 0)::bigint,
		       COALESCE(SUM(f.credits_charged), 0)::bigint,
		       COUNT(*) FILTER (WHERE f.status <> 'success')::bigint,
		       percentile_cont(0.95) WITHIN GROUP (ORDER BY f.latency_ms) FILTER (WHERE f.latency_ms > 0)::bigint,
		       COALESCE(SUM(f.cost_amount), 0)::float8
		FROM usage_facts f
		WHERE `+factFilter, username, tenantID, days).Scan(
		&resp.Kpi.Requests, &resp.Kpi.Tokens, &resp.Kpi.Credits, &resp.Kpi.Errors, &resp.Kpi.LatencyP95Ms, &resp.Kpi.CostUSD); err != nil {
		writeInternalErr(w, "kpi query failed", err)
		return
	}
	if resp.Kpi.Requests > 0 {
		resp.Kpi.ErrorRate = float64(resp.Kpi.Errors) / float64(resp.Kpi.Requests)
	}

	// 按天序列（generate_series 零填充，与租户统计同形状）。日切显式钉
	// Asia/Shanghai（R36-A3）：与 usage_facts 日分区边界（迁移 750/751）及
	// 租户统计 daily 同口径；不随会话时区漂移（UTC 服务器上否则与分区
	// 归属差最多 8h）。对账页保持显式 UTC 日（结算口径，有意分叉）。
	if dailyRows, derr := tx.Query(ctx, `
		WITH days AS (
			SELECT generate_series(
				cst_today() - ($3::int * INTERVAL '1 day'),
				cst_today(),
				INTERVAL '1 day')::date AS d
		), agg AS (
			SELECT cst_day_start(f.occurred_at)::date AS d,
			       COUNT(*)::bigint AS requests,
			       COUNT(*) FILTER (WHERE f.status = 'success')::bigint AS success,
			       COUNT(*) FILTER (WHERE f.status <> 'success')::bigint AS errors,
			       COALESCE(SUM(f.total_tokens), 0)::bigint AS tokens,
			       COALESCE(SUM(f.credits_charged), 0)::bigint AS credits,
			       COALESCE(SUM(f.cost_amount), 0)::float8 AS cost
			FROM usage_facts f
			WHERE `+factFilter+`
			GROUP BY 1
		)
		SELECT to_char(days.d, 'YYYY-MM-DD'),
		       COALESCE(agg.requests, 0), COALESCE(agg.success, 0), COALESCE(agg.errors, 0),
		       COALESCE(agg.tokens, 0), COALESCE(agg.credits, 0), COALESCE(agg.cost, 0)
		FROM days LEFT JOIN agg ON agg.d = days.d
		ORDER BY days.d
	`, username, tenantID, days); derr == nil {
		for dailyRows.Next() {
			var d tenantDailyStat
			if serr := dailyRows.Scan(&d.Date, &d.Requests, &d.Success, &d.Errors, &d.Tokens, &d.Credits, &d.Cost); serr != nil {
				dailyRows.Close()
				writeInternalErr(w, "daily scan failed", serr)
				return
			}
			resp.Daily = append(resp.Daily, d)
		}
		if rowsErr := dailyRows.Err(); rowsErr != nil {
			dailyRows.Close()
			writeInternalErr(w, "daily query failed", rowsErr)
			return
		}
		dailyRows.Close()
	} else {
		writeInternalErr(w, "daily query failed", derr)
		return
	}

	// Top 模型 / 应用 / 密钥（各 5 行）。
	// TopKeys 按 api_key_id 分组并返回 ID，供前端跳转；TopModels/TopApps 只返回名称。
	bucketQueries := []struct {
		target *[]userStatsBucket
		sql    string
		withID bool
	}{
		{&resp.TopModels, `
			SELECT COALESCE(NULLIF(f.raw_model_name, ''), '<unknown>'),
			       COUNT(*)::bigint,
			       COALESCE(SUM(f.total_tokens), 0)::bigint,
			       COALESCE(SUM(f.credits_charged), 0)::bigint,
			       COALESCE(SUM(f.cost_amount), 0)::float8
			FROM usage_facts f
			WHERE ` + factFilter + `
			GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 5`, false},
		{&resp.TopApps, `
			SELECT COALESCE(app.code, '<none>'),
			       COUNT(*)::bigint,
			       COALESCE(SUM(f.total_tokens), 0)::bigint,
			       COALESCE(SUM(f.credits_charged), 0)::bigint,
			       COALESCE(SUM(f.cost_amount), 0)::float8
			FROM usage_facts f
			LEFT JOIN applications app ON app.id = f.application_id
			WHERE ` + factFilter + `
			GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 5`, false},
		{&resp.TopKeys, `
			SELECT k.id,
			       COALESCE(NULLIF(k.key_alias, ''), COALESCE(NULLIF(k.key_prefix, ''), '<unknown>')),
			       COUNT(*)::bigint,
			       COALESCE(SUM(f.total_tokens), 0)::bigint,
			       COALESCE(SUM(f.credits_charged), 0)::bigint,
			       COALESCE(SUM(f.cost_amount), 0)::float8
			FROM usage_facts f
			JOIN api_keys k ON k.id = f.api_key_id
			WHERE ` + factFilter + `
			GROUP BY k.id, k.key_alias, k.key_prefix ORDER BY COUNT(*) DESC LIMIT 5`, true},
	}
	for _, bq := range bucketQueries {
		// Reject failed or truncated buckets rather than returning an empty success.
		bRows, berr := tx.Query(ctx, bq.sql, username, tenantID, days)
		if berr != nil {
			writeInternalErr(w, "bucket query failed", berr)
			return
		}
		for bRows.Next() {
			var b userStatsBucket
			var scanErr error
			if bq.withID {
				var id int64
				scanErr = bRows.Scan(&id, &b.Name, &b.Requests, &b.Tokens, &b.Credits, &b.CostUSD)
				if scanErr == nil {
					b.ID = &id
				}
			} else {
				scanErr = bRows.Scan(&b.Name, &b.Requests, &b.Tokens, &b.Credits, &b.CostUSD)
			}
			if scanErr != nil {
				bRows.Close()
				writeInternalErr(w, "bucket scan failed", scanErr)
				return
			}
			*bq.target = append(*bq.target, b)
		}
		if rerr := bRows.Err(); rerr != nil {
			bRows.Close()
			writeInternalErr(w, "bucket rows aborted", rerr)
			return
		}
		bRows.Close()
	}

	// 最近请求（10 行，窗口内）。
	rRows, rerr := tx.Query(ctx, `
		SELECT COALESCE(f.request_id, ''), f.occurred_at,
		       COALESCE(NULLIF(f.raw_model_name, ''), '-'),
		       f.ttft_ms, f.latency_ms,
		       COALESCE(f.credits_charged, 0),
		       COALESCE(NULLIF(f.status, ''), 'unknown')
		FROM usage_facts f
		WHERE `+factFilter+`
		ORDER BY f.occurred_at DESC LIMIT 10
	`, username, tenantID, days)
	// A failed recent request list invalidates the response.
	if rerr != nil {
		writeInternalErr(w, "recent query failed", rerr)
		return
	} else {
		for rRows.Next() {
			var rr userStatsRecentRequest
			if serr := rRows.Scan(&rr.RequestID, &rr.Ts, &rr.Model, &rr.FirstChunkMs, &rr.TotalMs, &rr.Credits, &rr.Status); serr != nil {
				rRows.Close()
				writeInternalErr(w, "recent scan failed", serr)
				return
			}
			resp.Recent = append(resp.Recent, rr)
		}
		if rerr2 := rRows.Err(); rerr2 != nil {
			rRows.Close()
			writeInternalErr(w, "recent rows aborted", rerr2)
			return
		}
		rRows.Close()
	}

	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit user stats snapshot", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleUserStatsDispatcher — /api/admin/users/{id}/stats 的路径分发
// （{id} 为数字，stats 为子动作）。
func (h *Handler) handleUserStatsDispatcher(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/admin/users/")
	path = strings.TrimSuffix(path, "/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) != 2 || parts[1] != "stats" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
		return
	}
	id, err := strconv.Atoi(parts[0])
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user id", nil)
		return
	}
	h.handleUserStats(w, r, id)
}
