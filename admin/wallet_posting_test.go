package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/maas"
)

// Exercise the actual PostgreSQL row locks, ledger view and debit service together.
func TestWalletPostingPostgres(t *testing.T) {
	db := setupTestDB(t)
	t.Cleanup(db.Close)
	if !strings.HasSuffix(db.Config().ConnConfig.Database, "_test") {
		t.Fatal("wallet posting requires a dedicated *_test database")
	}
	ctx := t.Context()
	tenant := uniqueTenantID("wallet")
	seedTenant(t, db, tenant)
	t.Cleanup(func() {
		for _, table := range []string{"credit_ledger_hot", "maas_credit_consumption_buckets", "tenant_credit_wallets", "users", "organizations"} {
			if _, err := db.Exec(context.Background(), "DELETE FROM "+table+" WHERE tenant_id = $1", tenant); err != nil {
				t.Errorf("cleanup %s: %v", table, err)
			}
		}
	})
	var org, user int
	if err := db.QueryRow(ctx, "INSERT INTO organizations (tenant_id, code, name) VALUES ($1,'unit','unit') RETURNING id", tenant).Scan(&org); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "INSERT INTO users (tenant_id, username, password_hash, org_id, role) VALUES ($1,$1,'test',$2,'user') RETURNING id", tenant, org).Scan(&user); err != nil {
		t.Fatal(err)
	}

	h := &Handler{db: db}
	t.Run("new tenant can open the wallet before the first deposit", func(t *testing.T) {
		for _, tc := range []struct {
			code   string
			status int
		}{{tenant, 200}, {tenant + "-absent", 404}} {
			w := httptest.NewRecorder()
			h.handleTenantWallet(w, superAdminReq(http.MethodGet, "/wallet", ""), tc.code)
			if w.Code != tc.status || tc.status == 200 && (!strings.Contains(w.Body.String(), `"balance_credits":0`) || !strings.Contains(w.Body.String(), `"credit_limit_credits":null`) || !strings.Contains(w.Body.String(), `"credit_policy":"warn"`)) {
				t.Errorf("wallet lookup status=%d body=%s", w.Code, w.Body)
			}
		}
		var rows int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM tenant_credit_wallets WHERE tenant_id=$1", tenant).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("GET created a wallet: rows=%d err=%v", rows, err)
		}
	})
	for _, scope := range []string{"tenant", "org", "user"} {
		t.Run(scope, func(t *testing.T) {
			patch := func(body string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				r := superAdminReq(http.MethodPatch, "/wallet", body)
				switch scope {
				case "tenant":
					h.handleTenantWallet(w, r, tenant)
				case "org":
					h.updateOrgWallet(w, r, org)
				case "user":
					h.updateUserWallet(w, r, user)
				}
				return w
			}
			check := func(w *httptest.ResponseRecorder, want int) {
				t.Helper()
				if w.Code != want {
					t.Fatalf("got HTTP %d, want %d: %s", w.Code, want, w.Body)
				}
			}
			check(patch(`{"balance_credits":100,"credit_limit_credits":75,"credit_policy":"block"}`), 200)
			check(patch(`{"balance_credits":100}`), 200)
			assertLedger := func(count, amount int) {
				t.Helper()
				var rows, total int
				if err := db.QueryRow(ctx, `SELECT count(*), COALESCE(sum(amount),0) FROM credit_ledger_hot
					WHERE tenant_id=$1 AND detail->>'scope'=$2`, tenant, scope).Scan(&rows, &total); err != nil {
					t.Fatal(err)
				}
				if rows != count || total != amount {
					t.Errorf("got %d rows for %d, want %d rows for %d", rows, total, count, amount)
				}
			}
			assertLedger(1, 100)
			const topup = `{"topup_credits":40,"idempotency_key":"wallet-posting-001"}`
			responses := make(chan *httptest.ResponseRecorder, 4)
			for range cap(responses) {
				go func() { responses <- patch(topup) }()
			}
			for range cap(responses) {
				check(<-responses, 200)
			}
			assertLedger(2, 140)
			check(patch(`{"topup_credits":50,"idempotency_key":"wallet-posting-001"}`), 409)
			check(patch(`{"topup_credits":9223372036854775807,"idempotency_key":"wallet-posting-002"}`), 400)
			if scope != "tenant" {
				return
			}
			svc := maas.NewService(db)
			if err := svc.GrantCredits(ctx, tenant, 80, "fixture"); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.DeductCredits(ctx, tenant, "", "wallet-posting-debit", 100); err != nil {
				t.Fatal(err)
			}
			assertPools := func(granted, purchased int64) {
				t.Helper()
				w, err := svc.GetWallet(ctx, tenant)
				if err != nil || w.PurchasedBalance != purchased || w.GrantedBalance != granted || w.BalanceCredits != granted+purchased {
					t.Fatalf("want granted=%d purchased=%d, got %+v err=%v", granted, purchased, w, err)
				}
			}
			assertPools(0, 120)
			if err := svc.GrantCredits(ctx, tenant, 40, "fixture"); err != nil {
				t.Fatal(err)
			}
			check(patch(`{"balance_credits":130}`), 200)
			assertPools(10, 120)
			check(patch(`{"balance_credits":-20}`), 200)
			assertPools(0, -20)
			check(patch(`{"topup_credits":25,"idempotency_key":"wallet-posting-003"}`), 200)
			assertPools(0, 5)
			check(patch(topup), 200)
			assertPools(0, 5)
			// A legacy absolute edit may have left stale grant/purchase pools.
			if _, err := db.Exec(ctx, "UPDATE tenant_credit_wallets SET granted_balance=40, purchased_balance=10 WHERE tenant_id=$1", tenant); err != nil {
				t.Fatal(err)
			}
			check(patch(`{"topup_credits":12,"idempotency_key":"wallet-posting-004"}`), 200)
			assertPools(5, 12)
		})
	}
	t.Run("role_scope", func(t *testing.T) {
		var actor int
		if err := db.QueryRow(ctx, `INSERT INTO users (tenant_id, username, password_hash, org_id, role)
			VALUES ($1,$3,'test',$2,'org_admin') RETURNING id`, tenant, org, tenant+"-actor").Scan(&actor); err != nil {
			t.Fatal(err)
		}
		run := func(role string, handler http.HandlerFunc, path, body string, status int) {
			t.Helper()
			r := SetAuthContext(superAdminReq(http.MethodPatch, path, body), &AuthContext{
				Role: role, Username: tenant + "-actor", TenantID: tenant, UserID: actor, IsJWT: true,
			})
			w := httptest.NewRecorder()
			handler(w, r)
			if w.Code != status {
				t.Fatalf("%s %s got %d, want %d: %s", role, path, w.Code, status, w.Body)
			}
		}
		const topup = `{"topup_credits":1,"idempotency_key":"role-guard-001"}`
		tenantPath := "/api/admin/tenants/" + tenant + "/wallet"
		orgPath := fmt.Sprintf("/api/admin/orgs/%d/wallet", org)
		userPath := fmt.Sprintf("/api/users/%d/wallet", user)
		if _, err := db.Exec(ctx, "UPDATE users SET role='tenant_admin',roles=ARRAY['tenant_admin'] WHERE id=$1", actor); err != nil {
			t.Fatal(err)
		}
		run(RoleTenantAdmin, h.handleTenants, tenantPath, `{"credit_policy":"warn"}`, 200)
		run(RoleTenantAdmin, h.handleTenants, tenantPath, topup, 403)
		run(RoleTenantAdmin, h.handleOrgs, orgPath, topup, 200)
		if _, err := db.Exec(ctx, "UPDATE users SET role='org_admin',roles=ARRAY['org_admin'] WHERE id=$1", actor); err != nil {
			t.Fatal(err)
		}
		run(RoleOrgAdmin, h.handleOrgs, orgPath, topup, 403)
		run(RoleOrgAdmin, h.handleUsers, userPath, topup, 200)
		if _, err := db.Exec(ctx, "UPDATE users SET role='user',roles=ARRAY['user'] WHERE id=$1", actor); err != nil {
			t.Fatal(err)
		}
		run(RoleOrgAdmin, h.handleUsers, userPath, `{"credit_policy":"warn"}`, 403)
		run(RoleSuperAdmin, h.handleUsers, userPath, `{"credit_policy":"warn"}`, 403)
		if _, err := db.Exec(ctx, "UPDATE users SET role='org_admin',roles=ARRAY['org_admin'],enabled=false WHERE id=$1", actor); err != nil {
			t.Fatal(err)
		}
		run(RoleOrgAdmin, h.handleUsers, userPath, `{"credit_policy":"warn"}`, 403)
		if _, err := db.Exec(ctx, "UPDATE users SET enabled=true WHERE id=$1", actor); err != nil {
			t.Fatal(err)
		}

		if _, err := db.Exec(ctx, "UPDATE users SET roles = ARRAY['user','tenant_admin'] WHERE id = $1", user); err != nil {
			t.Fatal(err)
		}
		run(RoleOrgAdmin, h.handleUsers, userPath, topup, 403)
		if _, err := db.Exec(ctx, "UPDATE users SET role='tenant_admin',roles=ARRAY['tenant_admin'] WHERE id=$1", actor); err != nil {
			t.Fatal(err)
		}
		run(RoleTenantAdmin, h.handleUsers, userPath, topup, 403)
	})
}

