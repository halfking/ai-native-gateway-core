package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/memory" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

const (
	sessionSummaryMinCorpusLen = 180
	sessionSummaryMaxCorpusLen = 12000
	sessionSummaryCacheTTL     = 10 * time.Minute
)

var (
	reXMLLikeTag   = regexp.MustCompile(`(?is)<\/?[a-zA-Z][^>]{0,120}>`)
	reFenceBlock   = regexp.MustCompile("(?is)```(?:json|xml|yaml|tool|function_call|tool_calls|tool_results)?\\s*[\\s\\S]*?```")
	reBase64Chunk  = regexp.MustCompile(`(?i)[A-Za-z0-9+/]{180,}={0,2}`)
	reTraceNoise   = regexp.MustCompile(`(?im)\b(trace[_-]?id|request[_-]?id|span[_-]?id|correlation[_-]?id)\s*[:=]\s*[A-Za-z0-9._:-]{8,}`)
	reJSONLikeBlob = regexp.MustCompile(`(?is)\{[^{}]{500,}\}`)

	// sessionSummaryCache caches LLM results to avoid redundant calls.
	// key: "session_id:log_count", value: cachedSessionSummary
	sessionSummaryCache sync.Map
)

type cachedSessionSummary struct {
	Summary   string
	KeyPoints []string
	Model     string
	KeyID     int
	CachedAt  time.Time
}

func (c *cachedSessionSummary) expired() bool {
	return time.Since(c.CachedAt) > sessionSummaryCacheTTL
}

type sessionSummaryRequest struct {
	GwSessionID string `json:"gw_session_id"`
}

type sessionSummaryMeta struct {
	SessionID   string `json:"session_id"`
	LogCount    int    `json:"log_count"`
	DataFrom    string `json:"data_from"`
	DataTo      string `json:"data_to"`
	GeneratedAt string `json:"generated_at"`
	APIKeyID    int    `json:"api_key_id"`
	Model       string `json:"model"`
}

type sessionSummaryResponse struct {
	Summary   string             `json:"summary"`
	KeyPoints []string           `json:"key_points"`
	Meta      sessionSummaryMeta `json:"meta"`
}

type sessionLogForSummary struct {
	Ts              time.Time
	RequestPreview  *string
	ResponsePreview *string
	RequestBody     *string
	ResponseBody    *string
	RequestStatus   string
	ErrorKind       *string
	ClientModel     *string
}

func (h *Handler) handleSessionSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	var req sessionSummaryRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.GwSessionID = strings.TrimSpace(req.GwSessionID)
	if req.GwSessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "gw_session_id required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), adminLLMHandlerCtxTimeout())
	defer cancel()

	logs, err := h.loadSessionLogsForSummary(ctx, r, req.GwSessionID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	if len(logs) < 2 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "日志条数不足，至少需要 2 条同会话记录", nil)
		return
	}

	corpus := buildSummaryCorpus(logs)
	if len(strings.TrimSpace(corpus)) < sessionSummaryMinCorpusLen {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "日志有效语料不足，无法生成可靠总结", nil)
		return
	}

	keyID, apiKey, err := h.pickFirstAvailableAPIKey(ctx, r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	model := adminLLMModelAuto

	// Check cache
	cacheKey := fmt.Sprintf("%s:%d", req.GwSessionID, len(logs))
	if cached, ok := sessionSummaryCache.Load(cacheKey); ok {
		if cs, ok := cached.(*cachedSessionSummary); ok && !cs.expired() {
			meta := sessionSummaryMeta{
				SessionID:   req.GwSessionID,
				LogCount:    len(logs),
				DataFrom:    logs[0].Ts.UTC().Format(time.RFC3339),
				DataTo:      logs[len(logs)-1].Ts.UTC().Format(time.RFC3339),
				GeneratedAt: cs.CachedAt.UTC().Format(time.RFC3339),
				APIKeyID:    cs.KeyID,
				Model:       cs.Model,
			}
			respPkg.WriteJSON(w, http.StatusOK, sessionSummaryResponse{
				Summary:   cs.Summary,
				KeyPoints: cs.KeyPoints,
				Meta:      meta,
			})
			return
		}
	}

	summary, keyPoints, resolvedModel, err := h.callSessionSummaryLLM(ctx, r, apiKey, req.GwSessionID, corpus)
	if err != nil {
		slog.Error("session summary: generation failed", "gw_session_id", req.GwSessionID, "err", err)
		respPkg.WriteJSONError(w, http.StatusBadGateway, "总结生成失败，请稍后重试", nil)
		return
	}
	if resolvedModel != "" {
		model = resolvedModel
	}
	if !isValidSummary(summary, keyPoints) {
		respPkg.WriteJSONError(w, http.StatusBadGateway, "总结结果无效，请稍后重试", nil)
		return
	}

	// Store in cache
	sessionSummaryCache.Store(cacheKey, &cachedSessionSummary{
		Summary:   summary,
		KeyPoints: keyPoints,
		Model:     model,
		KeyID:     keyID,
		CachedAt:  time.Now(),
	})

	meta := sessionSummaryMeta{
		SessionID:   req.GwSessionID,
		LogCount:    len(logs),
		DataFrom:    logs[0].Ts.UTC().Format(time.RFC3339),
		DataTo:      logs[len(logs)-1].Ts.UTC().Format(time.RFC3339),
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		APIKeyID:    keyID,
		Model:       model,
	}
	respPkg.WriteJSON(w, http.StatusOK, sessionSummaryResponse{
		Summary:   summary,
		KeyPoints: keyPoints,
		Meta:      meta,
	})
}

