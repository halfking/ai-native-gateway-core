package mcp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestControlAnalysisIsTenantScopedAndFilterable(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	g.audit.Record(AuditEvent{At: base, Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", UserID: "alice", ApplicationCode: "codex", ClientProfile: "research", Work: "retrieve", Capability: "memory", Adapter: "memora", Tool: "search", Sensitivity: SensitivityRead, LatencyMS: 12})
	g.audit.Record(AuditEvent{At: base.Add(time.Second), Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-b", UserID: "bob", Adapter: "secret", Tool: "foreign", LatencyMS: 90})
	secret := scopeKey(t, g, "tenant-a", ScopeAnalyze)

	status, body, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/analysis?user_id=alice&application_code=codex", secret, "")
	if status != http.StatusOK {
		t.Fatalf("analysis status=%d body=%s", status, raw)
	}
	if body["calls"] != float64(1) || body["matched_events"] != float64(1) {
		t.Fatalf("analysis totals=%v, want one tenant-scoped event", body)
	}
	if strings.Contains(raw, "foreign") || strings.Contains(raw, "tenant-b") {
		t.Fatalf("business analysis leaked foreign tenant data: %s", raw)
	}
}

func TestControlAnalysisAdminCanSelectTenant(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", Tool: "own"})
	g.audit.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-b", Tool: "foreign"})
	status, body, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/analysis?tenant=tenant-b", "")
	if status != http.StatusOK || body["calls"] != float64(1) || strings.Contains(raw, `"key":"own"`) {
		t.Fatalf("admin tenant analysis status=%d body=%s", status, raw)
	}
}

func TestControlAnalysisRejectsInvalidWindowAndSensitivity(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	for _, query := range []string{"?since=bad", "?until=bad", "?sensitivity=secret", "?since=2026-12-23T00:00:00Z&until=2026-12-22T00:00:00Z"} {
		status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/analysis"+query, "")
		if status != http.StatusBadRequest {
			t.Fatalf("query %s status=%d body=%s", query, status, raw)
		}
	}
}

func TestControlAnalysisUsesAuditTenantForBusinessKeyEvenWithQuery(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", Tool: "a"})
	g.audit.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-b", Tool: "b"})
	secret := scopeKey(t, g, "tenant-a", ScopeAnalyze)
	status, _, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/analysis?tenant=tenant-b", secret, "")
	if status != http.StatusForbidden {
		t.Fatalf("cross-tenant query status=%d body=%s", status, raw)
	}
}

func TestControlRegistryViewsAreTenantAndTopologyScoped(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	if err := g.store.PutAdapter(context.Background(), Adapter{Name: "memora", TenantID: "tenant-a", Endpoint: "https://memora.internal/mcp", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	g.registrySync = &RegistrySyncer{cfg: RegistrySyncConfig{Enabled: true}, lastError: "GET https://registry.internal/api?token=secret: connection refused", entries: []RegistryEntryView{
		{ID: "a", Name: "memora", AdapterName: "memora", TenantID: "tenant-a", Endpoint: "https://memora.internal/mcp"},
		{ID: "b", Name: "other", AdapterName: "other", TenantID: "tenant-b", Endpoint: "https://other.internal/mcp"},
	}}
	secret := scopeKey(t, g, "tenant-a", ScopeAnalyze)
	status, _, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/registry/status", secret, "")
	if status != http.StatusOK || strings.Contains(raw, "other.internal") || strings.Contains(raw, "tenant-b") || strings.Contains(raw, "memora.internal") {
		t.Fatalf("registry status leaked cross-tenant/topology data: status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, "registry.internal") || strings.Contains(raw, "token=secret") || strings.Contains(raw, "connection refused") {
		t.Fatalf("registry status leaked internal sync error: %s", raw)
	}
}

func TestControlRejectsInvalidAdapterPolicy(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	for _, body := range []string{
		`{"name":"bad-visibility","endpoint":"https://example.test","visibility":"secret"}`,
		`{"name":"bad-sensitivity","endpoint":"https://example.test","sensitivity":"secret"}`,
	} {
		status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters", body)
		if status != http.StatusBadRequest {
			t.Fatalf("invalid adapter policy status=%d body=%s", status, raw)
		}
	}
}
