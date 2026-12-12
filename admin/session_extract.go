package admin

// NOTE: All SELECTs on tenant-scoped tables (_request_logs etc.) in this file
// use sessionLogsWhere() which embeds tenantLogsClause()
// (admin/session_tenant.go) to inject "AND tenant_id = $N" for tenant_admin
// callers on non-default tenants. Super-admin / legacy admin_key /
// default-tenant callers see all rows.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/domains/memory" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/internal/jsoncol"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

const sessionContextPrefix = "/api/system/session-context/"

// handleSessionContextRoutes dispatches session-context sub-routes:
//   - POST .../{taskId}/extract-to-memora
//   - GET  .../{taskId}/extraction-status
//   - POST .../{taskId}/summarize-title
//   - PUT  .../{taskId}/title             (manual title override)
//   - DELETE .../{taskId}/title           (clear manual title)
//   - POST .../titles/batch               (bulk lookup, for request-logs list)
func (h *Handler) handleSessionContextRoutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, sessionContextPrefix)
	rest = strings.Trim(rest, "/")
	if rest == "" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "task_id required", nil)
		return
	}
	parts := strings.Split(rest, "/")

	// Special case: POST .../titles/batch — bulk title lookup keyed by
	// (task_id, scoped_session_id). Routed before the {taskId}/... fan-out
	// so the literal "titles" segment is not mistaken for a task id.
	if parts[0] == "titles" && len(parts) == 2 && parts[1] == "batch" {
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleSessionTitlesBatch(w, r)
		return
	}

	taskID := strings.TrimSpace(parts[0])
	if taskID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "task_id required", nil)
		return
	}
	if len(parts) == 1 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown session-context route", nil)
		return
	}
	switch parts[1] {
	case "extract-to-memora":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleSessionExtractToMemora(w, r, taskID)
	case "extraction-status":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleSessionExtractionStatus(w, r, taskID)
	case "summarize-title":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleSessionSummarizeTitle(w, r, taskID)
	case "title":
		switch r.Method {
		case http.MethodPut:
			h.handleSessionTitleUpdate(w, r, taskID)
		case http.MethodDelete:
			h.handleSessionTitleDelete(w, r, taskID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown session-context route", nil)
	}
}

type extractToMemoraRequest struct {
	DryRun           bool `json:"dry_run"`
	IncludeResponses bool `json:"include_responses"`
}

func (h *Handler) handleSessionExtractToMemora(w http.ResponseWriter, r *http.Request, taskID string) {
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

	var body extractToMemoraRequest
	if r.Body != nil {
		_ = readJSONRequired(r, &body)
	}
	includeResponses := true

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	sc := parseSessionScope(r)

	apiKeyID, err := h.sessionAPIKeyID(ctx, taskID, sc, r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "task not found: "+taskID, nil)
		return
	}
	// Round 47 compression v7 T13: tenant-namespaced user_id.
	// Extract tenant from the session's API key (keyInfo.TenantID via auth).
	// Fall back to "" (legacy single-tenant layout) if absent.
	tenantID := h.sessionTenantID(ctx, taskID, sc, r)
	userID := memory.UserID(tenantID, apiKeyID, taskID)
	if userID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot derive memora user_id", nil)
		return
	}

	turns, err := h.loadSessionPreviewTurns(ctx, taskID, sc, r, 500)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}

	var existingFacts []string
	searchCtx, searchCancel := context.WithTimeout(ctx, 8*time.Second)
	var memories []memory.Memory
	var searchErr error
	if adminSearcher, ok := writer.(interface {
		SearchAdmin(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error)
	}); ok {
		memories, searchErr = adminSearcher.SearchAdmin(searchCtx, userID, "", 30)
	} else {
		memories, searchErr = writer.Search(searchCtx, userID, "", 30)
	}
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
		"task_id":            taskID,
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
			"task_id":    taskID,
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
			_ = h.upsertExtractionLog(ctx, taskID, written, stats.SkippedNoise, stats.SkippedDuplicate, status, map[string]any{
				"error": writeErr.Error(),
			})
			respPkg.WriteJSONError(w, http.StatusBadGateway, "memora write failed: "+writeErr.Error(), nil)
			return
		}
		resp["error"] = writeErr.Error()
	}
	_ = h.upsertExtractionLog(ctx, taskID, written, stats.SkippedNoise, stats.SkippedDuplicate, status, map[string]any{
		"samples": resp["samples"],
	})
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleSessionExtractionStatus(w http.ResponseWriter, r *http.Request, taskID string) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if IsTenantAdmin(r) && GetTenantID(r) != "" && GetTenantID(r) != "default" {
		if !assertTaskInTenant(ctx, h.db, taskID, GetTenantID(r)) {
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{
				"task_id":   taskID,
				"extracted": false,
			})
			return
		}
	}

	var extractedAt time.Time
	var written, skippedNoise, skippedDuplicate int
	var status string
	var detail []byte
	err := h.db.QueryRow(ctx, `
		SELECT extracted_at, written, skipped_noise, skipped_duplicate, status, COALESCE(detail, '{}'::jsonb)
		FROM session_memora_extraction_log
		WHERE task_id = $1
	`, taskID).Scan(&extractedAt, &written, &skippedNoise, &skippedDuplicate, &status, &detail)
	if err != nil {
		// 「没有抽取记录」是正常业务态，返回 extracted:false；
		// 其余错误（连接失败/超时/表缺失）是 DB 故障——折叠成 extracted:false
		// 会把「服务不可用」伪装成「未抽取」（R50 遗留 #4），改 503 如实上报。
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{
				"task_id":   taskID,
				"extracted": false,
			})
			return
		}
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database query failed", nil)
		return
	}
	var detailObj any
	jsoncol.Decode("admin.sessionExtract.extractionStatus/detail", detail, &detailObj)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"task_id":           taskID,
		"extracted":         true,
		"extracted_at":      extractedAt.UTC().Format(time.RFC3339),
		"written":           written,
		"skipped_noise":     skippedNoise,
		"skipped_duplicate": skippedDuplicate,
		"status":            status,
		"detail":            detailObj,
	})
}

