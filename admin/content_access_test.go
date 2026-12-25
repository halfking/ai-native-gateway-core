package admin

// T-04（2026-12-25）判据：ops_readonly 角色 + 正文查看分权 + 查看审计。
//
// 验收口径（03 §四 T-04 / Q4-a / Q4-c「问卷超时自动选中推荐项，非 owner 显式确认」）：
//   - ops_readonly 调正文接口全 403；
//   - Bank Profile 下仅 content_auditor 可看正文（super_admin 无该角色亦 403）；
//   - 内容审计员查正文须带事由头 + 同步写审计；审计写失败 ⇒ 503 拒绝（fail-closed）；
//   - default 画像 + 既有角色行为不变；
//   - 只读角色禁写方法（仅改密/登出例外）。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type capturedExec struct {
	calls int
	sql   string
	args  []any
	err   error
}

func (c *capturedExec) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.calls++
	c.sql = sql
	c.args = append([]any(nil), args...)
	if c.err != nil {
		return pgconn.CommandTag{}, c.err
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func clearBankEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
}

func jsonErrCode(t *testing.T, rr *httptest.ResponseRecorder) int {
	t.Helper()
	return rr.Code
}

func TestContentEndpointAction(t *testing.T) {
	cases := []struct {
		name   string
		method string
		target string
		want   string
	}{
		// ── 正文族（必须命中）──
		{"request-detail", http.MethodGet, "/api/admin/request-detail/req-1", "request_detail"},
		{"sessions list", http.MethodGet, "/api/admin/sessions", "session_content"},
		{"session meta detail", http.MethodGet, "/api/admin/sessions/sess-1", "session_content"},
		{"session turns list", http.MethodGet, "/api/admin/sessions/sess-1/turns", "session_content"},
		{"session turns bodies", http.MethodGet, "/api/admin/sessions/sess-1/turns/bodies", "session_content"},
		{"session turn detail", http.MethodGet, "/api/admin/sessions/sess-1/turns/3", "session_content"},
		{"session sanitize matches", http.MethodGet, "/api/admin/sessions/sess-1/sanitize-matches", "session_content"},
		{"session detail v2", http.MethodGet, "/api/admin/sessions/detail?session_id=sess-1", "session_content"},
		{"session compare", http.MethodGet, "/api/admin/session-compare?session_id=sess-1", "session_compare"},
		{"session export", http.MethodGet, "/api/admin/session-export?id=sess-1", "session_export"},
		{"session export pack", http.MethodGet, "/api/admin/session-export/pack?id=pack-1", "session_export"},
		{"session audit list", http.MethodGet, "/api/admin/session-audit", "session_audit"},
		{"session audit get", http.MethodGet, "/api/admin/session-audit/12", "session_audit"},
		{"session audit export", http.MethodGet, "/api/admin/session-audit/export", "session_audit"},
		{"session clusters list", http.MethodGet, "/api/admin/session-clusters", "session_clusters"},
		{"session clusters detail", http.MethodGet, "/api/admin/session-clusters/c1", "session_clusters"},
		{"session analytics list", http.MethodGet, "/api/admin/session-analytics", "session_analytics"},
		{"session analytics detail", http.MethodGet, "/api/admin/session-analytics/sess-1", "session_analytics"},
		{"session analytics export", http.MethodGet, "/api/admin/session-analytics/sess-1/export", "session_analytics"},
		{"session analytics panorama", http.MethodGet, "/api/admin/session-analytics/sess-1/panorama", "session_analytics"},
		{"session analytics top-sessions", http.MethodGet, "/api/admin/session-analytics/top-sessions", "session_analytics"},
		{"turns list", http.MethodGet, "/api/admin/turns", "turns_digest"},
		{"turns sessions", http.MethodGet, "/api/admin/turns/sessions", "turns_digest"},
		{"probe lane requests", http.MethodGet, "/api/admin/probe/lane/requests", "probe_lane"},
		{"probe lane live", http.MethodGet, "/api/admin/probe/lane/live", "probe_lane"},
		{"pi-analysis results", http.MethodGet, "/api/admin/pi-analysis/results", "pi_analysis_evidence"},
		{"pi-analysis evidence", http.MethodGet, "/api/admin/pi-analysis/results/1/evidence", "pi_analysis_evidence"},
		{"pi-analysis queue", http.MethodGet, "/api/admin/pi-analysis/queue?status=pending", "pi_analysis_queue"},
		{"pi-analysis queue item", http.MethodGet, "/api/admin/pi-analysis/queue/1", "pi_analysis_queue"},
		{"pi-analysis queue evidence", http.MethodGet, "/api/admin/pi-analysis/queue/1/evidence", "pi_analysis_queue"},
		{"annotation first-turn samples", http.MethodGet, "/api/admin/annotations/first-turn-samples?page=1", "annotation_first_turn"},
		{"prompt-injection detections", http.MethodGet, "/api/admin/prompt-injection/detections?page=1", "pi_detection_evidence"},
		{"session approvals list", http.MethodGet, "/api/admin/session-approvals?status=pending", "session_approval_evidence"},
		{"session approval detail", http.MethodGet, "/api/admin/session-approvals/apr-1", "session_approval_evidence"},
		{"sanitize blocked reviews", http.MethodGet, "/api/admin/sanitize-rules/blocked-reviews", "sanitize_block_review"},
		{"session management list", http.MethodGet, "/api/sessions/list", "session_management"},
		{"session management detail", http.MethodGet, "/api/sessions/detail/sk-1", "session_management"},
		{"logs list root", http.MethodGet, "/api/logs", "request_log_list"},
		{"logs list slash", http.MethodGet, "/api/logs/", "request_log_list"},
		{"request log detail", http.MethodGet, "/api/logs/req-1", "request_log_detail"},
		{"system session messages", http.MethodGet, "/api/system/session-messages/task-1", "session_messages"},
		{"system memora-sessions", http.MethodGet, "/api/system/memora-sessions", "session_messages"},
		{"system memora-context", http.MethodGet, "/api/system/memora-context/task-1", "session_messages"},
		{"system memora-query", http.MethodGet, "/api/system/memora-query/q-1", "session_messages"},
		{"no-topic messages", http.MethodGet, "/api/system/no-topic-session/prefix-1/messages", "no_topic_session_messages"},
		{"attachment download", http.MethodGet, "/api/attachments/req-1/file-1", "attachment_download"},

		// ── 元数据面（不得命中）──
		{"request-detail omit_body=1", http.MethodGet, "/api/admin/request-detail/req-1?omit_body=1", ""},
		{"request-detail omit_body=true", http.MethodGet, "/api/admin/request-detail/req-1?omit_body=true", ""},
		{"session audit stats", http.MethodGet, "/api/admin/session-audit/stats", ""},
		{"session analytics stats", http.MethodGet, "/api/admin/session-analytics/stats", ""},
		{"session analytics model-breakdown", http.MethodGet, "/api/admin/session-analytics/model-breakdown", ""},
		{"session analytics session-shape", http.MethodGet, "/api/admin/session-analytics/session-shape", ""},
		{"session analytics health-distribution", http.MethodGet, "/api/admin/session-analytics/health-distribution", ""},
		{"session analytics filter-options", http.MethodGet, "/api/admin/session-analytics/filter-options", ""},
		{"session analytics activity", http.MethodGet, "/api/admin/session-analytics/activity", ""},
		{"session analytics cost-trend", http.MethodGet, "/api/admin/session-analytics/cost-trend", ""},
		{"session analytics latency-trend", http.MethodGet, "/api/admin/session-analytics/latency-trend", ""},
		{"session analytics health-trend", http.MethodGet, "/api/admin/session-analytics/health-trend", ""},
		{"session analytics clients", http.MethodGet, "/api/admin/session-analytics/clients", ""},
		{"session analytics client detail", http.MethodGet, "/api/admin/session-analytics/clients/c1", ""},
		{"session analytics tasks", http.MethodGet, "/api/admin/session-analytics/tasks", ""},
		{"session analytics task detail", http.MethodGet, "/api/admin/session-analytics/tasks/t1", ""},
		{"session analytics users", http.MethodGet, "/api/admin/session-analytics/users", ""},
		{"session analytics user detail", http.MethodGet, "/api/admin/session-analytics/users/u1", ""},
		{"session analytics usage matrix", http.MethodGet, "/api/admin/session-analytics/users/usage-matrix", ""},
		{"session analytics v2 ranking", http.MethodGet, "/api/admin/session-analytics/v2/model-ranking", ""},
		{"session analytics v2 user profile", http.MethodGet, "/api/admin/session-analytics/v2/users/alice", ""},
		{"session analytics v2 filter-options", http.MethodGet, "/api/admin/session-analytics/v2/filter-options", ""},
		{"probe lane stats", http.MethodGet, "/api/admin/probe/lane/stats", ""},
		{"pi-analysis stats", http.MethodGet, "/api/admin/pi-analysis/stats", ""},
		{"annotations samples", http.MethodGet, "/api/admin/annotations/samples?page=1", ""},
		{"annotations stats", http.MethodGet, "/api/admin/annotations/stats", ""},
		{"prompt-injection stats", http.MethodGet, "/api/admin/prompt-injection/stats", ""},
		{"logs top-models", http.MethodGet, "/api/logs/top-models", ""},
		{"logs top-problems", http.MethodGet, "/api/logs/top-problems", ""},
		{"logs omit_body", http.MethodGet, "/api/logs/req-1?omit_body=1", ""},
		{"logs attachments", http.MethodGet, "/api/logs/req-1/attachments", ""},
		{"no-topic extraction status", http.MethodGet, "/api/system/no-topic-session/p/extraction-status", ""},
		{"session crosstalk", http.MethodGet, "/api/admin/session-crosstalk", ""},
		{"dashboard metrics", http.MethodGet, "/api/admin/dashboard/overview", ""},
		{"unrelated api", http.MethodGet, "/api/users", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			if got := contentEndpointAction(req); got != tc.want {
				t.Fatalf("contentEndpointAction(%s) = %q, want %q", tc.target, got, tc.want)
			}
		})
	}
}

