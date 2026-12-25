package maas

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
	"time"
)

// Exercise the real debit and replay path beyond prepaid balances. The
// expected charge uses the fixture's rates rather than hard-coded pricing.
func TestCreditLineSynchronousChargeAndReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a migrated PostgreSQL test database")
	}
	ctx := context.Background()
	pool := setupTestDB(t)
	var database string
	require.NoError(t, pool.QueryRow(ctx, "SELECT current_database()").Scan(&database))
	require.True(t, strings.HasSuffix(database, "_test"))
	tenant := fmt.Sprintf("period-debit-%d", time.Now().UnixNano())
	s := NewService(pool)
	st, err := s.GetSettings(ctx)
	require.NoError(t, err)
	rates, err := s.modelRateValues(ctx, "", st)
	require.NoError(t, err)
	usage := TokenUsage{PromptTokens: 1000000}
	charge := CalcCreditsMultimodalWithMultiplier(usage, rates, 1)
	require.Greater(t, charge, int64(4))
	t.Cleanup(func() {
		for _, stmt := range []string{
			"DELETE FROM credit_ledger_hot WHERE tenant_id=$1",
			"DELETE FROM credit_ledger WHERE tenant_id=$1",
			"DELETE FROM maas_credit_consumption_buckets WHERE tenant_id=$1",
			"DELETE FROM tenant_subscriptions WHERE tenant_id=$1",
			"DELETE FROM tenant_credit_wallets WHERE tenant_id=$1",
			"DELETE FROM billing_precheck_log WHERE tenant_id=$1",
			"DELETE FROM tenants WHERE code=$1",
			"DELETE FROM subscription_plans WHERE code=$1",
		} {
			_, err := pool.Exec(ctx, stmt, tenant)
			if err != nil {
				t.Error(err)
			}
		}
	})
	exec := func(stmt string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, stmt, append([]any{tenant}, args...)...)
		require.NoError(t, err)
	}
	exec("INSERT INTO tenants(code,name) VALUES($1,$1)")
	exec("INSERT INTO subscription_plans(code,tier,name,price_cents,monthly_credits) VALUES($1,'basic',$1,0,2)")
	exec(`INSERT INTO tenant_subscriptions(tenant_id,plan_id,period_start,period_end,quota_remaining)
       SELECT $1::varchar,id,now()-interval '1 hour',now()+interval '1 hour',2 FROM subscription_plans WHERE code=$1::varchar`)
	exec(`INSERT INTO tenant_credit_wallets(tenant_id,granted_balance,purchased_balance,balance_credits,credit_limit_credits,credit_policy)
       VALUES($1,1,1,2,$2,'block')`, charge-4)
	post := func(key string) (int64, error) {
		return s.ChargeRequestMultimodal(ctx, tenant, tenant+"-"+key, "", usage)
	}
	for _, policy := range []string{"block", "warn"} {
		if policy == "warn" {
			exec("UPDATE tenant_credit_wallets SET credit_limit_credits=$2,credit_policy='warn' WHERE tenant_id=$1", charge-5)
		}
		amount, err := post(policy)
		require.ErrorAs(t, err, new(*InsufficientCreditsError))
		require.Zero(t, amount)
	}
	exec("UPDATE tenant_credit_wallets SET credit_limit_credits=$2 WHERE tenant_id=$1", charge-4)
	d, err := s.PreCheckBalanceWithRequestID(ctx, tenant, "admissible", charge)
	require.NoError(t, err)
	require.True(t, d.Allow)
	for range 2 {
		posted, err := post("once")
		require.NoError(t, err)
		require.Equal(t, charge, posted)
	}
	var balance, remaining, used, debits, buckets int64
	err = pool.QueryRow(ctx, `SELECT balance_credits,
    (SELECT quota_remaining FROM tenant_subscriptions WHERE tenant_id=$1),
    (SELECT -SUM(amount) FROM credit_ledger_with_current_month WHERE tenant_id=$1),
    (SELECT count(*) FROM credit_ledger_with_current_month WHERE tenant_id=$1),
    (SELECT SUM(request_count) FROM maas_credit_consumption_buckets WHERE tenant_id=$1)
    FROM tenant_credit_wallets WHERE tenant_id=$1`, tenant).Scan(&balance, &remaining, &used, &debits, &buckets)
	require.NoError(t, err)
	require.Equal(t, 4-charge, balance)
	require.Zero(t, remaining)
	require.Equal(t, charge, used)
	require.Equal(t, int64(3), debits)
	require.Equal(t, int64(1), buckets)
	require.ErrorAs(t, s.PreCheckCredits(ctx, tenant), new(*InsufficientCreditsError))
	exec("UPDATE tenant_credit_wallets SET credit_limit_credits=credit_limit_credits+1 WHERE tenant_id=$1")
	require.NoError(t, s.PreCheckCredits(ctx, tenant))
}

