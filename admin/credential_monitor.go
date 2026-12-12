package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kaixuan/llm-gateway-go/credentialhealth"
	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/internal/jsoncol"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/redis/go-redis/v9"
)

// monitorSummaryCache memoizes the monitor-summary response for 30s. The page
// auto-refreshes every 10-60s and the per-model LATERAL success-rate join is
// the heaviest part, so a short TTL keeps the UX responsive without serving
// stale data for long.
var monitorSummaryCache = &summaryCache{ttl: 30 * time.Second}

type summaryCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]summaryCacheEntry
	flights map[string]chan struct{}
}

type summaryCacheEntry struct {
	value   map[string]any
	created time.Time
	expires time.Time
}

func cloneSummaryResponse(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (c *summaryCache) get(key string) (map[string]any, time.Time, time.Time, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.entries == nil {
		return nil, time.Time{}, time.Time{}, false
	}
	e, ok := c.entries[key]
	if !ok || time.Now().After(e.expires) {
		return nil, time.Time{}, time.Time{}, false
	}
	return cloneSummaryResponse(e.value), e.created, e.expires, true
}

func (c *summaryCache) set(key string, value map[string]any, created time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]summaryCacheEntry)
	}
	for cacheKey, entry := range c.entries {
		if !created.Before(entry.expires) {
			delete(c.entries, cacheKey)
		}
	}
	c.entries[key] = summaryCacheEntry{value: cloneSummaryResponse(value), created: created, expires: created.Add(c.ttl)}
}

func (c *summaryCache) begin(key string) (<-chan struct{}, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flights == nil {
		c.flights = make(map[string]chan struct{})
	}
	if flight, ok := c.flights[key]; ok {
		return flight, false
	}
	flight := make(chan struct{})
	c.flights[key] = flight
	return flight, true
}

func (c *summaryCache) finish(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if flight, ok := c.flights[key]; ok {
		delete(c.flights, key)
		close(flight)
	}
}

func (c *summaryCache) invalidateCredential(credentialID int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if credentialID <= 0 {
		c.entries = nil
		return
	}
	for key := range c.entries {
		// `:c0:` 是**该 provider 的全量**摘要（key 由 monitorSummaryCacheKey
		// 拼成 p<provider>:c<credential>:…，credential 缺省为 0）。单个凭据状态
		// 变了之后，这个聚合条目同样过期 —— 只删 `:c<id>:` 会让它继续被命中，
		// 最多 TTL(30s) 内对外给出旧值。
		if strings.Contains(key, fmt.Sprintf(":c%d:", credentialID)) || strings.Contains(key, ":c0:") {
			delete(c.entries, key)
		}
	}
}

func (c *summaryCache) ttlSeconds() int {
	return int(c.ttl / time.Second)
}

// CredentialMonitorHandlers provides credential monitoring and manual promotion/demotion endpoints.
type CredentialMonitorHandlers struct {
	h           *Handler
	recorder    *credentialhealth.Recorder
	redisClient *redis.Client

	// summaryDB is the querier handleMonitorSummary runs its SQL against.
	// It defaults to h.db; tests point it at a pgxmock pool.
	//
	// 为什么需要它：`Handler.db` 是具体类型 *pgxpool.Pool，注不进 pgxmock，
	// 所以 runMonitorSummary 当初被抽成 pgxQueryer 参数化的纯执行体。
	// 但 handleMonitorSummary **自己**仍是不可测的 —— 于是它算出来的
	// `server_duration_ms` 一直是错的也没人发现（见 handler 里的注释）。
	// ⇒ 加这一个字段，整条 handler 才能被真判据盖住。
	summaryDB pgxQueryer
}

// summaryQuerier returns the querier for the monitor-summary SQL, falling back
// to h.db in production. Kept as a method so the fallback lives in one place.
func (m *CredentialMonitorHandlers) summaryQuerier() pgxQueryer {
	if m.summaryDB != nil {
		return m.summaryDB
	}
	return m.h.db
}

// NewCredentialMonitorHandlers creates monitor handlers.
// recorder is optional (for sliding window queries).
func NewCredentialMonitorHandlers(h *Handler, recorder *credentialhealth.Recorder, redis *redis.Client) *CredentialMonitorHandlers {
	return &CredentialMonitorHandlers{
		h:           h,
		recorder:    recorder,
		redisClient: redis,
	}
}

// RegisterMonitorRoutes registers credential monitor routes.
func (m *CredentialMonitorHandlers) RegisterMonitorRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/credentials/monitor-summary", wrap(m.handleMonitorSummary))
	mux.HandleFunc("/api/credentials/sliding-window", wrap(m.handleSlidingWindow))
	mux.HandleFunc("/api/credentials/sliding-window/batch", wrap(m.handleSlidingWindowBatch))
	mux.HandleFunc("/api/credentials/promote", wrap(m.handlePromote))
	mux.HandleFunc("/api/credentials/demote", wrap(m.handleDemote))
	mux.HandleFunc("/api/credentials/set-concurrency-auto", wrap(m.handleSetConcurrencyAuto))
	// 2026-06-23: per-(credential, model) manual online/offline + state-change history.
	mux.HandleFunc("/api/credentials/model-toggle", wrap(m.handleModelToggle))
	mux.HandleFunc("/api/credentials/model-history", wrap(m.handleModelHistory))
	// 2026-06-23: credential routing decisions + set/clear manual_disabled
	mux.HandleFunc("/api/credentials/decisions", wrap(m.handleCredentialDecisions))
	mux.HandleFunc("/api/credentials/clear-manual-disabled", wrap(m.handleClearManualDisabled))
	mux.HandleFunc("/api/credentials/set-manual-disabled", wrap(m.handleSetManualDisabled))
	// 2026-09-06: time-series heatmap visualization
	mux.HandleFunc("/api/credentials/heatmap", wrap(m.handleCredentialHeatmap))
	// 2026-09-07: merged routing/probe/state-change timeline (路由记录 tab)
	mux.HandleFunc("/api/credentials/routing-log", wrap(m.handleCredentialRoutingLog))
}

// CredentialMonitorSummary represents a credential's monitoring state.
type CredentialMonitorSummary struct {
	ID                    int     `json:"id"`
	ProviderID            int     `json:"provider_id"`
	ProviderName          string  `json:"provider_name"`
	Label                 string  `json:"label"`
	Status                string  `json:"status"`
	AvailabilityState     string  `json:"availability_state"`
	HealthStatus          string  `json:"health_status"`
	QuotaState            string  `json:"quota_state"`
	ConcurrencyLimit      *int    `json:"concurrency_limit"`
	ConcurrencyLimitAuto  *int    `json:"concurrency_limit_auto"`
	EffectiveConcurrency  int     `json:"effective_concurrency"`
	ManualDisabled        bool    `json:"manual_disabled"`
	ConsecutiveFailures   int     `json:"consecutive_failures"`
	AvailabilityRecoverAt *string `json:"availability_recover_at"`
	StateReasonCode       *string `json:"state_reason_code"`
	StateReasonDetail     *string `json:"state_reason_detail"`
	HealthCheckedAt       *string `json:"health_checked_at"`
	TotalRequests         int64   `json:"total_requests"`
	ModelTotal            int     `json:"model_total,omitempty"`
	ModelAvailable        int     `json:"model_available,omitempty"`
	BrokenModelCount      int     `json:"broken_model_count,omitempty"`
	EffectiveState        string  `json:"effective_state"`
	EffectiveReason       string  `json:"effective_reason,omitempty"`
	// Models is the per-(credential, model) availability breakdown. Replaces the
	// single-model recent_window_stats field (2026-06-22). Each entry carries
	// the probe state, offer/binding availability and the live last-N success
	// rate so the monitor page can show model-level health instead of one
	// aggregate. nil when the credential has no model_offers rows.
	Models []CredentialModelStatus `json:"models,omitempty"`
	// AggregatedSuccessRate is the min recent success rate across the
	// credential's models (conservative — a credential is only as healthy as
	// its worst routable model). nil when there are no samples.
	AggregatedSuccessRate *float64 `json:"aggregated_success_rate,omitempty"`
}

// CredentialModelStatus is the per-(credential, model) availability row used
// by the credential monitor drawer. Mirrors the columns the routing candidate
// loader (loadCandidatesDB) consults so operators see the same view the router
// uses to admit/exclude a binding.
type CredentialModelStatus struct {
	RawModelName             string  `json:"raw_model_name"`
	OfferAvailable           bool    `json:"offer_available"`
	OfferUnavailableReason   *string `json:"offer_unavailable_reason,omitempty"`
	BindingAvailable         bool    `json:"binding_available"`
	BindingUnavailableReason *string `json:"binding_unavailable_reason,omitempty"`
	// ProbeState: 'broken_confirmed' | 'healthy_confirmed' | 'recovering' | 'unknown' (no row).
	ProbeState         string   `json:"probe_state"`
	ProbeLastStatus    *string  `json:"probe_last_status,omitempty"`
	ProbeLastAttemptAt *string  `json:"probe_last_attempt_at,omitempty"`
	RecentSuccessRate  *float64 `json:"recent_success_rate,omitempty"`
	RecentSamples      int      `json:"recent_samples"`
	// 🆕 2026-06-23 credentials 详情页 4-tab 重构。
	// P95LatencyMs: 优先 bg_rollup (5min), live_recent (3h) 兜底; no_data 时为 nil.
	// P95Source: 标注 P95 计算来源,前端据此显示 "bg / live / N/A".
	// DataSource: "live" (24h 内实际被调用过) 或 "declared" (从未调用).
	// LastUsedAt: 最近一次调用时间 (24h 窗口).
	// TotalCalls: 24h 内调用次数.
	// EffectiveState: 派生 5 状态,优先级 manual_disabled > probe_broken > offer_missing > binding_missing > available.
	// ModelDisabledReason: 人类可读的禁用原因 (manual / probe / offer / binding).
	P95LatencyMs        *int    `json:"p95_latency_ms,omitempty"`
	AvgLatencyMs        *int    `json:"avg_latency_ms,omitempty"`
	P95Source           string  `json:"p95_source"`
	DataSource          string  `json:"data_source"`
	LastUsedAt          *string `json:"last_used_at,omitempty"`
	TotalCalls          int64   `json:"total_calls"`
	EffectiveState      string  `json:"effective_state"`
	ModelDisabledReason string  `json:"model_disabled_reason,omitempty"`
}

// monitorSummarySchemaVersion is bumped whenever the monitor-summary response
// shape changes. The in-memory cache uses the version as part of the key, so
// older cached responses (with the previous schema) are automatically
// ignored after a redeploy — no manual flush needed.
const monitorSummarySchemaVersion = 7

func monitorSummaryMeta(created, expires time.Time, cacheHit bool, serverDuration time.Duration) map[string]any {
	return map[string]any{
		"cache_hit":          cacheHit,
		"generated_at":       created.Format(time.RFC3339),
		"expires_at":         expires.Format(time.RFC3339),
		"ttl_seconds":        monitorSummaryCache.ttlSeconds(),
		"server_duration_ms": serverDuration.Milliseconds(),
	}
}

func monitorSummaryCacheKey(p monitorSummarySQLParams) string {
	detailMode := p.CredentialID > 0 && p.Mode != "core"
	return fmt.Sprintf("p%d:c%d:d%t:m%s:t=%s:v%d",
		p.ProviderID, p.CredentialID, detailMode, p.Mode, p.TenantID, monitorSummarySchemaVersion)
}

// monitorSummarySQLParams captures the request-derived parameters the SQL
// builder / executor consume. Extracted so buildMonitorSummarySQL is a pure
// function tests can pin (mode branch, tenant filter, detail join) without
// spinning up an HTTP request, and runMonitorSummary can be driven against a
// pgxmock pool without exposing h.db as a public field.
type monitorSummarySQLParams struct {
	ProviderID   int
	CredentialID int
	Mode         string // raw, lowercased query-string value: "" | "core" | "detail"
	TenantID     string // empty for super_admin; non-empty for tenant_admin
}

