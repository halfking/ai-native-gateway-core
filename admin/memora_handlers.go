package admin

// NOTE: All SELECTs on tenant-scoped tables (_request_logs etc.) in this file
// use sessionLogsWhere() / buildMemoraSessionsSQL() which embed
// tenantLogsClause() (admin/session_tenant.go) to inject
// "AND tenant_id = $N" for tenant_admin callers on non-default tenants.
// Super-admin / legacy admin_key / default-tenant callers see all rows.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/memory"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
)

// handleMemoraStatus returns the current Memora connectivity status and
// sink statistics for the admin UI dashboard.
func (h *Handler) handleMemoraStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	resp := map[string]any{
		"enabled":   false,
		"base_url":  nil,
		"connected": false,
	}
	if h.memoraClient != nil {
		baseURL := h.memoraClient.BaseURL()
		enabled := !h.memoraClient.Disabled()
		resp["enabled"] = enabled
		if enabled {
			resp["base_url"] = baseURL
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		pingErr := h.memoraClient.Ping(ctx)
		cancel()
		if !enabled {
			resp["connected"] = false
		} else if pingErr == nil {
			resp["connected"] = true
		} else {
			resp["connected"] = false
			resp["last_error"] = pingErr.Error()
		}
	}
	if h.memoraSink != nil {
		st := h.memoraSink.Stats()
		resp["sink"] = map[string]any{
			"enqueued":           st.Enqueued,
			"dropped":            st.Dropped,
			"processed":          st.Processed,
			"errored":            st.Errored,
			"queue_len":          st.QueueLen,
			"queue_cap":          st.QueueCap,
			"consecutive_errors": st.ConsecutiveErrors,
			"last_error":         st.LastError,
			"last_error_at":      st.LastErrorAt,
			"paused":             st.Paused,
		}
		if st.Paused {
			resp["sink_paused"] = true
		}
	}
	// 安全事件出网 sink（M2-2）的计数。
	//
	// ★ 单列一块，不并进上面的 "sink"：两者是不同的写面（会话记忆 vs 安全
	// 事件），并在一起会让"会话记忆在写"被误读成"安全事件也在写"。
	//
	// ★ dropped 必须露出来：安全事件 sink 的设计是**队列满就丢**（绝不阻塞
	// 请求热路径），一个看不见的丢弃与"没有发生过威胁"无法区分。
	if h.securityEventSink != nil {
		st := h.securityEventSink.Stats()
		resp["security_event_sink"] = map[string]any{
			"enqueued":  st.Enqueued,
			"dropped":   st.Dropped,
			"processed": st.Processed,
			"errored":   st.Errored,
			"rejected":  st.Rejected,
		}
	}
	// 跨实例威胁模式的读面（M2-3）的计数。
	//
	// ★ 单列一块：这是**读面**（会话记忆/安全事件的写面都不属于它）。
	//
	// ★ errors 与 stale 必须露出来：共享域读不到时快照会停在上一份，
	//   一个看不见的失败会被读成"别的实例没有新模式"——而这两种情况的
	//   运维动作完全不同（前者查网络与凭据，后者什么都不用做）。
	if h.securityPatternSync != nil {
		st := h.securityPatternSync.Stats()
		block := map[string]any{
			"pulls":           st.Pulls,
			"observations":    st.Observations,
			"patterns":        st.Patterns,
			"errors":          st.Errors,
			"last_success_at": st.LastSuccessAt,
		}
		if st.LastError != "" {
			block["last_error"] = st.LastError
			block["last_error_at"] = st.LastErrorAt
		}
		if h.securityPatternCache != nil {
			cache := h.securityPatternCache.Stats()
			block["cache"] = map[string]any{
				"patterns":      cache.Patterns,
				"fetched_at":    cache.FetchedAt,
				"stale":         cache.Stale,
				"annotated":     cache.Annotated,
				"stale_skipped": cache.StaleSkipped,
				"lookups":       cache.Lookups,
			}
		}
		resp["security_pattern_sync"] = block
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleMemoraPing performs a manual connectivity test against Memora
// and returns the result with latency.
func (h *Handler) handleMemoraPing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.memoraClient == nil || h.memoraClient.Disabled() {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"connected": false,
			"error":     "memora not configured",
		})
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	err := h.memoraClient.Ping(ctx)
	cancel()
	latency := time.Since(start).Milliseconds()
	if err == nil {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"connected":  true,
			"latency_ms": latency,
		})
	} else {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"connected":  false,
			"latency_ms": latency,
			"error":      err.Error(),
		})
	}
}

