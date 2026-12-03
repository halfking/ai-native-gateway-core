package maas

// 三级钱包扣费实现（2026-12-02）
//
// 功能：扩展现有 DeductCreditsWithDetail 支持组织/用户钱包扣减
// 架构：租户 → 组织 → 用户（三级完整，通过默认组织保证）
// 依赖：迁移 1004A（默认组织机制）
// 口径：
//   - 租户钱包：现有逻辑保持不变（订阅→赠送→购买三级扣费）
//   - 组织钱包：直接扣减 balance_credits（单一余额池）
//   - 用户钱包：直接扣减 balance_credits（单一余额池）
// Ledger:
//   - 租户：pool IN ('subscription_quota', 'granted', 'purchased')
//   - 组织：pool = 'org_wallet', note = 'org_id:123'
//   - 用户：pool = 'user_wallet', note = 'user_id:456'

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// resolveUserOrgWithDefault 解析用户和组织，保证返回有效的 orgID
//
// 核心逻辑：
//  1. 如果用户有 org_id，直接返回
//  2. 如果用户的 org_id = NULL，自动查找租户的默认组织
//  3. 如果找不到默认组织，返回错误（理论上不应发生，迁移1004A保证）
//
// 返回值：
//   - userID: 用户ID（> 0 表示找到）
//   - orgID: 组织ID（> 0 表示找到，包括默认组织）
//   - err: 解析失败时的错误（用户不存在、租户无默认组织等）
func (s *Service) resolveUserOrgWithDefault(
	ctx context.Context,
	tx pgx.Tx,
	tenantID, ownerUser string,
) (userID, orgID int, err error) {
	// 查询用户及其组织，如果 org_id 为 NULL 则使用默认组织
	err = tx.QueryRow(ctx, `
		SELECT 
			u.id,
			COALESCE(u.org_id, default_org.id) as resolved_org_id
		FROM users u
		LEFT JOIN organizations default_org 
			ON default_org.tenant_id = u.tenant_id 
			AND default_org.is_default = true
		WHERE u.tenant_id = $1 
		  AND u.username = $2
	`, tenantID, ownerUser).Scan(&userID, &orgID)

	if err == pgx.ErrNoRows {
		return 0, 0, fmt.Errorf("user not found: tenant=%s, username=%s", tenantID, ownerUser)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("resolve user org: %w", err)
	}

	// 二次验证：确保 orgID 有效
	// （理论上不应该为0，因为 COALESCE + 默认组织兜底）
	if orgID == 0 {
		slog.Warn("user has no org and no default org found (migration 1004A may not have run)",
			"tenant_id", tenantID, "owner_user", ownerUser, "user_id", userID)
		return userID, 0, fmt.Errorf("user %s has no organization and tenant %s has no default org", ownerUser, tenantID)
	}

	return userID, orgID, nil
}

// deductOrgWallet 扣减组织钱包
//
// 参数：
//   - orgID: 组织ID
//   - credits: 要扣减的积分数（必须 > 0）
//
// 返回值：
//   - balanceAfter: 扣减后的余额（可能为负数，取决于 credit_policy）
//   - err: 扣减失败时的错误（钱包不存在、数据库错误等）
//
// 错误处理：
//   - ErrNoRows: 组织钱包不存在（不应发生，迁移1004A保证默认组织有钱包）
//   - 其他错误: 数据库错误，返回给调用方，触发事务回滚
func (s *Service) deductOrgWallet(
	ctx context.Context,
	tx pgx.Tx,
	orgID int,
	credits int64,
) (balanceAfter int64, err error) {
	err = tx.QueryRow(ctx, `
		UPDATE org_credit_wallets
		SET balance_credits = balance_credits - $1,
		    updated_at = now()
		WHERE org_id = $2
		RETURNING balance_credits
	`, credits, orgID).Scan(&balanceAfter)

	if err == pgx.ErrNoRows {
		// 组织钱包不存在（理论上不应该发生）
		// 对于默认组织：迁移1004A已创建钱包
		// 对于自定义组织：应该在创建组织时同步创建钱包
		return 0, fmt.Errorf("org wallet not found: org_id=%d (should have been created with org)", orgID)
	}

	if err != nil {
		return 0, fmt.Errorf("update org wallet: %w", err)
	}

	return balanceAfter, nil
}

