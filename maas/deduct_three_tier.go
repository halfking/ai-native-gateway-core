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
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/settings"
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
		// 组织钱包不存在：可按调用方策略降级（errors.Is(err, pgx.ErrNoRows) 可判）。
		return 0, fmt.Errorf("org wallet not found: org_id=%d: %w", orgID, pgx.ErrNoRows)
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
// 降级策略（2026-12-16 核实修复）：
//   - 如果用户/组织解析失败（用户不存在、租户无默认组织）：降级只扣租户层（Warn）
//   - 如果组织钱包不存在：跳过组织层（Warn），租户层已扣，不回滚
//   - 如果用户钱包不存在：优雅降级，跳过用户层（Warn 日志）
//   - 真 DB 错误仍整体回滚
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

	if tenantID == "" || tenantDefaultExempt(tenantID) {
		return 0, nil
	}

	if credits <= 0 {
		return 0, nil
	}

	// ═════════════════════════════════════════════════════════════
	// 2026-12-17: 三级扣减分阶段启用开关判定
	//
	// ★★★ P0 修复（2026-12-18）：★ 本段原实现「开关未启用/观测模式/过滤命中」
	//   时 `return 0, nil` 或 `return credits, nil`（**不扣任何钱包**），
	//   ★ 而**唯一调用点** `domains/streaming/handler.go#deductCreditsAsync`
	//   ★ **没有任何回落逻辑**（注释写明「只扣减钱包，不重新计算积分」），
	//   ⇒ ⇒ **⇒ 默认关闭状态下所有非 default 租户请求都会【漏扣租户层】**，
	//   ⇒ ⇒ **⇒ 观测模式下更会「返回已扣但实际未扣」造成账务不一致**。
	//   ★ 修复：所有非三级扣减路径**一律回落 `DeductCreditsWithDetail`**
	//   （仅扣租户层 = 存量行为），★ 使「默认关闭」真正等于零行为变化。
	// ═════════════════════════════════════════════════════════════

	// 1. 全局开关未启用（默认）⇒ 回落租户层扣减（存量行为）
	if !settings.ThreeTierDeductionEnabled() {
		return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
	}

	// 2. 观测模式（Phase 1）：记录 org/user 层「本应扣减」的意图，
	//    实际仍只扣租户层 ⇒ 零行为变化、零扣减风险。
	if settings.ThreeTierObserveOnly() {
		slog.Info("three_tier_deduction_observe_mode",
			"tenant_id", tenantID,
			"owner_user", ownerUser,
			"request_id", requestID,
			"credits", credits,
			"would_deduct_org", credits,
			"would_deduct_user", credits,
			"actual", "tenant_only",
			"detail_bytes", len(detail),
		)
		recordObserveModeHit()
		return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
	}

	// 3. 租户白名单判定（Phase 2 灰度）⇒ 不在白名单回落租户层
	whitelist := settings.ThreeTierTenantWhitelist()
	if len(whitelist) > 0 {
		found := false
		for _, t := range whitelist {
			if t == tenantID {
				found = true
				break
			}
		}
		if !found {
			slog.Debug("three_tier_deduction: tenant not in whitelist, fallback to tenant-only",
				"tenant_id", tenantID)
			recordWhitelistSkip(tenantID)
			return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
		}
	}

	// 注意：组织黑名单判定需要先解析 orgID，放在后面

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

	// 2. 解析用户和组织（使用默认组织兜底）。
	// 2026-12-16 核实修复（缺口 #5 接线）：解析失败（owner_user 不在 users
	// 表 / 租户无默认组织）不再让整笔扣费回滚——否则生产上 owner 缺失的
	// 请求会连租户层都不扣（静默漏费）。降级为只扣租户层并 Warn。
	userID, orgID, err := s.resolveUserOrgWithDefault(ctx, tx, tenantID, ownerUser)
	if err != nil {
		slog.Warn("three-tier deduction: resolve user/org failed, degrade to tenant-only",
			"tenant_id", tenantID, "owner_user", ownerUser, "error", err)
		userID, orgID = 0, 0
	}

	slog.Info("three-tier deduction: resolved user and org",
		"tenant_id", tenantID,
		"owner_user", ownerUser,
		"user_id", userID,
		"org_id", orgID)

	// 4. 组织黑名单判定（紧急关闭特定组织扣减）⇒ 回落租户层
	if orgID > 0 {
		blacklist := settings.ThreeTierOrgBlacklist()
		for _, id := range blacklist {
			if id == int64(orgID) {
				slog.Warn("three_tier_deduction: org in blacklist, fallback to tenant-only",
					"org_id", orgID, "tenant_id", tenantID)
				recordBlacklistSkip(tenantID, orgID)
				// ★ P0 修复：回落租户层扣减（不能 return 0 ⇒ 漏扣租户层）。
				//   本事务只有查询、无写入，defer tx.Rollback 生效即可；
				//   DeductCreditsWithDetail 自己开事务并做幂等检查。
				return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
			}
		}
	}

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
		recordThreeTierDeduction(tenantID, "failure")
		return 0, err
	}

	slog.Info("three-tier deduction completed",
		"request_id", requestID,
		"tenant_id", tenantID,
		"total_credits", credits,
		"tenant_deducted", credits)

	recordThreeTierDeduction(tenantID, "success")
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
//	★ · 组织钱包**不存在** ⇒ ★ **优雅降级**（★ 跳过组织层、★ 记 Warn、★ **不失败** ★）★★
//	★ · 组织钱包存在但真 DB 错 ⇒ ★ **整体回滚**（★ 返回 error ★）★★
//	★ · 用户钱包**不存在** ⇒ ★ **优雅降级**（★ 跳过用户层、★ 记 Warn、★ **不失败** ★）★★
//	★ · 用户钱包存在但扣不动 ⇒ ★ **整体回滚**（★ 返回 error ★）★★
//
// ★ ★★ **★ 而【返回值的含义】★★：★ 是【本次请求的扣减额度】（★ 不是各层之和 ★）⇒ ★ ⇒
//
//	★ 公共接口与测试都按它断言（★ `assert.Equal(t, credits, deducted)` ★）★★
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

	debit, err := s.deductTenantWalletInTx(ctx, tx, tenantID, ownerUser, requestID, credits, detail)
	if err != nil {
		return 0, fmt.Errorf("deduct tenant wallet: %w", err)
	}
	slog.Info("tenant wallet deducted",
		"tenant_id", tenantID,
		"total_credits", credits,
		"subscription_consumed", debit.subscription,
		"granted_consumed", debit.granted,
		"purchased_consumed", debit.purchased)
	recordThreeTierCredits(tenantID, "tenant", credits)

	// ═════════════════════════════════════════════════════════════
	// 步骤2：扣减组织钱包（新增）
	// ═════════════════════════════════════════════════════════════

	if orgID > 0 {
		orgBalance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
		if errors.Is(err, pgx.ErrNoRows) {
			// 组织钱包不存在：优雅降级（跳过组织层，租户层已扣）。
			// 与预检口径「钱包行不存在 = 该层不限额」对齐；避免历史租户
			// 因缺 org_credit_wallets 行导致整笔扣费回滚（漏扣租户层）。
			slog.Warn("org wallet not found, skip org-level deduction (graceful degradation)",
				"tenant_id", tenantID, "org_id", orgID, "credits", credits)
		} else if err != nil {
			// 组织钱包扣费失败（真 DB 错误）：整体回滚（通过返回 error）
			return 0, fmt.Errorf("deduct org wallet (org_id=%d): %w", orgID, err)
		} else {

			// 写组织级 ledger
			if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -credits,
				orgBalance, "org_wallet", "request", requestID, fmt.Sprintf("org_id:%d", orgID), ownerUser, 0, nil); err != nil {
				return 0, fmt.Errorf("write org ledger: %w", err)
			}

			slog.Info("org wallet deducted",
				"org_id", orgID,
				"credits", credits,
				"balance_after", orgBalance)
			recordThreeTierCredits(tenantID, "org", credits)
		}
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
			if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -credits,
				userBalance, "user_wallet", "request", requestID, fmt.Sprintf("user_id:%d", userID), ownerUser, 0, nil); err != nil {
				return 0, fmt.Errorf("write user ledger: %w", err)
			}

			slog.Info("user wallet deducted",
				"user_id", userID,
				"credits", credits,
				"balance_after", userBalance)
			recordThreeTierCredits(tenantID, "user", credits)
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
