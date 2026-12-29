// Package admin — candidate_failure_handlers.go
//
// 2026-06-23 Phase 2 (P1) + Phase 3 (P2) of the minimax-m3 transient-error
// fix. Admin endpoints for the candidate_failure_logs table and the
// CandidateFailureMonitor alert ring.
//
// Phase 2 endpoints (DB-backed, persistent):
//
//	GET /api/candidate-failures                     — list recent failures (paged)
//	GET /api/candidate-failures/stats               — aggregated by (model, kind)
//	GET /api/candidate-failures/credential/{id}     — per-credential history
//
// Phase 3 endpoint (in-memory, live):
//
//	GET /api/candidate-failures/alerts              — recent alerts from monitor
//
// All endpoints are read-only and require the same admin auth as the rest
// of /api/* (Bearer admin JWT or X-Admin-User header check). They use the
// gateway's main DB pool, so they piggyback on the _request_logs connection
// (no separate pool).
package admin

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/bg"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// candidateFailureDB is the narrow slice of the pool these handlers need —
// an interface (errorsTrendDB 同款) so pgxmock can stand in for the
// tenant-scoping regression test. *pgxpool.Pool satisfies it unchanged.
type candidateFailureDB interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// candidateFailureHandlers bundles the read-only endpoints. nil-safe:
// each method is a no-op when h.db is nil.
type candidateFailureHandlers struct {
	db candidateFailureDB

	// alertsMu protects alertsGetter. Holds a closure that returns the
	// current alert snapshot. nil when no monitor is wired, in which case
	// the /alerts endpoint returns an empty array.
	alertsMu     sync.RWMutex
	alertsGetter func() []bg.CandidateFailureAlert
}

// CandidateFailureAlert is re-exported here so the admin package can expose
// the alert shape in its API response. The fields are owned by bg — the
// admin package never constructs or mutates one. Using a type alias keeps
// the two references identical (no copy-on-read), which matters for the
// in-memory ring buffer.
type CandidateFailureAlert = bg.CandidateFailureAlert

// SetRecentAlerts wires the live snapshot getter. Called by main.go
// after starting the CandidateFailureMonitor so /alerts returns hot data.
func (h *candidateFailureHandlers) SetRecentAlerts(getter func() []bg.CandidateFailureAlert) {
	h.alertsMu.Lock()
	defer h.alertsMu.Unlock()
	h.alertsGetter = getter
}

