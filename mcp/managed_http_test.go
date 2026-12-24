package mcp

import (
	"fmt"
	"strings"
	"testing"
)

func TestManagedHTTP(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	manage := scopeKey(t, g, "tenant-a", ScopeManage)
	read := scopeKey(t, g, "tenant-a", ScopeRegister)
	other := scopeKey(t, g, "tenant-b", ScopeRegister, ScopeManage)
	restricted := issueKey(t, g, KeySpec{TenantID: "tenant-a", Name: "restricted", Scopes: []string{ScopeManage, ScopeRegister}, AllowedAdapters: []string{"first"}})

	call := func(key, method, path, body string, want int) map[string]any {
		t.Helper()
		status, row, raw := keyReq(t, srv.URL, method, "/mcp/control/"+path, key, body)
		if strings.Contains(raw, "secret-before") || strings.Contains(raw, "secret-after") {
			t.Fatalf("%s %s exposed a secret", method, path)
		}
		if status != want {
			t.Fatalf("%s %s returned %d, want %d (%s)", method, path, status, want, raw)
		}
		return row
	}

	create := func(resource, body string) string {
		t.Helper()
		call(read, "POST", resource, body, 403)
		call(restricted, "POST", resource, body, 403)
		row := call(manage, "POST", resource, body, 201)
		id, _ := row["id"].(string)
		if id == "" || row["tenant_id"] != "tenant-a" {
			t.Fatalf("%s invalid identity: %v", resource, row)
		}
		path := resource + "/" + id
		if call(read, "GET", path, "", 200)["id"] != id {
			t.Fatalf("wrong detail for %s", path)
		}
		rows, _ := call(read, "GET", resource, "", 200)[resource].([]any)
		found := false
		for _, item := range rows {
			if entry, ok := item.(map[string]any); ok && entry["id"] == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing from list", path)
		}
		call(other, "GET", path, "", 404)
		if rows, _ := call(other, "GET", resource, "", 200)[resource].([]any); len(rows) != 0 {
			t.Fatalf("foreign tenant can list %s", resource)
		}
		call(other, "PUT", path, body, 404)
		call(other, "DELETE", path, "", 404)
		call(read, "PUT", path, body, 403)
		call(read, "DELETE", path, "", 403)
		call(manage, "PUT", path, `{"tenant_id":"tenant-b"}`, 403)
		call(manage, "PUT", path, `{"name":"changed"}`, 400)
		return id
	}

	call(manage, "POST", "providers", `{"tenant_id":"tenant-b","name":"vendor"}`, 403)
	pid := create("providers", `{"name":"vendor"}`)
	cid := create("credentials", `{"name":"shared","auth_mode":"bearer","auth_secret":"secret-before"}`)
	provider := "providers/" + pid
	credential := "credentials/" + cid
	call(manage, "PUT", provider, `{"description":"updated"}`, 200)
	if call(read, "GET", provider, "", 200)["description"] != "updated" {
		t.Fatal("provider update did not persist")
	}

	connection := func(name, providerID, credentialID string) string {
		return fmt.Sprintf(`{"name":%q,"provider_id":%q,"endpoint":"https://example.com/mcp","credential_id":%q,"enabled":true}`, name, providerID, credentialID)
	}
	call(other, "POST", "connections", connection("foreign", pid, ""), 404)
	call(manage, "POST", "connections", connection("missing", pid, "unknown"), 404)
	call(manage, "POST", "connections", connection("nested__name", pid, cid), 400)
	call(manage, "POST", "connections", connection("wrong", cid, pid), 404)
	call(manage, "POST", "credentials", `{"name":"token","auth_mode":"bearer"}`, 400)
	call(manage, "POST", "credentials", `{"name":"token","auth_mode":"llm_gateway","auth_secret":"invalid"}`, 400)
	call(manage, "POST", "providers", `{"name":"vendor"}`, 409)
	first := "connections/" + create("connections", connection("first", pid, cid))
	second := "connections/" + create("connections", connection("second", pid, cid))
	if row := call(restricted, "GET", provider, "", 200); row["connection_count"] != float64(1) {
		t.Fatal("hidden connection counted")
	}
	if refs, ok := call(restricted, "GET", credential, "", 200)["connection_ids"].([]any); !ok || len(refs) != 1 || "connections/"+refs[0].(string) != first {
		t.Fatal("hidden credential reference disclosed")
	}
	call(restricted, "GET", second, "", 404)
	call(restricted, "PUT", credential, `{"auth_secret":"changed"}`, 403)
	call(read, "GET", first, "", 200)
	call(manage, "PUT", first, `{"endpoint":"https://user:password@host"}`, 400)
	call(manage, "PUT", first, `{"endpoint":"https://host?token=secret"}`, 400)
	call(manage, "PUT", first, `{"provider_id":"missing"}`, 404)
	call(manage, "DELETE", provider, "", 409)
	call(manage, "DELETE", credential, "", 409)

	verify := func(name, secret string) {
		t.Helper()
		a, err := g.Store().GetAdapter(t.Context(), "tenant-a", name)
		if err != nil || a == nil || !a.Enabled || a.AuthSecret != secret {
			t.Fatalf("unexpected adapter or resolved secret for %s: %v", name, err)
		}
		if secret != "" && a.AuthMode != AuthModeBearer {
			t.Fatalf("unexpected auth mode for %s: %s", name, a.AuthMode)
		}
	}
	verify("first", "secret-before")
	verify("second", "secret-before")
	call(manage, "PUT", credential, `{"auth_secret":"secret-after"}`, 200)
	call(read, "GET", credential, "", 200)
	call(read, "GET", "adapters/first", "", 200)
	call(read, "GET", "adapters", "", 200)
	call(scopeKey(t, g, "tenant-a", ScopeManage, ScopeRegister), "POST", "adapters", `{"name":"first","endpoint":"https://example.org"}`, 409)
	call(manage, "PUT", "adapters/first", `{"name":"first","endpoint":"https://example.org"}`, 409)
	call(manage, "DELETE", "adapters/first", "", 409)
	verify("first", "secret-after")
	verify("second", "secret-after")
	call(manage, "PUT", first, `{"credential_id":""}`, 200)
	verify("first", "")
	verify("second", "secret-after")
	call(manage, "DELETE", credential, "", 409)

	for _, path := range []string{second, credential, first, provider} {
		call(manage, "DELETE", path, "", 204)
		call(read, "GET", path, "", 404)
	}
}
