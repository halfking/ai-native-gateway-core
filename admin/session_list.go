// Deprecated（R73 审计 E-7 登记的清理候选，暂不删除）：
// v1 SessionListAPI（NewSessionListAPI）全仓已无生产构造点，路由由
// NewSessionListV2API 接管（cmd/gateway/main.go）。删除前跑全量 build+test 确认；
// 同族多轨现状见轮文档 D17 节。
//
// ★ 2026-12-04 订正本注释原先的两处错误陈述（逐符号 grep -w 核实）：
//
//	① 原文写「文件保留仅为测试 fixture（loadSessions/loadSessionDetail 仍被
//	   *_test 引用）」——**不成立**。这两个方法各只被同文件的死链调用
//	   （loadSessions ← HandleList:107；loadSessionDetail ← HandleDetail:347），
//	   **零 *_test 引用**。（仓内其他 loadSessions 命中是 cmd/sessionmeta-bench
//	   与 domains/analysis 的同名不同函数，非本符号。）
//	② 原文写「唯一调用方是本包测试」——**不成立**，本族零调用方（生产与测试皆无）。
//
//	真正有 *_test 引用的是 buildSessionListCountSQL / buildSessionListRowsSQL，
//	且仅在 admin/session_list_native_source_integration_test.go——该文件带
//	//go:build integration，常规 go test 不编译；它守的是已死的 v1 loadSessions
//	读源迁移（15,088 → 13,660 会话），应随本族一并处置。
//
// ★ **本文件删不掉的真实原因**（原注释未提）：parseIntParam（:284）是**活**函数，
//
//	被 admin/credential_monitor_heatmap.go:181、admin/credential_routing_log.go:132,139,155
//	生产调用。删除本族前须先把它迁出（admin/helpers.go 已有 formatDuration
//	迁入的先例，见 admin/session_approval.go:393 注释）。
package admin

import (
	"context"
	"fmt"
	"github.com/kaixuan/llm-gateway-go/db"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/internal/observability"
)

// ── Session List & Summary API (v4, 2026-06-21) ───────────────────────
// GET /api/admin/sessions?tenant_id=default&page=1&size=20&q=&status=
// Returns aggregated sessions from _request_logs grouped by gw_session_id.

type SessionSummary struct {
	SessionID string `json:"session_id"`
	// IDKind 显式标注本条摘要对应的身份契约类别（与 contract_freeze §1 五类 ID 互不重叠）。
	// V1 (sessions_list) 主键为 gw_session_id；V2 端点改用 session_id。
	IDKind       string `json:"id_kind"`
	PrimaryKey   string `json:"primary_key"`
	TenantID     string `json:"tenant_id"`
	MsgCount     int    `json:"msg_count"`
	RequestCount int    `json:"request_count"`
	TokenTotal   int    `json:"token_total"`
	ModelUsed    string `json:"model_used"`

	TimeStart string `json:"time_start"`
	TimeEnd   string `json:"time_end"`
	Duration  string `json:"duration"`

	IsCompressed        bool   `json:"is_compressed"`
	CompressionStrategy string `json:"compression_strategy,omitempty"`

	FirstUserMsg string  `json:"first_user_msg,omitempty"`
	LastResponse string  `json:"last_response,omitempty"`
	ErrorCount   int     `json:"error_count"`
	SuccessRate  float64 `json:"success_rate"`
}