func TestEnforceContentAccess_OpsReadonlyDeniedOnEveryContentEndpoint(t *testing.T) {
	clearBankEnv(t)
	ops := &AuthContext{UserID: 7, TenantID: "default", Username: "ops", Role: RoleOpsReadonly}
	paths := []string{
		"/api/admin/request-detail/req-1",
		"/api/admin/sessions",
		"/api/admin/sessions/sess-1",
		"/api/admin/sessions/sess-1/turns",
		"/api/admin/sessions/sess-1/turns/bodies",
		"/api/admin/sessions/sess-1/turns/3",
		"/api/admin/sessions/sess-1/sanitize-matches",
		"/api/admin/sessions/detail?session_id=sess-1",
		"/api/admin/session-compare?session_id=sess-1",
		"/api/admin/session-export?id=sess-1",
		"/api/admin/session-export/pack?id=pack-1",
		"/api/admin/session-audit",
		"/api/admin/session-audit/12",
		"/api/admin/session-clusters",
		"/api/admin/session-analytics",
		"/api/admin/session-analytics/sess-1",
		"/api/admin/session-analytics/sess-1/export",
		"/api/admin/turns",
		"/api/admin/probe/lane/requests",
		"/api/admin/pi-analysis/results/1/evidence",
		"/api/admin/pi-analysis/queue",
		"/api/admin/pi-analysis/queue/1",
		"/api/admin/pi-analysis/queue/1/evidence",
		"/api/admin/annotations/first-turn-samples?page=1",
		"/api/admin/prompt-injection/detections?page=1",
		"/api/admin/session-approvals?status=pending",
		"/api/admin/session-approvals/apr-1",
		"/api/admin/sanitize-rules/blocked-reviews",
		"/api/sessions/list",
		"/api/sessions/detail/sk-1",
		"/api/logs",
		"/api/logs/req-1",
		"/api/system/session-messages/task-1",
		"/api/system/memora-context/task-1",
		"/api/system/memora-query/q-1",
		"/api/system/no-topic-session/p/messages",
		"/api/attachments/req-1/file-1",
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			exec := &capturedExec{}
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rr := httptest.NewRecorder()
			if !enforceContentAccess(rr, req, ops, exec) {
				t.Fatalf("ops_readonly should be denied on %s", p)
			}
			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body=%s)", rr.Code, rr.Body.String())
			}
			if exec.calls != 0 {
				t.Fatalf("denied request must not write audit (calls=%d)", exec.calls)
			}
		})
	}
}

