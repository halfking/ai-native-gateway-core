package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	redissafe "github.com/kaixuan/llm-gateway-go/internal/redis"
	"github.com/redis/go-redis/v9"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
)

// SanitizeMatchEntry is one placeholder→value row (value always masked).
type SanitizeMatchEntry struct {
	Placeholder string `json:"placeholder"`
	Type        string `json:"type"`
	Index       int    `json:"index"`
	ValueMasked string `json:"value_masked"`
	InRequest   bool   `json:"in_request,omitempty"`
}

// SanitizeMatchesResponse is GET /api/admin/sessions/{id}/sanitize-matches.
type SanitizeMatchesResponse struct {
	SessionID   string               `json:"session_id"`
	MapRef      string               `json:"map_ref,omitempty"`
	Source      string               `json:"source"` // redis | empty
	Entries     []SanitizeMatchEntry `json:"entries"`
	Stats       map[string]int       `json:"stats"`
	RequestID   string               `json:"request_id,omitempty"`
	Placeholder int                  `json:"placeholder_count"`
}

var errSanitizeAccessDenied = errors.New("access denied")

// serveSessionSanitizeMatches handles GET …/sanitize-matches?request_id=.
func (h *Handler) serveSessionSanitizeMatches(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "GET only", nil)
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "session id required", nil)
		return
	}

	tenantID, err := h.resolveSessionTenant(r.Context(), r, sessionID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
		return
	}

	requestID := strings.TrimSpace(r.URL.Query().Get("request_id"))
	resp := SanitizeMatchesResponse{
		SessionID: sessionID,
		RequestID: requestID,
		Source:    "empty",
		Entries:   []SanitizeMatchEntry{},
		Stats:     map[string]int{},
	}

	rc := h.liveActionsRedisClient()
	if rc == nil {
		respPkg.WriteJSON(w, http.StatusOK, resp)
		return
	}

	mapRef, vals := loadSanitizeMapForSession(r.Context(), rc, tenantID, sessionID)
	resp.MapRef = mapRef
	if len(vals) == 0 {
		respPkg.WriteJSON(w, http.StatusOK, resp)
		return
	}
	resp.Source = "redis"

	inRequest := map[string]bool{}
	if requestID != "" && h.db != nil {
		body := h.loadOutboundBodySnippet(r.Context(), requestID)
		for _, m := range sanitize.PlaceholderPattern.FindAllString(body, -1) {
			inRequest[m] = true
		}
	}

	entries := make([]SanitizeMatchEntry, 0, len(vals))
	for ph, raw := range vals {
		p, ok := sanitize.ParsePlaceholder(ph)
		if !ok {
			continue
		}
		typ := string(p.Type)
		resp.Stats[typ]++
		entries = append(entries, SanitizeMatchEntry{
			Placeholder: ph,
			Type:        typ,
			Index:       p.Index,
			ValueMasked: maskSensitiveValue(typ, raw),
			InRequest:   inRequest[ph],
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type < entries[j].Type
		}
		return entries[i].Index < entries[j].Index
	})
	resp.Entries = entries
	resp.Placeholder = len(entries)
	resp.Stats["placeholder_count"] = len(entries)
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func loadSanitizeMapForSession(ctx context.Context, rc *redis.Client, tenantID, sessionID string) (string, map[string]string) {
	keys := make([]string, 0, 3)
	if tenantID != "" {
		keys = append(keys, sanitize.SanitizeRedisKey(sanitize.HashTenant(tenantID), sessionID))
	}
	keys = append(keys,
		sanitize.SanitizeRedisKey(sanitize.HashTenant("_unknown"), sessionID),
		sanitize.SanitizeRedisKey(sessionID),
	)
	for _, key := range keys {
		// audit-24h-20260828-r4 P2: Use SafeHGetAll to prevent WRONGTYPE
		// errors when the sanitize map key collides with a non-hash type.
		// Errors continue to the next key — best-effort aggregation
		// semantics preserved (the loop tries 3 key shapes in priority
		// order and accepts whichever returns a non-empty map first).
		vals, err := redissafe.SafeHGetAll(ctx, rc, key)
		if err != nil || len(vals) == 0 {
			continue
		}
		return key, vals
	}
	if tenantID != "" {
		return sanitize.SanitizeRedisKey(sanitize.HashTenant(tenantID), sessionID), nil
	}
	return sanitize.SanitizeRedisKey(sessionID), nil
}