// handleMemoraQuery searches facts for a task after deriving its scoped
// Memora user ID from request_logs. Accepting a caller-supplied user ID here
// would allow an administrator with a guessed ID to cross tenant boundaries.
// GET /api/system/memora-query/{task_id}?q=...&top_k=...
func (h *Handler) handleMemoraQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if h.memoraClient == nil || h.memoraClient.Disabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "memora not configured", nil)
		return
	}

	taskID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/system/memora-query/"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if taskID == "" || query == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "task_id and q are required", nil)
		return
	}

	topK := queryInt(r, "top_k", 8)
	if topK < 1 {
		topK = 1
	}
	if topK > 20 {
		topK = 20
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if !requireSessionTaskAccess(w, r, ctx, h.db, taskID) {
		return
	}

	scope := parseSessionScope(r)
	apiKeyID, err := h.sessionAPIKeyID(ctx, taskID, scope, r)
	if err != nil {
		slog.ErrorContext(ctx, "memora_query: derive api_key failed",
			"task_id", taskID, "error", err)
		respPkg.WriteJSONError(w, http.StatusNotFound, fmt.Sprintf("task not found: %s", taskID), nil)
		return
	}
	if apiKeyID <= 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "task not found: "+taskID, nil)
		return
	}
	userID := memory.UserID(h.sessionTenantID(ctx, taskID, scope, r), apiKeyID, taskID)
	facts, err := h.memoraClient.SmartSearch(ctx, userID, query, topK)
	if err != nil {
		slog.ErrorContext(ctx, "memora_query: smart_search failed",
			"task_id", taskID, "user_id", userID, "error", err)
		respPkg.WriteJSONError(w, http.StatusBadGateway, fmt.Sprintf("memora search failed: %v", err), nil)
		return
	}
	responseFacts := make([]map[string]any, 0, len(facts))
	for _, fact := range facts {
		responseFacts = append(responseFacts, map[string]any{
			"id":      fact.ID,
			"memory":  fact.Text,
			"tags":    fact.Tags,
			"score":   fact.Score,
			"cube_id": fact.CubeID,
		})
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"task_id": taskID,
		"query":   query,
		"facts":   responseFacts,
	})
}

// handleMemoraSinkControl pauses or resumes the async Memora write sink.
// POST body: {"action":"pause"|"resume"}
func (h *Handler) handleMemoraSinkControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.memoraSink == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "memora sink not configured", nil)
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body", nil)
		return
	}
	switch strings.ToLower(strings.TrimSpace(body.Action)) {
	case "pause":
		h.memoraSink.Pause()
	case "resume":
		h.memoraSink.Resume()
	default:
		respPkg.WriteJSONError(w, http.StatusBadRequest, "action must be pause or resume", nil)
		return
	}
	st := h.memoraSink.Stats()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"paused": st.Paused,
		"sink": map[string]any{
			"queue_len": st.QueueLen,
			"queue_cap": st.QueueCap,
			"processed": st.Processed,
			"errored":   st.Errored,
			"paused":    st.Paused,
		},
	})
}

type sessionRow struct {
	TaskID          *string
	SessionID       *string
	RequestCount    int
	OkCount         int
	FailCount       int
	RateLimitedCnt  int
	FirstActivity   time.Time
	LastActivity    time.Time
	LatestModel     *string
	APIKeyPrefix    *string
	APIKeyOwnerUser *string
	ApplicationCode *string
	APIKeyID        *int64
	NoTopic         bool
	NoTopicLabel    *string
	HourStart       *time.Time
}

