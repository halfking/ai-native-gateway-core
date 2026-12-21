package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/requestdetail"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

type requestLogRow struct {
	Ts               time.Time `json:"ts"`
	RequestID        string    `json:"request_id"`
	APIKeyID         *int      `json:"api_key_id"`
	EndUserID        *string   `json:"end_user_id"`
	ClientModel      *string   `json:"client_model"`
	OutboundModel    *string   `json:"outbound_model"`
	CredentialID     *int      `json:"credential_id"`
	CredentialLabel  *string   `json:"credential_label"`
	ProviderID       *int      `json:"provider_id"`
	ProviderName     *string   `json:"provider_name"`
	ProviderCode     *string   `json:"provider_code"`
	ClientProfile    *string   `json:"client_profile"`
	RequestMode      *string   `json:"request_mode"`
	PromptTokens     *int      `json:"prompt_tokens"`
	CompletionTokens *int      `json:"completion_tokens"`
	CacheReadTokens  *int      `json:"cache_read_tokens"`
	CacheWriteTokens *int      `json:"cache_write_tokens"`
	TotalTokens      *int      `json:"total_tokens"`
	CostUSD          *float64  `json:"cost_usd"`
	CostDisplay      *float64  `json:"cost_display"`
	CostCurrency     *string   `json:"cost_currency"`
	LatencyMs        *int      `json:"latency_ms"`
	// ★ 2026-11-25：Success 是**可空**的。session_turns.success 对少数历史残缺行是
	// NULL（211 实测 53 行，同一时刻的一批：无 status_code / error_kind）——它们经
	// requestLogStatusExpr 归为 in_progress。此前这里是非空 bool ⇒ 任何把它们选出来的
	// 查询（如 request_status=in_progress，或它们恰落在某一页里）在行扫描时抛
	// 「cannot scan NULL into *bool」⇒ 整页 503（详情接口同理）。现如实返回 null。
	Success           *bool   `json:"success"`
	RequestStatus     string  `json:"request_status"`
	ErrorKind         *string `json:"error_kind"`
	SearchText        *string `json:"search_text"`
	IdentityHash      *string `json:"identity_hash"`
	VirtualClientID   *string `json:"virtual_client_id"`
	VirtualIP         *string `json:"virtual_ip"`
	VirtualMAC        *string `json:"virtual_mac"`
	AffinityHit       *bool   `json:"affinity_hit"`
	RequestChecksum   *string `json:"request_checksum"`
	ResponseChecksum  *string `json:"response_checksum"`
	TransformRuleID   *string `json:"transform_rule_id"`
	EgressProtocol    *string `json:"egress_protocol"`
	FailureStage      *string `json:"failure_stage"`
	FailureDetailCode *string `json:"failure_detail_code"`
	// 2026-06-19 T-NEW-7: the SOLE home for the upstream finish_reason
	// (stop, tool_calls, length, end_turn, function_call, max_tokens, …).
	// Distinct from FailureDetailCode which is now reserved for actual
	// failure / interruption codes.  Populated for BOTH success and
	// failure rows.  See db/migrations/018_upstream_finish_reason.sql.
	UpstreamFinishReason *string `json:"upstream_finish_reason,omitempty"`
	RequestPreview       *string `json:"request_preview"`
	TransformSummary     *string `json:"transform_summary"`
	ResponsePreview      *string `json:"response_preview"`
	StreamFirstChunkMs   *int    `json:"stream_first_chunk_ms"`
	StreamChunkCount     *int    `json:"stream_chunk_count"`
	StreamDoneReceived   *bool   `json:"stream_done_received"`
	StreamInterrupted    *bool   `json:"stream_interrupted"`
	StreamDoneSent       *bool   `json:"stream_done_sent"`
	UsageSource          *string `json:"usage_source"`
	GwSessionID          *string `json:"gw_session_id"`
	GwTaskID             *string `json:"gw_task_id"`
	APIKeyPrefix         *string `json:"api_key_prefix"`
	APIKeyOwnerUser      *string `json:"api_key_owner_user"`
	ApplicationCode      *string `json:"application_code"`
	CanonicalName        *string `json:"canonical_name"`
	// 2026-07-27: 标准模型名(migration 458)。冗余于 CanonicalName (来自
	// models_canonical JOIN),但 denormalize 后 GROUP BY 不再需要 JOIN。
	CanonicalModel *string `json:"canonical_model"`
	// 2026-07-27: 客户端感知扩展。
	AgentName      *string `json:"agent_name"`
	AgentType      *string `json:"agent_type"`
	ClientProtocol *string `json:"client_protocol"`
	ProviderModel  *string `json:"provider_model"`
	TraceSeq       *int    `json:"trace_seq,omitempty"`
	CreditsCharged *int64  `json:"credits_charged"`
	// v3 (2026-06-19) session-level outbound body fields.
	OutboundBody        json.RawMessage `json:"outbound_body,omitempty"`
	OutboundMsgCount    *int            `json:"outbound_msg_count,omitempty"`
	OutboundTokenEst    *int            `json:"outbound_token_est,omitempty"`
	OutboundMsgHashes   json.RawMessage `json:"outbound_msg_hashes,omitempty"`
	CompressionStrategy *string         `json:"compression_strategy,omitempty"`
	CompressionReason   *string         `json:"compression_reason,omitempty"`
	CompressionMeta     json.RawMessage `json:"compression_meta,omitempty"`
	ParentRequestID     *string         `json:"parent_request_id,omitempty"`
	// 2026-07-01: 附件数量 (migration 325)。列表接口返回，
	// 0 表示无附件（omitempty 省略 0，前端按 undefined/falsey 处理为无角标）。
	AttachmentCount int `json:"attachment_count,omitempty"`
	// 2026-08-06: session_titles.title joined on (gw_task_id,
	// COALESCE(NULLIF(gw_session_id,''),'')). Frontend uses this in
	// the request-logs list and detail drawer; nil when no title has
	// been generated or manually set.
	SessionTitle *string    `json:"session_title,omitempty"`
	CustomerID   *int64     `json:"customer_id,omitempty"`
	RequestClass *string    `json:"request_class,omitempty"`
	DueAt        *time.Time `json:"due_at,omitempty"`
}

type requestLogAggregate struct {
	TotalRequests    int64    `json:"total_requests"`
	PromptTokens     *int64   `json:"prompt_tokens"`
	CompletionTokens *int64   `json:"completion_tokens"`
	CacheReadTokens  *int64   `json:"cache_read_tokens"`
	CacheWriteTokens *int64   `json:"cache_write_tokens"`
	TotalTokens      *int64   `json:"total_tokens"`
	CostUSD          *float64 `json:"cost_usd"`
	CreditsCharged   *int64   `json:"credits_charged"`
	// 2026-08-09: 按模型分组的统计（当未指定具体模型筛选时）
	ByModel []modelAggregate `json:"by_model,omitempty"`
}

