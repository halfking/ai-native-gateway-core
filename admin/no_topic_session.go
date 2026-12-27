package admin

// NOTE: All SELECTs on tenant-scoped tables (_request_logs etc.) in this file
// use noTopicLogsWhere() which embeds tenantLogsClause()
// (admin/session_tenant.go) to inject "AND tenant_id = $N" for tenant_admin
// callers on non-default tenants. Super-admin / legacy admin_key /
// default-tenant callers see all rows.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/memory" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/internal/jsonbody"
	"github.com/kaixuan/llm-gateway-go/internal/jsoncol"
	"github.com/kaixuan/llm-gateway-go/internal/observability"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

const noTopicSessionPrefix = "/api/system/no-topic-session/"

func noTopicSessionKey(prefix, hourStart string) string {
	h := sha256.Sum256([]byte(prefix + "\x00" + hourStart))
	return "notopic:" + hex.EncodeToString(h[:8]) + ":" + hourStart
}

func noTopicSessionParams(r *http.Request) (prefix string, hours int, hourStart string) {
	prefix = strings.TrimSpace(r.URL.Query().Get("prefix"))
	hours = 24
	if v := r.URL.Query().Get("hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 168 {
			hours = n
		}
	}
	hourStart = strings.TrimSpace(r.URL.Query().Get("hour_start"))
	return
}

func (h *Handler) handleNoTopicSessionRoutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, noTopicSessionPrefix)
	rest = strings.Trim(rest, "/")
	if rest == "" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "route required", nil)
		return
	}
	switch rest {
	case "messages":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleNoTopicSessionMessages(w, r)
	case "summarize-title":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleNoTopicSessionSummarizeTitle(w, r)
	case "extract-to-memora":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleNoTopicSessionExtractToMemora(w, r)
	case "extraction-status":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleNoTopicSessionExtractionStatus(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown no-topic-session route", nil)
	}
}

func noTopicHourFilter(hourStart string, args []any) (string, []any) {
	if hourStart == "" {
		return "", args
	}
	args = append(args, hourStart)
	n := len(args)
	return fmt.Sprintf(` AND DATE_TRUNC('hour', ts) = DATE_TRUNC('hour', $%d::timestamptz)`, n), args
}

func noTopicLogsWhere(prefix string, hours int, r *http.Request) (clause string, args []any) {
	args = []any{prefix, hours}
	clause = `WHERE gw_task_id IS NULL AND api_key_prefix = $1 AND ts > NOW() - INTERVAL '1 hour' * $2`
	tenantFrag, tenantArgs, _ := tenantLogsClause(r, 3)
	if tenantFrag != "" {
		clause += tenantFrag
		args = append(args, tenantArgs...)
	}
	return clause, args
}

