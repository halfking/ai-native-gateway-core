package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
