package maas

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWalletAdmissionInactiveOwnerAndDefaultOrg(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	check := func(sql string, denied bool) {
		t.Helper()
		_, err := s.pool.Exec(ctx, sql)
		require.NoError(t, err)
		d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "probe", 1)
		require.NoError(t, err)
		require.Equal(t, denied, d != nil && !d.Allow, "after %s", sql)
	}
	check("UPDATE pg_temp.users SET enabled=false WHERE id=17", true)
	check("UPDATE pg_temp.users SET enabled=true WHERE id=17", false)
	check("UPDATE pg_temp.organizations SET enabled=false WHERE id=8", true)
	check("UPDATE pg_temp.users SET org_id=NULL WHERE id=17", false)
	check("UPDATE pg_temp.organizations SET is_default=true WHERE id=8", true)
	check("UPDATE pg_temp.organizations SET enabled=true WHERE id=8", false)
	check("UPDATE pg_temp.org_credit_wallets SET balance_credits=0 WHERE org_id=8", true)
	check("INSERT INTO pg_temp.organizations VALUES(90,'other',false,true); UPDATE pg_temp.users SET org_id=90 WHERE id=17", true)
	check("UPDATE pg_temp.users SET org_id=999 WHERE id=17", true)
}

// Recheck membership at settlement in case of a transfer during the request.
func TestWalletAdmissionSettlementRejectsForeignOrg(t *testing.T) {
	s := quotaTestService(t)
	ctx := t.Context()
	_, err := s.pool.Exec(ctx, `
		UPDATE pg_temp.organizations SET is_default=true WHERE id=8;
		INSERT INTO pg_temp.organizations VALUES(90,'other',false,true);
		UPDATE pg_temp.users SET org_id=90 WHERE id=17`)
	require.NoError(t, err)
	uid, org, err := s.resolveUserOrgWithDefault(ctx, s.pool, "sample", "ada")
	require.Error(t, err)
	require.Equal(t, 17, uid)
	require.Zero(t, org, "do not debit a foreign wallet or silently substitute the default")
}

// Like two gateways, use independent services with only PostgreSQL in common.
func TestWalletAdmissionOneRemainingCharge(t *testing.T) {
	for _, table := range []string{"tenant_credit_wallets", "org_credit_wallets", "user_credit_wallets"} {
		t.Run(table, func(t *testing.T) {
			s := quotaTestService(t)
			ctx := context.Background()
			_, err := s.pool.Exec(ctx, "UPDATE pg_temp."+table+" SET balance_credits=20, credit_limit_credits=5, credit_policy='warn'")
			require.NoError(t, err)
			check := func(id string, cost int64, allow bool) {
				t.Helper()
				d, err := NewService(s.pool).PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", id, cost)
				require.NoError(t, err)
				require.Equal(t, allow, d == nil || d.Allow, "request=%s decision=%+v", id, d)
			}
			check("paid", 25, true)
			check("paid", 25, true)
			check("racing", 1, false)
			// An actual charge replaces the held estimate. A non-billable failure
			// releases its estimate without a wallet posting or a 15 minute wait.
			_, err = s.pool.Exec(ctx, "UPDATE pg_temp."+table+" SET balance_credits=10")
			require.NoError(t, err)
			_, err = s.pool.Exec(ctx, `INSERT INTO credit_ledger_with_current_month(tenant_id,ref_type,ref_id,entry_type,pool,amount)
                          VALUES('sample','request','paid','consume','purchased',-10)`)
			require.NoError(t, err)
			check("failed", 15, true)
			check("waiting", 1, false)
			_, err = s.pool.Exec(ctx, `INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,credits_charged)
      VALUES (1,'bad',1,now(),'sample','failed',0);
      INSERT INTO stats_event_dedup(event_id,occurred_at) SELECT event_id,occurred_at FROM usage_facts`)
			require.NoError(t, err)
			check("recovered", 15, true)
			check("next", 1, false)
			_, err = s.pool.Exec(ctx, `UPDATE pg_temp.wallet_credit_reservations SET expires_at=now()-interval '1 second'`)
			require.NoError(t, err)
			check("after-expiry", 15, true)
		})
	}
}

func TestWalletAdmissionNoHoldsAfterRejection(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `INSERT INTO period_quota_policies(scope,subject_key,period,enabled,limit_credits,overage_policy)
  VALUES ('tenant','sample','daily',true,75,'block'),('org','8','weekly',true,75,'block');
  UPDATE pg_temp.user_credit_wallets SET balance_credits=0`)
	require.NoError(t, err)
	d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "no-credit", 20)
	require.NoError(t, err)
	require.NotNil(t, d)
	require.False(t, d.Allow)
	empty := func() {
		t.Helper()
		var n int
		require.NoError(t, s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM wallet_credit_reservations)
       + (SELECT count(*) FROM period_quota_reservations)`).Scan(&n))
		require.Zero(t, n)
	}
	empty()
	_, err = s.pool.Exec(ctx, `UPDATE pg_temp.user_credit_wallets SET balance_credits=50`)
	require.NoError(t, err)
	req, finish := TrackPeriodAdmission(ctx, "invalid-body")
	d, err = s.PreCheckOrgAndUserForOwnerWithRequest(req, "sample", "ada", "invalid-body", 20)
	require.NoError(t, err)
	require.True(t, d == nil || d.Allow)
	finish()
	finish()
	empty()
}

func TestWalletAdmissionSubscriptionAndUnlimited(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `UPDATE pg_temp.tenant_credit_wallets SET balance_credits=5;
   INSERT INTO tenant_subscriptions(id,tenant_id,status,quota_remaining,period_start,period_end)
    VALUES(1,'sample','active',20,now()-interval '1 hour',now()+interval '1 hour')`)
	require.NoError(t, err)
	for _, id := range []string{"pass", "blocked"} {
		d, err := s.PreCheckBalanceWithRequestID(ctx, "sample", id, 25)
		require.NoError(t, err)
		require.Equal(t, id == "pass", d.Allow)
	}
	_, err = s.pool.Exec(ctx, `UPDATE pg_temp.tenant_credit_wallets SET credit_policy='warn',credit_limit_credits=NULL`)
	require.NoError(t, err)
	d, err := s.PreCheckBalanceWithRequestID(ctx, "sample", "uncapped", 80)
	require.NoError(t, err)
	require.True(t, d.Allow)
	var n int
	require.NoError(t, s.pool.QueryRow(ctx, "SELECT count(*) FROM wallet_credit_reservations WHERE request_id='uncapped'").Scan(&n))
	require.Zero(t, n)
}