// buildMonitorSummarySQL returns the SQL executed by runMonitorSummary. Pure
// function (no DB, no globals) so unit tests can pin the core/detail branches
// and the tenant guard without standing up a request.
//
// coreMode:  lightweight preload — drops _request_logs/percentile_cont/credential_model_index
//
//	joins so the dashboard settings path returns fast.
//
// detailMode: per-(credential, model) breakdown with P95/success rate.
// default:  list-only — no models[], per-credential MIN(success_rate) only.
func buildMonitorSummarySQL(p monitorSummarySQLParams) string {
	coreMode := p.Mode == "core"
	detailMode := p.CredentialID > 0 && !coreMode
	// Summary mode keeps the list light: it returns only aggregate counts and
	// the worst recent success rate, without materializing models[]. Detail mode
	// reuses the same row shape but also includes the per-model JSON payload.
	// Core mode deliberately avoids request-log and per-model rate/latency
	// aggregates. It is used by the dashboard settings/maintenance path, where
	// state must be available quickly but historical statistics are not needed.
	var query string
	if coreMode {
		query = `
			SELECT
				c.id, c.provider_id,
				COALESCE(p.display_name, p.catalog_code, '') AS provider_name,
				COALESCE(c.label, '') AS label,
				COALESCE(c.status, 'active') AS status,
				COALESCE(c.availability_state, 'ready') AS availability_state,
				COALESCE(c.health_status, 'unknown') AS health_status,
				COALESCE(c.quota_state, 'ok') AS quota_state,
				c.concurrency_limit,
				c.concurrency_limit_auto,
				COALESCE(c.concurrency_limit, c.concurrency_limit_auto, 5) AS effective_concurrency,
				COALESCE(c.manual_disabled, FALSE) AS manual_disabled,
				COALESCE(c.consecutive_failures, 0) AS consecutive_failures,
				c.availability_recover_at,
				c.state_reason_code,
				c.state_reason_detail,
				c.health_checked_at,
				0::bigint AS total_requests,
				COALESCE(ms.model_total, 0) AS model_total,
				COALESCE(ms.model_available, 0) AS model_available,
				COALESCE(ms.broken_model_count, 0) AS broken_model_count,
				NULL::double precision AS aggregated_success_rate,
				COALESCE(ms.models, '[]'::json) AS models
			FROM credentials c
			LEFT JOIN providers p ON c.provider_id = p.id
			LEFT JOIN LATERAL (
				SELECT
					COUNT(*) AS model_total,
					COUNT(*) FILTER (WHERE COALESCE(mo.available, TRUE) AND COALESCE(cmb.available, TRUE)) AS model_available,
					COUNT(*) FILTER (WHERE COALESCE(mps.state, 'unknown') = 'broken_confirmed') AS broken_model_count,
					json_agg(json_build_object(
						'raw_model_name', mo.raw_model_name,
						'offer_available', COALESCE(mo.available, TRUE),
						'offer_unavailable_reason', mo.unavailable_reason,
						'binding_available', COALESCE(cmb.available, TRUE),
						'binding_unavailable_reason', cmb.unavailable_reason,
						'probe_state', COALESCE(mps.state, 'unknown'),
						'probe_last_status', mps.last_status,
						'probe_last_attempt_at', mps.last_attempt_at,
						'recent_samples', 0,
						'p95_source', 'no_data',
						'data_source', 'declared',
						'total_calls', 0
					) ORDER BY mo.raw_model_name) AS models
				FROM model_offers mo
				LEFT JOIN credential_model_bindings cmb
					ON cmb.credential_id = mo.credential_id
				   AND cmb.provider_model_id = (SELECT id FROM provider_models pm WHERE pm.raw_model_name = mo.raw_model_name AND pm.provider_id = c.provider_id LIMIT 1)
				LEFT JOIN v_node_probe_state_compat mps
					ON mps.credential_id = mo.credential_id
				   AND mps.raw_model_name = mo.raw_model_name
				WHERE mo.credential_id = c.id
			) ms ON true
			WHERE ($1 = 0 OR c.provider_id = $1)
			  AND ($2 = 0 OR c.id = $2)
			  AND c.lifecycle_status != 'retired'
			  AND ($3 = '' OR c.tenant_id = $3)
			ORDER BY c.provider_id, c.id
		`
	} else {
		query = `
		SELECT
			c.id, c.provider_id,
			COALESCE(p.display_name, p.catalog_code, '') AS provider_name,
			COALESCE(c.label, '') AS label,
			COALESCE(c.status, 'active') AS status,
			COALESCE(c.availability_state, 'ready') AS availability_state,
			COALESCE(c.health_status, 'unknown') AS health_status,
			COALESCE(c.quota_state, 'ok') AS quota_state,
			c.concurrency_limit,
			c.concurrency_limit_auto,
			COALESCE(c.concurrency_limit, c.concurrency_limit_auto, 5) AS effective_concurrency,
			COALESCE(c.manual_disabled, FALSE) AS manual_disabled,
			COALESCE(c.consecutive_failures, 0) AS consecutive_failures,
			c.availability_recover_at,
			c.state_reason_code,
			c.state_reason_detail,
			c.health_checked_at,
				` + dbpkg.CredentialTotalRequestsReadSQL("c.id") + ` AS total_requests,
			COALESCE(ms.model_total, 0) AS model_total,
			COALESCE(ms.model_available, 0) AS model_available,
				COALESCE(ms.broken_model_count, 0) AS broken_model_count,
				ms.aggregated_success_rate AS aggregated_success_rate,
				%s
			FROM credentials c
		LEFT JOIN providers p ON c.provider_id = p.id
		LEFT JOIN LATERAL (
			SELECT
				COUNT(*) AS model_total,
				COUNT(*) FILTER (WHERE COALESCE(mo.available, TRUE) AND COALESCE(cmb.available, TRUE)) AS model_available,
				COUNT(*) FILTER (WHERE COALESCE(mps.state, 'unknown') = 'broken_confirmed') AS broken_model_count,
				%s
			FROM model_offers mo
			LEFT JOIN credential_model_bindings cmb
				ON cmb.credential_id = mo.credential_id
			   AND cmb.provider_model_id = (SELECT id FROM provider_models pm WHERE (pm.raw_model_name = mo.raw_model_name OR pm.standardized_name = mo.standardized_name) AND pm.provider_id = c.provider_id LIMIT 1)
			LEFT JOIN v_node_probe_state_compat mps
				ON mps.credential_id = mo.credential_id
			   AND (mps.raw_model_name = mo.raw_model_name OR mps.raw_model_name = mo.standardized_name)
			%s
			WHERE mo.credential_id = c.id
		) ms ON true
		WHERE ($1 = 0 OR c.provider_id = $1)
		  AND ($2 = 0 OR c.id = $2)
		  AND c.lifecycle_status != 'retired'
		  AND ($3 = '' OR c.tenant_id = $3)
		ORDER BY c.provider_id, c.id
	`
	}

	modelsSelect := `NULL::json AS models`
	aggregatedSuccessSelect := `MIN(rsr.rate) AS aggregated_success_rate`
	aggregatedSuccessJoin := `CROSS JOIN LATERAL recent_success_rate(c.id, mo.raw_model_name, 50) AS rsr`
	if detailMode {
		aggregatedSuccessSelect = `NULL::double precision AS aggregated_success_rate`
		aggregatedSuccessJoin = ``
		modelsSelect = `COALESCE((
				SELECT json_agg(row_to_json(t))
				FROM (
					SELECT
						mo.raw_model_name,
						COALESCE(mo.available, TRUE) AS offer_available,
						mo.unavailable_reason AS offer_unavailable_reason,
						COALESCE(cmb.available, TRUE) AS binding_available,
						cmb.unavailable_reason AS binding_unavailable_reason,
						COALESCE(mps.state, 'unknown') AS probe_state,
						mps.last_status AS probe_last_status,
						mps.last_attempt_at AS probe_last_attempt_at,
						rsr.rate   AS recent_success_rate,
						COALESCE(rsr.samples, 0) AS recent_samples,
						-- 🆕 2026-06-23: P95 (bg_rollup 优先, live_recent 兜底)
						COALESCE(cmi.p95_latency_ms, live.p95_live) AS p95_latency_ms,
						live.avg_live AS avg_latency_ms,
						CASE
							WHEN cmi.p95_latency_ms IS NOT NULL THEN 'bg_rollup'
							WHEN live.p95_live IS NOT NULL THEN 'live_recent'
							ELSE 'no_data'
						END AS p95_source,
						-- DataSource: live (24h 内被调用过) / declared (从未调用)
						CASE WHEN ch.last_called_at IS NOT NULL THEN 'live' ELSE 'declared' END AS data_source,
						ch.last_called_at AS last_used_at,
						COALESCE(ch.total_calls, 0) AS total_calls
					FROM model_offers mo
					LEFT JOIN credential_model_bindings cmb
						ON cmb.credential_id = mo.credential_id
					   AND cmb.provider_model_id = (SELECT id FROM provider_models pm WHERE pm.raw_model_name = mo.raw_model_name AND pm.provider_id = c.provider_id LIMIT 1)
					LEFT JOIN v_node_probe_state_compat mps
						ON mps.credential_id = mo.credential_id
					   AND mps.raw_model_name = mo.raw_model_name
					-- P95: bg rollup (5min bucket, latest 1) - main hot path
						LEFT JOIN LATERAL (
							SELECT p95_latency_ms, bucket
							FROM credential_model_index_with_current_month
							WHERE credential_id = c.id AND raw_model = mo.raw_model_name
							ORDER BY bucket DESC LIMIT 1
						) cmi ON true
						-- Aggregate the live fallback once per credential instead of once per model.
						LEFT JOIN LATERAL (
							SELECT
								lower(COALESCE(outbound_model, client_model)) AS canonical_raw_name,
								percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)::int AS p95_live,
								AVG(latency_ms)::int AS avg_live
							FROM request_logs_with_current_month
							WHERE credential_id = c.id
							  AND ts > NOW() - INTERVAL '3 hours'
							  AND latency_ms IS NOT NULL
							GROUP BY lower(COALESCE(outbound_model, client_model))
						) live ON live.canonical_raw_name = mo.canonical_raw_name
					-- 🆕 2026-06-23: last_used + total_calls (24h credential_model_call_history).
					-- 184 host system postgres 真实表 schema (2026-06-24 实查, migration 033):
					--   credential_id, raw_model, window_start, total_calls, success_calls,
					--   failed_calls, avg_latency_ms, p95_latency_ms, p99_latency_ms,
					--   error_rate_limit_count, error_quota_count, error_concurrent_count,
					--   error_network_count, error_auth_count, error_other_count,
					--   avg_concurrent, peak_concurrent
					-- 注意:
					--   - 用 raw_model 不用 raw_model_name (列名是 raw_model)
					--   - 1min bucket 聚合表 (window_start + total_calls 直接 SUM)
					--   - hotfix #2 误以为 per-call 表 (用 ts + COUNT(*)), 改回原设计
					LEFT JOIN LATERAL (
						SELECT MAX(window_start) AS last_called_at, SUM(total_calls) AS total_calls
						FROM credential_model_call_history
						WHERE credential_id = c.id
						  AND raw_model = mo.raw_model_name
						  AND window_start > NOW() - INTERVAL '24 hours'
					) ch ON true
					CROSS JOIN LATERAL recent_success_rate(c.id, mo.raw_model_name, 50) AS rsr
					WHERE mo.credential_id = c.id
					ORDER BY COALESCE(rsr.samples, 0) DESC, mo.raw_model_name
				) t
				), '[]'::json) AS models`
	}
	// coreMode has no %s placeholders, so return query directly.
	// For detail/summary modes, use fmt.Sprintf with the three %s placeholders.
	if coreMode {
		return query
	}
	return fmt.Sprintf(query, modelsSelect, aggregatedSuccessSelect, aggregatedSuccessJoin)
}

// monitorSummaryTotalRequestsCanonicalArmSQL 是**参考臂**：total_requests 的
// **canonical 视图形态**（R168 轮之前的生产写法）。
//
// ★ **生产路径不得引用它**（AST 静态门盯着，见
// admin/credential_monitor_sliding_window_canonical_test.go 的同类断言）。
// ★ 它存在的唯一理由是**对拍**：真实库测试用它与生产形态逐值比对，
// ★ 从而证明「改走底表两臂」没有改口径。
//
// # 口径等价性的四条前提（★ 缺一条就不能换）
//
//  1. 视图的 credential_id 列 = `db.SessionFamilyCredentialIDExpr`（逐字相同）
//     ⇒ 谓词逐字相同；
//  2. 视图的 details 腿是 LEFT JOIN，details 唯一键是
//     (tenant_id, request_id, partition_date) ⇒ 同一键最多 1 行
//     ⇒ **LEFT JOIN 不改变行数** ⇒ 计数等价；
//  3. 两臂不重叠（promote 是**移动**不是复制）⇒ UNION ALL 不重复计数；
//  4. 视图 = hot ∪ 母表两臂体（迁移 890 之后无 v1 冻结分支）
//     ⇒ 视图与原生 source 的**行集**相同（★ 2026-10-27 252 生产实测：
//     全列双向 EXCEPT ALL 差集 0）。
//
// # 为什么原写法在生产上不可用（★ 252 实测，2026-10-27）
//
//	SELECT COUNT(*) FROM request_logs_with_current_month rl WHERE rl.credential_id = 21
//	⇒ Execution Time 14,728.010 ms（★ 单个凭据！）
//	⇒ ★ × 74 个凭据 ⇒ ★★ 整个端点 ≈ 18 分钟 ⇒ ★★ 触发角色级 statement_timeout
//
// ★★ 而两版的 plan **cost 逐字相同**（cost=41.94..441.93 rows=391）
// ⇒ ⇒ **plan cost 里没有「物化宽度」** ⇒ ⇒ 视图形态把 118 列（3083 B/行）
// ⇒ ⇒ 扛到了 heap scan 上 ⇒ ⇒ 「EXPLAIN 一样」不蕴含「代价一样」。
// # ★★ 毒丸标记：★ 参考臂的产物带一个唯一注释标记，
// ★ 而生产 SQL 里**不得出现**它。
// ★★ 为什么需要它（★ 真仓变异臂 M5 抓出来的洞）：
// ★★ AST 静态门只看 **Go 表达式**（CallExpr）⇒ ★★ 而参考臂被拼进
// ★★ **SQL 字符串字面量**时，AST 根本看不见那个调用
// ★★ ⇒ ⇒ 「AST 门 + 视图文本门」都可能被绕过
// ★★ ⇒ ⇒ **必须有第三个判据：产物标记**（★ 与「哨兵字符串」同族）。
const monitorSummaryTotalRequestsCanonicalArmMarker = "/*r168-canonical-arm*/"