func TestEnforceContentAccess_OpsReadonlyMetadataAllowed(t *testing.T) {
	clearBankEnv(t)
	ops := &AuthContext{UserID: 7, TenantID: "default", Username: "ops", Role: RoleOpsReadonly}
	for _, p := range []string{
		"/api/admin/request-detail/req-1?omit_body=1",
		"/api/admin/session-analytics/stats",
		"/api/admin/session-audit/stats",
		"/api/admin/pi-analysis/stats",
		"/api/admin/annotations/stats",
		"/api/admin/prompt-injection/stats",
		"/api/admin/dashboard/overview",
		"/api/logs/top-problems",
		"/api/logs/req-1?omit_body=1",
	} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rr := httptest.NewRecorder()
		if enforceContentAccess(rr, req, ops, &capturedExec{}) {
			t.Fatalf("ops_readonly metadata request %s should pass content gate (code=%d)", p, rr.Code)
		}
	}
}

func TestEnforceContentAccess_DefaultProfileExistingRolesUnchanged(t *testing.T) {
	clearBankEnv(t)
	for _, auth := range []*AuthContext{
		{UserID: 1, TenantID: "default", Username: "admin", Role: RoleSuperAdmin},
		{UserID: 2, TenantID: "tenant-a", Username: "ta", Role: RoleTenantAdmin},
		{UserID: 3, TenantID: "default", Username: "legacy", Role: "admin_key"},
	} {
		t.Run(auth.Role, func(t *testing.T) {
			exec := &capturedExec{}
			req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
			rr := httptest.NewRecorder()
			if enforceContentAccess(rr, req, auth, exec) {
				t.Fatalf("default profile role %s must keep legacy access (code=%d)", auth.Role, rr.Code)
			}
			if exec.calls != 0 {
				t.Fatalf("legacy roles must not be forced to write audit (calls=%d)", exec.calls)
			}
		})
	}
}

