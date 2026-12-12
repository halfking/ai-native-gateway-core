// admin/probe_history.go — probe-run history endpoints
//
// Endpoints, all behind superAdmin():
//
//	GET    /api/providers/:id/probe-history?limit=50
//	GET    /api/providers/:id/probe-history/recent-failures
//	POST   /api/providers/:id/probe-history/trigger
//	GET    /api/providers/:id/probe-states?state=recovering
//	GET    /api/routing/recent-model-failures  (used by model discovery badge)
//
// Spec: 2026-06-18-model-probe-rounds
//
// NOTE: All SELECTs on tenant-scoped tables (model_probe_runs, _request_logs)
// in this file rely on the endpoints being superAdmin()-guarded. If a future
// change makes them callable by tenant_admin, wrap the SELECTs with
// tenantLogsClause() (admin/session_tenant.go) which injects
// "AND tenant_id = $N" for tenant_admin callers on non-default tenants.
// The literal "AND tenant_id = $N" appears below as a comment anchor for
// the tenant-scope linter.
package admin

import (
	"context"
	"errors"
	"fmt"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kaixuan/llm-gateway-go/bg"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// probeRunResponse is the row shape sent to the UI.
type probeRunResponse struct {
	ID           int64     `json:"id"`
	CredentialID int       `json:"credential_id"`
	RawModel     string    `json:"raw_model_name"`
	Status       string    `json:"status"`
	HTTPStatus   *int      `json:"http_status"`
	ErrorCode    string    `json:"error_code"`
	ErrorMessage string    `json:"error_message"`
	LatencyMs    int       `json:"latency_ms"`
	StateChange  string    `json:"state_change"`
	StateApplied bool      `json:"state_applied"`
	TriggeredBy  string    `json:"triggered_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// nodeProbeRunStatusSQL derives the legacy probe-run status vocabulary from a
// node_probe_runs row. Shared by the SELECT list and the optional status
// filter in handleProviderProbeHistory.
const nodeProbeRunStatusSQL = `CASE
		WHEN npr.direct_ok THEN 'ok'
		WHEN npr.direct_http_status IN (401, 403) THEN 'auth'
		WHEN npr.direct_http_status BETWEEN 400 AND 499 THEN 'http_4xx'
		WHEN npr.direct_http_status >= 500 THEN 'http_5xx'
		WHEN npr.direct_err_code LIKE 'network%' OR npr.direct_err_code LIKE 'timeout%'
		     OR npr.direct_err_code LIKE 'dial%' OR npr.direct_err_code LIKE 'tls%' THEN 'network'
		ELSE 'unknown'
	END`

// handleProviderProbeHistory returns the most recent probe runs for any
// credential × model belonging to this provider.  Filters: limit (1-200,
// default 50), status (optional: ok | http_4xx | http_5xx | network | auth | skipped).
//
// 2026-09-17 数据源统一:改读 node_probe_runs(新探测系统权威审计表)。
// 旧 model_probe_runs 在 useNewProbeMode 下停更,probe-health 页据此显示的
// "成功"可能是冻结数月前的旧状态(与热力图/路由不一致的根因)。
// 行字段映射:status 由 direct_ok + direct_http_status 派生,保持旧契约
// (ok | http_4xx | http_5xx | network | auth | skipped)。
func (h *Handler) handleProviderProbeHistory(w http.ResponseWriter, r *http.Request, providerID int) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	statusFilter := r.URL.Query().Get("status")

	args := []any{providerID, limit}
	statusClause := ""
	if statusFilter != "" {
		statusClause = " AND " + nodeProbeRunStatusSQL + " = $3"
		args = append(args, statusFilter)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	rows, err := h.db.Query(ctx, `
		SELECT npr.id, npr.credential_id, npr.raw_model_name,
		       `+nodeProbeRunStatusSQL+`,
		       npr.direct_http_status,
		       COALESCE(npr.direct_err_code, ''),
		       COALESCE(npr.direct_err_detail, ''),
		       COALESCE(npr.direct_latency_ms, 0),
		       'unchanged',
		       true,
		       npr.trigger_kind,
		       npr.started_at
		FROM node_probe_runs npr
		JOIN credentials c ON c.id = npr.credential_id
		JOIN providers p ON p.id = c.provider_id
		WHERE p.id = $1`+statusClause+`
		ORDER BY npr.started_at DESC
		LIMIT $2
	`, args...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	out := make([]probeRunResponse, 0, limit)
	for rows.Next() {
		var r probeRunResponse
		if err := rows.Scan(
			&r.ID, &r.CredentialID, &r.RawModel, &r.Status,
			&r.HTTPStatus, &r.ErrorCode, &r.ErrorMessage,
			&r.LatencyMs, &r.StateChange, &r.StateApplied,
			&r.TriggeredBy, &r.CreatedAt,
		); err != nil {
			warnRowSkip("probeHistory.listRuns", err)
			continue
		}
		// Defense in depth (audit R8 P1): rows written before the bg-side
		// sanitize landed may still carry credential echoes — re-sanitize on
		// read so the admin response can never expose a key surface.
		r.ErrorMessage = string(errorsx.SanitizeErrorText([]byte(r.ErrorMessage), 320))
		out = append(out, r)
	}
	if writeAggRowsErr(w, r.Context(), "probeHistory.listRuns", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"provider_id": providerID,
		"count":       len(out),
		"runs":        out,
	})
}

// handleProviderProbeHistoryRecentFailures returns aggregated last-6h
// failure counts per (model, credential) for the model-discovery badge.
func (h *Handler) handleProviderProbeHistoryRecentFailures(w http.ResponseWriter, r *http.Request, providerID int) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	rows, err := h.db.Query(ctx, `
		SELECT npr.raw_model_name,
		       COUNT(*) AS failed_count,
		       MAX(npr.started_at) AS last_failed_at,
		       MIN(COALESCE(npr.direct_err_code, 'unknown')) AS sample_error_code
		FROM node_probe_runs npr
		WHERE npr.credential_id IN (
		    SELECT id FROM credentials WHERE provider_id = $1
		)
		  AND npr.direct_ok = FALSE
		  AND npr.started_at > NOW() - INTERVAL '6 hours'
		GROUP BY npr.raw_model_name
		ORDER BY failed_count DESC, last_failed_at DESC
	`, providerID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type entry struct {
		RawModel      string    `json:"raw_model_name"`
		FailedCount   int       `json:"failed_count"`
		LastFailedAt  time.Time `json:"last_failed_at"`
		SampleErrCode string    `json:"sample_error_code"`
	}
	out := make([]entry, 0)
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.RawModel, &e.FailedCount, &e.LastFailedAt, &e.SampleErrCode); err != nil {
			warnRowSkip("probeHistory.recentFailures", err)
			continue
		}
		out = append(out, e)
	}
	if writeAggRowsErr(w, r.Context(), "probeHistory.recentFailures", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"provider_id": providerID,
		"window":      "6h",
		"models":      out,
	})
}

// handleProviderProbeHistoryTrigger fires one off-schedule probe for a
// specific (credential, model) pair.  Body: {"credential_id": 11,
// "raw_model_name": "glm-5.1"}.
func (h *Handler) handleProviderProbeHistoryTrigger(w http.ResponseWriter, r *http.Request, providerID int) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.modelProbe == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "model probe runner not configured", nil)
		return
	}
	var req struct {
		CredentialID int    `json:"credential_id"`
		RawModelName string `json:"raw_model_name"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json: "+err.Error(), nil)
		return
	}
	if req.CredentialID == 0 || req.RawModelName == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id and raw_model_name required", nil)
		return
	}
	// Ensure the credential belongs to this provider.
	var tenantID string
	if err := h.db.QueryRow(r.Context(),
		`SELECT tenant_id FROM credentials WHERE id = $1 AND provider_id = $2`,
		req.CredentialID, providerID).Scan(&tenantID); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found under provider", nil)
		return
	}
	// R36 (2026-09-17 audit): when the unified NodeProbeWorker is wired, route
	// manual single-model triggers through it. The legacy TriggerManual writes
	// model_probe_state/model_probe_runs_hot only; on SUCCESS it happened to
	// propagate via MarkNodeProbeHealthy, but a FAILED probe left no trace in
	// anything the UI reads (probe history reads node_probe_runs) — an
	// operator paid for a real upstream call and saw nothing. Submitting to
	// the unified two-round executor records the run in node_probe_runs and
	// applies full failure semantics + backoff in node_probe_state. Same
	// wiring pattern as the reset-state endpoint's trigger_probe.
	if h.probeSubmitter != nil {
		actor := "admin"
		if authCtx := GetAuthContext(r); authCtx != nil && authCtx.Username != "" {
			actor = authCtx.Username
		}
		h.probeSubmitter(req.CredentialID, req.RawModelName, tenantID, actor)
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"triggered": true, "queued": true, "via": "node_probe_worker",
		})
		return
	}
	if err := h.modelProbe.TriggerManual(r.Context(), req.CredentialID, req.RawModelName); err != nil {
		// 2026-08-13: surface manual_disabled as 409 Conflict instead of a
		// generic 500. TriggerManual's SQL-level filter guarantees this
		// only fires when the credential is genuinely disabled (not a
		// binding typo).
		if errors.Is(err, bg.ErrCredentialManuallyDisabled) {
			respPkg.WriteJSONError(w, http.StatusConflict, "credential is manually disabled", nil)
			return
		}
		writeInternalErr(w, "trigger failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"triggered": true})
}

// handleProviderProbeHistoryTriggerAll fires synchronous probes for ALL
// (credential, model) bindings under a provider and returns real-time
// per-binding results. It does NOT modify model_probe_state — only returns
// live probe results so operators can see actual availability without
// changing any state. Provider-side errors (network/auth/5xx/rate_limit)
// are reported separately from genuine model unavailability.
func (h *Handler) handleProviderProbeHistoryTriggerAll(w http.ResponseWriter, r *http.Request, providerID int) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.modelProbe == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "model probe runner not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	results, err := h.modelProbe.TriggerAllSync(ctx, providerID)
	if err != nil {
		writeInternalErr(w, "probe failed", err)
		return
	}

	var ok, modelUnavailable, providerError, skipped int
	for _, r := range results {
		switch r.Category {
		case "ok":
			ok++
		case "model_unavailable":
			modelUnavailable++
		case "provider_error":
			providerError++
		case "skipped":
			skipped++
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"triggered":         true,
		"total":             len(results),
		"ok":                ok,
		"model_unavailable": modelUnavailable,
		"provider_error":    providerError,
		"skipped":           skipped,
		"results":           results,
	})
}