func (h *Handler) sessionAPIKeyID(ctx context.Context, taskID string, sc sessionScope, r *http.Request) (int, error) {
	where, args := sessionLogsWhere(taskID, sc, r)
	var apiKeyID *int64
	// 走 734 视图而非直读 _request_logs：视图体 = session 族（hot ∪ 月分区）
	// ∪ v1 冻结分支反连接。S4 停写（storage.request_logs_write_enabled=false）
	// 后直读物理表对新会话恒空，这里会静默返回 0 且无告警。
	err := h.db.QueryRow(ctx, `
		SELECT api_key_id FROM request_logs_with_current_month
		`+where+` AND api_key_id IS NOT NULL
		ORDER BY ts DESC LIMIT 1
	`, args...).Scan(&apiKeyID)
	if err != nil || apiKeyID == nil {
		return 0, err
	}
	return int(*apiKeyID), nil
}

// sessionTenantID fetches the tenant_id associated with the session rows for
// a task. Returns "" if unavailable (caller should pass that to
// memory.UserID which then falls back to the legacy single-tenant layout).
//
// Round 47 compression v7 T13: required so the Memora user_id we use to
// search Memora for compression-side-facts is tenant-namespaced. Without
// this we'd risk cross-tenant fact leakage per docs/multi-tenant-standards.md
// §3.2 Pattern A.
//
// S4 停写安全：读 734 视图（session 分支已拼装），不直读 _request_logs 物理表 ——
// 直读在停写后对新会话恒空，会让这里回落成 legacy 单租户布局。
func (h *Handler) sessionTenantID(ctx context.Context, taskID string, sc sessionScope, r *http.Request) string {
	where, args := sessionLogsWhere(taskID, sc, r)
	var tenantID *string
	err := h.db.QueryRow(ctx, `
		SELECT tenant_id FROM request_logs_with_current_month
		`+where+`
		ORDER BY ts DESC LIMIT 1
	`, args...).Scan(&tenantID)
	if err != nil || tenantID == nil {
		return ""
	}
	return *tenantID
}

func (h *Handler) loadSessionPreviewTurns(ctx context.Context, taskID string, sc sessionScope, r *http.Request, limit int) ([]memory.PreviewTurn, error) {
	where, args := sessionLogsWhere(taskID, sc, r)
	args = append(args, limit)
	limitArg := "$" + strconv.Itoa(len(args))
	rows, err := h.db.Query(ctx, `
		SELECT
			request_preview,
			response_preview,
			work_type,
			request_mode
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

func (h *Handler) upsertExtractionLog(ctx context.Context, taskID string, written, skippedNoise, skippedDuplicate int, status string, detail map[string]any) error {
	if h.db == nil {
		return nil
	}
	b, _ := json.Marshal(detail)
	_, err := h.db.Exec(ctx, `
		INSERT INTO session_memora_extraction_log
			(task_id, extracted_at, written, skipped_noise, skipped_duplicate, status, detail)
		VALUES ($1, NOW(), $2, $3, $4, $5, $6::jsonb)
		ON CONFLICT (task_id) DO UPDATE SET
			extracted_at = EXCLUDED.extracted_at,
			written = EXCLUDED.written,
			skipped_noise = EXCLUDED.skipped_noise,
			skipped_duplicate = EXCLUDED.skipped_duplicate,
			status = EXCLUDED.status,
			detail = EXCLUDED.detail
	`, taskID, written, skippedNoise, skippedDuplicate, status, string(b))
	return err
}

func truncateSamples(candidates []string, n int) []string {
	// Audit P2 fix (2026-06-22): guard against n < 0. Without this,
	// `len(candidates) <= n` is false for n<0 (e.g. 1<=-1 -> false),
	// falling through to `candidates[:n]` which panics.
	if n < 0 {
		return []string{}
	}
	if len(candidates) <= n {
		return candidates
	}
	return candidates[:n]
}

func (h *Handler) memoraWriteClient() interface {
	Disabled() bool
	AddMessage(ctx context.Context, userID string, messages []memory.Message, info map[string]any) error
	Search(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error)
} {
	if c, ok := h.memoraClient.(interface {
		Disabled() bool
		AddMessage(ctx context.Context, userID string, messages []memory.Message, info map[string]any) error
		Search(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error)
	}); ok {
		return c
	}
	return nil
}