// modelAggregate 按单个模型的统计数据
type modelAggregate struct {
	Model            string  `json:"model"`
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

// shouldRunByModel 决定是否执行按模型分组聚合（by_model）。
// 仅在未指定模型筛选、存在请求且时间窗不超限（32 天，保护列表主查询
// 不超时）时运行。2026-08-09 审计发现该决策谓词无测试覆盖，提取为
// 纯函数以便测试。
func shouldRunByModel(modelFilterSpecified bool, count int, timeSpan time.Duration) bool {
	const maxByModelWindow = 32 * 24 * time.Hour
	return !modelFilterSpecified && count > 0 && timeSpan <= maxByModelWindow
}

type requestLogDetail struct {
	requestLogRow
	RequestBody  any `json:"request_body"`
	ResponseBody any `json:"response_body"`
	// 2026-07-01: 完整附件元数据数组 (migration 325)。仅详情接口返回，
	// 列表接口为节省载荷不加载。nil / 空数组表示无附件。
	Attachments     json.RawMessage `json:"attachments,omitempty"`
	RoutingAttempts json.RawMessage `json:"routing_attempts,omitempty"`
	RoutingSummary  *string         `json:"routing_summary,omitempty"`
}

const requestLogStatusExpr = `COALESCE(
	NULLIF(rl.request_status, ''),
	CASE
		WHEN rl.success THEN 'success'
		WHEN rl.error_kind IS NOT NULL AND rl.error_kind <> '' THEN 'failure'
		ELSE 'in_progress'
	END
)`

// requestLogsListCols is the slimmed column list for the /api/logs list
// endpoint. It intentionally omits the three JSONB blobs that dominate the
// payload size (50 rows went 444 kB -> 43 kB, -90%, measured 2026-06-24;
// see docs/llm-gateway-go/perf/2026-06-24-request-logs-baseline.md):
//   - outbound_body       (~11.6 kB/row avg, up to 592 kB/row)
//   - outbound_msg_hashes (~0.6 kB/row)
//   - compression_meta    (~0.17 kB/row)
//
// Those three are only needed in the detail drawer and are therefore only
// SELECTed by requestLogsDetailCols (used by getLog). The small siblings
// (outbound_msg_count / outbound_token_est / compression_strategy /
// compression_reason) are kept here because the list UI's compressionLabel
// helper renders badges from them.
const requestLogsListCols = `
	rl.ts, rl.request_id, rl.api_key_id, rl.end_user_id,
	rl.client_model, rl.outbound_model,
	rl.credential_id, c.label AS credential_label,
	rl.provider_id, p.display_name AS provider_name,
	p.catalog_code AS provider_code,
	rl.client_profile, rl.request_mode,
	rl.prompt_tokens, rl.completion_tokens,
	rl.cache_read_tokens, rl.cache_write_tokens, rl.total_tokens,
	rl.cost_usd::float8, rl.cost_display::float8, rl.cost_currency, rl.latency_ms, rl.success,
	` + requestLogStatusExpr + ` AS request_status,
	rl.error_kind, rl.search_text,
	rl.identity_hash, rl.virtual_client_id, rl.virtual_ip, rl.virtual_mac,
	rl.affinity_hit, rl.request_checksum, rl.response_checksum,
	rl.transform_rule_id, rl.egress_protocol, rl.failure_stage, rl.failure_detail_code,
	-- 2026-06-19 T-NEW-7: split the semantic overload of failure_detail_code.
	-- New column is the SOLE home for the upstream finish_reason.
	rl.upstream_finish_reason,
	rl.request_preview, rl.transform_summary, rl.response_preview,
	rl.stream_first_chunk_ms, rl.stream_chunk_count,
	rl.stream_done_received, rl.stream_interrupted, rl.stream_done_sent,
	rl.usage_source,
	rl.gw_session_id, rl.gw_task_id,
	COALESCE(NULLIF(TRIM(rl.api_key_prefix), ''), NULLIF(TRIM(ak.key_prefix), '')) AS api_key_prefix,
	COALESCE(NULLIF(TRIM(rl.api_key_owner_user), ''), ak.owner_user) AS api_key_owner_user,
	COALESCE(NULLIF(TRIM(rl.application_code), ''), app.code) AS application_code,
	mc.canonical_name,
	rl.canonical_model, -- 2026-07-27: migration 458,标准模型名 denormalize
	rl.agent_name,         -- 2026-07-27: 客户端类型(zcode/claude-code 等)
	rl.agent_type,         -- 2026-07-27: 客户端类型分组(web/cli/api/bot)
	rl.client_protocol,    -- 2026-07-27: openai-chat/anthropic-messages/gemini-generate
	mo_pick.provider_model,
	rl.credits_charged,
	-- v3 (2026-06-19) session-level outbound body summary fields (small,
	-- kept for the list UI's compression badge). The full JSONB bodies are
	-- only loaded by requestLogsDetailCols for the detail drawer.
	rl.outbound_msg_count,
	rl.outbound_token_est,
	rl.compression_strategy,
	rl.compression_reason,
	rl.parent_request_id,
	-- 2026-07-01: 附件数量 (migration 325)。列表只需数量以渲染角标，
	-- 完整的 attachments JSONB 由 requestLogsDetailCols 在详情抽屉加载。
	-- 2026-07-16 fix: attachments 列允许 JSON literal null (非 SQL NULL),
	-- 直接调 jsonb_array_length 会抛 cannot get array length of a scalar
	-- (SQLSTATE 22023),导致整个 SELECT 中途失败、list 接口静默返回 items=[].
	-- 用 jsonb_typeof 守门:只有真正是 array 时才调 array_length,
	-- 其他情况(SQL NULL / JSON null / object / scalar) 一律返回 0.
	CASE WHEN jsonb_typeof(rl.attachments) = 'array'
	     THEN jsonb_array_length(rl.attachments)
	     ELSE 0
	END AS attachment_count,
		-- 2026-08-06: session title. LEFT JOIN session_titles keyed by
		-- (task_id, scoped_session_id) where scoped_session_id falls back to ''
		-- when the request has no gw_session_id, matching the upsert path.
		st.title AS session_title,
		rl.customer_id,
		-- V6-W1.6 R8 (migration 608): request class + scheduled due time.
		rl.request_class,
		rl.due_at
	`

// requestLogsDetailCols extends the list columns with the JSONB blobs
// that remain on _request_logs after body payloads moved to
// request_logs_bodies. Used only by getLog (/api/logs/:id). The full
// outbound body is fetched separately from the body store.
const requestLogsDetailCols = requestLogsListCols + `,
		rl.outbound_msg_hashes,
	rl.compression_meta,
	-- 2026-07-01: 完整附件元数据 JSONB 数组 (migration 325)，
	-- 供详情抽屉的"附件"标签页渲染缩略图/下载链接。
	rl.attachments,
	rl.routing_attempts,
	rl.routing_summary
`

const requestLogsJoins = `
	LEFT JOIN providers p ON p.id = rl.provider_id
	LEFT JOIN credentials c ON c.id = rl.credential_id
	LEFT JOIN api_keys ak ON ak.id = rl.api_key_id
	LEFT JOIN applications app ON app.id = ak.application_id
	LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id
	-- 2026-08-06: join session_titles to surface auto-generated /
	-- manually-edited session titles in the request-logs list. The
	-- composite key (task_id, scoped_session_id) matches the unique
	-- index on session_titles. scoped_session_id falls back to '' to
	-- cover _request_logs rows where gw_session_id is NULL.
	-- 2026-08-06: previously the JOIN required st.task_id = rl.gw_task_id
	-- exactly, but auto-generated titles were hardcoded to task_id='auto'
	-- while the request's real gw_task_id is typically 'default' — the two
	-- never matched, so the list showed no titles for auto-generated ones.
	-- Now we match on scoped_session_id first and accept st.task_id = 'auto'
	-- (legacy auto-title rows) OR the real gw_task_id (post-fix rows and
	-- manually-edited titles). Empty gw_session_id rows still fall back to ''
	-- and only match legacy notopic titles (which have empty session ids).
	-- 2026-08-06 dedup: a session can hold BOTH a legacy ('auto', S) row and a
	-- manual/post-fix (gw_task_id, S) row (manual PUT writes the real task_id).
	-- A plain OR-join would match both and duplicate the request row in the
	-- list/detail. LATERAL + LIMIT 1 picks exactly one title per row,
	-- preferring the real-task title over the legacy 'auto' marker.
	LEFT JOIN LATERAL (
		SELECT st.title
		FROM session_titles st
		WHERE st.scoped_session_id = COALESCE(NULLIF(rl.gw_session_id, ''), '')
		  AND st.scoped_session_id <> ''
		  AND (st.task_id = rl.gw_task_id OR st.task_id = 'auto')
		ORDER BY CASE WHEN st.task_id = rl.gw_task_id THEN 0 ELSE 1 END
		LIMIT 1
	) st ON TRUE
	LEFT JOIN LATERAL (
		SELECT COALESCE(
			NULLIF(TRIM(mo.outbound_model_name), ''),
			NULLIF(TRIM(mo.raw_model_name), '')
		) AS provider_model
		FROM model_offers mo
		WHERE mo.credential_id = rl.credential_id
		  AND (
			(rl.canonical_id IS NOT NULL AND mo.canonical_id = rl.canonical_id)
			OR (
				rl.canonical_id IS NULL AND (
					-- 2026-07-14: client-side columns are persisted lowercase.
					mo.standardized_name = lower(COALESCE(mc.canonical_name, rl.client_model, ''))
					OR mo.canonical_raw_name = lower(COALESCE(rl.outbound_model, rl.client_model, ''))
				)
			)
		  )
		ORDER BY
			CASE
				WHEN rl.outbound_model IS NOT NULL
				 AND lower(COALESCE(NULLIF(TRIM(mo.outbound_model_name), ''), TRIM(mo.raw_model_name)))
					= lower(rl.outbound_model)
				THEN 0 ELSE 1
			END,
			CASE WHEN NULLIF(TRIM(mo.outbound_model_name), '') IS NOT NULL THEN 0 ELSE 1 END,
			CASE
				WHEN lower(TRIM(mo.raw_model_name)) <> lower(TRIM(COALESCE(mo.standardized_name, mc.canonical_name, rl.client_model, '')))
				THEN 0 ELSE 1
			END,
			mo.available DESC NULLS LAST,
			mo.id DESC
		LIMIT 1
	) mo_pick ON TRUE
`

func (h *Handler) handleLogs(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	remaining := r.URL.Path[len("/api/logs/"):]
	if remaining == "" {
		h.listLogs(w, r)
		return
	}
	if remaining == "top-models" {
		h.listTopModels(w, r)
		return
	}
	if remaining == "session-summary" {
		h.handleSessionSummary(w, r)
		return
	}
	if remaining == "session-summary-to-memora" {
		h.handleSessionSummaryToMemora(w, r)
		return
	}
	// 2026-07-01 (migration 325): /api/logs/{request_id}/attachments
	// 列出某请求的附件元数据数组。request_id 本身不会等于 "attachments"，
	// 故以 "/attachments" 后缀作为判别（mux 已保证 remaining 形如 {id}/... ）。
	if strings.HasSuffix(remaining, "/attachments") {
		requestID := strings.TrimSuffix(remaining, "/attachments")
		if id, err := url.PathUnescape(strings.Trim(requestID, "/")); err == nil && id != "" {
			h.listRequestAttachments(w, r, id)
			return
		}
	}
	h.getLog(w, r)
}

func (h *Handler) handleLogsRoot(w http.ResponseWriter, r *http.Request) {
	// 2026-08-06: 与 handleLogs(带尾斜杠) 保持一致。无尾斜杠根路由
	// 此前缺少 nil-db 守卫，DB 不可用(no-DB 模式)时 listLogs 空指针 panic，
	// 恢复中间件将其转成 {"code":"panic"} 500。
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	h.listLogs(w, r)
}

// scanRequestListRow scans a row whose SELECT columns match requestLogsListCols
// (i.e. WITHOUT the outbound_body / outbound_msg_hashes / compression_meta
// JSONB blobs). Used by listLogs to keep the list payload small. The three
// omitted fields stay nil on the returned requestLogRow and, thanks to the
// `omitempty` JSON tags, never reach the client.
func scanRequestListRow(rows interface {
	Scan(dest ...any) error
}, withTraceSeq bool) (requestLogRow, error) {
	var l requestLogRow
	dest := []any{
		&l.Ts, &l.RequestID, &l.APIKeyID, &l.EndUserID,
		&l.ClientModel, &l.OutboundModel,
		&l.CredentialID, &l.CredentialLabel,
		&l.ProviderID, &l.ProviderName, &l.ProviderCode,
		&l.ClientProfile, &l.RequestMode,
		&l.PromptTokens, &l.CompletionTokens,
		&l.CacheReadTokens, &l.CacheWriteTokens, &l.TotalTokens,
		&l.CostUSD, &l.CostDisplay, &l.CostCurrency, &l.LatencyMs, &l.Success, &l.RequestStatus, &l.ErrorKind, &l.SearchText,
		&l.IdentityHash, &l.VirtualClientID, &l.VirtualIP, &l.VirtualMAC,
		&l.AffinityHit, &l.RequestChecksum, &l.ResponseChecksum,
		&l.TransformRuleID, &l.EgressProtocol, &l.FailureStage, &l.FailureDetailCode,
		&l.UpstreamFinishReason,
		&l.RequestPreview, &l.TransformSummary, &l.ResponsePreview,
		&l.StreamFirstChunkMs, &l.StreamChunkCount,
		&l.StreamDoneReceived, &l.StreamInterrupted, &l.StreamDoneSent,
		&l.UsageSource,
		&l.GwSessionID, &l.GwTaskID,
		&l.APIKeyPrefix, &l.APIKeyOwnerUser, &l.ApplicationCode,
		&l.CanonicalName,
		&l.CanonicalModel, &l.AgentName, &l.AgentType, &l.ClientProtocol,
		&l.ProviderModel, &l.CreditsCharged,
		// v3 session-level outbound body SUMMARY fields (small, kept for
		// the list UI's compression badge; the full JSONB bodies are only
		// loaded by scanRequestDetailRow for the detail drawer).
		&l.OutboundMsgCount, &l.OutboundTokenEst,
		&l.CompressionStrategy, &l.CompressionReason, &l.ParentRequestID,
		// 2026-07-01: attachment_count (migration 325)。
		&l.AttachmentCount,
		// 2026-08-06: session_titles.title join (see requestLogsJoins).
		&l.SessionTitle,
		&l.CustomerID,
		// V6-W1.6 R8 (migration 610): request class + due time (LAST fixed
		// columns; the conditional trace_seq append below stays after them).
		&l.RequestClass, &l.DueAt,
	}
	if withTraceSeq {
		dest = append(dest, &l.TraceSeq)
	}
	err := rows.Scan(dest...)
	return l, err
}

// (scanRequestLogRow / scanRequestDetailRow / requestLogsSelectCols
// historical aliases removed 2026-06-25: they were unused after the
// list/detail split and tripped golangci-lint's unused check.
//   - List path:  scanRequestListRow  + requestLogsListCols
//   - Detail path: inline Scan in getLog + requestLogsDetailCols
// The detail path inlines its Scan because it pulls two extra text columns
// (request_body / response_body) that are not part of requestLogRow.
// See docs/llm-gateway-go/perf/2026-06-24-request-logs-rollout.md.)

// buildModelFilterClause returns the boolean SQL (with $N placeholders) and
// bound arguments for an exact model-name filter.
//
// v is the canonical_name emitted by the model picker. It is matched exactly
// (case-sensitive `=`), never as a substring: canonical_name is lowercased by
// migration 396 and the picker echoes it verbatim, so the chosen value equals
// the stored canonical_name byte-for-byte. Matching with a substring ILIKE
// ('%v%') would wrongly fold "glm-5.2" together with "glm-5.2-pro" /
// "glm-5.2-flash" — the operator expects ONLY the selected model's requests.
//
// The three OR branches mirror the row's display semantics:
//  1. row has a canonical_id      → match that canonical's name exactly;
//  2. client_model has an active alias → match the alias' canonical name
//     exactly (model_aliases.raw_name is stored lowercase, compare against
//     lower(client_model));
//  3. fallback for rows with no canonical mapping → exact client_model.
func buildModelFilterClause(v string, argIdx int) (clause string, args []any) {
	clause = fmt.Sprintf(`(
		EXISTS (
			SELECT 1 FROM models_canonical mc
			WHERE mc.id = rl.canonical_id
			  AND mc.canonical_name = $%d
		)
		OR EXISTS (
			SELECT 1
			FROM model_aliases ma
			JOIN models_canonical mc ON mc.id = ma.canonical_id
			WHERE ma.raw_name = lower(rl.client_model)
			  AND ma.status = 'active'
			  AND mc.canonical_name = $%d
		)
		OR rl.client_model = $%d
	)`, argIdx, argIdx+1, argIdx+2)
	args = []any{v, v, v}
	return clause, args
}

// buildEndUserFilterClause 构造 `end_user_id` 过滤谓词。
//
// ★ 核心：**与排行侧共用 userIdentityExpr**（见上）——排行按它分组、过滤按它
//
//	等值匹配 ⇒ 卡片上的 request_count 与点进去看到的条数**一致**。
//
// 两条腿：
//
//	腿① 原值精确命中：rl.end_user_id = $n
//	     —— 为**旧链接/直链**保留：修复前界面显示的是原始 JSON，点它传过去的
//	        就是那整段 JSON ⇒ 没有腿①则所有历史书签/分享链接查不到东西。
//	腿② 身份表达式等值：userIdentityExpr = $n
//	     —— 覆盖 device_id / anonymous / 纯 id / 'unknown' 全部形态。
//
// 两条腿共用**同一个** $n（argIdx）⇒ 只绑一个参数。
func buildEndUserFilterClause(v string, argIdx int) (clause string, args []any) {
	return buildEndUserFilterClauseAs("rl", v, argIdx)
}

// buildEndUserFilterClauseAs 是带**表别名**的 end_user_id 谓词。
//
// ★ 别名形如 rl（canonical 视图）/ r（会话族原生源）——两套读面共用同一口径。
func buildEndUserFilterClauseAs(alias, v string, argIdx int) (clause string, args []any) {
	// ★ 表达式走**参数位**（%s）而不是拼进格式串 ⇒ 表达式里的 '%' 不会被
	//   当成格式动词。
	clause = fmt.Sprintf(`(
		%s.end_user_id = $%d
		OR %s = $%d
	)`, alias, argIdx, userIdentityExprAs(alias), argIdx)
	args = []any{v}
	return clause, args
}

// rankingDimensionFilters 是**五个排行维度**（除 model 外）的过滤值。
//
// ★ 抽成结构体（2026-11-23 用量趋势深链轮）：过滤值有两个来源
//
//	—— 日志端点从 *http.Request 读、用量趋势端点从 usageTrendFilters 读
//	⇒ 但**谓词的形状必须只有一份**（否则「日志页过滤」与「用量趋势过滤」
//	会各写一份、各自漂移）。
type rankingDimensionFilters struct {
	clientModel     string
	endUserID       string
	apiKeyPrefix    string
	applicationCode string
	taskType        string
	// clientName 是「**客户端身份**」过滤值（agent_name / client_profile /
	// identity_hash 前 8 位 ⇒ 见 internal/clientidentity）。
	//
	// ★★ 为什么**另起**一维而不复用 clientModel（2026-12-02 轮）：
	//
	//	client_model 列存的是**客户端请求的那个模型名**（不是客户端身份）
	//	⇒ 「Top 5 客户端」按它分组 ⇒ 卡片显示的其实是「Top 5 模型」
	//	⇒ 实测（211 现役，top-rankings v2）：top_clients 与 top_models
	//	  **几乎逐条一样**（claude-sonnet-5-5 / claude-opus-5-5 / …）
	//	⇒ ⇒ 「按客户端筛选」必须有一个**真的按客户端身份**的口径。
	//
	// ★ 两者的关系：**不是**改名的关系，是**两个维度**：
	//   · client_model = 客户端请求的模型（模型维度的一个来源）
	//   · client_name  = 客户端身份（zcode / go-client / pi / …）
	// ⇒ ⇒ 两个过滤值**都**保留：老链接（?client_model=…）继续按模型过滤，
	//   新链接（?client_name=…）按客户端身份过滤。
	clientName string
}

// empty —— 六维是否**一个都没设**。
//
// ★ 用处（用量趋势端点）：六维只在**明细档**（会话族原生源）才有这些列 ⇒
//
//	设了任意一维就必须换读面，否则筛选要么报错、要么被静默忽略。
func (f rankingDimensionFilters) empty() bool {
	return f.clientName == "" && f.clientModel == "" && f.endUserID == "" &&
		f.apiKeyPrefix == "" && f.applicationCode == "" && f.taskType == ""
}

// rankingDimensionFiltersFromRequest 从请求 query 读六维过滤值。
func rankingDimensionFiltersFromRequest(r *http.Request) rankingDimensionFilters {
	return rankingDimensionFilters{
		clientName:      strings.TrimSpace(queryString(r, "client_name")),
		clientModel:     strings.TrimSpace(queryString(r, "client_model")),
		endUserID:       strings.TrimSpace(queryString(r, "end_user_id")),
		apiKeyPrefix:    strings.TrimSpace(queryString(r, "api_key_prefix")),
		applicationCode: strings.TrimSpace(queryString(r, "application_code")),
		taskType:        strings.TrimSpace(queryString(r, "task_type")),
	}
}

// buildRankingDimensionClausesFor —— 五维谓词的**唯一渲染处**（按表别名）。
//
// ★ alias 说明：
//
//	· "rl" = canonical 视图 request_logs_with_current_month（排行/日志侧）
//	· "r"  = 会话族原生源（用量趋势明细档，见 db.SessionFamilyTurnsSourceSQL）
//	⇒ 同一套身份口径在两个 FROM 源上复用 ⇒ 排行卡片上的名字 == 点进去的过滤值。
//
// # 为什么要抽成纯函数
//
//	① 让真库行为门能**直接调生产代码**拿到谓词，而不是在测试里重抄一遍 SQL
//	   —— 后者测的是「测试自己写的 SQL」，产品坏了测试照样绿（假绿）。
//	② 六维口径集中在一处：改一处不会漏另一处。
//	③ ★ 过滤值有两个来源（日志端点的 request / 用量趋势端点的 filters 结构体）
//	   ⇒ 谓词的**形状**必须只有一份（★ 2026-11-23 用量趋势深链轮）。
//
// # 各维度的匹配口径（每条都对着现网真实数据形态定，不是拍脑袋）
//
//	client_model      与排行侧共用 dimensionIdentityExprFor(alias, "client_model")
//	                  ⇒ 空串/NULL 归 'unknown'（排行侧也显示 'unknown'）⇒ 两侧一致。
//	end_user_id       与排行侧共用 userIdentityExprAs(alias) ⇒ 见 buildEndUserFilterClauseAs。
//	api_key_prefix    ★ **前缀**匹配而非等值匹配。排行侧 name 是
//	                  `ak.key_prefix || '...' || alias`，前端取 '...' 之前那段；
//	                  而 rl.api_key_prefix 存的是**掩码值**，且掩码长度可变
//	                  （211 实测：ak.key_prefix='sk-pi-autollm-21' ↔ 库里存
//	                  'sk-pi-autollm-21***'）⇒ 等值匹配对这类 key **命中 0 行**。
//	                  用 starts_with（不是 LIKE）：LIKE 把 '%'/'_' 当通配符，
//	                  语义不是「前缀」；PG 17 有 starts_with，语义精确。
//	application_code  与排行侧共用 dimensionIdentityExprFor(alias, "application_code")。
//	task_type         与排行侧共用 dimensionIdentityExprFor(alias, "task_type")
//	                  ⇒ ★ 实测现网 task_type 的**最大一组原值就是空串**
//	                    （66,638 行）⇒ 排行卡片第一行原本渲染成**空白**、
//	                    点击过去过滤值为空被后端忽略 ⇒ 落点是**未筛选的全量**
//	                    （与「过滤失效」同一种症状、另一条路径）⇒ 归 'unknown'
//	                    后既显示得出来、也点得出结果。
//
// ★ 这五列在 canonical 118 列契约里**全部存在**（end_user_id/task_type 来自
//
//	turns 臂，client_model/api_key_prefix/application_code 来自 details 臂）
//	⇒ native 源（列表路径实际用的 FROM 源）投影得到 ⇒ 不会「column does not exist」。
//
// 返回值里的 nextArgIdx 让调用方继续往后排占位符。
func buildRankingDimensionClausesFor(f rankingDimensionFilters, alias string, argIdx int) (clauses []string, args []any, nextArgIdx int) {
	nextArgIdx = argIdx
	// ★ 客户端身份（2026-12-02 轮）：与排行侧分组键**同一个表达式**
	//   （clientIdentityExprFor）⇒ 卡片上的 request_count 与点进去看到的条数
	//   逐条对得上 ⇒ 改一处必须想到另一处。
	if v := f.clientName; v != "" {
		clauses = append(clauses, fmt.Sprintf("%s = $%d", clientIdentityExprFor(alias), nextArgIdx))
		args = append(args, v)
		nextArgIdx++
	}
	if v := f.clientModel; v != "" {
		clauses = append(clauses, fmt.Sprintf("%s = $%d", dimensionIdentityExprFor(alias, "client_model"), nextArgIdx))
		args = append(args, v)
		nextArgIdx++
	}
	if v := f.endUserID; v != "" {
		clause, uargs := buildEndUserFilterClauseAs(alias, v, nextArgIdx)
		clauses = append(clauses, clause)
		args = append(args, uargs...)
		nextArgIdx += len(uargs)
	}
	if v := f.apiKeyPrefix; v != "" {
		clauses = append(clauses, fmt.Sprintf("starts_with(%s.api_key_prefix, $%d)", alias, nextArgIdx))
		args = append(args, v)
		nextArgIdx++
	}
	if v := f.applicationCode; v != "" {
		clauses = append(clauses, fmt.Sprintf("%s = $%d", dimensionIdentityExprFor(alias, "application_code"), nextArgIdx))
		args = append(args, v)
		nextArgIdx++
	}
	if v := f.taskType; v != "" {
		clauses = append(clauses, fmt.Sprintf("%s = $%d", dimensionIdentityExprFor(alias, "task_type"), nextArgIdx))
		args = append(args, v)
		nextArgIdx++
	}
	return clauses, args, nextArgIdx
}

// buildRankingDimensionFilterClauses 构造**排行榜六维度**（除 model 外）的过滤子句。
//
// ★ 这是日志端点（listLogs）的入口：从 request 读值 + rl 别名渲染。
//
//	谓词形状全部委托给 buildRankingDimensionClausesFor（★ 单一真相）。
func buildRankingDimensionFilterClauses(r *http.Request, argIdx int) (clauses []string, args []any, nextArgIdx int) {
	return buildRankingDimensionClausesFor(rankingDimensionFiltersFromRequest(r), "rl", argIdx)
}

// listLogsSerialPlanSQL 在 listLogs 的只读事务里把本 handler 三条语句
// （COUNT+SUM 聚合 / by_model 分组 / 分页页查询）的并行度压到 0。
//
// ★ set_config 第三参 **必须是 true**（SET LOCAL 语义）：pgxpool 连接是
// 复用的，is_local=false 的会话级 SET 会把「关并行」泄漏给下一个租用者
// （全局副作用，FIXME-14377 实测串行对部分大会话查询 2.4× 变慢
// ⇒ 不能全局化）。true ⇒ commit/rollback 自动还原。
// 完整因果链与实测数字见 listLogs 内的事务注释；门
// admin/logs_serial_plan_test.go 钉住本常量的字节形态（含 is_local=true）。
const listLogsSerialPlanSQL = `SELECT set_config('max_parallel_workers_per_gather', '0', true)`

// listLogsUsesProbeArm 报告本次请求的 FROM 源是否带探测臂（第三臂）。
//
// 只有显式 include_probe=1 或 lane=all 才带。lane=probe / probe_history 是
// 「业务表上的历史探测行」视图（U4）：两臂业务源 + probeRequestFilter——
// 把它算进来会让 resolveLogsTrafficLanePredicate(lane, includeProbe=true)
// 返回空谓词，历史探测视图就变成了全量流量。
func listLogsUsesProbeArm(lane string, includeProbe bool) bool {
	return includeProbe || lane == "all"
}

// listLogsQueryTimeout 是 listLogs **整个** handler（聚合 / 分组 / 分页三条语句
// 共用）的预算。含探测时是三源 UNION（业务热表 ∪ 业务父表 ∪ 探测臂），宽窗下
// 仍比纯业务慢数倍 ⇒ 给更宽的预算。
//
// ★ 2026-11-25：这是**兜底**，不是靠它撑住慢查询。真正的 60s 超时已在两处根修
// （见 listLogs 头注）；修后日级窗口 0.4s 量级、30 天含探测三条语句合计 ~22s。
func listLogsQueryTimeout(includeProbe bool) time.Duration {
	if includeProbe {
		return 120 * time.Second
	}
	return 60 * time.Second
}

func (h *Handler) listLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	// The list query joins the hot metadata view with provider/model/title
	// projections. A 5s budget caused valid historical windows to return 500
	// while the underlying request-log count remained healthy under load.
	//
	// 2026-11-25 超时根修（211 生产实证，EXPLAIN ANALYZE 逐节点定位）：
	// 「60 秒不够」只是表象。真因是月分区统计信息陈旧 ⇒ 冷分区被估成 3 行 ⇒
	// details 连接退化成 Nested Loop + Join Filter（单条语句 1 亿次比较、26~38s）
	// ⇒ 已在两处根修：查询形状（db.SessionFamilyTurnsSourceWindowedSQL 的
	// details 单行点查）与统计新鲜度（PartitionManager 的月分区 analyze 设置
	// 巡检）。日级窗口实测 26~38s → 0.4s。
	//
	// ★ 同日撤掉上一版的「探测流量窗口自动截断到 12h」：它以 `end` 为锚向前推
	//   `start`，而日历型预设（今天 / 昨天 / 近 N 天 / 本月）的 `end` 是**当天结束
	//   时刻（未来）** ⇒ 截出来的窗口整体落在未来 ⇒ 必然 0 行（211 日志逐字坐实：
	//   original_hours=23.99 → new_start=end-12h → count=0）。它压住超时的代价是
	//   让这些范围**永远没有数据**。查询本身修好之后不再需要它。
	lane := strings.ToLower(strings.TrimSpace(queryString(r, "lane")))
	includeProbe := queryBool(r, "include_probe")
	// withProbeArm：FROM 源是否带探测臂（第三臂）。只有显式 include_probe 或
	// lane=all 才带——**不含** lane=probe/probe_history（那是「业务表上的历史探测
	// 行」视图：两臂业务源 + probeRequestFilter，U4 语义）。
	//
	// ★ 2026-11-25 回归修复：上一版为了「提前算超时」把 includeProbe 写成
	//   `include_probe || lane=all || lane=probe || lane=probe_history` ⇒ 历史探测
	//   车道被换成三臂全量源、且 resolveLogsTrafficLanePredicate(lane, true) 返回
	//   空谓词 ⇒ 「历史探测」视图显示的是**全部流量**。本行恢复原始口径。
	withProbeArm := listLogsUsesProbeArm(lane, includeProbe)
	queryTimeout := listLogsQueryTimeout(withProbeArm)

	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()

	now := time.Now().UTC()
	start := parseQueryTime(r, "from", now.Add(-24*time.Hour))
	end := parseQueryTime(r, "to", now)
	start, end = clampQueryWindowForTenant(start, end, GetTenantID(r))

	page := queryInt(r, "page", 1)
	if page < 1 {
		page = 1
	}
	pageSize := queryInt(r, "page_size", 100)
	if pageSize < 1 {
		pageSize = 100
	}
	if pageSize > 500 {
		pageSize = 500
	}

	// ★★ R181 轮：★ 列表路径改走**带分区键下界的原生形态** ⇒ ⇒ PG 能做
	// 月分区裁剪（详见 logsSourceFromSQLWindowed 的头注：canonical 视图的
	// 118 列投影被冻结 ⇒ 视图形态下裁剪不可达）。
	// ★★ 参数编号因此整体后移两位：★ $1/$2 = partition_date 上下界（在 FROM
	// 子查询里用），★ $3/$4 = ts 窗口，★ $5… = 过滤条件。
	// ★★ 口径不变：★ partition_date = calendarDate(ts)（所有写入方都用它）⇒ ⇒
	// partition_date 谓词是 ts 谓词的**蕴含条件**⇒ ⇒ **不丢行**；
	// ★ 真正的精确过滤仍由 ts 谓词做（partition_date 只是裁剪用的下界）。
	pdFrom, pdTo := sessionPartitionDateBounds(start, end)
	clauses := []string{"rl.ts >= $3", "rl.ts <= $4"}
	args := []any{pdFrom, pdTo, start, end}
	argIdx := 5

	addFilter := func(clause string, val any) {
		clauses = append(clauses, fmt.Sprintf(clause, argIdx))
		args = append(args, val)
		argIdx++
	}

	// tenant_admin callers are scoped by the request log's own tenant.
	// API keys may be missing or deleted for historical rows, so requiring
	// ak.tenant_id here would hide valid metadata and make list/detail differ.
	if IsTenantAdmin(r) {
		addFilter("rl.tenant_id = $%d", GetTenantID(r))
	}

	if v := queryIntPtr(r, "api_key_id"); v != nil {
		addFilter("rl.api_key_id = $%d", *v)
	}
	// 用户详情抽屉「在日志中查看全部」只按请求行上的账号列过滤。
	// 不用 ak.owner_user：super_admin 的 COUNT/聚合故意不 JOIN api_keys。
	if v := strings.TrimSpace(queryString(r, "owner_user")); v != "" {
		addFilter("rl.api_key_owner_user = $%d", v)
	}
	if v := strings.TrimSpace(queryString(r, "request_id")); v != "" {
		addFilter("rl.request_id = $%d", v)
	}
	if v := queryIntPtr(r, "provider_id"); v != nil {
		addFilter("rl.provider_id = $%d", *v)
	}
	requestClass := strings.TrimSpace(queryString(r, "request_class"))
	if requestClass != "" {
		if requestClass != "immediate" && requestClass != "scheduled" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "request_class must be 'immediate' or 'scheduled'", nil)
			return
		}
		addFilter("rl.request_class = $%d", requestClass)
	}

	if v := queryIntPtr(r, "credential_id"); v != nil {
		addFilter("rl.credential_id = $%d", *v)
	}
	if v := strings.TrimSpace(queryString(r, "identity_hash")); v != "" {
		addFilter("rl.identity_hash = $%d", v)
	}
	if v := strings.TrimSpace(queryString(r, "q")); v != "" {
		// G-5（2026-10-20 会话族审计）：词形搜索词**并联**一条全文检索腿，
		// 与迁移 887 的索引表达式 to_tsvector('simple', search_text) **逐字同形**
		// —— 不同形时 planner 静默不用那条索引（不报错，只是顺序扫描）。
		//
		// ★ 子串腿**永远保留**（OR 而不是 AND）：FTS 词元严格窄于子串
		//   （"eepseek" 是 "deepseekchat" 的子串但不是它的词元）⇒ 用 AND
		//   会砍掉子串召回，那是「破坏子串检索」。
		// ★ 不用 addFilter：全文形态要绑**两个**参数（ILIKE 侧绑 '%词%'，
		//   FTS 侧绑原词 —— plainto_tsquery 自己会切分与加引号），
		//   而 addFilter 只推进一个 argIdx。
		clause, qArgs := buildSessionSearchPredicate(v, argIdx)
		clauses = append(clauses, clause)
		args = append(args, qArgs...)
		argIdx += len(qArgs)
	}
	if v := strings.TrimSpace(queryString(r, "error_kind")); v != "" {
		addFilter("rl.error_kind = $%d", v)
	}
	if v := strings.TrimSpace(queryString(r, "request_status")); v != "" {
		switch v {
		case "in_progress", "success", "failure", "rate_limited":
			clauses = append(clauses, fmt.Sprintf("(%s) = $%d", requestLogStatusExpr, argIdx))
			args = append(args, v)
			argIdx++
		default:
			respPkg.WriteJSONError(w, http.StatusBadRequest, "request_status must be 'in_progress', 'success', 'failure', or 'rate_limited'", nil)
			return
		}
	} else if v := queryOptionalBool(r, "success"); v != nil {
		status := "failure"
		if *v {
			status = "success"
		}
		clauses = append(clauses, fmt.Sprintf("(%s) = $%d", requestLogStatusExpr, argIdx))
		args = append(args, status)
		argIdx++
	}
	if v := queryIntPtr(r, "canonical_id"); v != nil {
		addFilter("rl.canonical_id = $%d", *v)
	}
	if v := strings.TrimSpace(queryString(r, "model")); v != "" {
		// 2026-08-29 FIX: exact match, NOT substring ILIKE.
		//
		// Before this fix the filter used `ILIKE '%' + v + '%'`, so selecting
		// "glm-5.2" also returned "glm-5.2-pro" / "glm-5.2-flash" / any
		// canonical_name or client_model merely *containing* the string. The
		// UI picker emits models_canonical.canonical_name verbatim, which is
		// lowercased by migration 396 — so the chosen value equals the stored
		// canonical_name byte-for-byte and an exact `=` match is safe and is
		// what the operator expects ("show ONLY this model's requests").
		clause, margs := buildModelFilterClause(v, argIdx)
		clauses = append(clauses, clause)
		args = append(args, margs...)
		argIdx += 3
	}
	// ── 排行榜六维度的其余五维（2026-11-23 补齐）────────────────────────
	//
	// ★ 这五个参数**此前一个都没有实现**：`/admin/usage-trends` 的排行卡片
	//   会带 `client_model` / `end_user_id` / `api_key_prefix` /
	//   `application_code` / `task_type` 跳到本页，而后端**原样忽略**它们
	//   ⇒ 跳过去看到的是**未筛选的全量请求**（实测：传一个根本不存在的值
	//   `ZZZ_NOT_A_REAL_USER_12345` 与传真值，返回的 100 条完全一样）。
	//   ⇒ 「点击进去可以看到详细的请求」此前**只有 model 一维成立**。
	//
	// 谓词构造集中在 buildRankingDimensionFilterClauses（纯函数）⇒ 真库行为门
	// 能直接调它验证命中，而不是在测试里重抄 SQL（那样测的是测试自己写的 SQL）。
	if rcClauses, rcArgs, nextIdx := buildRankingDimensionFilterClauses(r, argIdx); len(rcClauses) > 0 {
		clauses = append(clauses, rcClauses...)
		args = append(args, rcArgs...)
		argIdx = nextIdx
	}
	if v := strings.TrimSpace(queryString(r, "gw_session_id")); v != "" {
		addFilter("rl.gw_session_id = $%d", v)
	}
	if v := strings.TrimSpace(queryString(r, "gw_task_id")); v != "" {
		addFilter("rl.gw_task_id = $%d", v)
	}
	if v := strings.TrimSpace(queryString(r, "usage_source")); v != "" {
		// 'corrected' (CO-2, 2026-08-15) marks estimated rows backfilled
		// with real usage from a later write path.
		if v != "llm" && v != "estimated" && v != "corrected" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "usage_source must be 'llm', 'estimated' or 'corrected'", nil)
			return
		}
		addFilter("rl.usage_source = $%d", v)
	}
	if requestClass := strings.TrimSpace(queryString(r, "request_class")); requestClass != "" {
		if requestClass != "immediate" && requestClass != "scheduled" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "request_class must be 'immediate' or 'scheduled'", nil)
			return
		}
		addFilter("rl.request_class = $%d", requestClass)
	}

	// 2026-11-02 探测隔离：列表默认只业务（排除 origin_stage∈ProbeStages 等）。
	// include_probe=1 / lane=all 显式全量；lane=probe|probe_history 仅业务表
	// 历史探测（U4：与 /api/admin/probe/lane/requests 的「当前」语义分层）。
	// 2026-11-25: lane 和 includeProbe 已在函数开始处声明以支持动态超时
	if pred := resolveLogsTrafficLanePredicate(lane, includeProbe, "rl"); pred != "" {
		clauses = append(clauses, pred)
	}

	hasTaskFilter := strings.TrimSpace(queryString(r, "gw_task_id")) != ""
	hasSessionFilter := strings.TrimSpace(queryString(r, "gw_session_id")) != ""
	chrono := queryString(r, "chrono") == "1" || hasTaskFilter || hasSessionFilter
	orderBy := "rl.ts DESC"
	traceSeqInner := ""
	traceSeqOuter := ""
	if chrono {
		orderBy = "rl.ts ASC"
		traceSeqInner = ", ROW_NUMBER() OVER (ORDER BY rl.ts ASC) AS trace_seq"
		traceSeqOuter = ", rl.trace_seq"
	}

	where := strings.Join(clauses, " AND ")

	// 2026-11-25: 诊断日志——记录查询参数以便排查"query failed"根因
	queryStart := time.Now()
	slog.InfoContext(ctx, "admin listLogs query starting",
		"time_window_hours", end.Sub(start).Hours(),
		"page", page,
		"page_size", pageSize,
		"filter_count", len(clauses),
		"arg_count", len(args),
		"include_probe", includeProbe,
		"lane", lane,
		"tenant_id", GetTenantID(r),
		"is_tenant_admin", IsTenantAdmin(r),
	)

	// S3 波1（plan §4-S3）：FROM 源可在视图与 session_turns 原生投影间切换
	//（storage.admin_logs_native_turns_read，默认视图）。两种形态在 rl 别名下
	// 逐列同形，WHERE/JOIN/扫描零改动。全查询共用一次取值，保证 COUNT/聚合/
	// 分页列表读到同一行集。
	//
	// ★★★ R182 轮订正（★★ 注释已陈旧，会误导下一轮 ★★★）：★★
	// ★ R181 之后，**列表路径已经不再走这个开关**——★ 它固定走
	// ★ `logsSourceFromSQLWindowed(...)`（原生两臂 + 分区键下界）⇒ ⇒
	// ★ **本开关现在的真实作用范围收窄为【详情路径】**的形态选择
	// ★（见 `logsSourceFromSQL()` 与 `admin/logs_turns_source.go` 的头注）。
	// Super-admin path keeps the original narrow shape (no api_keys join —
	// api_keys is not needed for the row count or for the SUM aggregate and
	// adding it would inflate the query plan on the busiest list endpoint).
	// Tenant-admin path retains the LEFT JOIN against api_keys so the WHERE
	// clause on rl.tenant_id is matched by the same row set used for COUNT
	// and the SUM aggregate below.
	logsFrom := logsSourceFromSQLWindowed("$1", "$2")
	// 分页页查询按臂取 top-K（见 listLogsPageInnerSQL）：与 logsFrom 的臂**同源**
	// （同一对构造函数），只是不预先 UNION 成一个整体。
	pageArms := dbpkg.SessionFamilyTurnsWindowedArms("$1", "$2")

	// 2026-11-21 统计口径对齐轮：包含探测模式（include_probe=1 / lane=all）的
	// 行集从「业务两臂摘掉 stage 过滤」升级为「业务两臂 ∪ 探测臂」。
	//
	// 为什么必须换源而不是只摘过滤：迁移 928 物理隔离后，当前探测落在
	// session_turns_probe_hot（窄表），业务两臂里根本没有它 ⇒ 摘过滤后的
	// 「全量」对隔离后的探测仍然是盲的，总请求永远小于供应商对账。
	// 探测臂（db.SessionFamilyProbeArmSourceSQL）把 probe_hot 按同一份 118 列
	// canonical 投影展开，并按 request_id 挂上 usage_facts 的探测费用（与供应商
	// 对账同源）⇒ 包含探测的总请求/总token/总费用对齐 board include_probes
	// 口径（usage_facts 全量 == 供应商对账全量）。业务两臂在本模式下不加
	// stage 过滤（lane=all 原语义，隔离前的历史 marker 行照样在场）。
	// $3/$4 复用列表的 ts 窗口参数（探测臂 ts 谓词 + usage_facts occurred_at 界）。
	if withProbeArm {
		logsFrom = dbpkg.SessionFamilyTurnsSourceWindowedAllSQL("$1", "$2", "$3", "$4") + " rl"
		pageArms = dbpkg.SessionFamilyTurnsAllWindowedArms("$1", "$2", "$3", "$4")
	}

	// ★★ 2026-11-23 request-logs「有 count 无 items」根修（211 生产 53100 实证）：★★
	//
	// 本 handler 的三条语句（COUNT+SUM 聚合 / by_model 分组 / 分页页查询）全部走
	// **同一只读事务**，事务内第一条语句把 `max_parallel_workers_per_gather`
	// 压到 0（SET LOCAL，commit/rollback 自动还原）⇒ 强制串行计划。
	//
	// # 为什么（完整因果链，非推断）
	//
	//	① 211 的 acc-pg17 容器 /dev/shm 仅 64MB，且常态水位 ~35-37MB
	//	  （大量滞留 PostgreSQL.* DSM 段——并行 worker FATAL 后留下的孤儿段）。
	//	② 页查询（top-N 排序 + 5 维 JOIN）被 planner 选成 Gather Merge（2 worker）；
	//	  worker 启动时要 DSM resize 8MB ⇒ `could not resize shared memory segment
	//	  ... No space left on device (SQLSTATE 53100)`。
	//	③ pgx 游标在 Next() 中途死亡 ⇒ 旧代码只打 WARN ⇒ **返回 200 + items=[]**，
	//	  而 COUNT 聚合（串行或幸运）照常成功 ⇒ 前端拿到 count=66235 + items=[]
	//	  ⇒ 用户看到「查询到 66235 条记录，但无法正常显示」（2026-11-23 02:46 报障）。
	//	④ 211 实测 3/3 复现（slot-b 日志同一条 53100，count=66390）；psql 直跑
	//	  同一 SQL 偶尔成功（DSM 水位瞬时有余）⇒ 症状「时好时坏」。
	//
	// # 为什么关并行（而不是加大 /dev/shm）
	//
	//	加大容器 ShmSize 需重建 PG 容器（2026-11-20 matrix 轮已登记为 owner
	//	决策项，L2）；代码侧先例：turn_writer（advisory-lock 事务同款 set_config，
	//	2026-09-24 252 实测「每次写轮次的 DSM 段分配是 53100/worker FATAL 的主源」）
	//	与 serialRefreshViews（357 族，2026-11-20 matrix 同族 53100）。
	//	串行代价实测（211 acc-pg17，同 SQL EXPLAIN ANALYZE，缓存热）：
	//	并行 380ms（Gather Merge，2 worker）⇒ 串行 805ms（0 并行节点），
	//	远在 30s 预算内 —— 拿 ~0.4s 换掉一个确定性生产故障，值得。
	//
	// # 为什么是事务内 set_config（而不是会话级 SET / 连接池默认值）
	//
	//	pgxpool 连接复用，会话级 SET 会**泄漏给下一个租用者**（全局关并行的
	//	副作用，FIXME-14377 实测对部分大查询 2.4× 变慢）；SET LOCAL 只覆盖本
	//	事务的三条语句，归还连接时并行度恢复默认。
	tx, txErr := h.db.Begin(ctx)
	if txErr != nil {
		slog.ErrorContext(ctx, "admin listLogs transaction begin failed",
			"error", txErr.Error(),
			"elapsed_ms", time.Since(queryStart).Milliseconds(),
		)
		writeInternalErr(w, "query failed", txErr)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }() // 只读事务；Commit 成功后 Rollback 是无害的 ErrTxClosed
	if _, txErr := tx.Exec(ctx, listLogsSerialPlanSQL); txErr != nil {
		slog.ErrorContext(ctx, "admin listLogs set_config (serial plan) failed",
			"error", txErr.Error(),
			"sql", listLogsSerialPlanSQL,
			"elapsed_ms", time.Since(queryStart).Milliseconds(),
		)
		writeInternalWriteErr(w, "query within transaction failed", txErr)
		return
	}

	// 2026-10-20（复核轮 §5.12）：COUNT 与 SUM 合并为**一次**聚合。
	//
	// 此前对**同一行集**做了两次独立扫描（一条 COUNT、一条 SUM），而
	// canonical 视图的扫描代价与窗口内行集大小成正比 ⇒ 每读一次列表页，
	// 窗口内的行集就被过**两遍**。合并后一条聚合同时给出 count 与各 SUM
	// ⇒ 只过一遍（执行次数 2 → 1）。
	//
	// ⚠ **失败语义必须保持**：旧行为是「SUM 失败 ⇒ 聚合字段回零、页照常出」
	//   （COUNT 失败才 500）。所以聚合失败时退回**单独**的 COUNT 查询，
	//   聚合字段仍然保持零值；COUNT 也失败才是 500。
	//
	// ⚠ **口径不变**：COUNT 与 SUM 用的是同一 FROM/WHERE 与同一组参数
	//   （tenant_admin 路径两者都带 api_keys 的 LEFT JOIN；super_admin 路径
	//   两者都不带）⇒ 合并查询里的 COUNT(*) 与旧 COUNT 查询**逐字等价**。
	var count int
	var agg requestLogAggregate
	var (
		promptSum     int64
		completionSum int64
		cacheReadSum  int64
		cacheWriteSum int64
		totalTokens   int64
		costSum       float64
		creditsSum    int64
	)
	aggSelect := `
		SELECT
			COUNT(*),
			COALESCE(SUM(rl.prompt_tokens), 0)::bigint,
			COALESCE(SUM(rl.completion_tokens), 0)::bigint,
			COALESCE(SUM(rl.cache_read_tokens), 0)::bigint,
			COALESCE(SUM(rl.cache_write_tokens), 0)::bigint,
			COALESCE(SUM(rl.total_tokens), 0)::bigint,
			COALESCE(SUM(rl.cost_usd), 0)::float8,
			COALESCE(SUM(rl.credits_charged), 0)::bigint
		`
	var aggFromSQL string
	if IsTenantAdmin(r) {
		aggFromSQL = " FROM " + logsFrom + " LEFT JOIN api_keys ak ON ak.id = rl.api_key_id WHERE " + where
	} else {
		aggFromSQL = " FROM " + logsFrom + " WHERE " + where
	}
	// ★ 2026-11-23：本查询走串行事务（见上方 listLogsSerialPlanSQL 处注释）。
	aggStart := time.Now()
	if err := tx.QueryRow(ctx, aggSelect+aggFromSQL, args...).Scan(
		&count, &promptSum, &completionSum, &cacheReadSum, &cacheWriteSum,
		&totalTokens, &costSum, &creditsSum,
	); err != nil {
		slog.Warn("admin listLogs aggregate scan failed",
			"err", err.Error(),
			"arg_count", len(args),
			"elapsed_ms", time.Since(aggStart).Milliseconds(),
		)
		// ★ 2026-11-25：请求已被取消 / 预算已耗尽时，**不要**再拿同一个 ctx 去发
		//   回退 COUNT——它在已死的 ctx 上必然立刻失败，只会把「客户端离开 / 超时」
		//   记成一条 500「query failed」（211 日志实证：连续两次
		//   `aggregate scan failed: context canceled` → `count query failed: conn closed`）。
		if ctxErr := ctx.Err(); ctxErr != nil {
			writeListLogsContextDone(w, ctxErr, listLogsTimeoutMessage(queryTimeout, 0, withProbeArm))
			return
		}
		// 聚合失败：退回单独的 COUNT（页面的 count 与列表仍然可用，
		// 聚合字段保持零值）—— 与旧行为一致（旧：COUNT 失败即 500）。
		countSQL := "SELECT COUNT(*) FROM " + logsFrom + " WHERE " + where
		scope := "super_admin"
		if IsTenantAdmin(r) {
			countSQL = "SELECT COUNT(*) FROM " + logsFrom + " LEFT JOIN api_keys ak ON ak.id = rl.api_key_id WHERE " + where
			scope = "tenant"
		}
		countStart := time.Now()
		if err := tx.QueryRow(ctx, countSQL, args...).Scan(&count); err != nil {
			// 同上：预算在回退 COUNT 期间耗尽 ⇒ 如实报超时（503），不报 500。
			if ctxErr := ctx.Err(); ctxErr != nil {
				slog.Warn("admin listLogs count query aborted by request context",
					"scope", scope, "err", err.Error(), "ctx_err", ctxErr.Error(),
					"total_elapsed_ms", time.Since(queryStart).Milliseconds())
				writeListLogsContextDone(w, ctxErr, listLogsTimeoutMessage(queryTimeout, 0, withProbeArm))
				return
			}
			slog.Error("admin listLogs count query failed",
				"scope", scope,
				"error", err.Error(),
				"arg_count", len(args),
				"filter_count", len(clauses),
				"total_elapsed_ms", time.Since(queryStart).Milliseconds(),
				"count_elapsed_ms", time.Since(countStart).Milliseconds(),
			)
			writeInternalErr(w, "query failed", err)
			return
		}
		// Keep aggregate zero-valued; the page still renders list + count.
	} else {
		agg = requestLogAggregate{
			TotalRequests:    int64(count),
			PromptTokens:     &promptSum,
			CompletionTokens: &completionSum,
			CacheReadTokens:  &cacheReadSum,
			CacheWriteTokens: &cacheWriteSum,
			TotalTokens:      &totalTokens,
			CostUSD:          &costSum,
			CreditsCharged:   &creditsSum,
		}
	}

	// 2026-08-09: 当未指定具体模型筛选时，提供按模型分组的统计数据。
	// 这让前端可以在统计卡片中展示不同模型的请求次数和token量分布。
	//
	// 2026-08-09 audit fix: 分组必须与列表/详情使用相同的 canonical 归并
	// 语义，否则同一模型会被拆成多张卡（历史分区 canonical_model 可能为
	// NULL，只能通过 canonical_id JOIN models_canonical 解析）。这里通过
	// LEFT JOIN models_canonical mc 取 mc.canonical_name 作为首选模型名，
	// 与 requestLogsJoins 的展示口径一致。
	//
	// 另外分组查询会在 5s 处理器预算内再做一次行集遍历。宽时间窗（超过
	// 一个自然月）或未命中索引的过滤下，为保护列表主查询不超时，这里显式
	// 跳过分组。
	//
	// 2026-08-10: 由 7 天上调至 32 天。前端 thisMonth 预设最大跨度可达
	// 一个月（~31 天），此前 7 天窗口会让"按模板统计"在月度视图下静默为空。
	// 注：上方的 SUM 聚合对本行集本就无条件遍历（任意窗口），月度 GROUP BY
	// 与其成本同量级；此上限仅兜底 thisYear / 自定义超长窗口。
	modelFilterSpecified := strings.TrimSpace(queryString(r, "model")) != "" ||
		queryIntPtr(r, "canonical_id") != nil
	timeSpan := end.Sub(start)
	if shouldRunByModel(modelFilterSpecified, count, timeSpan) {
		// 与 aggFromSQL 同构，额外 JOIN models_canonical 以解析 canonical 名。
		// tenant_admin 路径保留 api_keys JOIN 以匹配同一行集。
		var byModelFromSQL string
		if IsTenantAdmin(r) {
			byModelFromSQL = " FROM " + logsFrom +
				" LEFT JOIN api_keys ak ON ak.id = rl.api_key_id" +
				" LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id WHERE " + where
		} else {
			byModelFromSQL = " FROM " + logsFrom +
				" LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id WHERE " + where
		}
		modelExpr := `COALESCE(mc.canonical_name, rl.canonical_model, rl.client_model, '未知')`
		byModelSQL := `
				SELECT ` + modelExpr + ` AS model,
					COUNT(*) AS requests,
					COALESCE(SUM(rl.prompt_tokens), 0)::bigint AS prompt_tokens,
					COALESCE(SUM(rl.completion_tokens), 0)::bigint AS completion_tokens,
					COALESCE(SUM(rl.total_tokens), 0)::bigint AS total_tokens,
					COALESCE(SUM(rl.cost_usd), 0)::float8 AS cost_usd
				` + byModelFromSQL + `
				GROUP BY ` + modelExpr + `
				ORDER BY requests DESC
				LIMIT 20
			`
		byModelRows, err := tx.Query(ctx, byModelSQL, args...)
		if err != nil {
			slog.Warn("admin listLogs by_model aggregate failed", "err", err.Error())
		} else {
			byModel := make([]modelAggregate, 0)
			for byModelRows.Next() {
				var m modelAggregate
				if err := byModelRows.Scan(&m.Model, &m.Requests, &m.PromptTokens, &m.CompletionTokens, &m.TotalTokens, &m.CostUSD); err != nil {
					slog.Warn("admin listLogs by_model scan failed", "err", err.Error())
					continue
				}
				byModel = append(byModel, m)
			}
			// 2026-08-09 audit fix: 游标中途出错必须显式检查，否则会返回
			// 残缺的 by_model 并被前端当作完整分布展示。出错时整体省略。
			if err := byModelRows.Err(); err != nil {
				slog.Warn("admin listLogs by_model rows.Err after iteration", "err", err.Error())
				agg.ByModel = nil
			} else if len(byModel) > 0 {
				agg.ByModel = byModel
			}
			// ★ 2026-11-23 串行事务：pgx 事务持有单连接，游标必须先关闭才能
			// 在同一事务里发下一条语句（分页页查询）。旧的 `defer Close` 配合
			// 连接池（每条语句各自租连接）成立，配事务不成立。
			byModelRows.Close()
		}
	}

	offset := (page - 1) * pageSize
	// 分页参数（接在过滤参数之后）：非脉络模式下依次是 $K（每臂 top-K 的 K）、
	// $limit、$offset；脉络模式（整体形态）只有 $limit、$offset。
	var listArgs []any
	var limitIdx, offsetIdx int
	if chrono {
		// 脉络模式：trace_seq 是全局名次 ⇒ 必须用整体形态（见 listLogsPageInnerSQL）。
		pageArms = nil
		listArgs = append(append([]any{}, args...), pageSize, offset)
		limitIdx, offsetIdx = argIdx, argIdx+1
	} else {
		listArgs = append(append([]any{}, args...), offset+pageSize, pageSize, offset)
		limitIdx, offsetIdx = argIdx+1, argIdx+2
	}

	// Use the slimmed column list (requestLogsListCols) for the list
	// endpoint: omit outbound_body / outbound_msg_hashes / compression_meta
	// JSONB blobs. Those are only loaded by the detail drawer via getLog.
	// 2026-07-06: 使用视图查询，避免遗漏 hot 表数据（migration 341）
	// 2026-08-06 perf: LATERAL mo_pick 会随外层行数逐行执行。原查询在
	// WHERE 之后对全部命中行做 JOIN 再 LIMIT，导致 LATERAL 对数千行各跑
	// 一次 provider_models 全表扫描（实测 9.9s，接口 5s 超时）。改为两段式：
	// 先在内层子查询按 ts 排序 LIMIT 截断到一页（只取 rl.* 窄列），
	// 外层再对少量行做辅助表 LEFT JOIN + LATERAL。
	innerSQL := listLogsPageInnerSQL(listLogsPageQuery{
		Arms:          pageArms,
		WholeSource:   logsFrom,
		Where:         where,
		OrderBy:       orderBy,
		TraceSeqInner: traceSeqInner,
		LimitIdx:      limitIdx,
		OffsetIdx:     offsetIdx,
	})
	listQueryStart := time.Now()
	rows, err := tx.Query(ctx, fmt.Sprintf(`
		SELECT %s%s
		FROM (%s) rl
		%s
		ORDER BY %s
	`, requestLogsListCols, traceSeqOuter, innerSQL, requestLogsJoins, orderBy), listArgs...)
	if err != nil {
		slog.Error("admin listLogs page query failed",
			"error", err.Error(),
			"arg_count", len(listArgs),
			"expected_count", count,
			"page", page,
			"page_size", pageSize,
			"offset", offset,
			"include_probe", includeProbe,
			"lane", lane,
			"filter_count", len(clauses),
			"list_query_elapsed_ms", time.Since(listQueryStart).Milliseconds(),
			"total_elapsed_ms", time.Since(queryStart).Milliseconds(),
		)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "query failed", nil)
		return
	}
	defer rows.Close()

	items := make([]requestLogRow, 0)
	scanErrCount := 0
	for rows.Next() {
		l, err := scanRequestListRow(rows, chrono)
		if err != nil {
			// 2026-07-16 fix: 之前这里 silent continue,导致 mid-stream 错误
			// (例如 attachments 列出现 JSON null 触发 jsonb_array_length 抛错)
			// 静默吞掉,客户端拿到 items=[] 但 status=200 误以为查询成功.
			// 现在至少计数+日志,便于排查.
			scanErrCount++
			if scanErrCount <= 3 {
				slog.Warn("admin listLogs scan failed", "err", err.Error())
			}
			continue
		}
		items = append(items, l)
	}
	if err := rows.Err(); err != nil {
		// ★★ 2026-11-23 根修（211 生产实证）：游标中途死亡必须如实报错，
		// 不得静默返回 200 + items=[]。当日实证链：页查询被 planner 选成
		// Gather Merge（2 worker）⇒ acc-pg17 /dev/shm=64MB、水位 ~35MB ⇒
		// worker DSM resize 8MB 撞 SQLSTATE 53100 ⇒ pgx 游标在 Next() 中途
		// 死亡 ⇒ 旧代码这里只打 WARN 并照常 writeJSON ⇒ 前端拿到
		// count=66235 + items=[]，把「存储侧并行查询资源受限（可重试）」
		// 误报成「服务端数据格式问题，请联系管理员查日志」。
		// 文案三要素（错误如实返回纪律）：事实（已拿到几行 / 总数）、
		// 性质（存储侧故障）、处置（可重试）；驱动原文只进日志
		// （internal_error_guard 纪律：err.Error() 不上 wire）。
		slog.Error("admin listLogs rows iteration failed",
			"err", err.Error(), "items_returned", len(items), "count", count)

		// 2026-11-25: 超时错误提供更具体的用户指导，使用实际超时值
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "context deadline exceeded") {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, listLogsTimeoutMessage(queryTimeout, count, withProbeArm), nil)
		} else {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, fmt.Sprintf(
				"request log list query interrupted before completion: received %d of %d counted rows; storage-side error, retrying may help", len(items), count), nil)
		}
		return
	} else if scanErrCount > 0 {
		slog.Warn("admin listLogs completed with partial scan failures", "scan_err_count", scanErrCount, "items_returned", len(items), "count", count)
	}

	// 2026-11-22 fix: 当有 count 但所有行扫描都失败时，返回明确错误而非空列表。
	// 根因：数据格式问题（如 JSONB 字段异常）导致 scanRequestListRow 对所有行失败，
	// 但 COUNT 查询成功 ⇒ 前端看到 count>0 但 items=[] 误认为"无记录"。
	// 此时应返回 500 错误，明确告知这是服务端扫描失败，便于排查和修复。
	if len(items) == 0 && count > 0 && scanErrCount > 0 {
		slog.Error("admin listLogs all rows failed to scan",
			"count", count,
			"scan_err_count", scanErrCount,
			"page", page,
			"page_size", pageSize,
		)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, fmt.Sprintf("data scanning failed: found %d records but failed to parse any rows (scan errors: %d)", count, scanErrCount), nil)
		return
	}

	// ★ 2026-11-23 串行事务收尾：只读事务，Commit 失败不影响已读到的行集
	// （数据已在内存里），照常返回并在服务端留痕。
	if err := tx.Commit(ctx); err != nil {
		slog.Warn("admin listLogs serial-plan tx commit failed", "err", err.Error())
	}

	// 2026-11-25: 成功查询日志——记录性能指标以便分析慢查询模式
	totalElapsed := time.Since(queryStart)
	if totalElapsed > 5*time.Second {
		slog.WarnContext(ctx, "admin listLogs query slow",
			"total_elapsed_ms", totalElapsed.Milliseconds(),
			"count", count,
			"items_returned", len(items),
			"page", page,
			"page_size", pageSize,
			"filter_count", len(clauses),
		)
	} else {
		slog.InfoContext(ctx, "admin listLogs query completed",
			"total_elapsed_ms", totalElapsed.Milliseconds(),
			"count", count,
			"items_returned", len(items),
		)
	}

	// 2026-11-25: 诊断响应头（查询耗时 / 命中数 / 窗口跨度 / 是否含探测臂）。
	w.Header().Set("X-Query-Duration-Ms", fmt.Sprintf("%d", totalElapsed.Milliseconds()))
	w.Header().Set("X-Query-Count", fmt.Sprintf("%d", count))
	w.Header().Set("X-Query-Window-Hours", fmt.Sprintf("%.2f", end.Sub(start).Hours()))
	w.Header().Set("X-Query-Include-Probe", fmt.Sprintf("%v", withProbeArm))

	// U4：lane=probe|probe_history 读的是业务表历史探测行 ⇒ 响应显式标
	// source=history + lane=probe_history，避免与探测车道「当前」端点混淆。
	resp := map[string]any{
		"items":     items,
		"count":     count,
		"aggregate": agg,
	}
	if isLogsProbeHistoryLane(lane) {
		resp["source"] = "history"
		resp["lane"] = "probe_history"
	}
	// 2026-11-21 统计口径对齐轮：traffic_lane 显式回传当前探测口径
	// （business=不含探测（默认，== 内部对账）；all=包含探测（== 供应商对账）；
	// probe_history=历史探测）。前端徽标与跨面对拍都认这个字段。
	switch {
	case isLogsProbeHistoryLane(lane):
		resp["traffic_lane"] = "probe_history"
	case includeProbe || lane == "all":
		resp["traffic_lane"] = "all"
	default:
		resp["traffic_lane"] = "business"
	}

	// 2026-11-25: 回传**实际生效**的查询窗口（= 请求的 from/to，经租户窗钳制后的
	// 值）。调用方 / 验收可以据此确认「查的就是请求的窗口」——没有任何静默截断。
	resp["query_window_start"] = start
	resp["query_window_end"] = end

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// listLogsTimeoutMessage 是 listLogs 超时（预算耗尽）时给用户的文案：事实
// （预算多少秒、已统计多少条）＋ 处置（三个方向）。驱动原文只进日志。
func listLogsTimeoutMessage(timeout time.Duration, matched int, withProbeArm bool) string {
	secs := int(timeout.Seconds())
	if withProbeArm {
		return fmt.Sprintf("查询超时(%d秒，已统计%d条记录)。建议：1) 缩小时间窗口，2) 减少过滤条件，3) 或关闭「包含探测流量」后重试",
			secs, matched)
	}
	return fmt.Sprintf("查询超时(%d秒，已统计%d条记录)。建议：1) 缩小时间窗口，2) 减少过滤条件，3) 或添加更具体的过滤器",
		secs, matched)
}

