package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"

	"github.com/jackc/pgx/v5"
)

var (
	errWalletBalanceConflict = errors.New("wallet balance changed concurrently")
	errWalletReceiptConflict = errors.New("this top-up receipt has already been used with a different amount")
	errWalletOverflow        = errors.New("wallet balance or ledger amount is outside the supported range")
)

func walletOperator(r *http.Request) string {
	if r != nil {
		if ac := GetAuthContext(r); ac != nil {
			return ac.Username
		}
	}
	return ""
}

// Serialize deposits, absolute adjustments and request charges on the same row.
// Receipt lookup must follow the lock so concurrent retries see the first commit.
func (a walletTarget) postBalance(ctx context.Context, tx pgx.Tx, p walletPatch, operator string) error {
	var tenantID string
	var old, granted, purchased int64
	pool := a.scope + "_wallet"
	columns := "tenant_id, balance_credits"
	dest := []any{&tenantID, &old}
	if a.scope == "tenant" {
		pool = "purchased"
		columns += ", granted_balance, purchased_balance"
		dest = append(dest, &granted, &purchased)
	}
	if err := tx.QueryRow(ctx, "SELECT "+columns+" FROM "+a.table+a.where+" FOR UPDATE", a.key).Scan(dest...); err != nil {
		return err
	}

	note := fmt.Sprintf("%s_id:%v", a.scope, a.key)
	var next int64
	if p.TopupCredits != nil {
		var posted int64
		err := tx.QueryRow(ctx, `SELECT amount FROM credit_ledger_with_current_month
			WHERE tenant_id = $1 AND pool = $2 AND note = $3 AND ref_type = 'wallet_topup'
			AND ref_id = $4 LIMIT 1`, tenantID, pool, note, p.IdempotencyKey).Scan(&posted)
		switch {
		case err == nil && posted != *p.TopupCredits:
			return errWalletReceiptConflict
		case err == nil:
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if old > math.MaxInt64-*p.TopupCredits {
			return errWalletOverflow
		}
		next = old + *p.TopupCredits
	} else {
		next = *p.BalanceCredits
	}
	// Both the new balance and its signed change must fit a bigint.
	if old < 0 && next > math.MaxInt64+old || old > 0 && next < math.MinInt64+old {
		return errWalletOverflow
	}

	update := "UPDATE " + a.table + " SET balance_credits = $2, updated_at = now()"
	args := []any{a.key, next, old}
	afterGrant := old
	if a.scope == "tenant" {
		// Older administrative edits changed only the displayed total. Reconcile
		// that total on a deliberate balance write, without reviving stale pools.
		if granted < 0 || purchased >= 0 && granted > old {
			granted = max(0, min(granted, old))
		}
		// Align decreases with charging: use grants first, then paid credits.
		// A deposit always goes to the purchased pool and can pay down debt.
		if delta := next - old; delta < 0 {
			change := max(delta, -granted)
			afterGrant += change
			granted += change
		}
		if next < math.MinInt64+granted {
			return errWalletOverflow
		}
		update += ", granted_balance = $4, purchased_balance = $5"
		args = append(args, granted, next-granted)
	}
	tag, err := tx.Exec(ctx, update+a.where+" AND balance_credits = $3", args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errWalletBalanceConflict
	}
	post := func(pool string, before, after int64) error {
		if before == after {
			return nil
		}
		kind, refType, ref := "topup", "wallet_patch", operator
		if after < before {
			kind = "adjust"
		}
		if p.TopupCredits != nil {
			refType, ref = "wallet_topup", p.IdempotencyKey
		}
		detail, err := json.Marshal(map[string]any{
			"source": "admin_wallet_patch", "scope": a.scope, "target_id": a.key,
			"before": before, "after": after, "delta": after - before, "operator": operator,
		})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO credit_ledger_hot (tenant_id, entry_type, amount, balance_after, pool, ref_type, ref_id, note, detail)
			VALUES ($1::text, $2, $3, $4, $5::text, $6, NULLIF($7, ''), $8,
			  CASE WHEN $5::text='user_wallet' THEN $9::jsonb || jsonb_build_object('org_id',
			   (SELECT org_id FROM users WHERE tenant_id=$1::text AND id=($9::jsonb->>'target_id')::bigint))
			  ELSE $9::jsonb END)
		`, tenantID, kind, after-before, after, pool, refType, ref, note, string(detail))
		return err
	}
	if err := post("granted", old, afterGrant); err != nil {
		return err
	}
	return post(pool, afterGrant, next)
}
