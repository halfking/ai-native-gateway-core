package maas

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestChargeRequest_IdempotentConcurrentReplay_RealDB verifies that two
// terminal replays for one tenant/request debit once and return the same
// aggregate even when the first debit is split across ledger pools.
func TestChargeRequest_IdempotentConcurrentReplay_RealDB(t *testing.T) {
	dsn := os.Getenv("TEST_MAAS_CHARGE_IDEMPOTENCY_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_MAAS_CHARGE_IDEMPOTENCY_DATABASE_URL not set — charge idempotency requires a dedicated *_test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	var database string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&database); err != nil {
		t.Fatalf("current_database: %v", err)
	}
	if !strings.HasSuffix(database, "_test") {
		t.Fatalf("refusing to write billing rows in %q; dedicated *_test database required", database)
	}

	stamp := time.Now().UnixNano()
	tenant := fmt.Sprintf("t_charge_replay_%d", stamp)
	requestID := fmt.Sprintf("req_charge_replay_%d", stamp)
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (code, name) VALUES ($1, $1)`, tenant); err != nil {
		t.Fatalf("create test tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_credit_wallets (tenant_id, granted_balance, purchased_balance, balance_credits)
		VALUES ($1, 1, 1999999, 2000000)
	`, tenant); err != nil {
		t.Fatalf("create test wallet: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		_, _ = pool.Exec(cctx, `DELETE FROM credit_ledger_hot WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2`, tenant, requestID)
		_, _ = pool.Exec(cctx, `DELETE FROM maas_credit_consumption_buckets WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(cctx, `DELETE FROM tenant_credit_wallets WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(cctx, `DELETE FROM tenants WHERE code = $1`, tenant)
	})

	svc := NewService(pool)
	usage := TokenUsage{PromptTokens: 100000}
	// Reject only this test tenant's bucket write, after the service has staged
	// wallet and ledger mutations. The entire charge must remain retryable.
	constraint := fmt.Sprintf("charge_bucket_test_%d", stamp)
	if _, err := pool.Exec(ctx, fmt.Sprintf(`ALTER TABLE maas_credit_consumption_buckets
		ADD CONSTRAINT %s CHECK (tenant_id <> '%s') NOT VALID`, constraint, tenant)); err != nil {
		t.Fatalf("add test bucket constraint: %v", err)
	}
	dropConstraint := `ALTER TABLE maas_credit_consumption_buckets DROP CONSTRAINT IF EXISTS ` + constraint
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		_, _ = pool.Exec(cctx, dropConstraint)
	})
	if charged, err := svc.ChargeRequestMultimodal(ctx, tenant, requestID, "", usage); charged != 0 || err == nil || !strings.Contains(err.Error(), "post request consumption bucket") {
		t.Fatalf("bucket rejection charged=%d err=%v", charged, err)
	}
	var afterFailureBalance int64
	var afterFailurePostings int
	if err := pool.QueryRow(ctx, `SELECT balance_credits,
		(SELECT count(*) FROM credit_ledger_with_current_month WHERE tenant_id=$1 AND ref_type='request' AND ref_id=$2)
		FROM tenant_credit_wallets WHERE tenant_id=$1`, tenant, requestID).Scan(&afterFailureBalance, &afterFailurePostings); err != nil {
		t.Fatalf("read ledger and wallet after bucket rejection: %v", err)
	}
	if afterFailureBalance != 2000000 || afterFailurePostings != 0 {
		t.Fatalf("bucket rejection left balance=%d postings=%d", afterFailureBalance, afterFailurePostings)
	}
	if _, err := pool.Exec(ctx, dropConstraint); err != nil {
		t.Fatalf("remove test bucket constraint: %v", err)
	}

	var wg sync.WaitGroup
	results := make(chan int64, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			charged, err := svc.ChargeRequestMultimodal(ctx, tenant, requestID, "", usage)
			results <- charged
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("charge replay: %v", err)
		}
	}
	var first int64
	for charged := range results {
		if charged <= 0 {
			t.Fatalf("charged=%d, want positive amount", charged)
		}
		if first == 0 {
			first = charged
		} else if charged != first {
			t.Fatalf("replay returned %d, first charge was %d", charged, first)
		}
	}

	var posted int64
	var rows int
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(-amount), 0)::bigint, COUNT(*)
		FROM credit_ledger_with_current_month
		WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
		  AND entry_type = 'consume' AND amount < 0
	`, tenant, requestID).Scan(&posted, &rows); err != nil {
		t.Fatalf("read posted ledger: %v", err)
	}
	if posted != first {
		t.Fatalf("posted total=%d, returned=%d", posted, first)
	}
	if rows != 2 {
		t.Fatalf("consume rows=%d; want one posting for each wallet pool", rows)
	}
	var grantedBalanceAfter, purchasedBalanceAfter int64
	if err := pool.QueryRow(ctx, `
		SELECT max(balance_after) FILTER (WHERE pool = 'granted'),
		       max(balance_after) FILTER (WHERE pool = 'purchased')
		FROM credit_ledger_with_current_month
		WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2 AND entry_type = 'consume'
	`, tenant, requestID).Scan(&grantedBalanceAfter, &purchasedBalanceAfter); err != nil {
		t.Fatalf("read ledger balances: %v", err)
	}
	if grantedBalanceAfter != 1999999 || purchasedBalanceAfter != 2000000-first {
		t.Fatalf("ledger balance_after granted=%d purchased=%d, want %d and %d",
			grantedBalanceAfter, purchasedBalanceAfter, 1999999, 2000000-first)
	}
	var balance int64
	if err := pool.QueryRow(ctx, `SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id = $1`, tenant).Scan(&balance); err != nil {
		t.Fatalf("read balance: %v", err)
	}
	if balance != 2000000-first {
		t.Fatalf("balance=%d; want initial balance minus one charge (%d)", balance, 2000000-first)
	}
	var bucketCredits, bucketRequests int64
	var utcHour bool
	if err := pool.QueryRow(ctx, `SELECT COALESCE(sum(credits), 0), COALESCE(sum(request_count), 0),
		COALESCE(bool_and(bucket_start = date_trunc('hour', bucket_start, 'UTC')), false)
		FROM maas_credit_consumption_buckets WHERE tenant_id=$1`, tenant).Scan(&bucketCredits, &bucketRequests, &utcHour); err != nil {
		t.Fatalf("read consumption bucket: %v", err)
	}
	if bucketCredits != first || bucketRequests != 1 || !utcHour {
		t.Fatalf("consumption bucket has %d credits and %d requests, UTC hour=%t, want %d and 1 on a UTC hour", bucketCredits, bucketRequests, utcHour, first)
	}
}

func TestAsyncDeductCredits_PoolBalancesAndReplay_RealDB(t *testing.T) {
	dsn := os.Getenv("TEST_MAAS_CHARGE_IDEMPOTENCY_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_MAAS_CHARGE_IDEMPOTENCY_DATABASE_URL to a dedicated *_test database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("connect to billing fixture:", err)
	}
	t.Cleanup(pool.Close)
	var database string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil || !strings.HasSuffix(database, "_test") {
		t.Fatalf("dedicated *_test database required: %q, %v", database, err)
	}
	stamp := time.Now().UnixNano()
	tenant, requestID := fmt.Sprintf("async-split-%d", stamp), fmt.Sprintf("split-request-%d", stamp)
	const owner = "fixture-payer"
	var planID int
	if err := pool.QueryRow(ctx, `INSERT INTO subscription_plans (code, tier, name, price_cents, monthly_credits)
		VALUES ($1, 'basic', $1, 0, 2) RETURNING id`, tenant).Scan(&planID); err != nil {
		t.Fatal("seed subscription plan:", err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, query := range []string{
			"DELETE FROM credit_ledger_hot WHERE tenant_id=$1",
			"DELETE FROM credit_ledger WHERE tenant_id=$1",
			"DELETE FROM maas_credit_consumption_buckets WHERE tenant_id=$1",
			"DELETE FROM tenant_subscriptions WHERE tenant_id=$1",
			"DELETE FROM tenant_credit_wallets WHERE tenant_id=$1",
			"DELETE FROM tenants WHERE code=$1",
			"DELETE FROM subscription_plans WHERE code=$1",
		} {
			if _, err := pool.Exec(cleanup, query, tenant); err != nil {
				t.Error("cleanup billing fixture:", err)
			}
		}
	})
	if _, err := pool.Exec(ctx, "INSERT INTO tenants (code, name) VALUES ($1, $1)", tenant); err != nil {
		t.Fatal("seed tenant:", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_credit_wallets
		(tenant_id, granted_balance, purchased_balance, balance_credits) VALUES ($1, 3, 2, 5)`, tenant); err != nil {
		t.Fatal("seed wallet:", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_subscriptions (tenant_id, plan_id, period_start, period_end, quota_remaining)
		VALUES ($1, $2, now()-interval '1 hour', now()+interval '1 hour', 2)`, tenant, planID); err != nil {
		t.Fatal("seed quota:", err)
	}

	svc := NewService(pool)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			charged, err := svc.DeductCreditsWithDetail(ctx, tenant, owner, requestID, 9, []byte(`{"rate_multiplier":1}`))
			if err != nil || charged != 9 {
				results <- fmt.Errorf("async debit returned %d, %v; want 9", charged, err)
				return
			}
			results <- nil
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	type posting struct {
		pool            string
		amount, balance int64
	}
	want := []posting{{"subscription_quota", -2, 5}, {"granted", -3, 2}, {"purchased", -4, -2}}
	rows, err := pool.Query(ctx, `SELECT pool, amount, balance_after, owner_user, detail->>'rate_multiplier', source_arm
		FROM credit_ledger_with_current_month WHERE tenant_id=$1 AND ref_type='request' AND ref_id=$2 ORDER BY id`, tenant, requestID)
	if err != nil {
		t.Fatal("read split ledger:", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var got posting
		var payer, rate, arm string
		if err := rows.Scan(&got.pool, &got.amount, &got.balance, &payer, &rate, &arm); err != nil {
			t.Fatal("scan split ledger:", err)
		}
		if count >= len(want) || got != want[count] || payer != owner || rate != "1" || arm != "hot" {
			t.Fatalf("unexpected posting %d: %+v payer=%q rate=%q arm=%q", count, got, payer, rate, arm)
		}
		count++
	}
	if err := rows.Err(); err != nil || count != len(want) {
		t.Fatalf("read %d postings, err=%v; want %d", count, err, len(want))
	}
	var granted, purchased, total, quota, bucketCredits, requests int64
	err = pool.QueryRow(ctx, `SELECT w.granted_balance, w.purchased_balance, w.balance_credits, s.quota_remaining,
		b.credits, b.request_count FROM tenant_credit_wallets w
		JOIN tenant_subscriptions s ON s.tenant_id=w.tenant_id
		JOIN maas_credit_consumption_buckets b ON b.tenant_id=w.tenant_id WHERE w.tenant_id=$1`, tenant).
		Scan(&granted, &purchased, &total, &quota, &bucketCredits, &requests)
	if err != nil || granted != 0 || purchased != -2 || total != -2 || quota != 0 || bucketCredits != 9 || requests != 1 {
		t.Fatalf("final wallet or bucket mismatch: %d %d %d %d %d %d, %v", granted, purchased, total, quota, bucketCredits, requests, err)
	}
}
