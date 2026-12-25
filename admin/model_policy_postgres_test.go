package admin

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
)

// Exercise both background and lazy loading against PostgreSQL, with the
// same in-process checker used by the administration and admission paths.
func TestSubjectPolicyPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(ctx, `
		CREATE TEMP TABLE organizations (id int, tenant_id text, is_default boolean, enabled boolean DEFAULT true,
			code text DEFAULT '', name text DEFAULT '', description text DEFAULT '',
			created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now());
		CREATE TEMP TABLE users (id int, tenant_id text, org_id int, role text, roles text[], username text, enabled boolean, updated_at timestamptz,
			display_name text DEFAULT '', email text DEFAULT '', must_change_password boolean DEFAULT false,
			last_login_at timestamptz, created_at timestamptz DEFAULT now());
		CREATE TEMP TABLE org_credit_wallets (org_id int, balance_credits bigint, credit_limit_credits bigint, credit_policy text);
		CREATE TEMP TABLE user_credit_wallets (user_id int, balance_credits bigint, credit_limit_credits bigint, credit_policy text);
		CREATE TEMP TABLE routing_audit_log (actor text, action text, target_type text, target_id int, after_json jsonb);
		CREATE TEMP TABLE tenant_model_policies_active (tenant_id text, canonical_name text, mode text);
		CREATE TEMP TABLE org_model_policies_active (org_id int, canonical_name text, mode text);
		CREATE TEMP TABLE user_model_policies (id bigserial, user_id int, canonical_name text, mode text, reason text, created_by text, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now(), deleted_at timestamptz, deleted_by text);
		CREATE TEMP VIEW user_model_policies_active AS SELECT * FROM user_model_policies WHERE deleted_at IS NULL;
		CREATE TEMP TABLE applications (id bigint, enabled boolean, allowed_models_json jsonb);
		INSERT INTO organizations VALUES (5,'a',true),(6,'a',false);
		INSERT INTO users VALUES (7,'a',5,'user','{user}','test-owner',true,now()),
		    (9,'a',5,'tenant_admin','{tenant_admin}','ta',true,now());
		INSERT INTO org_model_policies_active VALUES (6,'org-denied','deny');
	`); err != nil {
		t.Fatal(err)
	}
	checker := modelpolicy.New(db)
	h := &Handler{db: db, modelPolicy: checker}
	request := func(method, path, body string, expect int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := tenantAdminReq(method, path, body, "a")
		if strings.HasPrefix(path, "/api/users/") {
			h.handleUsers(w, r)
		} else {
			h.handleOrgs(w, r)
		}
		if w.Code != expect {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	const path = "/api/users/7/model-policies"
	request("POST", path, `{"canonical_name":"allowed","mode":"allow"}`, 201)
	request("POST", path, `{"canonical_name":"blocked","mode":"deny"}`, 201)
	check := func(allowedBlocked, otherBlocked bool) {
		t.Helper()
		for name, expected := range map[string]bool{"ALLOWED": allowedBlocked, "other": otherBlocked, "blocked": true} {
			if got := checker.IsForbiddenForUser(ctx, 7, name); got != expected {
				t.Errorf("model %s forbidden=%v want %v", name, got, expected)
			}
		}
	}
	check(false, true)
	if err := checker.ReloadAll(ctx); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	request("PATCH", path+"/1", `{"mode":"deny"}`, 200)
	check(true, false)
	request("DELETE", path+"/1", "", 200)
	check(false, false)
	request("POST", path+"/1/undelete", "", 200)
	check(true, false)
	if user, org, ok := checker.ResolveOwner(ctx, "test-owner"); !ok || org != 5 || user != 7 {
		t.Fatalf("before move: %d %d %v", user, org, ok)
	}
	checkAccess := func(org int64, blocked bool) {
		t.Helper()
		want := modelpolicy.OwnerAccess{UserID: 7, OrgID: org, Blocked: blocked}
		if got := checker.ResolveTenantOwner(ctx, "a", "test-owner"); got != want {
			t.Errorf("warm key access=%+v, want %+v", got, want)
		}
	}
	checkAccess(5, false)
	request("POST", "/api/admin/orgs/6/members", `{"user_id":7}`, 200)
	if user, org, ok := checker.ResolveOwner(ctx, "test-owner"); !ok || org != 6 || user != 7 || !checker.IsForbiddenForOrg(ctx, org, "org-denied") {
		t.Fatalf("after move: %d %d %v", user, org, ok)
	}
	checkAccess(6, false)
	request("PUT", "/api/users/7", `{"enabled":false}`, 200)
	checkAccess(6, true)
	if _, _, ok := checker.ResolveOwner(ctx, "test-owner"); ok {
		t.Error("legacy enabled-user lookup must exclude a suspended account")
	}
	request("PUT", "/api/users/7", `{"enabled":true}`, 200)
	checkAccess(6, false)
	request("PATCH", "/api/admin/orgs/6", `{"enabled":false}`, 200)
	checkAccess(6, true)
	request("PATCH", "/api/admin/orgs/6", `{"enabled":true}`, 200)
	checkAccess(6, false)
	request("PUT", "/api/users/7", `{"org_id":0}`, 200)
	checkAccess(5, false)
	request("PATCH", "/api/admin/orgs/5", `{"enabled":false}`, 200)
	checkAccess(5, true)
	request("PATCH", "/api/admin/orgs/5", `{"enabled":true}`, 200)
	checkAccess(5, false)
	// An unassigned owner in a legacy tenant without a default remains
	// subject to their user policy. A broken explicit assignment must block.
	for _, tc := range []struct {
		sql     string
		blocked bool
	}{
		{"UPDATE pg_temp.users SET org_id=NULL WHERE id=7; UPDATE pg_temp.organizations SET is_default=false", false},
		{"UPDATE pg_temp.users SET org_id=999 WHERE id=7", true},
		{"INSERT INTO pg_temp.organizations VALUES (999,'b',true)", true},
	} {
		if _, err := db.Exec(ctx, tc.sql); err != nil {
			t.Fatal(err)
		}
		checker.InvalidateUser(7)
		checkAccess(0, tc.blocked)
	}
}
