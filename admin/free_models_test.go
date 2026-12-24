package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/domains/autocombo"
	"github.com/kaixuan/llm-gateway-go/settings"
)

func TestFreeRoutingMode(t *testing.T) {
	t.Setenv("OMNIFREE_ENABLED", "true")
	h := new(Handler)
	for _, tc := range []struct {
		method, body string
		status       int
	}{
		{"GET", "", 200}, {"PUT", `{"mode":"invalid"}`, 400}, {"PUT", `{"mode":"standard"}`, 503}, {"PUT", `{"mode":"quota"}{}`, 400},
	} {
		w := httptest.NewRecorder()
		h.handleFreeMode(w, httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Errorf("%s %s got %d", tc.method, tc.body, w.Code)
		}
	}
}

func TestFreeRoutingModeDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL temporary tables")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	ctx := t.Context()
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(ctx, `CREATE TEMP TABLE settings_kv (LIKE public.settings_kv INCLUDING DEFAULTS INCLUDING INDEXES);
 CREATE TEMP TABLE settings_audit AS SELECT * FROM public.settings_audit WITH NO DATA`)
	if err != nil {
		t.Fatal(err)
	}
	old := settings.Global
	defer func() { settings.Global = old; settings.InvalidatePlatformValue("omnifree.routing_mode") }()
	settings.Global = settings.NewRegistry()
	if err = settings.Global.RegisterSpec(settings.FreeRoutingSpec()); err != nil {
		t.Fatal(err)
	}
	store := settings.NewStoreDB(db)
	settings.Global.RegisterBackend(settings.ScopePlatform, store)
	h := &Handler{db: db, settingsStore: store}
	factory := autocombo.NewVirtualFactoryWith(nil, nil)
	for _, mode := range []string{"quota", "latency", "round-robin", "standard"} {
		w := httptest.NewRecorder()
		h.handleFreeMode(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"mode":"`+mode+`"}`)))
		if w.Code != 200 || factory.RoutingMode() != mode {
			t.Fatalf("requested %s, status %d, effective %s", mode, w.Code, factory.RoutingMode())
		}
	}
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM settings_audit WHERE setting_key='omnifree.routing_mode'").Scan(&count); err != nil || count != 4 {
		t.Fatalf("audits=%d err=%v", count, err)
	}
}

func TestFreeCatalogOrgRead(t *testing.T) {
	for _, tc := range []struct {
		tenant, path string
		want         int
	}{
		{"acme", "/api/free-pool/registered", 200}, {"acme", "/api/free-pool/routing-mode", 200},
		{"", "/api/free-pool/registered", 403}, {"acme", "/api/catalog", 403},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+modelCatalogGateToken(t, 7, tc.tenant, "ops", "org_admin", "free-gate"))
		rr := httptest.NewRecorder()
		modelCatalogReadGate(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }, nil, "free-gate")(rr, req)
		if rr.Code != tc.want {
			t.Errorf("%s %q got %d", tc.path, tc.tenant, rr.Code)
		}
	}
}

func TestRegisteredFreeProbeValidation(t *testing.T) {
	for _, body := range []string{`{}`, `{"provider_code":"p","model_id":"m","prompt":"x"}`, `{"provider_code":"p","model_id":"m"}{}`} {
		w := httptest.NewRecorder()
		new(Handler).handleRegisteredFreeProbe(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatalf("body %s got %d", body, w.Code)
		}
	}
}

func TestRegisteredFreeProbeDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL temporary tables")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	ctx := t.Context()
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct{ Content string }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "alias" || len(body.Messages) != 1 || body.Messages[0].Content != "hi" || r.Header.Get("Authorization") != "Bearer "+localNoKeyPlaceholder {
			t.Error("unexpected probe")
		}
		switch calls.Add(1) {
		case 2:
			_, _ = w.Write([]byte("<html>oops</html>"))
			return
		case 3:
			_, _ = w.Write([]byte(`{"error":{"message":"private"}}`))
			return
		case 4:
			w.WriteHeader(204)
			return
		case 5:
			w.Header().Set("Content-Length", "999")
		case 1:
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(307)
		}
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"content":"secret"}}]}`))
	}))
	defer server.Close()
	_, err = db.Exec(ctx, `
 CREATE TEMP TABLE providers(id int,tenant_id text,catalog_code text,code text,enabled bool default true,manual_disabled bool,deleted_at timestamptz,base_url text,protocol text default 'openai',kind text default 'local');
 CREATE TEMP TABLE credentials(id int,tenant_id text,provider_id int,status text,lifecycle_status text,manual_disabled bool,expires_at timestamptz,quota_state text,secret_ciphertext bytea);
 INSERT INTO credentials(id,tenant_id,provider_id,secret_ciphertext) VALUES (1,'a',1,'invalid'),(2,'a',1,NULL);
 CREATE TEMP TABLE model_offers(credential_id int,raw_model_name text,outbound_model_name text,billing_mode text,available bool default true,unavailable_reason text,unit_price_in_per_1m numeric,unit_price_out_per_1m numeric);
 INSERT INTO model_offers(credential_id,raw_model_name,billing_mode) VALUES(1,'m','per_token'),(2,'m','free');
 UPDATE model_offers SET outbound_model_name='alias' WHERE credential_id=2;
 CREATE TEMP TABLE free_resource_catalog(tenant_id text,provider_code text,model_id text,enabled bool,tos_verdict text,free_type text);
 INSERT INTO free_resource_catalog VALUES('a','p','m',true,'unknown','keyless');`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "INSERT INTO providers(id,tenant_id,code,base_url) VALUES(1,'a','p',$1)", server.URL); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	for _, tc := range []struct {
		tenant       string
		code, status int
		ok           bool
	}{{"b", 404, 0, false}, {"a", 200, 307, false}, {"a", 200, 200, false}, {"a", 200, 200, false}, {"a", 200, 204, false}, {"a", 200, 200, false}, {"a", 200, 200, true}, {"a", 404, 0, false}} {
		if tc.tenant == "a" && tc.code == 404 {
			if _, err = db.Exec(ctx, "UPDATE model_offers SET unit_price_out_per_1m=1"); err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"provider_code":"p","model_id":"m"}`))
		w := httptest.NewRecorder()
		h.handleRegisteredFreeProbe(w, SetAuthContext(r, &AuthContext{TenantID: tc.tenant}))
		var out map[string]any
		if w.Code != tc.code || json.Unmarshal(w.Body.Bytes(), &out) != nil || (tc.code == 200 && (len(out) != 3 || out["status"] != float64(tc.status) || out["ok"] != tc.ok || out["latency_ms"] == nil)) {
			t.Fatalf("%+v got %d %s", tc, w.Code, w.Body.String())
		}
	}
	for _, protocol := range []string{"ollama", "gemini"} {
		if _, err = db.Exec(ctx, "UPDATE model_offers SET unit_price_out_per_1m=0"); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, "UPDATE providers SET protocol=$1", protocol); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"provider_code":"p","model_id":"m"}`))
		h.handleRegisteredFreeProbe(w, SetAuthContext(r, &AuthContext{TenantID: "a"}))
		if !strings.Contains(w.Body.String(), `"unsupported":true`) {
			t.Fatal(w.Body.String())
		}
	}
	if calls.Load() != 6 {
		t.Fatal(calls.Load())
	}
}

func TestRegisteredFreeProbeRoles(t *testing.T) {
	h := &Handler{secret: "probe-gate"}
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	for role, want := range map[string]int{"org_admin": 403, "tenant_admin": 403, "user": 403, "super_admin": 400} {
		r := httptest.NewRequest("POST", "/api/free-pool/registered/test", strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+modelCatalogGateToken(t, 7, "a", "ops", role, h.secret))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s got %d", role, w.Code)
		}
	}
}
