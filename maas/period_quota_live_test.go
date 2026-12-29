package maas

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// Temporary tables are private to the single PG session. No gateway fixtures
// or background stats jobs can affect a simulated window boundary.
func quotaTestService(t *testing.T) *Service {
	t.Helper()
	url := os.Getenv("TEST_MAAS_PERIOD_QUOTA_DATABASE_URL")
	if url == "" || testing.Short() {
		t.Skip("set TEST_MAAS_PERIOD_QUOTA_DATABASE_URL to a migrated _test PostgreSQL database")
	}
	cfg, err := pgxpool.ParseConfig(url)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(cfg.ConnConfig.Database, "_test"))
	require.Contains(t, []string{"127.0.0.1", "localhost", "::1"}, cfg.ConnConfig.Host)
	for _, fallback := range cfg.ConnConfig.Fallbacks {
		require.Contains(t, []string{"127.0.0.1", "localhost", "::1"}, fallback.Host)
	}
	cfg.MaxConns = 1
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	for _, table := range []string{"users", "api_keys", "stats_event_dedup", "request_metrics", "usage_facts", "period_quota_policies", "organizations", "tenant_credit_wallets", "org_credit_wallets", "user_credit_wallets", "billing_precheck_log", "tenant_subscriptions", "credit_ledger_with_current_month"} {
		_, err = pool.Exec(ctx, "CREATE TEMP TABLE "+table+" AS TABLE public."+table+" WITH NO DATA")
		require.NoError(t, err)
	}
	_, err = pool.Exec(ctx, `
   INSERT INTO organizations (id,tenant_id,code,name,is_default,enabled,description,created_at,updated_at) 
     VALUES(8,'sample','org-a','Org A',false,true,'',now(),now()),
           (9,'sample','org-b','Org B',false,true,'',now(),now());
   CREATE TEMP TABLE period_quota_reservations(
     tenant_id text NOT NULL, scope text NOT NULL, subject_key text NOT NULL, request_id text NOT NULL,
     credits bigint NOT NULL, started_at timestamptz NOT NULL, expires_at timestamptz NOT NULL,
     PRIMARY KEY(tenant_id,scope,subject_key,request_id));
   CREATE TEMP TABLE wallet_credit_reservations (LIKE period_quota_reservations INCLUDING ALL);
   INSERT INTO users(id,tenant_id,username,org_id,enabled) VALUES (17,'sample','ada',8,true),(18,'sample','bob',9,true);
   INSERT INTO api_keys(id,tenant_id,owner_user) VALUES(5,'sample','ada');
   INSERT INTO tenant_credit_wallets(tenant_id,balance_credits,credit_limit_credits,credit_policy) VALUES ('sample',50,0,'block');
   INSERT INTO org_credit_wallets(org_id,tenant_id,balance_credits,credit_limit_credits,credit_policy) VALUES(8,'sample',50,0,'block');
   INSERT INTO user_credit_wallets(user_id,tenant_id,balance_credits,credit_limit_credits,credit_policy) VALUES(17,'sample',50,0,'block');
 `)
	require.NoError(t, err)
	return NewService(pool)
}

