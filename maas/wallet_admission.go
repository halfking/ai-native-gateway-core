package maas

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// A posted request has already changed the balance, including a split debit
// or a tenant-only settlement. A final uncharged request has no debit to wait
// for. Only the latest revision of the canonical event can release a hold.
const releaseWalletHoldsSQL = `DELETE FROM wallet_credit_reservations r
 WHERE r.tenant_id=$1 AND r.scope=$2 AND r.subject_key=$3 AND (
   r.expires_at<=now()
   OR EXISTS (SELECT 1 FROM credit_ledger_with_current_month l
     WHERE l.tenant_id=r.tenant_id AND l.ref_type='request' AND l.ref_id=r.request_id
       AND l.entry_type='consume' AND l.amount<0)
   OR EXISTS (SELECT 1 FROM usage_facts z JOIN stats_event_dedup d
       ON d.event_id=z.event_id AND d.occurred_at=z.occurred_at
     WHERE z.tenant_id=r.tenant_id AND z.request_id=r.request_id AND z.credits_charged=0
       AND z.occurred_at>=now()-interval '1 day' AND z.occurred_at<now()+interval '1 day'
       AND NOT EXISTS (SELECT 1 FROM usage_facts newer
         WHERE newer.event_id=z.event_id AND newer.occurred_at=z.occurred_at AND newer.revision>z.revision
           AND newer.occurred_at>=now()-interval '1 day' AND newer.occurred_at<now()+interval '1 day'))
 )`

// A read-only inquiry has no request ID. An unlimited credit line never
// blocks for insufficient funds and needs no serialized admission.
func (s *Service) admitWallet(ctx context.Context, tenant, scope string, id int, requestID string, d *BillingDecision) *BillingDecision {
	if tenant == "" || requestID == "" || !d.Allow || !d.boundedWallet || d.EstimatedCost <= 0 {
		return d
	}
	checked, err := s.holdWallet(ctx, tenant, scope, id, requestID, d.EstimatedCost)
	if err != nil {
		// Older installations still enforce the ordinary balance decision.
		if !isUndefinedTableErr(err) {
			slog.Warn("wallet reservation unavailable, using checked balance", "scope", scope, "request_id", requestID, "error", err)
		}
		return d
	}
	if checked.Allow {
		release := func() { s.cancelCreditReservations(ctx, tenant, requestID) }
		setPeriodCleanup(ctx, requestID, &release)
	}
	return checked
}

// Acquire the same locks, in the same order, as settlement. In READ COMMITTED
// the next statement sees the prior applicant's reservation or its debit.
// No lock is held while the provider runs.
func (s *Service) holdWallet(ctx context.Context, tenant, scope string, id int, requestID string, estimate int64) (*BillingDecision, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var balance, quota, pending int64
	var limit *int64
	var policy string
	key := strconv.Itoa(id)
	var row pgx.Row
	switch scope {
	case "tenant":
		key = tenant
		_, quota, err = s.activeSubscriptionQuota(ctx, tx, tenant)
		if err != nil {
			return nil, err
		}
		row = tx.QueryRow(ctx, `SELECT balance_credits,credit_limit_credits,credit_policy
    FROM tenant_credit_wallets WHERE tenant_id=$1 FOR UPDATE`, tenant)
	case "org":
		row = tx.QueryRow(ctx, `SELECT balance_credits,credit_limit_credits,credit_policy
    FROM org_credit_wallets WHERE tenant_id=$1 AND org_id=$2 FOR UPDATE`, tenant, id)
	case "user":
		row = tx.QueryRow(ctx, `SELECT balance_credits,credit_limit_credits,credit_policy
    FROM user_credit_wallets WHERE tenant_id=$1 AND user_id=$2 FOR UPDATE`, tenant, id)
	default:
		return nil, fmt.Errorf("unknown wallet scope %q", scope)
	}
	err = row.Scan(&balance, &limit, &policy)
	// A new tenant may have a subscription before its wallet is initialized.
	if errors.Is(err, pgx.ErrNoRows) && scope == "tenant" && quota > 0 {
		policy = "block"
		limit = new(int64)
	} else if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, releaseWalletHoldsSQL, tenant, scope, key); err != nil {
		return nil, err
	}
	err = tx.QueryRow(ctx, `SELECT LEAST(COALESCE(sum(credits),0),9223372036854775807)::bigint
    FROM wallet_credit_reservations
    WHERE tenant_id=$1 AND scope=$2 AND subject_key=$3 AND request_id<>$4`, tenant, scope, key, requestID).Scan(&pending)
	if err != nil {
		return nil, err
	}
	d := walletDecision(balance, limit, policy, quota, pending+min(estimate, math.MaxInt64-pending))
	d.EstimatedCost = estimate
	if pending > math.MaxInt64-estimate {
		d.Allow, d.Policy, d.Reason = false, "block", "pending estimates exceed the supported balance range"
	}
	if d.Allow {
		now := time.Now().UTC()
		if _, err = tx.Exec(ctx, `INSERT INTO wallet_credit_reservations
   (tenant_id,scope,subject_key,request_id,credits,started_at,expires_at)
   VALUES ($1,$2,$3,$4,$5,$6,$7)
   ON CONFLICT (tenant_id,scope,subject_key,request_id) DO UPDATE
     SET credits=GREATEST(wallet_credit_reservations.credits,EXCLUDED.credits)`,
			tenant, scope, key, requestID, estimate, now, now.Add(creditHoldLifetime)); err != nil {
			return nil, err
		}
	} else if pending > 0 {
		d.Reason = fmt.Sprintf("%s (in-flight estimates: %d)", d.Reason, pending)
	}
	return d, tx.Commit(ctx)
}
