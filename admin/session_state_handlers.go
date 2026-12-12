package admin

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/session"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

type sessionListItem struct {
	SessionID             string     `json:"session_id"`
	TenantID              string     `json:"tenant_id"`
	APIKeyID              int        `json:"api_key_id"`
	Status                string     `json:"status"`
	CurrentModel          string     `json:"current_model"`
	CurrentCredential     int        `json:"current_credential_id"`
	CurrentProvider       string     `json:"current_provider"`
	TotalTurns            int64      `json:"total_turns"`
	TotalPromptTokens     int64      `json:"total_prompt_tokens"`
	TotalCompletionTokens int64      `json:"total_completion_tokens"`
	TotalCostUSDCents     int64      `json:"total_cost_usd_cents"`
	TotalCostUSD          float64    `json:"total_cost_usd"`
	Title                 string     `json:"title"`
	Tags                  string     `json:"tags"`
	Annotation            string     `json:"annotation"`
	CreatedAt             time.Time  `json:"created_at"`
	LastActive            time.Time  `json:"last_active"`
	LastRequestAt         time.Time  `json:"last_request_at"`
	StoppedAt             *time.Time `json:"stopped_at,omitempty"`
	// 健康评分字段（T1.5）
	HealthScore *int    `json:"health_score,omitempty"`
	HealthGrade *string `json:"health_grade,omitempty"`
	Outcome     *string `json:"outcome,omitempty"`
}

type sessionListResponse struct {
	Sessions []sessionListItem `json:"sessions"`
	Total    int               `json:"total"`
}

type sessionDetailResponse struct {
	Session   *session.Session            `json:"session"`
	Stats     *session.SessionStats       `json:"stats"`
	Rotations []session.CredRotationEntry `json:"rotations"`
}

