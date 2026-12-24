package mcp

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestUpstreamViews(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	put := func(a Adapter) {
		t.Helper()
		if err := g.Store().PutAdapter(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	put(Adapter{Name: "legacy-service", TenantID: "tenant-a", Enabled: true,
		Endpoint: "https://user:private-pass@upstream.example:9443/private-path?private-query#private-fragment",
		AuthMode: "bearer", AuthSecret: "private-token", Headers: map[string]string{"Authorization": "private-header"},
		Labels: map[string]string{"project": "private-label"}, DeniedUsers: []string{"blocked"}})
	key := scopeKey(t, g, "tenant-a", ScopeRegister)
	topology := scopeKey(t, g, "tenant-a", ScopeRegister, ScopeTopology)
	read := scopeKey(t, g, "tenant-a", ScopeRead)
	blocked := issueKey(t, g, KeySpec{TenantID: "tenant-a", UserID: "blocked", Scopes: []string{ScopeRegister}})
	other := scopeKey(t, g, "other", ScopeRegister)
	restricted := issueKey(t, g, KeySpec{TenantID: "tenant-a", Scopes: []string{ScopeRegister}, AllowedAdapters: []string{"another"}})
	unbound := issueKey(t, g, KeySpec{TenantID: "tenant-a", Scopes: []string{ScopeRegister}, Bindings: map[string]bool{"legacy-service": false}})

	get := func(path, secret string, want int) map[string]any {
		t.Helper()
		status, body, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/"+path, secret, "")
		if status != want {
			t.Fatalf("%s status=%d want %d", path, status, want)
		}
		for _, field := range []string{"private-", `"headers"`, `"auth_secret"`, `"labels"`, "user:"} {
			if strings.Contains(raw, field) {
				t.Fatalf("%s leaked %q", path, field)
			}
		}
		origin := strings.Contains(raw, "https://upstream.example:9443")
		if origin != (secret == topology && status == 200 && strings.HasPrefix(path, "connections") && body["count"] != float64(0)) {
			t.Fatalf("%s unexpected origin visibility", path)
		}
		return body
	}
	list := func(path, secret string, n int) []any {
		t.Helper()
		body := get(path, secret, 200)
		rows, ok := body[path].([]any)
		if !ok || len(rows) != n || body["count"] != float64(n) {
			t.Fatalf("%s want %d rows and matching count", path, n)
		}
		return rows
	}
	views := map[string]map[string]any{}
	for _, path := range []string{"providers", "connections", "credentials"} {
		row, ok := list(path, key, 1)[0].(map[string]any)
		id, _ := row["id"].(string)
		if !ok || id == "" || strings.Contains(id, "legacy-service") {
			t.Fatalf("%s expected opaque id", path)
		}
		views[path] = row
		detail := path + "/" + id
		if !reflect.DeepEqual(get(detail, topology, 200), list(path, topology, 1)[0]) {
			t.Fatalf("%s topology detail mismatch", path)
		}
		if !reflect.DeepEqual(get(detail, key, 200), row) {
			t.Fatalf("%s detail differs from list", path)
		}
		for _, route := range []string{path, detail} {
			for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
				want := 405
				if route == path && method == "POST" || route == detail && (method == "PUT" || method == "DELETE") {
					want = 403
				}
				if status, _, _ := keyReq(t, srv.URL, method, "/mcp/control/"+route, key, "{}"); status != want {
					t.Fatalf("%s %s status=%d", method, route, status)
				}
			}
			if get(route, read, 403)["required_scope"] != ScopeRegister {
				t.Fatalf("%s scope", route)
			}
		}
		for _, denied := range []string{blocked, other, restricted, unbound} {
			list(path, denied, 0)
			get(detail, denied, 404)
		}
	}
	provider, connection, credential := views["providers"], views["connections"], views["credentials"]
	if provider["name"] != "legacy-service" || connection["credential_id"] != credential["id"] || credential["auth_mode"] != AuthModeBearer {
		t.Fatal("incorrect legacy mapping")
	}
	if connection["provider_id"] != provider["id"] || credential["provider_id"] != provider["id"] || credential["connection_id"] != connection["id"] {
		t.Fatal("broken upstream references")
	}
	put(Adapter{Name: "anonymous", TenantID: "tenant-a", Enabled: true, Endpoint: "https://upstream.example:9443", AuthMode: "none"})
	list("providers", key, 2)
	list("connections", key, 2)
	list("credentials", key, 1)
}