// writeListLogsContextDone 在「请求上下文已结束」时收尾：
//   - 预算耗尽（DeadlineExceeded）⇒ 503 ＋ 超时文案（可重试、有处置建议）；
//   - 客户端已离开（Canceled）⇒ 不写响应——对端已经不在，写了也没人收；
//     如实记一条 Info，别让它以 500「query failed」的形态出现在错误日志里。
func writeListLogsContextDone(w http.ResponseWriter, ctxErr error, timeoutMsg string) {
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, timeoutMsg, nil)
		return
	}
	slog.Info("admin listLogs request abandoned by client", "ctx_err", ctxErr.Error())
}

// listLogsPageQuery 是 listLogsPageInnerSQL 的入参。
type listLogsPageQuery struct {
	// Arms：按臂取 top-K 时传各臂（自带括号、不带别名）；nil ⇒ 用 WholeSource
	// 的整体形态。
	Arms []string
	// WholeSource：整体形态的 FROM 源（带 ` rl` 别名）。
	WholeSource string
	Where       string
	OrderBy     string
	// TraceSeqInner：脉络模式下追加在 SELECT 里的 trace_seq 表达式（含前导逗号），
	// 非脉络模式为空。
	TraceSeqInner string
	// LimitIdx / OffsetIdx 是 limit / offset 两个参数的下标。按臂 top-K 形态下
	// 每臂上界 K 是**单独一个参数**，占 LimitIdx 的前一位（调用方把 K 排在
	// limit / offset 之前）。
	LimitIdx  int
	OffsetIdx int
}