func monitorSummaryTotalRequestsCanonicalArmSQL() string {
	return monitorSummaryTotalRequestsCanonicalArmMarker +
		`COALESCE((SELECT COUNT(*) FROM request_logs_with_current_month rl WHERE rl.credential_id = c.id), 0)`
}

// runMonitorSummary executes buildMonitorSummarySQL on db and returns the
// parsed summaries. rows.Err() surfaces as a wrapped error so the handler
// can map it to a 5xx (audit guarantee: incomplete payloads never reach the
// UI). Scan failures are logged and the partial row is dropped, matching
// the previous handler semantics.
//
// pgxQueryer-parameterized so admin tests can drive this against a pgxmock
// pool without exporting the *pgxpool.Pool-typed h.db field.
func runMonitorSummary(ctx context.Context, db pgxQueryer, p monitorSummarySQLParams) (startedAt time.Time, summaries []CredentialMonitorSummary, err error) {
	startedAt = time.Now()
	coreMode := p.Mode == "core"
	detailMode := p.CredentialID > 0 && !coreMode

	rows, err := db.Query(ctx, buildMonitorSummarySQL(p), p.ProviderID, p.CredentialID, p.TenantID)
	if err != nil {
		return startedAt, nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	summaries = make([]CredentialMonitorSummary, 0)
	scanFailures := 0
	for rows.Next() {
		var s CredentialMonitorSummary
		var recoverAt, checkedAt *time.Time
		var successRate sql.NullFloat64
		var modelsJSON []byte
		if scanErr := rows.Scan(
			&s.ID, &s.ProviderID, &s.ProviderName, &s.Label,
			&s.Status, &s.AvailabilityState, &s.HealthStatus, &s.QuotaState,
			&s.ConcurrencyLimit, &s.ConcurrencyLimitAuto, &s.EffectiveConcurrency,
			&s.ManualDisabled, &s.ConsecutiveFailures,
			&recoverAt, &s.StateReasonCode, &s.StateReasonDetail,
			&checkedAt, &s.TotalRequests, &s.ModelTotal, &s.ModelAvailable, &s.BrokenModelCount, &successRate, &modelsJSON,
		); scanErr != nil {
			scanFailures++
			slog.Warn("monitor summary scan failed",
				"credential_id", p.CredentialID, "provider_id", p.ProviderID, "error", scanErr.Error())
			continue
		}

		if recoverAt != nil {
			t := recoverAt.Format(time.RFC3339)
			s.AvailabilityRecoverAt = &t
		}
		if checkedAt != nil {
			t := checkedAt.Format(time.RFC3339)
			s.HealthCheckedAt = &t
		}
		if successRate.Valid {
			r := successRate.Float64
			s.AggregatedSuccessRate = &r
		}

		state := deriveCredentialDisplayState(credentialStateInput{
			Status:          s.Status,
			LifecycleStatus: "active", // monitor SQL does not select lifecycle_status; status/manual gates remain authoritative here.
			Availability:    s.AvailabilityState,
			QuotaState:      s.QuotaState,
			HealthStatus:    s.HealthStatus,
			ManualDisabled:  s.ManualDisabled,
		})
		s.EffectiveState = string(state.State)
		s.EffectiveReason = state.Reason

		if detailMode || coreMode {
			models := make([]CredentialModelStatus, 0)

			// "null" 与坏 JSON 都不动 dst（空切片保持）；probe 列表完整性同 R67。
			jsoncol.Decode("admin.credentialMonitor.runMonitorSummary/models", modelsJSON, &models)
			s.Models = models
			for i := range models {
				ms := &models[i]
				ms.EffectiveState = deriveModelEffectiveState(ms, s.ManualDisabled)
				ms.ModelDisabledReason = humanizeDisabledReason(ms)
				if ms.RecentSuccessRate != nil && (s.AggregatedSuccessRate == nil || *ms.RecentSuccessRate < *s.AggregatedSuccessRate) {
					rate := *ms.RecentSuccessRate
					s.AggregatedSuccessRate = &rate
				}
			}
		}

		summaries = append(summaries, s)
	}
	if rows.Err() != nil {
		slog.Error("monitor summary rows iteration failed",
			"credential_id", p.CredentialID, "provider_id", p.ProviderID, "scan_failures", scanFailures, "error", rows.Err().Error())
		return startedAt, summaries, fmt.Errorf("rows iteration failed: %w", rows.Err())
	}
	if scanFailures > 0 {
		slog.Warn("monitor summary scan failures observed",
			"credential_id", p.CredentialID, "provider_id", p.ProviderID, "scan_failures", scanFailures)
	}
	return startedAt, summaries, nil
}

// WindowStats aggregates recent sliding window data.
type WindowStats struct {
	Total       int            `json:"total"`
	Success     int            `json:"success"`
	Failed      int            `json:"failed"`
	FailureRate float64        `json:"failure_rate"`
	ErrorKinds  map[string]int `json:"error_kinds"`
	SampleModel string         `json:"sample_model,omitempty"`
}

// handleMonitorSummary returns all credentials with their monitoring state.
// GET /api/credentials/monitor-summary?provider_id=X&credential_id=Y[&mode=core]
//
// 2026-06-22: rewritten to return a per-(credential, model) breakdown in the
// `models` array instead of the single most-common-model `recent_window_stats`.
// One SQL query carries both the credential rows and their models[] (via
// json_agg over a LATERAL recent_success_rate join), so there is no N+1.
// A 30s in-memory cache (same pattern as loadCandidatesDB) keeps the page
// refresh cheap.
//
// 2026-08-19: added mode=core for the dashboard settings/maintenance path —
// skips _request_logs/percentile_cont joins so a tab-open doesn't refetch the
// entire history. The default (mode absent or mode=detail) keeps the previous
// contract. SQL building + row scanning live in buildMonitorSummarySQL /
// runMonitorSummary so a pgxmock pool can drive them without exporting
// h.db as a public field.
func (m *CredentialMonitorHandlers) handleMonitorSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 12h-audit 20261017: role gate. Registered under AdminMiddleware (any
	// authenticated user), but the summary SQL filter is `($3 = '' OR
	// c.tenant_id = $3)` and TenantID only gets populated for tenant_admin
	// (below) — a role=user caller passes "" through and sees every tenant's
	// credential inventory. Same hole audit #154 closed on model-history;
	// restrict to super_admin / admin_key / tenant_admin.
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	// 2026-08-07: tenant_admin must only see their own credentials.
	// Without this filter, the WHERE clause exposes every tenant's
	// provider/credential names + IDs to anyone calling the endpoint.
	// We pass an additional placeholder ($3) only for tenant_admin; the
	// super_admin path keeps the original 2-arg form. The recent_success_rate
	// LATERAL function is keyed by credential_id (which is already tenant-
	// scoped by virtue of being a row in `credentials`), so it does not
	// leak across tenants.
	params := monitorSummarySQLParams{
		ProviderID:   queryInt(r, "provider_id", 0),
		CredentialID: queryInt(r, "credential_id", 0),
		Mode:         strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode"))),
	}
	if IsTenantAdmin(r) {
		params.TenantID = GetTenantID(r)
	}

	// 30s cache: the page auto-refreshes every 10-60s and the per-model
	// LATERAL success-rate join is the heaviest part. Cache key includes the
	// caller's tenant scope so concurrent super_admin and tenant_admin
	// callers do not share a cached payload that leaks cross-tenant rows.
	cacheKey := monitorSummaryCacheKey(params)

	for {
		if cached, created, expires, ok := monitorSummaryCache.get(cacheKey); ok {
			cached["meta"] = monitorSummaryMeta(created, expires, true, 0)
			respPkg.WriteJSON(w, http.StatusOK, cached)
			return
		}
		flight, leader := monitorSummaryCache.begin(cacheKey)
		if leader {
			defer monitorSummaryCache.finish(cacheKey)
			break
		}
		select {
		case <-flight:
		case <-ctx.Done():
			respPkg.WriteJSONError(w, http.StatusGatewayTimeout, "monitor summary timed out waiting for refresh", nil)
			return
		}
	}

	// ⚠️ 2026-10-20：补 nil-db 判空。本 handler 原先是本组**唯一**没有这道门的
	// （promote/demote/set-concurrency/model-toggle/decisions/manual-disabled/
	//  sliding-window 等 9 个兄弟 handler 都有）—— m.h.db 为 nil 时
	// runMonitorSummary 会拿 nil querier 去 Query，直接 nil pointer panic。
	// 生产上 h.db 恒接线，所以这不是线上事故，是**一致性缺口**：
	// 同一个 handler 家族对「DB 没接」给出 9 种 503 + 1 种 panic。
	//
	// ⚠ 判的是**实际 querier**（summaryQuerier），不是 m.h.db：
	//   summaryDB 是测试注入点（见 credential_monitor_server_duration_test.go），
	//   只看 m.h.db 会把「注入了 mock db」的测试误判成「没接 DB」。
	//
	// 位置遵循本组既定口径（2026-10-19 写侧角色门轮）：
	//   ① 在**角色门之后** ⇒ 未授权者得 403 而不是 503
	//      （503 会泄露「DB 是否已配置」）；
	//   ② 在**首次真正访问 db 之前**、且在缓存命中之后
	//      ⇒ 缓存命中时不需要 DB，不该被 nil-db 拦下。
	if m == nil || m.h == nil || (m.summaryDB == nil && m.h.db == nil) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	// ⚠️ 2026-10-05 修正：原来写的是 `queryStart.Sub(startedAt)` —— 那是
	// 「查询开始时刻 − handler 开始时刻」，两个都是**起点**，相减恒为 0 或负数。
	// 它本来要报的是「这条 SQL 跑了多久」，而那个字段的唯一用途就是让人看见
	// 「查询花了 15s」（web/src/components/credential-monitor/helpers.ts:65
	// 直接把它渲染成「服务端 {n}ms」）。实测线上冷查询 5.59–12.13s，
	// 响应里的 server_duration_ms 却一直是 0 —— 排查这个超时时它是瞎的。
	// 正确算法是「从查询开跑到现在过了多久」。
	queryStart, summaries, qerr := runMonitorSummary(ctx, m.summaryQuerier(), params)
	if qerr != nil {
		writeInternalErr(w, "internal error (see server logs)", qerr)
		return
	}

	resp := map[string]any{
		"credentials": summaries,
		"count":       len(summaries),
	}
	generatedAt := time.Now()
	expiresAt := generatedAt.Add(monitorSummaryCache.ttl)
	resp["meta"] = monitorSummaryMeta(generatedAt, expiresAt, false, time.Since(queryStart))
	monitorSummaryCache.set(cacheKey, resp, generatedAt)
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleSlidingWindow returns raw sliding window data for a credential.
// GET /api/credentials/sliding-window?credential_id=X&model=Y&minutes=60&limit=50
//
// 2026-06-22: Redis is not configured on every environment, so when the
// recorder is unavailable (or returns no data) we fall back to a direct
// session-turn query. The response carries `source` ("redis" or
// "session_turns") so the UI can show where the data came from.
//
// ★ 2026-10-24（v1 → session_turns 替换轮）：回退腿早已改读会话族
//
//	（短窗 session_turns_hot / 长窗 canonical 视图），而 `source` 的值却还
//	写着 "_request_logs" ⇒ 运营从响应里读到的是一个**不存在的表名**。
//	⇒ 值改成 "session_turns"（与实际读面一致）。
//
// 2026-10-16 audit #153: tenant isolation. Per-call detail is sensitive — any
// caller with a valid credential_id would otherwise read every other tenant's
// call timeline. tenant_admin is scoped to its own tenant_id; super_admin /
// admin_key keep the unfiltered (cross-tenant) view. The Redis recorder has
// no tenant tag on its entries, so for tenant_admin callers we force the
// session-turn fallback which carries the tenant_id filter.
func (m *CredentialMonitorHandlers) handleSlidingWindow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 12h-audit 20261017: role gate. The #153 fix scoped tenant_admin via a
	// tenant_id filter but left role=user on the "" (see-all) path — and the
	// Redis fast path below (`!isTenantAdmin`) has no tenant tag at all, so
	// any authenticated user could read every tenant's per-call timeline for
	// any credential_id. Same standard audit #154 applied to model-history;
	// restrict to super_admin / admin_key / tenant_admin.
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}

	// Lazy init recorder if redis is available
	if m.recorder == nil && m.redisClient != nil {
		m.recorder = credentialhealth.NewRecorder(m.redisClient, 2*time.Hour, 100)
	}

	credentialID := queryInt(r, "credential_id", 0)
	model := queryString(r, "model")
	minutes := queryInt(r, "minutes", 60)
	limit := queryInt(r, "limit", 50) // default 50, show most recent 50 entries

	if credentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	if model == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "model required", nil)
		return
	}
	if limit < 1 || limit > 500 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "limit must be 1-500", nil)
		return
	}

	// Tenant scope (audit #153): tenant_admin → own tenant, others → "" (see all).
	tenantID := ""
	if IsTenantAdmin(r) {
		tenantID = GetTenantID(r)
	}
	isTenantAdmin := IsTenantAdmin(r)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// ── Primary: Redis recorder (per-call granularity) ──────────────────
	source := "redis"
	// Initialize as a non-nil slice so the JSON response serializes to [] (not
	// null) when there are no entries — otherwise the frontend's
	// windowEntries.length throws "Cannot read properties of null".
	entries := make([]credentialhealth.CallEntry, 0)
	if !isTenantAdmin && m.recorder != nil && m.recorder.Enabled() {
		since := time.Now().Add(-time.Duration(minutes) * time.Minute)
		entries, _ = m.recorder.GetRecent(ctx, credentialID, model, since)
	}

	// ── Fallback: session_turns (when Redis is down or empty, or when we
	// skipped the Redis path for tenant isolation) ───────────────────────
	//
	// ★ 2026-10-24：读面早已是会话族（短窗 session_turns_hot / 长窗
	//   canonical 视图），值写 "_request_logs" 会让运营读到一个不存在的表名。
	if len(entries) == 0 {
		source = "session_turns"
		if m.h == nil || m.h.db == nil {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
			return
		}
		rlEntries, err := m.slidingWindowFromRequestLogs(ctx, credentialID, model, minutes, limit, tenantID)
		if err != nil {
			writeInternalErr(w, "failed to get window", err)
			return
		}
		entries = rlEntries
	}

	// Guard against nil (Redis GetRecent + the fallback both return nil when
	// empty). A nil slice serializes to JSON null, which crashes the frontend
	// (windowEntries.length). Force a non-nil empty slice.
	if entries == nil {
		entries = make([]credentialhealth.CallEntry, 0)
	}

	// Limit to requested count (entries are already newest-first from Redis)
	if len(entries) > limit {
		entries = entries[:limit]
	}

	stats := credentialhealth.ComputeStats(entries)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"credential_id":  credentialID,
		"model":          model,
		"window_minutes": minutes,
		"limit":          limit,
		"source":         source,
		"total_returned": len(entries),
		"entries":        entries,
		"stats": map[string]any{
			"total":        stats.Total,
			"success":      stats.Success,
			"failed":       stats.Failed,
			"failure_rate": stats.FailureRate,
			"error_kinds":  stats.ErrorKinds,
		},
	})
}