func (h *Handler) handleNoTopicSessionMessages(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	prefix, hours, hourStart := noTopicSessionParams(r)
	if prefix == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "prefix required", nil)
		return
	}

	virtualTaskID := noTopicSessionKey(prefix, hourStart)
	limit := 500
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	where, args := noTopicLogsWhere(prefix, hours, r)
	var hourFrag string
	hourFrag, args = noTopicHourFilter(hourStart, args)
	where += hourFrag
	args = append(args, limit)
	limitArg := "$" + strconv.Itoa(len(args))

	var sessionID *string
	var totalPromptTokens, totalCompletionTokens int
	var totalCost float64

	rows, err := h.db.Query(ctx, `
		SELECT
			rl.ts, rl.request_id, rl.client_model, rl.outbound_model,
			rl.request_preview, rl.response_preview,
			COALESCE(rb.request_body::text, '') AS request_body,
			COALESCE(rb.response_body::text, '') AS response_body,
			rl.prompt_tokens, rl.completion_tokens, rl.latency_ms,
			rl.cost_usd, rl.request_status, rl.error_kind,
			rl.work_type, rl.request_mode, rl.gw_session_id
		FROM request_logs_with_current_month rl
		LEFT JOIN `+dbpkg.SessionBodiesSourceSQL()+` rb
		  ON rb.request_id = rl.request_id
		`+where+`
		ORDER BY rl.ts ASC
		LIMIT `+limitArg+`
	`, args...)
	if err != nil {
		// 2026-09-29 (审计二十一轮): 存储不可用走 503 降级契约（下同）。
		if IsStorageUnavailable(err) {
			WriteStorageDegraded(w, observability.StorageComponentList, err)
			return
		}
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
			slog.Warn("no-topic: skip corrupt row", "error", err)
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
		if IsStorageUnavailable(err) {
			WriteStorageDegraded(w, observability.StorageComponentList, err)
			return
		}
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	if messages == nil {
		messages = []map[string]any{}
	}

	resp := map[string]any{
		"task_id":                 virtualTaskID,
		"session_id":              nilStr(sessionID),
		"messages":                messages,
		"message_count":           len(messages),
		"request_count":           len(messages),
		"hours":                   hours,
		"api_key_prefix":          prefix,
		"total_prompt_tokens":     totalPromptTokens,
		"total_completion_tokens": totalCompletionTokens,
		"total_cost_usd":          totalCost,
	}
	if hourStart != "" {
		resp["hour_start"] = hourStart
	}
	if title, ok := h.loadStoredSessionTitle(ctx, virtualTaskID, ""); ok {
		resp["title"] = title
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleNoTopicSessionSummarizeTitle(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	prefix, hours, hourStart := noTopicSessionParams(r)
	if prefix == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "prefix required", nil)
		return
	}

	virtualTaskID := noTopicSessionKey(prefix, hourStart)
	ctx, cancel := context.WithTimeout(r.Context(), adminLLMHandlerCtxTimeout())
	defer cancel()

	logs, err := h.loadNoTopicTaskLogsForTitle(ctx, prefix, hours, hourStart, r)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	if len(logs) < 1 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "该会话暂无请求记录，无法生成标题", nil)
		return
	}

	corpus := buildSummaryCorpus(logs)
	if len(strings.TrimSpace(corpus)) < sessionTitleMinCorpusLen {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "会话有效语料不足，无法生成可靠标题", nil)
		return
	}

	keyID, apiKey, err := h.pickFirstAvailableAPIKey(ctx, r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	turnHint := strings.Count(corpus, "\n[")
	if turnHint < 1 {
		turnHint = 1
	}
	userContent := fmt.Sprintf("以下会话共约 %d 条记录（语料已清洗）。请阅读全部内容后生成标题：\n%s", turnHint, corpus)

	llmRes, err := h.callAdminLLMChat(ctx, r, apiKey, adminLLMTaskSessionTitle, virtualTaskID, userContent)
	if err != nil {
		// 十七轮审计：502 回显上游 LLM 错误串（可能含端点细节），与 500
		// 收口政策对齐——真实错误进 slog，客户端给固定文案。
		slog.Error("no_topic session: title generation failed", "virtual_task_id", virtualTaskID, "err", err)
		respPkg.WriteJSONError(w, http.StatusBadGateway, "标题生成失败，请稍后重试", nil)
		return
	}
	title := normalizeSessionTitle(llmRes.Content)
	model := llmRes.ResolvedModel
	if !isValidSessionTitle(title) {
		respPkg.WriteJSONError(w, http.StatusBadGateway, "标题结果无效，请稍后重试", nil)
		return
	}

	if err := h.upsertSessionTitle(ctx, virtualTaskID, "", title, model, keyID); err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "保存标题失败", nil)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, sessionTitleResponse{
		Title: title,
		Meta: sessionTitleMeta{
			TaskID:      virtualTaskID,
			LogCount:    len(logs),
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			APIKeyID:    keyID,
			Model:       model,
		},
	})
}

