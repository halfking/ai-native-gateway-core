// Package admin — session_turns_tree.go
//
// V3.3-OBS (2026-08-15) OBS-BE6: 会话轮次-子请求树 API（26 号 §5）。
//
// Route (registered in RegisterRoutes):
//
//	GET /api/admin/sessions/{id}/turns    会话轮次分页列表（主请求 + 扩展请求子树，仅元数据）
//
// 数据源：
//   - 主轮次：request_logs_with_current_month（hot + 归档分区 UNION，migration 510 重建）
//     中 gw_session_id 归属、parent_request_id 为空的主请求，turn_number 由
//     ROW_NUMBER() OVER (ORDER BY ts, request_id) 派生。
//   - 子请求：parent_request_id 关联的扩展请求（title/summary/sensitive_word 等）。
//   - request_type：优先 _request_logs.request_type（510 迁移列）；缺失/为 'main'
//     时回退 origin_actor（X-Gw-Source-Actor 头在 handler 入口读取后由 telemetry
//     落库为 _request_logs_hot.origin_actor，见 request_log_pipeline.go）。
//
// TODO(12号口径): session_turns 与 _request_logs_hot 双源一致性（归档轮次覆盖）尚未
// 对齐 —— 当前以 request_logs_with_current_month 为单一事实源，session_turns 的
// turn_no 与本端点派生的 turn_number 不保证一致；按 12 号文档"归档覆盖需补齐"口径
// 标注，不阻塞本任务（双源合并待后续任务统一）。
//
// 硬约束：响应只含 id/类型/状态/延迟等元数据，绝不包含正文（body/prompt）。
package admin

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"fmt"
	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/internal/observability"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// SessionTurnTreeItem 是一轮（主请求 + 内联子请求树）。
type SessionTurnTreeItem struct {
	TurnNumber    int                    `json:"turn_number"`
	RequestID     string                 `json:"request_id"`
	Status        string                 `json:"status"`
	Model         string                 `json:"model,omitempty"`
	LatencyMs     *int                   `json:"latency"` // 毫秒；NULL 未知
	ChildRequests []*SessionChildRequest `json:"child_requests"`
	V2Shadow      *SessionTurnV2Shadow   `json:"v2_shadow,omitempty"`
	// Subtask 3 / R73 — body_status 两态契约（'available' | 'unavailable'，
	// admin/body_status.go）。元数据级批量 IN 探针（session_bodies_unified），
	// 绝不携带正文字节（文件头硬约束）。恒发以与 unified / session detail v2
	// 家族口径一致；schema 无法区分「从未采集」与「按保留期清理」，历史轮次
	// 恒报 'unavailable'（time线横幅按已加载轮次计数，语义见前端注释）。
	BodyStatus string `json:"body_status"`
}

// SessionTurnV2Shadow is the per-turn, metadata-only dual-read comparison.
// It intentionally contains no body or digest payload.
type SessionTurnV2Shadow struct {
	TurnNo          int  `json:"turn_no"`
	DigestAvailable bool `json:"digest_available"`
}

// SessionChildRequest 是挂在主请求下的扩展请求（仅元数据）。
//
// contract_freeze §1.6：child request 的身份仍由 request_id 标识，但归属
// 会话恒为 session_id（与 V1 gw_session_id / SessionPK 互不替代）。V2
// unified turns 端点（session_turns_unified.go）在装配时填充 IDKind 与
// PrimaryKey；V1 tree 端点不填充，omitempty 保证 JSON 零变更。
type SessionChildRequest struct {
	RequestID   string `json:"request_id"`
	RequestType string `json:"request_type"` // title | summary | sensitive_word | compression | other
	Status      string `json:"status"`
	LatencyMs   *int   `json:"latency"` // 毫秒；NULL 未知
	IDKind      string `json:"id_kind,omitempty"`
	PrimaryKey  string `json:"primary_key,omitempty"`
}

// sessionTurnsTreeDB 是 querySessionTurnsTree 依赖的最小查询接口
// （*pgxpool.Pool 与 pgxmock 均可实现，便于单测）。
type sessionTurnsTreeDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// sessionTurnsTreeParams 是查询参数。
type sessionTurnsTreeParams struct {
	SessionID string
	TenantID  string // 非空时过滤 tenant_id（super_admin/legacy 传空）
	Limit     int
	Cursor    sessionTurnsTreeCursor // 首页为零值
}