func TestEnforceContentAccess_BankProfileRequiresContentAuditor(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	for _, auth := range []*AuthContext{
		{UserID: 1, TenantID: "default", Username: "admin", Role: RoleSuperAdmin},
		{UserID: 2, TenantID: "bank-a", Username: "ta", Role: RoleTenantAdmin},
		{UserID: 3, TenantID: "default", Username: "legacy", Role: "admin_key"},
	} {
		t.Run(auth.Role, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
			req.Header.Set(ContentAccessReasonHeader, "ticket-1")
			rr := httptest.NewRecorder()
			if !enforceContentAccess(rr, req, auth, &capturedExec{}) {
				t.Fatalf("bank profile: %s without content_auditor must be denied", auth.Role)
			}
			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rr.Code)
			}
		})
	}
}

func TestEnforceContentAccess_BankProfilePerTenant(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "bank-a")
	// bank-a 的 super_admin：Bank ⇒ 403。
	bankAuth := &AuthContext{UserID: 1, TenantID: "bank-a", Username: "admin", Role: RoleSuperAdmin}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
	rr := httptest.NewRecorder()
	if !enforceContentAccess(rr, req, bankAuth, &capturedExec{}) || rr.Code != http.StatusForbidden {
		t.Fatalf("bank tenant must be denied (code=%d)", rr.Code)
	}
	// 其它租户的 super_admin：default 画像 ⇒ 既有行为放行。
	otherAuth := &AuthContext{UserID: 2, TenantID: "tenant-other", Username: "admin2", Role: RoleSuperAdmin}
	rr2 := httptest.NewRecorder()
	if enforceContentAccess(rr2, req, otherAuth, &capturedExec{}) {
		t.Fatalf("non-bank tenant must keep legacy access (code=%d)", rr2.Code)
	}
}