// withRLSBypassTx 在单只读事务内执行 candidate_failure_logs 读查询（2026-09-14
// R28 审计 #6 扫尾）：candidate_failure_logs 为 FORCE RLS（V367），网关应用
// 角色非 superuser 时直连读被静默过滤到 0 行、监控页恒空。事务内
// set_config('app.bypass_rls','true',true)（is_local=true，errors_trend.go
// withTrendReadTx 同一定式）保证旁路随事务提交即失效，连接归还池不保留提权。
// 仅具体 *pgxpool.Pool 走事务路径；最小测试替身（pgxmock 等）保持既有
// 直连 Query 路径——RLS 只在真实 PostgreSQL 上生效（withTrendReadTx 同款）。
func (h *candidateFailureHandlers) withRLSBypassTx(ctx context.Context, sql string, args []any, fn func(rows pgx.Rows) error) error {
	if pool, ok := h.db.(*pgxpool.Pool); ok {
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			return fmt.Errorf("begin candidate failure read tx: %w", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, "SELECT set_config('app.bypass_rls', 'true', true)"); err != nil {
			return fmt.Errorf("set candidate failure RLS bypass GUC: %w", err)
		}
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		if err := fn(rows); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	return fn(rows)
}

// listCandidateFailures returns the most recent N failures. Pagination is
// by (ts, id) keyset (not OFFSET) so large pages stay fast.
//
// Query params:
//   - limit:    max rows (1..500, default 100)
//   - since:    ISO-8601 lower bound (default 24h ago)
//   - kind:     optional error_kind filter (e.g. "transient", "network")
//   - retryable: optional "true"/"false" filter
//   - session:  optional session_id filter (V358) — "同一次会话内的全部
//     节点切换尝试"归集视图；同一会话仅最终成功体现在 _request_logs。
//
// id / session_id 为可空：startup 392 架构（hot + 月度分区）中 id 是无
// 默认值的普通 bigint，新行 id 为 NULL 属设计内行为（应用层去重）。
func (h *candidateFailureHandlers) listCandidateFailures(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not configured", nil)
		return
	}
	limit := parseIntQuery(r, "limit", 100, 1, 500)
	since := parseSinceQuery(r, "since", 24*time.Hour)
	kind := r.URL.Query().Get("kind")
	retryable := r.URL.Query().Get("retryable")
	session := r.URL.Query().Get("session")
	// 租户收口（2026-10-07 审计，C1 同根补漏）：本文件三个端点都在 RLS
	// bypass 事务里跑，SQL 谓词是唯一防线；tenant_admin 只能看自己租户的
	// 失败台账（含上游响应体预览），super_admin/admin_key 不限。
	// errors_trend.go 明细腿同款 `($N = '' OR tenant_id = $N)` 判据。
	tenantID := EffectiveTenantIDAll(r)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	type row struct {
		ID                      *int64    `json:"id,omitempty"`
		Ts                      time.Time `json:"ts"`
		RequestID               string    `json:"request_id"`
		TenantID                string    `json:"tenant_id"`
		CredentialID            int       `json:"credential_id"`
		ProviderID              int       `json:"provider_id"`
		RawModelName            string    `json:"raw_model_name"`
		AttemptIndex            int       `json:"attempt_index"`
		ErrorKind               string    `json:"error_kind"`
		ErrorMessage            string    `json:"error_message"`
		UpstreamStatusCode      *int      `json:"upstream_status_code,omitempty"`
		UpstreamResponsePreview *string   `json:"upstream_response_preview,omitempty"`
		LatencyMs               *int      `json:"latency_ms,omitempty"`
		Retryable               *bool     `json:"retryable,omitempty"`
		SessionID               *string   `json:"session_id,omitempty"`
	}
	out := make([]row, 0, limit)
	err := h.withRLSBypassTx(ctx, `
		SELECT
			id, ts, request_id, tenant_id, credential_id, provider_id,
			raw_model_name, attempt_index, error_kind, error_message,
			upstream_status_code, upstream_response_preview, latency_ms,
			retryable, session_id
		FROM candidate_failure_logs_with_current_month
		WHERE ts >= $1
		  AND ($2 = '' OR error_kind = $2)
		  AND ($3 = '' OR retryable::text = $3)
		  AND ($4 = '' OR session_id = $4)
		  AND ($6 = '' OR tenant_id = $6)
		ORDER BY ts DESC, id DESC
		LIMIT $5
	`, []any{since, kind, retryable, session, limit, tenantID}, func(rows pgx.Rows) error {
		for rows.Next() {
			var x row
			if err := rows.Scan(
				&x.ID, &x.Ts, &x.RequestID, &x.TenantID, &x.CredentialID, &x.ProviderID,
				&x.RawModelName, &x.AttemptIndex, &x.ErrorKind, &x.ErrorMessage,
				&x.UpstreamStatusCode, &x.UpstreamResponsePreview, &x.LatencyMs,
				&x.Retryable, &x.SessionID,
			); err != nil {
				return err
			}
			x.ErrorMessage = string(errorsx.SanitizeErrorText([]byte(x.ErrorMessage), 320))
			if x.UpstreamResponsePreview != nil {
				s := string(errorsx.SanitizeErrorText([]byte(*x.UpstreamResponsePreview), 320))
				x.UpstreamResponsePreview = &s
			}
			out = append(out, x)

		}
		return rows.Err()
	})
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"data":  out,
		"count": len(out),
		"limit": limit,
		"since": since,
	})
}

