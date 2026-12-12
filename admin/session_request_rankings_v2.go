package admin

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/domains/metrics"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

type sessionRankingScope struct {
	tenant, role, bypass string
	start, end           time.Time
	// owner/ownerIsUser 仅 user 档非零（2026-11-27 非管理员菜单重构轮）：
	// 「我的会话」整合页五个面板端点旧 default 分支 403 ⇒ 放 user 档；
	// owner 恒注入本人 username（与 dashboardapi/session_projected.go 的
	// JWT owner 分支同语义），ownerIsUser 供 rankings 维聚合按 owner 收窄。
	owner       string
	ownerIsUser bool
	// org 非空 = 按 request_metrics_projection.org_id 收窄（2026-12-02 用户
	// 综合信息轮：多级看板「组织」层）。仅管理员档可传：super_admin 任意值；
	// tenant_admin 必须属于本租户（组织行存在且 tenant_id 匹配）⇒ 越租户
	// 的 org_id 一律 403；user 档恒空（本人收窄已由 owner 承担）。
	org string
}

func prepareSessionRankingScope(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) (sessionRankingScope, bool) {
	var scope sessionRankingScope
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return scope, false
	}
	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return scope, false
	}
	q := r.URL.Query()
	tenant := strings.TrimSpace(q.Get("tenant_id"))
	role, bypass := "tenant_admin", "false"
	var owner string
	ownerIsUser := false
	switch auth.Role {
	case "admin_key", "super_admin":
		role, bypass = "super_admin", "true"
	case "tenant_admin":
		if auth.TenantID == "" || (tenant != "" && tenant != auth.TenantID) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant scope required", nil)
			return scope, false
		}
		tenant = auth.TenantID
	case "user":
		// ★ 2026-11-27 非管理员菜单重构轮：放 user 档，三重收窄
		//   （与 dashboard session-overview 的 user 语义对齐）：
		//   ① 必须有租户绑定（无租户 ⇒ 无法收窄 ⇒ fail-closed 拒绝）；
		//   ② tenant 恒取 auth.TenantID，URL ?tenant_id 只许同值；
		//   ③ RLS 不 bypass（role=tenant_admin、bypass=false），
		//      owner 恒注入本人 username ⇒ people 排行只看自己
		//      （rank_peers=false），rankings 维聚合 handler 侧按 owner 过滤。
		if auth.TenantID == "" {
			respPkg.WriteJSONError(w, http.StatusForbidden, "user must have a tenant binding to access session analytics", nil)
			return scope, false
		}
		if tenant != "" && tenant != auth.TenantID {
			respPkg.WriteJSONError(w, http.StatusForbidden, "tenant scope required", nil)
			return scope, false
		}
		tenant = auth.TenantID
		owner = auth.Username
		ownerIsUser = true
	default:
		respPkg.WriteJSONError(w, http.StatusForbidden, "admin role required", nil)
		return scope, false
	}
	start, end, err := settings.SystemDayRangeUtc(q.Get("start_date"), q.Get("end_date"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return scope, false
	}
	if end.After(start.In(settings.SystemTimezoneLocation()).AddDate(0, 0, 366)) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "date range cannot exceed 366 days", nil)
		return scope, false
	}
	// 用户收窄（2026-12-02 会话分析弹窗选择器轮）：管理员档可传 owner
	// （看板「用户」层由弹窗选人回填 ⇒ 四个排行面板按 owner_user 收窄）。
	// user 档恒拒 —— 它的 owner 已由 JWT 注入本人（上面分支），URL 再传
	// owner 是越权收窄（看别人）⇒ 403 而不是静默采纳。
	ownerParam := ""
	if auth.Role == "user" && strings.TrimSpace(q.Get("owner")) != "" {
		respPkg.WriteJSONError(w, http.StatusForbidden, "owner scope requires an administrator role", nil)
		return scope, false
	}
	if auth.Role != "user" {
		ownerParam = strings.TrimSpace(q.Get("owner"))
	}
	// 组织收窄（2026-12-02 用户综合信息轮）：管理员档可传 org_id（投影
	// org_id 列是 text 形态的 organizations.id）。校验分三档：
	//   super_admin —— 任意值（存在性校验在 SQL：org 不存在 = 空结果，无害）；
	//   tenant_admin —— 必须是本租户的组织（组织行 tenant_id 不匹配 ⇒ 403）；
	//   user —— 恒拒（本人收窄已由 owner 承担，org 参数对它无意义）。
	// db 为 nil（调用方无库）时按「无 org 参数」处理 —— 随后的查询路径本来
	// 也会因 db==nil 而 503，不在这里重复报错。
	org := ""
	if db != nil {
		org = strings.TrimSpace(q.Get("org_id"))
	}
	if org != "" {
		switch {
		case role == "super_admin":
		case auth.Role == "tenant_admin":
			var orgTenant string
			err := db.QueryRow(r.Context(),
				`SELECT tenant_id FROM organizations WHERE id::text = $1`, org).Scan(&orgTenant)
			if err != nil || orgTenant != auth.TenantID {
				respPkg.WriteJSONError(w, http.StatusForbidden, "org scope is outside the tenant", nil)
				return scope, false
			}
		default:
			respPkg.WriteJSONError(w, http.StatusForbidden, "org scope requires an administrator role", nil)
			return scope, false
		}
	}
	// owner 取值优先级：user 档恒 JWT 注入的本人（不可被 URL 覆盖）；
	// 管理员档 URL ?owner= 弹窗回填值（空 = 不收窄，租户全量）。
	if owner == "" {
		owner = ownerParam
	}
	return sessionRankingScope{tenant: tenant, role: role, bypass: bypass, start: start, end: end, owner: owner, ownerIsUser: ownerIsUser, org: org}, true
}