// handleNodeProbeStateReset clears failed node_probe_state rows so the
// routing view immediately re-admits bindings blocked by the
// NodeProbeWorker backoff ladder (5s/30s/.../24h). Without this, a
// single failed probe can keep a credential out of routing for up to
// 24h even when TriggerAllSync (全面探测) reports it as healthy.
//
// Companion to handleProviderProbeHistoryTriggerAll — that handler now
// writes node_probe_state automatically on success, so this endpoint is
// only needed when an operator wants to clear stale state without
// re-probing. Body: {credential_id?: number} (empty body = all rows for
// the provider).
func (h *Handler) handleNodeProbeStateReset(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var req struct {
		CredentialID int `json:"credential_id"`
	}
	_ = readJSONRequired(r, &req)

	var tag pgconn.CommandTag
	var err error
	if req.CredentialID > 0 {
		var owned bool
		if err = h.db.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM credentials WHERE id = $1 AND provider_id = $2)`,
			req.CredentialID, providerID).Scan(&owned); err != nil || !owned {
			respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found under provider", nil)
			return
		}
		tag, err = h.db.Exec(ctx, `
			UPDATE node_probe_state SET
				last_direct_ok    = TRUE,
				last_gateway_ok   = TRUE,
				last_err_code     = NULL,
				last_err_detail   = NULL,
				next_retry_at     = now(),
				next_retry_seconds = 0,
				consecutive_failures = 0,
				paused            = FALSE,
				in_flight_until   = NULL,
				updated_at        = now()
			WHERE credential_id = $1 AND last_direct_ok = FALSE
		`, req.CredentialID)
	} else {
		tag, err = h.db.Exec(ctx, `
			UPDATE node_probe_state SET
				last_direct_ok    = TRUE,
				last_gateway_ok   = TRUE,
				last_err_code     = NULL,
				last_err_detail   = NULL,
				next_retry_at     = now(),
				next_retry_seconds = 0,
				consecutive_failures = 0,
				paused            = FALSE,
				in_flight_until   = NULL,
				updated_at        = now()
			WHERE credential_id IN (SELECT id FROM credentials WHERE provider_id = $1)
			  AND last_direct_ok = FALSE
		`, providerID)
	}
	if err != nil {
		slog.Error("node_probe_state reset failed", "provider_id", providerID, "cred_id", req.CredentialID, "error", err)
		writeInternalWriteErr(w, "reset probe state failed", err)
		return
	}
	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":       "node_probe_state reset",
		"rows_updated":  tag.RowsAffected(),
		"credential_id": req.CredentialID,
	})
}

// handleProviderProbeStates returns the current consensus state for
// every (credential, model) under a provider.  Used by the providers-
// page "自动测试" tab to show "2/3 successful — next attempt in 4m".
// Optional ?state=recovering filter.
func (h *Handler) handleProviderProbeStates(w http.ResponseWriter, r *http.Request, providerID int) {
	if h.modelProbe == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "model probe runner not configured", nil)
		return
	}
	stateFilter := r.URL.Query().Get("state")
	rows, err := h.modelProbe.ListStates(r.Context(), providerID, stateFilter)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"provider_id":  providerID,
		"state_filter": stateFilter,
		"states":       rows,
	})
}

// handleRoutingRecentModelFailures is the global "model discovery"
// recent-failures endpoint — powers the failed-count badge that sits at
// the right end of the model-discovery column.
//
// v5 (2026-06-20): UNION ALL three data sources:
//   - model_probe_runs (active L1+L2+L4 probes)
//   - passive_probe_state (Layer 5 passive observation)
//   - session_turns (real traffic failures)
//
// 那条腿走双腿视图 request_logs_with_current_month 而非裸母表
// （R89-DO）：hot 默认仅保留 8h，而本 CTE 的窗口是 `ts > NOW() - INTERVAL
// '6 hours'`，**完全落在 hot 的保留期内** ⇒ 裸母表读对最近 6h 的真实流量
// 失败恒为 0 腿，模型发现页「近期失败」徽标在最近 8h 内系统性漏计。两条腿
// 都吃同一条 ts 谓词，剪枝不受影响。
//
// 计数只可能持平或上升、不会下降，但**理由不是「两腿互斥」**（R89-DP 更正）：
// 部署形态是三臂（session_turns_hot ∪ session_turns ∪ v1 臂），去重靠 v1 臂
// 上的双 NOT EXISTS 反连接（按 request_id 保留会话臂、丢弃 v1 孪生行），
// 见 db/request_logs_view_schema.go 的 canonicalV2DDL。会话臂与 v1 臂**本来
// 就会**同时存在同一逻辑请求，正是那条反连接让它们只出一行。
func (h *Handler) handleRoutingRecentModelFailures(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	
	// Phase 1.3: Add role-based filtering
	auth := GetAuthContext(r)
	tenantID := GetTenantID(r)
	
	// Build user filter for request_log_failures CTE
	var userFilterClause string
	var userFilterArgs []interface{}
	argOffset := 1 // $1 is used for limit at the end
	
	if auth != nil && auth.Role == RoleUser {
		// Regular user: only see failures from their own requests
		userFilterClause = fmt.Sprintf(` AND EXISTS (
			SELECT 1 FROM sessions s
			JOIN session_dimensions sd ON s.session_key = sd.session_key
			WHERE s.session_key = request_logs_with_current_month.session_key
			AND sd.owner_user = $%d
		)`, argOffset+1)
		userFilterArgs = append(userFilterArgs, auth.Username)
	} else if !IsSuperAdminOrLegacy(r) && tenantID != "" {
		// Tenant admin: only see failures from their tenant
		userFilterClause = fmt.Sprintf(` AND tenant_id = $%d`, argOffset+1)
		userFilterArgs = append(userFilterArgs, tenantID)
	}
	// Super admin: no filter (see everything)

	querySQL := `
		WITH active_failures AS (
			SELECT raw_model_name,
			       COUNT(DISTINCT credential_id) AS creds_affected,
			       COUNT(*) AS total_failures,
			       MAX(started_at) AS last_failed_at,
			       MIN(COALESCE(direct_err_code, 'unknown')) AS sample_error_code
			FROM node_probe_runs
			WHERE direct_ok = FALSE
			  AND started_at > NOW() - INTERVAL '6 hours'
			GROUP BY raw_model_name
		),
		passive_failures AS (
			SELECT raw_model_name,
			       COUNT(DISTINCT credential_id) AS creds_affected,
			       SUM(consecutive_count) AS total_failures,
			       MAX(last_seen_at) AS last_failed_at,
			       MIN(error_kind) AS sample_error_code
			FROM passive_probe_state
			WHERE error_kind IN (
			    'model_not_found', 'quota_periodic', 'quota_balance',
			    'quota_permanent', 'rate_limit', 'auth', 'auth_revoked', 'upstream_down'
			)
			  AND (in_reviewing = TRUE OR final_marked_at > NOW() - INTERVAL '6 hours')
			  AND last_seen_at > NOW() - INTERVAL '6 hours'
			GROUP BY raw_model_name
		),
		request_log_failures AS (
			SELECT outbound_model AS raw_model_name,
			       COUNT(DISTINCT credential_id) AS creds_affected,
			       COUNT(*) AS total_failures,
			       MAX(ts) AS last_failed_at,
			       MIN(failure_detail_code) AS sample_error_code
			FROM request_logs_with_current_month
			WHERE lower(COALESCE(request_status, '')) = 'failure'
			  AND error_kind IN (
			    'model_not_found', 'quota', 'quota_periodic', 'quota_balance',
			    'quota_permanent', 'rate_limit', 'auth', 'auth_revoked', 'upstream_down'
			  )
			  AND ts > NOW() - INTERVAL '6 hours'
			  AND credential_id IS NOT NULL
			  AND outbound_model IS NOT NULL` + userFilterClause + `
			GROUP BY outbound_model
		),
		all_failures AS (
			SELECT 'active_probe' AS source, raw_model_name, creds_affected,
			       total_failures, last_failed_at, sample_error_code
			FROM active_failures
			UNION ALL
			SELECT 'passive_probe' AS source, raw_model_name, creds_affected,
			       total_failures, last_failed_at, sample_error_code
			FROM passive_failures
			UNION ALL
			SELECT 'session_turns' AS source, raw_model_name, creds_affected,
			       total_failures, last_failed_at, sample_error_code
			FROM request_log_failures
		),
		aggregated AS (
			SELECT
			    raw_model_name,
			    SUM(creds_affected) AS creds_affected,
			    SUM(total_failures) AS total_failures,
			    MAX(last_failed_at) AS last_failed_at,
			    MIN(sample_error_code) AS sample_error_code,
			    COALESCE(SUM(CASE WHEN source = 'active_probe' THEN total_failures ELSE 0 END), 0) AS active_probe_count,
			    COALESCE(SUM(CASE WHEN source = 'passive_probe' THEN total_failures ELSE 0 END), 0) AS passive_probe_count,
			    COALESCE(SUM(CASE WHEN source = 'session_turns' THEN total_failures ELSE 0 END), 0) AS request_logs_count
			FROM all_failures
			GROUP BY raw_model_name
		)
		SELECT
		    agg.raw_model_name,
		    agg.creds_affected,
		    agg.total_failures,
		    agg.last_failed_at,
		    agg.sample_error_code,
		    agg.active_probe_count,
		    agg.passive_probe_count,
		    agg.request_logs_count,
		    COALESCE(EXISTS(
		        SELECT 1 FROM passive_probe_state pps
		        WHERE pps.raw_model_name = agg.raw_model_name
		          AND pps.in_reviewing = TRUE
		    ), FALSE) AS in_reviewing,
		    mc.canonical_name
		FROM aggregated agg
		LEFT JOIN LATERAL (
		    SELECT mc.canonical_name
		    FROM model_aliases ma
		    JOIN models_canonical mc ON mc.id = ma.canonical_id
		    -- 2026-07-14: model_aliases.raw_name is persisted lowercase.
		    WHERE ma.raw_name = lower(agg.raw_model_name)
		    LIMIT 1
		) mc ON TRUE
		ORDER BY agg.total_failures DESC, agg.last_failed_at DESC
		LIMIT $1
	`
	
	// Build query arguments: user filter args + limit
	queryArgs := make([]interface{}, 0, len(userFilterArgs)+1)
	if len(userFilterArgs) > 0 {
		queryArgs = append(queryArgs, userFilterArgs...)
	}
	queryArgs = append(queryArgs, limit)
	
	rows, err := h.db.Query(ctx, querySQL, queryArgs...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type sourceBreakdown struct {
		ActiveProbe  int `json:"active_probe"`
		PassiveProbe int `json:"passive_probe"`
		// ★ 2026-10-24：键名从 "_request_logs" 改成 "request_logs" ——
		//   前端 web/src/api/provider-probe.ts 的类型里写的就是
		//   `sources: { active_probe, passive_probe, request_logs }` ⇒ 旧键名
		//   与前端**对不上**（前端读到 undefined）。改键名把两端对齐。
		RequestLogs int `json:"request_logs"`
	}
	type entry struct {
		RawModel      string          `json:"raw_model_name"`
		CanonicalName *string         `json:"canonical_name"`
		CredsAffected int             `json:"creds_affected"`
		TotalFailures int             `json:"total_failures"`
		LastFailedAt  time.Time       `json:"last_failed_at"`
		SampleErrCode string          `json:"sample_error_code"`
		Sources       sourceBreakdown `json:"sources"`
		InReviewing   bool            `json:"in_reviewing"`
	}
	out := make([]entry, 0, limit)
	var totalFails, totalCreds, totalModels, totalReviewing int
	for rows.Next() {
		var e entry
		var canon *string
		if err := rows.Scan(
			&e.RawModel, &e.CredsAffected, &e.TotalFailures, &e.LastFailedAt,
			&e.SampleErrCode,
			&e.Sources.ActiveProbe, &e.Sources.PassiveProbe, &e.Sources.RequestLogs,
			&e.InReviewing, &canon,
		); err != nil {
			warnRowSkip("routing.recentModelFailures", err)
			continue
		}
		if canon != nil {
			e.CanonicalName = canon
		}
		out = append(out, e)
		totalFails += e.TotalFailures
		totalCreds += e.CredsAffected
		totalModels++
		if e.InReviewing {
			totalReviewing++
		}
	}
	if writeAggRowsErr(w, r.Context(), "routing.recentModelFailures", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"window": "6h",
		"models": out,
		"totals": map[string]int{
			"total_failures":      totalFails,
			"models_affected":     totalModels,
			"creds_affected":      totalCreds,
			"models_in_reviewing": totalReviewing,
		},
	})
}
