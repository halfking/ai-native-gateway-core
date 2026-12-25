package admin

import (
	"context"
	"github.com/kaixuan/llm-gateway-go/mcp"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReportScopeRefusesInvalidRequests(t *testing.T) {
	h := &Handler{}
	for _, tc := range []struct {
		role, query string
		status      int
	}{
		{"", "scope=all", 403}, {"user", "scope=tenant&tenant_id=t", 403},
		{"tenant_admin", "scope=all", 403}, {"org_admin", "scope=tenant&tenant_id=t", 403},
		{"tenant_admin", "scope=tenant&tenant_id=other", 403},
		{"super_admin", "scope=tenant", 400}, {"super_admin", "scope=org&org_id=0", 400},
		{"super_admin", "scope=user&user_id=no", 400}, {"super_admin", "scope=bad", 400},
		{"super_admin", "scope=all&tenant_id=t", 400},
	} {
		req := httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
		if tc.role != "" {
			req = SetAuthContext(req, &AuthContext{Role: tc.role, TenantID: "t"})
		}
		w := httptest.NewRecorder()
		if _, ok := h.resolveReportScope(w, req, true); ok || w.Code != tc.status {
			t.Errorf("%s / %s: %d %s", tc.role, tc.query, w.Code, w.Body.String())
		}
	}
}

func TestScopeServiceBlockInheritance(t *testing.T) {
	s := reportScope{Scope: "user", Tenant: "acme", OrgID: 2, UserID: 7}
	if s.subjectKey() != "7" {
		t.Fatal(s)
	}
	if s.canManageAccess(&AuthContext{Role: "org_admin"}) || !s.canManageAccess(&AuthContext{Role: "tenant_admin", TenantID: "acme"}) {
		t.Error("wrong user write authority")
	}
	if s.canManageAccess(&AuthContext{Role: "tenant_admin", TenantID: "other"}) {
		t.Error("wrong tenant")
	}
	s.Scope = "tenant"
	if s.canManageAccess(&AuthContext{Role: "tenant_admin", TenantID: "acme"}) {
		t.Error("tenant may not bypass the operator")
	}
	if !s.canManageAccess(&AuthContext{Role: "super_admin"}) {
		t.Error("operator blocked")
	}
}

func TestScopedMCPCredentialGrants(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		read, exec bool
	}{{"", false, false}, {"admin", false, false}, {"read", true, false}, {"execute", true, true}} {
		c := &mcp.SharedCredential{ID: "99", Scopes: []string{mcp.ScopeAdmin, mcp.ScopeExecute}}
		applyMCPAccess(c, scopedMCPAccess{UserID: 5, OrgID: 42, Mode: tc.mode, Blocks: []string{"a"}})
		id := &mcp.Identity{Scopes: c.Scopes}
		if id.HasScope(mcp.ScopeRead) != tc.read || id.HasScope(mcp.ScopeExecute) != tc.exec || id.HasScope(mcp.ScopeAdmin) || c.OrgID != "42" || c.SubjectUserID != 5 || len(c.BlockedServices) != 1 {
			t.Fatalf("%s: %+v", tc.mode, c)
		}
	}
	if err := (&Handler{}).resolveMCPAccess(context.Background(), &mcp.SharedCredential{}); err == nil {
		t.Fatal("empty credential accepted")
	}
}
