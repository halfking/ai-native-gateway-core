package mcp

import (
	"context"
	"testing"
)

func TestUpstreamViewsGrouping(t *testing.T) {
	g, s := newTestGateway(t, nil)
	for _, a := range []Adapter{
		{Name: "a", TenantID: "t", ProviderName: "group", Enabled: true},
		{Name: "b", TenantID: "t", ProviderName: "group"},
		{Name: "b", ProviderName: "group"},
		{Name: "hidden", TenantID: "t", ProviderName: "group", DeniedTenants: []string{"t"}},
	} {
		if err := g.store.PutAdapter(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	key := scopeKey(t, g, "t", ScopeRegister)
	code, data, raw := keyReq(t, s.URL, "GET", "/mcp/control/providers", key, "")
	if code != 200 || data["count"] != float64(2) {
		t.Fatal(code, raw)
	}
	for _, row := range data["providers"].([]any) {
		p := row.(map[string]any)
		want := 1
		if p["tenant_id"] == "t" {
			want = 2
		}
		if p["connection_count"] != float64(want) {
			t.Fatal(raw)
		}
	}
}

func TestUpstreamLegacyUpdateKeepsProvider(t *testing.T) {
	g, s := newTestGateway(t, nil)
	ctx := context.Background()
	if err := g.store.PutAdapter(ctx, Adapter{Name: "a", TenantID: "t", ProviderName: "group", AuthMode: AuthModeAPIKey, AuthSecret: "old"}); err != nil {
		t.Fatal(err)
	}
	key := scopeKey(t, g, "t", ScopeManage)
	status, _, _ := keyReq(t, s.URL, "PUT", "/mcp/control/adapters/a", key, `{"enabled":true,"auth_mode":"apikey"}`)
	a, err := g.store.GetAdapter(ctx, "t", "a")
	if status != 200 || err != nil || a == nil || !a.Enabled || a.ProviderName != "group" || a.AuthSecret != "old" {
		t.Fatalf("legacy update lost adapter settings, status=%d err=%v", status, err)
	}
}