// deductUserWallet 扣减用户钱包
//
// 参数：
//   - userID: 用户ID
//   - credits: 要扣减的积分数（必须 > 0）
//
// 返回值：
//   - balanceAfter: 扣减后的余额（可能为负数）
//   - err: 扣减失败时的错误
//
// 特殊处理：
//   - 如果用户钱包不存在（ErrNoRows），返回 nil error（优雅降级）
//   - 这是因为新用户可能尚未初始化钱包
//   - 调用方应检查返回的 error 是否为 nil 来判断是否成功扣减
func (s *Service) deductUserWallet(
	ctx context.Context,
	tx pgx.Tx,
	userID int,
	credits int64,
) (balanceAfter int64, err error) {
	err = tx.QueryRow(ctx, `
		UPDATE user_credit_wallets
		SET balance_credits = balance_credits - $1,
		    updated_at = now()
		WHERE user_id = $2
		RETURNING balance_credits
	`, credits, userID).Scan(&balanceAfter)

	if err == pgx.ErrNoRows {
		// 用户钱包不存在：优雅降级（Warn + 跳过用户层扣费）
		// 这是允许的，因为：
		// 1. 新用户可能尚未初始化钱包
		// 2. 不应阻断核心扣费流程
		// 3. 租户和组织层的扣费仍会执行
		slog.Warn("user wallet not found, skip user-level deduction (graceful degradation)",
			"user_id", userID, "credits", credits)
		return 0, pgx.ErrNoRows // 返回 ErrNoRows 让调用方知道钱包不存在
	}

	if err != nil {
		return 0, fmt.Errorf("update user wallet: %w", err)
	}

	return balanceAfter, nil
}

// writeOrgLedger 写入组织级 credit_ledger 记录
//
// 参数：
//   - tenantID: 租户ID（ledger 表的分区键）
//   - ownerUser: 用户名（owner_user 列，用于查询）
//   - orgID: 组织ID（写入 note 列）
//   - requestID: 请求ID（ref_id，用于幂等性）
//   - amount: 金额（负数表示扣减）
//   - balanceAfter: 扣减后余额
//
// 注意：
//   - 写入 credit_ledger 表（非 hot 表，与租户层保持一致）
//   - pool = 'org_wallet'（区分组织级扣费）
//   - note = 'org_id:123'（记录组织ID）
func (s *Service) writeOrgLedger(
	ctx context.Context,
	tx pgx.Tx,
	tenantID, ownerUser string,
	orgID int,
	requestID string,
	amount, balanceAfter int64,
) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO credit_ledger 
		(tenant_id, owner_user, entry_type, amount, balance_after, 
		 ref_type, ref_id, pool, note, created_at)
		VALUES ($1, $2, 'consume', $3, $4, 'request', $5, 'org_wallet', $6, now())
	`, tenantID, ownerUser, amount, balanceAfter, requestID,
		fmt.Sprintf("org_id:%d", orgID))

	if err != nil {
		return fmt.Errorf("write org ledger: %w", err)
	}

	return nil
}

// writeUserLedger 写入用户级 credit_ledger 记录
//
// 参数：同 writeOrgLedger
//
// 注意：
//   - pool = 'user_wallet'（区分用户级扣费）
//   - note = 'user_id:456'（记录用户ID）
func (s *Service) writeUserLedger(
	ctx context.Context,
	tx pgx.Tx,
	tenantID, ownerUser string,
	userID int,
	requestID string,
	amount, balanceAfter int64,
) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO credit_ledger 
		(tenant_id, owner_user, entry_type, amount, balance_after, 
		 ref_type, ref_id, pool, note, created_at)
		VALUES ($1, $2, 'consume', $3, $4, 'request', $5, 'user_wallet', $6, now())
	`, tenantID, ownerUser, amount, balanceAfter, requestID,
		fmt.Sprintf("user_id:%d", userID))

	if err != nil {
		return fmt.Errorf("write user ledger: %w", err)
	}

	return nil
}