func (h *Handler) handleListSessions(w http.ResponseWriter, r *http.Request) {
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}

	statusFilter := r.URL.Query().Get("status")
	if statusFilter == "" {
		statusFilter = session.StatusActive
	}
	tenantID := r.URL.Query().Get("tenant_id")
	limit := queryInt(r, "limit", 50)
	if limit > 200 {
		limit = 200
	}
	if !IsSuperAdminOrLegacy(r) {
		tenantID = GetTenantID(r)
	}

	// T1.5: 解析排序和健康过滤参数
	sortBy := r.URL.Query().Get("sort")
	healthGradeFilter := r.URL.Query().Get("health_grade") // e.g., "D,F"

	var sessionIDs []string
	switch statusFilter {
	case session.StatusStopped:
		ids, _ := h.sessionManager.ListStoppedSessions(ctxFn(r), tenantID, limit*2) // 多获取一些，用于过滤后仍有足够数据
		sessionIDs = ids
	case "all":
		active := h.listActiveSessions(ctxFn(r), tenantID, limit*2)
		stopped, _ := h.sessionManager.ListStoppedSessions(ctxFn(r), tenantID, limit*2)
		sessionIDs = append(active, stopped...)
	default:
		sessionIDs = h.listActiveSessions(ctxFn(r), tenantID, limit*2)
	}

	items := make([]sessionListItem, 0, len(sessionIDs))
	// R166：一次批量读取代逐会话 Get+GetStats（两者读的是同一个 Redis hash，
	// 每会话 4 次往返 ⇒ 400 个 id 最多 1600 次往返）。
	sessions, statsByID := h.loadSessionsBatch(ctxFn(r), sessionIDs)
	for _, sid := range sessionIDs {
		sess, ok := sessions[sid]
		if !ok {
			continue
		}
		if tenantID != "" && sess.TenantID != tenantID {
			continue
		}
		stats := statsByID[sid]
		item := sessionListItem{
			SessionID:         sess.SessionID,
			TenantID:          sess.TenantID,
			APIKeyID:          sess.APIKeyID,
			Status:            defaultString(sess.Status, session.StatusActive),
			CurrentModel:      sess.CurrentModel,
			CurrentCredential: sess.CurrentCredentialID,
			CurrentProvider:   sess.CurrentProvider,
			Title:             sess.Title,
			Tags:              sess.Tags,
			Annotation:        sess.Annotation,
			CreatedAt:         sess.CreatedAt,
			LastActive:        sess.LastActive,
			LastRequestAt:     sess.LastRequestAt,
		}
		if !sess.StoppedAt.IsZero() {
			st := sess.StoppedAt
			item.StoppedAt = &st
		}
		if stats != nil {
			item.TotalTurns = stats.TotalTurns
			item.TotalPromptTokens = stats.TotalPromptTokens
			item.TotalCompletionTokens = stats.TotalCompletionTokens
			item.TotalCostUSDCents = stats.TotalCostUSDCents
			item.TotalCostUSD = stats.TotalCostUSD
			if !stats.LastRequestAt.IsZero() {
				item.LastRequestAt = stats.LastRequestAt
			}
		}
		items = append(items, item)
	}

	// 目录搜索只查 session_summaries。用量按会话 id 聚合 session_turns_hot ∪ session_turns
	// （唯一事实源，不走联表视图）。
	// ★ R166 修正：此处原注释写「打 _request_logs 底表」——那是退役前的写法，
	// 实际 SQL（admin/session_catalog_usage.go: catalogUsageSQL）读的是 session 族，
	// 退役后已无 _request_logs 底表。注释与事实源分叉会让人误判退役状态。
	searchQ := strings.TrimSpace(r.URL.Query().Get("q"))
	if searchQ != "" {
		items = h.mergeCatalogSearch(ctxFn(r), items, tenantID, searchQ, limit)
	}
	if h.db != nil && len(items) > 0 {
		h.enrichCatalogUsage(ctxFn(r), items, tenantID)
	}
	if searchQ != "" {
		items = filterCatalogItems(items, searchQ)
	}

	// T1.5: 批量查询健康数据（从 session_summaries）
	if h.db != nil && len(items) > 0 {
		h.enrichHealthData(ctxFn(r), items)
	}

	// T1.5: 健康等级过滤
	if healthGradeFilter != "" {
		items = h.filterByHealthGrade(items, healthGradeFilter)
	}

	// T1.5: 排序
	h.sortSessionList(items, sortBy)

	// 限制结果数量
	if len(items) > limit {
		items = items[:limit]
	}

	respPkg.WriteJSON(w, http.StatusOK, sessionListResponse{Sessions: items, Total: len(items)})
}

func (h *Handler) handleSessionSubrouter(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/admin/sessions/")
	if path == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "session id required", nil)
		return
	}
	parts := strings.Split(path, "/")
	sessionID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = strings.Join(parts[1:], "/")
	}
	if action == "" {
		h.serveSessionDetail(w, r, sessionID)
		return
	}
	switch action {
	case "cred-rotations":
		h.serveCredRotations(w, r, sessionID)
	case "stop":
		h.serveStopSession(w, r, sessionID)
	case "recover":
		h.serveRecoverSession(w, r, sessionID)
	case "annotation":
		h.serveUpdateAnnotation(w, r, sessionID)
	case "tags":
		h.serveUpdateTags(w, r, sessionID)
	case "health":
		// GET /api/admin/sessions/<id>/health — 单会话健康详情（含扣分明细）。
		h.HandleSessionHealth(w, r)
	case "recompute-health":
		// POST /api/admin/sessions/<id>/recompute-health — 强制重算。
		// 写操作，仅 super_admin / admin_key 可执行。
		if RequireSuperAdminForWrite(w, r) {
			return
		}
		h.HandleRecomputeSessionHealth(w, r)
	case "inspector-findings":
		// GET /api/admin/sessions/<id>/inspector-findings — 单会话最新 finding 列表
		// (2026-07-09 session_inspector 模块增强)
		h.HandleSessionInspectorFindings(w, r)
	case "recycle":
		// POST /api/admin/sessions/<id>/recycle — 手动触发软关闭
		// 写操作，仅 super_admin 可执行
		if RequireSuperAdminForWrite(w, r) {
			return
		}
		h.HandleSessionRecycle(w, r)
	case "turns":
		h.serveSessionTurnsList(w, r, sessionID)
	case "turns/bodies":
		h.serveSessionTurnsBodies(w, r, sessionID)
	case "snapshot":
		h.serveSessionSnapshot(w, r, sessionID)
	case "instant-summary":
		h.serveSessionInstantSummary(w, r, sessionID)
	case "sanitize-matches":
		h.serveSessionSanitizeMatches(w, r, sessionID)
	case "trash", "restore", "purge":
		// W1.5: delete → trash → restore; purge keeps hidden record.
		h.handleSessionTrash(w, r, sessionID, action)
	default:
		// /turns/<turnNo> 单轮详情，或 /turns/<turnNo>/attachments/<id>/url|revoke
		if strings.HasPrefix(action, "turns/") {
			h.serveSessionTurnSubroute(w, r, sessionID, action)
			return
		}
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown action: "+action, nil)
	}
}