func beginSessionRankingRead(ctx context.Context, db *pgxpool.Pool, scope sessionRankingScope) (pgx.Tx, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `SELECT set_config('app.current_tenant',$1,true), set_config('app.current_role',$2,true),
		set_config('app.bypass_rls',$3,true)`, scope.tenant, scope.role, scope.bypass)
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

// buildSessionRankingQuery 把 scope 全部收窄字段落进查询。
// ★ Owner 必须随 scope.owner 传入：user 档靠它把四个聚合面板收窄到本人，
// 漏传 ⇒ SQL 的 owner 条件恒真 ⇒ 租户内全员聚合数据泄露。
// ★ Org 同理（2026-12-02 用户综合信息轮）：scope.org 已过角色闸
// （user 档恒空 / tenant_admin 本租户 / super_admin 任意）；漏传 ⇒
// 组织层看板退化为租户全量（口径被伪装）。
func buildSessionRankingQuery(scope sessionRankingScope, dimension, sortBy, order string) metrics.SessionRequestRankingQuery {
	return metrics.SessionRequestRankingQuery{
		Start: scope.start, End: scope.end, Tenant: scope.tenant, Owner: scope.owner,
		Org:    scope.org,
		SortBy: sortBy, Order: order, Dimension: dimension,
	}
}

func (h *Handler) handleSessionRequestRankingV2(w http.ResponseWriter, r *http.Request) {
	scope, ok := prepareSessionRankingScope(w, r, h.db)
	if !ok {
		return
	}
	q := r.URL.Query()
	dimension := map[string]string{
		"model-ranking": "models", "provider-ranking": "providers", "agent-ranking": "agents", "task-ranking": "tasks",
	}[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
	sortBy, order := q.Get("sort_by"), q.Get("order")
	if !metrics.ValidSessionRankingSort(dimension, sortBy) || (order != "" && order != "asc" && order != "desc") {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid ranking sort", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are unavailable", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	tx, err := beginSessionRankingRead(ctx, h.db, scope)
	if err != nil {
		writeInternalErr(w, "session request ranking unavailable", err)
		return
	}
	defer tx.Rollback(ctx)
	result, err := metrics.ReadSessionRequestRanking(ctx, tx, buildSessionRankingQuery(scope, dimension, sortBy, order))
	if err != nil {
		if IsMissingRelationError(err) {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics are not initialized", nil)
			return
		}
		writeInternalErr(w, "session request ranking unavailable", err)
		return
	}
	if !result.Ready {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request metrics backfill is in progress", nil)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit session request ranking failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		dimension: result.Payload, "source": "request_metrics", "timezone": settings.SystemTimezoneName(),
		"period_start": scope.start, "period_end": scope.end, "updated_at": result.UpdatedAt, "pending_since": result.PendingSince,
	})
}