func TestEnforceContentAccess_BankEnvParseErrorFailClosed(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "not-a-bool")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	auth := &AuthContext{UserID: 1, TenantID: "default", Username: "admin", Role: RoleSuperAdmin}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
	rr := httptest.NewRecorder()
	if !enforceContentAccess(rr, req, auth, &capturedExec{}) || rr.Code != http.StatusForbidden {
		t.Fatalf("invalid bank switch must fail-closed to Bank (code=%d body=%s)", rr.Code, rr.Body.String())
	}
}

func TestEnforceContentAccess_ContentAuditorNeedsReason(t *testing.T) {
	clearBankEnv(t)
	auditor := &AuthContext{UserID: 9, TenantID: "default", Username: "auditor", Role: RoleContentAuditor}
	cases := []struct {
		name   string
		reason string
	}{
		{"missing", ""},
		{"blank", "   "},
		{"too long", strings.Repeat("x", maxContentAccessReasonLen+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exec := &capturedExec{}
			req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
			if tc.reason != "" {
				req.Header.Set(ContentAccessReasonHeader, tc.reason)
			}
			rr := httptest.NewRecorder()
			if !enforceContentAccess(rr, req, auditor, exec) {
				t.Fatalf("content_auditor without valid reason must be denied")
			}
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rr.Code)
			}
			if exec.calls != 0 {
				t.Fatalf("rejected request must not write audit (calls=%d)", exec.calls)
			}
		})
	}
}

func TestEnforceContentAccess_ContentAuditorWritesAudit(t *testing.T) {
	clearBankEnv(t)
	auditor := &AuthContext{
		UserID:   9,
		TenantID: "bank-a",
		Username: "auditor",
		Role:     RoleContentAuditor,
		Roles:    []string{RoleContentAuditor},
	}
	exec := &capturedExec{}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-9?token=SUPERSECRET&omit_body=0", nil)
	req.Header.Set(ContentAccessReasonHeader, "工单 INC-2026-1 授权查看")
	rr := httptest.NewRecorder()
	if enforceContentAccess(rr, req, auditor, exec) {
		t.Fatalf("content_auditor with reason must pass the gate (code=%d body=%s)", rr.Code, rr.Body.String())
	}
	if exec.calls != 1 {
		t.Fatalf("audit exec calls = %d, want 1", exec.calls)
	}
	if exec.sql != contentAuditInsertSQL {
		t.Fatalf("audit SQL mismatch: %s", exec.sql)
	}
	if got := exec.args[0]; got != "auditor" {
		t.Fatalf("actor = %v", got)
	}
	if got := exec.args[1]; got != contentAccessAuditAction {
		t.Fatalf("action = %v", got)
	}
	if got := exec.args[2]; got != "request_detail" {
		t.Fatalf("target_type = %v", got)
	}
	payload, _ := exec.args[4].(string)
	for _, want := range []string{"request_detail", "工单 INC-2026-1 授权查看", "query_keys"} {
		if !strings.Contains(payload, want) {
			t.Fatalf("audit payload missing %q: %s", want, payload)
		}
	}
	if strings.Contains(payload, "SUPERSECRET") {
		t.Fatalf("audit payload must not contain query values (token leak): %s", payload)
	}
}

func TestEnforceContentAccess_AuditFailureDeniesFailClosed(t *testing.T) {
	clearBankEnv(t)
	auditor := &AuthContext{UserID: 9, TenantID: "bank-a", Username: "auditor", Role: RoleContentAuditor}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/sessions/sess-1/turns/bodies", nil)
	req.Header.Set(ContentAccessReasonHeader, "ticket-1")

	// ① 审计写失败 ⇒ 503。
	rr := httptest.NewRecorder()
	if !enforceContentAccess(rr, req, auditor, &capturedExec{err: errors.New("db down")}) {
		t.Fatal("audit write failure must deny access (fail-closed)")
	}
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr.Code)
	}

	// ② 审计 sink 未装配（nil）⇒ 503。
	rr2 := httptest.NewRecorder()
	if !enforceContentAccess(rr2, req, auditor, nil) {
		t.Fatal("missing audit sink must deny access (fail-closed)")
	}
	if rr2.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr2.Code)
	}
}