func (h *Handler) serveSessionDetail(w http.ResponseWriter, r *http.Request, sessionID string) {
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}
	sess, err := h.sessionManager.Get(ctxFn(r), sessionID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
		return
	}
	if !IsSuperAdminOrLegacy(r) && sess.TenantID != GetTenantID(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "access denied", nil)
		return
	}
	stats, _ := h.sessionManager.GetStats(ctxFn(r), sessionID)
	rotations, _ := h.sessionManager.GetCredRotations(ctxFn(r), sessionID, 100)
	respPkg.WriteJSON(w, http.StatusOK, sessionDetailResponse{Session: sess, Stats: stats, Rotations: rotations})
}

func (h *Handler) serveCredRotations(w http.ResponseWriter, r *http.Request, sessionID string) {
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}
	sess, err := h.sessionManager.Get(ctxFn(r), sessionID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
		return
	}
	if !IsSuperAdminOrLegacy(r) && sess.TenantID != GetTenantID(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "access denied", nil)
		return
	}
	limit := queryInt(r, "limit", 100)
	rotations, err := h.sessionManager.GetCredRotations(ctxFn(r), sessionID, limit)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"session_id": sessionID, "rotations": rotations, "total": len(rotations)})
}

func (h *Handler) serveStopSession(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "stop requires super_admin", nil)
		return
	}
	reason := r.URL.Query().Get("reason")
	if reason == "" {
		reason = "admin_stop"
	}
	if err := h.sessionManager.StopSession(ctxFn(r), sessionID, reason); err != nil {
		writeInternalErr(w, "stop failed", err)
		return
	}
	if h.sessionDBWriter != nil {
		h.sessionDBWriter.FlushSession(ctxFn(r), sessionID)
	}
	// 会话治理方案 2026-11 P0-2：显式停止即发布 session.closed.v1（fail-open，
	// 异步；ASM 投影据此终态化）。idle/TTL 关闭不在本事件范围，见
	// internal/outbox.BuildSessionClosedEventV1 的信号源说明。
	publishSessionClosedAsync(h.db, sessionID, reason)
	if auth := GetAuthContext(r); auth != nil {
		h.auditLog(auth.Username, "session.stop", "session", 0, map[string]any{"session_id": sessionID, "reason": reason})
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sessionID, "stopped_at": time.Now().UTC().Format(time.RFC3339)})
}

func (h *Handler) serveRecoverSession(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "recover requires super_admin", nil)
		return
	}
	if err := h.sessionManager.RecoverSession(ctxFn(r), sessionID); err != nil {
		writeInternalErr(w, "recover failed", err)
		return
	}
	if auth := GetAuthContext(r); auth != nil {
		h.auditLog(auth.Username, "session.recover", "session", 0, map[string]any{"session_id": sessionID})
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sessionID, "recovered_at": time.Now().UTC().Format(time.RFC3339)})
}

