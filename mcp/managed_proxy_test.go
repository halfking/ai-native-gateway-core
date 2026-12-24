package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManagedOutbound(t *testing.T) {
	g, s := newTestGateway(t, nil)
	key := scopeKey(t, g, "t", ScopeManage, ScopeRegister)
	call := func(method, path, body string, want int) string {
		t.Helper()
		status, row, _ := keyReq(t, s.URL, method, "/mcp/control/"+path, key, body)
		if status != want {
			t.Fatalf("%s %s got %d want %d", method, path, status, want)
		}
		id, _ := row["id"].(string)
		return id
	}
	seen := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("X-Api-Key")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	}))
	defer upstream.Close()
	p := call("POST", "providers", `{"name":"alpha"}`, 201)
	k := call("POST", "credentials", `{"name":"token","auth_mode":"apikey","auth_secret":"one"}`, 201)
	c := call("POST", "connections", fmt.Sprintf(`{"name":"svc","provider_id":%q,"credential_id":%q,"enabled":true,"endpoint":%q}`, p, k, upstream.URL), 201)
	for _, want := range []string{"one", "two", ""} {
		switch want {
		case "two":
			call("PUT", "credentials/"+k, `{"auth_secret":"two"}`, 200)
		case "":
			call("PUT", "connections/"+c, `{"credential_id":""}`, 200)
		}
		a, err := g.Store().GetAdapter(context.Background(), "t", "svc")
		if err != nil || a == nil {
			t.Fatal("missing adapter")
		}
		if _, err := NewUpstreamClient(0).Call(context.Background(), CallContext{Adapter: *a, Method: "tools/list"}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-seen:
			if got != want {
				t.Fatal("unexpected outbound credential")
			}
		default:
			t.Fatal("no request")
		}
	}
}

func TestManagedRegistrySkip(t *testing.T) {
	srv := registryTestServer(t, 200, `{"tenant_id":"a","servers":[{"id":"mcp-service","name":"service","transport":"http","endpoint":"http://other","enabled":true},{"id":"mcp-new","name":"new","transport":"http","endpoint":"http://new","enabled":true}]}`)
	defer srv.Close()
	s := NewMemoryStore()
	if err := s.(managedStore).mutateInventory(seedManagedStore); err != nil {
		t.Fatal(err)
	}
	syncer := NewRegistrySyncer(RegistrySyncConfig{Enabled: true, URL: srv.URL, Token: "test"}, s)
	if err := syncer.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	a, _ := s.GetAdapter(t.Context(), "a", "service")
	other, _ := s.GetAdapter(t.Context(), "a", "new")
	if a == nil || a.Endpoint != "https://example.com" || other == nil {
		t.Fatal("registry collision changed managed endpoint or interrupted sync")
	}
}

func TestManagedNoRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed managed redirect") }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	a := Adapter{managed: true, Endpoint: srv.URL, AuthMode: AuthModeAPIKey, AuthSecret: "sensitive"}
	_, _ = NewUpstreamClient(0).Call(t.Context(), CallContext{Adapter: a, Method: "tools/list"})
}