func TestEnforceReadOnlyRoleGate(t *testing.T) {
	cases := []struct {
		name   string
		auth   *AuthContext
		method string
		target string
		want   bool
	}{
		{"ops read allowed", &AuthContext{Role: RoleOpsReadonly}, http.MethodGet, "/api/admin/dashboard/overview", false},
		{"ops write denied", &AuthContext{Role: RoleOpsReadonly}, http.MethodPost, "/api/users", true},
		{"ops patch denied", &AuthContext{Role: RoleOpsReadonly}, http.MethodPatch, "/api/users/1", true},
		{"ops change-password allowed", &AuthContext{Role: RoleOpsReadonly}, http.MethodPut, "/api/auth/change-password", false},
		{"ops logout allowed", &AuthContext{Role: RoleOpsReadonly}, http.MethodPost, "/api/auth/logout", false},
		{"auditor write denied", &AuthContext{Role: RoleContentAuditor}, http.MethodPost, "/api/admin/sessions/sess-1/turns/bodies", true},
		{"super_admin write allowed", &AuthContext{Role: RoleSuperAdmin}, http.MethodPost, "/api/users", false},
		{"nil auth passthrough", nil, http.MethodPost, "/api/users", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			rr := httptest.NewRecorder()
			got := enforceReadOnlyRoleGate(rr, req, tc.auth)
			if got != tc.want {
				t.Fatalf("enforceReadOnlyRoleGate = %v, want %v (code=%d)", got, tc.want, rr.Code)
			}
			if tc.want && rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rr.Code)
			}
		})
	}
}