func TestPeriodQuotaFreshConsumptionAndRecovery(t *testing.T) {
	for _, scope := range []struct{ name, subject string }{{"tenant", "sample"}, {"org", "8"}, {"user", "17"}} {
		t.Run(scope.name, func(t *testing.T) {
			s := quotaTestService(t)
			ctx := context.Background()
			exec := func(t *testing.T, sql string, args ...any) {
				t.Helper()
				_, err := s.pool.Exec(ctx, sql, args...)
				require.NoError(t, err)
			}
			exec(t, `INSERT INTO period_quota_policies(scope,subject_key,period,enabled,limit_credits,overage_policy)
            VALUES ($1,$2,'daily',true,25,'block')`, scope.name, scope.subject)
			check := func(t *testing.T, svc *Service, cost int64, policy string) {
				t.Helper()
				decision := svc.preCheckPeriodQuotas(ctx, "sample", 8, 17, true, "request", cost)
				if policy == "" {
					require.Nil(t, decision)
					return
				}
				require.NotNil(t, decision)
				require.Equal(t, policy, decision.Policy)
				require.Equal(t, policy == "warn", decision.Allow)
				require.Contains(t, decision.Reason, "scope="+scope.name)
			}
			check(t, s, 25, "")
			start, _, _ := PeriodWindow("daily", time.Now())
			exec(t, `INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,api_key_id,credits_charged)
      VALUES (1,'e',1,$1,'sample','r',5,25),(2,'e',1,$1::timestamptz+interval '1 minute','sample','r',5,120),
             (3,'prior',1,$1::timestamptz-interval '1 microsecond','sample','p',5,99),
             (4,'next',1,$1::timestamptz+interval '24 hour','sample','n',5,99),
             (5,'other',1,$1,'else','o',5,99)`, start)
			exec(t, `INSERT INTO credit_ledger_with_current_month(tenant_id,ref_type,ref_id,pool,entry_type,note)
               VALUES('sample','request','r','org_wallet','consume','org_id:8')`)
			exec(t, `INSERT INTO stats_event_dedup(event_id,occurred_at) SELECT event_id,occurred_at FROM usage_facts WHERE fact_id<>2`)
			t.Run("fresh-on-next-request", func(t *testing.T) { check(t, s, 1, "block") })
			t.Run("zero-estimate", func(t *testing.T) { check(t, NewService(s.pool), 0, "block") })
			t.Run("estimate-overflow", func(t *testing.T) { check(t, NewService(s.pool), math.MaxInt64, "block") })
			exec(t, `UPDATE period_quota_policies SET limit_credits=26`)
			check(t, NewService(s.pool), 1, "")
			exec(t, `UPDATE period_quota_policies SET limit_credits=24,overage_policy='warn'`)
			check(t, NewService(s.pool), 0, "warn")
			exec(t, `UPDATE period_quota_policies SET overage_policy='block'`)
			t.Run("historical-membership", func(t *testing.T) {
				exec(t, `INSERT INTO request_metrics(source_fact_id,fact_request_id,occurred_at,tenant_id,api_key_owner_user,org_id)
           VALUES(1,'r',$1,'sample','ada','8')`, start)
				exec(t, `UPDATE users SET org_id=9 WHERE id=17; UPDATE api_keys SET owner_user='bob'`)
				check(t, NewService(s.pool), 0, "block")
				if scope.name != "tenant" {
					exec(t, `UPDATE period_quota_policies SET subject_key=CASE scope WHEN 'org' THEN '9' ELSE '18' END`)
					require.Nil(t, NewService(s.pool).preCheckPeriodQuotas(ctx, "sample", 9, 18, true, "bob", 0), "new subjects did not incur historical charges")
					exec(t, `UPDATE period_quota_policies SET subject_key=$1`, scope.subject)
				}
			})
			exec(t, `UPDATE period_quota_policies SET enabled=false`)
			check(t, s, 1, "")
			exec(t, `UPDATE period_quota_policies SET enabled=true, limit_credits=0`)
			check(t, s, 1, "")
		})
	}
}

// At midnight on a Monday that is also the first of the month, all three
// windows start together and end independently. A correction supersedes only
// its matching event, even when the timestamp is unchanged.
func TestPeriodQuotaUTCWindowRollover(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `
   INSERT INTO usage_facts(event_id,revision,tenant_id,occurred_at,credits_charged) VALUES
    ('old',1,'sample','2026-05-31 23:59:59+00',150),
    ('d',1,'sample','2026-06-01 00:00:00+00',999),
    ('d',2,'sample','2026-06-01 00:00:00+00',10),
    ('w',1,'sample','2026-06-02 00:00:00+00',20),
    ('m',1,'sample','2026-06-08 00:00:00+00',30),
    ('n',1,'sample','2026-07-01 00:00:00+00',40);
   INSERT INTO stats_event_dedup SELECT DISTINCT event_id,occurred_at FROM usage_facts;`)
	require.NoError(t, err)
	for _, tc := range []struct {
		when             string
		day, week, month int64
	}{
		{"2026-06-01T07:59:59+08:00", 150, 150, 150},
		{"2026-06-01T08:00:00+08:00", 10, 30, 60},
		{"2026-06-02T00:00:00Z", 20, 30, 60},
		{"2026-06-08T00:00:00Z", 30, 30, 60},
		{"2026-07-01T00:00:00Z", 40, 40, 40},
	} {
		now, err := time.Parse(time.RFC3339, tc.when)
		require.NoError(t, err)
		got, err := ReadPeriodQuotaUsage(ctx, s.pool, "tenant", "sample", 0, 0, []string{"daily", "weekly", "monthly"}, now)
		require.NoError(t, err)
		require.Equal(t, map[string]int64{"daily": tc.day, "weekly": tc.week, "monthly": tc.month}, got, tc.when)
	}
}

func TestPeriodQuotaHistoricalOrgEvidence(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `
  INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,api_key_id,credits_charged)
   VALUES(1,'e1',1,now(),'sample','r1',5,20),
         (2,'e2',1,now(),'sample','r2',5,30),
         (3,'e3',1,now(),'sample','r3',5,40);
  INSERT INTO stats_event_dedup SELECT event_id,occurred_at FROM usage_facts;
  INSERT INTO request_metrics(source_fact_id,fact_request_id,occurred_at,tenant_id,api_key_owner_user,org_id)
    VALUES(1,'r1',now(),'sample','ada','8');
  INSERT INTO credit_ledger_with_current_month(tenant_id,ref_type,ref_id,pool,entry_type,note)
    VALUES('sample','request','r1','org_wallet','consume','org_id:9'),
          ('sample','request','r2','org_wallet','consume','org_id:9'),
          ('else','request','r3','org_wallet','consume','org_id:8');
  UPDATE users SET org_id=9 WHERE id=17;`)
	require.NoError(t, err)
	for _, tc := range []struct {
		scope string
		org   int
		want  int64
	}{
		{"org", 8, 20}, {"org", 9, 30}, {"user", 8, 20}, {"user", 9, 30}, {"user", 0, 90},
	} {
		got, err := ReadPeriodQuotaUsage(ctx, s.pool, tc.scope, "sample", tc.org, 17, []string{"daily"}, time.Now())
		require.NoError(t, err)
		require.Equal(t, tc.want, got["daily"], "scope %s org %d", tc.scope, tc.org)
	}
}