// listLogsPageInnerSQL 渲染分页页查询的内层（JOIN 辅助表之前的那一层）。
//
// ★ 2026-11-25：非脉络模式下改成「**每臂先取 top-K，再归并**」。
//
// 原形态是「先把各臂 UNION ALL 成一个整体，WHERE 过滤后整体排序，再 LIMIT」
// ⇒ 列表只要一页 50 行，却必须把**窗口内全部命中行**物化（118 列投影 ＋
// details 点查）再排序。211 实测 30 天含探测：35 万行业务行 + 12 万行探测行，
// 页查询 7.7s——而它最终只输出 50 行。
//
// 新形态：每个臂自己 `WHERE … ORDER BY ts DESC LIMIT K`（K = offset + 页大小），
// 再 UNION ALL、整体排序、LIMIT/OFFSET。
//
// # 为什么等价（不是近似）
//
// 整体按 ts DESC 的前 K 行，必然也是**它所在那个臂**的前 K 行（它是整体的
// 前 K ⇒ 在自己臂内按同样的序排，名次只会更靠前）⇒ 各臂前 K 行的并集 ⊇ 整体
// 前 K 行；多出来的行在归并排序后被 LIMIT/OFFSET 截掉。过滤谓词逐臂**原样**
// 施加（UNION ALL 的行 = 各臂行的拼接，谓词对每行的作用与施加在哪一层无关）。
// `ts` 相同的行之间顺序本就不确定，两种形态都只保证「按 ts DESC 的一页」。
//
// # 代价为什么变小
//
//	臂内带上界 K 之后，规划器可以走「按 ts 索引倒序扫描＋逐行过滤、取满 K 行
//	即停」（或退一步做有界的 top-N 堆排）⇒ 无过滤时页查询的代价与**窗口内
//	总行数无关**，只与 K 有关。
//
// # 为什么脉络模式（chrono）不用它
//
//	trace_seq = ROW_NUMBER() OVER (ORDER BY rl.ts ASC) 是**全局**名次，必须先有
//	完整行集才能编号；在各臂截断后的并集上编号得到的是「并集内名次」，翻到
//	第 2 页起就错了。所以 chrono 保持整体形态。
func listLogsPageInnerSQL(q listLogsPageQuery) string {
	if len(q.Arms) == 0 {
		return fmt.Sprintf(`
		SELECT rl.*%s
		FROM %s
		WHERE %s
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, q.TraceSeqInner, q.WholeSource, q.Where, q.OrderBy, q.LimitIdx, q.OffsetIdx)
	}
	perArm := make([]string, len(q.Arms))
	for i, arm := range q.Arms {
		perArm[i] = fmt.Sprintf(`(SELECT rl.* FROM %s rl WHERE %s ORDER BY %s LIMIT $%d)`,
			arm, q.Where, q.OrderBy, q.LimitIdx-1)
	}
	return fmt.Sprintf(`
		SELECT rl.*
		FROM (
			%s
		) rl
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, strings.Join(perArm, "\n\t\t\tUNION ALL\n\t\t\t"), q.OrderBy, q.LimitIdx, q.OffsetIdx)
}

func (h *Handler) getLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	requestID, err := url.PathUnescape(strings.Trim(r.URL.Path[len("/api/logs/"):], "/"))
	if err != nil || requestID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request id", nil)
		return
	}
	omitBody := r.URL.Query().Get("omit_body") == "1" || r.URL.Query().Get("omit_body") == "true"

	// 2026-08-17 BUGFIX: extend outer ctx to 30s for cold-path defense.
	//
	// Why 30s: dashboard "实时请求流 → 点击请求" 是高频路径（24h 内 hot 表命中，
	// 实测 < 100ms），但用户偶尔点"老请求"会触发 Citus columnar scan，
	// 单 ID 查询可能 30s+（heap idx 无法用，planner 必须 ColumnarScan 全表 +
	// 反压 JSONB chunk group）。把外层 ctx 设为 30s 是给冷路径留余量，
	// nginx proxy_read_timeout 默认 1200s 不受影响。
	//
	// 为什么不直接用 r.Context()：保留独立 ctx 让两端都能 slog 监控超时事件
	// （fetchRequestBodies 也会走自己的 hot/cold ctx 而非继承本 ctx）。
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	var detail requestLogDetail

	// Detail drawer needs the full payload including outbound_body /
	// outbound_msg_hashes / compression_meta, so use requestLogsDetailCols
	// (NOT the slimmed requestLogsListCols used by the list endpoint).
	// 2026-07-21 Ticket #11: Added LEFT JOIN to request_logs_bodies_with_current_month
	// to retrieve full request_body and response_body (moved to separate table in #10).
	// COALESCE ensures backwards compatibility with old data still in request_logs_hot.
	// 2026-07-06: 使用视图查询，避免遗漏 hot 表数据（migration 341）
	// 2026-07-23 BUGFIX: request_id 是唯一标识，JOIN 只需匹配 request_id
	//
	// 2026-08-17 BUGFIX: dashboard "实时请求流 → 点击请求" 报 "query failed"
	// (HTTP 500 + db_error "timeout: context deadline exceeded")。
	// 根因：_request_logs_bodies 的 2026_08 月分区是 Citus columnar (2020 MB)，
	// 不支持 btree 索引，planner 必须 ColumnarScan + 反压 JSONB chunk group，
	// 单 ID 查询 30s+ timeout，把 getLog 5s context 打爆。dashboard 实时流命中的
	// 请求体仍在 _request_logs_bodies_hot（heap, <1ms），与 columnar 同走一个视图
	// UNION ALL 被迫全表扫描。
	//
	// 修复策略：把 body JOIN 从主查询剥离，拆成两步：
	//   (1) 主查询只读 request_logs_with_current_month（metadata + 主表内嵌 body）
	//   (2) 若主表内嵌 body 为空（hot 表已迁移 body 列到 sibling 表），
	//       单独查 body：先 _request_logs_bodies_hot（idx 命中，<1ms），
	//       找不到再回退到 _request_logs_bodies 视图（columnar，慢但可走 20s ctx）。
	// 这样 dashboard 实时流（24h 内请求）走 hot fast path，不会再 5s timeout。
	//
	// 2026-10-18 (S4 停写回归修复)：旧实现把两个 id 的匹配写成单条 OR
	// 谓词（request_id 与 client_request_id 各 = $1 再 OR），在 734 视图上
	// 会让 planner 放弃 idx_session_turns(_hot)_request —— session 家族没有
	// client_request_id 索引，OR 只能退化为对全部 session_turns 月分区的
	// 顺序扫描（154 实测 2026_09+2026_10 ≈ 100 万行 / 3.8GB，30s ctx 必超时）。
	// S4 停写后新请求只落 session 家族，于是 /api/logs/:id 对每个新请求都
	// 500（request-detail 页核心数据全空）。拆法与 unified_detail.go
	// loadRequestLogMeta 的 2026-08-27 优化同构：两段顺序查询，各自的纯
	// 等值谓词可下推进视图全部分支走索引；client_request_id 腿的索引由
	// 迁移 874（idx_session_turns_client_request_id 部分索引）补齐。
	// 语义不变：request_id 命中优先于 client_request_id 命中（拆分天然
	// 保序），段内仍按 ts DESC。
	scanDetailRow := func(whereLeg string) error {
		// ★★ R181 轮（第 ⑨ 项）：★ 详情路径**两阶段化** ⇒ LIMIT 先于 JOIN 生效。
		//
		// ★ 原形态的问题：★ `ORDER BY rl.ts DESC LIMIT 1` 写在 JOIN **之后** ⇒
		// ★ planner 必须先为**每一个候选行**跑完 5 个维度 JOIN + 2 个 LATERAL
		// ★ （session_titles 取一、model_offers 挑一 —— 后者带 OR 条件与多键
		// ★ ORDER BY，是这套 JOIN 里最贵的一段），**然后**才排序取 1 行
		// ⇒ ⇒ LIMIT 根本没有减少 JOIN 的工作量。
		// ★ 本地真库实测（改前）：★ Sort → Limit → … → Append（JOIN 全在
		// ★ Limit 之下）⇒ LIMIT 未下推。
		//
		// ★ 两阶段：★ ① 先在**不 JOIN** 的源上定位唯一一行（只取 request_id）；
		// ★ ② 再拿这一行的 JOIN 结果。⇒ JOIN 只发生 **1 次**，而不是候选行数次。
		//
		// ★ 等价性：★ JOIN 全是**行保持**的（维度表按 id 的 LEFT JOIN + 两个
		// ★ `LEFT JOIN LATERAL … LIMIT 1`）⇒ 同一个 rl 行，JOIN 结果与
		// ★ 「先排序取 1 行再 JOIN」逐字相同 ⇒ 阶段二按 request_id 定位到
		// ★ **同一行**（request_id 是该族的行身份）⇒ 值逐字相同。
		//
		// ★★★ R182 轮修正（★★ 审出的一处**确定性回退**）：★★
		// ★ 阶段二**必须带 `ORDER BY rl.ts DESC LIMIT 1`** ⇒ ★ 否则当
		// ★ 同一个 request_id 在源里出现【两行】时，阶段二会返回**任意一行**。
		// ★ 当下不会发生（★ promote 是**单条原子 CTE**：`WITH moved AS (DELETE …
		// ★ RETURNING), inserted AS (INSERT … SELECT FROM moved)` ⇒ hot 与父表
		// ★ **不会同时**持有同一行 ⇒ 实测本地 hot∩父表 = 0）⇒ ★ 所以这是
		// ★ **纵深防御**，不是现网缺陷 ⇒ ★ 但代价为零（就一行）⇒ ★ 加上。
		// ★★ 留着的价值：★ 一旦这个不变量被破（★ 手工 INSERT / 将来改成非原子
		// ★ 搬运 / 补迁移写错），旧形态（单查询 ORDER BY ts DESC LIMIT 1）是
		// ★ **确定性**的，新形态不该比旧形态更弱。
		var pickedRequestID string
		// 2026-10-30（合并两边）：
		// ① 布尔占位符不写 `::boolean` 转型。pgx 的 QueryExecModeExec 走
		//    扩展查询协议，把参数以二进制形态直接发给服务端；服务端对
		//    已经带类型的参数再套一次显式转型会报 SQLSTATE 42804。布尔
		//    参数的类型由 pgx 绑定自己决定，文本里不需要再写。
		// ② 阶段二只能引用自己真正绑定的参数。旧写法把 WHERE 写成
		//    「request_id = 第4号占位符」，却仍把查找用的 requestID 作为
		//    第1号占位符传入；SQL 文本从不引用第1号 ⇒ PostgreSQL 扩展协议
		//    报 SQLSTATE 42P18「could not determine data type of parameter
		//    $1」。211 生产实证：/api/logs/:id 对每个能命中阶段一的请求都
		//    500，request-detail 页「成功但无数据」。阶段二只需要
		//    (pickedRequestID, superAdmin, tenantID) 三个绑定。
		// （注释刻意不写旧的字面量占位符形态，以免契约测试误伤。）
		if err := h.db.QueryRow(ctx, fmt.Sprintf(`
				SELECT rl.request_id
				  FROM %s
				 WHERE %s
				   AND ($2 OR rl.tenant_id = $3)
				 ORDER BY rl.ts DESC
				 LIMIT 1
				`, logsSourceFromSQL(), whereLeg), requestID, IsSuperAdminOrLegacy(r), GetTenantID(r)).Scan(&pickedRequestID); err != nil {
			return err
		}
		return h.db.QueryRow(ctx, fmt.Sprintf(`
				SELECT %s
				  FROM %s
				%s
				 WHERE rl.request_id = $1
				   AND ($2 OR rl.tenant_id = $3)
				 ORDER BY rl.ts DESC
				 LIMIT 1
				`, requestLogsDetailCols, logsSourceFromSQL(), requestLogsJoins), pickedRequestID, IsSuperAdminOrLegacy(r), GetTenantID(r)).Scan(
			&detail.Ts,
			&detail.RequestID,
			&detail.APIKeyID,
			&detail.EndUserID,
			&detail.ClientModel,
			&detail.OutboundModel,
			&detail.CredentialID,
			&detail.CredentialLabel,
			&detail.ProviderID,
			&detail.ProviderName,
			&detail.ProviderCode,
			&detail.ClientProfile,
			&detail.RequestMode,
			&detail.PromptTokens,
			&detail.CompletionTokens,
			&detail.CacheReadTokens,
			&detail.CacheWriteTokens,
			&detail.TotalTokens,
			&detail.CostUSD,
			&detail.CostDisplay,
			&detail.CostCurrency,
			&detail.LatencyMs,
			&detail.Success,
			&detail.RequestStatus,
			&detail.ErrorKind,
			&detail.SearchText,
			&detail.IdentityHash,
			&detail.VirtualClientID,
			&detail.VirtualIP,
			&detail.VirtualMAC,
			&detail.AffinityHit,
			&detail.RequestChecksum,
			&detail.ResponseChecksum,
			&detail.TransformRuleID,
			&detail.EgressProtocol,
			&detail.FailureStage,
			&detail.FailureDetailCode,
			&detail.UpstreamFinishReason,
			&detail.RequestPreview,
			&detail.TransformSummary,
			&detail.ResponsePreview,
			&detail.StreamFirstChunkMs,
			&detail.StreamChunkCount,
			&detail.StreamDoneReceived,
			&detail.StreamInterrupted,
			&detail.StreamDoneSent,
			&detail.UsageSource,
			&detail.GwSessionID,
			&detail.GwTaskID,
			&detail.APIKeyPrefix,
			&detail.APIKeyOwnerUser,
			&detail.ApplicationCode,
			&detail.CanonicalName,
			&detail.CanonicalModel, // 2026-07-27: 标准模型名 (migration 458)
			&detail.AgentName,      // 2026-07-27: 客户端类型
			&detail.AgentType,      // 2026-07-27: 客户端分组
			&detail.ClientProtocol, // 2026-07-27: 客户端协议
			&detail.ProviderModel,
			&detail.CreditsCharged,
			&detail.OutboundMsgCount,
			&detail.OutboundTokenEst,
			&detail.CompressionStrategy,
			&detail.CompressionReason,
			&detail.ParentRequestID,
			// 2026-07-01: attachment_count (migration 325). Same COALESCE expression
			// as the list query; re-evaluated here so the detail payload also
			// exposes the count without forcing the client to parse attachments.
			&detail.AttachmentCount,
			// 2026-08-06: session_titles.title (see requestLogsListCols).
			&detail.SessionTitle,
			// rl.customer_id is in SELECT position 67 (after session_title); see
			// requestLogsListCols. The list endpoint scans &l.CustomerID; we mirror
			// it here so detail payload also exposes the customer linkage.
			&detail.CustomerID,
			// rl.request_class / rl.due_at follow customer_id (SELECT positions
			// 68 and 69). Position must mirror requestLogsListCols order — see
			// 2026-08-28 BUGFIX note above regarding RequestClass/DueAt duplication.
			&detail.RequestClass, &detail.DueAt,
			&detail.OutboundMsgHashes,
			&detail.CompressionMeta,
			// 2026-07-01: 完整附件元数据 JSONB (migration 325)。
			&detail.Attachments,
			&detail.RoutingAttempts,
			&detail.RoutingSummary,
		)
	}
	// 腿 1：网关侧 request_id（唯一标识，视图全分支有索引）。
	err = scanDetailRow("rl.request_id = $1")
	if errors.Is(err, sql.ErrNoRows) {
		// 腿 2：客户端自带 request_id。仅在腿 1 未命中时执行——此时结果集
		// 里不可能再有 request_id = $1 的行（同租户门下腿 1 已证明缺席），
		// 旧的 CASE 优先序由两段顺序天然保持。
		err = scanDetailRow("rl.client_request_id = $1")
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "request log not found", nil)
			return
		}
		// 2026-08-17 BUGFIX: log elapsed time on metadata scan failure.
		// Distinct context: metadata query hit columnar scan and exceeded the
		// 30s outer ctx. We distinguish hot-miss vs columnar-cold via the
		// elapsed duration in logs so ops can triage which path to fix next.
		metaElapsed := time.Since(start)
		slog.WarnContext(ctx, "admin getLog scan failed",
			"request_id", requestID,
			"elapsed_ms", metaElapsed.Milliseconds(),
			"error", err.Error())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"detail":     "query failed",
				"db_error":   err.Error(),
				"request_id": requestID,
			},
		})
		return
	}
	metaElapsed := time.Since(start)
	if metaElapsed > 1*time.Second {
		slog.InfoContext(ctx, "admin getLog metadata slow",
			"request_id", requestID, "elapsed_ms", metaElapsed.Milliseconds())
	}

	if !omitBody {
		// Bodies are keyed by the gateway-generated request_id. A lookup by
		// client_request_id must therefore switch to the canonical ID returned by
		// the metadata row before reading body storage or caching the result.
		canonicalRequestID := detail.RequestID
		var bodyErr error
		detail.RequestBody, detail.ResponseBody, bodyErr = h.fetchRequestBodies(ctx, canonicalRequestID)
		if bodyErr != nil {
			if errors.Is(bodyErr, requestdetail.ErrBodyTooLarge) {
				respPkg.WriteJSONError(w, http.StatusRequestEntityTooLarge, "request detail body exceeds size limit", nil)
				return
			}
			// sql.ErrNoRows（两端都没找到 body）是预期情况 — 不打 WARN 噪音。
			// transport 错误（ctx cancel, conn refused, ...）才打 WARN 便于排查。
			if !errors.Is(bodyErr, sql.ErrNoRows) {
				slog.WarnContext(ctx, "admin getLog body fetch failed",
					"request_id", canonicalRequestID,
					"total_elapsed_ms", time.Since(start).Milliseconds(),
					"error", bodyErr.Error())
			}
			// body 缺失不应让详情接口 500 — metadata 已成功返回，前端可正常展示
			// 请求/响应以外的所有字段（latency/tokens/cost/model…）。只把 body 置 nil。
			detail.RequestBody = nil
			detail.ResponseBody = nil
		}
		detail.OutboundBody, bodyErr = h.fetchRequestOutboundBody(ctx, canonicalRequestID)
		if bodyErr == nil {
			if err := validatePersistedBodySize(detail.OutboundBody); err != nil {
				respPkg.WriteJSONError(w, http.StatusRequestEntityTooLarge, "request detail body exceeds size limit", nil)
				return
			}
		}
		if bodyErr != nil && !errors.Is(bodyErr, sql.ErrNoRows) {
			slog.WarnContext(ctx, "admin getLog outbound body fetch failed",
				"request_id", canonicalRequestID,
				"total_elapsed_ms", time.Since(start).Milliseconds(),
				"error", bodyErr.Error())
			detail.OutboundBody = nil
		}
		// Outbound body: it's already a JSON RawMessage from JSONB scan; convert to
		// a structured payload so the UI can render it as a message list.
		if len(detail.OutboundBody) > 0 {
			detail.OutboundBody = normalizeJSONForAPI(detail.OutboundBody)
		}
	}
	if len(detail.OutboundMsgHashes) > 0 {
		detail.OutboundMsgHashes = normalizeJSONForAPI(detail.OutboundMsgHashes)
	}
	if len(detail.CompressionMeta) > 0 {
		detail.CompressionMeta = normalizeJSONForAPI(detail.CompressionMeta)
	}
	respPkg.WriteJSON(w, http.StatusOK, detail)
}