type SessionListResponse struct {
	Sessions []SessionSummary `json:"sessions"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	Size     int              `json:"size"`
	Pages    int              `json:"pages"`
}

// SessionListAPI handles session list endpoints.
//
// R69 清理候选标注（勿新增消费方）：本类型全家族（HandleList/HandleDetail/
// loadSessions/loadSessionDetail）在生产零构造点——★ 2026-12-04 订正：原文写
// 「唯一调用方是本包测试」，实测**零调用方**（生产与测试皆无，见文件头订正说明）；
// 生产路由 /api/admin/sessions 与 /api/admin/sessions/ 子树走的是
// Handler.handleListSessions / handleSessionSubrouter（session_state_handlers.go），
// V2 形态见 session_list_v2.go。删除性重构单独立项，动手前先迁移
// parseIntParam（credential_monitor_heatmap.go 等仍在用的共享活函数）。
type SessionListAPI struct {
	db *pgxpool.Pool
}

// Deprecated: 生产零构造点（R69 核验），★ 2026-12-04 订正：原文写「仅测试可达」，
// 实测**连测试调用方都没有**（全仓零调用点）；新代码用 session_list_v2.go
// 的 SessionListV2API 或 Handler.handleListSessions。
func NewSessionListAPI(db *pgxpool.Pool) *SessionListAPI {
	return &SessionListAPI{db: db}
}

// HandleList handles GET /api/admin/sessions
func (api *SessionListAPI) HandleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tenantID := EffectiveTenantID(r)
	page := parseIntParam(r.URL.Query().Get("page"), 1)
	size := parseIntParam(r.URL.Query().Get("size"), 20)
	searchQ := r.URL.Query().Get("q")
	status := r.URL.Query().Get("status")
	hours := parseIntParam(r.URL.Query().Get("hours"), 72)

	if size < 1 || size > 100 {
		size = 20
	}
	if page < 1 {
		page = 1
	}
	if hours < 1 || hours > 8760 {
		hours = 72
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var resp *SessionListResponse
	err := withTenantTx(ctx, api.db, tenantID, func(tx pgx.Tx) error {
		var txErr error
		resp, txErr = api.loadSessions(ctx, tx, tenantID, page, size, searchQ, status, hours)
		return txErr
	})
	if err != nil {
		// Subtask 4（§6）：存储不可达是依赖降级，不是 500。响应体不再回显
		// err.Error()——连接错误串里带主机名/端口/DSN 片段。
		if IsStorageUnavailable(err) {
			WriteStorageDegraded(w, observability.StorageComponentList, err)
			return
		}
		// 十六轮审计 E6b：去回显后错误一度既不给客户端也不进日志
		// （本文件原本无任何日志调用）——排障时 500 无迹可查。
		slog.Error("session_list: load sessions failed",
			"tenant_id", tenantID, "page", page, "size", size, "error", err)
		respPkg.WriteJSON(w, http.StatusInternalServerError, map[string]any{
			"status":  "error",
			"message": "Failed to load sessions",
		})
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// buildSessionListCountSQL / buildSessionListRowsSQL 抽成具名 builder，
// 这样真库门能跑**生产同一条 SQL**（不重抄一遍），静态门也能钉住读源。
// 两者的读源、租户谓词、时间窗必须完全一致 —— 计数与列表行一旦口径分叉，
// 分页会出现「总数与末页对不上」这种只在生产暴露的错。
func buildSessionListCountSQL(tenantID, searchQ string, hours int) (string, []interface{}) {
	q := `
		SELECT COUNT(DISTINCT rl.gw_session_id)
		FROM ` + db.SessionFamilyTurnsSourceSQL() + ` rl
		WHERE rl.gw_session_id IS NOT NULL
		  AND rl.gw_session_id != ''
		  AND rl.tenant_id = $1
		  AND rl.ts >= NOW() - make_interval(hours => $2::int)
	`
	args := []interface{}{tenantID, hours}
	if searchQ != "" {
		q += ` AND rl.gw_session_id ILIKE '%' || $3 || '%'`
		args = append(args, searchQ)
	}
	return q, args
}

func buildSessionListRowsSQL(tenantID, searchQ string, hours int) (string, []interface{}) {
	q := `
		SELECT
			rl.gw_session_id,
			COUNT(*) as request_count,
			COUNT(*) FILTER (WHERE rl.request_status = 'failure') as error_count,
			COUNT(*) FILTER (WHERE rl.compression_strategy IS NOT NULL AND rl.compression_strategy != '') > 0 as is_compressed,
			MIN(rl.ts) as time_start,
			MAX(rl.ts) as time_end,
			MIN(rl.client_model) as model_used
		FROM ` + db.SessionFamilyTurnsSourceSQL() + ` rl
		WHERE rl.gw_session_id IS NOT NULL
		  AND rl.gw_session_id != ''
		  AND rl.tenant_id = $1
		  AND rl.ts >= NOW() - make_interval(hours => $2::int)
	`
	args := []interface{}{tenantID, hours}
	if searchQ != "" {
		q += ` AND rl.gw_session_id ILIKE '%' || $3 || '%'`
		args = append(args, searchQ)
	}
	q += ` GROUP BY rl.gw_session_id ORDER BY MAX(rl.ts) DESC`
	return q, args
}

func (api *SessionListAPI) loadSessions(
	ctx context.Context, q pgx.Tx, tenantID string,
	page, size int, searchQ, status string, hours int,
) (*SessionListResponse, error) {
	offset := (page - 1) * size

	// 会话存储解耦 v3 审计（2026-10-01，§8.2 拍板）：读源从
	// request_logs_with_current_month 迁到 session 族原生源。
	//
	// 旧记录写的是「迁过去会让 request_count/error_count/is_compressed
	// 变小 2.5%」。真库重测（default 租户 / 近 3 天）结论相反：
	//
	//	会话数            15,088 → 13,660   （−1,428 / −9.46%）
	//	request_count 合计 15,710 → 14,156
	//	只在 v1 出现的会话      1,428      真业务轮次 0
	//	只在原生源出现的会话        0
	//
	// 消失的 1,428 条**全部**是 internal_loopback(1,354) / non_terminal(73)
	// —— 网关自己生成的标题/摘要 LLM 调用与 in_progress 占位，本来就不该
	// 出现在用户可见的会话列表里。保留下来的 13,659 条逐项核对：
	// request_count 仅 6 条不同（合计 +35 轮 = 0.07%）、error_count 逐会话
	// 全等（9,323 = 9,323）、is_compressed 两边同为 1,418 行。
	//
	// error_count 的口径等价性是本轮特意验的：v1 写 `request_status =
	// 'failure'`，原生源该列是由 success/status_code 派生的
	// （CASE WHEN success THEN 'success' WHEN status_code = 429 THEN
	// 'rate_limited' ELSE 'failure' END），两者在共有会话上完全相等。
	//
	// 用 SessionFamilyTurnsSourceSQL（无 session 谓词下推的那一支）：列表是
	// 「按租户 + 时间窗列全部会话」，不是按 session_id 查单会话。
	countQuery, argsCount := buildSessionListCountSQL(tenantID, searchQ, hours)

	var total int
	if err := q.QueryRow(ctx, countQuery, argsCount...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count sessions: %w", err)
	}

	// Query session summaries using aggregation
	query, args := buildSessionListRowsSQL(tenantID, searchQ, hours)

	// Get total before pagination
	query += fmt.Sprintf(" LIMIT %d OFFSET %d", size, offset)

	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query sessions: %w", err)
	}
	defer rows.Close()

	sessions := make([]SessionSummary, 0, size)
	for rows.Next() {
		var (
			sessionID          string
			reqCount, errCount int
			compressed         bool
			startTime, endTime time.Time
			model              *string
		)
		if err := rows.Scan(&sessionID, &reqCount, &errCount, &compressed, &startTime, &endTime, &model); err != nil {
			warnRowSkip("session list", err)
			continue
		}

		modelUsed := ""
		if model != nil {
			modelUsed = *model
		}

		successCount := reqCount - errCount
		successRate := 0.0
		if reqCount > 0 {
			successRate = float64(successCount) / float64(reqCount) * 100
		}

		duration := endTime.Sub(startTime)
		durStr := formatDuration(duration)

		sessions = append(sessions, SessionSummary{
			SessionID:    sessionID,
			IDKind:       "gw_session_id",
			PrimaryKey:   sessionID,
			TenantID:     tenantID,
			RequestCount: reqCount,
			ErrorCount:   errCount,
			SuccessRate:  successRate,
			IsCompressed: compressed,
			ModelUsed:    modelUsed,
			TimeStart:    startTime.Format("2006-01-02 15:04:05"),
			TimeEnd:      endTime.Format("2006-01-02 15:04:05"),
			Duration:     durStr,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sessions: %w", err)
	}

	pages := (total + size - 1) / size

	return &SessionListResponse{
		Sessions: sessions,
		Total:    total,
		Page:     page,
		Size:     size,
		Pages:    pages,
	}, nil
}

func parseIntParam(s string, def int) int {
	if s == "" {
		return def
	}
	var v int
	if _, err := fmt.Sscanf(s, "%d", &v); err != nil {
		return def
	}
	return v
}

// formatDuration 已被提取到 admin/helpers.go，避免与 session_approval.go
// 的同名定义冲突（2026-06-27 audit fix）。

// ── Session Detail API (v4, 2026-06-21) ────────────────────────────────
// GET /api/admin/sessions/:id/detail?tenant_id=default
// Returns detailed session info with request logs.

type SessionDetail struct {
	SessionSummary
	// ★ 2026-10-24：键名从 "_request_logs" 改成 "request_logs" —— 这里的行
	//   全部来自**会话族**（session_turns 轮次），v1 族早已退役 ⇒ 旧键名
	//   指向一个不存在的表。前端未消费该字段 ⇒ 改名无破坏面。
	RequestLogs []RequestLogBrief `json:"request_logs"`
}

type RequestLogBrief struct {
	RequestID           string `json:"request_id"`
	Time                string `json:"time"`
	ClientModel         string `json:"client_model"`
	OutboundModel       string `json:"outbound_model"`
	Success             bool   `json:"success"`
	PromptTokens        int    `json:"prompt_tokens"`
	CompletionTokens    int    `json:"completion_tokens"`
	TotalTokens         int    `json:"total_tokens"`
	LatencyMs           int    `json:"latency_ms"`
	CompressionStrategy string `json:"compression_strategy,omitempty"`
}

// HandleDetail handles GET /api/admin/sessions/:id/detail
func (api *SessionListAPI) HandleDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	sessionID := r.PathValue("id")
	tenantID := EffectiveTenantID(r)

	if sessionID == "" {
		respPkg.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"message": "session_id is required",
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var detail *SessionDetail
	err := withTenantTx(ctx, api.db, tenantID, func(tx pgx.Tx) error {
		var txErr error
		detail, txErr = api.loadSessionDetail(ctx, tx, sessionID, tenantID)
		return txErr
	})
	if err != nil {
		// Subtask 4（§6）：同 HandleList，存储不可达走 503 降级路径。
		if IsStorageUnavailable(err) {
			WriteStorageDegraded(w, observability.StorageComponentDetail, err)
			return
		}
		slog.Error("session_list: load session detail failed",
			"tenant_id", tenantID, "session_id", sessionID, "error", err)
		respPkg.WriteJSON(w, http.StatusInternalServerError, map[string]any{
			"status":  "error",
			"message": "Failed to load session detail",
		})
		return
	}
	if detail == nil {
		respPkg.WriteJSON(w, http.StatusNotFound, map[string]any{
			"status":     "error",
			"message":    "Session not found",
			"session_id": sessionID,
		})
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, detail)
}

func (api *SessionListAPI) loadSessionDetail(ctx context.Context, q pgx.Tx, sessionID, tenantID string) (*SessionDetail, error) {
	// Get session summary
	query := `
		SELECT
			COUNT(*) as request_count,
			COUNT(*) FILTER (WHERE rl.request_status = 'failure') as error_count,
			COUNT(*) FILTER (WHERE rl.compression_strategy IS NOT NULL AND rl.compression_strategy != '') > 0 as is_compressed,
			MAX(rl.compression_strategy) as compression_strategy,
			MIN(rl.ts) as time_start,
			MAX(rl.ts) as time_end,
			MIN(rl.client_model) as model_used
		FROM ` + db.SessionFamilyTurnsForSessionSQL() + ` rl
		WHERE 1 = 1 AND rl.tenant_id = $2
	`

	var (
		reqCount, errCount int
		compressed         bool
		compressionStr     *string
		startTime, endTime time.Time
		model              *string
	)

	err := q.QueryRow(ctx, query, sessionID, tenantID).Scan(
		&reqCount, &errCount, &compressed,
		&compressionStr, &startTime, &endTime, &model,
	)
	if err != nil {
		return nil, fmt.Errorf("query session: %w", err)
	}
	if reqCount == 0 {
		return nil, nil
	}

	modelUsed := ""
	if model != nil {
		modelUsed = *model
	}
	cs := ""
	if compressionStr != nil {
		cs = *compressionStr
	}

	successCount := reqCount - errCount
	successRate := 0.0
	if reqCount > 0 {
		successRate = float64(successCount) / float64(reqCount) * 100
	}

	summary := SessionSummary{
		SessionID:           sessionID,
		IDKind:              "gw_session_id",
		PrimaryKey:          sessionID,
		TenantID:            tenantID,
		RequestCount:        reqCount,
		ErrorCount:          errCount,
		SuccessRate:         successRate,
		IsCompressed:        compressed,
		CompressionStrategy: cs,
		ModelUsed:           modelUsed,
		TimeStart:           startTime.Format("2006-01-02 15:04:05"),
		TimeEnd:             endTime.Format("2006-01-02 15:04:05"),
		Duration:            formatDuration(endTime.Sub(startTime)),
	}

	// Get request logs
	logQuery := `
		SELECT rl.request_id, rl.ts, rl.client_model, rl.outbound_model, rl.success,
		       rl.prompt_tokens, rl.completion_tokens, rl.total_tokens, rl.latency_ms,
		       rl.compression_strategy
		FROM ` + db.SessionFamilyTurnsForSessionSQL() + ` rl
		WHERE 1 = 1 AND rl.tenant_id = $2
		ORDER BY rl.ts ASC
		LIMIT 500
	`

	rows, err := q.Query(ctx, logQuery, sessionID, tenantID)
	if err != nil {
		return nil, fmt.Errorf("query request logs: %w", err)
	}
	defer rows.Close()

	logs := make([]RequestLogBrief, 0)
	for rows.Next() {
		var (
			rid, cModel, oModel                string
			ts                                 time.Time
			ok                                 bool
			pTokens, cTokens, totalTokens, lat int
			cs                                 *string
		)
		if err := rows.Scan(&rid, &ts, &cModel, &oModel, &ok,
			&pTokens, &cTokens, &totalTokens, &lat, &cs); err != nil {
			warnRowSkip("session detail turns", err)
			continue
		}
		csStr := ""
		if cs != nil {
			csStr = *cs
		}
		logs = append(logs, RequestLogBrief{
			RequestID:           rid,
			Time:                ts.Format("2006-01-02 15:04:05"),
			ClientModel:         cModel,
			OutboundModel:       oModel,
			Success:             ok,
			PromptTokens:        pTokens,
			CompletionTokens:    cTokens,
			TotalTokens:         totalTokens,
			LatencyMs:           lat,
			CompressionStrategy: csStr,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate session turns: %w", err)
	}

	return &SessionDetail{
		SessionSummary: summary,
		RequestLogs:    logs,
	}, nil
}