func TestQuotaUsageBeforeProjectionUsesSettledOwner(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `
	INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,api_key_id,credits_charged)
		VALUES(1,'new',1,now(),'sample','debit',5,20);
	INSERT INTO stats_event_dedup SELECT event_id,occurred_at FROM usage_facts;
	INSERT INTO credit_ledger_with_current_month(tenant_id,ref_type,ref_id,pool,entry_type,owner_user,detail)
		VALUES('sample','request','debit','granted','consume','ada','{"org_id":8}'),
		      ('other','request','debit','granted','consume','bob','{"org_id":9}');
	UPDATE users SET org_id=9 WHERE id=17;
	UPDATE api_keys SET owner_user='bob';`)
	require.NoError(t, err)
	for _, tc := range []struct {
		org, user int
		want      int64
	}{{8, 17, 20}, {9, 18, 0}, {0, 17, 20}} {
		got, err := ReadPeriodQuotaUsage(ctx, s.pool, "user", "sample", tc.org, tc.user, []string{"daily"}, time.Now())
		require.NoError(t, err)
		require.Equal(t, tc.want, got["daily"])
	}
}

func TestSettlementOrgPreservesPricing(t *testing.T) {
	detail := []byte(`{"rate":999999999999999999.999,"tokens":10}`)
	require.Equal(t, `{"org_id":8,"rate":999999999999999999.999,"tokens":10}`, string(withSettlementScope(detail, 8, 0)))
	require.Equal(t, `{"org_id":8}`, string(withSettlementScope(nil, 8, 0)))
	require.Nil(t, withSettlementScope(nil, 0, 0))
	require.JSONEq(t, `{"org_id":8,"settlement_user_id":9}`, string(withSettlementScope(nil, 8, 9)))
}

func TestSubscriptionNotAvailableBeforeItsStart(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `UPDATE tenant_credit_wallets SET balance_credits=0;
	 INSERT INTO tenant_subscriptions(id,tenant_id,status,period_start,period_end,quota_remaining)
	 VALUES (21,'sample','active',now()+interval '1 day',now()+interval '31 days',900),
	        (22,'sample','active',now()-interval '1 day',now()+interval '1 day',7),
	        (23,'sample','active',now()-interval '2 days',now(),1100)`)
	require.NoError(t, err)
	d, err := s.tenantWalletDecision(ctx, "sample", 8)
	require.NoError(t, err)
	require.False(t, d.Allow, "future subscription must not fund current requests")
	tx, err := s.pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	id, quota, err := s.activeSubscriptionQuota(ctx, tx, "sample")
	require.NoError(t, err)
	require.Equal(t, 22, id)
	require.Equal(t, int64(7), quota)
	_, err = tx.Exec(ctx, `UPDATE tenant_subscriptions SET period_end=now() WHERE id=22;
	    UPDATE tenant_subscriptions SET period_start=now() WHERE id=21`)
	require.NoError(t, err)
	id, quota, err = s.activeSubscriptionQuota(ctx, tx, "sample")
	require.NoError(t, err)
	require.Equal(t, 21, id)
	require.Equal(t, int64(900), quota)
}

func TestQuotaHistoryDoesNotFollowReusedUsername(t *testing.T) {
	s := quotaTestService(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `
 INSERT INTO usage_facts(fact_id,event_id,revision,occurred_at,tenant_id,request_id,api_key_id,credits_charged)
 VALUES (1,'new',1,now(),'sample','debit',5,20),(2,'prior',1,now(),'sample','unposted',5,10);
 INSERT INTO stats_event_dedup SELECT event_id,occurred_at FROM usage_facts;
 INSERT INTO credit_ledger_with_current_month(tenant_id,ref_type,ref_id,pool,entry_type,note,owner_user)
 VALUES('sample','request','debit','user_wallet','consume','user_id:17','ada');
 UPDATE users SET id=19, created_at=now()+interval '1 hour' WHERE id=17`)
	require.NoError(t, err)
	got, err := ReadPeriodQuotaUsage(ctx, s.pool, "user", "sample", 0, 19, []string{"daily"}, time.Now())
	require.NoError(t, err)
	require.Zero(t, got["daily"])
}