// handleMemoraSessions lists recent task/session activity from
// _request_logs, grouped by gw_task_id. Includes both topic sessions
// (with gw_task_id) and no-topic sessions (aggregated by api_key + hour).
func (h *Handler) handleMemoraSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	hours := 24
	if v := r.URL.Query().Get("hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 168 {
			hours = n
		}
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	ownerUser := strings.TrimSpace(r.URL.Query().Get("owner_user"))
	keyPrefix := strings.TrimSpace(r.URL.Query().Get("key_prefix"))
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	noTopicWindow := 1
	if v := r.URL.Query().Get("no_topic_window"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && (n == 1 || n == 2 || n == 6) {
			noTopicWindow = n
		}
	}
	includeNoTopic := true
	if v := r.URL.Query().Get("include_no_topic"); v == "0" || v == "false" {
		includeNoTopic = false
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	sql, queryArgs := buildMemoraSessionsSQL(r, hours, noTopicWindow, limit)
	rows, err := h.db.Query(ctx, sql, queryArgs...)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	defer rows.Close()

	var sessions []map[string]any
	for rows.Next() {
		var s sessionRow
		if err := rows.Scan(
			&s.TaskID, &s.SessionID, &s.RequestCount, &s.OkCount, &s.FailCount, &s.RateLimitedCnt,
			&s.FirstActivity, &s.LastActivity, &s.LatestModel,
			&s.APIKeyPrefix, &s.APIKeyOwnerUser, &s.ApplicationCode,
			&s.APIKeyID,
			&s.NoTopic, &s.NoTopicLabel, &s.HourStart,
		); err != nil {
			slog.Warn("memora: skip corrupt session row", "error", err)
			continue
		}

		if q != "" {
			qLower := strings.ToLower(q)
			match := false
			if s.TaskID != nil && strings.Contains(strings.ToLower(*s.TaskID), qLower) {
				match = true
			}
			if s.SessionID != nil && strings.Contains(strings.ToLower(*s.SessionID), qLower) {
				match = true
			}
			if s.LatestModel != nil && strings.Contains(strings.ToLower(*s.LatestModel), qLower) {
				match = true
			}
			if !match {
				continue
			}
		}
		if ownerUser != "" && (s.APIKeyOwnerUser == nil || !strings.Contains(strings.ToLower(*s.APIKeyOwnerUser), strings.ToLower(ownerUser))) {
			continue
		}
		if keyPrefix != "" && (s.APIKeyPrefix == nil || !strings.Contains(strings.ToLower(*s.APIKeyPrefix), strings.ToLower(keyPrefix))) {
			continue
		}
		if !includeNoTopic && s.NoTopic {
			continue
		}

		entry := map[string]any{
			"request_count":      s.RequestCount,
			"ok_count":           s.OkCount,
			"fail_count":         s.FailCount,
			"rate_limited_count": s.RateLimitedCnt,
			"first_activity":     s.FirstActivity.UTC().Format(time.RFC3339),
			"last_activity":      s.LastActivity.UTC().Format(time.RFC3339),
			"no_topic":           s.NoTopic,
			"api_key_prefix":     nilStr(s.APIKeyPrefix),
			"api_key_owner_user": nilStr(s.APIKeyOwnerUser),
			"application_code":   nilStr(s.ApplicationCode),
			"latest_model":       nilStr(s.LatestModel),
		}
		if s.NoTopic {
			entry["task_id"] = nil
			entry["session_id"] = nil
			entry["no_topic_label"] = nilStr(s.NoTopicLabel)
			if s.HourStart != nil {
				entry["hour_start"] = s.HourStart.UTC().Format(time.RFC3339)
			}
			entry["memora_status"] = "skipped"
		} else {
			entry["task_id"] = nilStr(s.TaskID)
			entry["session_id"] = nilStr(s.SessionID)
			if s.APIKeyID != nil {
				entry["api_key_id"] = *s.APIKeyID
			}
		}
		sessions = append(sessions, entry)
	}
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}

	titleKeys := make([][2]string, 0, len(sessions))
	for _, s := range sessions {
		if s["no_topic"] == true {
			continue
		}
		taskID, _ := s["task_id"].(string)
		if taskID == "" || taskID == "[空]" {
			continue
		}
		sessID := ""
		if v, ok := s["session_id"].(string); ok && v != "" && v != "[空]" {
			sessID = v
		}
		titleKeys = append(titleKeys, [2]string{taskID, sessID})
	}
	titleMap := h.loadSessionTitlesBatch(ctx, titleKeys)
	for _, s := range sessions {
		if s["no_topic"] == true {
			continue
		}
		taskID, _ := s["task_id"].(string)
		if taskID == "" || taskID == "[空]" {
			continue
		}
		sessID := ""
		if v, ok := s["session_id"].(string); ok && v != "" && v != "[空]" {
			sessID = v
		}
		if title, ok := titleMap[sessionTitleMapKey(taskID, sessID)]; ok {
			s["title"] = title
		}
	}

	includeMemora := parseIncludeMemora(r, limit)
	if includeMemora && h.memoraClient != nil {
		if !memoraReachable(ctx, h.memoraClient) {
			for i, s := range sessions {
				if s["no_topic"] == true {
					continue
				}
				sessions[i]["memora_status"] = "unavailable"
			}
		} else {
			listTenantID := ""
			if IsTenantAdmin(r) {
				listTenantID = GetTenantID(r)
			}
			var previewInputs []sessionPreviewInput
			for i, s := range sessions {
				if s["no_topic"] == true {
					continue
				}
				taskID, _ := s["task_id"].(string)
				if taskID == "" || taskID == "[空]" {
					continue
				}
				sessID := ""
				if v, ok := s["session_id"].(string); ok && v != "" && v != "[空]" {
					sessID = v
				}
				apiKeyID := 0
				switch v := s["api_key_id"].(type) {
				case int64:
					apiKeyID = int(v)
				case int:
					apiKeyID = v
				case float64:
					apiKeyID = int(v)
				}
				tenantID, _ := s["tenant_id"].(string)
				if tenantID == "" {
					tenantID = listTenantID
				}
				previewInputs = append(previewInputs, sessionPreviewInput{
					Index:     i,
					TaskID:    taskID,
					SessionID: sessID,
					APIKeyID:  apiKeyID,
					TenantID:  tenantID,
				})
			}
			if len(previewInputs) > 0 {
				searchClient, _ := h.memoraClient.(memoraSearchClient)
				previewResults := batchMemoraPreviews(ctx, searchClient, previewInputs)
				for _, pr := range previewResults {
					if pr.Index < 0 || pr.Index >= len(sessions) {
						continue
					}
					sessions[pr.Index]["memora_status"] = pr.Status
					if pr.Preview != "" {
						sessions[pr.Index]["memora_preview"] = pr.Preview
					}
				}
			}
		}
	}

	if sessions == nil {
		sessions = []map[string]any{}
	}

	topicCount := 0
	noTopicCount := 0
	for _, s := range sessions {
		if s["no_topic"] == true {
			noTopicCount++
		} else {
			topicCount++
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"sessions":        sessions,
		"hours":           hours,
		"no_topic_window": noTopicWindow,
		"topic_count":     topicCount,
		"no_topic_count":  noTopicCount,
	})
}

