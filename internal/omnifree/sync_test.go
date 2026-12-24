package omnifree

import (
	"context"
	"database/sql"
	"os"
	"testing"
)

func TestSyncConfiguredFreeModels(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for temporary PostgreSQL tables")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
 CREATE TEMP TABLE tenants(code text,status text);
 INSERT INTO tenants VALUES ('a','active'),('b','active');
 CREATE TEMP TABLE providers(id int,tenant_id text,catalog_code text,code text,enabled bool default true,manual_disabled bool,deleted_at timestamptz,base_url text default 'local',protocol text default 'openai');
 INSERT INTO providers(id,tenant_id,catalog_code) VALUES(1,'a','openrouter'),(2,'b','openrouter');
 CREATE TEMP TABLE credentials(id int,tenant_id text,provider_id int,status text,lifecycle_status text,manual_disabled bool,expires_at timestamptz,quota_state text);
 INSERT INTO credentials(id,tenant_id,provider_id) VALUES(1,'a',1),(2,'b',2),(3,'b',1);
 CREATE TEMP TABLE model_offers(credential_id int,raw_model_name text,outbound_model_name text,billing_mode text,available bool default true,unavailable_reason text,unit_price_in_per_1m numeric,unit_price_out_per_1m numeric);
 INSERT INTO model_offers(credential_id,raw_model_name,billing_mode) VALUES
 (1,'auto','free'),(1,'auto','free'),(1,'new','free'),(1,'paid:free','per_token'),(2,'auto','free'),(3,'tenant-leak','free');
 CREATE TEMP TABLE free_resource_catalog(LIKE public.free_resource_catalog INCLUDING DEFAULTS INCLUDING INDEXES);
 CREATE TEMP SEQUENCE local_catalog_id;
 ALTER TABLE free_resource_catalog ALTER COLUMN id SET DEFAULT nextval('local_catalog_id');
 INSERT INTO free_resource_catalog(tenant_id,provider_code,model_id,display_name,free_type,enabled) VALUES ('b','openrouter','auto','manual','keyless',false);`)
	check := func(want int64, active int) {
		t.Helper()
		n, err := SyncConfiguredFreeModels(context.Background(), db)
		if err != nil || n != want {
			t.Fatalf("changed=%d want=%d err=%v", n, want, err)
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM free_resource_catalog WHERE enabled").Scan(&count); err != nil || count != active {
			t.Fatalf("active=%d want=%d err=%v", count, active, err)
		}
	}
	check(2, 2)
	check(0, 2)
	var unknown int
	if err := db.QueryRow("SELECT count(*) FROM ("+RegisteredModelsSQL+") AS r(provider,model,kind,tos,training,enabled) WHERE kind='unknown' AND training IS NULL", "a").Scan(&unknown); err != nil || unknown != 1 {
		t.Fatalf("unknown quota and training rows=%d err=%v", unknown, err)
	}
	var ok bool
	if err := db.QueryRow("SELECT trains_on_prompts FROM free_resource_catalog WHERE model_id='new'").Scan(&ok); err != nil || !ok {
		t.Fatalf("unknown training must fail closed: %v", err)
	}
	if err := db.QueryRow("SELECT tos_verdict='caution' AND free_type='recurring-daily' FROM free_resource_catalog WHERE tenant_id='a' AND model_id='auto'").Scan(&ok); err != nil || !ok {
		t.Fatalf("missing seed metadata: %v", err)
	}
	exec("UPDATE free_resource_catalog SET enabled=false WHERE model_id='new'; UPDATE credentials SET expires_at=now() WHERE id=1")
	check(1, 0)
	exec("UPDATE credentials SET expires_at=NULL")
	check(1, 1)
	exec("UPDATE model_offers SET billing_mode='per_token' WHERE raw_model_name='auto'")
	check(1, 0)
	exec(`UPDATE providers SET catalog_code='groq-free',base_url='https://api.groq.com/openai/v1' WHERE id=1;
 UPDATE model_offers SET raw_model_name='llama-3.3-70b-versatile', billing_mode='free' WHERE credential_id=1`)
	check(1, 1)
	if err := db.QueryRow("SELECT provider_code='groq-free' AND tos_verdict='caution' AND free_type='recurring-daily' FROM free_resource_catalog WHERE enabled").Scan(&ok); err != nil || !ok {
		t.Fatalf("official template metadata mismatch: %v", err)
	}
	exec("UPDATE providers SET base_url='https://other.invalid' WHERE id=1")
	check(1, 0)
	exec("UPDATE providers SET catalog_code=NULL,code='freellm' WHERE id=1")
	check(1, 1)
	if err := db.QueryRow("SELECT provider_code='freellm' AND tos_verdict='unknown' FROM free_resource_catalog WHERE enabled").Scan(&ok); err != nil || !ok {
		t.Fatalf("missing provider fallback: %v", err)
	}
}