// getCandidateFailuresByCredential returns the recent failure history for
// a specific credential, ordered by ts DESC.
func (h *candidateFailureHandlers) getCandidateFailuresByCredential(w http.ResponseWriter, r *http.Request) {
	// ★ 2026-12-29（12h 修订审计轮）★：改用仓内 parsePositiveID ⇒ 补 `<= 0` 守卫。
	//	旧判据只查 err，而 strconv.Atoi 对 "0" / "-1" **不返回 error** ⇒ 零与负数
	//	凭据 ID 会一路走到 WHERE credential_id = $1（0 行命中、200 空列表）。
	//	★ 顺序调整：★ **入参校验前置于依赖判据**（db 判据原本在前）⇒ 非法 ID
	//	恒得 400（而不是「库没配好时先得 503」）⇒ 且该守卫**可在无真库时被钉住**
	//	（★ 见 admin/positive_id_test.go ★）。
	credID, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid credential id", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not configured", nil)
		return
	}
	limit := parseIntQuery(r, "limit", 50, 1, 200)
	since := parseSinceQuery(r, "since", 24*time.Hour)
	// 同 listCandidateFailures：RLS bypass 下凭据维度同样要按租户收口，
	// 否则 tenant_admin 可用任意 credential_id 探测他租户凭据的失败历史。
	tenantID := EffectiveTenantIDAll(r)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	type row struct {
		ID                      *int64    `json:"id,omitempty"`
		Ts                      time.Time `json:"ts"`
		RequestID               string    `json:"request_id"`
		RawModelName            string    `json:"raw_model_name"`
		AttemptIndex            int       `json:"attempt_index"`
		ErrorKind               string    `json:"error_kind"`
		UpstreamStatusCode      *int      `json:"upstream_status_code,omitempty"`
		UpstreamResponsePreview *string   `json:"upstream_response_preview,omitempty"`
		LatencyMs               *int      `json:"latency_ms,omitempty"`
		SessionID               *string   `json:"session_id,omitempty"`
	}
	out := make([]row, 0, limit)
	err = h.withRLSBypassTx(ctx, `
		SELECT
			id, ts, request_id, raw_model_name, attempt_index, error_kind,
			upstream_status_code, upstream_response_preview, latency_ms,
			session_id
		FROM candidate_failure_logs_with_current_month
		WHERE credential_id = $1
		  AND ts >= $2
		  AND ($3 = '' OR tenant_id = $3)
		ORDER BY ts DESC, id DESC
		LIMIT $4
	`, []any{credID, since, tenantID, limit}, func(rows pgx.Rows) error {
		for rows.Next() {
			var x row
			if err := rows.Scan(
				&x.ID, &x.Ts, &x.RequestID, &x.RawModelName, &x.AttemptIndex,
				&x.ErrorKind, &x.UpstreamStatusCode, &x.UpstreamResponsePreview,
				&x.LatencyMs, &x.SessionID,
			); err != nil {
				return err
			}
			if x.UpstreamResponsePreview != nil {
				s := string(errorsx.SanitizeErrorText([]byte(*x.UpstreamResponsePreview), 320))
				x.UpstreamResponsePreview = &s
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"data":          out,
		"count":         len(out),
		"credential_id": credID,
		"since":         since,
	})
}

// getCandidateFailureStats aggregates the recent failures grouped by
// (raw_model_name, error_kind, credential_id). Returns the top offenders
// so the admin UI can show "minimax-m3 / transient: 47 in last 1h".
func (h *candidateFailureHandlers) getCandidateFailureStats(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not configured", nil)
		return
	}
	since := parseSinceQuery(r, "since", 1*time.Hour)
	// 同 listCandidateFailures：聚合端点同样按租户收口。
	tenantID := EffectiveTenantIDAll(r)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	type row struct {
		RawModelName     string    `json:"raw_model_name"`
		ErrorKind        string    `json:"error_kind"`
		CredentialID     int       `json:"credential_id"`
		ProviderID       int       `json:"provider_id"`
		Count            int       `json:"count"`
		RetryableCount   int       `json:"retryable_count"`
		DistinctStatuses int       `json:"distinct_status_codes"`
		LastSeen         time.Time `json:"last_seen"`
		FirstSeen        time.Time `json:"first_seen"`
	}
	out := make([]row, 0, 50)
	err := h.withRLSBypassTx(ctx, `
		SELECT
			raw_model_name,
			error_kind,
			credential_id,
			provider_id,
			COUNT(*)                       AS count,
			COUNT(*) FILTER (WHERE retryable = TRUE) AS retryable_count,
			COUNT(DISTINCT upstream_status_code) AS distinct_status_codes,
			MAX(ts)                        AS last_seen,
			MIN(ts)                        AS first_seen
		FROM candidate_failure_logs_with_current_month
		WHERE ts >= $1
		  AND ($2 = '' OR tenant_id = $2)
		GROUP BY raw_model_name, error_kind, credential_id, provider_id
		ORDER BY count DESC
		LIMIT 50
	`, []any{since, tenantID}, func(rows pgx.Rows) error {
		for rows.Next() {
			var x row
			if err := rows.Scan(
				&x.RawModelName, &x.ErrorKind, &x.CredentialID, &x.ProviderID,
				&x.Count, &x.RetryableCount, &x.DistinctStatuses,
				&x.LastSeen, &x.FirstSeen,
			); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"data":  out,
		"count": len(out),
		"since": since,
	})
}

// listRecentAlerts returns the in-memory alert ring from the
// CandidateFailureMonitor. The getter is invoked on every request so
// callers see hot updates.
func (h *candidateFailureHandlers) listRecentAlerts(w http.ResponseWriter, r *http.Request) {
	h.alertsMu.RLock()
	getter := h.alertsGetter
	h.alertsMu.RUnlock()
	// make 非 nil：空窗返回 [] 而非 null（同文件其余三处同款，R33 审计补齐
	// 这最后一处）。
	out := make([]bg.CandidateFailureAlert, 0)
	if getter != nil {
		out = getter()
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"data":  out,
		"count": len(out),
	})
}

// parseIntQuery returns the int value of ?key= or def if absent / invalid.
// min/max are inclusive bounds applied silently.
func parseIntQuery(r *http.Request, key string, def, min, max int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

// parseSinceQuery returns the lower bound for time-windowed queries.
// Accepts an explicit ISO-8601 timestamp via ?since=2026-06-22T10:00:00Z,
// otherwise falls back to now()-window.
func parseSinceQuery(r *http.Request, key string, window time.Duration) time.Time {
	v := r.URL.Query().Get(key)
	if v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t
		}
	}
	return time.Now().Add(-window)
}