// deductTenantWalletInTx 在事务内扣减租户钱包（从现有逻辑提取）
//
// 此方法封装了现有 DeductCreditsWithDetail 中的租户扣费逻辑：
//   - 订阅配额 → 赠送余额 → 购买余额
//   - 写入租户级 ledger 记录
//   - 更新 balance_credits 派生列
//   - 更新消费分桶
//
// 注意：此方法假定调用方已经：
//   1. 检查了幂等性
//   2. 获取了分布式锁
//   3. 开启了事务
//
// 参数：
//   - tx: 事务对象（由调用方提供）
//   - tenantID: 租户ID
//   - ownerUser: 用户名
//   - requestID: 请求ID
//   - credits: 要扣减的积分数
//   - detail: 五因子详情JSON
//
// 返回值：
//   - deducted: 实际扣减的积分数
//   - err: 扣费失败时的错误
func (s *Service) deductTenantWalletInTx(
	ctx context.Context,
	tx pgx.Tx,
	tenantID, ownerUser, requestID string,
	credits int64,
	detail []byte,
) (deducted int64, err error) {
	// 0. 处理 nil detail：credit_ledger.detail 是 jsonb NOT NULL，nil 需转为 '{}'
	if detail == nil {
		detail = []byte("{}")
	}

	// 1. 确保钱包存在
	if err := s.ensureWallet(ctx, tx, tenantID); err != nil {
		return 0, err
	}

	// 2. 查询钱包余额结构（granted/purchased）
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

	// 3. 查询订阅配额
	subID, quota, err := s.activeSubscriptionQuota(ctx, tx, tenantID)
	if err != nil {
		return 0, err
	}

	// 4. 按优先级扣减：订阅配额 → 赠送余额 → 购买余额
	remaining := credits
	var subConsumed, grantedConsumed, purchasedConsumed int64

	// 4.1 优先扣减订阅配额
	if subID > 0 && quota > 0 {
		consume := remaining
		if consume > quota {
			consume = quota
		}

		tag, err := tx.Exec(ctx, `
			UPDATE tenant_subscriptions
			   SET quota_remaining = quota_remaining - $1, updated_at = now()
			 WHERE id = $2 AND quota_remaining >= $1
		`, consume, subID)
		if err != nil {
			return 0, err
		}
		if tag.RowsAffected() == 0 {
			// 并发下配额已被别处扣空：本次不消费订阅，全部走钱包。
			consume = 0
		}
		subConsumed = consume
		remaining -= consume

		if subConsumed > 0 {
			// 订阅消费不影响钱包余额，balance_after = granted + purchased（扣费前的值）
			balanceAfter := granted + purchased
			// 写入订阅消费记录
			if _, err := tx.Exec(ctx, `
				INSERT INTO credit_ledger
				(tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, subscription_id, detail, created_at)
				VALUES ($1, $2, 'consume', $3, $4, 'request', $5, $6, $7, NOW())
			`, tenantID, ownerUser, -subConsumed, balanceAfter, requestID, subID, detail); err != nil {
				return 0, err
			}
		}
	}

	// 4.2 扣减赠送余额
	if remaining > 0 && granted > 0 {
		consume := remaining
		if consume > granted {
			consume = granted
		}
		grantedConsumed = consume
		remaining -= consume

		// 更新赠送余额
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_credit_wallets
			SET granted_balance = granted_balance - $1
			WHERE tenant_id = $2
		`, grantedConsumed, tenantID); err != nil {
			return 0, err
		}

		// balance_after = (granted - grantedConsumed) + purchased
		balanceAfter := (granted - grantedConsumed) + purchased
		// 写入赠送消费记录
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_ledger 
			(tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, detail, created_at)
			VALUES ($1, $2, 'consume', $3, $4, $5, $6, $7, NOW())
		`, tenantID, ownerUser, -grantedConsumed, balanceAfter, "request", requestID, detail); err != nil {
			return 0, err
		}
	}

	// 4.3 扣减购买余额
	if remaining > 0 && purchased > 0 {
		consume := remaining
		if consume > purchased {
			consume = purchased
		}
		purchasedConsumed = consume
		remaining -= consume

		// 更新购买余额
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_credit_wallets
			SET purchased_balance = purchased_balance - $1
			WHERE tenant_id = $2
		`, purchasedConsumed, tenantID); err != nil {
			return 0, err
		}

		// balance_after = granted + (purchased - purchasedConsumed)
		balanceAfter := granted + (purchased - purchasedConsumed)
		// 写入购买消费记录
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_ledger 
			(tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, detail, created_at)
			VALUES ($1, $2, 'consume', $3, $4, $5, $6, $7, NOW())
		`, tenantID, ownerUser, -purchasedConsumed, balanceAfter, "request", requestID, detail); err != nil {
			return 0, err
		}
	}

	// 4.4 如果余额不足（允许负债），记录到购买余额
	if remaining > 0 {
		purchasedConsumed += remaining

		// 更新购买余额（变为负数）
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_credit_wallets
			SET purchased_balance = purchased_balance - $1
			WHERE tenant_id = $2
		`, remaining, tenantID); err != nil {
			return 0, err
		}

		// balance_after = granted + (purchased - remaining)（可能为负）
		balanceAfter := granted + (purchased - remaining)
		// 写入消费记录（进入负债）
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_ledger 
			(tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, detail, created_at)
			VALUES ($1, $2, 'consume', $3, $4, $5, $6, $7, NOW())
		`, tenantID, ownerUser, -remaining, balanceAfter, "request", requestID, detail); err != nil {
			return 0, err
		}
	}

	// 5. 同事务回写 balance_credits 派生列 + 消费分桶
	if subConsumed+grantedConsumed+purchasedConsumed > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_credit_wallets
			   SET balance_credits = granted_balance + purchased_balance,
			       updated_at = now()
			 WHERE tenant_id = $1
		`, tenantID); err != nil {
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
		`, tenantID, subConsumed+grantedConsumed+purchasedConsumed); err != nil {
			return 0, fmt.Errorf("post request consumption bucket: %w", err)
		}
	}

	slog.Info("tenant wallet deducted",
		"tenant_id", tenantID,
		"total_credits", credits,
		"subscription_consumed", subConsumed,
		"granted_consumed", grantedConsumed,
		"purchased_consumed", purchasedConsumed)

	return credits, nil
}