// normalizeJSONForAPI is a no-op pass-through kept as a hook for future
// transformations (e.g. stripping sensitive fields before sending to the UI).
func normalizeJSONForAPI(raw json.RawMessage) json.RawMessage {
	return raw
}

// fetchRequestBodies 2026-08-17 BUGFIX 二阶段 body 读取：拉取单条请求的
// request_body/response_body。
//
//   - 阶段 0：内存 LRU+TTL 缓存（rule 36 §1 持久化语义）。
//     dashboard 用户经常"开 → 关 → 再开"同一个 request_id 来回比对；
//     重复点击走 cache < 1ms。命中条件：5min 内同 ID。
//   - 阶段 1：会话族正文源（session_bodies hot ∪ 父表，request_id 单键索引
//     命中，ms 级）。
//
// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 原来的三条腿（v1 hot 正文表 /
// 会话族 / v1 columnar 冷扫）收敛成一条会话族腿。冷扫那条本来就是**证明
// 缺席**（columnar 分区无 btree，154 实测单 id miss 59s > 20s ctx），
// 超时又挂在 ErrNoRows 分支下够不着 ⇒ unified 全量 500。v1 退役后这个
// 超时面直接消失。
//
// 之所以拆出来（而不是 LEFT JOIN 进主查询），是因为正文源要按 request_id
// 单键短路，避免把整族正文拖进主查询的扫描面。
//
// 返回值约定：cache hit → (body, body, nil)；会话族命中 → (body, body, nil)；
// 两边都没行 → (nil, nil, sql.ErrNoRows)；
// transport 错误 → (nil, nil, err)。caller 把 body 置 nil 但 metadata 仍 200。
func (h *Handler) fetchRequestOutboundBody(ctx context.Context, requestID string) (json.RawMessage, error) {
	// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 出站正文只剩一条腿：会话族
	// （session_bodies hot ∪ 父表，fetchSessionOutboundBody）。
	//
	// 被删掉的两条腿是「v1 hot 正文表」与「v1 bodies 视图冷扫」。冷扫那条
	// 本来就只是**证明缺席**——columnar 分区无 btree，154 实测单 id miss 59s
	//（2026_10 分区），20s ctx 必超时，而超时不是 ErrNoRows，挂在 ErrNoRows
	// 分支下的兜底永远够不着 ⇒ unified 全量 500、getLog 正文吞掉后 20s 白等。
	// v1 表退役后这个超时面直接消失：正文只可能来自会话族。
	raw, err := fetchSessionOutboundBody(ctx, h.db, requestID)
	if err == nil {
		return raw, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		slog.WarnContext(ctx, "admin fetchRequestOutboundBody session scan failed",
			"request_id", requestID, "error", err.Error())
		return nil, err
	}
	return nil, sql.ErrNoRows
}