func nilStr(s *string) any {
	if s == nil {
		return "[空]"
	}
	return *s
}

// buildMemoraSessionsSQL returns the memora-sessions list query with dynamic
// placeholder indices. tenant_admin callers get tenant_id scoped to their tenant.
func buildMemoraSessionsSQL(r *http.Request, hours, noTopicWindow, limit int) (string, []any) {
	args := []any{hours}
	baseWhere := `WHERE ts > NOW() - INTERVAL '1 hour' * $1`
	argIdx := 2
	tenantFrag, tenantArgs, nextArg := tenantLogsClause(r, argIdx)
	if tenantFrag != "" {
		baseWhere += tenantFrag
		args = append(args, tenantArgs...)
		argIdx = nextArg
	}
	noTopicArg := argIdx
	args = append(args, noTopicWindow)
	argIdx++
	limitArg := argIdx
	args = append(args, limit)

	sql := fmt.Sprintf(`
		WITH base AS (
			SELECT
				COALESCE(NULLIF(TRIM(gw_task_id), ''), NULL) AS task_id,
				COALESCE(NULLIF(TRIM(gw_session_id), ''), NULL) AS session_id,
				ts,
				request_status,
				client_model,
				api_key_id,
				COALESCE(NULLIF(TRIM(api_key_prefix), ''), NULL) AS api_key_prefix,
				COALESCE(NULLIF(TRIM(api_key_owner_user), ''), NULL) AS api_key_owner_user,
				COALESCE(NULLIF(TRIM(application_code), ''), NULL) AS application_code
			FROM request_logs_with_current_month
			%s
		),
		topic_sessions AS (
			SELECT
				task_id,
				session_id,
				COUNT(*) AS request_count,
				COUNT(*) FILTER (WHERE request_status = 'success') AS ok_count,
				COUNT(*) FILTER (WHERE request_status = 'failure') AS fail_count,
				COUNT(*) FILTER (WHERE request_status = 'rate_limited') AS rate_limited_count,
				MIN(ts) AS first_activity,
				MAX(ts) AS last_activity,
				(SELECT client_model FROM base b2 WHERE b2.task_id = base.task_id ORDER BY b2.ts DESC LIMIT 1) AS latest_model,
				(SELECT api_key_prefix FROM base b2 WHERE b2.task_id = base.task_id LIMIT 1) AS api_key_prefix,
				(SELECT api_key_owner_user FROM base b2 WHERE b2.task_id = base.task_id LIMIT 1) AS api_key_owner_user,
				(SELECT application_code FROM base b2 WHERE b2.task_id = base.task_id LIMIT 1) AS application_code,
				(SELECT api_key_id FROM base b2 WHERE b2.task_id = base.task_id AND b2.api_key_id IS NOT NULL LIMIT 1) AS api_key_id,
				FALSE AS no_topic,
				NULL::text AS no_topic_label,
				NULL::timestamptz AS hour_start
			FROM base
			WHERE task_id IS NOT NULL
			GROUP BY task_id, session_id
		),
		no_topic_sessions AS (
			SELECT
				NULL::text AS task_id,
				NULL::text AS session_id,
				COUNT(*) AS request_count,
				COUNT(*) FILTER (WHERE request_status = 'success') AS ok_count,
				COUNT(*) FILTER (WHERE request_status = 'failure') AS fail_count,
				COUNT(*) FILTER (WHERE request_status = 'rate_limited') AS rate_limited_count,
				MIN(ts) AS first_activity,
				MAX(ts) AS last_activity,
				(SELECT client_model FROM base b2 WHERE b2.task_id IS NULL AND b2.api_key_prefix IS NOT DISTINCT FROM base.api_key_prefix ORDER BY b2.ts DESC LIMIT 1) AS latest_model,
				api_key_prefix,
				api_key_owner_user,
				application_code,
				NULL::bigint AS api_key_id,
				TRUE AS no_topic,
				CONCAT(
					COALESCE(api_key_prefix, '[空]'), ' @ ',
					DATE_TRUNC('hour', MIN(ts))::text, '~',
					(DATE_TRUNC('hour', MIN(ts)) + (CASE WHEN $%d = 1 THEN interval '1 hour' WHEN $%d = 2 THEN interval '2 hours' ELSE interval '6 hours' END))::text
				) AS no_topic_label,
				DATE_TRUNC('hour', MIN(ts)) AS hour_start
			FROM base
			WHERE task_id IS NULL AND api_key_prefix IS NOT NULL
			GROUP BY api_key_prefix, api_key_owner_user, application_code, DATE_TRUNC('hour', ts)
		)
		SELECT * FROM topic_sessions
		UNION ALL
		SELECT * FROM no_topic_sessions
		ORDER BY first_activity DESC
		LIMIT $%d
	`, baseWhere, noTopicArg, noTopicArg, limitArg)
	return sql, args
}

