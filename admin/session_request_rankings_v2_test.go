package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/metrics"
)

func TestSessionRequestRankingV2RejectsInvalidScopeAndSort(t *testing.T) {
	tenant := &AuthContext{TenantID: "tenant-a", Role: "tenant_admin", IsJWT: true}
	base := "/api/admin/session-analytics/v2/agent-ranking?start_date=2026-11-23&end_date=2026-11-23"
	for _, tc := range []struct {
		name, method, query string
		auth                *AuthContext
		status              int
	}{
		{"rejects writes", http.MethodPost, "", tenant, http.StatusMethodNotAllowed},
		{"requires authentication", http.MethodGet, "", nil, http.StatusUnauthorized},
		// ★ 2026-11-27 非管理员菜单重构轮：user 档放行（有租户绑定时走 owner 收窄
		//   读面），不再 403 —— 见 TestSessionRankingScopeUserTier。
		{"user without tenant binding rejected", http.MethodGet, "", &AuthContext{Role: "user"}, http.StatusForbidden},
		{"user scoped to own tenant proceeds", http.MethodGet, "", &AuthContext{TenantID: tenant.TenantID, Role: "user", Username: "e2e-user"}, http.StatusServiceUnavailable},
		{"user rejects another tenant", http.MethodGet, "&tenant_id=tenant-b", &AuthContext{TenantID: tenant.TenantID, Role: "user", Username: "e2e-user"}, http.StatusForbidden},
		{"rejects another tenant", http.MethodGet, "&tenant_id=tenant-b", tenant, http.StatusForbidden},
		{"rejects model sort on agent route", http.MethodGet, "&sort_by=cache_rate", tenant, http.StatusBadRequest},
		{"accepts tenant and session sort", http.MethodGet, "&sort_by=sessions", tenant, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, base+tc.query, nil)
			if tc.auth != nil {
				r = SetAuthContext(r, tc.auth)
			}
			w := httptest.NewRecorder()
			(&Handler{}).handleSessionRequestRankingV2(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
}

// ★ 2026-11-27 非管理员菜单重构轮：user 档收窄判据（变异守卫）——
// scope 的 owner/ownerIsUser 只在 user 档非零；tenant_admin/super 档恒零
// （变异：把 user 分支的 owner 注入删掉 ⇒ ownerUser 断言红）。
func TestSessionRankingScopeUserTier(t *testing.T) {
	u := &AuthContext{TenantID: "tenant-a", Role: "user", Username: "e2e-user", IsJWT: true}
	r := httptest.NewRequest(http.MethodGet, "/api/admin/session-analytics/v2/user-ranking?start_date=2026-11-23&end_date=2026-11-23", nil)
	r = SetAuthContext(r, u)
	w := httptest.NewRecorder()
	scope, ok := prepareSessionRankingScope(w, r, nil)
	if !ok {
		t.Fatalf("prepareSessionRankingScope not ok: %s", w.Body)
	}
	if scope.tenant != "tenant-a" {
		t.Fatalf("tenant = %q, want own tenant", scope.tenant)
	}
	if scope.owner != "e2e-user" {
		t.Fatalf("owner = %q, want caller username (owner scoping)", scope.owner)
	}
	if !scope.ownerIsUser {
		t.Fatal("ownerIsUser = [REDACTED:account], want true for user tier")
	}
	if scope.bypass != "false" || scope.role != "tenant_admin" {
		t.Fatalf("rls = role=%s bypass=%s, want tenant_admin/false (no bypass)", scope.role, scope.bypass)
	}

	// 变异守卫：管理员档 owner 恒空（否则管理员 detail 页被人档收窄）。
	ta := &AuthContext{TenantID: "tenant-a", Role: "tenant_admin", IsJWT: true}
	r2 := SetAuthContext(httptest.NewRequest(http.MethodGet, "/api/admin/session-analytics/v2/user-ranking?start_date=2026-11-23&end_date=2026-11-23", nil), ta)
	scope2, ok2 := prepareSessionRankingScope(httptest.NewRecorder(), r2, nil)
	if !ok2 || scope2.owner != "" || scope2.ownerIsUser {
		t.Fatalf("admin tier owner scoping wrong: ok=%v owner=%q isUser=%v", ok2, scope2.owner, scope2.ownerIsUser)
	}

	// rankings 维投影的 Owner 参数按 owner_user 收窄：非空时进 WHERE。
	// （SQL 文本断言：占位 $4 必须在 observable WHERE 内 —— 变异：删掉
	// AND ($4='' OR owner_user=$4) 行 ⇒ 本判据红。）
	sql := metrics.SessionRequestRankingObservableWhereForTest
	if !strings.Contains(sql, "($4='' OR owner_user=$4)") {
		t.Fatal("rankings observable WHERE lost owner narrowing ($4)")
	}
}

// ★ user 档 Owner 传递判据：scope.owner 必须真的进入 metrics 查询。
// 既有 TestSessionRankingScopeUserTier 只验 scope 字段与 SQL 文本，
// 中间「handler 把 owner 传进查询」这一跳无人守——漏传 ⇒ user 档看到租户全员聚合。
// 变异：buildSessionRankingQuery 删掉 Owner 行 ⇒ 本判据红。
func TestSessionRankingQueryCarriesOwner(t *testing.T) {
	u := SetAuthContext(httptest.NewRequest(http.MethodGet, "/api/admin/session-analytics/v2/model-ranking?start_date=2026-11-23&end_date=2026-11-23", nil),
		&AuthContext{TenantID: "tenant-a", Role: "user", Username: "e2e-user", IsJWT: true})
	scope, ok := prepareSessionRankingScope(httptest.NewRecorder(), u, nil)
	if !ok {
		t.Fatal("scope not ok")
	}
	q := buildSessionRankingQuery(scope, "models", "", "")
	if q.Owner != "e2e-user" || q.Tenant != "tenant-a" {
		t.Fatalf("user tier query owner/tenant = %q/%q, want e2e-user/tenant-a", q.Owner, q.Tenant)
	}
	ta := SetAuthContext(httptest.NewRequest(http.MethodGet, "/api/admin/session-analytics/v2/model-ranking?start_date=2026-11-23&end_date=2026-11-23", nil),
		&AuthContext{TenantID: "tenant-a", Role: "tenant_admin", IsJWT: true})
	scope2, _ := prepareSessionRankingScope(httptest.NewRecorder(), ta, nil)
	if q2 := buildSessionRankingQuery(scope2, "models", "", ""); q2.Owner != "" {
		t.Fatalf("admin tier must not be owner-scoped, got %q", q2.Owner)
	}
}

// ★ 2026-12-02 会话分析弹窗选择器轮：管理员档 URL ?owner= 收窄判据。
// 弹窗选人回填 ⇒ 四个排行面板按 owner_user 收窄 —— 此前管理员档 scope.owner
// 恒空（owner 只由 user 档 JWT 注入）⇒ 选人回填只是摆设、面板仍租户全量。
// 三面：
//
//	① tenant_admin 传 owner ⇒ scope.owner 落进查询（q.Owner = 弹窗值）；
//	② user 档传 owner ⇒ 403（它的 owner 恒 JWT 本人，URL 传值=越权收窄）；
//	③ 不传 owner ⇒ 管理员档不收窄（租户全量，行为与从前一致）。
func TestSessionRankingScopeAdminOwnerParam(t *testing.T) {
	ta := &AuthContext{TenantID: "tenant-a", Role: "tenant_admin", IsJWT: true}
	r := SetAuthContext(httptest.NewRequest(http.MethodGet,
		"/api/admin/session-analytics/v2/model-ranking?start_date=2026-12-01&end_date=2026-12-02&owner=alice", nil), ta)
	w := httptest.NewRecorder()
	scope, ok := prepareSessionRankingScope(w, r, nil)
	if !ok {
		t.Fatalf("prepareSessionRankingScope not ok: %s", w.Body)
	}
	if scope.owner != "alice" {
		t.Fatalf("admin tier owner = %q, want URL owner=alice (dialog backfill scoping)", scope.owner)
	}
	if scope.ownerIsUser {
		t.Fatal("ownerIsUser must stay false for admin tier (URL owner is a view filter, not identity)")
	}
	if q := buildSessionRankingQuery(scope, "models", "", ""); q.Owner != "alice" {
		t.Fatalf("query owner = %q, want alice (missing ⇒ dialog filter is a no-op)", q.Owner)
	}

	// user 档 URL owner = 越权收窄 ⇒ 403（恒本人，不给看别人）。
	u := SetAuthContext(httptest.NewRequest(http.MethodGet,
		"/api/admin/session-analytics/v2/model-ranking?start_date=2026-12-01&end_date=2026-12-02&owner=bob", nil),
		&AuthContext{TenantID: "tenant-a", Role: "user", Username: "e2e-user", IsJWT: true})
	w2 := httptest.NewRecorder()
	if _, ok := prepareSessionRankingScope(w2, u, nil); ok || w2.Code != http.StatusForbidden {
		t.Fatalf("user tier with owner param: ok=%v code=%d, want false/403", ok, w2.Code)
	}

	// 不传 owner：管理员档不收窄（回归守卫：不能因为本轮改动把默认全量打没）。
	r3 := SetAuthContext(httptest.NewRequest(http.MethodGet,
		"/api/admin/session-analytics/v2/model-ranking?start_date=2026-12-01&end_date=2026-12-02", nil), ta)
	scope3, ok3 := prepareSessionRankingScope(httptest.NewRecorder(), r3, nil)
	if !ok3 || scope3.owner != "" {
		t.Fatalf("admin tier default owner = %q, want empty (tenant-wide)", scope3.owner)
	}
}

// handler 必须经 buildSessionRankingQuery 构造查询（防绕开该函数直接手写 struct 再漏 Owner）。
func TestSessionRankingHandlerUsesQueryBuilder(t *testing.T) {
	src, err := os.ReadFile("session_request_rankings_v2.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "metrics.SessionRequestRankingQuery{") && strings.Count(string(src), "metrics.SessionRequestRankingQuery{") != 1 {
		t.Fatal("SessionRequestRankingQuery 只允许在 buildSessionRankingQuery 内构造")
	}
	if !strings.Contains(string(src), "ReadSessionRequestRanking(ctx, tx, buildSessionRankingQuery(") {
		t.Fatal("handler 未经 buildSessionRankingQuery 构造查询")
	}
}

// ★ clients/tasks 维度 handler 必须把 scope.owner 传入 SessionDimensionQuery
// （审计 2026-11-29：修前漏传，user 档看到租户全员的 clients/tasks 聚合）。
// 变异：删掉 session_dimensions_v2.go 里的 `Owner: scope.owner` ⇒ 本判据红。
func TestSessionDimensionHandlerCarriesOwner(t *testing.T) {
	src, err := os.ReadFile("session_dimensions_v2.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "Owner: scope.owner") {
		t.Fatal("handleSessionDimensionV2 未把 scope.owner 传入 SessionDimensionQuery")
	}
}