// 端到端（经 AdminMiddleware）：角色 JWT 必须能通过 identity.Verify，且闸门
// 在进入 handler 之前生效。
func TestAdminMiddleware_ContentGateEndToEnd(t *testing.T) {
	const secret = "test-secret"

	wrap := func(called *bool) http.HandlerFunc {
		return AdminMiddleware(func(w http.ResponseWriter, r *http.Request) {
			*called = true
			w.WriteHeader(http.StatusOK)
		}, nil, secret)
	}
	mint := func(t *testing.T, tenant, role string, roles []string) string {
		t.Helper()
		tok, _, err := SignTokenWithRoles(42, tenant, "alice", role, roles, secret, false)
		if err != nil {
			t.Fatalf("SignTokenWithRoles: %v", err)
		}
		return tok
	}

	t.Run("ops_readonly content endpoint 403", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleOpsReadonly, nil)
		called := false
		req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusForbidden || called {
			t.Fatalf("expected 403 without handler call, got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("ops_readonly write method 403", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleOpsReadonly, nil)
		called := false
		req := httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusForbidden || called {
			t.Fatalf("expected 403 without handler call, got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("ops_readonly metadata endpoint allowed", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleOpsReadonly, nil)
		called := false
		req := httptest.NewRequest(http.MethodGet, "/api/admin/session-analytics/stats", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusOK || !called {
			t.Fatalf("expected 200 handler call, got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("ops_readonly change-password allowed", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleOpsReadonly, nil)
		called := false
		req := httptest.NewRequest(http.MethodPut, "/api/auth/change-password", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusOK || !called {
			t.Fatalf("expected 200 handler call, got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("bank profile super_admin denied", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
		tok := mint(t, "default", RoleSuperAdmin, []string{RoleSuperAdmin})
		called := false
		req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set(ContentAccessReasonHeader, "ticket-1")
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusForbidden || called {
			t.Fatalf("expected 403 without handler call, got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("content_auditor missing reason 400", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleContentAuditor, nil)
		called := false
		req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusBadRequest || called {
			t.Fatalf("expected 400 without handler call, got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("content_auditor audit sink unavailable 503", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleContentAuditor, nil)
		called := false
		req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set(ContentAccessReasonHeader, "ticket-1")
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusServiceUnavailable || called {
			t.Fatalf("expected 503 without handler call (nil db fail-closed), got code=%d called=%v", rr.Code, called)
		}
	})

	t.Run("default profile super_admin unchanged", func(t *testing.T) {
		clearBankEnv(t)
		tok := mint(t, "default", RoleSuperAdmin, nil)
		called := false
		req := httptest.NewRequest(http.MethodGet, "/api/admin/request-detail/req-1", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		wrap(&called)(rr, req)
		if rr.Code != http.StatusOK || !called {
			t.Fatalf("expected 200 handler call, got code=%d called=%v", rr.Code, called)
		}
	})
}

// 角色闭集扩展的纯口径（T-04）。
func TestT04RoleGrants(t *testing.T) {
	// ① 新角色仅 super_admin 可授。
	if err := ValidateRoleGrant(RoleSuperAdmin, RoleContentAuditor); err != nil {
		t.Fatalf("super_admin should grant content_auditor: %v", err)
	}
	if err := ValidateRoleGrant(RoleSuperAdmin, RoleOpsReadonly); err != nil {
		t.Fatalf("super_admin should grant ops_readonly: %v", err)
	}
	for _, tc := range []struct{ actor, target string }{
		{RoleTenantAdmin, RoleContentAuditor},
		{RoleTenantAdmin, RoleOpsReadonly},
		{RoleOrgAdmin, RoleOpsReadonly},
		{RoleOrgAdmin, RoleContentAuditor},
	} {
		err := ValidateRoleGrant(tc.actor, tc.target)
		if err == nil || !strings.Contains(err.Error(), "can only be granted by super_admin") {
			t.Fatalf("%s→%s: want super_admin-only error, got %v", tc.actor, tc.target, err)
		}
	}
	// 非链角色自己不能授予任何角色。
	if err := ValidateRoleGrant(RoleContentAuditor, RoleUser); err == nil || !strings.Contains(err.Error(), "not on the grant chain") {
		t.Fatalf("content_auditor must not be on the grant chain: %v", err)
	}

	// ② 新角色可落在任意租户（super_admin 仍限 default）。
	for _, role := range []string{RoleContentAuditor, RoleOpsReadonly} {
		for _, tenant := range []string{"default", "bank-a"} {
			if err := ValidateAssignableRole(role, tenant); err != nil {
				t.Fatalf("role %s should be assignable in %s: %v", role, tenant, err)
			}
		}
	}

	// ③ 账号操作：super_admin 可操作；tenant_admin/org_admin 不得操作新角色账号。
	if err := ValidateActorOverTarget(RoleSuperAdmin, RoleContentAuditor); err != nil {
		t.Fatalf("super_admin should manage content_auditor: %v", err)
	}
	if err := ValidateActorOverTarget(RoleSuperAdmin, RoleOpsReadonly); err != nil {
		t.Fatalf("super_admin should manage ops_readonly: %v", err)
	}
	for _, tc := range []struct{ actor, target string }{
		{RoleTenantAdmin, RoleContentAuditor},
		{RoleTenantAdmin, RoleOpsReadonly},
		{RoleOrgAdmin, RoleOpsReadonly},
	} {
		err := ValidateActorOverTarget(tc.actor, tc.target)
		if err == nil || !strings.Contains(err.Error(), "managed by super_admin") {
			t.Fatalf("%s over %s: want managed-by-super_admin error, got %v", tc.actor, tc.target, err)
		}
	}

	// ④ 新角色不进入 EffectiveTopRole（不改变管理链口径）。
	if top := (&AuthContext{Role: RoleOpsReadonly}).EffectiveTopRole(); top != "" {
		t.Fatalf("ops_readonly EffectiveTopRole = %q, want empty", top)
	}
	if top := (&AuthContext{Roles: []string{RoleContentAuditor}}).EffectiveTopRole(); top != "" {
		t.Fatalf("content_auditor EffectiveTopRole = %q, want empty", top)
	}
	if top := (&AuthContext{Roles: []string{RoleSuperAdmin, RoleContentAuditor}}).EffectiveTopRole(); top != RoleSuperAdmin {
		t.Fatalf("super_admin content_auditor EffectiveTopRole = %q, want super_admin", top)
	}
}