// slidingWindowHotMaxMinutes 划分抽屉回退查询的两条路径：
// ≤ 120 分钟走 hot 窗快路径（session_turns_hot，252 实测 0.6ms vs
// canonical 视图 med 1.27s，~2,000×）；更长窗口保留
// canonical 视图慢路径（视图三臂含全分区反连接，语义全域正确）。
// 上界依据：hot 保留名义 8h（promote retention），水位滞后实测 ~12h
// （R16 fact 85），120min 对最坏滞后仍有 4× 边际；batch 端点上限
// 1440min，超过阈值的窗口必须走视图，否则会静默截断历史。
const slidingWindowHotMaxMinutes = 120

// slidingWindowQuery 构造凭据监控抽屉的会话族回退查询（长窗路径，
// > slidingWindowHotMaxMinutes 时使用）。2026-09-21 提取为函数：
// 真库回归测试（sliding_window_realdb_test.go）复用同一文本，防测试与
// 生产 SQL 漂移——bg/feature_stats_worker.go featureDistributionQuery
// 同款。视图 request_logs_with_current_month 冻结不可改投影（R37 定案），
// 729 迁移以 (CASE credential, ts DESC) 表达式索引伺服其 session_turns
// 分支的长窗分支。
//
// 2026-10-11 252 审计第 32 轮：该查询在窗口内时改走
// slidingWindowHotQuery —— batch 端点（8 worker × 100 pairs）对空 pair
// 的 Redis miss 全部落到本查询，canonical 视图的反连接结构阻断 LIMIT
// 下推（R8 fact 43 同款），252 实测单次 med 1.27s、事故期 ×3,283/h，
// 观测负载反过来放大了宿主 OOM 事故。热路径语义在窗口内与视图精确
// 等价（对拍 EXCEPT 双向差集 0）：窗口 ≤ hot 保留期时，与 request 行
// 同生的 turn 必在 session_turns_hot，故分区臂与 _request_logs 的
// session_turns（全分区）反连接可安全省略。
//
// ★★ 2026-10-27（R167）：**长窗路径也改走底表两臂**，不再读 canonical 视图。
//
// 为什么（★ 三个独立事实，每条都有读数）：
//
//	① 视图是「列膨胀 + 三层包装」的复合体：118 列全物化（本地 EXPLAIN 实读
//	   width=3061）⇒ 每行多搬 ~4.8 倍数据；外面还套着 Subquery Scan →
//	   Result → Append 三层包装（视图 UNION ALL 两臂，每臂再各自包一层）。
//	   ⇒ 同一张库上「视图形态 vs 底表两臂形态」的 **plan 形状与 cost 完全相同**
//	   （本地实测两版都是 cost=150.80..150.80，Index Cond 也逐字相同），
//	   ⇒ ⇒ **差距不来自执行计划，只来自物化宽度与包装层**。
//	② 这个差距在大表上是数量级的：仓内已有实测记录（admin/data_lifecycle.go
//	   的 dataLifecycleCanonicalSourceSQL 头注）——252 生产
//	   `SELECT COUNT(*) FROM request_logs_with_current_month` **>60s 跑不完**，
//	   而同口径的 canonical 源只要 **7.26s**（≈8 倍）。
//	③ 本仓已有同款改造的现成先例：dataLifecycleCanonicalSourceSQL 就是
//	   「视图 → 底表两臂（hot UNION ALL 母表）」的等价源，仓内注释明写
//	   「这不是『换个便宜表』，是**逐条核对过视图语义**的结果」。
//	   ⇒ ⇒ 本函数走的是**仓内既有约定**，不是新发明。
//	   ★★ 更直接的同族先例（同一类症状、同一类修法、同一批读数）：
//	   db/request_logs_view_schema.go 的 SessionFamilyTurnsSourceSQL 头注
//	   （2026-10-24）——「视图 ≡ hot ∪ 父表」的结构性论证 + 252 实测
//	   hot ∩ 父表 = 0 行 + 「视图 44,564 ms ⇒ 两腿 2,048/2,814 ms」的 A/B。
//	   本函数沿用同一套论证与同一套等价性前提（promote 是**移动**，不是复制）。
//
// 语义等价（四条，逐条可证）：
//
//	① credential_id：视图输出列 = CASE WHEN t.credential_id ~ '^[0-9]+$'
//	   THEN t.credential_id::bigint END ⇒ 内层逐字投影同款。
//	   ★ 729 迁移建的 (CASE credential, ts DESC) 表达式索引伺服这个谓词。
//	   ★★ 索引表达式匹配是**语义等价**比较（PG 用 equal()），不是字面比较：
//	   实测查询侧「CASE … THEN …::bigint END」（无 ELSE、无 ::text）能命中
//	   索引侧「CASE … ELSE NULL::bigint END」（带 ELSE、显式 ::text）。
//	   ⇒ 但**函数包裹**（如 COALESCE(title,'') vs 裸 title）确实不等价 ⇒
//	   仓内 909 那个 40.4s 的教训仍然成立，别把「逐字」当成「必须逐字符」。
//	② outbound_model / client_model：视图 = t.model / d.client_model ⇒ 同款。
//	③ tenant_id：视图 = t.tenant_id::text（varchar→text）；本查询内层投影
//	   t.tenant_id（原生 varchar）⇒ 值相等，UNION ALL 两臂同类型 ✔
//	   （热臂也是 varchar，两臂必须同类型，否则解析期直接炸）。
//	④ 两臂不重叠：视图 = hot ∪ 母表分区，而 hot 保留期内的数据不在母表
//	   里（promote 才把 hot 搬进母表并排空 hot）⇒ UNION ALL 不重复计数。
//	   实测：本地 hot∩cold = 0；252 生产 hot(11345)∩cold = 0。
//
// 实测对拍（本地真实库，EXCEPT 双向差集）：
//
//	全列全量：视图 2722 行 vs 底表 2722 行，view−base = 0、base−view = 0
//	按 credential 分组（5 组 vs 5 组）：双向差集 0
//	按 tenant 分组：双向差集 0
//
// ★ 为什么保留 slidingWindowCanonicalQuery（视图版）：它是**对拍参考臂**。
// 生产路径一旦改写，就再没有别的东西能证明「新写法和视图语义一致」了；
// 仓内 dataLifecycleCanonicalSourceSQL 的头注明写「第一版我按『视图 = v1
// 减去与 session_turns 重复的部分』去写，数字错了近 4 倍」⇒ 等价必须靠
// 逐条对拍坐实，不能靠推理。生产代码不得引用它。
func slidingWindowQuery() string {
	return `
		SELECT COALESCE(request_id, ''), EXTRACT(EPOCH FROM ts)::bigint * 1000,
		       success, COALESCE(latency_ms, 0), COALESCE(error_kind, '')
		FROM (
		    SELECT t.request_id, t.ts, t.success, t.latency_ms, t.error_kind,
		           t.model AS outbound_model, d.client_model,
		           t.tenant_id AS tenant_id,
		           CASE WHEN t.credential_id ~ '^[0-9]+$' THEN t.credential_id::bigint END AS credential_id
		    FROM session_turns_hot t
		    LEFT JOIN session_turn_details_hot d
		      ON d.tenant_id::text = t.tenant_id::text
		     AND d.request_id = t.request_id
		     AND d.partition_date = t.partition_date
		    UNION ALL
		    SELECT t.request_id, t.ts, t.success, t.latency_ms, t.error_kind,
		           t.model AS outbound_model, d.client_model,
		           t.tenant_id AS tenant_id,
		           CASE WHEN t.credential_id ~ '^[0-9]+$' THEN t.credential_id::bigint END AS credential_id
		    FROM session_turns t
		    LEFT JOIN session_turn_details d
		      ON d.tenant_id::text = t.tenant_id::text
		     AND d.request_id = t.request_id
		     AND d.partition_date = t.partition_date
		) cand
		WHERE credential_id = $1
		  -- case-insensitive: 会话腿的 outbound_model can differ in case
		  -- from model_offers.raw_model_name (e.g. "MiniMax-M3" vs "minimax-m3"),
		  -- so a plain = misses most rows.
		  AND lower(COALESCE(outbound_model, client_model)) = lower($2)
		  AND ts > NOW() - make_interval(mins => $3::int)
		  -- 2026-10-16 audit #153: tenant isolation. Empty $5 (super_admin /
		  -- admin_key / unauth probe) means "see all tenants"; otherwise the
		  -- view's tenant_id must match. Without this any caller holding a
		  -- valid credential_id would read every other tenant's call timeline.
		  AND ($5 = '' OR tenant_id = $5)
		ORDER BY ts DESC
		LIMIT $4
	`
}