func (h *Handler) resolveSessionTenant(ctx context.Context, r *http.Request, sessionID string) (string, error) {
	callerTenant := GetTenantID(r)
	if h.sessionManager != nil {
		if sess, err := h.sessionManager.Get(ctx, sessionID); err == nil && sess != nil {
			if !IsSuperAdminOrLegacy(r) && sess.TenantID != callerTenant {
				return "", errSanitizeAccessDenied
			}
			return sess.TenantID, nil
		}
	}
	// 租户归属判定（会话存储解耦 v3 S3 读端迁移）：查 session 族唯一事实源。
	//
	// 为什么不能只留 v1 族：S4 停写（storage.request_logs_write_enabled=false）
	// 后新会话在 v1 族里没有行，此处会落空并回退到调用方自己的
	// callerTenant —— 下面的跨租户拒绝分支永不触发，租户 A 就能按 A 的口径
	// 去脱敏/读取属于 B 的会话。先查 session 族让 S4 之后判定照常生效。
	//
	// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 原来那条 v1 回落腿删除。
	// 镜像链启用之前的历史窗口随 v1 表一起消失，那批会话在会话族里本来就
	// 查不到行（与其它读端一致），只能落到下面的 callerTenant 兜底。
	if h.db != nil {
		// F-5（2026-11-04 审计）：非 super 调用方是租户作用域 ⇒ 解析查询
		// 直接加 tenant_id 等值约束（撞名候选在查询层不可见）；super 是
		// 跨租户管理面 ⇒ DISTINCT 枚举 + 撞名放弃（WARN），不猜行。
		lookupScope := ""
		if !IsSuperAdminOrLegacy(r) {
			lookupScope = callerTenant
		}
		if tenant := h.lookupSessionTenant(ctx, sessionID, lookupScope); tenant != "" {
			if !IsSuperAdminOrLegacy(r) && tenant != callerTenant {
				return "", errSanitizeAccessDenied
			}
			return tenant, nil
		}
	}
	if !IsSuperAdminOrLegacy(r) {
		if callerTenant == "" {
			return "", errSanitizeAccessDenied
		}
		return callerTenant, nil
	}
	return callerTenant, nil
}

// sessionTenantScopedSQL / sessionTenantDistinctSQL —— lookupSessionTenant
// 的两条查询体（F-5，2026-11-04 审计）。
//
// ★ session_id 不是全局唯一（public.sessions 与 session 族唯一键都是
// (session_id, 分区/租户内维度)，跨租户可撞名，生产成立过一次）⇒ 旧口径
// 「按 session_id 取 ORDER BY ts DESC LIMIT 1」在撞名时返回任意一行 ⇒
// 非超管租户可能被误拒、super 面可能把归属解析到撞名的另一家。
// 两档口径（与 session_closed_outbox 的 DISTINCT + pickSessionTenant
// 三档判定同族）：
//   - 租户作用域调用方 ⇒ 等值约束到本租户，撞名候选在查询层不可见；
//   - super 跨租户管理面 ⇒ DISTINCT 枚举，恰一候选才采用，撞名放弃解析。
const sessionTenantScopedSQL = `
		SELECT tenant_id FROM (
			SELECT tenant_id, ts FROM session_turns_hot WHERE session_id = $1 AND tenant_id = $2
			UNION ALL
			SELECT tenant_id, ts FROM session_turns WHERE session_id = $1 AND tenant_id = $2
		) session_rows
		ORDER BY ts DESC
		LIMIT 1`

const sessionTenantDistinctSQL = `
		SELECT DISTINCT tenant_id FROM (
			SELECT tenant_id FROM session_turns_hot WHERE session_id = $1
			UNION ALL
			SELECT tenant_id FROM session_turns WHERE session_id = $1
		) session_rows`

// pickSanitizeSessionTenant 从候选租户集合解析 sanitize-matches 视角的归属
// （纯函数 ⇒ 可单测；返回 "" = 放弃解析）。
//   - tenantScope != ""：只认本租户候选（scoped 查询的兜底过滤）；
//   - tenantScope == ""（跨租户管理面）：恰一候选 ⇒ 采用；0 候选 ⇒ ""
//     （会话未落库，调用方走既有兜底）；>1 候选 ⇒ ""（跨租户撞名，
//     与 session_closed_outbox.pickSessionTenant 同款「不猜」判定的只读版）。
func pickSanitizeSessionTenant(candidates []string, tenantScope string) string {
	if tenantScope != "" {
		for _, c := range candidates {
			if c == tenantScope {
				return c
			}
		}
		return ""
	}
	if len(candidates) == 1 {
		return strings.TrimSpace(candidates[0])
	}
	return ""
}