// sessionTurnsTreeCursor 是 (turn_number, request_id) 复合分页游标。
type sessionTurnsTreeCursor struct {
	TurnNumber int64
	RequestID  string
}

// sessionTurnsTreeResult 是一页查询结果。
type sessionTurnsTreeResult struct {
	Turns     []*SessionTurnTreeItem
	HasMore   bool
	NextKey   sessionTurnsTreeCursor // HasMore 时有效
	NotFound  bool                   // 会话不存在（任何租户均无请求记录）
	Forbidden bool                   // 会话存在但属于其他租户（仅非 super_admin）
}

// errSessionTurnsTreeCursor 表示 cursor 非法或与当前会话不匹配。
var errSessionTurnsTreeCursor = errors.New("invalid turns cursor")

// handleSessionTurnsTree 返回会话的轮次-子请求树（分页）。
// GET /api/admin/sessions/{id}/turns?limit=20&cursor=xxx
//
// tenant 过滤与权限沿用现有 session admin 端点模式（同 handleSessionTimeline）：
//   - 认证上下文必需（401）；tenant_id 从认证主体取，忽略 query 覆盖
//   - super_admin / legacy admin_key 不加 tenant 过滤
//   - 会话不存在 → 404；会话属于其他租户 → 403（参考 session-audit 端点口径）
func (h *Handler) handleSessionTurnsTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	sessionID := r.PathValue("id")
	if sessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "session id required", nil)
		return
	}
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return
	}
	tenantID := auth.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	filterTenant := ""
	if !IsSuperAdminOrLegacy(r) {
		filterTenant = tenantID
	}

	params := NormalizePaginationParams(PaginationParams{
		Cursor: r.URL.Query().Get("cursor"),
		Limit:  parseTurnsTreeLimit(r),
	})
	cursor, err := parseSessionTurnsTreeCursor(params.Cursor, sessionID)
	if err != nil {
		respPkg.WriteJSONErrorWithCode(w, http.StatusBadRequest, "session.pagination_invalid_cursor", "invalid cursor", nil)
		return
	}

	if h.db == nil {
		// 十七轮审计（M-2 同族收尾）：tree 是 turns 列表的默认路由，此前
		// nil-pool 裸 writeError(503)、查询错误一律 500，与 v2 家族的
		// WriteStorageDegraded 口径不一致——同一 DB 故障 tree=500 / v2=503。
		WriteStorageDegraded(w, observability.StorageComponentTurns, ErrNilDatabasePool)
		return
	}

	// 2026-10-17：生产实测 correlated EXISTS(session_bodies_unified) 把本查询
	// 顶穿 5s ⇒ IsStorageUnavailable → 503 storage_unavailable（245 journal
	// duration_ms=5028）。预算抬到 20s 只是安全网；真正的修在 query 侧把
	// body_present 拆成主查询之后的批量 IN（见 querySessionTurnsTree）。
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	result, err := querySessionTurnsTree(ctx, h.db, sessionTurnsTreeParams{
		SessionID: sessionID,
		TenantID:  filterTenant,
		Limit:     params.Limit,
		Cursor:    cursor,
	})
	if err != nil {
		if IsStorageUnavailable(err) {
			WriteStorageDegraded(w, observability.StorageComponentTurns, err)
			return
		}
		writeInternalErr(w, "query failed", err)
		return
	}
	if result.NotFound {
		respPkg.WriteJSONError(w, http.StatusNotFound, "session not found", nil)
		return
	}
	if result.Forbidden {
		respPkg.WriteJSONError(w, http.StatusForbidden, "session belongs to another tenant", nil)
		return
	}

	nextCursor := ""
	if result.HasMore {
		nextCursor, err = encodeSessionTurnsTreeCursor(result.NextKey, sessionID)
		if err != nil {
			respPkg.
				// 与 handleSessionsOnline 同口径：cursor 签名不可用视为服务降级
				WriteJSONError(w, http.StatusServiceUnavailable, "pagination cursor unavailable", nil)
			return
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"session_id":  sessionID,
		"turns":       result.Turns,
		"count":       len(result.Turns),
		"has_more":    result.HasMore,
		"next_cursor": nextCursor,
		// W1.3（24h 审计第 7 轮补）：211 生产 turns 列表默认走 tree 模式
		// （sessions_v2.turns_list_routing 缺省 tree）——v2/unified 两路已透出
		// recording_consent，tree 路不透出 ⇒ 同一 UI 在不同模式下对「正文为空」
		// 的归因能力不一致。列表是元数据主路（不打 409 门），只显式透出同意态。
		"recording_consent": settings.RecordingConsentEnabled(tenantID),
	})
}