func (h *Handler) loadSessionLogsForSummary(ctx context.Context, r *http.Request, sessionID string) ([]sessionLogForSummary, error) {
	args := []any{sessionID}
	where := "WHERE gw_session_id = $1"
	tenantFrag, tenantArgs, _ := tenantLogsClause(r, 2)
	where += tenantFrag
	args = append(args, tenantArgs...)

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
		LIMIT 300
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]sessionLogForSummary, 0, 32)
	for rows.Next() {
		var item sessionLogForSummary
		if err := rows.Scan(
			&item.Ts,
			&item.RequestPreview,
			&item.ResponsePreview,
			&item.RequestBody,
			&item.ResponseBody,
			&item.RequestStatus,
			&item.ErrorKind,
			&item.ClientModel,
		); err != nil {
			// Skip unscannable rows (e.g. type mismatch) but don't silently swallow.
			warnRowSkip("logs.loadSessionLogsForSummary", err)
			continue
		}
		out = append(out, item)
	}
	// 摘要是 LLM 总结的输入：截断的输入会生成"看起来正常"的错摘要，
	// 比失败更难发现。上抛（文件内 sibling loadSessionLogsBySessionID
	// 已用 return out, rows.Err() 定调）。
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadSessionLogsBySessionID (2026-08-06) loads up to `limit` successful
// session request logs by gw_session_id, ordered ASC. It is a slim
// Handler-level variant of admin/auto_title_generator.go's
// loadSessionLogsForTitle (which lives on AutoTitleGenerator and accepts
// only a fixed limit=5). The summary generator needs a configurable limit
// because map-reduce pulls more rows than the title generator does.
//
// Returns nil, nil when h.db is nil so callers can be defensive without
// a hard dependency on a configured DB.
func (h *Handler) loadSessionLogsBySessionID(ctx context.Context, sessionID, tenantID string, limit int) ([]sessionLogForSummary, error) {
	if h == nil || h.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := h.db.Query(ctx, `
		SELECT rl.ts, rl.request_preview, rl.response_preview,
		       COALESCE(rb.request_body::text, '') AS request_body,
		       COALESCE(rb.response_body::text, '') AS response_body,
		       `+requestLogStatusExpr+` AS request_status,
		       rl.error_kind, rl.client_model
		FROM request_logs_with_current_month rl
		LEFT JOIN `+dbpkg.SessionBodiesSourceSQL()+` rb ON rb.request_id = rl.request_id
		WHERE rl.gw_session_id = $1 AND rl.tenant_id = $2
		ORDER BY rl.ts ASC
		LIMIT $3
	`, sessionID, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []sessionLogForSummary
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
		out = append(out, row)
	}
	return out, rows.Err()
}

func (h *Handler) pickFirstAvailableAPIKey(ctx context.Context, r *http.Request) (id int, apiKey string, err error) {
	args := []any{}
	where := []string{
		"ak.enabled = TRUE",
		"COALESCE(ak.status, 'active') = 'active'",
		"(ak.expires_at IS NULL OR ak.expires_at > now())",
	}
	if IsTenantAdmin(r) {
		where = append(where, fmt.Sprintf("ak.tenant_id = $%d", len(args)+1))
		args = append(args, GetTenantID(r))
	}

	var ciphertext string
	query := `SELECT ak.id, ak.key_ciphertext
		FROM api_keys ak
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY ak.id ASC
		LIMIT 1`
	if err := h.db.QueryRow(ctx, query, args...).Scan(&id, &ciphertext); err != nil {
		return 0, "", fmt.Errorf("当前用户无可用 API Key")
	}
	if !isRevealableKeyCiphertext(ciphertext) {
		return 0, "", fmt.Errorf("当前用户无可用 API Key")
	}
	apiKey, err = h.decryptCredStr(ciphertext)
	if err != nil || strings.TrimSpace(apiKey) == "" {
		return 0, "", fmt.Errorf("当前用户无可用 API Key")
	}
	return id, strings.TrimSpace(apiKey), nil
}