// slidingWindowCanonicalQuery 返回 canonical 视图版的抽屉回退查询。
//
// ⚠ **仅供对拍参考臂使用，生产路径不得引用。** 生产路径用 slidingWindowQuery
// （底表两臂）。本函数存在的唯一理由是：当生产路径改写成底表两臂后，
// 再没有别的东西能证明「新写法和视图语义一致」——仓内
// dataLifecycleCanonicalSourceSQL 的头注记载过「按推理写视图等价源，数字错了
// 近 4 倍」的教训 ⇒ 等价只能靠 EXCEPT 双向差集坐实。
//
// 视图 request_logs_with_current_month 的投影冻结不可改（R37 定案），本函数
// 读它不改它。
func slidingWindowCanonicalQuery() string {
	return `
		SELECT COALESCE(request_id, ''), EXTRACT(EPOCH FROM ts)::bigint * 1000,
		       success, COALESCE(latency_ms, 0), COALESCE(error_kind, '')
		FROM request_logs_with_current_month
		WHERE credential_id = $1
		  -- case-insensitive: 会话腿的 outbound_model can differ in case
		  -- from model_offers.raw_model_name (e.g. "MiniMax-M3" vs "minimax-m3"),
		  -- so a plain = misses most rows.
		  AND lower(COALESCE(outbound_model, client_model)) = lower($2)
		AND ts > NOW() - make_interval(mins => $3::int)
		  -- 2026-10-16 audit #153: tenant isolation. Empty $5 (super_admin /
		  -- admin_key / unauth probe) means "see all tenants"; otherwise the
		  -- view's tenant_id must match. Without this any caller holding a
		  -- valid credential_id would read every other tenant's call timeline.
		  AND ($5 = '' OR tenant_id = $5)
		ORDER BY ts DESC
		LIMIT $4
	`
}

// slidingWindowHotQuery 构造抽屉回退的 hot 窗快路径查询（窗口 ≤
// slidingWindowHotMaxMinutes）。与 canonical 视图的窗内等价性论证见
// slidingWindowQuery 头注（四条前提 + 本地全量对拍读数）；列投影与
// slidingWindowCanonicalQuery（视图版对拍参考臂）逐列一致，扫描面：
//   - session_turns_hot 臂：idx_session_turns_hot_credential_ts
//     ((CASE credential)::bigint, ts) 表达式索引伺服 credential+窗过滤。
//
// 2026-10-20（迁移 890，v1 族整体退役）：原来的第二条臂（v1 hot 表 +
// 对会话腿的反连接）删除。反连接的对象已不存在，留着就是 42P01；
// 而两条臂之间本来就不重叠（promote 把 hot 搬进母表、hot 被排空）。
// ⇒ 现在只剩一条臂，外层 UNION ALL 的「两臂列序必须逐位一致」约束随之
// 变成「一条臂的列序必须与 canonical 视图一致」。
//
// 252 真库实测（2026-10-11，退役前的两臂形态）：EXPLAIN ANALYZE 0.644ms，
// 全臂索引条件下推，无排序溢出；对拍 canonical 视图 EXCEPT 双向差集 0。
func slidingWindowHotQuery() string {
	return `
		SELECT COALESCE(request_id, ''), EXTRACT(EPOCH FROM ts)::bigint * 1000,
		       success, COALESCE(latency_ms, 0), COALESCE(error_kind, '')
		FROM (
		    SELECT t.request_id, t.ts, t.success, t.latency_ms, t.error_kind,
		           t.model AS outbound_model, d.client_model,
		           t.tenant_id AS tenant_id,
		           CASE WHEN t.credential_id ~ '^[0-9]+$' THEN t.credential_id::bigint END AS credential_id
		    FROM session_turns_hot t
		    LEFT JOIN session_turn_details_hot d
		      ON d.tenant_id::text = t.tenant_id::text
		     AND d.request_id = t.request_id
		     AND d.partition_date = t.partition_date
		) cand
		WHERE credential_id = $1
		  -- 与视图路径同款大小写折叠：outbound_model 与 model_offers 大小写
		  -- 可能不一致（"MiniMax-M3" vs "minimax-m3"）。
		  AND lower(COALESCE(outbound_model, client_model)) = lower($2)
		  AND ts > NOW() - make_interval(mins => $3::int)
		  -- 2026-10-16 audit #153: tenant isolation. Empty $5 (super_admin /
		  -- admin_key) means "see all tenants"; otherwise the hot 表的
		  -- tenant_id 必须匹配。两臂 SELECT 必须显式投影 tenant_id（hot
		  -- 表原生列名同名，UNION ALL 要求两臂列结构一致才能在外层 WHERE
		  -- 引用 cand.tenant_id）。
		  AND ($5 = '' OR tenant_id = $5)
		ORDER BY ts DESC
		LIMIT $4
	`
}

// slidingWindowFromRequestLogs builds CallEntry timeline data directly from
// the session-turn family. Used when the Redis recorder is unavailable or
// returns no entries.
//
// ★ 2026-10-24：函数名保留（改名会动到调用点与既有夹具），但它读的是会话族
//
//	——短窗 session_turns_hot、长窗 canonical 视图（两臂体）。 Window-gated: ≤ slidingWindowHotMaxMinutes reads the
//
// hot dual-write tables (index descent, ~sub-ms); longer windows read the
// canonical view (slidingWindowQuery, 729-serviced) which sees full history.
//
// ★★ 2026-10-27（R167）订正：**长窗不再读 canonical 视图**。长窗（>120min）
// 现在走 slidingWindowQuery 的**底表两臂**（hot ∪ 母表分区），与短窗同源、
// 只是多一条冷表臂 ⇒ 语义不变（两臂不重叠 ⇒ UNION ALL 不重复计数），
// 而避开了视图逐行计算 118 列投影的代价（252 实测：视图 count 130.0s vs
// 底表两臂 40.1s）。canonical 视图版保留为 slidingWindowCanonicalQuery，
// 仅作对拍参考臂，生产路径不引用它。
//
// 2026-10-16 audit #153: tenantID is the caller's tenant scope ("" for
// super_admin / admin_key — see all; non-empty for tenant_admin — own only).
// threading tenantID into $5 of the SQL is the load-bearing defence: any
// caller holding a valid credential_id would otherwise read every other
// tenant's per-call detail.
func (m *CredentialMonitorHandlers) slidingWindowFromRequestLogs(ctx context.Context, credentialID int, model string, minutes, limit int, tenantID string) ([]credentialhealth.CallEntry, error) {
	q := slidingWindowQuery()
	if minutes <= slidingWindowHotMaxMinutes {
		q = slidingWindowHotQuery()
	}
	rows, err := m.h.db.Query(ctx, q, credentialID, model, minutes, limit, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Non-nil so the caller (and the JSON response) gets [] rather than null.
	out := make([]credentialhealth.CallEntry, 0)
	scanFailures := 0
	for rows.Next() {
		var e credentialhealth.CallEntry
		var ok bool
		var errKind string
		if scanErr := rows.Scan(&e.RequestID, &e.Timestamp, &ok, &e.LatencyMs, &errKind); scanErr != nil {
			scanFailures++
			slog.Warn("sliding window scan failed",
				"credential_id", credentialID, "error", scanErr.Error())
			continue
		}
		e.Success = ok
		if !ok && errKind != "" {
			e.ErrorKind = errKind
		}
		out = append(out, e)
	}
	// rows.Next() returning false on a mid-iteration connection abort is
	// indistinguishable from normal completion; without this the caller would
	// render a silently truncated timeline (and Redis-recorder-unavailable is
	// exactly when a flapping connection is likely).
	if rows.Err() != nil {
		slog.Error("sliding window rows iteration failed",
			"credential_id", credentialID, "scan_failures", scanFailures, "error", rows.Err().Error())
		return out, fmt.Errorf("rows iteration failed: %w", rows.Err())
	}
	return out, nil
}

// handlePromote manually promotes a credential (force recover).
// POST /api/credentials/promote
// Body: {"credential_id": 123, "reason": "手动恢复"}
func (m *CredentialMonitorHandlers) handlePromote(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 2026-10-19 写侧角色门（补 audit #153/#154 读侧同族的**写侧**缺口）：
	// 本组路由注册在 AdminMiddleware 之下（admin/auth.go:86），该中间件
	// **只认证不检 role**；而 promote/demote/set-concurrency/model-toggle 的
	// UPDATE 不带租户过滤 ⇒ 任意已认证用户可跨租户改写凭据状态。
	// 按两条收口，与读侧（admin/credential_monitor.go:634 等）同标准：
	//   ① 管理员下限：super_admin / admin_key / tenant_admin，挡 role=user；
	//   ② 写操作需 super_admin（admin/context.go:79 的既定约定：tenant_admin 只读）。
	// 顺序：**角色门在 nil-db 检查之前** —— 未授权者应得 403 而不是 503
	// （503 会泄露「DB 是否已配置」，与读侧 role gate 判据同一条口径）。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var req struct {
		CredentialID int    `json:"credential_id"`
		Reason       string `json:"reason"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}

	if req.CredentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Force recover: set availability_state = 'ready', clear recover_at
	if m == nil || m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	_, err := m.h.db.Exec(ctx, `
		UPDATE credentials
		SET availability_state = 'ready',
		    availability_recover_at = NULL,
		    state_reason_code = NULL,
		    state_reason_detail = $1,
		    state_updated_at = NOW()
		WHERE id = $2
	`, "manual_promote: "+req.Reason, req.CredentialID)

	if err != nil {
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	m.h.auditLog("admin", "credential.promote", "credential", req.CredentialID, map[string]any{
		"reason": req.Reason,
	})
	monitorSummaryCache.invalidateCredential(req.CredentialID)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "credential promoted",
	})
}

// handleDemote manually demotes a credential (set cooling + auto-recover).
// POST /api/credentials/demote
// Body: {"credential_id": 123, "reason": "手动降级", "recover_after_hours": 2}
func (m *CredentialMonitorHandlers) handleDemote(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 2026-10-19 写侧角色门（补 audit #153/#154 读侧同族的**写侧**缺口）：
	// 本组路由注册在 AdminMiddleware 之下（admin/auth.go:86），该中间件
	// **只认证不检 role**；而 promote/demote/set-concurrency/model-toggle 的
	// UPDATE 不带租户过滤 ⇒ 任意已认证用户可跨租户改写凭据状态。
	// 按两条收口，与读侧（admin/credential_monitor.go:634 等）同标准：
	//   ① 管理员下限：super_admin / admin_key / tenant_admin，挡 role=user；
	//   ② 写操作需 super_admin（admin/context.go:79 的既定约定：tenant_admin 只读）。
	// 顺序：**角色门在 nil-db 检查之前** —— 未授权者应得 403 而不是 503
	// （503 会泄露「DB 是否已配置」，与读侧 role gate 判据同一条口径）。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var req struct {
		CredentialID      int     `json:"credential_id"`
		Reason            string  `json:"reason"`
		RecoverAfterHours float64 `json:"recover_after_hours"` // default 2
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}

	if req.CredentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	if req.RecoverAfterHours == 0 {
		req.RecoverAfterHours = 2
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	recoverAt := time.Now().Add(time.Duration(req.RecoverAfterHours * float64(time.Hour)))

	if m == nil || m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	_, err := m.h.db.Exec(ctx, `
		UPDATE credentials
		SET availability_state = 'cooling',
		    availability_recover_at = $1,
		    state_reason_code = 'manual_demote',
		    state_reason_detail = $2,
		    state_updated_at = NOW()
		WHERE id = $3
	`, recoverAt, req.Reason, req.CredentialID)

	if err != nil {
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	m.h.auditLog("admin", "credential.demote", "credential", req.CredentialID, map[string]any{
		"reason":              req.Reason,
		"recover_after_hours": req.RecoverAfterHours,
		"recover_at":          recoverAt.Format(time.RFC3339),
	})
	monitorSummaryCache.invalidateCredential(req.CredentialID)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"message":    "credential demoted",
		"recover_at": recoverAt.Format(time.RFC3339),
	})
}

// handleSetConcurrencyAuto manually sets concurrency_limit_auto.
// POST /api/credentials/set-concurrency-auto
// Body: {"credential_id": 123, "concurrency_limit_auto": 10, "reason": "手动调整"}
func (m *CredentialMonitorHandlers) handleSetConcurrencyAuto(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 2026-10-19 写侧角色门（补 audit #153/#154 读侧同族的**写侧**缺口）：
	// 本组路由注册在 AdminMiddleware 之下（admin/auth.go:86），该中间件
	// **只认证不检 role**；而 promote/demote/set-concurrency/model-toggle 的
	// UPDATE 不带租户过滤 ⇒ 任意已认证用户可跨租户改写凭据状态。
	// 按两条收口，与读侧（admin/credential_monitor.go:634 等）同标准：
	//   ① 管理员下限：super_admin / admin_key / tenant_admin，挡 role=user；
	//   ② 写操作需 super_admin（admin/context.go:79 的既定约定：tenant_admin 只读）。
	// 顺序：**角色门在 nil-db 检查之前** —— 未授权者应得 403 而不是 503
	// （503 会泄露「DB 是否已配置」，与读侧 role gate 判据同一条口径）。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var req struct {
		CredentialID         int    `json:"credential_id"`
		ConcurrencyLimitAuto int    `json:"concurrency_limit_auto"`
		Reason               string `json:"reason"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}

	if req.CredentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	if req.ConcurrencyLimitAuto < 1 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "concurrency_limit_auto must be >= 1", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if m == nil || m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	_, err := m.h.db.Exec(ctx, `
		UPDATE credentials
		SET concurrency_limit_auto = $1,
		    state_updated_at = NOW()
		WHERE id = $2
	`, req.ConcurrencyLimitAuto, req.CredentialID)

	if err != nil {
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	m.h.auditLog("admin", "credential.set_concurrency_auto", "credential", req.CredentialID, map[string]any{
		"concurrency_limit_auto": req.ConcurrencyLimitAuto,
		"reason":                 req.Reason,
	})
	monitorSummaryCache.invalidateCredential(req.CredentialID)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "concurrency_limit_auto updated",
	})
}

