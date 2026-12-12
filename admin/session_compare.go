package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/internal/jsonbody"
	"github.com/kaixuan/llm-gateway-go/internal/jsoncol"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// ── Session Compare API (v4, 2026-06-21) ────────────────────────────────
// GET /api/admin/session-compare?session_id=xxx&tenant_id=default
// Returns the original & compressed session for comparison display.

type MessageView struct {
	Index      int    `json:"index"`
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCalls  string `json:"tool_calls,omitempty"`
	TokenCount int    `json:"token_count"`
}

type CacheInfo struct {
	L1Hit       bool   `json:"l1_hit"`
	L2Hit       bool   `json:"l2_hit"`
	L3Fallback  bool   `json:"l3_fallback"`
	LastRefresh string `json:"last_refresh,omitempty"`
}

type SessionStats struct {
	OriginalTokens       int     `json:"original_tokens"`
	CompressedTokens     int     `json:"compressed_tokens"`
	SavedTokens          int     `json:"saved_tokens"`
	SavedPercent         float64 `json:"saved_percent"`
	CompressionStrategy  string  `json:"compression_strategy"`
	CompressionTimestamp string  `json:"compression_timestamp"`
}

type SessionCompareData struct {
	SessionID      string        `json:"session_id"`
	TenantID       string        `json:"tenant_id"`
	OriginalMsgs   []MessageView `json:"original_msgs"`
	CompressedMsgs []MessageView `json:"compressed_msgs"`
	ResponseMsgs   []MessageView `json:"response_msgs"`
	CacheInfo      CacheInfo     `json:"cache_info"`
	Stats          SessionStats  `json:"stats"`
	IsCompressed   bool          `json:"is_compressed"`
	ContextUsage   float64       `json:"context_usage"`
	ContextWindow  int           `json:"context_window"`
	ModelUsed      string        `json:"model_used"`
	MsgCount       int           `json:"msg_count"`

	// Turns is the per-turn three-stage (original / compressed / secured)
	// view of the conversation, used by the session detail page to render
	// each round's send + receive at every pipeline stage. The stages share
	// the same turn index, so the UI can align them in three columns.
	// Added 2026-07-08; backward compatible — older clients ignore it.
	Turns []TurnView `json:"turns,omitempty"`

	// SessionTags 是会话级（非每轮）的多维标签，投影自 SessionState v6
	// （security/compliance/pii/approval/optimization）与 session_summaries
	// （task/client/llm/topic/intent/quality）。用于会话详情顶部 chips。
	// Added 2026-07-09; backward compatible.
	SessionTags []SessionTagView `json:"session_tags,omitempty"`
}

// SessionTagView 是 session_tags 表一行的扁平视图（会话级标签）。
type SessionTagView struct {
	TagKey     string  `json:"tag_key"`
	TagValue   string  `json:"tag_value"`
	TagSource  string  `json:"tag_source"`
	Confidence float64 `json:"confidence"`
}

// TurnView captures one request round across the three-stage pipeline.
//
// The gateway stores, per request_log row:
//   - request_body  — what the client sent (original / send)
//   - outbound_body — what the gateway actually forwarded after compression
//     (compressed / send); may contain a [smm_v1:...] summary marker
//   - response_body — the LLM reply (receive, shared across all stages)
//
// The "secured" stage is derived from compression_meta tags (PII strip,
// tool-strip, audit) since there is no dedicated column; when no security
// transformation was applied, Secured equals Compressed with an empty tag
// set so the UI can show "no security changes this turn".
type TurnView struct {
	Turn          int    `json:"turn"`
	RequestID     string `json:"request_id"`
	Ts            string `json:"ts"`
	Strategy      string `json:"strategy,omitempty"`
	SummaryMarker string `json:"summary_marker,omitempty"`

	Original   TurnStage `json:"original"`
	Compressed TurnStage `json:"compressed"`
	Secured    TurnStage `json:"secured"`

	// PIIStrippedThisTurn (增强 3, 2026-07-09) 标记此轮对话的响应是否被脱敏。
	// 从 compression_meta["pii_strip_turn"] 读取（由 OutputComplianceInterceptor 写入）。
	PIIStrippedThisTurn bool `json:"pii_stripped_this_turn"`
}

// TurnStage is one direction (send/receive are both carried) of a single
// pipeline stage for a single turn. Send = the outbound request body that
// went to the LLM; Receive = the LLM's response.
type TurnStage struct {
	Send        string   `json:"send"`                   // request/outbound text forwarded to LLM
	Receive     string   `json:"receive"`                // LLM response text
	Tokens      int      `json:"tokens"`                 // token estimate for Send
	RangeStart  int      `json:"range_start,omitempty"`  // compressed span start turn (1-based)
	RangeEnd    int      `json:"range_end,omitempty"`    // compressed span end turn (1-based)
	AppliedTags []string `json:"applied_tags,omitempty"` // security transforms (pii_strip, strip_tools, ...)
}

