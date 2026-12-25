package maas

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestPeriodAdmissionReportsOneDecisionPerScope(t *testing.T) {
	s := quotaTestService(t)
	ctx := t.Context()
	for _, subject := range []struct{ scope, key string }{{"tenant", "sample"}, {"org", "8"}, {"user", "17"}} {
		for _, policy := range []string{"warn", "block"} {
			t.Run(subject.scope+"/"+policy, func(t *testing.T) {
				_, err := s.pool.Exec(ctx, "DELETE FROM pg_temp.period_quota_policies")
				require.NoError(t, err)
				_, err = s.pool.Exec(ctx, `INSERT INTO pg_temp.period_quota_policies
				  (scope,subject_key,period,limit_credits,overage_policy,enabled)
				  VALUES ($1,$2,'daily',1,$3,true)`, subject.scope, subject.key, policy)
				require.NoError(t, err)
				sample := func() [3]float64 {
					return [3]float64{
						testutil.ToFloat64(precheckDecisionsTotal.WithLabelValues(subject.scope, "allow", "allow")),
						testutil.ToFloat64(precheckDecisionsTotal.WithLabelValues(subject.scope, "warn", "allow")),
						testutil.ToFloat64(precheckDecisionsTotal.WithLabelValues(subject.scope, "block", "reject")),
					}
				}
				want := sample()
				if policy == "warn" {
					want[1]++
				} else {
					want[2]++
				}
				d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "measure", 2)
				require.NoError(t, err)
				require.Equal(t, policy == "block", d != nil && !d.Allow)
				require.Equal(t, want, sample(), "counters are allow/warn/reject")
			})
		}
	}
}