func buildSummaryCorpus(logs []sessionLogForSummary) string {
	var b strings.Builder
	for _, row := range logs {
		d := extractTurnDisplay(row.RequestBody, row.ResponseBody, row.RequestPreview, row.ResponsePreview)
		ts := row.Ts.UTC().Format(time.RFC3339)
		b.WriteString(buildTurnCorpusLine(ts, d, row.RequestStatus, row.ErrorKind))
	}
	corpus := strings.TrimSpace(b.String())
	// 2026-09-29 (审计二十一轮): 按 rune 截断——corpus 常含 CJK，
	// 字节切会截出非法 UTF-8 前缀进 LLM 语料（与 generateFallbackSummary
	// 同款修正）。
	// 2026-09-29 (审计二十二轮): 守卫必须同为 rune 口径——原实现守卫按字节
	// （len(corpus)）而截断按 rune，CJK 语料落在 12001~36000 字节且 rune 数
	// <12000 的带宽（如 5000 个 CJK 字符=15000B）时 runes[:12000] 直接
	// slice bounds out of range panic，logs-summary 端点被打挂。PoC 复现于
	// TestBuildSummaryCorpusRuneGuardCJKBand。
	if runes := []rune(corpus); len(runes) > sessionSummaryMaxCorpusLen {
		corpus = string(runes[:sessionSummaryMaxCorpusLen])
	}
	return corpus
}

func sanitizeSummaryText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reFenceBlock.ReplaceAllString(s, " ")
	s = strings.NewReplacer(
		`"tool_calls":`, " ",
		`"function_call":`, " ",
		`"tool_results":`, " ",
		`"tool_result":`, " ",
		`"arguments":`, " ",
	).Replace(s)
	s = reXMLLikeTag.ReplaceAllString(s, " ")
	s = reTraceNoise.ReplaceAllString(s, " ")
	s = reBase64Chunk.ReplaceAllString(s, " ")
	s = reJSONLikeBlob.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 800 {
		s = s[:800]
	}
	return strings.TrimSpace(s)
}