// DeductCreditsThreeTier 三级钱包扣费公共接口
//
// 此方法是对外暴露的公共接口，用于替代/包装现有的 DeductCreditsWithDetail
//
// 执行顺序：
//  1. 幂等性检查（与现有逻辑一致）
//  2. 解析用户和组织（使用默认组织兜底）
//  3. 扣减租户钱包（订阅→赠送→购买）
//  4. 扣减组织钱包
//  5. 扣减用户钱包
//  6. 写三级 ledger 记录
//
// 事务保证：
//   - 所有操作在同一事务内执行
//   - 任一步骤失败，整个事务回滚
//   - 三级钱包余额保持一致
//
// 降级策略：
//   - 如果用户不存在：失败回滚（严格模式）
//   - 如果组织钱包不存在：失败回滚（严格模式）
//   - 如果用户钱包不存在：优雅降级，跳过用户层（Warn日志）
//
// 参数：同 DeductCreditsWithDetail
//
// 返回值：
//   - 实际扣减的积分数
//   - error: 扣费失败时的错误
func (s *Service) DeductCreditsThreeTier(
	ctx context.Context,
	tenantID, ownerUser, requestID string,
	credits int64,
	detail []byte,
) (int64, error) {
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

		var alreadyCharged int64
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(-amount), 0)::bigint
			FROM (
				SELECT DISTINCT ON (id) amount FROM credit_ledger_with_current_month
				WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
				  AND entry_type = 'consume' AND amount < 0
				  AND pool IS NULL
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

	// 2. 解析用户和组织（使用默认组织兜底）
	userID, orgID, err := s.resolveUserOrgWithDefault(ctx, tx, tenantID, ownerUser)
	if err != nil {
		return 0, fmt.Errorf("resolve user org: %w", err)
	}

	slog.Info("three-tier deduction: resolved user and org",
		"tenant_id", tenantID,
		"owner_user", ownerUser,
		"user_id", userID,
		"org_id", orgID)

	// ═════════════════════════════════════════════════════════════
	// 步骤3~5：三级扣费本体（★ 走【事务内】那一步 ★ ⇒ ★ 事务边界只有这一处 ★）
	// ═════════════════════════════════════════════════════════════

	// ★ ★★ **★ 而【三层都在事务内那一步里扣】★★（★ 单一实现、★ 不两处各写一遍 ★）
	//   ★ ⇒ ★ ⇒ 公共接口与测试走【同一段代码】⇒ ★ ⇒ **测出来的行为就是线上行为** ★★
	//   ★ ★★ **★ 而【绝不能在外面再扣一次租户层】★★（★ 否则【租户钱包被扣两遍】★★
	//   ★   ⇒ ★ ⇒ **⇒ 所以这里【只调这一次】、★ 不在事务外重复扣 ★** ★★
	if _, err := s.deductThreeTier(ctx, tx, tenantID, orgID, userID,
		ownerUser, requestID, credits, detail); err != nil {
		return 0, err
	}

	// 6. 提交事务
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}

	slog.Info("three-tier deduction completed",
		"request_id", requestID,
		"tenant_id", tenantID,
		"total_credits", credits,
		"tenant_deducted", credits)

	return credits, nil
}