func TestWalletTopupValidation(t *testing.T) {
	for _, body := range []string{
		`{"credit_limit_credits":-1}`,
		`{"topup_credits":5}`, `{"idempotency_key":"wallet-posting-001"}`,
		`{"topup_credits":0,"idempotency_key":"wallet-posting-001"}`,
		`{"topup_credits":-1,"idempotency_key":"wallet-posting-001"}`,
		`{"topup_credits":5,"idempotency_key":"wallet-posting-001","balance_credits":1}`,
		`{"topup_credits":5,"idempotency_key":"wallet-posting-001","credit_policy":"warn"}`,
	} {
		h, _, _ := newOrgsTestFixture(t)
		w := httptest.NewRecorder()
		h.updateUserWallet(w, superAdminReq(http.MethodPatch, "/wallet", body), 42)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d", body, w.Code)
		}
	}
}

func TestTenantAdminCannotFundOwnTenant(t *testing.T) {
	for _, body := range []string{
		`{"balance_credits":500}`, `{"topup_credits":500,"idempotency_key":"wallet-posting-001"}`} {
		h, _, _ := newOrgsTestFixture(t)
		w := httptest.NewRecorder()
		r := superAdminReq(http.MethodPatch, "/wallet", body)
		h.handleTenantWallet(w, setTestRequestContext(r, RoleTenantAdmin, "ours", "tester"), "ours")
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: expected 403, got %d", body, w.Code)
		}
	}
}