func (h *Handler) loadNoTopicTaskLogsForTitle(ctx context.Context, prefix string, hours int, hourStart string, r *http.Request) ([]sessionLogForSummary, error) {
	where, args := noTopicLogsWhere(prefix, hours, r)
	var hourFrag string
	hourFrag, args = noTopicHourFilter(hourStart, args)
	where += hourFrag
	args = append(args, 300)
	limitArg := "$" + strconv.Itoa(len(args))

	rows, err := h.db.Query(ctx, `
		SELECT rl.ts, rl.request_preview, rl.response_preview,
		       COALESCE(rb.request_body::text, '') AS request_body,
		       COALESCE(rb.response_body::text, '') AS response_body,
		       `+requestLogStatusExpr+` AS request_status,
		       rl.error_kind, rl.client_model
		FROM request_logs_with_current_month rl
		LEFT JOIN `+dbpkg.SessionBodiesSourceSQL()+` rb
		  ON rb.request_id = rl.request_id
		`+where+`
		ORDER BY rl.ts ASC
		LIMIT `+limitArg+`
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []sessionLogForSummary
	for rows.Next() {
		var row sessionLogForSummary
		var errKind *string
		var clientModel *string
		if err := rows.Scan(&row.Ts, &row.RequestPreview, &row.ResponsePreview,
			&row.RequestBody, &row.ResponseBody,
			&row.RequestStatus, &errKind, &clientModel); err != nil {
			continue
		}
		row.ErrorKind = errKind
		row.ClientModel = clientModel
		logs = append(logs, row)
	}
	return logs, rows.Err()
}

func (h *Handler) handleNoTopicSessionExtractToMemora(w http.ResponseWriter, r *http.Request) {
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin role required for extract-to-memora", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	writer := h.memoraWriteClient()
	if writer == nil || writer.Disabled() {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "memora not configured", nil)
		return
	}

	prefix, hours, hourStart := noTopicSessionParams(r)
	if prefix == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "prefix required", nil)
		return
	}

	virtualTaskID := noTopicSessionKey(prefix, hourStart)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	var body extractToMemoraRequest
	// 2026-08-26 (P1-19 fix): empty body accepted silently, malformed
	// body rejected with 400. Previously every parse error was
	// silently discarded and the handler proceeded with the
	// zero-value struct, hiding client-side bugs.
	if r.Body != nil {
		if ok, _ := jsonbody.ReadOptional(w, r, &body); !ok {
			return
		}
	}
	includeResponses := true

	apiKeyID, tenantID, err := h.noTopicAPIKeyAndTenant(ctx, prefix, hours, r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "no logs found for this no-topic session", nil)
		return
	}

	userID := memory.UserID(tenantID, apiKeyID, virtualTaskID)
	if userID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot derive memora user_id", nil)
		return
	}

	turns, err := h.loadNoTopicPreviewTurns(ctx, prefix, hours, hourStart, r, 500)
	if err != nil {
		if IsStorageUnavailable(err) {
			WriteStorageDegraded(w, observability.StorageComponentList, err)
			return
		}
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}

	var existingFacts []string
	searchCtx, searchCancel := context.WithTimeout(ctx, 8*time.Second)
	memories, searchErr := writer.Search(searchCtx, userID, "", 30)
	searchCancel()
	if searchErr == nil {
		for _, m := range memories {
			if m.Text != "" {
				existingFacts = append(existingFacts, m.Text)
			}
		}
	}

	stats := memory.ExtractFromPreviews(turns, existingFacts, includeResponses)
	projectID := strings.TrimSpace(os.Getenv("MEMORA_PROJECT_ID"))
	if projectID == "" {
		projectID = "kaixuan-1-deploy"
	}

	resp := map[string]any{
		"task_id":            virtualTaskID,
		"user_id":            userID,
		"project_id":         projectID,
		"written":            0,
		"skipped_noise":      stats.SkippedNoise,
		"skipped_duplicate":  stats.SkippedDuplicate,
		"memora_message_ids": []string{},
		"extracted_at":       time.Now().UTC().Format(time.RFC3339),
		"samples":            truncateSamples(stats.Candidates, 5),
	}

	if body.DryRun || len(stats.Candidates) == 0 {
		respPkg.WriteJSON(w, http.StatusOK, resp)
		return
	}

	written := 0
	var writeErr error
	for _, fact := range stats.Candidates {
		msgs := []memory.Message{
			{Role: "user", Content: "[会话提炼] " + fact},
		}
		info := map[string]any{
			"task_id":    virtualTaskID,
			"source":     "session_extract",
			"project_id": projectID,
			"api_key_id": apiKeyID,
		}
		addCtx, addCancel := context.WithTimeout(ctx, 8*time.Second)
		err := writer.AddMessage(addCtx, userID, msgs, info)
		addCancel()
		if err != nil {
			writeErr = err
			break
		}
		written++
	}

	resp["written"] = written
	status := "ok"
	if writeErr != nil {
		status = "partial"
		if written == 0 {
			status = "error"
			_ = h.upsertExtractionLog(ctx, virtualTaskID, written, stats.SkippedNoise, stats.SkippedDuplicate, status, map[string]any{
				"error": writeErr.Error(),
			})
			respPkg.WriteJSONError(w, http.StatusBadGateway, "memora write failed: "+writeErr.Error(), nil)
			return
		}
		resp["error"] = writeErr.Error()
	}
	_ = h.upsertExtractionLog(ctx, virtualTaskID, written, stats.SkippedNoise, stats.SkippedDuplicate, status, map[string]any{
		"samples": resp["samples"],
	})
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleNoTopicSessionExtractionStatus(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	prefix, _, hourStart := noTopicSessionParams(r)
	if prefix == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "prefix required", nil)
		return
	}
	virtualTaskID := noTopicSessionKey(prefix, hourStart)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var extractedAt time.Time
	var written, skippedNoise, skippedDuplicate int
	var status string
	var detail []byte
	err := h.db.QueryRow(ctx, `
		SELECT extracted_at, written, skipped_noise, skipped_duplicate, status, COALESCE(detail, '{}'::jsonb)
		FROM session_memora_extraction_log
		WHERE task_id = $1
	`, virtualTaskID).Scan(&extractedAt, &written, &skippedNoise, &skippedDuplicate, &status, &detail)
	if err != nil {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"task_id":   virtualTaskID,
			"extracted": false,
		})
		return
	}
	var detailObj any
	jsoncol.Decode("admin.noTopicSession.extractionStatus/detail", detail, &detailObj)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"task_id":           virtualTaskID,
		"extracted":         true,
		"extracted_at":      extractedAt.UTC().Format(time.RFC3339),
		"written":           written,
		"skipped_noise":     skippedNoise,
		"skipped_duplicate": skippedDuplicate,
		"status":            status,
		"detail":            detailObj,
	})
}

func (h *Handler) noTopicAPIKeyAndTenant(ctx context.Context, prefix string, hours int, r *http.Request) (apiKeyID int, tenantID string, err error) {
	var apiKeyIDPtr *int64
	var tenantIDPtr *string
	where, args := noTopicLogsWhere(prefix, hours, r)
	err = h.db.QueryRow(ctx, `
		SELECT api_key_id, tenant_id FROM request_logs_with_current_month
		`+where+` AND api_key_id IS NOT NULL
		ORDER BY ts DESC LIMIT 1
	`, args...).Scan(&apiKeyIDPtr, &tenantIDPtr)
	if err != nil || apiKeyIDPtr == nil {
		return 0, "", fmt.Errorf("no logs found")
	}
	if tenantIDPtr != nil {
		tenantID = *tenantIDPtr
	}
	return int(*apiKeyIDPtr), tenantID, nil
}

func (h *Handler) loadNoTopicPreviewTurns(ctx context.Context, prefix string, hours int, hourStart string, r *http.Request, limit int) ([]memory.PreviewTurn, error) {
	where, args := noTopicLogsWhere(prefix, hours, r)
	var hourFrag string
	hourFrag, args = noTopicHourFilter(hourStart, args)
	where += hourFrag
	args = append(args, limit)
	limitArg := "$" + strconv.Itoa(len(args))

	rows, err := h.db.Query(ctx, `
		SELECT request_preview, response_preview, work_type, request_mode
		FROM request_logs_with_current_month
		`+where+`
		ORDER BY ts ASC
		LIMIT `+limitArg+`
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var turns []memory.PreviewTurn
	for rows.Next() {
		var prompt, response, workType, reqMode *string
		if err := rows.Scan(&prompt, &response, &workType, &reqMode); err != nil {
			continue
		}
		dir := "user"
		if workType != nil && (*workType == "agent" || *workType == "memora") {
			dir = "assistant"
		} else if reqMode != nil {
			mode := strings.ToLower(*reqMode)
			if mode == "completion" || mode == "embedding" {
				dir = "assistant"
			}
		}
		pt := memory.PreviewTurn{Direction: dir}
		if prompt != nil {
			pt.PromptPreview = *prompt
		}
		if response != nil {
			pt.ResponsePreview = *response
		}
		turns = append(turns, pt)
	}
	return turns, rows.Err()
}