func TestPeriodAdmissionProtectsUnsettledRequests(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.pool.Exec(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO period_quota_policies(scope,subject_key,period,enabled,limit_credits,overage_policy)
  VALUES ('tenant','sample','daily',true,25,'block'),('tenant','sample','weekly',true,100,'block')`)
	check := func(id string, cost int64, deny bool) {
		t.Helper()
		d := NewService(s.pool).preCheckPeriodQuotas(ctx, "sample", 0, 0, true, id, cost)
		require.Equal(t, deny, d != nil && !d.Allow, "id=%s decision=%+v", id, d)
	}
	check("first", 25, false)
	check("first", 25, false) // same operation cannot reserve twice
	check("competing", 1, true)
	usage, err := ReadPeriodQuotaUsage(ctx, s.pool, "tenant", "sample", 0, 0, []string{"daily"}, time.Now())
	require.NoError(t, err)
	require.Zero(t, usage["daily"], "reservations are never reportable charges")
	var count int
	require.NoError(t, s.pool.QueryRow(ctx, "SELECT count(*) FROM period_quota_reservations").Scan(&count))
	require.Equal(t, 1, count)
	// The terminal amount, not the estimate, is authoritative.
	exec(`INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,credits_charged)
   VALUES(1,'success',1,now(),'sample','first',10);
   INSERT INTO stats_event_dedup(event_id,occurred_at) SELECT event_id,occurred_at FROM usage_facts`)
	check("second", 15, false)
	check("third", 1, true)
	exec(`INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,credits_charged)
   VALUES(2,'failure',1,now(),'sample','second',0);
   INSERT INTO stats_event_dedup(event_id,occurred_at) SELECT event_id,occurred_at FROM usage_facts WHERE fact_id=2`)
	check("third", 15, false)
	exec(`UPDATE pg_temp.period_quota_reservations SET expires_at=now()-interval '1 second'`)
	check("after-expiry", 15, false)
	exec(`UPDATE pg_temp.period_quota_reservations SET started_at=now()-interval '1 day'`)
	check("after-midnight", 15, false)
	exec(`UPDATE pg_temp.period_quota_policies SET limit_credits=30 WHERE period='weekly'`)
	// Weekly quota still includes active reservations from yesterday (except Monday).
	if time.Now().UTC().Weekday() != time.Monday {
		check("weekly", 1, true)
	}
}

func TestPeriodAdmissionRollbackAndWarn(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `INSERT INTO period_quota_policies(scope,subject_key,period,enabled,limit_credits,overage_policy)
 VALUES ('tenant','sample','weekly',true,50,'block'),('org','8','daily',true,25,'block'),
 ('user','17','monthly',true,20,'block')`)
	require.NoError(t, err)
	d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "lower-denied", 25)
	require.NoError(t, err)
	require.NotNil(t, d)
	require.False(t, d.Allow)
	var count int
	require.NoError(t, s.pool.QueryRow(ctx, "SELECT count(*) FROM period_quota_reservations").Scan(&count))
	require.Zero(t, count)
	d, err = s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "accepted", 20)
	require.NoError(t, err)
	require.True(t, d == nil || d.Allow)
	require.NoError(t, s.pool.QueryRow(ctx, "SELECT count(*) FROM period_quota_reservations").Scan(&count))
	require.Equal(t, 3, count)
	d, err = s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "blocked", 1)
	require.NoError(t, err)
	require.NotNil(t, d)
	require.False(t, d.Allow)
	_, err = s.pool.Exec(ctx, `UPDATE pg_temp.period_quota_policies SET overage_policy='warn'`)
	require.NoError(t, err)
	d, err = s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "warn-only", 30)
	require.NoError(t, err)
	require.True(t, d != nil && d.Allow && d.Policy == "warn")
	require.NoError(t, s.pool.QueryRow(ctx, "SELECT count(*) FROM period_quota_reservations WHERE request_id='warn-only'").Scan(&count))
	require.Zero(t, count)
}

func TestPeriodAdmissionWaitsForLatestOrganizationCharge(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		_, err := s.pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	exec(`INSERT INTO period_quota_policies(scope,subject_key,period,enabled,limit_credits,overage_policy)
  VALUES ('org','8','monthly',true,25,'block')`)
	check := func(id string, estimate int64) *BillingDecision {
		return s.preCheckPeriodQuotas(ctx, "sample", 8, 17, false, id, estimate)
	}
	require.Nil(t, check("a", 20))
	exec(`UPDATE pg_temp.period_quota_reservations SET started_at=now()-interval '50 seconds';
  INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,api_key_id,credits_charged)
  VALUES(1,'correction',1,now(),'sample','a',5,0),(2,'correction',2,now(),'sample','a',5,20);
  INSERT INTO stats_event_dedup(event_id,occurred_at) SELECT event_id,occurred_at FROM usage_facts WHERE fact_id=1`)
	// The corrected charge is not attributable to this organization until
	// either the projection or its wallet posting arrives.
	require.NotNil(t, check("b", 6))
	require.Nil(t, check("c", 5))
	require.NotNil(t, check("d", 1), "admission must not discard a pending organization assignment")
	exec(`INSERT INTO credit_ledger_with_current_month(tenant_id,ref_type,ref_id,pool,entry_type,note)
 VALUES ('sample','request','a','org_wallet','consume','org_id:8')`)
	require.NotNil(t, check("e", 1))
	require.Nil(t, check("c", 5), "the confirmed charge replaces, rather than adds to, its reservation")
}

func TestBlockingPeriodReportsResetWithoutWalletTopup(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `INSERT INTO period_quota_policies(scope,subject_key,period,enabled,limit_credits,overage_policy)
    VALUES ('tenant','sample','weekly',true,2,'block')`)
	require.NoError(t, err)
	d, err := s.PreCheckBalanceWithRequestID(ctx, "sample", "weekly-limit", 3)
	require.NoError(t, err)
	require.NotNil(t, d)
	require.False(t, d.Allow)
	require.NotNil(t, d.PeriodQuota)
	_, end, _ := PeriodWindow("weekly", time.Now())
	require.Equal(t, "tenant", d.PeriodQuota.Scope)
	require.Equal(t, "weekly", d.PeriodQuota.Period)
	require.Equal(t, end, d.PeriodQuota.ResetsAt)
}