// fetchSessionOutboundBody 从 session_bodies（hot ∪ 父表）取单条 outbound_body。
// 独立小函数便于三处兜底共用与单测；未命中返回 sql.ErrNoRows（pgx v5 的
// ErrNoRows 与 database/sql 同一错误值）。
func fetchSessionOutboundBody(ctx context.Context, q sessionBodyRowQuerier, requestID string) (json.RawMessage, error) {
	sessCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var raw []byte
	err := q.QueryRow(sessCtx, `
		SELECT outbound_body::text
		  FROM `+dbpkg.SessionFamilyBodiesSourceSQL()+`
		 WHERE request_id = $1
		 LIMIT 1
	`, requestID).Scan(&raw)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// sessionBodyRowQuerier 是兜底腿共用的最小查询面（*pgxpool.Pool / pgx.Tx 均满足）。
type sessionBodyRowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (h *Handler) fetchRequestBodies(ctx context.Context, requestID string) (requestBody, responseBody any, err error) {
	start := time.Now()

	// 阶段 0: cache hit fast path。命中后立即返回（连 hot 1ms 都省了）。
	if entry, ok := h.bodyFetchCache.Get(requestID); ok {
		if elapsed := time.Since(start); elapsed > 10*time.Millisecond {
			slog.WarnContext(ctx, "admin fetchRequestBodies cache hit unusually slow",
				"request_id", requestID, "elapsed_ms", elapsed.Milliseconds())
		}
		// entry.body / entry.resp 都是 nil 表示"两端都没找到"的 sentinel，
		// 还原为 sql.ErrNoRows 给 caller（保持原有契约）。
		if entry.body == nil && entry.resp == nil {
			return nil, nil, sql.ErrNoRows
		}
		return entry.body, entry.resp, nil
	}

	// 阶段 1（2026-10-20 迁移 890）：会话族正文源（session_bodies hot ∪ 父表）。
	//
	// 原来的三条腿是「v1 hot 正文表 → 会话族 → v1 columnar 冷扫」；v1 族整体
	// 退役后只剩中间这条。冷扫那条本来就是**证明缺席**（columnar 分区无 btree，
	// 154 实测单 id miss 59s > 20s ctx），超时又挂在 ErrNoRows 分支下够不着
	// ⇒ unified 全量 500 —— 那个超时面随 v1 表一起消失。
	//
	// request_id 单键、不涉 ts 等值（SessionFamilyBodiesSourceSQL 的列合同无 ts，
	// 见 db/request_logs_view_schema.go）。
	sessCtx, sessCancel := context.WithTimeout(ctx, 5*time.Second)
	defer sessCancel()
	var srb, sob []byte
	if sessErr := h.db.QueryRow(sessCtx, `
		SELECT request_body::text, response_body::text
		  FROM `+dbpkg.SessionFamilyBodiesSourceSQL()+`
		 WHERE request_id = $1
		 LIMIT 1
	`, requestID).Scan(&srb, &sob); sessErr == nil {
		if err := validatePersistedBodySize(srb, sob); err != nil {
			return nil, nil, err
		}
		body, resp := decodeStoredBodyForAdmin(srb), decodeStoredBodyForAdmin(sob)
		h.bodyFetchCache.Put(requestID, body, resp)
		elapsed := time.Since(start)
		if elapsed > 1*time.Second {
			slog.InfoContext(ctx, "admin fetchRequestBodies session path slow",
				"request_id", requestID, "elapsed_ms", elapsed.Milliseconds())
		}
		return body, resp, nil
	} else if !errors.Is(sessErr, sql.ErrNoRows) {
		// transport-class error（ctx cancel, conn refused, ...）不缓存 — 让
		// 下一次请求能 retry（rule 22 §4 错误缓存防抖）。
		slog.WarnContext(ctx, "admin fetchRequestBodies session scan failed",
			"request_id", requestID, "error", sessErr.Error())
		return nil, nil, sessErr
	}

	// 两端都没找到 → 缓存 sql.ErrNoRows sentinel（5min 内重复查询直接命中）
	h.bodyFetchCache.Put(requestID, nil, nil)
	slog.InfoContext(ctx, "admin fetchRequestBodies no body anywhere",
		"request_id", requestID, "elapsed_ms", time.Since(start).Milliseconds())
	return nil, nil, sql.ErrNoRows
}

func (h *Handler) listTopModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	// 2026-08-26: the top-models dashboard widget is a "recent hot models"
	// view. It used request_logs_with_current_month, which is
	// `_request_logs_hot UNION ALL _request_logs` — the parent monthly table
	// brings every ATTACHED columnar partition into the scan even for a
	// 72h window. Switch the source to _request_logs_hot directly (heap,
	// ~7 days retention by promote_request_logs_hot_to_partition). For
	// ranges that exceed the hot-table window the widget sees fewer rows
	// than before; that is acceptable because top-models is a "what is hot
	// right now" surface and an older window would force the same columnar
	// scan we are trying to avoid. Restored 2026-08-27 after the
	// d2cbaf88b-lineage merge dropped it.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	start := parseQueryTime(r, "from", now.Add(-24*time.Hour))
	end := parseQueryTime(r, "to", now)
	start, end = clampQueryWindowForTenant(start, end, GetTenantID(r))
	limit := queryInt(r, "limit", 20)
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}

	// 2026-10-13 S3 波 2（停写切换）：原读 _request_logs_hot，停写后热窗排空
	// 组件恒空；改读会话族原生源（db.SessionFamilyTurnsSourceSQL，hot ∪
	// parent 两腿）。**不走 canonical 视图**：2026-08-26 实测裁决（视图把
	// ATTACHED 列式分区拖进扫描，见 routing_popular_models_test 钉桩）对
	// 本读点同样适用。会话族口径额外收益：探针/内部回环轮次本就不镜像，
	// 「热门模型」的总体更干净。镜像前的历史热度不在本源（排行是近期
	// 语义，可接受）。「有模型」判据扩为 client→outbound→canonical 回退
	// 链：会话臂 client_model 依赖 734 details 层，无回退臂则新会话轮整
	// 类消失；alias JOIN 键同步加 outbound/canonical 臂（raw_name 本就是
	// 小写，会话臂 outbound=归一化名，命中 raw_name 别名的概率随目录覆盖）。
	//
	// 2026-10-15：短窗只用 hot 腿——dashboard 默认 3d 在 MV REFRESH 争用下
	// 曾 10s 打满 500；hot 腿 COUNT 生产实测 ~8ms。闸门必须 ≤ hot 留存
	// （见 hotLegGateWindow 注释：原 8d 会在 7~8d 窗静默少算）。
	// 2026-11-12 修复（53 增量 F-58）：闸门从常量 7d 改为运行时
	// min(实际留存, 7d 硬帽)——session_turns_hot 的真实保留由
	// PartitionManager 按 lifecycle.hot_retention_hours（默认 8h）promote，
	// 旧常量 7d 来自迁移 526 的 SQL 函数默认（从未是生产行为），8h~7d 窗
	// 会静默少算（dashboard 默认 3d 只见最近 ~8h）。
	//
	// ★★ 2026-12-21（配色审计轮 C-08）：源从「115 列全投影 + JOIN details」
	// 换成「5 列瘦源」（dbpkg.SessionFamilyTurnsModelOnlySourceSQL），
	// 且**别名解析从逐行 LATERAL 改成「先聚合、再对去重后的模型名做解析」**。
	//
	// ★★ 为什么必须换形状（211 真库实测，同一 72h 窗）★★
	//
	//	旧：FROM <115列源> rl LEFT JOIN LATERAL (… raw_name = lower(rl.client_model) …)
	//	    ⇒ LATERAL 挂在投影之后 ⇒ PG 选 Nested Loop（928912 行）逐行求值
	//	    ⇒ Execution 2096~2584ms（端点实测 2584ms）
	//	新：先按 (model, canonical_model, canonical_id) 聚合（72h 窗只有 69 组）
	//	    ⇒ 再对**去重后的 46 组**做别名解析 ⇒ Execution 98ms
	//	⇒ **26× 提速**；输出口径逐行等价（生产对拍：46927 == 46927）。
	//
	// ★ 为什么「先聚合」是安全的：别名解析只依赖
	//   (client_model, outbound_model, canonical_model) 三元组 ——
	//   而 GROUP BY 的键已包含这三者 ⇒ 同一组内别名解析结果恒定
	//   ⇒ 先聚合再解析，与逐行解析后聚合，结果**逐行相同**。
	turnsSrc := dbpkg.SessionFamilyTurnsModelOnlySourceSQL()
	if end.Sub(start) <= hotLegGateWindow() {
		turnsSrc = dbpkg.SessionFamilyTurnsModelOnlyHotSourceSQL()
	}
	rows, err := h.db.Query(ctx, `
		WITH agg AS (
			SELECT
				rl.client_model AS client_model,
				rl.outbound_model AS outbound_model,
				rl.canonical_model AS canonical_model,
				rl.canonical_id AS canonical_id,
				COUNT(*) AS request_count
			FROM `+turnsSrc+` rl
			WHERE rl.ts >= $1 AND rl.ts <= $2
			  AND COALESCE(NULLIF(rl.client_model, ''), NULLIF(rl.outbound_model, ''), NULLIF(rl.canonical_model, '')) IS NOT NULL
			GROUP BY rl.client_model, rl.outbound_model, rl.canonical_model, rl.canonical_id
		),
		-- ★ 别名解析只对「去重后的模型名组合」做（生产实测 72h 窗只有 46 组），
		--   而不是对每一行做 —— 这是本次提速的关键。
		alias_map AS (
			SELECT k.client_model, k.canonical_model, ma.canonical_id AS alias_canonical_id
			FROM (SELECT DISTINCT client_model, canonical_model FROM agg) k
			LEFT JOIN LATERAL (
				SELECT canonical_id
				FROM model_aliases
				-- 2026-07-14: model_aliases.raw_name is persisted lowercase.
				-- ★ 与旧口径同款三臂（client / outbound / canonical）——
				--   outbound_model 在瘦源里就是 t.model，与 client_model 同值，
				--   所以这里保留三臂不改变结果，只为与旧口径逐字对齐。
				WHERE (raw_name = lower(k.client_model)
				    OR raw_name = lower(k.canonical_model))
				  AND status = 'active'
				LIMIT 1
			) ma ON TRUE
		)
		SELECT
			COALESCE(mc.id, mc2.id) AS canonical_id,
			COALESCE(mc.canonical_name, mc2.canonical_name, rl.client_model, rl.outbound_model) AS canonical_name,
			COALESCE(mc.display_name, mc2.display_name, mc.canonical_name, mc2.canonical_name, rl.client_model, rl.outbound_model) AS display_name,
			SUM(rl.request_count) AS request_count
		FROM agg rl
		LEFT JOIN alias_map am
		  ON am.client_model = rl.client_model
		 AND am.canonical_model IS NOT DISTINCT FROM rl.canonical_model
		LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id
		LEFT JOIN models_canonical mc2 ON mc2.id = am.alias_canonical_id
		-- 2026-08-25: GROUP BY must use full COALESCE expressions, not the
		-- SELECT aliases (rl.canonical_id / canonical_name / display_name
		-- collide with view columns and trigger "column reference is ambiguous").
		GROUP BY COALESCE(mc.id, mc2.id),
		         COALESCE(mc.canonical_name, mc2.canonical_name, rl.client_model, rl.outbound_model),
		         COALESCE(mc.display_name, mc2.display_name, mc.canonical_name, mc2.canonical_name, rl.client_model, rl.outbound_model)
		ORDER BY request_count DESC
		LIMIT $3
	`, start, end, limit)
	if err != nil {
		if r.Context().Err() == context.Canceled {
			w.WriteHeader(499) // Client closed the request.
			return
		}
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "query failed", nil)
		return
	}
	defer rows.Close()

	type topModel struct {
		CanonicalID   *int   `json:"canonical_id"`
		CanonicalName string `json:"canonical_name"`
		DisplayName   string `json:"display_name"`
		RequestCount  int    `json:"request_count"`
	}
	items := make([]topModel, 0)
	for rows.Next() {
		var item topModel
		if err := rows.Scan(&item.CanonicalID, &item.CanonicalName, &item.DisplayName, &item.RequestCount); err != nil {
			warnRowSkip("logs.listTopModels", err)
			continue
		}
		items = append(items, item)
	}
	rowsErr := rows.Err()
	if rowsErr != nil && r.Context().Err() == context.Canceled {
		w.WriteHeader(499) // Client closed the request.
		return
	}
	if writeAggRowsErr(w, r.Context(), "logs.listTopModels", rowsErr) {
		return
	}
	if items == nil {
		items = []topModel{}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func parseQueryTime(r *http.Request, key string, def time.Time) time.Time {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return def.UTC()
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC()
		}
	}
	return def.UTC()
}