// ──────────────────────────────────────────────────────────────────────────────
// Per-(credential, model) manual online/offline toggle + state-change history
//
// Added 2026-06-23 for the credential monitor drawer. Operators can flip a
// single model binding off the candidate pool immediately (or back on) without
// touching the rest of the credential. The status is overlaid on top of the
// automatic probe consensus:
//
//   - "manual_offline" unavailable_reason is treated by the probe runner
//     cycle's SQL filter (AND COALESCE(cmb.unavailable_reason,'') <> 'manual')
//     and by applyResult's NOT LIKE 'manual%' guard as a sticky lock — the
//     auto probe will NOT touch it until the operator toggles it back to
//     "online".
//
//   - "online" clears unavailable_reason='manual_offline' and resets
//     model_probe_state to 'recovering' with next_retry_at=NOW() so the next
//     10-min probe cycle re-evaluates immediately. It does NOT touch bindings
//     with auto reasons (e.g. 'model_probe_broken') — those are owned by the
//     auto probe and only recover when consensus flips back to healthy.
//
// All operations are logged to routing_audit_log with action
// 'credential.model_toggle_online' / 'credential.model_toggle_offline' and
// target_type='credential_model' (the JSON payload carries credential_id +
// raw_model_name since the audit table's target_id is a single bigint).
// ──────────────────────────────────────────────────────────────────────────────

// modelToggleRequest is the POST body for /api/credentials/model-toggle.
type modelToggleRequest struct {
	CredentialID int    `json:"credential_id"`
	RawModel     string `json:"raw_model_name"`
	Action       string `json:"action"` // "online" | "offline"
	Reason       string `json:"reason"` // required, ≤500 chars; written to audit
}

// ModelToggleResponse is returned by /api/credentials/model-toggle.
type ModelToggleResponse struct {
	Success           bool    `json:"success"`
	Available         bool    `json:"available"`
	UnavailableReason *string `json:"unavailable_reason,omitempty"`
	PrevAvailable     bool    `json:"prev_available"`
	PrevReason        *string `json:"prev_reason,omitempty"`
	Action            string  `json:"action"`
}

// validateModelToggleRequest is the pure pre-DB validation for the
// /api/credentials/model-toggle body. Split out of handleModelToggle so
// unit tests can exercise it without standing up a pgxpool.
func validateModelToggleRequest(req *modelToggleRequest) error {
	if req.CredentialID == 0 || req.RawModel == "" {
		return fmt.Errorf("credential_id and raw_model_name required")
	}
	if req.Action != "online" && req.Action != "offline" {
		return fmt.Errorf(`action must be "online" or "offline"`)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return fmt.Errorf("reason is required")
	}
	if len(reason) > 500 {
		return fmt.Errorf("reason must be ≤500 chars")
	}
	return nil
}

// handleModelToggle manually toggles a (credential_id, raw_model_name) binding
// online or offline.
//
// POST /api/credentials/model-toggle
// Body: {"credential_id": 11, "raw_model_name": "gpt-4o", "action": "offline", "reason": "误判 broken"}
func (m *CredentialMonitorHandlers) handleModelToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 2026-10-19 写侧角色门（补 audit #153/#154 读侧同族的**写侧**缺口）：
	// 本组路由注册在 AdminMiddleware 之下（admin/auth.go:86），该中间件
	// **只认证不检 role**；而 promote/demote/set-concurrency/model-toggle 的
	// UPDATE 不带租户过滤 ⇒ 任意已认证用户可跨租户改写凭据状态。
	// 按两条收口，与读侧（admin/credential_monitor.go:634 等）同标准：
	//   ① 管理员下限：super_admin / admin_key / tenant_admin，挡 role=user；
	//   ② 写操作需 super_admin（admin/context.go:79 的既定约定：tenant_admin 只读）。
	// 顺序：**角色门在 nil-db 检查之前** —— 未授权者应得 403 而不是 503
	// （503 会泄露「DB 是否已配置」，与读侧 role gate 判据同一条口径）。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}
	if m == nil || m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	var req modelToggleRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}
	if err := validateModelToggleRequest(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	reason := strings.TrimSpace(req.Reason)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tx, err := m.h.db.Begin(ctx)
	if err != nil {
		writeInternalErr(w, "begin tx", err)
		return
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck // commit 之后 rollback 报错是 Go 标准模式

	// Lock the binding row for the duration of the tx so concurrent toggles
	// and the auto probe runner cannot interleave.
	var prevAvailable bool
	var prevReason *string
	if err := tx.QueryRow(ctx, `
		SELECT cmb.available, cmb.unavailable_reason
		FROM credential_model_bindings cmb
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		WHERE cmb.credential_id = $1 AND pm.raw_model_name = $2
		FOR UPDATE OF cmb
	`, req.CredentialID, req.RawModel).Scan(&prevAvailable, &prevReason); err != nil {
		if err == pgx.ErrNoRows {
			respPkg.WriteJSONError(w, http.StatusNotFound, "binding not found", nil)
			return
		}
		writeInternalWriteErr(w, "credential lookup failed", err)
		return
	}

	var newAvailable bool
	var newReason *string
	if req.Action == "offline" {
		offlineReason := "manual_offline"
		if _, err := tx.Exec(ctx, `
			UPDATE credential_model_bindings cmb
			SET available = FALSE,
			    unavailable_reason = $3,
			    unavailable_at = NOW()
			FROM provider_models pm
			WHERE cmb.provider_model_id = pm.id
			  AND cmb.credential_id = $1
			  AND pm.raw_model_name = $2
		`, req.CredentialID, req.RawModel, offlineReason); err != nil {
			writeInternalWriteErr(w, "offline update failed", err)
			return
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO model_probe_state
			    (credential_id, raw_model_name, state,
			     consecutive_successes, consecutive_failures, total_attempts,
			     last_attempt_at, next_retry_at, last_status)
			VALUES ($1, $2, 'unknown', 0, 0, 0, NOW(), NOW() + INTERVAL '100 years', 'manual_offline')
			ON CONFLICT (credential_id, raw_model_name) DO UPDATE SET
			    state = 'unknown',
			    consecutive_successes = 0,
			    consecutive_failures = 0,
			    last_attempt_at = NOW(),
			    next_retry_at = NOW() + INTERVAL '100 years',
			    last_status = 'manual_offline'
		`, req.CredentialID, req.RawModel); err != nil {
			writeInternalWriteErr(w, "probe state reset failed", err)
			return
		}
		// 2026-09-17 数据源统一:展示面已切到 node_probe_state,手动下线必须
		// 同步写入新系统(pause 探测队列 + 标记 last_err_code),否则凭据列表
		// 与 probe-health 显示的仍是切换前的自动探测状态。
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_probe_state
			    (credential_id, raw_model_name, next_retry_at, next_retry_seconds,
			     paused, consecutive_failures, last_err_code, last_attempt_at, updated_at)
			VALUES ($1, $2, NOW() + INTERVAL '100 years', 0, TRUE, 0, 'manual_offline', NOW(), NOW())
			ON CONFLICT (credential_id, raw_model_name) DO UPDATE SET
			    paused = TRUE,
			    next_retry_at = NOW() + INTERVAL '100 years',
			    last_err_code = 'manual_offline',
			    last_attempt_at = NOW(),
			    updated_at = NOW()
		`, req.CredentialID, req.RawModel); err != nil {
			writeInternalWriteErr(w, "probe state reset failed", err)
			return
		}
		newAvailable = false
		newReason = &offlineReason
	} else {
		// Online: only clear manual_offline locks. We refuse to override
		// auto reasons (e.g. model_probe_broken) — those are owned by the
		// probe consensus and should be re-evaluated by TriggerManual or
		// a natural cycle, not by an operator clicking "online".
		if prevReason == nil || *prevReason != "manual_offline" {
			respPkg.WriteJSONError(w, http.StatusConflict,
				"binding is not in manual_offline state (current: "+
					strconvIfaceDeref(prevReason)+"); only manual_offline can be toggled back to online", nil)
			return
		}
		if _, err := tx.Exec(ctx, `
			UPDATE credential_model_bindings cmb
			SET available = TRUE,
			    unavailable_reason = NULL,
			    unavailable_at = NULL,
			    -- ★ 972（2026-11-17 F3 残留地平线根修轮）：四元组的第四列
			    --   必须一起清（手动上线 ⇒ 没有待恢复的重试时刻）
			    --   ⇒ 否则该行落进矛盾态 available=TRUE ∧ recover_at≠NULL。
			    unavailable_recover_at = NULL
			FROM provider_models pm
			WHERE cmb.provider_model_id = pm.id
			  AND cmb.credential_id = $1
			  AND pm.raw_model_name = $2
		`, req.CredentialID, req.RawModel); err != nil {
			writeInternalWriteErr(w, "online update failed", err)
			return
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO model_probe_state
			    (credential_id, raw_model_name, state,
			     consecutive_successes, consecutive_failures, total_attempts,
			     last_attempt_at, next_retry_at, last_status)
			VALUES ($1, $2, 'recovering', 0, 0, 0, NOW(), NOW(), 'manual_online')
			ON CONFLICT (credential_id, raw_model_name) DO UPDATE SET
			    state = 'recovering',
			    consecutive_successes = 0,
			    consecutive_failures = 0,
			    last_attempt_at = NOW(),
			    next_retry_at = NOW(),
			    last_status = 'manual_online'
		`, req.CredentialID, req.RawModel); err != nil {
			writeInternalWriteErr(w, "probe state reset failed", err)
			return
		}
		// 2026-09-17 数据源统一:手动上线同步恢复新系统(un-pause + 立即排队重探)。
		// R36: DO UPDATE 同时清 last_err_code/last_err_detail,否则手动上线后
		// 展示面继续残留 manual_offline/上次探测错误码直到下一轮探测。
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_probe_state
			    (credential_id, raw_model_name, next_retry_at, next_retry_seconds,
			     paused, consecutive_failures, last_attempt_at, updated_at)
			VALUES ($1, $2, NOW(), 5, FALSE, 0, NOW(), NOW())
			ON CONFLICT (credential_id, raw_model_name) DO UPDATE SET
			    paused = FALSE,
			    next_retry_at = NOW(),
			    consecutive_failures = 0,
			    last_err_code = NULL,
			    last_err_detail = NULL,
			    updated_at = NOW()
		`, req.CredentialID, req.RawModel); err != nil {
			writeInternalWriteErr(w, "probe state reset failed", err)
			return
		}
		newAvailable = true
		newReason = nil
	}

	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit failed", err)
		return
	}

	// Audit log: target_id uses credential_id; raw_model_name + reason go
	// in the JSON payload. The handleModelHistory query keys on the JSON
	// fields so the composite lookup is symmetric.
	m.h.auditLog("admin",
		"credential.model_toggle_"+req.Action,
		"credential_model",
		req.CredentialID,
		map[string]any{
			"credential_id":  req.CredentialID,
			"raw_model_name": req.RawModel,
			"reason":         reason,
			"prev_available": prevAvailable,
			"prev_reason":    prevReason,
			"new_available":  newAvailable,
			"new_reason":     newReason,
		},
	)

	monitorSummaryCache.invalidateCredential(req.CredentialID)

	respPkg.WriteJSON(w, http.StatusOK, ModelToggleResponse{
		Success:           true,
		Available:         newAvailable,
		UnavailableReason: newReason,
		PrevAvailable:     prevAvailable,
		PrevReason:        prevReason,
		Action:            req.Action,
	})
}

// strconvIfaceDeref dereferences a *string for human-readable error messages;
// returns "<nil>" if p is nil.
func strconvIfaceDeref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// ModelHistoryEvent is one row in the response of /api/credentials/model-history.
//
// The "source" field is the operator-visible tag: "auto" for probe consensus
// transitions, "manual" for the operator toggles added 2026-06-23.
type ModelHistoryEvent struct {
	TS           string  `json:"ts"`
	Source       string  `json:"source"`
	TriggeredBy  *string `json:"triggered_by"`
	Event        string  `json:"event"`
	ProbeStatus  *string `json:"probe_status"`
	HTTPStatus   *int    `json:"http_status"`
	ErrorCode    *string `json:"error_code"`
	ErrorMessage *string `json:"error_message"`
	Actor        *string `json:"actor"`
	Reason       *string `json:"reason"`
}

