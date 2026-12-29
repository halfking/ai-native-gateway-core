package admin

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/mcp"
)

// All relations are temporary and are discarded with this test's outer transaction.
func TestDirectoryAccessPostgres(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	run := func(q string) {
		t.Helper()
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run(`SET LOCAL search_path=pg_temp;
	CREATE TEMP TABLE users(id int PRIMARY KEY,tenant_id text,username text,org_id int,role text,roles text[],enabled bool,updated_at timestamptz);
	CREATE TEMP TABLE organizations(id int PRIMARY KEY,tenant_id text,code text,name text,description text,is_default bool,enabled bool,created_at timestamptz,updated_at timestamptz);
	CREATE TEMP TABLE mcp_scope_blocks(tenant_id text,scope text,subject_key text,service text,updated_by text,PRIMARY KEY(tenant_id,scope,subject_key,service));
	ALTER TABLE users ADD COLUMN display_name text DEFAULT '',ADD COLUMN password_hash text,
	ADD COLUMN email text DEFAULT '',ADD COLUMN must_change_password bool DEFAULT false,ADD COLUMN last_login_at timestamptz,
	ADD COLUMN created_at timestamptz DEFAULT now();
	CREATE TEMP TABLE org_credit_wallets(org_id int PRIMARY KEY,tenant_id text,balance_credits bigint,locked_credits bigint,credit_limit_credits bigint,credit_policy text,updated_at timestamptz);
	INSERT INTO organizations VALUES(1,'t','default','Default','',true,true,now(),now()),(2,'t','target','Target','',false,true,now(),now()),(3,'t','disabled','Disabled','',false,false,now(),now());
	INSERT INTO users(id,tenant_id,username,org_id,role,roles,enabled) VALUES
	(1,'t','ta',1,'tenant_admin','{}',true),
	(2,'t','peer',2,'user','{user,tenant_admin}',true),
	(3,'t','higher',1,'super_admin','{}',true),
	(4,'t','member',1,'user','{}',true),
	(5,'t','org',2,'org_admin','{}',true),
	(6,'t','peer2',1,'user','{user,org_admin}',true),
	(7,'t','peer3',2,'user','{user,super_admin}',true);
	CREATE TEMP TABLE api_keys (id int, tenant_id text,owner_user text,key_alias text,key_prefix text,is_system bool,enabled bool,status text);
	CREATE TEMP TABLE mcp_key_access (api_key_id int PRIMARY KEY, tenant_id text,user_id int,access_mode text,updated_at timestamptz,updated_by text);
	INSERT INTO api_keys VALUES(8,'t','member','key','fixture',false,true,'active');`)
	ta := &AuthContext{UserID: 1, Username: "ta", TenantID: "t", Role: RoleTenantAdmin, IsJWT: true}
	operator := &AuthContext{Role: RoleSuperAdmin, Username: "operator"}
	store := mcp.NewMemoryStore()
	request := func(t *testing.T, auth *AuthContext, method, path, body string, status int, contains string) {
		t.Helper()
		r := SetAuthContext(httptest.NewRequest(method, path, strings.NewReader(body)), auth)
		operation, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer operation.Rollback(context.Background())
		h := &Handler{orgPolicyDB: operation, usersDB: operation}
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(path, "/api/admin/orgs/"):
			h.handleOrgs(w, r)
		case strings.HasPrefix(path, "/api/users/"):
			h.handleUsers(w, r)
		default:
			h.handleMCPAccess(w, r, store)
		}
		if w.Code != status || !strings.Contains(w.Body.String(), contains) {
			t.Errorf("%s %s got %d %s, want %d %q", method, path, w.Code, w.Body, status, contains)
			return
		}
		if err := operation.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	const members = "/api/admin/orgs/2/members"
	const access = "/api/admin/billing/mcp-access?scope=user&user_id="
	const block = `{"service":"*","blocked":true}`
	t.Run("MCP cannot manage peers or self", func(t *testing.T) {
		for _, id := range []string{"1", "2", "3", "7"} {
			request(t, ta, "GET", access+id, "", 200, `"can_manage":false`)
			request(t, ta, "PUT", access+id, block, 403, "")
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM mcp_scope_blocks").Scan(&n); err != nil || n != 0 {
			t.Fatalf("blocked users changed: %d err=%v", n, err)
		}
	})
	t.Run("secondary roles protected on user operations", func(t *testing.T) {
		for _, id := range []int{2, 7} {
			base := fmt.Sprintf("/api/users/%d", id)
			request(t, ta, "PATCH", base+"/wallet", "{", 403, "")
			request(t, ta, "PUT", base, `{"enabled":false}`, 403, "")
			request(t, ta, "PUT", base+"/password", "{", 403, "")
			request(t, ta, "DELETE", base, "", 403, "")
		}
	})
	t.Run("membership cannot change peer or elevated grants", func(t *testing.T) {
		for _, body := range []string{`{"user_id":1}`, `{"username":"peer"}`, `{"user_id":3}`} {
			request(t, ta, "POST", members, body, 403, "")
		}
		for _, id := range []string{"2", "7"} {
			request(t, ta, "PATCH", members+"/"+id, `{"role":"user"}`, 400, "")
			request(t, ta, "DELETE", members+"/"+id, "", 400, "")
		}
	})
	t.Run("inactive destination", func(t *testing.T) {
		request(t, ta, "POST", "/api/admin/orgs/3/members", `{"user_id":4}`, 400, "")
		request(t, ta, "PUT", "/api/admin/billing/mcp-access?scope=org&org_id=3", block, 403, "")
	})
	t.Run("ordinary target and operator", func(t *testing.T) {
		request(t, ta, "POST", members, `{"username":"member"}`, 200, `"status":"added"`)
		request(t, ta, "POST", members, `{"user_id":4}`, 200, `"status":"already_member"`)
		request(t, ta, "PUT", access+"4", block, 200, `"can_manage":true`)
		request(t, ta, "PUT", access+"4", `{"key_id":8,"mode":"execute"}`, 403, "")
		request(t, operator, "PUT", access+"4", `{"key_id":8,"mode":"execute"}`, 200, `"mode":"execute"`)
		request(t, operator, "PUT", access+"4", `{"key_id":8,"mode":"off"}`, 200, `"mode":"off"`)
		request(t, operator, "PUT", access+"3", block, 200, `"can_manage":true`)
	})
	t.Run("stale role or disabled actor", func(t *testing.T) {
		for _, q := range []string{`UPDATE users SET role='user' WHERE id=1`, `UPDATE users SET role='tenant_admin',enabled=false WHERE id=1`} {
			run(q)
			request(t, ta, "POST", members, `{"user_id":6}`, 403, "")
			request(t, ta, "PUT", access+"5", block, 403, "")
		}
	})
}

// GET computes capabilities but must not acquire row locks or require write privileges.
func TestMCPAccessReadOnlyPostgres(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	ctx := t.Context()
	a := &AuthContext{Role: RoleSuperAdmin}
	for _, scope := range []string{"tenant", "org", "user"} {
		s := reportScope{Scope: scope, Tenant: uniqueTenantID("missing"), OrgID: -1, UserID: -1}
		if err := withTenantTx(ctx, db, s.Tenant, func(tx pgx.Tx) error {
			manage, err := canManageMCPTarget(ctx, tx, s, a, false)
			if manage {
				t.Error("nonexistent subject is manageable")
			}
			return err
		}); err != nil {
			t.Errorf("read-only %s capability lookup: %v", scope, err)
		}
	}
}