// ═════════════════════════════════════════════════════════════
// 事务内的三级扣费（★ 租户 → 组织 → 用户 ★）
// ═════════════════════════════════════════════════════════════

// deductThreeTier 在【调用方给定的事务】里做三级钱包扣费。
//
// ★ ★★ **★ 为什么要有这个【内部】入口】★★：
//
//	★ 公共接口 `DeductCreditsThreeTier` 自己开事务、★ 而测试要【在同一个事务里】观察
//	  「组织/用户钱包被扣了没有」与「回滚之后有没有复原」⇒ ★ ⇒ **必须能拿到【事务内】那一步** ★
//	★ ⇒ ★ ⇒ **⇒ 所以把【事务内的那几步】抽成本函数、★ 公共接口调它 ★** ★★
//
// ★ ★★ **★ 而【幂等性检查【不在】这里】★★（★ 与公共接口一致 ★）★★：
//
//	★ 幂等检查要开【事务级 advisory lock】、★ 而它的语义属于【整笔扣费】⇒ ★ ⇒
//	★ ⇒ ★ 留在公共接口那一层（★ 而测试里也明说了这一点 ★）★★
//
// ★ ★★ **★ 而【降级策略】★★：
//
//	★ · 组织钱包扣不动 ⇒ ★ **整体回滚**（★ 返回 error ★）★★
//	★ · 用户钱包**不存在** ⇒ ★ **优雅降级**（★ 跳过用户层、★ 记 Warn、★ **不失败** ★）★★
//	★ · 用户钱包存在但扣不动 ⇒ ★ **整体回滚**（★ 返回 error ★）★★
//
// ★ ★★ **★ 而【返回值的含义】★★：★ 是【本次请求的扣减额度】（★ 不是各层之和 ★）⇒ ★ ⇒
//   ★ 公共接口与测试都按它断言（★ `assert.Equal(t, credits, deducted)` ★）★★
func (s *Service) deductThreeTier(
	ctx context.Context,
	tx pgx.Tx,
	tenantID string,
	orgID, userID int,
	ownerUser, requestID string,
	credits int64,
	detail []byte,
) (int64, error) {
	// ═════════════════════════════════════════════════════════════
	// 步骤1：扣减租户钱包（现有逻辑）
	// ═════════════════════════════════════════════════════════════

	if _, err := s.deductTenantWalletInTx(ctx, tx, tenantID, ownerUser, requestID, credits, detail); err != nil {
		return 0, fmt.Errorf("deduct tenant wallet: %w", err)
	}

	// ═════════════════════════════════════════════════════════════
	// 步骤2：扣减组织钱包（新增）
	// ═════════════════════════════════════════════════════════════

	if orgID > 0 {
		orgBalance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
		if err != nil {
			// 组织钱包扣费失败：整体回滚（通过返回 error）
			return 0, fmt.Errorf("deduct org wallet (org_id=%d): %w", orgID, err)
		}

		// 写组织级 ledger
		if err := s.writeOrgLedger(ctx, tx, tenantID, ownerUser, orgID, requestID,
			-credits, orgBalance); err != nil {
			return 0, fmt.Errorf("write org ledger: %w", err)
		}

		slog.Info("org wallet deducted",
			"org_id", orgID,
			"credits", credits,
			"balance_after", orgBalance)
	} else {
		// 理论上不应该发生（resolveUserOrgWithDefault 保证）
		slog.Warn("org wallet skipped (org_id=0, should not happen with default org mechanism)",
			"tenant_id", tenantID,
			"owner_user", ownerUser)
	}

	// ═════════════════════════════════════════════════════════════
	// 步骤3：扣减用户钱包（新增）
	// ═════════════════════════════════════════════════════════════

	if userID > 0 {
		userBalance, err := s.deductUserWallet(ctx, tx, userID, credits)
		if err == pgx.ErrNoRows {
			// 用户钱包不存在：已在 deductUserWallet 中记录 Warn，这里跳过写 ledger
			// 不返回错误，优雅降级
		} else if err == nil {
			// 用户钱包扣费成功：写 ledger
			if err := s.writeUserLedger(ctx, tx, tenantID, ownerUser, userID, requestID,
				-credits, userBalance); err != nil {
				return 0, fmt.Errorf("write user ledger: %w", err)
			}

			slog.Info("user wallet deducted",
				"user_id", userID,
				"credits", credits,
				"balance_after", userBalance)
		} else {
			// 真正的数据库错误（非钱包不存在）
			return 0, fmt.Errorf("deduct user wallet (user_id=%d): %w", userID, err)
		}
	} else {
		// 理论上不应该发生（resolveUserOrgWithDefault 保证）
		slog.Warn("user wallet skipped (user_id=0, user not resolved)",
			"tenant_id", tenantID,
			"owner_user", ownerUser)
	}

	return credits, nil
}

// ═════════════════════════════════════════════════════════════
// 辅助方法：用于测试和调试
// ═════════════════════════════════════════════════════════════

// GetOrgBalance 获取组织钱包余额（测试用）
func (s *Service) GetOrgBalance(ctx context.Context, orgID int) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx, `
		SELECT balance_credits FROM org_credit_wallets WHERE org_id = $1
	`, orgID).Scan(&balance)

	if err == pgx.ErrNoRows {
		return 0, fmt.Errorf("org wallet not found: org_id=%d", orgID)
	}

	return balance, err
}

// GetUserBalance 获取用户钱包余额（测试用）
func (s *Service) GetUserBalance(ctx context.Context, userID int) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx, `
		SELECT balance_credits FROM user_credit_wallets WHERE user_id = $1
	`, userID).Scan(&balance)

	if err == pgx.ErrNoRows {
		return 0, fmt.Errorf("user wallet not found: user_id=%d", userID)
	}

	return balance, err
}
