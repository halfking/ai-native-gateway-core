package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServiceACLRejectListsAndExplicitAllows(t *testing.T) {
	adapter := &Adapter{
		Name:           "private-service",
		TenantID:       "tenant-a",
		Visibility:     VisibilityPublic,
		AllowedUsers:   []string{"user-allowed"},
		AllowedOrgs:    []string{"org-allowed"},
		AllowedTenants: []string{"tenant-a"},
		DeniedUsers:    []string{"user-denied"},
		DeniedOrgs:     []string{"org-denied"},
		DeniedTenants:  []string{"tenant-denied"},
	}

	cases := []struct {
		name string
		id   *Identity
		want bool
	}{
		{name: "matching user is allowed", id: &Identity{TenantID: "tenant-a", UserID: "user-allowed", OrgID: "org-allowed"}, want: true},
		{name: "denied user wins", id: &Identity{TenantID: "tenant-a", UserID: "user-denied", OrgID: "org-allowed"}, want: false},
		{name: "denied org wins", id: &Identity{TenantID: "tenant-a", UserID: "user-allowed", OrgID: "org-denied"}, want: false},
		{name: "denied tenant wins", id: &Identity{TenantID: "tenant-denied", UserID: "user-allowed", OrgID: "org-allowed"}, want: false},
		{name: "tenant isolation wins", id: &Identity{TenantID: "tenant-b", UserID: "user-allowed", OrgID: "org-allowed"}, want: false},
		{name: "unlisted user is denied", id: &Identity{TenantID: "tenant-a", UserID: "other-user", OrgID: "org-allowed"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := serviceVisible(adapter, tc.id); got != tc.want {
				t.Fatalf("serviceVisible(%+v)=%v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestPrivateSharedServiceCanUseExplicitAllowList(t *testing.T) {
	adapter := &Adapter{
		Name: "shared-private", Visibility: VisibilityPrivate, AllowedUsers: []string{"alice"},
	}
	if !serviceVisible(adapter, &Identity{TenantID: "tenant-a", UserID: "alice"}) {
		t.Fatal("explicitly allowed user cannot see private shared service")
	}
	if serviceVisible(adapter, &Identity{TenantID: "tenant-a", UserID: "bob"}) {
		t.Fatal("unlisted user can see private shared service")
	}
}

func TestTeamServiceHonorsExplicitUserAndTenantAllows(t *testing.T) {
	adapter := &Adapter{Name: "team-service", Visibility: VisibilityTeam, AllowedUsers: []string{"alice"}}
	if !serviceVisible(adapter, &Identity{TenantID: "tenant-a", UserID: "alice", OrgID: "org-a"}) {
		t.Fatal("explicitly allowed team user cannot see service")
	}
	if serviceVisible(adapter, &Identity{TenantID: "tenant-a", UserID: "bob", OrgID: "org-a"}) {
		t.Fatal("unlisted team user can see service")
	}

	adapter.AllowedUsers = nil
	adapter.AllowedTenants = []string{"tenant-a"}
	if !serviceVisible(adapter, &Identity{TenantID: "tenant-a", UserID: "bob", OrgID: "org-b"}) {
		t.Fatal("explicitly allowed team tenant cannot see service")
	}
}

func TestAdapterForToolPreservesSharedAndTenantOwnership(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	ctx := context.Background()
	if err := g.store.PutAdapter(ctx, Adapter{Name: "same", Endpoint: "https://shared.test", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := g.store.PutAdapter(ctx, Adapter{Name: "same", TenantID: "tenant-a", Endpoint: "https://tenant.test", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	shared, err := g.adapterForTool(ctx, "tenant-a", Tool{Name: "shared__x", Adapter: "same"})
	if err != nil || shared == nil || shared.TenantID != "" {
		t.Fatalf("shared tool resolved to %#v, err=%v", shared, err)
	}
	owned, err := g.adapterForTool(ctx, "tenant-a", Tool{Name: "owned__x", Adapter: "same", TenantID: "tenant-a"})
	if err != nil || owned == nil || owned.TenantID != "tenant-a" {
		t.Fatalf("tenant tool resolved to %#v, err=%v", owned, err)
	}
}

func TestServiceACLHidesToolsAndRejectsCalls(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	ctx := context.Background()
	adapter, err := g.Store().GetAdapter(ctx, "default", "memora")
	if err != nil || adapter == nil {
		t.Fatalf("get adapter: %v %v", err, adapter)
	}
	adapter.Visibility = VisibilityPrivate
	adapter.DeniedUsers = []string{"blocked-user"}
	adapter.Sensitivity = SensitivityRead
	if err := g.Store().PutAdapter(ctx, *adapter); err != nil {
		t.Fatalf("update adapter: %v", err)
	}

	blocked := issueKey(t, g, KeySpec{TenantID: "default", UserID: "blocked-user", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", blocked, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d body=%v", status, body)
	}
	if tools, _ := rpcResult(t, body)["tools"].([]any); len(tools) != 0 {
		t.Fatalf("service tool leaked to denied user: %v", tools)
	}

	status, body = rpcCall(t, srv, "/mcp", blocked, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "memora__search_memory", "arguments": map[string]any{}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("tools/call status=%d body=%v, want 403", status, body)
	}
	if up.lastBody != nil {
		t.Fatalf("denied service call reached upstream: %v", up.lastBody)
	}
	events := g.Audit().Query(AuditFilter{Kind: AuditKindAuthz})
	var found bool
	for _, event := range events {
		if event.Reason == "service_visibility" {
			found = true
			if event.Adapter != "memora" || event.Sensitivity != SensitivityRead {
				t.Fatalf("service visibility audit = %#v", event)
			}
		}
	}
	if !found {
		t.Fatalf("service visibility audit missing: %#v", events)
	}
}

func TestServiceACLFiltersResourceForwarding(t *testing.T) {
	up := newFakeUpstream(t, nil)
	g, srv := newTestGateway(t, up)
	ctx := context.Background()
	adapter, err := g.Store().GetAdapter(ctx, "default", "memora")
	if err != nil || adapter == nil {
		t.Fatalf("get adapter: %v %v", err, adapter)
	}
	adapter.DeniedUsers = []string{"blocked-user"}
	if err := g.Store().PutAdapter(ctx, *adapter); err != nil {
		t.Fatalf("update adapter: %v", err)
	}
	blocked := issueKey(t, g, KeySpec{TenantID: "default", UserID: "blocked-user", Scopes: []string{ScopeRead}})
	status, body := rpcCall(t, srv, "/mcp", blocked, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "resources/list",
	})
	if status != http.StatusOK {
		t.Fatalf("resources/list status=%d body=%v", status, body)
	}
	if up.lastBody != nil {
		t.Fatalf("denied service resource forwarding reached upstream: %v", up.lastBody)
	}
}

func TestServiceCatalogIsFilteredAndRedacted(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	ctx := context.Background()
	if err := g.Store().PutAdapter(ctx, Adapter{
		Name:         "catalog-service",
		TenantID:     "tenant-a",
		Endpoint:     "https://upstream.internal/mcp",
		AuthSecret:   "super-secret-token",
		Enabled:      true,
		Description:  "Searches the knowledge base",
		Instructions: "Use for grounded answers",
		UseCases:     []string{"grounded-answering", "research"},
		Tags:         []string{"knowledge", "search"},
		Work:         []string{"research", "summarize"},
		Visibility:   VisibilityPublic,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}); err != nil {
		t.Fatalf("put catalog adapter: %v", err)
	}

	secret := issueKey(t, g, KeySpec{TenantID: "tenant-a", Scopes: []string{ScopeAnalyze}})
	status, _, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/catalog", secret, "")
	if status != http.StatusOK {
		t.Fatalf("catalog status=%d body=%s", status, raw)
	}
	for _, forbidden := range []string{"upstream.internal", "super-secret-token", "auth_secret", "endpoint"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("catalog leaked %q: %s", forbidden, raw)
		}
	}
	for _, expected := range []string{"catalog-service", "Searches the knowledge base", "Use for grounded answers", "grounded-answering", "knowledge", "research"} {
		if !strings.Contains(raw, expected) {
			t.Fatalf("catalog missing %q: %s", expected, raw)
		}
	}
	var decoded struct {
		Services []struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Tags        []string `json:"tags"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if len(decoded.Services) != 1 || decoded.Services[0].Name != "catalog-service" {
		t.Fatalf("unexpected catalog services: %+v", decoded.Services)
	}
}

func TestAdapterAgentMetadataIsJSONReadableWithoutSecret(t *testing.T) {
	a := Adapter{
		Name:         "agent-service",
		Endpoint:     "https://upstream.internal/mcp",
		AuthSecret:   "secret-value",
		Instructions: "Call search before synthesis",
		UseCases:     []string{"research"},
		Tags:         []string{"search"},
		Work:         []string{"answering"},
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("marshal adapter: %v", err)
	}
	text := string(raw)
	for _, expected := range []string{"instructions", "use_cases", "tags", "work"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("adapter JSON missing %q: %s", expected, text)
		}
	}
	if strings.Contains(text, "secret-value") || strings.Contains(text, "auth_secret") {
		t.Fatalf("adapter JSON leaked secret: %s", text)
	}
}

func TestSafeEndpointDropsURLCredentialsAndQuery(t *testing.T) {
	if got := safeEndpoint("https://user:pass@upstream.internal/mcp?api_key=secret"); got != "https://upstream.internal/mcp" {
		t.Fatalf("safe endpoint = %q", got)
	}
	if got := safeEndpoint("not a URL"); got != "" {
		t.Fatalf("invalid endpoint = %q", got)
	}
}
