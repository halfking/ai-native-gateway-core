package admin

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFreeRegistrationAtomic(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL and temporary gateway tables")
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
	exec := func(s string) {
		t.Helper()
		if _, err := db.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"provider_catalog", "providers", "credentials", "credential_keys", "provider_models", "credential_model_bindings"} {
		exec("CREATE TEMP TABLE " + table + " (LIKE public." + table + " INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)")
		if table != "provider_catalog" {
			exec("CREATE TEMP SEQUENCE local_" + table + "; ALTER TABLE " + table + " ALTER COLUMN id SET DEFAULT nextval('local_" + table + "')")
		}
	}
	exec(`ALTER TABLE credentials ALTER COLUMN fp_slot_limit SET DEFAULT 20;
 CREATE TEMP TABLE models_canonical(id int,canonical_name text);
 CREATE TEMP TABLE routing_audit_log(actor text,action text,target_type text,after_json jsonb);
 ALTER TABLE provider_models ADD CHECK(raw_model_name<>'reject')`)
	h := newTestHandler(t)
	h.db = db
	save := func(extra string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/free-pool/quick-entry", strings.NewReader(`{"catalog_code":"test-free","base_url":"https://free.example/v1","api_key":"registration-sample","models":["Model-A","Model-A"],`+extra+`}`))
		w := httptest.NewRecorder()
		h.handleFreePoolQuickEntry(w, r)
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != want || strings.Contains(w.Body.String(), "registration-sample") {
			t.Fatalf("status=%d err=%v", w.Code, err)
		}
		if want == 200 && result["status"] == "ok" && result["credential_id"] == nil {
			t.Fatal("reported success without credential")
		}
	}
	check := func(sql string, n int) {
		t.Helper()
		var got int
		if err := db.QueryRow(ctx, sql).Scan(&got); err != nil || got != n {
			t.Fatalf("%s: got %d want %d err=%v", sql, got, n, err)
		}
	}
	save(`"save":false`, 200)
	check("SELECT count(*) FROM credentials", 0)
	save(`"save":true`, 200)
	save(`"save":true`, 200)
	check("SELECT count(*) FROM credentials WHERE secret_ciphertext IS NOT NULL", 1)
	check("SELECT count(*) FROM provider_models WHERE canonical_raw_name='model-a'", 1)
	check("SELECT count(*) FROM credential_model_bindings WHERE billing_mode='free' AND unit_price_in_per_1m=0 AND unit_price_out_per_1m=0 AND admin_protected AND routing_tier=9", 1)
	cfg2 := freePoolRegistrationConfig()
	cfg2.credentialLabel = "other"
	cfg2.models = []string{"model-b", "reject"}
	if result := h.registerFreeProviderWithCtx(ctx, cfg2); result["status"] != "error" {
		t.Fatal("partial failure reported as saved")
	}
	check("SELECT count(*) FROM credentials", 1)
	check("SELECT count(*) FROM provider_models", 1)
	exec("UPDATE credential_model_bindings SET available=false,unavailable_reason='manual'")
	save(`"save":true`, 500)
	check("SELECT count(*) FROM credential_model_bindings WHERE NOT available", 1)
	exec("UPDATE providers SET enabled=false")
	save(`"save":true`, 500)
	check("SELECT count(*) FROM providers WHERE NOT enabled", 1)
}