func (h *Handler) callSessionSummaryLLM(ctx context.Context, r *http.Request, apiKey, sessionID, corpus string) (summary string, keyPoints []string, model string, err error) {
	userContent := "请总结以下会话日志（语料已清洗，格式 [时间][角色] 内容）：\n" + corpus
	res, err := h.callAdminLLMChat(ctx, r, apiKey, adminLLMTaskSessionSummary, sessionID, userContent)
	if err != nil {
		return "", nil, "", err
	}
	model = res.ResolvedModel
	content := strings.TrimSpace(res.Content)
	if content == "" {
		return "", nil, model, fmt.Errorf("empty completion content")
	}
	var parsed struct {
		Summary   string   `json:"summary"`
		KeyPoints []string `json:"key_points"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		s := sanitizeSummaryText(content)
		return s, nil, model, nil
	}
	keyPoints = make([]string, 0, len(parsed.KeyPoints))
	for _, p := range parsed.KeyPoints {
		pp := strings.TrimSpace(p)
		if pp != "" {
			keyPoints = append(keyPoints, pp)
		}
	}
	return strings.TrimSpace(parsed.Summary), keyPoints, model, nil
}

func gatewayEndpointFromRequest(r *http.Request) string {
	if r == nil {
		return "http://127.0.0.1:8080"
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "127.0.0.1:8080"
	}
	return scheme + "://" + host
}

func isValidSummary(summary string, keyPoints []string) bool {
	s := strings.TrimSpace(summary)
	if len(s) < 40 {
		return false
	}
	if strings.ContainsAny(s, "<>") {
		return false
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "redacted") || strings.Contains(lower, "thinking") {
		return false
	}
	if strings.Contains(lower, "无法总结") || strings.Contains(lower, "无足够信息") {
		return false
	}
	if len(keyPoints) == 0 && len(s) < 80 {
		return false
	}
	for _, kp := range keyPoints {
		kp = strings.TrimSpace(kp)
		if kp == "" {
			continue
		}
		if strings.ContainsAny(kp, "<>") {
			return false
		}
		kpl := strings.ToLower(kp)
		if strings.Contains(kpl, "redacted") || strings.Contains(kpl, "thinking") {
			return false
		}
	}
	return true
}

// ── Session Summary → Memora ─────────────────────────────────────────

type sessionSummaryToMemoraResponse struct {
	Summary   string             `json:"summary"`
	KeyPoints []string           `json:"key_points"`
	Meta      sessionSummaryMeta `json:"meta"`
	Memora    memoraWriteResult  `json:"memora"`
}

type memoraWriteResult struct {
	Written   int    `json:"written"`
	UserID    string `json:"user_id"`
	ProjectID string `json:"project_id"`
	Status    string `json:"status"` // ok | partial | skipped
	Error     string `json:"error,omitempty"`
}

func (h *Handler) handleSessionSummaryToMemora(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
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

	var req sessionSummaryRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.GwSessionID = strings.TrimSpace(req.GwSessionID)
	if req.GwSessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "gw_session_id required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	logs, err := h.loadSessionLogsForSummary(ctx, r, req.GwSessionID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	if len(logs) < 2 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "日志条数不足，至少需要 2 条同会话记录", nil)
		return
	}

	corpus := buildSummaryCorpus(logs)
	if len(strings.TrimSpace(corpus)) < sessionSummaryMinCorpusLen {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "日志有效语料不足，无法生成可靠总结", nil)
		return
	}

	keyID, apiKey, err := h.pickFirstAvailableAPIKey(ctx, r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	model := adminLLMModelAuto

	// Check cache first
	cacheKey := fmt.Sprintf("%s:%d", req.GwSessionID, len(logs))
	var summary string
	var keyPoints []string
	if cached, ok := sessionSummaryCache.Load(cacheKey); ok {
		if cs, ok := cached.(*cachedSessionSummary); ok && !cs.expired() {
			summary = cs.Summary
			keyPoints = cs.KeyPoints
		}
	}
	if summary == "" {
		var resolvedModel string
		summary, keyPoints, resolvedModel, err = h.callSessionSummaryLLM(ctx, r, apiKey, req.GwSessionID, corpus)
		if err != nil {
			slog.Error("session summary: generation failed", "gw_session_id", req.GwSessionID, "err", err)
			respPkg.WriteJSONError(w, http.StatusBadGateway, "总结生成失败，请稍后重试", nil)
			return
		}
		if resolvedModel != "" {
			model = resolvedModel
		}
		if !isValidSummary(summary, keyPoints) {
			respPkg.WriteJSONError(w, http.StatusBadGateway, "总结结果无效，请稍后重试", nil)
			return
		}
		sessionSummaryCache.Store(cacheKey, &cachedSessionSummary{
			Summary:   summary,
			KeyPoints: keyPoints,
			Model:     model,
			KeyID:     keyID,
			CachedAt:  time.Now(),
		})
	}

	meta := sessionSummaryMeta{
		SessionID:   req.GwSessionID,
		LogCount:    len(logs),
		DataFrom:    logs[0].Ts.UTC().Format(time.RFC3339),
		DataTo:      logs[len(logs)-1].Ts.UTC().Format(time.RFC3339),
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		APIKeyID:    keyID,
		Model:       model,
	}

	// Write to Memora
	projectID := strings.TrimSpace(os.Getenv("MEMORA_PROJECT_ID"))
	if projectID == "" {
		projectID = "kaixuan-1-deploy"
	}
	// Derive a Memora user_id from the session (namespaced to avoid collision with task-based extracts)
	memoraTaskID := "gw-session:" + req.GwSessionID
	// Round 47 compression v7 T13: tenant-namespaced user_id. The
	// session-summary admin endpoint runs as super_admin so we fall back to
	// "default" if the calling user has no tenant context. Single-tenant
	// installs stay on the legacy "k:<key_id>" layout.
	userID := memory.UserID("", keyID, memoraTaskID)

	facts := []string{"[会话总结] " + summary}
	for _, kp := range keyPoints {
		facts = append(facts, "[要点] "+kp)
	}

	mResult := memoraWriteResult{
		UserID:    userID,
		ProjectID: projectID,
	}

	written := 0
	var writeErr error
	for _, fact := range facts {
		msgs := []memory.Message{
			{Role: "user", Content: fact},
		}
		info := map[string]any{
			"session_id": req.GwSessionID,
			"source":     "session_summary",
			"project_id": projectID,
			"api_key_id": keyID,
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

	mResult.Written = written
	if writeErr != nil {
		if written == 0 {
			mResult.Status = "error"
			mResult.Error = writeErr.Error()
		} else {
			mResult.Status = "partial"
			mResult.Error = writeErr.Error()
		}
	} else {
		mResult.Status = "ok"
	}

	respPkg.WriteJSON(w, http.StatusOK, sessionSummaryToMemoraResponse{
		Summary:   summary,
		KeyPoints: keyPoints,
		Meta:      meta,
		Memora:    mResult,
	})
}