// maxLogQueryWindow caps user-supplied from/to spans on the log list/stats
// surfaces: from=1970 would otherwise turn the list COUNT/SUM aggregates into
// full partitioned-table scans (R37). 366 days matches the usage-surface cap.
const maxLogQueryWindow = 366 * 24 * time.Hour

// tenantLogQueryWindow (Wave 1 A3, 2026-09-22): 非 default 租户的日志查询窗
// 上限。此前只有前端 RequestLogsView 降档约束，直连 API 可拉满 366 天，
// 越过商务约束的数据边界（行级过滤仍在）。服务端为准。
const tenantLogQueryWindow = 72 * time.Hour

// hotLegMaxWindow 是 top-models「只用 hot 腿」窗口的**硬帽**（2026-10-15 审计）。
//
// 真正的闸门是 hotLegGateWindow() = min(硬帽, session_turns_hot 实际留存)：
// 超过留存的窗口若走 hot 腿会**静默少算**且不报错——热门模型排行只呈现 hot 腿
// 还留着的那些小时，听起来像「那段时间没人用」。方向性（2026-10-15 定）：
// 宁可多走一趟全族慢源，也不要少算——少算是静默的，慢只是超时可见。
//
// 2026-11-12（53 增量 F-58）历史教训：本常量曾被直接当闸门用，且注释声称
// 留存「0-7 天」——那个 7d 来自迁移 526 的 SQL 函数签名默认
// promote_session_turns_hot_to_partition(p_retention DEFAULT '7 days')，
// 但生产行为是 PartitionManager 显式传 lifecycle.hot_retention_hours
// （默认 8h，2026-08-25 起即是）⇒ 8h~7d 的窗（dashboard 默认 3d）静默少算
// 约 2/3 窗口。SQL 函数默认 ≠ 生产行为：retention 只认 PartitionManager 的
// 传参链（bg/partition_manager.go resolvePromoteConfig）。
// 2026-11-13（迁移 964）：签名默认已随 F-43 收口对齐到 '8 hours'（688 的对齐
// 曾被 640 投递序事故覆盖、869 有意保守在役错值——见 964 头注释）；
// 本常量仍是 7d 硬帽（见 hotLegGateWindow 的 min 语义），与签名默认无关。
const hotLegMaxWindow = 7 * 24 * time.Hour