// handleMemoraContext returns the L1 Memora memories stored for a
// specific task, alongside basic request metadata and a derived title
// (first Memora fact truncated to 60 chars).
func (h *Handler) handleMemoraContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	taskID := strings.TrimPrefix(r.URL.Path, "/api/system/memora-context/")
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "task_id required in URL path", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	sc := parseSessionScope(r)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if !requireSessionTaskAccess(w, r, ctx, h.db, taskID) {
		return
	}

	where, whereArgs := sessionLogsWhere(taskID, sc, r)
	var requestCount int
	var latestModel *string
	// R89-DQ（206 号）：读双腿视图而非裸母表。sessionLogsWhere 的窗口是
	// `ts > NOW() - INTERVAL '1 hour' * $2`，$2 默认 24、clamp 1..168；
	// hot 保留期 8h（promote_request_logs_hot_to_partition 的 p_retention
	// 默认值，且 promoteSpecs 确实注册了它）⇒
	//   · $2 ≤ 8  ⇒ 窗口 100% 落在盲区，这条腿**结构性地恒 0 行**
	//     ⇒ requestCount 恒 0 ⇒ :621/:625 抛 404 "task not found"，
	//       而那个 task 是存在的（只是流量在最近 8h 内）；
	//   · $2 > 8  ⇒ 只盲最近 8h，量级差 8/24，不是恒空。
	// 换视图后两条腿都吃同一条 ts 谓词，剪枝不变；视图是部署体的三臂
	// （session_turns_hot ∪ session_turns ∪ v1 臂，带 v1 臂上的双反连接
	// 去重），是母表的超集 ⇒ 计数只可能持平或上升。
	// 谓词安全：gw_task_id 由 734 的 details 层供给（d.gw_task_id），
	// client_model 同为 details 供给列，二者都不在 6 条「会话臂恒 NULL
	// 补位列」里（db/request_logs_view_padded_columns.go）⇒ 换过去不会
	// 落进「行级有、谓词级空」那个坑。
	err := h.db.QueryRow(ctx, `
		SELECT
			COUNT(*),
			(SELECT client_model FROM request_logs_with_current_month `+where+` ORDER BY ts DESC LIMIT 1)
		FROM request_logs_with_current_month `+where+`
	`, whereArgs...).Scan(&requestCount, &latestModel)
	if err != nil {
		slog.ErrorContext(ctx, "memora_context: query _request_logs failed",
			"task_id", taskID, "error", err)
		respPkg.WriteJSONError(w, http.StatusNotFound, fmt.Sprintf("task not found: %s", taskID), nil)
		return
	}
	if requestCount == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "task not found: "+taskID, nil)
		return
	}

	apiKeyID, err := h.sessionAPIKeyID(ctx, taskID, sc, r)
	tenantID := h.sessionTenantID(ctx, taskID, sc, r)
	userID := ""
	if err == nil && apiKeyID > 0 {
		userID = memory.UserID(tenantID, apiKeyID, taskID)
	}

	var facts []map[string]any
	var readableBlocks []readableBlock
	var factsSearchErr string
	if h.memoraClient != nil && !h.memoraClient.Disabled() && apiKeyID > 0 {
		searchClient, _ := h.memoraClient.(memoraSearchClient)
		searchCtx, searchCancel := context.WithTimeout(ctx, 8*time.Second)
		blocks, searchErr := searchMergedFacts(searchCtx, searchClient, tenantID, apiKeyID, taskID, sc.SessionID, memoraSearchTopK)
		searchCancel()
		if searchErr == nil {
			readableBlocks = blocks
			for _, b := range blocks {
				facts = append(facts, map[string]any{
					"id":     b.ID,
					"memory": b.Text,
					"score":  b.Score,
					"tags":   b.Tags,
					"kind":   b.Kind,
					"source": b.Source,
				})
			}
		} else {
			factsSearchErr = searchErr.Error()
		}
	}
	if facts == nil {
		facts = []map[string]any{}
	}

	var writtenFromLog int
	var extractedAt *time.Time
	_ = h.db.QueryRow(ctx, `
		SELECT written, extracted_at FROM session_memora_extraction_log WHERE task_id = $1
	`, taskID).Scan(&writtenFromLog, &extractedAt)

	var title string
	if stored, ok := h.loadStoredSessionTitle(ctx, taskID, sc.SessionID); ok {
		title = stored
	} else if len(facts) > 0 {
		if mem, ok := facts[0]["memory"].(string); ok && len(mem) > 0 {
			if len(mem) > 60 {
				title = mem[:60] + "..."
			} else {
				title = mem
			}
		}
	}
	if title == "" {
		title = "[无标题]"
	}

	resp := map[string]any{
		"task_id":           taskID,
		"user_id":           userID,
		"request_count":     requestCount,
		"facts":             facts,
		"readable_blocks":   readableBlocksToMaps(readableBlocks),
		"facts_visible":     len(facts),
		"facts_written":     writtenFromLog,
		"title":             title,
		"hours":             sc.Hours,
		"scoped_session_id": nil,
	}
	if sc.SessionID != "" {
		resp["scoped_session_id"] = sc.SessionID
	}
	if factsSearchErr != "" {
		resp["facts_search_error"] = factsSearchErr
	}
	if latestModel != nil {
		resp["latest_model"] = *latestModel
	}
	if extractedAt != nil {
		resp["extracted_at"] = extractedAt.UTC().Format(time.RFC3339)
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

type requestMessageRow struct {
	Ts               time.Time
	RequestID        string
	ClientModel      *string
	OutboundModel    *string
	PromptPreview    *string
	ResponsePreview  *string
	RequestBody      *string
	ResponseBody     *string
	PromptTokens     *int
	CompletionTokens *int
	LatencyMs        *int
	CostUSD          *float64
	RequestStatus    *string
	ErrorKind        *string
	WorkType         *string
	RequestMode      *string
	GwSessionID      *string
}

// handleSessionMessages returns the ordered list of _request_logs entries
// for a specific gw_task_id, suitable for rendering a conversation timeline.
// Each entry includes direction (user/assistant), prompt/response previews,
// token counts, latency, cost, and status.
func (h *Handler) handleSessionMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	taskID := strings.TrimPrefix(r.URL.Path, "/api/system/session-messages/")
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "task_id required in URL path", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	sc := parseSessionScope(r)
	limit := 500
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if !requireSessionTaskAccess(w, r, ctx, h.db, taskID) {
		return
	}

	where, args := sessionLogsWhere(taskID, sc, r)
	args = append(args, limit)
	limitArg := "$" + strconv.Itoa(len(args))

	var sessionID *string
	var totalPromptTokens, totalCompletionTokens int
	var totalCost float64

	rows, err := h.db.Query(ctx, `
		SELECT
			rl.ts,
			rl.request_id,
			rl.client_model,
			rl.outbound_model,
			rl.request_preview,
			rl.response_preview,
			COALESCE(rb.request_body::text, '') AS request_body,
			COALESCE(rb.response_body::text, '') AS response_body,
			rl.prompt_tokens,
			rl.completion_tokens,
			rl.latency_ms,
			rl.cost_usd,
			rl.request_status,
			rl.error_kind,
			rl.work_type,
			rl.request_mode,
			rl.gw_session_id
		FROM request_logs_with_current_month rl
		LEFT JOIN `+dbpkg.SessionBodiesSourceSQL()+` rb
		  ON rb.request_id = rl.request_id
		`+where+`
		ORDER BY rl.ts ASC
		LIMIT `+limitArg+`
	`, args...)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	defer rows.Close()

	var messages []map[string]any
	seq := 1
	for rows.Next() {
		var m requestMessageRow
		if err := rows.Scan(
			&m.Ts, &m.RequestID, &m.ClientModel, &m.OutboundModel,
			&m.PromptPreview, &m.ResponsePreview,
			&m.RequestBody, &m.ResponseBody,
			&m.PromptTokens, &m.CompletionTokens, &m.LatencyMs,
			&m.CostUSD, &m.RequestStatus, &m.ErrorKind,
			&m.WorkType, &m.RequestMode, &m.GwSessionID,
		); err != nil {
			slog.Warn("memora: skip corrupt message row", "error", err)
			continue
		}

		if sessionID == nil && m.GwSessionID != nil {
			s := *m.GwSessionID
			sessionID = &s
		}

		if m.PromptTokens != nil {
			totalPromptTokens += *m.PromptTokens
		}
		if m.CompletionTokens != nil {
			totalCompletionTokens += *m.CompletionTokens
		}
		if m.CostUSD != nil {
			totalCost += *m.CostUSD
		}

		messages = append(messages, buildSessionMessageMap(m, seq))
		seq++
	}
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	if messages == nil {
		messages = []map[string]any{}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"task_id":                 taskID,
		"session_id":              nilStr(sessionID),
		"messages":                messages,
		"message_count":           len(messages),
		"request_count":           len(messages),
		"hours":                   sc.Hours,
		"scoped_session_id":       scopedSessionIDResp(sc.SessionID),
		"total_prompt_tokens":     totalPromptTokens,
		"total_completion_tokens": totalCompletionTokens,
		"total_cost_usd":          totalCost,
	})
}

func scopedSessionIDResp(sessionID string) any {
	if sessionID == "" {
		return nil
	}
	return sessionID
}