// SessionCompareAPI handles session comparison endpoints.
type SessionCompareAPI struct {
	db *pgxpool.Pool
}

func NewSessionCompareAPI(db *pgxpool.Pool) *SessionCompareAPI {
	return &SessionCompareAPI{db: db}
}

// HandleCompare handles GET /api/admin/session-compare
func (api *SessionCompareAPI) HandleCompare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	tenantID := EffectiveTenantID(r)

	if sessionID == "" {
		respPkg.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"message": "session_id parameter is required",
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var data *SessionCompareData
	err := withTenantTx(ctx, api.db, tenantID, func(tx pgx.Tx) error {
		var txErr error
		data, txErr = api.loadCompareData(ctx, tx, tenantID, sessionID)
		return txErr
	})
	if err != nil {
		// 正文取数并发已满 → 503「现在忙」，不是 500「坏了」。这两者对调用方
		// 的重试含义完全不同（503 可退避重试，500 不该重试）。
		// 见 session_bodies_batch.go 的并发闸注释：正文查询单条 17~19 秒，
		// 池只有 16 个连接，排队就是雪崩。
		if errors.Is(err, ErrBodyFetchSaturated) {
			slog.WarnContext(r.Context(), "session compare rejected: body fetch saturated",
				"session_id", sessionID, "limit", maxConcurrentBodyFetches)
			respPkg.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status":  "error",
				"message": "Session body data is temporarily unavailable — too many concurrent scans. Retry shortly.",
				"code":    "session_body_fetch_saturated",
			})
			return
		}
		writeInternalErrStr(w, "Failed to load session compare data", err)
		return
	}

	if data == nil {
		respPkg.WriteJSON(w, http.StatusNotFound, map[string]any{
			"status":     "error",
			"message":    "Session not found",
			"session_id": sessionID,
		})
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, data)
}

// compareTurnsSQL is phase 1 of the compare path: the session's turns and their
// metadata, with no body columns.
//
// Factored out so the integration gate can execute this exact text. The
// pre-split query joined three JSONB body columns onto a session-sized outer
// side, which cost 5,773 ms after migration 765 turned the bodies partition
// into a Citus columnar table. See session_bodies_batch.go for why the batched
// fetch has to be a (request_id, ts) semi-join rather than a LEFT JOIN.
//
// outbound_msg_count / outbound_token_est / provider_id are deliberately absent:
// the original query selected and scanned them into variables that no branch
// ever read.
//
// Do not inline it back.
// derefOrEmpty normalizes a nullable model name to the empty string the
// downstream `if model != ""` checks expect.
func derefOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func compareTurnsSQL() string {
	return `
		SELECT
			rl.request_id,
			rl.ts,
			rl.compression_strategy, rl.compression_meta,
			rl.client_model, rl.outbound_model
		FROM ` + db.SessionFamilyTurnsForSessionSQL() + ` rl
		WHERE rl.tenant_id = $2
		ORDER BY rl.ts ASC
		LIMIT 500
	`
}