func (h *Handler) serveUpdateAnnotation(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}
	if err := h.sessionManager.SetAnnotation(ctxFn(r), sessionID, r.URL.Query().Get("annotation")); err != nil {
		writeInternalErr(w, "set session annotation failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) serveUpdateTags(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.sessionManager == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "session manager not wired", nil)
		return
	}
	tagStr := r.URL.Query().Get("tags")
	var tags []string
	if tagStr != "" {
		tags = strings.Split(tagStr, ",")
	}
	if err := h.sessionManager.SetTags(ctxFn(r), sessionID, tags); err != nil {
		writeInternalErr(w, "set session tags failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func ctxFn(r *http.Request) context.Context {
	if r == nil {
		return context.Background()
	}
	return r.Context()
}

// sessionTenantFilterChunk 租户过滤前候选会话的分块大小。
//
// R166：租户过滤原先是「每个候选 id 单独读一次会话」⇒ 又一层 N+1。
// 改成「候选先攒成块，再一次性批量读回来按租户过滤」。块大小取仓内实测的
// 批量工作点（internal/redis.DefaultHashBatchSize = 512）。
const sessionTenantFilterChunk = 512

// loadSessionsBatch 批量取回会话与其统计。
//
// ★ 失败粒度：批量读是**整批失败**，逐键读是**坏键被跳过、好键照常渲染**。
// 因此批量失败时**退回逐键读**，保持优化前的降级语义——不把整页打成空列表，
// 也不把整页打成 500。
func (h *Handler) loadSessionsBatch(ctx context.Context, sessionIDs []string) (map[string]*session.Session, map[string]*session.SessionStats) {
	sessions, stats, err := h.sessionManager.GetBatch(ctx, sessionIDs)
	if err == nil {
		return sessions, stats
	}
	slog.Warn("admin session list: batch read failed; falling back to per-session reads",
		"op", "admin.sessionList.batchFallback", "sessions", len(sessionIDs), "error", err)
	perSession := make(map[string]*session.Session, len(sessionIDs))
	perStats := make(map[string]*session.SessionStats, len(sessionIDs))
	for _, sid := range sessionIDs {
		// ★ 读**一次** hash 即同时拿到 session 与 stats（GetWithStats）：
		//   `Get` + `GetStats` 读的是同一份 `session:<id>` hash ⇒ 每会话
		//   **4 次往返**（SafeHGetAll 内部 TYPE + HGETALL 各一次），
		//   而批量路径只花 2 次往返走完全部会话。
		//   ★ 降级路径恰恰在 **Redis 正出问题**时才会被走到 ⇒ 在最需要
		//   减轻 Redis 压力的时候把往返翻倍，是最不该发生的事。
		//   ★ 顺带消掉两次读之间的竞态窗口（key 消失 ⇒ stats 变 nil）。
		sess, st, err := h.sessionManager.GetWithStats(ctx, sid)
		if err != nil {
			continue
		}
		perSession[sid] = sess
		perStats[sid] = st
	}
	return perSession, perStats
}

func (h *Handler) listActiveSessions(ctx context.Context, tenantID string, limit int) []string {
	if h.sessionManager == nil {
		return nil
	}
	rc := h.sessionManager.GetRedisClient()
	if rc == nil || rc.Client() == nil {
		return nil
	}
	iter := rc.Client().Scan(ctx, 0, "session:apiKey:*:active", 100).Iterator()
	ids := make([]string, 0, limit)
	// R166：租户过滤的候选先攒块，再批量读回来过滤（见 sessionTenantFilterChunk）。
	pending := make([]string, 0, sessionTenantFilterChunk)
	flushPending := func() {
		if len(pending) == 0 {
			return
		}
		sessions, _ := h.loadSessionsBatch(ctx, pending)
		for _, id := range pending {
			if len(ids) >= limit {
				break
			}
			if sess, ok := sessions[id]; ok && sess.TenantID == tenantID {
				ids = append(ids, id)
			}
		}
		pending = pending[:0]
	}
	for iter.Next(ctx) {
		members, err := rc.Client().SRandMemberN(ctx, iter.Val(), int64(limit)).Result()
		if err != nil {
			slog.Warn("admin listActiveSessions: SRandMemberN failed; key skipped",
				"op", "admin.listActiveSessions", "key", iter.Val(), "error", err)
			continue
		}
		for _, id := range members {
			if tenantID != "" {
				pending = append(pending, id)
				if len(pending) >= sessionTenantFilterChunk {
					flushPending()
					if len(ids) >= limit {
						return ids
					}
				}
				continue
			}
			ids = append(ids, id)
			if len(ids) >= limit {
				return ids
			}
		}
	}
	flushPending()
	// Redis SCAN 迭代中断只会让 Next() 返回 false，不带错误；不查 Err()
	// 就把「扫到一半连接断了」和「扫完了」当成同一件事。这里的选择是
	// **降级不失败**：签名为 []string 且无 error 通道，改签名会波及
	// 列表端点（本函数的调用方已忽略其他错误并按已取到的 ID 继续渲染），
	// 而少列几条 session 不会选错任何凭据/模型——故返回已取到的部分并
	// 留痕，而不是把整页打成 500。
	if err := iter.Err(); err != nil {
		slog.Warn("admin listActiveSessions: scan iteration aborted; active session list truncated",
			"op", "admin.listActiveSessions", "collected", len(ids), "error", err)
	}
	return ids
}

func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// T1.5: enrichHealthData 批量查询 session_summaries 补充健康数据
func (h *Handler) enrichHealthData(ctx context.Context, items []sessionListItem) {
	if len(items) == 0 {
		return
	}

	// 构建 session_id 列表
	sessionIDs := make([]string, len(items))
	for i, item := range items {
		sessionIDs[i] = item.SessionID
	}

	// 批量查询健康数据
	query := `SELECT session_key, health_score, health_grade, outcome
		FROM session_summaries
		WHERE session_key = ANY($1)`

	rows, err := h.db.Query(ctx, query, sessionIDs)
	if err != nil {
		// 查询失败不阻塞，只是健康列为空
		return
	}
	defer rows.Close()

	// 构建 session_id -> health 的映射
	healthMap := make(map[string]struct {
		score   *int
		grade   *string
		outcome *string
	})

	for rows.Next() {
		var sessionKey string
		var score *int
		var grade *string
		var outcome *string
		if err := rows.Scan(&sessionKey, &score, &grade, &outcome); err != nil {
			warnRowSkip("enrichHealthData", err)
			continue
		}
		healthMap[sessionKey] = struct {
			score   *int
			grade   *string
			outcome *string
		}{score, grade, outcome}
	}
	// 富化是降级通道（函数头注：查询失败不阻塞），迭代中断留痕后按空健康列继续。
	if rerr := rows.Err(); rerr != nil {
		slog.Warn("enrichHealthData iteration aborted; health columns degraded", "error", rerr)
	}

	// 将健康数据填充到 items
	for i := range items {
		if health, ok := healthMap[items[i].SessionID]; ok {
			items[i].HealthScore = health.score
			items[i].HealthGrade = health.grade
			items[i].Outcome = health.outcome
		}
	}
}

// T1.5: filterByHealthGrade 按健康等级过滤
func (h *Handler) filterByHealthGrade(items []sessionListItem, gradeFilter string) []sessionListItem {
	if gradeFilter == "" {
		return items
	}

	// 解析过滤等级（逗号分隔）
	grades := strings.Split(gradeFilter, ",")
	gradeSet := make(map[string]bool)
	for _, g := range grades {
		gradeSet[strings.TrimSpace(strings.ToUpper(g))] = true
	}

	filtered := make([]sessionListItem, 0, len(items))
	for _, item := range items {
		if item.HealthGrade == nil {
			// 未计算健康分的会话，根据是否包含 "unknown" 决定是否保留
			// 这里选择保留（因为可能是新会话）
			filtered = append(filtered, item)
			continue
		}
		if gradeSet[*item.HealthGrade] {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

// T1.5: sortSessionList 排序会话列表
func (h *Handler) sortSessionList(items []sessionListItem, sortBy string) {
	// 定义状态优先级（error > waiting > active > stopped > recovered）
	statusPriority := func(status string) int {
		switch status {
		case "error":
			return 1
		case "waiting":
			return 2
		case session.StatusActive:
			return 3
		case session.StatusStopped:
			return 4
		case "recovered":
			return 5
		default:
			return 6
		}
	}

	// 根据 sortBy 参数决定排序逻辑
	switch sortBy {
	case "health":
		// 按健康分降序（分数高的在前）
		sort.Slice(items, func(i, j int) bool {
			// 优先按状态排序
			if statusPriority(items[i].Status) != statusPriority(items[j].Status) {
				return statusPriority(items[i].Status) < statusPriority(items[j].Status)
			}
			// 然后按健康分降序
			scoreI := 0
			if items[i].HealthScore != nil {
				scoreI = *items[i].HealthScore
			}
			scoreJ := 0
			if items[j].HealthScore != nil {
				scoreJ = *items[j].HealthScore
			}
			return scoreI > scoreJ // 降序：分高的在前
		})
	case "cost":
		// 按成本降序
		sort.Slice(items, func(i, j int) bool {
			if statusPriority(items[i].Status) != statusPriority(items[j].Status) {
				return statusPriority(items[i].Status) < statusPriority(items[j].Status)
			}
			return items[i].TotalCostUSD > items[j].TotalCostUSD
		})
	case "tokens":
		// 按 token 降序
		sort.Slice(items, func(i, j int) bool {
			if statusPriority(items[i].Status) != statusPriority(items[j].Status) {
				return statusPriority(items[i].Status) < statusPriority(items[j].Status)
			}
			return (items[i].TotalPromptTokens + items[i].TotalCompletionTokens) >
				(items[j].TotalPromptTokens + items[j].TotalCompletionTokens)
		})
	case "created_at":
		// 按创建时间降序（新的在前）
		sort.Slice(items, func(i, j int) bool {
			if statusPriority(items[i].Status) != statusPriority(items[j].Status) {
				return statusPriority(items[i].Status) < statusPriority(items[j].Status)
			}
			return items[i].CreatedAt.After(items[j].CreatedAt)
		})
	default:
		// 默认排序：status(error>waiting>active) + health_score DESC
		sort.Slice(items, func(i, j int) bool {
			// 优先按状态优先级排序
			if statusPriority(items[i].Status) != statusPriority(items[j].Status) {
				return statusPriority(items[i].Status) < statusPriority(items[j].Status)
			}
			// 然后按健康分降序（分数低的会话需要更多关注，但这里按文档是降序，即分高的在前）
			// 实际上文档说"D/F 会话在列表自动置顶"，所以应该是升序（分低的在前）
			// 让我重新理解：默认排序是"最需要关注的在最上面"
			// 所以应该是健康分升序（F=0-39 在最前，A=90-100 在最后）
			scoreI := 100 // 默认值（未计算时视为健康）
			if items[i].HealthScore != nil {
				scoreI = *items[i].HealthScore
			}
			scoreJ := 100
			if items[j].HealthScore != nil {
				scoreJ = *items[j].HealthScore
			}
			return scoreI < scoreJ // 升序：分低的在前（需要关注）
		})
	}
}