// hotLegGateWindow 返回当前配置下可安全走 hot-only 腿的最大查询窗口：
// min(hotLegMaxWindow, lifecycle.hot_retention_hours)。与
// bg/partition_manager.go resolvePromoteConfig 的 floor/默认语义逐字对齐
// （floor 1h、默认 8h、热更新）——两处再漂移即重演 F-58。
func hotLegGateWindow() time.Duration {
	return clampHotLegGateHours(settings.GetPlatformInt("lifecycle.hot_retention_hours", 8))
}

// clampHotLegGateHours 是闸门的纯钳位部分（可测）：floor 1h、帽 7d。
func clampHotLegGateHours(hours int) time.Duration {
	retention := time.Duration(hours) * time.Hour
	if retention < time.Hour {
		retention = time.Hour
	}
	if retention > hotLegMaxWindow {
		return hotLegMaxWindow
	}
	return retention
}

// clampQueryWindow enforces the cap, keeping `end` anchored and pulling
// `start` forward when the span exceeds it.
func clampQueryWindow(start, end time.Time) (time.Time, time.Time) {
	if end.Sub(start) > maxLogQueryWindow {
		return end.Add(-maxLogQueryWindow), end
	}
	return start, end
}

// clampQueryWindowForTenant enforces the 366d cap plus the 72h cap for
// non-default tenants (mirror of the frontend RequestLogsView downshift;
// direct API calls can no longer bypass it).
func clampQueryWindowForTenant(start, end time.Time, tenantID string) (time.Time, time.Time) {
	if tenantID != "" && tenantID != "default" && end.Sub(start) > tenantLogQueryWindow {
		return end.Add(-tenantLogQueryWindow), end
	}
	return clampQueryWindow(start, end)
}

// parseQueryTimeStrict parses the same timestamp forms accepted by
// parseQueryTime, but tells callers when a provided value was invalid.
func parseQueryTimeStrict(r *http.Request, key string, def time.Time) (time.Time, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return def.UTC(), true
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

func validatePersistedBodySize(parts ...[]byte) error {
	total := int64(0)
	for _, part := range parts {
		total += int64(len(part))
		if total > requestdetail.MaxBodyFileSize {
			return fmt.Errorf("%w: %d bytes (limit %d)", requestdetail.ErrBodyTooLarge, total, requestdetail.MaxBodyFileSize)
		}
	}
	return nil
}

func decodeStoredBodyForAdmin(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	body := string(raw)
	if env, head := unwrapBody(&body); env != nil {
		if head != nil && strings.TrimSpace(*head) != "" {
			decoded := decodeJSONText([]byte(*head))
			if _, ok := decoded.(string); !ok {
				return decoded
			}
		}
		return map[string]any{
			"messages": []map[string]any{{
				"role":    "gateway",
				"content": env.displayNote(),
			}},
			"_gw_body_summary_display": map[string]any{
				"mode":           env.Mode,
				"bytes":          env.Bytes,
				"head_truncated": env.HeadTruncated,
			},
		}
	}
	return decodeJSONText(raw)
}

func decodeJSONText(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err == nil {
		return decoded
	}
	return string(raw)
}