// lookupSessionTenant 解析会话归属租户：查 session 族唯一事实源。
// 返回 "" 表示「解析不出」（会话族无行，或跨租户撞名时主动放弃）。
//
// session_turns_hot 是独立堆表、session_turns 是按月分区的母表，只读单腿会漏掉
// 尚未 promote 的近期行 —— 与 734 视图体的 hot ∪ parent 形态同构。
// 命中 idx_session_turns_session (session_id, turn_no DESC)。
//
// RLS 姿态与当年的 v1 查询一致：两表都带 tenant_isolation +
// super_admin_bypass 策略（430/725），因此这里不改变可见性语义，只改变
// 「哪张表提供事实」。
func (h *Handler) lookupSessionTenant(ctx context.Context, sessionID, tenantScope string) string {
	if h.db == nil || sessionID == "" {
		return ""
	}
	if tenantScope != "" {
		var tenant string
		err := h.db.QueryRow(ctx, sessionTenantScopedSQL, sessionID, tenantScope).Scan(&tenant)
		if err == nil && tenant != "" {
			return tenant
		}
		// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 原来的镜像链启用之前的
		// v1 兜底腿删除。那段历史窗口的会话随 v1 表一起消失，在会话族里
		// 本来就查不到行（上面那条 UNION ALL 已经是唯一事实源），因此这里
		// 返回空租户而不是去别处找一个已经不存在的关系。
		return ""
	}
	rows, err := h.db.Query(ctx, sessionTenantDistinctSQL, sessionID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var candidates []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return ""
		}
		candidates = append(candidates, t)
	}
	if err := rows.Err(); err != nil {
		return ""
	}
	tenant := pickSanitizeSessionTenant(candidates, tenantScope)
	if tenant == "" && len(candidates) > 1 {
		slog.Warn("session tenant lookup ambiguous across tenants, refusing to guess",
			"session_id", sessionID,
			"candidate_tenants", candidates)
	}
	return tenant
}

func (h *Handler) loadOutboundBodySnippet(ctx context.Context, requestID string) string {
	if h.db == nil || requestID == "" {
		return ""
	}
	var body *string
	_ = h.db.QueryRow(ctx, `
		SELECT COALESCE(rb.outbound_body, rb.request_body)
		  FROM request_logs_with_current_month rl
		  -- 2026-10-20（迁移 890）：bodies 腿改成固定的会话族源。canonical 视图
		  -- 已是 session-only 的两臂体，bodies 腿必须同源；开关里的 v1 臂对
		  -- 会话族 turns 是错的源（且 v1 表已退役，那条臂会 42P01）。
		  LEFT JOIN `+dbpkg.SessionFamilyBodiesSourceSQL()+` rb ON rb.request_id = rl.request_id
		  WHERE rl.request_id = $1 LIMIT 1`, requestID).Scan(&body)
	if body == nil {
		return ""
	}
	const maxScan = 256 * 1024
	if len(*body) > maxScan {
		return (*body)[:maxScan]
	}
	return *body
}

// maskSensitiveValue never returns full plaintext for secrets.
func maskSensitiveValue(typ, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "—"
	}
	n := utf8.RuneCountInString(raw)
	switch typ {
	case "phone", "credit_card":
		if n <= 4 {
			return strings.Repeat("*", n)
		}
		rs := []rune(raw)
		return strings.Repeat("*", n-4) + string(rs[n-4:])
	case "email":
		at := strings.IndexByte(raw, '@')
		if at <= 1 {
			return "***"
		}
		return string(raw[0]) + "***" + raw[at:]
	case "id_card":
		if n <= 4 {
			return strings.Repeat("*", n)
		}
		rs := []rune(raw)
		return string(rs[:2]) + strings.Repeat("*", n-4) + string(rs[n-2:])
	case "secret":
		return "[secret len=" + strconv.Itoa(n) + "]"
	default:
		if n <= 2 {
			return strings.Repeat("*", n)
		}
		rs := []rune(raw)
		return string(rs[0]) + strings.Repeat("*", n-2) + string(rs[n-1])
	}
}