// runModelHistory merges automatic probe state transitions (model_probe_runs)
// with manual operator toggles (routing_audit_log) for a single (credential,
// model) binding, ordered by timestamp DESC. rows.Err() surfaces as a wrapped
// error so the handler can map it to a 5xx (audit guarantee: incomplete
// payloads never reach the UI).
//
// pgxQueryer-parameterized so admin tests can drive this against a pgxmock
// pool without exporting the *pgxpool.Pool-typed h.db field.
func runModelHistory(ctx context.Context, db pgxQueryer, credentialID int, rawModel string, limit int, tenantID string) ([]ModelHistoryEvent, error) {
	rows, err := db.Query(ctx, `
		WITH auto_events AS (
			SELECT
				mpr.created_at      AS ts,
				'auto'              AS source,
				mpr.triggered_by    AS triggered_by,
				mpr.state_change    AS event,
				mpr.status          AS probe_status,
				mpr.http_status     AS http_status,
				mpr.error_code      AS error_code,
				mpr.error_message   AS error_message,
				NULL::text          AS actor,
				NULL::text          AS reason
			FROM model_probe_runs_with_current_month mpr
			WHERE mpr.credential_id = $1
			  AND mpr.raw_model_name = $2
			  AND ($4 = '' OR mpr.tenant_id = $4)
			  AND mpr.state_change IN ('recovered', 'broke')
		),
		manual_events AS (
			SELECT
				al.ts               AS ts,
				'manual'            AS source,
				NULL::text          AS triggered_by,
				CASE al.action
				    WHEN 'credential.model_toggle_online'  THEN 'online'
				    WHEN 'credential.model_toggle_offline' THEN 'offline'
				END                 AS event,
				NULL::text          AS probe_status,
				NULL::int           AS http_status,
				NULL::text          AS error_code,
				NULL::text          AS error_message,
				al.actor            AS actor,
				COALESCE(al.after_json->>'reason', '') AS reason
			FROM routing_audit_log al
			WHERE al.target_type = 'credential_model'
			  AND al.action IN ('credential.model_toggle_online', 'credential.model_toggle_offline')
			  AND (al.after_json->>'credential_id')::int = $1
			  AND al.after_json->>'raw_model_name' = $2
			  AND ($4 = '' OR al.tenant_id = $4)
		)
		SELECT ts, source, triggered_by, event,
		       probe_status, http_status, error_code, error_message,
		       actor, reason
		FROM (
			SELECT * FROM auto_events
			UNION ALL
			SELECT * FROM manual_events
		) u
		ORDER BY ts DESC
		LIMIT $3
		`, credentialID, rawModel, limit, tenantID)

	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	events := make([]ModelHistoryEvent, 0)
	scanFailures := 0
	for rows.Next() {
		var (
			ev          ModelHistoryEvent
			triggeredBy sql.NullString
			probeStatus sql.NullString
			httpStatus  sql.NullInt64
			errCode     sql.NullString
			errMsg      sql.NullString
			actor       sql.NullString
			reason      sql.NullString
		)
		var ts time.Time
		if scanErr := rows.Scan(&ts, &ev.Source, &triggeredBy, &ev.Event,
			&probeStatus, &httpStatus, &errCode, &errMsg,
			&actor, &reason); scanErr != nil {
			scanFailures++
			slog.Warn("model history scan failed", "credential_id", credentialID, "error", scanErr.Error())
			continue
		}
		ev.TS = ts.UTC().Format(time.RFC3339)
		ev.TriggeredBy = nullableString(triggeredBy)
		ev.ProbeStatus = nullableString(probeStatus)
		ev.HTTPStatus = nullableInt(httpStatus)
		ev.ErrorCode = nullableString(errCode)
		ev.ErrorMessage = nullableString(errMsg)
		ev.Actor = nullableString(actor)
		if reason.Valid && reason.String != "" {
			ev.Reason = &reason.String
		}
		events = append(events, ev)
	}
	if rows.Err() != nil {
		slog.Error("model history rows iteration failed",
			"credential_id", credentialID, "scan_failures", scanFailures, "error", rows.Err().Error())
		return events, fmt.Errorf("rows iteration failed: %w", rows.Err())
	}
	return events, nil
}

// handleModelHistory returns the merged history of automatic probe state
// transitions and manual operator toggles for a single (credential, model)
// binding, ordered by timestamp DESC.
//
// GET /api/credentials/model-history?credential_id=X&raw_model_name=Y&limit=50
//
// SQL building + row scanning live in runModelHistory so admin tests can drive
// it against a pgxmock pool without exporting h.db as a public field.
func (m *CredentialMonitorHandlers) handleModelHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	// 2026-10-16 audit #154: role gate (before nil-DB 503 so unauthorised
	// callers can't probe for 503 — and so the role-gate unit test doesn't
	// need a real pgxpool). Registered under AdminMiddleware (any
	// authenticated user), but the SQL filter is `($4 = '' OR tenant_id = $4)`
	// and tenantID only gets populated for tenant_admin (line below). A
	// role=user caller passes "" through and sees every tenant's history.
	// Restrict to super_admin / admin_key / tenant_admin.
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	credentialID := queryInt(r, "credential_id", 0)
	rawModel := queryString(r, "raw_model_name")
	limit := queryInt(r, "limit", 50)
	if credentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	if rawModel == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "raw_model_name required", nil)
		return
	}
	if limit < 1 || limit > 200 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "limit must be 1-200", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tenantID := ""
	if IsTenantAdmin(r) {
		tenantID = GetTenantID(r)
	}
	events, err := runModelHistory(ctx, m.h.db, credentialID, rawModel, limit, tenantID)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"credential_id":  credentialID,
		"raw_model_name": rawModel,
		"events":         events,
		"count":          len(events),
	})
}

// credentialDecisionRow is one row in the response of /api/credentials/decisions.
// Lifted from inside handleCredentialDecisions so runCredentialDecisions can
// return a typed slice; the JSON tags are unchanged.
func nullableString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func nullableInt(value sql.NullInt64) *int {
	if !value.Valid {
		return nil
	}
	integer := int(value.Int64)
	return &integer
}

type credentialDecisionRow struct {
	TS               string  `json:"ts"`
	RequestID        string  `json:"request_id"`
	Model            string  `json:"model"`
	Tier             *int    `json:"tier"`
	Success          bool    `json:"success"`
	LatencyMs        *int    `json:"latency_ms"`
	ErrorClass       *string `json:"error_class"`
	ChosenProviderID *int    `json:"chosen_provider_id"`
	ClientModel      *string `json:"client_model"`
	OutboundModel    *string `json:"outbound_model"`
	StickyHit        *bool   `json:"sticky_hit"`
}

// credentialDecisionParams captures the request-derived parameters used by
// runCredentialDecisions. Extracted so the SQL builder is testable without
// standing up a request and the helper is reusable from admin tooling.
type credentialDecisionParams struct {
	CredentialID  int
	Limit         int
	IsTenantAdmin bool   // when true, the WHERE clause adds tenant_id = $2
	TenantID      string // required when IsTenantAdmin is true
	ModelFilter   string // empty → no model filter; otherwise case-insensitive match
}

// runCredentialDecisions returns recent routing decisions for the given
// credential. tenant_admin callers are scoped to their own tenant; the model
// filter, when non-empty, matches across model/client_model/outbound_model
// case-insensitively. rows.Err() surfaces as a wrapped error so the handler
// can map it to a 5xx.
//
// pgxQueryer-parameterized so admin tests can drive this against a pgxmock
// pool without exporting the *pgxpool.Pool-typed h.db field.
func runCredentialDecisions(ctx context.Context, db pgxQueryer, p credentialDecisionParams) ([]credentialDecisionRow, error) {
	args := []any{p.CredentialID}
	clauses := ""
	if p.IsTenantAdmin {
		args = append(args, p.TenantID)
		clauses += fmt.Sprintf(" AND rdl.tenant_id = $%d", len(args))
	}
	if p.ModelFilter != "" {
		args = append(args, p.ModelFilter)
		clauses += fmt.Sprintf(" AND (lower(rdl.model) = lower($%d) OR lower(rdl.client_model) = lower($%d) OR lower(rdl.outbound_model) = lower($%d))", len(args), len(args), len(args))
	}
	args = append(args, p.Limit)

	q := fmt.Sprintf(`
		-- request_id 规范化成 32-hex（与 _request_logs / request_state_transitions 一致，
		-- §4.6.66 D-RL-01）：uuid 列的 ::text 带连字符，消费侧按 text 精确匹配必然落空。
		SELECT rdl.ts, replace(rdl.request_id::text, '-', '') AS request_id,
		       rdl.model, rdl.tier, rdl.success,
		       rdl.latency_ms, rdl.error_class, rdl.chosen_provider_id,
		       rdl.client_model, rdl.outbound_model, rdl.sticky_hit
		FROM routing_decision_log rdl
		WHERE rdl.chosen_credential_id = $1%s
		ORDER BY rdl.ts DESC
		LIMIT $%d
	`, clauses, len(args))

	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	decisions := make([]credentialDecisionRow, 0)
	scanFailures := 0
	for rows.Next() {
		var (
			d                credentialDecisionRow
			tier             sql.NullInt64
			latencyMs        sql.NullInt64
			errorClass       sql.NullString
			chosenProviderID sql.NullInt64
			clientModel      sql.NullString
			outboundModel    sql.NullString
			stickyHit        sql.NullBool
		)
		var ts time.Time
		if scanErr := rows.Scan(&ts, &d.RequestID, &d.Model, &tier, &d.Success,
			&latencyMs, &errorClass, &chosenProviderID,
			&clientModel, &outboundModel, &stickyHit); scanErr != nil {
			scanFailures++
			slog.Warn("credential decisions scan failed", "credential_id", p.CredentialID, "error", scanErr.Error())
			continue
		}
		d.TS = ts.UTC().Format(time.RFC3339)
		d.Tier = nullableInt(tier)
		d.LatencyMs = nullableInt(latencyMs)
		d.ErrorClass = nullableString(errorClass)
		d.ChosenProviderID = nullableInt(chosenProviderID)
		d.ClientModel = nullableString(clientModel)
		d.OutboundModel = nullableString(outboundModel)
		if stickyHit.Valid {
			d.StickyHit = &stickyHit.Bool
		}
		decisions = append(decisions, d)
	}
	if rows.Err() != nil {
		slog.Error("credential decisions rows iteration failed",
			"credential_id", p.CredentialID, "scan_failures", scanFailures, "error", rows.Err().Error())
		return decisions, fmt.Errorf("rows iteration failed: %w", rows.Err())
	}
	return decisions, nil
}

// handleCredentialDecisions returns recent routing decisions for a specific credential (2026-06-23).
// GET /api/credentials/decisions?credential_id=123&limit=50[&model=gpt-4o]
//
// Returns routing_decision_log entries where chosen_credential_id matches.
// Useful for the credential detail drawer to show "what traffic is this credential handling".
// 2026-08-18: optional model filter scopes the list to one model×credential pair
// (dashboard node detail drawer). Matches model/client_model/outbound_model
// case-insensitively because callers may pass canonical, raw, or client names.
//
// 2026-08-19: SQL building + row scanning live in runCredentialDecisions so
// admin tests can drive it against a pgxmock pool without exporting h.db as a
// public field.
func (m *CredentialMonitorHandlers) handleCredentialDecisions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 12h-audit 20261020: role gate（与 handleMonitorSummary / handleModelHistory 同口径）。
	// 本路由注册在 AdminMiddleware 之下（只认证、不检 role），而
	// runCredentialDecisions 只在 IsTenantAdmin 时才追加
	// `AND rdl.tenant_id = $N` ⇒ role=user 的调用方 tenant_id 为空
	// ⇒ 读到**全租户**的路由决策日志（request_id / model / outbound_model /
	// error_class / chosen_provider_id），且 routing_decision_log 没有 RLS 兜底。
	// ⇒ 与审计 #154 在 model-history 上关掉的洞是同一个。
	// 位置放在 nil-db 门**之前**：未授权者拿 403，不泄露 DB 是否配置。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	credentialID := queryInt(r, "credential_id", 0)
	if credentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}

	limit := queryInt(r, "limit", 50)
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// tenant_admin callers can only see decisions for their own tenant
	params := credentialDecisionParams{
		CredentialID:  credentialID,
		Limit:         limit,
		ModelFilter:   queryString(r, "model"),
		IsTenantAdmin: IsTenantAdmin(r),
	}
	if params.IsTenantAdmin {
		params.TenantID = GetTenantID(r)
	}

	decisions, err := runCredentialDecisions(ctx, m.h.db, params)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"credential_id": credentialID,
		"decisions":     decisions,
		"total":         len(decisions),
	})
}

