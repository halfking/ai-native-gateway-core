package maas

import (
	"context"
	"fmt"
	"log/slog"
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

	if tenantID == "" || tenantID == "default" {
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
		lockKey := fmt.Sprintf("%d:%s:%s", len(tenantID), tenantID, requestID)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return 0, err
		}

		// ★★★ 【2026-12-04 12h 修订审计轮补】幂等口径与三层路径对齐 ★★★
		// ★ 三层扣费（deduct_three_tier.go）为同一 request_id 写 **3 行** consume：
		//   租户层 pool=NULL、组织层 pool='org_wallet'、用户层 pool='user_wallet'。
		// ★ 而本查询原先【不限 pool】⇒ 同一个 request_id 先后走过三层路径与单层路径时，
		//   alreadyCharged 会被多算成 3 倍（600 而不是 200）
		//   ⇒ 返回给调用方的「已扣额」被放大 ⇒ 写进对账流水后口径偏差 3 倍。
		// ★ 故排除**三层专属**的两个 pool 取值。
		// ★ ⚠ 不能照抄三层路径的 `pool IS NULL`：★ 本路径自己的消费行 pool 取值域是
		//   NULL / 'purchased' / 'granted' / 'token_plan' ⇒ 照抄会让幂等恒为 0
		//   ⇒ **每次都重新扣费**（更糟）。故取「排除三层专属值」而非「只留 NULL」。
		var alreadyCharged int64
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(-amount), 0)::bigint
			FROM (
				SELECT DISTINCT ON (id) amount FROM credit_ledger_with_current_month
				WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
				  AND entry_type = 'consume' AND amount < 0
				  AND (pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))
				ORDER BY id, created_at DESC
			) posted
		`, tenantID, requestID).Scan(&alreadyCharged); err != nil {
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

	// 2. 确保钱包存在
	if err := s.ensureWallet(ctx, tx, tenantID); err != nil {
		return 0, err
	}

	// Match synchronous charging's lock order for the subscription and wallet.
	subID, quota, err := s.activeSubscriptionQuota(ctx, tx, tenantID)
	if err != nil {
		return 0, err
	}
	var granted, purchased int64
	err = tx.QueryRow(ctx, `
		SELECT granted_balance, purchased_balance
		FROM tenant_credit_wallets
		WHERE tenant_id = $1
		FOR UPDATE
	`, tenantID).Scan(&granted, &purchased)
	if err != nil {
		return 0, err
	}

	remaining := credits
	var subConsumed, grantedConsumed int64
	if subID > 0 && quota > 0 {
		consume := min64(remaining, quota)
		tag, err := tx.Exec(ctx, `
			UPDATE tenant_subscriptions
			   SET quota_remaining = quota_remaining - $1, updated_at = now()
			 WHERE id = $2 AND quota_remaining >= $1
		`, consume, subID)
		if err != nil {
			return 0, err
		}
		if tag.RowsAffected() > 0 {
			subConsumed = consume
			remaining -= consume
			if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -consume,
				granted+purchased, string(PoolSubscription), "request", requestID, "", ownerUser, 0, detail); err != nil {
				return 0, err
			}
		}
	}

	if remaining > 0 && granted > 0 {
		grantedConsumed = min64(remaining, granted)
		remaining -= grantedConsumed
		granted -= grantedConsumed
		if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -grantedConsumed,
			granted+purchased, string(PoolGranted), "request", requestID, "", ownerUser, 0, detail); err != nil {
			return 0, err
		}
	}

	// Async charging allows debt. Post the purchase and any overage together.
	purchasedConsumed := remaining
	if purchasedConsumed > 0 {
		purchased -= purchasedConsumed
		if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -purchasedConsumed,
			granted+purchased, string(PoolPurchased), "request", requestID, "", ownerUser, 0, detail); err != nil {
			return 0, err
		}
	}

	// Commit the hot ledger, wallet and consumption bucket as one transaction.
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_credit_wallets
		   SET granted_balance = $2, purchased_balance = $3,
		       balance_credits = $2::bigint + $3::bigint, updated_at = now()
		 WHERE tenant_id = $1
	`, tenantID, granted, purchased); err != nil {
		return 0, err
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
		return 0, fmt.Errorf("post request consumption bucket: %w", err)
	}

	// 7. 提交事务
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}

	slog.Info("credits deducted from wallet",
		"request_id", requestID,
		"tenant_id", tenantID,
		"total_credits", credits,
		"subscription_consumed", subConsumed,
		"granted_consumed", grantedConsumed,
		"purchased_consumed", purchasedConsumed)

	return credits, nil
}