func parseTurnsTreeLimit(r *http.Request) int {
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 20
}

// querySessionTurnsTree 执行三段查询：主请求分页页 → body_present 批量 IN →
// 子请求批量关联。查询顺序与 SQL 均为 pgxmock 可断言形态。
func querySessionTurnsTree(ctx context.Context, db sessionTurnsTreeDB, p sessionTurnsTreeParams) (*sessionTurnsTreeResult, error) {
	// 1) 主请求页（ROW_NUMBER 派生 turn_number，(turn_number, request_id) 游标）
	//
	// ★ 禁止在窗口投影里写 correlated EXISTS(session_bodies_*)：生产上会把
	//   单会话 21 行查询拖到 >5s（每行探 bodies 视图），被读超时包装成 503。
	//   body_present 改在截断后的 request_id 集合上做一次 IN 批量查询。
	mainSQL := `
		SELECT t.turn_number, t.request_id, t.status, t.model, t.latency_ms
		FROM (
			SELECT ROW_NUMBER() OVER (ORDER BY ts ASC, request_id ASC) AS turn_number,
			       request_id,
			       COALESCE(request_status, '') AS status,
			       COALESCE(outbound_model, client_model, '') AS model,
			       latency_ms
			FROM ` + dbpkg.SessionFamilyTurnsForSessionSQL() + ` rl
			WHERE 1 = 1
			  AND (rl.parent_request_id IS NULL OR rl.parent_request_id = '')`
	args := []any{p.SessionID}
	if p.TenantID != "" {
		mainSQL += fmt.Sprintf("\n\t\t\t  AND rl.tenant_id = $%d", len(args)+1)
		args = append(args, p.TenantID)
	}
	mainSQL += fmt.Sprintf(`
		) t
		WHERE (t.turn_number > $%d OR (t.turn_number = $%d AND t.request_id > $%d))
		ORDER BY t.turn_number ASC, t.request_id ASC
		LIMIT $%d`,
		len(args)+1, len(args)+2, len(args)+3, len(args)+4)
	// 游标比较用 (turn_number, request_id): turn_number 出现在两个比较分支
	// ("> $N" 与 "= $N+1") 中, 需各传一个值, 否则占位符数量 > 实参数 →
	// pgx 报 "insufficient arguments" → /turns 接口 500。
	args = append(args, p.Cursor.TurnNumber, p.Cursor.TurnNumber, p.Cursor.RequestID, p.Limit+1)

	rows, err := db.Query(ctx, mainSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	turns := make([]*SessionTurnTreeItem, 0, p.Limit)
	var lastKey sessionTurnsTreeCursor
	for rows.Next() {
		var tn int64
		t := &SessionTurnTreeItem{}
		if err := rows.Scan(&tn, &t.RequestID, &t.Status, &t.Model, &t.LatencyMs); err != nil {
			return nil, fmt.Errorf("read session turns failed: %w", err)
		}
		t.TurnNumber = int(tn)
		t.BodyStatus = BodyStatusUnavailable
		t.ChildRequests = []*SessionChildRequest{}
		turns = append(turns, t)
		lastKey = sessionTurnsTreeCursor{TurnNumber: tn, RequestID: t.RequestID}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 2) 空首页判空：区分 404（会话不存在）与 403（跨租户）
	if len(turns) == 0 && p.Cursor.TurnNumber == 0 && p.Cursor.RequestID == "" {
		exists, ownerTenant, err := sessionTurnsTreeExists(ctx, db, p.SessionID)
		if err != nil {
			return nil, err
		}
		if !exists {
			return &sessionTurnsTreeResult{Turns: turns, NotFound: true}, nil
		}
		if p.TenantID != "" && ownerTenant != p.TenantID {
			return &sessionTurnsTreeResult{Turns: turns, Forbidden: true}, nil
		}
		return &sessionTurnsTreeResult{Turns: turns}, nil
	}

	hasMore := len(turns) > p.Limit
	if hasMore {
		turns = turns[:p.Limit]
		// lastKey 在截断前记录的是第 limit+1 条，需回退到最后保留的一条
		if kept := turns[len(turns)-1]; kept != nil {
			lastKey = sessionTurnsTreeCursor{TurnNumber: int64(kept.TurnNumber), RequestID: kept.RequestID}
		}
	} else {
		lastKey = sessionTurnsTreeCursor{}
	}

	// 3) body_present 批量探针 + 子请求批量关联
	if len(turns) > 0 {
		ids := make([]string, 0, len(turns))
		index := make(map[string]*SessionTurnTreeItem, len(turns))
		for _, t := range turns {
			ids = append(ids, t.RequestID)
			index[t.RequestID] = t
		}

		// 3a) 截断后 request_id 集合上一次 IN 探 bodies——O(页大小) 而非
		//     O(会话全量×bodies)。失败 fail-loud（不当成 unavailable 吞掉）。
		bodySQL := `
				SELECT DISTINCT b.request_id
				FROM public.session_bodies_unified b
				WHERE b.session_id = $1
				  AND b.request_id = ANY($2)
				  AND ((b.request_delta IS NOT NULL AND b.request_delta <> 'null'::jsonb)
				    OR (b.response_delta IS NOT NULL AND b.response_delta <> 'null'::jsonb)
				    OR (b.outbound_body IS NOT NULL AND b.outbound_body <> 'null'::jsonb))`
		bodyArgs := []any{p.SessionID, ids}
		if p.TenantID != "" {
			bodySQL += "\n\t\t\t\t  AND b.tenant_id = $3"
			bodyArgs = append(bodyArgs, p.TenantID)
		}
		brows, err := db.Query(ctx, bodySQL, bodyArgs...)
		if err != nil {
			return nil, err
		}
		for brows.Next() {
			var rid string
			if err := brows.Scan(&rid); err != nil {
				brows.Close()
				return nil, fmt.Errorf("read body presence failed: %w", err)
			}
			if t, ok := index[rid]; ok {
				t.BodyStatus = BodyStatusAvailable
			}
		}
		if err := brows.Err(); err != nil {
			brows.Close()
			return nil, err
		}
		brows.Close()

		// 3b) 子请求（parent_request_id，仅元数据）
		childSQL := `
				WITH ranked_children AS (
					SELECT parent_request_id, request_id, COALESCE(request_status, '') AS request_status,
					       latency_ms, COALESCE(request_type, 'main') AS request_type,
					       COALESCE(origin_actor, '') AS origin_actor,
					       ROW_NUMBER() OVER (PARTITION BY parent_request_id ORDER BY ts ASC, request_id ASC) AS child_no
					FROM request_logs_with_current_month
					WHERE parent_request_id = ANY($1)`
		childArgs := []any{ids}
		if p.TenantID != "" {
			childSQL += " AND tenant_id = $2"
			childArgs = append(childArgs, p.TenantID)
		}
		childSQL += fmt.Sprintf(`
				)
				SELECT parent_request_id, request_id, request_status, latency_ms, request_type, origin_actor
				FROM ranked_children
				WHERE child_no <= %d
				ORDER BY parent_request_id ASC, request_id ASC
				LIMIT %d`, maxChildRequestsPerParent, maxChildRequestsPerPage+1)

		crows, err := db.Query(ctx, childSQL, childArgs...)
		if err != nil {
			return nil, err
		}
		defer crows.Close()
		for crows.Next() {
			var parentID string
			c := &SessionChildRequest{}
			var requestType, originActor string
			if err := crows.Scan(&parentID, &c.RequestID, &c.Status, &c.LatencyMs, &requestType, &originActor); err != nil {
				return nil, fmt.Errorf("read child requests failed: %w", err)
			}
			c.RequestType = normalizeChildRequestType(requestType, originActor)
			if parent, ok := index[parentID]; ok {
				parent.ChildRequests = append(parent.ChildRequests, c)
			}
		}
		if err := crows.Err(); err != nil {
			return nil, err
		}
	}

	return &sessionTurnsTreeResult{Turns: turns, HasMore: hasMore, NextKey: lastKey}, nil
}

// sessionTurnsTreeExists 检查会话是否有任何请求记录（不限租户），
// 返回归属租户用于跨租户 403 判定。
//
// 会话存储解耦 v3（2026-09-30）：读源迁到 session 族原生源。谓词是
// gw_session_id ⇒ class A 可迁（见审计 §5.5.5 判据）。注意与本文件
// L324 的 `parent_request_id = ANY($1)` 相反——那一条是 request_id 键
// 反查，class B，**禁止**迁，已由 session_view_dependency_risk_test.go
// 钉死。
func sessionTurnsTreeExists(ctx context.Context, db sessionTurnsTreeDB, sessionID string) (bool, string, error) {
	var tenantID string
	err := db.QueryRow(ctx, `
		SELECT t.tenant_id FROM `+dbpkg.SessionFamilyTurnsForSessionSQL()+` t
		WHERE 1 = 1 LIMIT 1`, sessionID).Scan(&tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, tenantID, nil
}

// normalizeChildRequestType 把 510 迁移的 request_type 枚举映射为前端契约值
// （title | summary | sensitive_word），request_type 缺失/为 main 时回退
// origin_actor（X-Gw-Source-Actor 头落库列）推断。best-effort：当前写路径只有
// auto-title-generator / auto-summary-generator 会带 actor，sensitive_check
// 尚无写入方，无法推断时归为 other。
func normalizeChildRequestType(requestType, originActor string) string {
	switch requestType {
	case "title_gen":
		return "title"
	case "summary":
		return "summary"
	case "sensitive_check":
		return "sensitive_word"
	case "compression":
		return "compression"
	}
	// 回退：request_type 缺失（存量行默认 'main'）或未分类 → origin_actor 推断
	switch originActor {
	case "auto-title-generator":
		return "title"
	case "auto-summary-generator", "session-summary":
		return "summary"
	}
	return "other"
}

// sessionTurnsTreeCursorPayload 是 cursor 的签名载荷（绑定 session 防跨会话复用）。
type sessionTurnsTreeCursorPayload struct {
	TurnNumber int64  `json:"n"`
	RequestID  string `json:"r"`
	SessionID  string `json:"s"`
}

func encodeSessionTurnsTreeCursor(key sessionTurnsTreeCursor, sessionID string) (string, error) {
	if key.TurnNumber <= 0 || key.RequestID == "" {
		return "", errors.New("turns cursor requires turn_number and request_id")
	}
	payload := fmt.Sprintf("turns|%s|%d|%s", sessionID, key.TurnNumber, key.RequestID)
	mac, err := computeCursorHMAC(payload)
	if err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString([]byte(payload + "|" + mac)), nil
}

func parseSessionTurnsTreeCursor(cursor, sessionID string) (sessionTurnsTreeCursor, error) {
	if cursor == "" {
		return sessionTurnsTreeCursor{}, nil
	}
	raw, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return sessionTurnsTreeCursor{}, err
	}
	// 布局: turns|<session_id>|<turn_number>|<request_id>|<hmac>
	parts := strings.SplitN(string(raw), "|", 5)
	if len(parts) != 5 || parts[0] != "turns" {
		return sessionTurnsTreeCursor{}, errSessionTurnsTreeCursor
	}
	cursorSession, tnStr, requestID, providedMAC := parts[1], parts[2], parts[3], parts[4]
	if cursorSession != sessionID || requestID == "" {
		return sessionTurnsTreeCursor{}, errSessionTurnsTreeCursor
	}
	tn, err := strconv.ParseInt(tnStr, 10, 64)
	if err != nil || tn <= 0 {
		return sessionTurnsTreeCursor{}, errSessionTurnsTreeCursor
	}
	mac, err := computeCursorHMAC(strings.Join(parts[:4], "|"))
	if err != nil {
		return sessionTurnsTreeCursor{}, err
	}
	if !hmac.Equal([]byte(providedMAC), []byte(mac)) {
		return sessionTurnsTreeCursor{}, errSessionTurnsTreeCursor
	}
	return sessionTurnsTreeCursor{TurnNumber: tn, RequestID: requestID}, nil
}