// handleClearManualDisabled clears manual_disabled flag on a credential (2026-06-23).
// POST /api/credentials/clear-manual-disabled
// Body: {"credential_id": 123, "reason": "supplier restored"}
//
// Sets manual_disabled = false and writes audit log. This is a quick "restore to pool" action
// for operators who need to undo a manual disable without going through the full promote flow.
func (m *CredentialMonitorHandlers) handleClearManualDisabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 2026-10-19 写侧角色门（补 audit #153/#154 读侧同族的**写侧**缺口）：
	// 本组路由注册在 AdminMiddleware 之下（admin/auth.go:86），该中间件
	// **只认证不检 role**；而 promote/demote/set-concurrency/model-toggle 的
	// UPDATE 不带租户过滤 ⇒ 任意已认证用户可跨租户改写凭据状态。
	// 按两条收口，与读侧（admin/credential_monitor.go:634 等）同标准：
	//   ① 管理员下限：super_admin / admin_key / tenant_admin，挡 role=user；
	//   ② 写操作需 super_admin（admin/context.go:79 的既定约定：tenant_admin 只读）。
	// 顺序：**角色门在 nil-db 检查之前** —— 未授权者应得 403 而不是 503
	// （503 会泄露「DB 是否已配置」，与读侧 role gate 判据同一条口径）。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var req struct {
		CredentialID int    `json:"credential_id"`
		Reason       string `json:"reason"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if req.CredentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	if req.Reason == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "reason required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// tenant_admin can only clear credentials in their tenant
	var tenantCheck string
	var checkArgs []any
	if IsTenantAdmin(r) {
		tenantCheck = "AND tenant_id = $2"
		checkArgs = []any{req.CredentialID, GetTenantID(r)}
	} else {
		checkArgs = []any{req.CredentialID}
	}

	// Check credential exists and get current state
	var exists bool
	var currentDisabled bool
	checkQ := fmt.Sprintf("SELECT true, COALESCE(manual_disabled, false) FROM credentials WHERE id = $1 %s", tenantCheck)
	if m == nil || m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	if err := m.h.db.QueryRow(ctx, checkQ, checkArgs...).Scan(&exists, &currentDisabled); err != nil {
		if err == pgx.ErrNoRows {
			respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		} else {
			writeInternalErr(w, "check failed", err)
		}
		return
	}

	// Clear manual_disabled
	var updateArgs []any
	if IsTenantAdmin(r) {
		updateArgs = []any{req.CredentialID, GetTenantID(r)}
	} else {
		updateArgs = []any{req.CredentialID}
	}
	updateQ := fmt.Sprintf("UPDATE credentials SET manual_disabled = false WHERE id = $1 %s", tenantCheck)
	if _, err := m.h.db.Exec(ctx, updateQ, updateArgs...); err != nil {
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	// Write audit log
	actor := r.RemoteAddr
	if actor == "" {
		actor = "unknown"
	}
	auditDetails := map[string]any{
		"credential_id":     req.CredentialID,
		"reason":            req.Reason,
		"previous_disabled": currentDisabled,
	}
	detailsJSON, _ := json.Marshal(auditDetails)
	//nolint:errcheck
	m.h.db.Exec(ctx, `
		INSERT INTO routing_audit_log (actor, action, target_type, target_id, after_json)
		VALUES ($1, $2, $3, $4, $5::text::jsonb)
	`, actor, "credential.clear_manual_disabled", "credential", req.CredentialID, string(detailsJSON))

	monitorSummaryCache.invalidateCredential(req.CredentialID)

	// 2026-06-28: clear manual_disabled doesn't go through the PG trigger
	// (trigger only watches status/availability_state/quota_state/circuit_state/
	// concurrency_limit/lifecycle_status). Wake the auto-route refresh +
	// process candCache so the next /v1 request sees the restored credential.
	invalidateRoutingCaches(r.Context(), m.h.db, "credentials", req.CredentialID)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("manual_disabled cleared for credential %d", req.CredentialID),
	})
}

// handleSetManualDisabled sets manual_disabled flag on a credential (2026-06-23).
// POST /api/credentials/set-manual-disabled
// Body: {"credential_id": 123, "manual_disabled": true, "reason": "supplier maintenance"}
//
// Sets manual_disabled = true/false and writes audit log. This provides a unified
// interface to enable/disable credentials from the routing pool.
func (m *CredentialMonitorHandlers) handleSetManualDisabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 2026-10-19 写侧角色门（补 audit #153/#154 读侧同族的**写侧**缺口）：
	// 本组路由注册在 AdminMiddleware 之下（admin/auth.go:86），该中间件
	// **只认证不检 role**；而 promote/demote/set-concurrency/model-toggle 的
	// UPDATE 不带租户过滤 ⇒ 任意已认证用户可跨租户改写凭据状态。
	// 按两条收口，与读侧（admin/credential_monitor.go:634 等）同标准：
	//   ① 管理员下限：super_admin / admin_key / tenant_admin，挡 role=user；
	//   ② 写操作需 super_admin（admin/context.go:79 的既定约定：tenant_admin 只读）。
	// 顺序：**角色门在 nil-db 检查之前** —— 未授权者应得 403 而不是 503
	// （503 会泄露「DB 是否已配置」，与读侧 role gate 判据同一条口径）。
	if !IsTenantAdmin(r) && !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator role required", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var req struct {
		CredentialID   int    `json:"credential_id"`
		ManualDisabled bool   `json:"manual_disabled"`
		Reason         string `json:"reason"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	if req.CredentialID == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	if req.Reason == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "reason required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// tenant_admin can only set credentials in their tenant
	var tenantCheck string
	var checkArgs []any
	if IsTenantAdmin(r) {
		tenantCheck = "AND tenant_id = $2"
		checkArgs = []any{req.CredentialID, GetTenantID(r)}
	} else {
		checkArgs = []any{req.CredentialID}
	}

	// Check credential exists and get current state
	var exists bool
	var currentDisabled bool
	checkQ := fmt.Sprintf("SELECT true, COALESCE(manual_disabled, false) FROM credentials WHERE id = $1 %s", tenantCheck)
	if m == nil || m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	if err := m.h.db.QueryRow(ctx, checkQ, checkArgs...).Scan(&exists, &currentDisabled); err != nil {
		if err == pgx.ErrNoRows {
			respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		} else {
			writeInternalErr(w, "check failed", err)
		}
		return
	}

	// Set manual_disabled
	var updateArgs []any
	if IsTenantAdmin(r) {
		updateArgs = []any{req.ManualDisabled, req.CredentialID, GetTenantID(r)}
	} else {
		updateArgs = []any{req.ManualDisabled, req.CredentialID}
	}
	updateQ := fmt.Sprintf("UPDATE credentials SET manual_disabled = $1 WHERE id = $2 %s", tenantCheck)
	if _, err := m.h.db.Exec(ctx, updateQ, updateArgs...); err != nil {
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	// Write audit log
	actor := r.RemoteAddr
	if actor == "" {
		actor = "unknown"
	}
	action := "credential.set_manual_disabled_true"
	if !req.ManualDisabled {
		action = "credential.set_manual_disabled_false"
	}
	auditDetails := map[string]any{
		"credential_id":     req.CredentialID,
		"manual_disabled":   req.ManualDisabled,
		"reason":            req.Reason,
		"previous_disabled": currentDisabled,
	}
	detailsJSON, _ := json.Marshal(auditDetails)
	//nolint:errcheck
	m.h.db.Exec(ctx, `
		INSERT INTO routing_audit_log (actor, action, target_type, target_id, after_json)
		VALUES ($1, $2, $3, $4, $5::text::jsonb)
	`, actor, action, "credential", req.CredentialID, string(detailsJSON))

	monitorSummaryCache.invalidateCredential(req.CredentialID)

	// 2026-06-28: same as handleClearManualDisabled — manual_disabled UPDATE
	// does not fire trg_notify_auto_route_creds (PG trigger only watches
	// status/availability_state/quota_state/circuit_state/concurrency_limit/
	// lifecycle_status). Wake the auto-route refresh + candCache explicitly.
	invalidateRoutingCaches(r.Context(), m.h.db, "credentials", req.CredentialID)

	statusText := "disabled"
	if !req.ManualDisabled {
		statusText = "enabled"
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("manual_disabled %s for credential %d", statusText, req.CredentialID),
	})
}

// dbExec is the minimal interface needed by invalidateRoutingCaches.
// Both *pgxpool.Pool (production) and pgxmock.PgxPoolIface (tests)
// satisfy it; declaring it here keeps the helper mockable without
// leaking test types into production code.
type dbExec interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// invalidateRoutingCaches is the wakeup shortcut for the manual_disabled
// toggles in this file (handleSetManualDisabled / handleClearManualDisabled).
//
// Why: trg_notify_auto_route_creds only watches the columns
// status, availability_state, quota_state, circuit_state,
// concurrency_limit, lifecycle_status. UPDATEs that only touch
// manual_disabled (this file's two handlers + the legacy 900-series
// setCredentialManualDisabled / setProviderManualDisabled in
// provider_offer_force_recover.go) therefore do NOT fire
// pg_notify('auto_route_refresh', ...) — the AutoRouteRealtimeListener
// stays asleep until the 5-min periodic refresh, and provider.candCache
// stays warm with the stale unavailable_reason.
//
// This helper is the app-level wakeup so a status correction takes effect
// within ~5s (NOTIFY debounce) instead of waiting up to 5 min.
//
// entityId may be a credential id or a provider id; entityKind selects
// which label the listener payload carries ("credentials:N" or
// "providers:N"). Best-effort: any error is logged and swallowed — the
// admin UI already returned success to the operator and the periodic
// refresh is the ultimate fallback.
func invalidateRoutingCaches(ctx context.Context, db dbExec, entityKind string, entityID int) {
	if db == nil || entityID <= 0 {
		return
	}
	// 1) Clear the in-memory candCache used by loadCandidatesDB
	//    (specific-model routing). Without this, a recently-restored
	//    credential can still be filtered out by its stale
	//    unavailable_reason for the candCache TTL.
	provider.InvalidateAllCandidateCache()

	// 2) NOTIFY the auto_route_refresh channel directly. The listener
	//    (bg/auto_route_realtime_listener.go) debounces 5s and then
	//    calls AutoIndexRefresher.RefreshOnce.
	//
	//    Use the parent request's context but bound it to 2s — we do
	//    NOT want a slow admin client (or context-cancelled handler)
	//    to leave the wakeup stranded. Best-effort.
	bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = ctx // parent ctx intentionally ignored to avoid coupling to client disconnect

	payload := fmt.Sprintf("%s:UPDATE:%d", entityKind, entityID)
	if _, err := db.Exec(bgCtx, "SELECT pg_notify('auto_route_refresh', $1)", payload); err != nil {
		// Periodic 5-min refresh is the ultimate fallback — log and move on.
		// (No return-value needed; the admin response is already on the wire.)
		_ = err // slog-free to keep this helper dependency-free; periodic refresh covers.
	}
}

// deriveModelEffectiveState computes the 5-state effective_state for a model
// row in monitor-summary. Priority (first match wins):
//  1. credentialManualDisabled || (binding_unavailable_reason == 'manual_offline')
//     → "manual_disabled"
//  2. probe_state == "broken_confirmed"
//     → "probe_broken"
//  3. offer_available == false
//     → "offer_missing"
//  4. binding_available == false
//     → "binding_missing"
//  5. default
//     → "available"
//
// 🆕 2026-06-23 credentials 详情页 4-tab 重构: 详情页模型可用性表用此值显示
// 统一 status badge,避免前端重复拼装状态机。
func deriveModelEffectiveState(ms *CredentialModelStatus, credentialManualDisabled bool) string {
	if credentialManualDisabled {
		return "manual_disabled"
	}
	if ms.BindingUnavailableReason != nil && *ms.BindingUnavailableReason == "manual_offline" {
		return "manual_disabled"
	}
	if ms.ProbeState == "broken_confirmed" {
		return "probe_broken"
	}
	if !ms.OfferAvailable {
		return "offer_missing"
	}
	if !ms.BindingAvailable {
		return "binding_missing"
	}
	return "available"
}

// humanizeDisabledReason converts the model state into a Chinese operator-readable
// reason string. Returns "" when the model is fully available (no need to explain).
//
// 优先级与 deriveModelEffectiveState 一致 — 前端 hover tooltip 用。
func humanizeDisabledReason(ms *CredentialModelStatus) string {
	if ms.BindingUnavailableReason != nil && *ms.BindingUnavailableReason == "manual_offline" {
		return "管理员手动下线"
	}
	switch ms.EffectiveState {
	case "manual_disabled":
		return "整凭据被禁用"
	case "probe_broken":
		return "探测失败 (broken_confirmed)"
	case "offer_missing":
		if ms.OfferUnavailableReason != nil && *ms.OfferUnavailableReason != "" {
			return "Offer 不可用: " + *ms.OfferUnavailableReason
		}
		return "Offer 缺失"
	case "binding_missing":
		if ms.BindingUnavailableReason != nil && *ms.BindingUnavailableReason != "" {
			return "Binding 不可用: " + *ms.BindingUnavailableReason
		}
		return "Binding 缺失"
	default:
		return ""
	}
}