// ASR duration is known only after the upstream returned. Charge the same
// measured event twice, including rollout paths that only debit the tenant.
func TestASRDurationChargeRespectsRolloutAndReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a migrated PostgreSQL test database")
	}
	ctx := context.Background()
	pool := setupTestThreeTierDB(t)
	for _, route := range []string{"enabled", "disabled", "observe", "not-on-list", "excluded-org", "ownerless"} {
		t.Run(route, func(t *testing.T) {
			const initial int64 = 5000
			orgID, userID := setupTestOrgUser(t, pool, initial, 0, "warn", initial, 0, "warn")
			var tenant, owner string
			require.NoError(t, pool.QueryRow(ctx, "SELECT tenant_id,username FROM users WHERE id=$1", userID).Scan(&tenant, &owner))
			t.Cleanup(func() {
				for _, q := range []string{"DELETE FROM credit_ledger_hot WHERE tenant_id=$1", "DELETE FROM credit_ledger WHERE tenant_id=$1", "DELETE FROM maas_credit_consumption_buckets WHERE tenant_id=$1", "DELETE FROM tenant_credit_wallets WHERE tenant_id=$1"} {
					_, err := pool.Exec(ctx, q, tenant)
					if err != nil {
						t.Error(err)
					}
				}
			})
			_, err := pool.Exec(ctx, "INSERT INTO tenant_credit_wallets(tenant_id,balance_credits,purchased_balance) VALUES($1,$2,$2)", tenant, initial)
			require.NoError(t, err)
			tenantBalance := initial
			if route == "ownerless" {
				owner = ""
				tenantBalance = 1
				_, err = pool.Exec(ctx, `UPDATE tenant_credit_wallets SET purchased_balance=1,balance_credits=1,
                          credit_limit_credits=0,credit_policy='block' WHERE tenant_id=$1`, tenant)
				require.NoError(t, err)
				require.NoError(t, NewService(pool).PreCheckCredits(ctx, tenant))
			}
			flags := threeTierEnabledSettings()
			switch route {
			case "disabled":
				flags = nil
			case "observe":
				flags["billing.three_tier_observe_only"] = []byte("true")
			case "not-on-list":
				flags["billing.three_tier_tenant_whitelist"] = []byte(`"another-tenant"`)
			case "excluded-org":
				flags["billing.three_tier_org_blacklist"] = []byte(fmt.Sprintf(`"%d"`, orgID))
			}
			installThreeTierSettings(t, flags)
			svc := NewService(pool)
			var amount int64
			for replay := 0; replay < 2; replay++ {
				charged, rate, err := svc.ChargeRequestMultimodalWithMultiplier(ctx, tenant, owner, tenant+"-asr", "", TokenUsage{AudioSeconds: 3.25}, 1)
				require.NoError(t, err)
				require.Equal(t, 1.0, rate)
				require.Positive(t, charged)
				if replay == 0 {
					amount = charged
				} else {
					require.Equal(t, amount, charged)
				}
			}
			lower, entries := initial, 1
			if route == "enabled" {
				lower -= amount
				entries = 3
			}
			if route == "ownerless" {
				require.Greater(t, amount, tenantBalance)
				require.ErrorAs(t, svc.PreCheckCredits(ctx, tenant), new(*InsufficientCreditsError))
			}
			require.Equal(t, tenantBalance-amount, getWalletBalance(t, pool, "tenant", tenant))
			require.Equal(t, lower, getWalletBalance(t, pool, "org", orgID))
			require.Equal(t, lower, getWalletBalance(t, pool, "user", userID))
			require.Equal(t, entries, countLedgerEntries(t, pool, tenant+"-asr"))
			var bucketCount int64
			require.NoError(t, pool.QueryRow(ctx, "SELECT SUM(request_count) FROM maas_credit_consumption_buckets WHERE tenant_id=$1", tenant).Scan(&bucketCount))
			require.Equal(t, int64(1), bucketCount)
		})
	}
}
