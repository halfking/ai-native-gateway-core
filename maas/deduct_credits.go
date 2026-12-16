package maas

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// DeductCredits 从钱包扣减积分（P0-3方案C，2026-11-26）
//
// 此方法仅扣减钱包余额，不计算积分。用于handler异步扣减场景：
//  1. handler同步计算积分（CalculateCredits）
//  2. 积分写入telemetry（与cost_usd同时写入）
//  3. 异步调用此方法扣减钱包（失败不影响请求完成）
//
// 幂等性保证：
//   - 使用request_id作为幂等键
//   - 如果该请求已扣费，返回已扣除的积分（不重复扣减）
//
// 参数：
//   - ctx: 上下文
//   - tenantID: 租户ID
//   - ownerUser: 请求归属用户
//   - requestID: 请求ID（幂等键）
//   - credits: 要扣减的积分数（必须>0）
//
// 返回：
//   - 实际扣除的积分（如果已扣过，返回之前扣除的数量）
//   - error: 扣减失败时的错误
//
// ★ 2026-11-27 12h 审计轮（W12）：新增 DeductCreditsWithDetail——detail 是
//
//	可解释账单五因子 JSON（{rate_in,rate_out,tokens,discount,rate_multiplier}，
//	与旧路径 ledgerDetailJSON 同形，service.go:777），随 consume 流水落
//	credit_ledger.detail，让「我为什么被扣这些积分」能对到行。本签名保留为
//	薄委托（detail=nil，重试队列通道无用量上下文），调用方尽量用 WithDetail。
func (s *Service) DeductCredits(ctx context.Context, tenantID, ownerUser, requestID string, credits int64) (int64, error) {
	return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, nil)
}

// DeductCreditsWithDetail 同 DeductCredits，额外把五因子 detail 写进每条
// credit_ledger 流水（★ W12：审计「为什么扣这些积分」信息不再丢失）。
func (s *Service) DeductCreditsWithDetail(ctx context.Context, tenantID, ownerUser, requestID string, credits int64, detail []byte) (int64, error) {
	if !s.Enabled() {
		return 0, nil
	}

	if tenantID == "" || tenantDefaultExempt(tenantID) {
		return 0, nil
	}

	if credits <= 0 {
		return 0, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	//nolint:errcheck // deferred rollback, best-effort
	defer tx.Rollback(ctx)

	// 1. 幂等性检查：是否已扣费
	if requestID != "" {
		alreadyCharged, err := lookupChargedRequest(ctx, tx, tenantID, requestID)
		if err != nil {
			return 0, err
		}

		if alreadyCharged > 0 {
			slog.Info("request already charged, skipping",
				"request_id", requestID,
				"tenant_id", tenantID,
				"already_charged", alreadyCharged)
			if err := tx.Commit(ctx); err != nil {
				return 0, err
			}
			return alreadyCharged, nil
		}
	}

	debit, err := s.deductTenantWalletInTx(ctx, tx, tenantID, ownerUser, requestID, credits, detail)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}

	slog.Info("credits deducted from wallet",
		"request_id", requestID,
		"tenant_id", tenantID,
		"total_credits", credits,
		"subscription_consumed", debit.subscription,
		"granted_consumed", debit.granted,
		"purchased_consumed", debit.purchased)

	return credits, nil
}

// lookupChargedRequest serializes request replays and counts only the tenant debit.
// NULL preserves historical tenant postings that predate the pool tags.
func lookupChargedRequest(ctx context.Context, tx pgx.Tx, tenantID, requestID string) (int64, error) {
	lockKey := fmt.Sprintf("%d:%s:%s", len(tenantID), tenantID, requestID)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return 0, err
	}
	var charged int64
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(-amount), 0)::bigint
		FROM (
			SELECT DISTINCT ON (id) amount FROM credit_ledger_with_current_month
			WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
			  AND entry_type = 'consume' AND amount < 0
			  AND (pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))
			ORDER BY id, created_at DESC
		) posted
	`, tenantID, requestID).Scan(&charged)
	return charged, err
}

type tenantWalletDebit struct {
	subscription int64
	granted      int64
	purchased    int64
}

// deductTenantWalletInTx posts the asynchronous tenant debit after the caller
// checks for a replay. The caller owns the transaction and any other wallets.
func (s *Service) deductTenantWalletInTx(
	ctx context.Context,
	tx pgx.Tx,
	tenantID, ownerUser, requestID string,
	credits int64,
	detail []byte,
) (tenantWalletDebit, error) {
	var debit tenantWalletDebit
	if err := s.ensureWallet(ctx, tx, tenantID); err != nil {
		return tenantWalletDebit{}, err
	}

	// Match synchronous charging's lock order for the subscription and wallet.
	subID, quota, err := s.activeSubscriptionQuota(ctx, tx, tenantID)
	if err != nil {
		return tenantWalletDebit{}, err
	}
	var granted, purchased int64
	err = tx.QueryRow(ctx, `
		SELECT granted_balance, purchased_balance
		FROM tenant_credit_wallets
		WHERE tenant_id = $1
		FOR UPDATE
	`, tenantID).Scan(&granted, &purchased)
	if err != nil {
		return tenantWalletDebit{}, err
	}

	remaining := credits
	if subID > 0 && quota > 0 {
		consume := min64(remaining, quota)
		tag, err := tx.Exec(ctx, `
			UPDATE tenant_subscriptions
			   SET quota_remaining = quota_remaining - $1, updated_at = now()
			 WHERE id = $2 AND quota_remaining >= $1
		`, consume, subID)
		if err != nil {
			return tenantWalletDebit{}, err
		}
		if tag.RowsAffected() > 0 {
			debit.subscription = consume
			remaining -= consume
			if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -consume,
				granted+purchased, string(PoolSubscription), "request", requestID, "", ownerUser, 0, detail); err != nil {
				return tenantWalletDebit{}, err
			}
		}
	}

	if remaining > 0 && granted > 0 {
		debit.granted = min64(remaining, granted)
		remaining -= debit.granted
		granted -= debit.granted
		if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -debit.granted,
			granted+purchased, string(PoolGranted), "request", requestID, "", ownerUser, 0, detail); err != nil {
			return tenantWalletDebit{}, err
		}
	}

	// Async charging allows debt. Post the purchase and any overage together.
	debit.purchased = remaining
	if debit.purchased > 0 {
		purchased -= debit.purchased
		if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -debit.purchased,
			granted+purchased, string(PoolPurchased), "request", requestID, "", ownerUser, 0, detail); err != nil {
			return tenantWalletDebit{}, err
		}
	}

	// Update the wallet and consumption bucket in the same transaction as the ledger.
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_credit_wallets
		   SET granted_balance = $2, purchased_balance = $3,
		       balance_credits = $2::bigint + $3::bigint, updated_at = now()
		 WHERE tenant_id = $1
	`, tenantID, granted, purchased); err != nil {
		return tenantWalletDebit{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO maas_credit_consumption_buckets
			(tenant_id, bucket_start, credits, request_count, updated_at)
		VALUES
			($1, date_trunc('hour', now(), 'UTC'), $2, 1, now())
		ON CONFLICT (tenant_id, bucket_start) DO UPDATE
		SET credits       = maas_credit_consumption_buckets.credits + EXCLUDED.credits,
		    request_count = maas_credit_consumption_buckets.request_count + 1,
		    updated_at    = now()
	`, tenantID, credits); err != nil {
		return tenantWalletDebit{}, fmt.Errorf("post request consumption bucket: %w", err)
	}
	return debit, nil
}
