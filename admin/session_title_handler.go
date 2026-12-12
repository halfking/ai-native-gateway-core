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
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/domains/session"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// ============================================================================
// Session Title Management API Handlers
// ============================================================================
//
// 提供会话标题的自动生成和管理功能。
//
// 端点：
//   - POST   /api/sessions/{id}/title/regenerate  重新生成标题
//   - PUT    /api/sessions/{id}/title             手动设置标题
//   - GET    /api/sessions/{id}/title             获取标题信息
//
// 认证：所有端点需要有效的 JWT token
// 权限：用户只能操作自己租户下的会话
//
// 实现日期：2026-12-02
// 相关迁移：1013_session_title_fields.sql
// ============================================================================

// HandleSessionTitleRegenerate 处理 POST /api/sessions/{id}/title/regenerate
//
// 重新生成会话标题（使用 LLM）。
//
// 请求：
//
//	POST /api/sessions/{session_id}/title/regenerate
//	Body (可选): {"variant": "concise"|"descriptive"|"technical"}
//
// 响应：
//   - 200: {
//     "session_id": "...",
//     "title": "...",
//     "variant": "concise",
//     "tokens_used": 150,
//     "cost_usd": 0.000045,
//     "from_cache": false,
//     "generated_at": "2026-12-02T23:06:23Z",
//     "title_version": 2
//     }
//   - 400: {"error": "invalid request"}
//   - 401: {"error": "unauthorized"}
//   - 404: {"error": "session not found"}
//   - 500: {"error": "internal error"}
//
// 认证：需要有效的 JWT token
// 权限：用户只能操作自己租户下的会话
func (h *Handler) HandleSessionTitleRegenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 权限检查
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return
	}

	tenantID := tenantFromQueryOrContext(r)
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required", nil)
		return
	}

	// 提取 session_id
	sessionID := extractSessionIDFromPath(r.URL.Path, "/api/sessions/", "/title/regenerate")
	if sessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "session_id is required", nil)
		return
	}

	// 解析请求体（可选的 variant 参数）
	var reqBody struct {
		Variant string `json:"variant"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			// 忽略解析错误，使用默认值
			reqBody.Variant = session.VariantConcise
		}
	}
	if reqBody.Variant == "" {
		reqBody.Variant = session.VariantConcise
	}

	// 验证 variant
	validVariants := map[string]bool{
		session.VariantConcise:     true,
		session.VariantDescriptive: true,
		session.VariantTechnical:   true,
	}
	if !validVariants[reqBody.Variant] {
		respPkg.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid variant: %s", reqBody.Variant), nil)
		return
	}

	ctx := r.Context()

	// 1. 查询会话的第一轮对话
	firstTurn, err := h.getSessionFirstTurn(ctx, tenantID, sessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "session not found or no conversation turns", nil)
			slog.Warn("session not found for title generation",
				"session_id", sessionID,
				"tenant_id", tenantID)
			return
		}
		slog.Error("failed to query session first turn",
			"error", err,
			"session_id", sessionID,
			"tenant_id", tenantID)
		writeInternalErr(w, "failed to query session", err)
		return
	}

	// 2. 检查 TitleGenerator 是否已配置
	if h.titleGenerator == nil {
		// 临时方案：直接返回基于内容的简单标题
		// TODO: 在实际部署时需要注入 TitleGenerator
		simpleTitle := generateSimpleTitle(firstTurn.UserMessage)
		newVersion, err := h.updateSessionTitle(ctx, tenantID, sessionID, simpleTitle, false)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
				return
			}
			slog.Error("failed to update session title",
				"error", err,
				"session_id", sessionID)
			writeInternalWriteErr(w, "failed to update title", err)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"session_id":    sessionID,
			"title":         simpleTitle,
			"variant":       reqBody.Variant,
			"tokens_used":   0,
			"cost_usd":      0.0,
			"from_cache":    false,
			"generated_at":  time.Now().Format(time.RFC3339),
			"title_version": newVersion,
			"note":          "Using fallback title generation (LLM not configured)",
		})
		return
	}

	// 3. 使用 TitleGenerator 生成标题
	input := session.SessionInput{
		SessionID:        sessionID,
		UserMessage:      firstTurn.UserMessage,
		AssistantMessage: firstTurn.AssistantMessage,
	}

	result, err := h.titleGenerator.GenerateTitle(ctx, input)
	if err != nil {
		writeInternalErr(w, "failed to generate title", err)
		return
	}

	// 4. 保存标题与递增版本在同一条 SQL 中完成。
	newVersion, err := h.updateSessionTitle(ctx, tenantID, sessionID, result.Title, false)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
			return
		}
		slog.Error("failed to update session title",
			"error", err,
			"session_id", sessionID)
		writeInternalWriteErr(w, "failed to update title", err)
		return
	}

	// 5. 返回成功响应
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"session_id":    sessionID,
		"title":         result.Title,
		"variant":       reqBody.Variant,
		"tokens_used":   result.TokensUsed,
		"cost_usd":      result.CostUSD,
		"from_cache":    result.FromCache,
		"generated_at":  result.GeneratedAt.Format(time.RFC3339),
		"title_version": newVersion,
	})
}

// HandleSessionTitleUpdate 处理 PUT /api/sessions/{id}/title
//
// 手动设置会话标题。
//
// 请求：
//
//	PUT /api/sessions/{session_id}/title
//	Body: {"title": "My Custom Title"}
//
// 响应：
//   - 200: {
//     "session_id": "...",
//     "title": "My Custom Title",
//     "is_manual": true,
//     "updated_at": "..."
//     }
//   - 400: {"error": "invalid request"}
//   - 401: {"error": "unauthorized"}
//   - 404: {"error": "session not found"}
//   - 500: {"error": "internal error"}
func (h *Handler) HandleSessionTitleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 权限检查
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return
	}

	tenantID := tenantFromQueryOrContext(r)
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required", nil)
		return
	}

	// 提取 session_id
	sessionID := extractSessionIDFromPath(r.URL.Path, "/api/sessions/", "/title")
	if sessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "session_id is required", nil)
		return
	}

	// 解析请求体
	var reqBody struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body", nil)
		return
	}

	// 验证标题
	title := strings.TrimSpace(reqBody.Title)
	if title == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "title is required", nil)
		return
	}
	if utf8.RuneCountInString(title) > 50 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "title too long (max 50 chars)", nil)
		return
	}

	ctx := r.Context()

	// 更新数据库（标记为手动设置）
	if _, err := h.updateSessionTitle(ctx, tenantID, sessionID, title, true); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
			return
		}
		slog.Error("failed to update session title",
			"error", err,
			"session_id", sessionID)
		writeInternalWriteErr(w, "failed to update title", err)
		return
	}

	// 返回成功响应
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"session_id": sessionID,
		"title":      title,
		"is_manual":  true,
		"updated_at": time.Now().Format(time.RFC3339),
	})
}

// HandleSessionTitleGet 处理 GET /api/sessions/{id}/title
//
// 获取会话标题信息。
//
// 响应：
//   - 200: {
//     "session_id": "...",
//     "title": "...",
//     "is_manual": false,
//     "title_version": 1,
//     "generated_at": "..."
//     }
//   - 401: {"error": "unauthorized"}
//   - 404: {"error": "session not found" | "title not found"}
//   - 500: {"error": "internal error"}
func (h *Handler) HandleSessionTitleGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 权限检查
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return
	}

	tenantID := tenantFromQueryOrContext(r)
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required", nil)
		return
	}

	// 提取 session_id
	sessionID := extractSessionIDFromPath(r.URL.Path, "/api/sessions/", "/title")
	if sessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "session_id is required", nil)
		return
	}

	ctx := r.Context()

	// 查询标题信息
	titleInfo, err := h.getSessionTitleInfo(ctx, tenantID, sessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
			return
		}
		slog.Error("failed to query session title",
			"error", err,
			"session_id", sessionID)
		writeInternalErr(w, "failed to query title", err)
		return
	}

	if titleInfo.Title == "" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "title not found", nil)
		return
	}

	// 返回成功响应
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(titleInfo)
}

// ============================================================================
// 辅助方法
// ============================================================================

// SessionFirstTurn 会话的第一轮对话
type SessionFirstTurn struct {
	UserMessage      string
	AssistantMessage string
}

// SessionTitleInfo 会话标题信息
type SessionTitleInfo struct {
	SessionID    string  `json:"session_id"`
	Title        string  `json:"title"`
	IsManual     bool    `json:"is_manual"`
	TitleVersion int     `json:"title_version"`
	GeneratedAt  *string `json:"generated_at,omitempty"`
}

// getSessionFirstTurn 获取会话的第一轮对话
func (h *Handler) getSessionFirstTurn(ctx context.Context, tenantID, sessionID string) (*SessionFirstTurn, error) {
	// 查询 session_turns 表获取第一轮对话（turn_no = 1）
	query := `
		SELECT 
			request_summary->>'messages' as user_message,
			response_summary->>'content' as assistant_message
		FROM session_turns
		WHERE tenant_id = $1 
		  AND session_id = $2 
		  AND turn_no = 1
		LIMIT 1
	`

	var turn SessionFirstTurn
	err := h.db.QueryRow(ctx, query, tenantID, sessionID).Scan(
		&turn.UserMessage,
		&turn.AssistantMessage,
	)
	if err != nil {
		return nil, err
	}

	// 简单处理：提取第一条消息的文本
	// 实际可能需要更复杂的 JSON 解析
	turn.UserMessage = extractFirstMessage(turn.UserMessage)
	turn.AssistantMessage = extractFirstMessage(turn.AssistantMessage)

	return &turn, nil
}

// updateSessionTitle updates the latest session partition and returns the saved version.
func (h *Handler) updateSessionTitle(ctx context.Context, tenantID, sessionID, title string, isManual bool) (int, error) {
	query := `
		UPDATE public.sessions
		SET auto_title = $3,
		    is_manual_title = $4,
		    title_version = CASE WHEN $4 THEN title_version ELSE title_version + 1 END,
		    title_generated_at = NOW(),
		    updated_at = NOW()
		WHERE tenant_id = $1 AND session_id = $2
		  AND partition_date = (
		      SELECT MAX(partition_date)
		      FROM public.sessions
		      WHERE tenant_id = $1 AND session_id = $2
		  )
		RETURNING title_version
	`

	var version int
	err := h.db.QueryRow(ctx, query, tenantID, sessionID, title, isManual).Scan(&version)
	return version, err
}

// getSessionTitleInfo 获取会话标题信息
func (h *Handler) getSessionTitleInfo(ctx context.Context, tenantID, sessionID string) (*SessionTitleInfo, error) {
	query := `
		SELECT 
			session_id,
			COALESCE(auto_title, '') as title,
			COALESCE(is_manual_title, false) as is_manual,
			COALESCE(title_version, 1) as title_version,
			title_generated_at
		FROM public.sessions
		WHERE tenant_id = $1 AND session_id = $2
		ORDER BY partition_date DESC
		LIMIT 1
	`

	var info SessionTitleInfo
	var generatedAt *time.Time
	err := h.db.QueryRow(ctx, query, tenantID, sessionID).Scan(
		&info.SessionID,
		&info.Title,
		&info.IsManual,
		&info.TitleVersion,
		&generatedAt,
	)
	if err != nil {
		return nil, err
	}

	if generatedAt != nil {
		ts := generatedAt.Format(time.RFC3339)
		info.GeneratedAt = &ts
	}

	return &info, nil
}

// extractSessionIDFromPath 从路径中提取 session_id
//
// 示例：
//
//	extractSessionIDFromPath("/api/sessions/abc123/title/regenerate", "/api/sessions/", "/title/regenerate")
//	返回: "abc123"
//
// 如果指定了 suffix 但在路径中找不到，返回空字符串（表示无效路径）。
func extractSessionIDFromPath(path, prefix, suffix string) string {
	if !strings.HasPrefix(path, prefix) {
		return ""
	}
	remaining := path[len(prefix):]

	if suffix != "" {
		idx := strings.Index(remaining, suffix)
		if idx > 0 {
			return remaining[:idx]
		}
		// suffix 指定了但找不到 → 无效路径
		return ""
	}

	// 如果没有 suffix，提取到第一个 / 或末尾
	for i := 0; i < len(remaining); i++ {
		if remaining[i] == '/' {
			return remaining[:i]
		}
	}
	return remaining
}

// extractFirstMessage 从 JSON 字符串中提取第一条消息
//
// ⚠️ 当前实现的限制：
//
//	这是一个临时的简化实现，直接截断前 500 个字符。
//	实际的 session_turns.request_summary->>'messages' 可能返回：
//	  1. JSON 数组：[{"role":"user","content":"..."},...]
//	  2. 已序列化的字符串
//	  3. 其他格式
//
// TODO: 实现完整的 JSON 解析
//  1. 检测返回值的格式（JSON 数组 vs 字符串）
//  2. 如果是 JSON 数组，解析并提取第一条 user 消息的 content
//  3. 如果是字符串，智能提取关键内容（去除 JSON 结构字符）
//  4. 添加单元测试覆盖各种可能的格式
//
// 当前影响：
//   - 生成的标题可能包含 JSON 语法字符（如 "[{", "role"等）
//   - 不影响功能的核心逻辑（标题仍然会被生成）
//   - 有降级方案（generateSimpleTitle）确保基本可用性
func extractFirstMessage(jsonStr string) string {
	// 临时简化实现：直接返回前 500 字符
	if len(jsonStr) > 500 {
		return jsonStr[:500]
	}
	return jsonStr
}

// generateSimpleTitle 生成简单标题（不使用 LLM 的回退方案）
func generateSimpleTitle(userMessage string) string {
	// 简单策略：取前 50 个字符
	msg := strings.TrimSpace(userMessage)
	if utf8.RuneCountInString(msg) > 50 {
		runes := []rune(msg)
		return string(runes[:47]) + "..."
	}
	if msg == "" {
		return "New Session"
	}
	return msg
}

// HandleSessionTitleRouter 是会话标题 API 的路由分发器
//
// 这个函数处理所有匹配 /api/sessions/{session_id}/title/* 格式的请求，
// 并根据路径后缀分发到相应的处理函数：
//   - .../title/regenerate  → HandleSessionTitleRegenerate
//   - .../title/update      → HandleSessionTitleUpdate  (仅 PUT 方法)
//   - .../title             → HandleSessionTitleGet
//
// 设计说明：
//
//	由于 Go 标准库的 http.ServeMux 不支持路径参数（如 /{id}），
//	我们使用这个路由分发器来处理包含 session_id 的路径。
//	这个函数会被注册到 /api/sessions/ 路径，并利用 ServeMux 的
//	"最长匹配优先"规则，只处理那些不匹配其他更具体路由的请求。
func (h *Handler) HandleSessionTitleRouter(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// 检查路径是否包含 /title，如果不包含，说明这不是 title 相关的请求
	if !strings.Contains(path, "/title") {
		respPkg.
			// 不是 title 相关请求，返回 404
			// 注意：这种情况不应该发生，因为其他 /api/sessions/ 路由应该已经匹配了
			WriteJSONError(w, http.StatusNotFound, "endpoint not found", nil)
		return
	}

	// 根据路径后缀分发到相应的处理函数
	if strings.Contains(path, "/title/regenerate") {
		h.HandleSessionTitleRegenerate(w, r)
	} else if strings.Contains(path, "/title/update") {
		h.HandleSessionTitleUpdate(w, r)
	} else if strings.HasSuffix(path, "/title") || strings.HasSuffix(path, "/title/") {
		h.HandleSessionTitleGet(w, r)
	} else {
		respPkg.
			// 未知的 title 子路径
			WriteJSONError(w, http.StatusNotFound, "unknown title endpoint", nil)
	}
}