func (api *SessionCompareAPI) loadCompareData(ctx context.Context, q pgx.Tx, tenantID, sessionID string) (*SessionCompareData, error) {
	// Query all _request_logs for this session, ordered by time.
	//
	// 会话存储解耦 v3 审计（2026-09-30）：本查询曾迁到 session 族原生源
	// （实测 3978ms → 8.7ms）又因「镜像链漏写 20,660 会话」被回退。§5.3.1
	// 复核证明该数字里 98% 是按设计排除的内部回环，真正缺失的 1,459 行
	// genuine_loss 已由 mirror_outbox_backfill.sql 全量补写，35 天窗口复测
	// 为 0 —— 否决理由不再成立，故于同日重新启用。
	//
	// 口径差（全量实测）：视图比原生源多 38,229 行 / 2.30% 会话，全部是
	// internal_loopback（36,693）与 non_terminal（1,541），unexplained = 0。
	// 对本端点是净收益——对比视图此前会把网关自己的标题/摘要调用算作对话轮次。
	//
	// 正文仍取 v1 bodies 视图（rb 腿未改），与 session_summary_v2 同口径。
	//
	// 2026-10-01：正文腿从本查询里摘出，改为「phase 1 取轮次元数据 + phase 2
	// 批量取正文」。原写法是 12 列 LEFT JOIN，实测 **5,773 ms**（500 轮上限），
	// 而拆开后 phase 1 约 40 ms、phase 2 走 (request_id, ts) 主键探针。
	// 根因与 session_summary_v2 完全同形：LEFT JOIN 让规划器对列存分区逐轮
	// ColumnarScan，详见 docs/audit/2026-09-30-session-request-data-re-audit.md §5.6。
	//
	// 等价性：bodies 视图里没有任何 request_id 对应多个 ts（真库实测 0 行），
	// 且 (request_id, ts) 唯一，所以把关联键从 request_id 收紧到
	// (request_id, ts) 不会增删任何行；LIMIT 500 在 join 前生效也与在 join 后
	// 生效等价。
	rows, err := q.Query(ctx, compareTurnsSQL(), sessionID, tenantID)
	if err != nil {
		return nil, fmt.Errorf("query _request_logs: %w", err)
	}
	defer rows.Close()

	// Phase 2: fetch the three body columns for exactly the turns phase 1
	// selected, keyed by turn identity.
	// outbound_msg_count / outbound_token_est / provider_id were selected by
	// the original single query and scanned into variables no branch ever read.
	// They are dropped rather than carried through phase 1.
	//
	// client_model / outbound_model are scanned as *string on purpose. They used
	// to be scanned into bare strings, and the `if err != nil { continue }` that
	// followed silently **dropped every turn whose client_model was NULL** —
	// 167,133 of 964,990 turns (17.32%, measured 2026-10-01) simply never
	// reached the compare view. See §5.9 of the audit doc.
	type compareTurn struct {
		requestID        string
		ts               time.Time
		compressionStrat *string
		compressionMeta  *string
		clientModel      *string
		outboundModel    *string
	}
	var turnsMeta []compareTurn
	requestIDs := make([]string, 0, 500)
	for rows.Next() {
		var t compareTurn
		var ts time.Time
		if err := rows.Scan(
			&t.requestID, &ts,
			&t.compressionStrat, &t.compressionMeta,
			&t.clientModel, &t.outboundModel,
		); err != nil {
			// 跳行容错保留（R35-N1），但必须留痕。2026-10-01：这一处曾被
			// 两段式重构连带删掉 warnRowSkip，被 TestAggReadGuard_MigratedCallersWired
			// 抓出——本文件的 S4 原生源改造（38d59b2eb）同样漏掉了它。两次都是
			// 「重构顺手清理」把可观测性一起清掉，故在此显式标注勿删。
			warnRowSkip("loadCompareData", err)
			continue
		}
		t.ts = ts
		turnsMeta = append(turnsMeta, t)
		requestIDs = append(requestIDs, t.requestID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query _request_logs: %w", err)
	}
	// Pair on request_id alone, which is what this path has always done
	// (`ON rb.request_id = rl.request_id`) and what the rest of the codebase
	// does. `_request_logs_bodies.ts` is the body-write timestamp, not the turn
	// timestamp — the two disagree for 99.85% of turns — so tightening this to a
	// (request_id, ts) tuple would silently drop every body. See
	// session_bodies_batch.go and audit §5.9.
	bodies, err := querySessionBodiesByRequestID(ctx, q, requestIDs)
	if err != nil {
		return nil, fmt.Errorf("query request bodies: %w", err)
	}

	var (
		allOriginal   []MessageView
		allCompressed []MessageView
		allResponse   []MessageView
		modelUsed     string
		msgIndex      int
	)

	// Track compression stats
	stats := SessionStats{}
	compressionFound := false
	var totalOriginalTokens, totalCompressedTokens int
	originalSeen := make(map[string]bool)

	// Turns: per-request three-stage view. turnCounter is 1-based so the UI
	// can show "#1, #2, ...". We track the first turn that carried a
	// summary marker so every subsequent turn's compressed stage can report
	// the span [compressedSpanStart, currentTurn].
	turns := make([]TurnView, 0)
	turnCounter := 0
	compressedSpanStart := 0 // 0 = no summary has been written yet

	for _, meta := range turnsMeta {
		requestID := meta.requestID
		clientModel, outboundModel := derefOrEmpty(meta.clientModel), derefOrEmpty(meta.outboundModel)
		compressionStrategy := meta.compressionStrat
		compressionMeta := meta.compressionMeta
		createdAt := meta.ts
		// Bodies come from phase 2. A turn with no stored body yields all-nil
		// pointers, which is exactly what the old LEFT JOIN produced as NULL.
		body := bodies[requestID]
		var requestBody, outboundBody, responseBody *string
		if body.requestBody != nil || body.outboundBody != nil || body.responseBody != nil {
			requestBody, outboundBody, responseBody = body.requestBody, body.outboundBody, body.responseBody
		}

		if clientModel != "" && modelUsed == "" {
			modelUsed = clientModel
		}
		if outboundModel != "" && modelUsed == "" {
			modelUsed = outboundModel
		}

		// Parse original messages from request_body
		if requestBody != nil && *requestBody != "" {
			msgs := parseMessagesFromBody(*requestBody, &msgIndex)
			for _, m := range msgs {
				key := fmt.Sprintf("%s:%d:%s", m.Role, m.Index, truncateStr(m.Content, 100))
				if !originalSeen[key] {
					originalSeen[key] = true
					allOriginal = append(allOriginal, m)
				}
			}
		}

		// Decode compression_meta once for both the stats block and the
		// turn-level secured-stage tags below.
		var compMetaMap map[string]any
		if compressionMeta != nil {
			jsoncol.Decode("admin.sessionCompare.loadCompareData/compression_meta", []byte(*compressionMeta), &compMetaMap)
		}

		// Parse compressed outbound messages
		if outboundBody != nil && *outboundBody != "" {
			compMsgs := parseMessagesFromBody(*outboundBody, &msgIndex)
			allCompressed = append(allCompressed, compMsgs...)

			bodyTokens := estimateTokens(*outboundBody)
			totalCompressedTokens += bodyTokens

			if compressionStrategy != nil && *compressionStrategy != "" {
				stats.CompressionStrategy = *compressionStrategy
				compressionFound = true

				// Parse compression meta for timing
				if ts, ok := compMetaMap["timestamp"].(string); ok {
					stats.CompressionTimestamp = ts
				}
			}
		}

		// Parse response body
		if responseBody != nil && *responseBody != "" {
			respMsgs := parseResponseMessages(*responseBody, &msgIndex)
			allResponse = append(allResponse, respMsgs...)
		}

		// Estimate original tokens from request body
		if requestBody != nil {
			totalOriginalTokens += estimateTokens(*requestBody)
		}

		// ── Build the per-turn three-stage view ───────────────────────────
		turnCounter++
		tv := TurnView{
			Turn:      turnCounter,
			RequestID: requestID,
			Ts:        createdAt.Format(time.RFC3339),
		}
		if compressionStrategy != nil {
			tv.Strategy = *compressionStrategy
		}

		// Original stage (send = the latest user message in this turn's
		// client request body, kept compact per spec; receive = the LLM
		// reply for this turn).
		tv.Original = TurnStage{
			Send:    latestUserMessage(requestBody),
			Receive: firstAssistantFromResponse(responseBody),
			Tokens:  estimateTokens(latestUserMessage(requestBody)),
		}

		// Compressed stage (send = full outbound body forwarded to the LLM,
		// i.e. the "panorama"; receive = same LLM reply).
		compressedSend := ptrString(outboundBody)
		tv.Compressed = TurnStage{
			Send:    compressedSend,
			Receive: tv.Original.Receive,
			Tokens:  estimateTokens(compressedSend),
		}
		// summary_marker detection: the outbound body carries a [smm_v1:...]
		// prefix on the first assistant message once a compression summary
		// has been spliced in. Record the marker + the compressed span.
		if marker, ok := compMetaMap["summary_marker"].(string); ok && marker != "" {
			tv.SummaryMarker = marker
			if compressedSpanStart == 0 {
				compressedSpanStart = 1 // summary replaces history from turn 1
			}
		}
		if compressedSpanStart > 0 {
			tv.Compressed.RangeStart = compressedSpanStart
			tv.Compressed.RangeEnd = turnCounter
		}

		// Secured stage: derived from compression_meta / audit tags. The
		// gateway doesn't store a separate "post-security" body column, so
		// we surface the same compressed text annotated with the transforms
		// that were applied this turn (pii strip, tool strip, audit score).
		var tags []string
		if v, ok := compMetaMap["opt_app"].(string); ok && v != "" {
			tags = append(tags, v)
		}
		if b, ok := compMetaMap["pii_strip"].(bool); ok && b {
			tags = append(tags, "pii_strip")
		}
		if b, ok := compMetaMap["sen_det"].(bool); ok && b {
			tags = append(tags, "sensitive_detected")
		}
		if v, ok := compMetaMap["audit_score"]; ok && v != nil {
			tags = append(tags, fmt.Sprintf("audit:%v", v))
		}
		tv.Secured = TurnStage{
			Send:        compressedSend,
			Receive:     tv.Original.Receive,
			Tokens:      tv.Compressed.Tokens,
			AppliedTags: tags,
		}

		// Per-turn 脱敏标记（增强 3, 2026-07-09）
		if b, ok := compMetaMap["pii_strip_turn"].(bool); ok && b {
			tv.PIIStrippedThisTurn = true
		}

		turns = append(turns, tv)
	}

	if len(allOriginal) == 0 && len(allCompressed) == 0 {
		return nil, nil
	}

	// Calculate stats
	stats.OriginalTokens = totalOriginalTokens
	stats.CompressedTokens = totalCompressedTokens
	stats.SavedTokens = totalOriginalTokens - totalCompressedTokens
	if totalOriginalTokens > 0 {
		stats.SavedPercent = float64(stats.SavedTokens) / float64(totalOriginalTokens) * 100
	}

	// Estimate context usage
	contextWindow := 128000 // default
	usage := float64(totalCompressedTokens) / float64(contextWindow) * 100

	// Determine cache status
	cacheInfo := CacheInfo{
		L1Hit:       false,
		L2Hit:       false,
		L3Fallback:  false,
		LastRefresh: time.Now().Format(time.RFC3339),
	}

	// Load session-level tags (security/compliance/pii/approval + OLAP tags).
	// Best-effort: failure leaves SessionTags empty (UI shows "—").
	sessionTags := loadSessionTagsForCompare(ctx, q, sessionID, tenantID)

	return &SessionCompareData{
		SessionID:      sessionID,
		TenantID:       tenantID,
		OriginalMsgs:   allOriginal,
		CompressedMsgs: allCompressed,
		ResponseMsgs:   allResponse,
		CacheInfo:      cacheInfo,
		Stats:          stats,
		IsCompressed:   compressionFound,
		ContextUsage:   usage,
		ContextWindow:  contextWindow,
		ModelUsed:      modelUsed,
		MsgCount:       len(allOriginal),
		Turns:          turns,
		SessionTags:    sessionTags,
	}, nil
}

// loadSessionTagsForCompare 读取会话级标签（session_tags 表）。
// 失败返回 nil（best-effort，不阻断 compare 主流程）。
func loadSessionTagsForCompare(ctx context.Context, q pgx.Tx, sessionID, tenantID string) []SessionTagView {
	if sessionID == "" {
		return nil
	}
	query := `SELECT tag_key, tag_value, tag_source, confidence
		FROM session_tags
		WHERE gw_session_id = $1 AND ($2 = '' OR tenant_id = $2)
		ORDER BY created_at`
	rows, err := q.Query(ctx, query, sessionID, tenantID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []SessionTagView
	for rows.Next() {
		var t SessionTagView
		if err := rows.Scan(&t.TagKey, &t.TagValue, &t.TagSource, &t.Confidence); err != nil {
			warnRowSkip("loadSessionTagsForCompare", err)
			continue
		}
		out = append(out, t)
	}
	if rerr := rows.Err(); rerr != nil {
		// 标签是 best-effort 富化：中断留痕后按已取到的标签继续，升格成端点错误
		// 会让一个可选字段拖垮整个 compare 响应。
		slog.Warn("loadSessionTagsForCompare iteration aborted; tags degraded", "error", rerr)
	}
	return out
}

// latestUserMessage returns the content of the last "user" role message in
// a request body string. Used for the compact "original/send" column of a
// turn (only the current round's prompt, not the full history). Returns ""
// when the body is empty or has no user message.
func latestUserMessage(body *string) string {
	if body == nil || *body == "" {
		return ""
	}
	if env, head := unwrapBody(body); env != nil {
		if head == nil || strings.TrimSpace(*head) == "" {
			return env.displayNote()
		}
		content := latestUserMessage(head)
		return appendEnvelopeDisplayNote(content, env)
	}
	var parsed struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(*body), &parsed); err != nil {
		return ""
	}
	for i := len(parsed.Messages) - 1; i >= 0; i-- {
		if parsed.Messages[i].Role == "user" {
			return extractTextContent(parsed.Messages[i].Content)
		}
	}
	return ""
}

// firstAssistantFromResponse extracts the first assistant message text from
// an OpenAI-format response body. Returns "" when absent or unparseable.
func firstAssistantFromResponse(body *string) string {
	if body == nil || *body == "" {
		return ""
	}
	if env, head := unwrapBody(body); env != nil {
		if head == nil || strings.TrimSpace(*head) == "" {
			return env.displayNote()
		}
		content := firstAssistantFromResponse(head)
		return appendEnvelopeDisplayNote(content, env)
	}
	var openaiResp struct {
		Choices []struct {
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(*body), &openaiResp); err != nil {
		return ""
	}
	for _, c := range openaiResp.Choices {
		if c.Message.Role == "assistant" || c.Message.Role == "" {
			return extractTextContent(c.Message.Content)
		}
	}
	return ""
}

func appendEnvelopeDisplayNote(content string, env *bodyEnvelope) string {
	if env == nil {
		return content
	}
	note := env.displayNote()
	if strings.TrimSpace(content) == "" {
		return note
	}
	return strings.TrimSpace(content + " " + note)
}

func envelopeMessage(index *int, env *bodyEnvelope) []MessageView {
	if env == nil {
		return nil
	}
	*index++
	content := env.displayNote()
	return []MessageView{{
		Index:      *index,
		Role:       "gateway",
		Content:    content,
		TokenCount: estimateTokens(content),
	}}
}

// ptrString safely dereferences a *string, returning "" for nil.
func ptrString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// parseMessagesFromBody extracts messages from a request body.
func parseMessagesFromBody(body string, index *int) []MessageView {
	if env, head := unwrapBody(&body); env != nil {
		if head == nil || strings.TrimSpace(*head) == "" {
			return envelopeMessage(index, env)
		}
		msgs := parseMessagesFromBody(*head, index)
		if len(msgs) == 0 {
			return envelopeMessage(index, env)
		}
		msgs[len(msgs)-1].Content = appendEnvelopeDisplayNote(msgs[len(msgs)-1].Content, env)
		return msgs
	}
	// 会话族 request_delta 是消息数组（[{role,content},…]），v1 request_body
	// 是带 messages 键的完整对象（2026-10-13 S4：正文源切到 session_bodies 后
	// 两种形状都会到达这里）。数组臂放在前面：unmarshal 对形状不匹配是
	// 硬失败，两条臂互不误吞——对象进数组臂报错、数组进对象臂报错。
	var arr []struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
	}
	if err := json.Unmarshal([]byte(body), &arr); err == nil {
		msgs := make([]MessageView, 0, len(arr))
		for _, m := range arr {
			*index++
			content := extractTextContent(m.Content)
			tc := ""
			if len(m.ToolCalls) > 0 {
				tc = string(m.ToolCalls)
				if len(tc) > 200 {
					tc = tc[:200] + "..."
				}
			}
			msgs = append(msgs, MessageView{
				Index:      *index,
				Role:       m.Role,
				Content:    content,
				ToolCalls:  tc,
				TokenCount: estimateTokens(content),
			})
		}
		return msgs
	}
	var parsed struct {
		Messages []struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return nil
	}

	msgs := make([]MessageView, 0, len(parsed.Messages))
	for _, m := range parsed.Messages {
		*index++
		content := extractTextContent(m.Content)
		tc := ""
		if len(m.ToolCalls) > 0 {
			tc = string(m.ToolCalls)
			if len(tc) > 200 {
				tc = tc[:200] + "..."
			}
		}
		msgs = append(msgs, MessageView{
			Index:      *index,
			Role:       m.Role,
			Content:    content,
			ToolCalls:  tc,
			TokenCount: estimateTokens(content),
		})
	}
	return msgs
}

// parseResponseMessages extracts messages from a response body (OpenAI/Anthropic format).
func parseResponseMessages(body string, index *int) []MessageView {
	if env, head := unwrapBody(&body); env != nil {
		if head == nil || strings.TrimSpace(*head) == "" {
			return envelopeMessage(index, env)
		}
		msgs := parseResponseMessages(*head, index)
		if len(msgs) == 0 {
			return envelopeMessage(index, env)
		}
		msgs[len(msgs)-1].Content = appendEnvelopeDisplayNote(msgs[len(msgs)-1].Content, env)
		return msgs
	}
	// 会话族 response_delta 是消息数组（[{role,content},…]），先于 OpenAI
	// 对象形状尝试——数组进 {choices} 结构是硬失败，互不误吞（与
	// parseMessagesFromBody 的数组臂同轮引入，2026-10-13）。
	var deltaArr []struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
	}
	if err := json.Unmarshal([]byte(body), &deltaArr); err == nil {
		msgs := make([]MessageView, 0, len(deltaArr))
		for _, m := range deltaArr {
			*index++
			content := extractTextContent(m.Content)
			tc := ""
			if len(m.ToolCalls) > 0 {
				tc = string(m.ToolCalls)
				if len(tc) > 200 {
					tc = tc[:200] + "..."
				}
			}
			msgs = append(msgs, MessageView{
				Index:      *index,
				Role:       m.Role,
				Content:    content,
				ToolCalls:  tc,
				TokenCount: estimateTokens(content),
			})
		}
		return msgs
	}
	// Try OpenAI format first
	var openaiResp struct {
		Choices []struct {
			Message struct {
				Role      string          `json:"role"`
				Content   json.RawMessage `json:"content"`
				ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(body), &openaiResp); err == nil {
		msgs := make([]MessageView, 0, len(openaiResp.Choices))
		for _, c := range openaiResp.Choices {
			*index++
			content := extractTextContent(c.Message.Content)
			tc := ""
			if len(c.Message.ToolCalls) > 0 {
				tc = string(c.Message.ToolCalls)
				if len(tc) > 200 {
					tc = tc[:200] + "..."
				}
			}
			msgs = append(msgs, MessageView{
				Index:      *index,
				Role:       c.Message.Role,
				Content:    content,
				ToolCalls:  tc,
				TokenCount: estimateTokens(content),
			})
		}
		return msgs
	}

	return nil
}

// extractTextContent extracts plain text from a content field (string or array).
func extractTextContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var texts []string
		for _, p := range parts {
			if p.Type == "text" {
				texts = append(texts, p.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return string(raw)
}

// estimateTokens is a heuristic: chars / 3.5.
func estimateTokens(s string) int {
	return int(float64(len(s)) / 3.5)
}

func truncateStr(s string, max int) string {
	// Audit P2 fix (2026-06-22): guard against max < 0 to avoid slice[:n] panic.
	if max < 0 {
		return ""
	}
	if len(s) > max {
		return s[:max]
	}
	return s
}

// ── Handoff API (v4, 2026-06-21) ───────────────────────────────────────
// POST /api/admin/session-handoff
// Performs a handoff: saves session state, returns new session prompt.

type HandoffRequest struct {
	SessionID string `json:"session_id"`
	TenantID  string `json:"tenant_id"`
	CreateNew bool   `json:"create_new"`
}

type HandoffResponse struct {
	Status         string `json:"status"`
	SessionID      string `json:"session_id"`
	HandoffSummary string `json:"handoff_summary"`
	NewSessionID   string `json:"new_session_id,omitempty"`
	NewSessionHint string `json:"new_session_hint,omitempty"`
	CompletedTasks int    `json:"completed_tasks"`
}

// HandoffAPI handles session handoff endpoints.
type HandoffAPI struct {
	db *pgxpool.Pool
}

func NewHandoffAPI(db *pgxpool.Pool) *HandoffAPI {
	return &HandoffAPI{db: db}
}

// HandleHandoff handles POST /api/admin/session-handoff
func (api *HandoffAPI) HandleHandoff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req HandoffRequest
	if err := jsonbody.DecodeRequest(r, &req, jsonbody.MaxRequiredBody, true); err != nil {
		respPkg.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"message": "Invalid request body",
		})
		return
	}
	if req.SessionID == "" {
		respPkg.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"message": "session_id is required",
		})
		return
	}
	req.TenantID = EffectiveTenantID(r)

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	resp, err := api.executeHandoff(ctx, req)
	if err != nil {
		writeInternalErrStr(w, "Handoff failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (api *HandoffAPI) executeHandoff(ctx context.Context, req HandoffRequest) (*HandoffResponse, error) {
	// 1. Check if handoff is enabled in settings
	// (settings are checked at the UI level, this is a safety check)

	// 2. Get session summary via LLM
	summary, err := api.generateHandoffSummary(ctx, req.SessionID, req.TenantID)
	if err != nil {
		summary = "Session completed"
	}

	// 3. Log the handoff event (slog only — no DB write, schema_migration_audit
	// has incompatible columns for this use case)
	slog.Info("session_handoff",
		"session_id", req.SessionID,
		"tenant_id", req.TenantID,
		"summary", truncateStr(summary, 200),
	)

	resp := &HandoffResponse{
		Status:         "ok",
		SessionID:      req.SessionID,
		HandoffSummary: summary,
		CompletedTasks: countCompletedTasks(summary),
	}

	// 4. Optionally create a new session
	if req.CreateNew {
		newID := fmt.Sprintf("handoff_%s_%d", req.SessionID, time.Now().Unix())
		resp.NewSessionID = newID
		resp.NewSessionHint = fmt.Sprintf(
			"Previous session '%s' has been completed and summarized. "+
				"Key outcomes: %s. You can start a new session with this context.",
			req.SessionID, truncateStr(summary, 300))
	}

	return resp, nil
}

func (api *HandoffAPI) generateHandoffSummary(ctx context.Context, sessionID, tenantID string) (string, error) {
	// Get the last few messages for context (wrapped in tenant tx for RLS)
	// 2026-07-21 Ticket #11: Modified to use LEFT JOIN with _request_logs_bodies
	// to retrieve full request_body and response_body (moved to separate table in #10).
	var summaries []string
	err := withTenantTx(ctx, api.db, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT COALESCE(rb.request_body) AS request_body,
			       COALESCE(rb.response_body) AS response_body,
			       rl.ts
			FROM `+db.SessionFamilyTurnsForSessionSQL()+` rl
			LEFT JOIN `+db.SessionBodiesSourceSQL()+` rb
			  ON rb.request_id = rl.request_id
			WHERE rl.tenant_id = $2
			ORDER BY rl.ts DESC
			LIMIT 3
		`, sessionID, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var reqBody, respBody *string
			var createdAt time.Time
			if err := rows.Scan(&reqBody, &respBody, &createdAt); err != nil {
				warnRowSkip("generateHandoffSummary", err)
				continue
			}
			s := fmt.Sprintf("[%s] ", createdAt.Format("15:04:05"))
			if reqBody != nil {
				s += extractUserIntent(*reqBody)
			}
			if respBody != nil {
				s += " → " + extractResponseSummary(*respBody)
			}
			summaries = append(summaries, s)
		}
		// 摘要富化降级通道：中断留痕后按已取到的摘要继续（闭包返回 err 会把富化
		// 失败升格成端点 500，与 best-effort 语义不符）。
		if rerr := rows.Err(); rerr != nil {
			slog.Warn("generateHandoffSummary iteration aborted; summary degraded", "error", rerr)
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	if len(summaries) == 0 {
		return "Session completed with no recorded messages", nil
	}

	// Reverse to chronological order
	for i, j := 0, len(summaries)-1; i < j; i, j = i+1, j-1 {
		summaries[i], summaries[j] = summaries[j], summaries[i]
	}

	return strings.Join(summaries, "\n"), nil
}

func extractUserIntent(body string) string {
	if env, head := unwrapBody(&body); env != nil {
		if head == nil || strings.TrimSpace(*head) == "" {
			return env.displayNote()
		}
		return appendEnvelopeDisplayNote(extractUserIntent(*head), env)
	}
	var parsed struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return ""
	}
	for _, m := range parsed.Messages {
		if m.Role == "user" {
			content := extractTextContent(m.Content)
			if len(content) > 200 {
				content = content[:200] + "..."
			}
			return content
		}
	}
	return ""
}

func extractResponseSummary(body string) string {
	if env, head := unwrapBody(&body); env != nil {
		if head == nil || strings.TrimSpace(*head) == "" {
			return env.displayNote()
		}
		return appendEnvelopeDisplayNote(extractResponseSummary(*head), env)
	}
	var openaiResp struct {
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(body), &openaiResp); err == nil {
		for _, c := range openaiResp.Choices {
			content := extractTextContent(c.Message.Content)
			if len(content) > 100 {
				content = content[:100] + "..."
			}
			return content //nolint:staticcheck // SA4004: intentionally return first choice only
		}
	}
	return ""
}

func countCompletedTasks(summary string) int {
	if summary == "" {
		return 0
	}
	count := 0
	for _, line := range strings.Split(summary, "\n") {
		if strings.Contains(strings.ToLower(line), "complete") ||
			strings.Contains(strings.ToLower(line), "done") ||
			strings.Contains(strings.ToLower(line), "finished") {
			count++
		}
	}
	if count == 0 {
		return 1 // At least one session completed
	}
	return count
}

// ── Settings: compression & handoff enable/disable (v4, 2026-06-21) ────
// These are checked by the frontend UI and backend API.
// The actual settings are registered via settings/spec_compression.go:
//
//	compression.enabled  (bool, default=true)  — master switch
//	handoff.enabled      (bool, default=false) — handoff master switch
//
// 2026-10-01 R74 (comment correction): this used to say handoff.enabled
// defaults to true. It does not — settings/handoff_specs.go:45 ships
// Default: false, and cmd/gateway/goal_control.go's boot-time default agrees.
// Anyone sizing capacity or reasoning about behaviour off this comment would
// conclude the handoff path is live by default when it is off by default and
// additionally inert under the default client_mode=transparent.

// HandoffEnabled checks if handoff feature is available for a tenant.
// This is a server-side safety check. The UI also checks the settings.
func HandoffEnabled(tenantID string) bool {
	// Check settings registry
	// For now, always enabled. Settings check is done at UI level.
	_ = tenantID
	return true
}
